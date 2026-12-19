//go:build integration

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

// cmPostBatch ingests one signed batch without testing.T helpers, so writer
// goroutines can report errors through a channel instead of calling require.
func cmPostBatch(env *mirrorTestEnv, batch models.PublicFeedBatch) error {
	reqBody := models.PublicIngestRequest{Batch: batch}
	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	resp, err := env.client.Post(env.server.URL+"/ingest", "application/json", bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var ingestResp models.PublicIngestResponse
	if err := json.NewDecoder(resp.Body).Decode(&ingestResp); err != nil {
		return err
	}
	if !ingestResp.Accepted {
		return fmt.Errorf("batch not accepted: %+v", ingestResp)
	}
	return nil
}

// cmSeedSummary ingests one running evaluation summary for runID and returns
// the batch content hash to chain the next batch from.
func cmSeedSummary(t *testing.T, env *mirrorTestEnv, seq *int64) string {
	t.Helper()
	const runID = "run-1"
	*seq++
	rec := env.makeRecord(*seq, models.NewPublicFeedObject(map[string]string{
		"kind":            "evaluation_summary",
		"dataset_id":      campaignMirrorDatasetID(runID),
		"run_id":          runID,
		"lifecycle_state": string(models.RunLifecycleStatusRunning),
		"release":         "v1.16.0",
		"release_basis":   constants.ReleaseBasisRecorded,
		"schema_version":  "1.18.0",
	}))
	batch := env.buildBatch([]models.PublicFeedRecord{rec}, constants.PublicFeedZeroHashHex)
	_, accepted := env.sendIngest(batch)
	require.True(t, accepted.Accepted)
	return batch.ContentHash
}

// cmSeedResults ingests count result records in batches of 10 and returns the
// chain head hash.
func cmSeedResults(t *testing.T, env *mirrorTestEnv, seq *int64, prevHash string, count int) string {
	t.Helper()
	const perBatch = 10
	for base := 0; base < count; base += perBatch {
		records := make([]models.PublicFeedRecord, 0, perBatch)
		for i := 0; i < perBatch && base+i < count; i++ {
			*seq++
			completedAt := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC).Add(time.Duration(*seq) * time.Millisecond).Format(time.RFC3339Nano)
			records = append(records, taskIndexTestResultRecord(t, *seq, fmt.Sprintf("assign-%d", *seq), "task-alpha@1.0.0", completedAt))
		}
		batch := env.buildBatch(records, prevHash)
		_, accepted := env.sendIngest(batch)
		require.True(t, accepted.Accepted)
		prevHash = batch.ContentHash
	}
	return prevHash
}

// cmBuildChainedBatches pre-builds count signed batches of perBatch results
// each, chained from prevHash, for writer goroutines to post later.
func cmBuildChainedBatches(t *testing.T, env *mirrorTestEnv, seq *int64, prevHash string, count, perBatch int) []models.PublicFeedBatch {
	t.Helper()
	batches := make([]models.PublicFeedBatch, 0, count)
	for b := 0; b < count; b++ {
		records := make([]models.PublicFeedRecord, 0, perBatch)
		for i := 0; i < perBatch; i++ {
			*seq++
			completedAt := time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC).Add(time.Duration(*seq) * time.Millisecond).Format(time.RFC3339Nano)
			records = append(records, taskIndexTestResultRecord(t, *seq, fmt.Sprintf("assign-%d", *seq), "task-alpha@1.0.0", completedAt))
		}
		batch := env.buildBatch(records, prevHash)
		prevHash = batch.ContentHash
		batches = append(batches, batch)
	}
	return batches
}

// cmRunWriter posts pre-built batches from a goroutine with a delay between
// posts, reporting the first error to errCh.
func cmRunWriter(env *mirrorTestEnv, batches []models.PublicFeedBatch, delay time.Duration, errCh chan<- error, done *sync.WaitGroup) {
	done.Add(1)
	go func() {
		defer done.Done()
		for _, batch := range batches {
			if err := cmPostBatch(env, batch); err != nil {
				errCh <- err
				return
			}
			if delay > 0 {
				time.Sleep(delay)
			}
		}
	}()
}

// cmCachedSequence returns the cached bootstrap sequence for sourceID.
func cmCachedSequence(env *mirrorTestEnv) (int64, bool) {
	env.mirror.writeMu.Lock()
	defer env.mirror.writeMu.Unlock()
	cached, ok := env.mirror.bootstrapCache[env.sourceID]
	return cached.cursor.sequence, ok
}

// cmBuildInFlight reports whether a bootstrap build flight is running.
func cmBuildInFlight(env *mirrorTestEnv) bool {
	env.mirror.bootstrapBuildMu.Lock()
	defer env.mirror.bootstrapBuildMu.Unlock()
	_, ok := env.mirror.bootstrapBuilds[env.sourceID]
	return ok
}

// cmGetPointer fetches /pointer.json without testing.T helpers so it is safe
// inside require.Eventually condition goroutines.
func cmGetPointer(client *http.Client, baseURL string) (int, models.PublicFeedPointer, error) {
	resp, err := client.Get(baseURL + "/pointer.json")
	if err != nil {
		return 0, models.PublicFeedPointer{}, err
	}
	defer resp.Body.Close()
	var pointer models.PublicFeedPointer
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, pointer, nil
	}
	if err := json.NewDecoder(resp.Body).Decode(&pointer); err != nil {
		return resp.StatusCode, pointer, err
	}
	return resp.StatusCode, pointer, nil
}

// cmBoundedClient returns an HTTP client with a timeout so a wedged read fails
// the test instead of hanging it forever.
func cmBoundedClient(t *testing.T) *http.Client {
	t.Helper()
	client := &http.Client{
		Transport: &http.Transport{DisableCompression: true},
		Timeout:   60 * time.Second,
	}
	t.Cleanup(client.CloseIdleConnections)
	return client
}

// cmAssertNoRun asserts no bootstrap content references runID.
func cmAssertNoRun(t *testing.T, bootstrap models.PublicFeedBootstrap, runID string) {
	t.Helper()
	for _, proj := range bootstrap.RecentProjections {
		raw, err := json.Marshal(proj)
		require.NoError(t, err)
		require.NotContains(t, string(raw), runID)
	}
	for _, entry := range bootstrap.TaskIndex {
		for _, result := range entry.Results {
			require.NotEqual(t, runID, result.RunID)
		}
	}
}

// TestPublicBootstrapBackoff verifies the exponential failure backoff schedule.
func TestPublicBootstrapBackoff(t *testing.T) {
	require.Equal(t, time.Duration(0), publicBootstrapBackoff(0))
	require.Equal(t, time.Second, publicBootstrapBackoff(1))
	require.Equal(t, 2*time.Second, publicBootstrapBackoff(2))
	require.Equal(t, 4*time.Second, publicBootstrapBackoff(3))
	require.Equal(t, 32*time.Second, publicBootstrapBackoff(6))
	require.Equal(t, 60*time.Second, publicBootstrapBackoff(7))
	require.Equal(t, 60*time.Second, publicBootstrapBackoff(100))
}

// TestPublicMirrorBootstrap_ReadAfterWriteWaitsForFreshBuild proves readers
// never receive a stale cache entry: a read that arrives after new batches
// waits on the singleflight build and returns the fresh high water, even when
// the snapshot index was wiped and the build must cold-seed.
func TestPublicMirrorBootstrap_ReadAfterWriteWaitsForFreshBuild(t *testing.T) {
	env := newMirrorTestEnv(t)
	env.mirror.anonymousRateMax = 100000
	ctx := t.Context()

	var seq int64
	prevHash := cmSeedSummary(t, env, &seq)
	prevHash = cmSeedResults(t, env, &seq, prevHash, 600)

	cached, err := env.mirror.currentBootstrapCached(ctx, env.sourceID)
	require.NoError(t, err)
	require.Equal(t, seq, cached.cursor.sequence)

	// Simulate the post-invalidation state the production livelock fell into:
	// the snapshot index was wiped (dataset withdrawal path).
	env.mirror.writeMu.Lock()
	env.mirror.snapshotIndex = nil
	env.mirror.writeMu.Unlock()

	// Publish one more batch so the cache entry is stale.
	seq++
	late := taskIndexTestResultRecord(t, seq, "assign-late", "task-alpha@1.0.0",
		time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC).Format(time.RFC3339Nano))
	batch := env.buildBatch([]models.PublicFeedRecord{late}, prevHash)
	_, accepted := env.sendIngest(batch)
	require.True(t, accepted.Accepted)

	// The read must wait for the cold-seed rebuild and return the fresh entry.
	cached, err = env.mirror.currentBootstrapCached(ctx, env.sourceID)
	require.NoError(t, err)
	require.Equal(t, seq, cached.cursor.sequence, "read after write must return the fresh high water")

	// The rebuilt index is installed and current.
	env.mirror.writeMu.Lock()
	idx := env.mirror.snapshotIndex[env.sourceID]
	env.mirror.writeMu.Unlock()
	require.NotNil(t, idx)
	require.Equal(t, seq, idx.sequence)
}

// TestPublicMirrorBootstrap_WithdrawalNeverServesStale proves a withdrawal
// invalidates every servable entry: no pre-withdrawal snapshot is served, and
// a build that started before the withdrawal cannot install its result.
func TestPublicMirrorBootstrap_WithdrawalNeverServesStale(t *testing.T) {
	env := newMirrorTestEnv(t)
	env.mirror.anonymousRateMax = 100000
	ctx := t.Context()

	var seq int64
	prevHash := cmSeedSummary(t, env, &seq)
	prevHash = cmSeedResults(t, env, &seq, prevHash, 50)
	_ = prevHash

	// Warm the cache, then force the next build to cold-seed.
	cached, err := env.mirror.currentBootstrapCached(ctx, env.sourceID)
	require.NoError(t, err)
	require.Equal(t, seq, cached.cursor.sequence)

	env.mirror.writeMu.Lock()
	feedEpoch := env.mirror.layout.feedWithdrawalVersion
	layoutEpoch := env.mirror.layout.readModelWithdrawalVersion
	env.mirror.snapshotIndex = nil
	env.mirror.writeMu.Unlock()

	// Pause the old-epoch flight after its cold stream so the withdrawal
	// deterministically lands while the pre-withdrawal build is in flight.
	coldSeeded := make(chan struct{}, 1)
	releaseColdSeed := make(chan struct{})
	var releaseOnce sync.Once
	closeRelease := func() { releaseOnce.Do(func() { close(releaseColdSeed) }) }
	t.Cleanup(closeRelease)
	var pauseOnce sync.Once
	env.mirror.afterColdSeed = func(_ string, _ int64) {
		pauseOnce.Do(func() {
			coldSeeded <- struct{}{}
			<-releaseColdSeed
		})
	}

	// Start a build flight at the current epochs, wait until it has captured
	// the pre-withdrawal cold stream, then withdraw the run.
	env.mirror.writeMu.Lock()
	env.mirror.bootstrapBuildMu.Lock()
	flight := env.mirror.startBootstrapFlightLocked(env.sourceID, feedEpoch, layoutEpoch)
	env.mirror.bootstrapBuildMu.Unlock()
	env.mirror.writeMu.Unlock()
	require.NotNil(t, flight)

	select {
	case <-coldSeeded:
	case <-time.After(10 * time.Second):
		t.Fatal("old-epoch flight did not reach afterColdSeed")
	}

	require.NoError(t, env.mirror.WithdrawCampaignDataset(ctx, "run-1"))
	closeRelease()

	select {
	case <-flight.done:
	case <-time.After(60 * time.Second):
		t.Fatal("bootstrap flight did not finish")
	}
	require.True(t, flight.obsolete.Load(), "withdrawal must mark the in-flight old-epoch build obsolete")

	// No pre-withdrawal entry may survive: the obsolete flight cannot install
	// into bootstrapCache after the epoch bump.
	env.mirror.writeMu.Lock()
	_, installed := env.mirror.bootstrapCache[env.sourceID]
	currentFeedEpoch := env.mirror.layout.feedWithdrawalVersion
	currentLayoutEpoch := env.mirror.layout.readModelWithdrawalVersion
	env.mirror.writeMu.Unlock()
	require.NotEqual(t, feedEpoch, currentFeedEpoch, "dataset withdrawal must bump the feed epoch")
	require.NotEqual(t, layoutEpoch, currentLayoutEpoch, "dataset withdrawal must bump the layout epoch")
	require.False(t, installed, "obsolete pre-withdrawal flight must not install into bootstrapCache")

	// The next read builds fresh and excludes every withdrawn record.
	cached, err = env.mirror.currentBootstrapCached(ctx, env.sourceID)
	require.NoError(t, err)
	var bootstrap models.PublicFeedBootstrap
	require.NoError(t, json.Unmarshal(cached.jsonBytes, &bootstrap))
	cmAssertNoRun(t, bootstrap, "run-1")
}

// TestPublicMirrorBootstrap_FailureBackoff proves a persistently failing build
// fails fast on subsequent requests instead of restarting per request, and
// that the backoff expires so recovery is possible.
func TestPublicMirrorBootstrap_FailureBackoff(t *testing.T) {
	env := newMirrorTestEnv(t)
	ctx := t.Context()

	var seq int64
	cmSeedSummary(t, env, &seq)

	// No cache entry exists yet; close the store so every build fails.
	require.NoError(t, env.store.Close())

	_, err := env.mirror.currentBootstrapCached(ctx, env.sourceID)
	require.Error(t, err)

	env.mirror.bootstrapBuildMu.Lock()
	failure := env.mirror.bootstrapFailures[env.sourceID]
	env.mirror.bootstrapBuildMu.Unlock()
	require.Equal(t, 1, failure.consecutive)
	require.Error(t, failure.lastErr)

	// The next request inside the backoff window fails fast wrapping the prior
	// cause and starts no new build.
	start := time.Now()
	_, err = env.mirror.currentBootstrapCached(ctx, env.sourceID)
	require.ErrorIs(t, err, failure.lastErr)
	require.Less(t, time.Since(start), 5*time.Second)
	require.False(t, cmBuildInFlight(env))
	env.mirror.bootstrapBuildMu.Lock()
	consecutive := env.mirror.bootstrapFailures[env.sourceID].consecutive
	env.mirror.bootstrapBuildMu.Unlock()
	require.Equal(t, 1, consecutive, "fail-fast must not start another build")

	// Expiring the backoff white-box lets the next request attempt a build
	// again, which fails and increments the consecutive count.
	env.mirror.bootstrapBuildMu.Lock()
	expired := env.mirror.bootstrapFailures[env.sourceID]
	expired.lastAttempt = time.Now().Add(-time.Hour)
	env.mirror.bootstrapFailures[env.sourceID] = expired
	env.mirror.bootstrapBuildMu.Unlock()

	_, err = env.mirror.currentBootstrapCached(ctx, env.sourceID)
	require.Error(t, err)
	env.mirror.bootstrapBuildMu.Lock()
	consecutive = env.mirror.bootstrapFailures[env.sourceID].consecutive
	env.mirror.bootstrapBuildMu.Unlock()
	require.Equal(t, 2, consecutive)
}

// TestPublicMirrorBootstrap_ColdSeedConvergesUnderPublishWithPruning is the
// §2n starvation regression: with feed retention pruning advancing
// RetainedFromSequence mid-seed and a publisher committing batches throughout,
// the cold seed must still converge through snapshot-delta rounds. The old
// recordsInRange catch-up retried against the retention gap until its attempts
// ran out and every reader saw errors.
func TestPublicMirrorBootstrap_ColdSeedConvergesUnderPublishWithPruning(t *testing.T) {
	env := newMirrorTestEnv(t)
	env.mirror.anonymousRateMax = 100000
	require.NoError(t, env.mirror.SetMaxRetainedBatches(4))

	// Large enough seed that the cold stream spans many publisher batches.
	var seq int64
	prevHash := cmSeedSummary(t, env, &seq)
	prevHash = cmSeedResults(t, env, &seq, prevHash, 1500)

	// Pre-build the publisher's chained batches. The first 6 batches are posted
	// deterministically right after the cold stream so retention pruning
	// (MaxRetainedBatches=4) advances RetainedFromSequence past startSeq before
	// the first anchor, guaranteeing snapshot-delta catch-up actually executes.
	batches := cmBuildChainedBatches(t, env, &seq, prevHash, 40, 5)
	finalSeq := seq
	midSeedBatches := batches[:6]
	concurrentBatches := batches[6:]

	var coldSeeds atomic.Int64
	var deltaRounds atomic.Int64
	var midSeedErr error
	var midSeedOnce sync.Once
	midSeedDone := make(chan struct{})
	env.mirror.afterColdSeed = func(_ string, _ int64) {
		coldSeeds.Add(1)
		midSeedOnce.Do(func() {
			defer close(midSeedDone)
			for _, batch := range midSeedBatches {
				if err := cmPostBatch(env, batch); err != nil {
					midSeedErr = err
					return
				}
			}
		})
	}
	env.mirror.afterDeltaRound = func(_ string, _ int, _ int64) {
		deltaRounds.Add(1)
	}

	writerCtx, cancelWriter := context.WithCancel(t.Context())
	defer cancelWriter()
	errCh := make(chan error, 1)
	var writer sync.WaitGroup
	writer.Add(1)
	go func() {
		defer writer.Done()
		select {
		case <-midSeedDone:
		case <-writerCtx.Done():
			return
		}
		for _, batch := range concurrentBatches {
			if err := cmPostBatch(env, batch); err != nil {
				errCh <- err
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()

	// The first read is cold (no cache): it waits on the build, which must
	// converge through snapshot-delta rounds while the writer publishes and
	// retention pruning advances the feed window.
	client := cmBoundedClient(t)
	status, pointer, err := cmGetPointer(client, env.publicServer.URL)
	if err != nil || status != http.StatusOK {
		cancelWriter()
		writer.Wait()
	}
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, "cold read under publish+pruning must not error")
	require.GreaterOrEqual(t, pointer.HighWaterSequence, int64(1))

	writer.Wait()
	require.NoError(t, midSeedErr)
	select {
	case err := <-errCh:
		require.NoError(t, err)
	default:
	}

	require.GreaterOrEqual(t, coldSeeds.Load(), int64(1), "cold seed must have executed")
	require.GreaterOrEqual(t, deltaRounds.Load(), int64(1), "snapshot-delta catch-up must have executed")
	require.Greater(t, pointer.HistoryFirstSequence, int64(1501), "retention pruning must have advanced past the cold-seed start sequence")

	// The cache converges to the final high water and the index is installed.
	require.Eventually(t, func() bool {
		status, p, err := cmGetPointer(client, env.publicServer.URL)
		return err == nil && status == http.StatusOK && p.HighWaterSequence == finalSeq
	}, 60*time.Second, 50*time.Millisecond)

	env.mirror.writeMu.Lock()
	idx := env.mirror.snapshotIndex[env.sourceID]
	env.mirror.writeMu.Unlock()
	require.NotNil(t, idx, "snapshot index must be installed after convergence")
	require.Equal(t, finalSeq, idx.sequence)
}

// TestPublicMirrorBootstrap_SustainedLoadReadersStayFast is the end-to-end
// soak: continuous publishing plus concurrent anonymous readers on
// /pointer.json and /bootstrap must see zero 5xx, bounded latencies, and full
// convergence once publishing stops.
func TestPublicMirrorBootstrap_SustainedLoadReadersStayFast(t *testing.T) {
	env := newMirrorTestEnv(t)
	env.mirror.anonymousRateMax = 1000000

	var seq int64
	prevHash := cmSeedSummary(t, env, &seq)
	prevHash = cmSeedResults(t, env, &seq, prevHash, 300)

	client := cmBoundedClient(t)
	status, _, err := cmGetPointer(client, env.publicServer.URL)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status)

	batches := cmBuildChainedBatches(t, env, &seq, prevHash, 60, 5)
	finalSeq := seq

	errCh := make(chan error, 1)
	var writer sync.WaitGroup
	cmRunWriter(env, batches, 5*time.Millisecond, errCh, &writer)

	stopReaders := make(chan struct{})
	var readers sync.WaitGroup
	latencies := make([][]time.Duration, 4)
	statusErrors := make(chan error, 64)
	for r := 0; r < 4; r++ {
		readers.Add(1)
		go func(id int) {
			defer readers.Done()
			path := "/pointer.json"
			if id%2 == 1 {
				path = "/bootstrap"
			}
			for {
				select {
				case <-stopReaders:
					return
				default:
				}
				start := time.Now()
				resp, err := client.Get(env.publicServer.URL + path)
				if err != nil {
					statusErrors <- err
					return
				}
				_ = resp.Body.Close()
				latencies[id] = append(latencies[id], time.Since(start))
				if resp.StatusCode != http.StatusOK {
					statusErrors <- fmt.Errorf("%s returned HTTP %d", path, resp.StatusCode)
					return
				}
			}
		}(r)
	}

	writer.Wait()
	time.Sleep(2 * time.Second) // keep reading while builds converge
	close(stopReaders)
	readers.Wait()
	close(statusErrors)
	for err := range statusErrors {
		require.NoError(t, err)
	}
	select {
	case err := <-errCh:
		require.NoError(t, err)
	default:
	}

	var all []time.Duration
	for _, l := range latencies {
		all = append(all, l...)
	}
	require.NotEmpty(t, all)
	require.Less(t, p95Duration(all), 10*time.Second, "p95 read latency under sustained publish")

	// Everything converges to the final high water once publishing stops.
	require.Eventually(t, func() bool {
		status, p, err := cmGetPointer(client, env.publicServer.URL)
		return err == nil && status == http.StatusOK && p.HighWaterSequence == finalSeq
	}, 60*time.Second, 50*time.Millisecond)
}

// TestPublicMirrorBootstrap_NewReaderRevalidatesOlderFlight proves a reader
// that observes a newer sequence/chain-hash or freshness cannot receive an
// older in-flight build's result merely because the withdrawal epoch matches.
func TestPublicMirrorBootstrap_NewReaderRevalidatesOlderFlight(t *testing.T) {
	t.Run("newer_sequence_and_chain_hash", func(t *testing.T) {
		env := newMirrorTestEnv(t)
		ctx := t.Context()

		var seq int64
		prevHash := cmSeedSummary(t, env, &seq)
		seq1 := seq

		captured1 := make(chan int64, 1)
		releaseFlight1 := make(chan struct{})
		var releaseOnce sync.Once
		closeRelease := func() { releaseOnce.Do(func() { close(releaseFlight1) }) }
		var captureOnce sync.Once
		env.mirror.afterBootstrapCapture = func(_ string, cap bootstrapSnapshotCapture) {
			captureOnce.Do(func() {
				captured1 <- cap.summary.HighWaterSequence
				<-releaseFlight1
			})
		}

		var waitCalls atomic.Int32
		reader2Joined := make(chan *bootstrapBuildFlight, 1)
		var firstFlight *bootstrapBuildFlight
		var flightMu sync.Mutex
		env.mirror.beforeBootstrapWait = func(_ string, flight *bootstrapBuildFlight) {
			n := waitCalls.Add(1)
			flightMu.Lock()
			if n == 1 {
				firstFlight = flight
			} else if n == 2 {
				reader2Joined <- flight
			}
			flightMu.Unlock()
		}

		type bootstrapResult struct {
			cached cachedBootstrapSnapshot
			err    error
		}
		var readersWG sync.WaitGroup
		t.Cleanup(func() {
			closeRelease()
			readersWG.Wait()
		})
		reader1Done := make(chan bootstrapResult, 1)
		readersWG.Add(1)
		go func() {
			defer readersWG.Done()
			cached, err := env.mirror.currentBootstrapCached(ctx, env.sourceID)
			reader1Done <- bootstrapResult{cached: cached, err: err}
		}()

		select {
		case gotSeq := <-captured1:
			require.Equal(t, seq1, gotSeq)
		case <-time.After(10 * time.Second):
			t.Fatal("flight 1 did not reach afterBootstrapCapture")
		}

		// Commit a newer batch while flight 1 is still encoding seq1.
		seq++
		rec2 := taskIndexTestResultRecord(t, seq, "assign-2", "task-alpha@1.0.0", "2026-12-19T13:00:00Z")
		batch2 := env.buildBatch([]models.PublicFeedRecord{rec2}, prevHash)
		_, accepted := env.sendIngest(batch2)
		require.True(t, accepted.Accepted)
		seq2 := seq

		// Start Reader 2 after batch2 committed: it observes seq2 and joins flight 1.
		reader2Done := make(chan bootstrapResult, 1)
		readersWG.Add(1)
		go func() {
			defer readersWG.Done()
			cached, err := env.mirror.currentBootstrapCached(ctx, env.sourceID)
			reader2Done <- bootstrapResult{cached: cached, err: err}
		}()

		select {
		case joined := <-reader2Joined:
			flightMu.Lock()
			require.Same(t, firstFlight, joined, "reader 2 must deterministically join older flight 1")
			flightMu.Unlock()
		case <-time.After(10 * time.Second):
			t.Fatal("reader 2 did not join flight 1")
		}

		closeRelease()

		res1 := <-reader1Done
		require.NoError(t, res1.err)
		assert.Equal(t, seq1, res1.cached.cursor.sequence)

		res2 := <-reader2Done
		require.NoError(t, res2.err)
		require.Equal(t, seq2, res2.cached.cursor.sequence, "reader 2 must not receive flight 1's older sequence")
		require.Equal(t, batch2.ContentHash, res2.cached.cursor.feedChainHash, "reader 2 must receive the newer chain hash")

		cachedSeq, ok := cmCachedSequence(env)
		require.True(t, ok)
		assert.Equal(t, seq2, cachedSeq, "bootstrapCache must hold the current sequence")
	})

	t.Run("newer_freshness", func(t *testing.T) {
		env := newMirrorTestEnv(t)
		ctx := t.Context()

		baseTime := time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)
		var nowMu sync.Mutex
		currentNow := baseTime
		env.mirror.now = func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			return currentNow
		}

		var seq int64
		cmSeedSummary(t, env, &seq)

		captured1 := make(chan models.CampaignFreshness, 1)
		releaseFlight1 := make(chan struct{})
		var releaseOnce sync.Once
		closeRelease := func() { releaseOnce.Do(func() { close(releaseFlight1) }) }
		var captureOnce sync.Once
		env.mirror.afterBootstrapCapture = func(_ string, cap bootstrapSnapshotCapture) {
			captureOnce.Do(func() {
				captured1 <- cap.freshness
				<-releaseFlight1
			})
		}

		var waitCalls atomic.Int32
		reader2Joined := make(chan struct{}, 1)
		env.mirror.beforeBootstrapWait = func(_ string, _ *bootstrapBuildFlight) {
			if waitCalls.Add(1) == 2 {
				reader2Joined <- struct{}{}
			}
		}

		type bootstrapResult struct {
			cached cachedBootstrapSnapshot
			err    error
		}
		var readersWG sync.WaitGroup
		t.Cleanup(func() {
			closeRelease()
			readersWG.Wait()
		})
		reader1Done := make(chan bootstrapResult, 1)
		readersWG.Add(1)
		go func() {
			defer readersWG.Done()
			cached, err := env.mirror.currentBootstrapCached(ctx, env.sourceID)
			reader1Done <- bootstrapResult{cached: cached, err: err}
		}()

		select {
		case gotFreshness := <-captured1:
			require.Equal(t, models.CampaignFreshnessActive, gotFreshness)
		case <-time.After(10 * time.Second):
			t.Fatal("flight 1 did not reach afterBootstrapCapture")
		}

		// Advance clock past freshnessDelayed while flight 1 is still running.
		nowMu.Lock()
		currentNow = baseTime.Add(env.mirror.freshnessDelayed + time.Second)
		nowMu.Unlock()

		reader2Done := make(chan bootstrapResult, 1)
		readersWG.Add(1)
		go func() {
			defer readersWG.Done()
			cached, err := env.mirror.currentBootstrapCached(ctx, env.sourceID)
			reader2Done <- bootstrapResult{cached: cached, err: err}
		}()

		select {
		case <-reader2Joined:
		case <-time.After(10 * time.Second):
			t.Fatal("reader 2 did not join flight 1")
		}

		closeRelease()

		res1 := <-reader1Done
		require.NoError(t, res1.err)
		assert.Equal(t, models.CampaignFreshnessDelayed, res1.cached.cursor.freshness)

		res2 := <-reader2Done
		require.NoError(t, res2.err)
		assert.Equal(t, models.CampaignFreshnessDelayed, res2.cached.cursor.freshness, "reader 2 must not receive flight 1's stale active freshness")
	})
}

// TestPublicMirrorBootstrap_InvalidationCancelsFlight proves proof and dataset
// invalidation cancel the obsolete build context, mark the flight obsolete,
// wake/retry waiting readers cleanly, and record no failure backoff.
func TestPublicMirrorBootstrap_InvalidationCancelsFlight(t *testing.T) {
	for _, kind := range []string{"proof_withdrawal", "dataset_withdrawal"} {
		t.Run(kind, func(t *testing.T) {
			env := newMirrorTestEnv(t)
			ctx := t.Context()

			var seq int64
			cmSeedSummary(t, env, &seq)

			bundleBody := []byte("bundle-bytes")
			bundleEntry := makeTestCatalogEntry("run-1"+constants.PublicRunBundleFilenameSuffix, bundleBody)
			seg1 := makeTestSegment(env, 1, constants.PublicFeedZeroHashHex, []models.PublicProofCatalogEntry{bundleEntry}, nil)
			require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
				SourceID:  env.sourceID,
				Segment:   &seg1,
				Artifacts: []models.PublicProofIngestArtifact{{ArtifactID: bundleEntry.ArtifactID, Content: bundleBody}},
			}))

			flight1Started := make(chan context.Context, 1)
			flight1CtxCanceled := make(chan error, 1)
			var startOnce sync.Once
			env.mirror.onBootstrapBuildStart = func(_ string, buildCtx context.Context, _, layoutEpoch uint64) {
				if layoutEpoch == 0 {
					startOnce.Do(func() {
						flight1Started <- buildCtx
						<-buildCtx.Done()
						flight1CtxCanceled <- buildCtx.Err()
					})
				}
			}

			readerWaiting := make(chan *bootstrapBuildFlight, 1)
			var waitOnce sync.Once
			env.mirror.beforeBootstrapWait = func(_ string, flight *bootstrapBuildFlight) {
				waitOnce.Do(func() {
					readerWaiting <- flight
				})
			}

			type bootstrapResult struct {
				cached cachedBootstrapSnapshot
				err    error
			}
			readerCtx, cancelReader := context.WithCancel(ctx)
			readerDone := make(chan bootstrapResult, 1)
			var readerWG sync.WaitGroup
			readerWG.Add(1)
			t.Cleanup(func() {
				cancelReader()
				readerWG.Wait()
			})
			go func() {
				defer readerWG.Done()
				cached, err := env.mirror.currentBootstrapCached(readerCtx, env.sourceID)
				readerDone <- bootstrapResult{cached: cached, err: err}
			}()

			var flight1Ctx context.Context
			select {
			case flight1Ctx = <-flight1Started:
			case <-time.After(10 * time.Second):
				t.Fatal("flight 1 did not start")
			}
			var flight1 *bootstrapBuildFlight
			select {
			case flight1 = <-readerWaiting:
			case <-time.After(10 * time.Second):
				t.Fatal("reader did not enter wait")
			}
			require.NoError(t, flight1Ctx.Err())

			// Trigger invalidation while flight 1 is running and reader is waiting.
			if kind == "proof_withdrawal" {
				seg2 := makeTestSegment(env, 2, seg1.ProofRootSHA256, nil, []string{bundleEntry.ArtifactID})
				require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
					SourceID: env.sourceID,
					Segment:  &seg2,
				}))
			} else {
				require.NoError(t, env.mirror.WithdrawCampaignDataset(ctx, "run-1"))
			}

			// Obsolete flight's build context must be cancelled immediately.
			select {
			case cancelErr := <-flight1CtxCanceled:
				require.ErrorIs(t, cancelErr, context.Canceled)
			case <-time.After(10 * time.Second):
				t.Fatal("invalidation did not cancel obsolete flight context")
			}
			require.True(t, flight1.obsolete.Load())

			// Waiting reader must retry and receive a valid post-invalidation snapshot.
			res := <-readerDone
			require.NoError(t, res.err)
			assert.Equal(t, uint64(1), res.cached.cursor.layoutEpoch)

			// Obsolete cancellation must never populate failure backoff state.
			env.mirror.bootstrapBuildMu.Lock()
			failure := env.mirror.bootstrapFailures[env.sourceID]
			env.mirror.bootstrapBuildMu.Unlock()
			assert.Zero(t, failure.consecutive, "obsolete flight cancellation must not record failure backoff")
		})
	}
}

// TestPublicMirrorBootstrap_ObsoleteFlightCannotPublishBackoff proves an
// obsolete goroutine can neither increment nor clear a newer flight's failure
// backoff state.
func TestPublicMirrorBootstrap_ObsoleteFlightCannotPublishBackoff(t *testing.T) {
	t.Run("obsolete_failing_flight_cannot_increment_backoff", func(t *testing.T) {
		env := newMirrorTestEnv(t)
		ctx := t.Context()

		var seq int64
		cmSeedSummary(t, env, &seq)

		bundleBody := []byte("bundle-bytes")
		bundleEntry := makeTestCatalogEntry("run-1"+constants.PublicRunBundleFilenameSuffix, bundleBody)
		seg1 := makeTestSegment(env, 1, constants.PublicFeedZeroHashHex, []models.PublicProofCatalogEntry{bundleEntry}, nil)
		require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
			SourceID:  env.sourceID,
			Segment:   &seg1,
			Artifacts: []models.PublicProofIngestArtifact{{ArtifactID: bundleEntry.ArtifactID, Content: bundleBody}},
		}))

		flight1Started := make(chan struct{}, 1)
		flight1Completing := make(chan error, 1)
		releaseFlight1Complete := make(chan struct{})
		var releaseOnce sync.Once
		closeRelease := func() { releaseOnce.Do(func() { close(releaseFlight1Complete) }) }
		t.Cleanup(closeRelease)
		env.mirror.onBootstrapBuildStart = func(_ string, buildCtx context.Context, _, layoutEpoch uint64) {
			if layoutEpoch == 0 {
				flight1Started <- struct{}{}
				<-buildCtx.Done()
			}
		}
		env.mirror.beforeBootstrapFlightComplete = func(_ string, _, layoutEpoch uint64, buildErr error) {
			if layoutEpoch == 0 {
				flight1Completing <- buildErr
				<-releaseFlight1Complete
			}
		}

		env.mirror.writeMu.Lock()
		env.mirror.bootstrapBuildMu.Lock()
		flight1 := env.mirror.startBootstrapFlightLocked(env.sourceID, 0, 0)
		env.mirror.bootstrapBuildMu.Unlock()
		env.mirror.writeMu.Unlock()
		require.NotNil(t, flight1)

		select {
		case <-flight1Started:
		case <-time.After(10 * time.Second):
			t.Fatal("flight 1 did not start")
		}

		// Proof withdrawal invalidates flight 1 (causing it to fail with context.Canceled).
		seg2 := makeTestSegment(env, 2, seg1.ProofRootSHA256, nil, []string{bundleEntry.ArtifactID})
		require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
			SourceID: env.sourceID,
			Segment:  &seg2,
		}))

		select {
		case buildErr := <-flight1Completing:
			require.Error(t, buildErr)
		case <-time.After(10 * time.Second):
			t.Fatal("flight 1 did not reach beforeBootstrapFlightComplete")
		}

		// Meanwhile, a newer healthy build at layoutEpoch=1 succeeds.
		cached, err := env.mirror.currentBootstrapCached(ctx, env.sourceID)
		require.NoError(t, err)
		require.Equal(t, uint64(1), cached.cursor.layoutEpoch)

		// Release obsolete failing flight 1; it must not write failure backoff.
		closeRelease()
		select {
		case <-flight1.done:
		case <-time.After(10 * time.Second):
			t.Fatal("flight 1 did not finish")
		}

		env.mirror.bootstrapBuildMu.Lock()
		failure, hasFailure := env.mirror.bootstrapFailures[env.sourceID]
		env.mirror.bootstrapBuildMu.Unlock()
		assert.False(t, hasFailure, "obsolete failing flight must not publish backoff state")
		assert.Zero(t, failure.consecutive)
	})

	t.Run("obsolete_succeeding_flight_cannot_clear_newer_backoff", func(t *testing.T) {
		env := newMirrorTestEnv(t)
		ctx := t.Context()

		var seq int64
		cmSeedSummary(t, env, &seq)

		bundleBody := []byte("bundle-bytes")
		bundleEntry := makeTestCatalogEntry("run-1"+constants.PublicRunBundleFilenameSuffix, bundleBody)
		seg1 := makeTestSegment(env, 1, constants.PublicFeedZeroHashHex, []models.PublicProofCatalogEntry{bundleEntry}, nil)
		require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
			SourceID:  env.sourceID,
			Segment:   &seg1,
			Artifacts: []models.PublicProofIngestArtifact{{ArtifactID: bundleEntry.ArtifactID, Content: bundleBody}},
		}))

		flight1Ready := make(chan error, 1)
		releaseFlight1Complete := make(chan struct{})
		var releaseOnce sync.Once
		closeRelease := func() { releaseOnce.Do(func() { close(releaseFlight1Complete) }) }
		t.Cleanup(closeRelease)
		env.mirror.beforeBootstrapFlightComplete = func(_ string, _, layoutEpoch uint64, buildErr error) {
			if layoutEpoch == 0 {
				flight1Ready <- buildErr
				<-releaseFlight1Complete
			}
		}

		env.mirror.writeMu.Lock()
		env.mirror.bootstrapBuildMu.Lock()
		flight1 := env.mirror.startBootstrapFlightLocked(env.sourceID, 0, 0)
		env.mirror.bootstrapBuildMu.Unlock()
		env.mirror.writeMu.Unlock()
		require.NotNil(t, flight1)

		// Wait until flight 1 has SUCCEEDED and is paused right before locking bootstrapBuildMu.
		select {
		case buildErr := <-flight1Ready:
			require.NoError(t, buildErr)
		case <-time.After(10 * time.Second):
			t.Fatal("flight 1 did not reach beforeBootstrapFlightComplete")
		}

		// Invalidate layout so flight 1 becomes obsolete, then seed a newer
		// flight's failure backoff (by closing the store and running a failing build).
		seg2 := makeTestSegment(env, 2, seg1.ProofRootSHA256, nil, []string{bundleEntry.ArtifactID})
		require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
			SourceID: env.sourceID,
			Segment:  &seg2,
		}))
		// Clear snapshotIndex and close the store so the newer build at layoutEpoch=1 fails.
		env.mirror.writeMu.Lock()
		env.mirror.snapshotIndex = nil
		env.mirror.writeMu.Unlock()
		require.NoError(t, env.store.Close())

		_, err := env.mirror.currentBootstrapCached(ctx, env.sourceID)
		require.Error(t, err)

		env.mirror.bootstrapBuildMu.Lock()
		beforeRelease := env.mirror.bootstrapFailures[env.sourceID]
		env.mirror.bootstrapBuildMu.Unlock()
		require.Equal(t, 1, beforeRelease.consecutive)
		require.Error(t, beforeRelease.lastErr)

		// Release obsolete succeeding flight 1; it must NOT clear the newer failure backoff.
		closeRelease()
		select {
		case <-flight1.done:
		case <-time.After(10 * time.Second):
			t.Fatal("flight 1 did not finish")
		}

		env.mirror.bootstrapBuildMu.Lock()
		afterRelease := env.mirror.bootstrapFailures[env.sourceID]
		env.mirror.bootstrapBuildMu.Unlock()
		require.Equal(t, 1, afterRelease.consecutive, "obsolete succeeding flight must not clear newer backoff state")
		require.True(t, errors.Is(afterRelease.lastErr, beforeRelease.lastErr))
	})
}

// TestPublicMirrorBootstrap_FinalDeltaRoundReanchors proves that when
// publishing stops during the PublicMirrorBootstrapMaxConvergeRounds-th (16th)
// delta stream, the final anchor check still installs a coherent snapshot
// without starting a 17th delta or restarting the cold seed.
func TestPublicMirrorBootstrap_FinalDeltaRoundReanchors(t *testing.T) {
	env := newMirrorTestEnv(t)
	ctx := t.Context()

	var seq int64
	prevHash := cmSeedSummary(t, env, &seq)
	prevHash = cmSeedResults(t, env, &seq, prevHash, 10)

	// Pre-build exactly PublicMirrorBootstrapMaxConvergeRounds batches:
	// - batches[0] is ingested right after the cold seed (triggering delta #1).
	// - batches[1..15] are ingested after deltas #1..#15 (triggering deltas #2..#16).
	// - Nothing is ingested after delta #16, so the final anchor at round==16
	//   must observe HighWaterSequence == covered and install the index.
	batches := cmBuildChainedBatches(t, env, &seq, prevHash, constants.PublicMirrorBootstrapMaxConvergeRounds, 1)
	finalSeq := seq

	var coldSeeds atomic.Int64
	var deltaRounds atomic.Int64
	var postErr error
	env.mirror.afterColdSeed = func(_ string, _ int64) {
		if coldSeeds.Add(1) == 1 {
			if err := cmPostBatch(env, batches[0]); err != nil {
				postErr = err
			}
		}
	}
	env.mirror.afterDeltaRound = func(_ string, round int, _ int64) {
		deltaRounds.Add(1)
		if round < constants.PublicMirrorBootstrapMaxConvergeRounds {
			if err := cmPostBatch(env, batches[round]); err != nil {
				postErr = err
			}
		}
	}

	cached, err := env.mirror.currentBootstrapCached(ctx, env.sourceID)
	require.NoError(t, err)
	require.NoError(t, postErr)
	require.Equal(t, finalSeq, cached.cursor.sequence)
	require.Equal(t, int64(1), coldSeeds.Load(), "final anchor must converge in one cold seed without restarting")
	require.Equal(t, int64(constants.PublicMirrorBootstrapMaxConvergeRounds), deltaRounds.Load(), "must run exactly 16 delta rounds without starting a 17th")

	env.mirror.writeMu.Lock()
	idx := env.mirror.snapshotIndex[env.sourceID]
	env.mirror.writeMu.Unlock()
	require.NotNil(t, idx, "snapshot index must be installed by the final anchor")
	require.Equal(t, finalSeq, idx.sequence)
}

//go:build integration

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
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

func TestPublicMirrorBootstrapIndex_ConcurrentWritesAndReadsStayCoherent(t *testing.T) {
	env := newMirrorTestEnv(t)
	env.mirror.anonymousRateMax = 100000
	client := layoutClient(t)

	// Seed an initial batch containing both an active evaluation summary and an
	// assignment result projection so both nonResults and taskCandidates are exercised.
	prevHash := constants.PublicFeedZeroHashHex
	var seq int64
	ingestOne := func(records []models.PublicFeedRecord) {
		batch := env.buildBatch(records, prevHash)
		_, accepted := env.sendIngest(batch)
		require.True(t, accepted.Accepted)
		prevHash = batch.ContentHash
	}

	makeResult := func(s int64, assignmentID, scenarioID string) models.PublicFeedRecord {
		completedAt := time.Date(2026, 12, 18, 12, 0, int(s%60), 0, time.UTC).Format(time.RFC3339Nano)
		return taskIndexTestResultRecord(t, s, assignmentID, scenarioID, completedAt)
	}

	seq++
	summaryRec := env.makeRecord(seq, models.NewPublicFeedObject(map[string]string{
		"kind":            "evaluation_summary",
		"dataset_id":      campaignMirrorDatasetID("run-1"),
		"run_id":          "run-1",
		"lifecycle_state": string(models.RunLifecycleStatusRunning),
		"release":         "v1.15.1",
		"release_basis":   constants.ReleaseBasisRecorded,
		"schema_version":  "1.18.0",
	}))
	seq++
	resRec := makeResult(seq, "assign-0", "task-alpha@1.0.0")
	ingestOne([]models.PublicFeedRecord{summaryRec, resRec})

	// Warm the in-memory index and bootstrap cache.
	resp, body := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var firstPointer models.PublicFeedPointer
	require.NoError(t, json.Unmarshal(body, &firstPointer))
	require.Equal(t, int64(2), firstPointer.HighWaterSequence)
	require.True(t, firstPointer.Active)

	// Hammer /pointer.json and /bootstrap concurrently while ingesting additional
	// batches; verify zero 5xx errors and no race conditions.
	var wg sync.WaitGroup
	errCh := make(chan error, 64)
	stopReaders := make(chan struct{})
	for reader := 0; reader < 6; reader++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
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
				r, err := client.Get(env.publicServer.URL + path)
				if err != nil {
					errCh <- err
					return
				}
				_ = r.Body.Close()
				if r.StatusCode != http.StatusOK {
					errCh <- fmt.Errorf("%s returned HTTP %d", path, r.StatusCode)
					return
				}
			}
		}(reader)
	}

	for i := 1; i <= 15; i++ {
		seq++
		rec := makeResult(seq, fmt.Sprintf("assign-%d", i), "task-alpha@1.0.0")
		ingestOne([]models.PublicFeedRecord{rec})
	}
	close(stopReaders)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}

	// Verify final bootstrap reflects the exact final high-water sequence and
	// bounded task index without needing a cold SQLite scan.
	resp, body = layoutGet(t, client, env.publicServer.URL, "/bootstrap")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var bootstrap models.PublicFeedBootstrap
	require.NoError(t, json.Unmarshal(body, &bootstrap))
	assert.Equal(t, seq, bootstrap.Snapshot.HighWaterSequence)
	require.Len(t, bootstrap.TaskIndex, 1)
	assert.Equal(t, "task-alpha", bootstrap.TaskIndex[0].TaskID)
	assert.Len(t, bootstrap.TaskIndex[0].Results, constants.PublicTaskIndexResultLimit)

	// Verify dataset withdrawal immediately clears snapshotIndex, bootstrapCache,
	// and any stale in-flight singleflight build so post-withdrawal callers never
	// receive withdrawn projections or a 500 pointer error.
	env.mirror.writeMu.Lock()
	feedEpoch := env.mirror.layout.feedWithdrawalVersion
	layoutEpoch := env.mirror.layout.readModelWithdrawalVersion
	env.mirror.writeMu.Unlock()
	env.mirror.bootstrapBuildMu.Lock()
	staleFlight := &bootstrapBuildFlight{
		done:        make(chan struct{}),
		feedEpoch:   feedEpoch,
		layoutEpoch: layoutEpoch,
		cached: cachedBootstrapSnapshot{
			cursor: bootstrapCursor{
				sourceID:    env.sourceID,
				sequence:    seq,
				feedEpoch:   feedEpoch,
				layoutEpoch: layoutEpoch,
			},
		},
	}
	close(staleFlight.done)
	if env.mirror.bootstrapBuilds == nil {
		env.mirror.bootstrapBuilds = make(map[string]*bootstrapBuildFlight)
	}
	env.mirror.bootstrapBuilds[env.sourceID] = staleFlight
	env.mirror.bootstrapBuildMu.Unlock()

	err := env.mirror.WithdrawCampaignDataset(t.Context(), "run-1")
	require.NoError(t, err)
	resp, body = layoutGet(t, client, env.publicServer.URL, "/bootstrap")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var afterWithdraw models.PublicFeedBootstrap
	require.NoError(t, json.Unmarshal(body, &afterWithdraw))
	assert.Empty(t, afterWithdraw.TaskIndex)
	assert.Empty(t, afterWithdraw.RecentProjections)

	resp, body = layoutGet(t, client, env.publicServer.URL, "/pointer.json")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var afterPointer models.PublicFeedPointer
	require.NoError(t, json.Unmarshal(body, &afterPointer))
	assert.False(t, afterPointer.Active)
}

func TestPublicMirrorBootstrapIndex_IncrementalWithdrawalMatchesColdSeed(t *testing.T) {
	env := newMirrorTestEnv(t)
	client := layoutClient(t)
	ctx := t.Context()

	makeSummary := func(seq int64, runID string) models.PublicFeedRecord {
		return env.makeRecord(seq, models.NewPublicFeedObject(map[string]string{
			"kind":            "evaluation_summary",
			"dataset_id":      campaignMirrorDatasetID(runID),
			"run_id":          runID,
			"lifecycle_state": string(models.RunLifecycleStatusCompleted),
			"release":         "v1.19.0",
			"release_basis":   constants.ReleaseBasisRecorded,
			"schema_version":  "1.18.0",
		}))
	}
	makeResult := func(seq int64, runID, assignID, scenarioID string) models.PublicFeedRecord {
		body, err := json.Marshal(taskIndexTestEnvelope{
			SchemaVersion:  "1.0.0",
			MessageType:    publicSnapshotAssignmentResultKind,
			IdempotencyKey: runID + ":" + assignID,
			Record: publicAssignmentResultWire{
				RunID:           runID,
				AssignmentID:    assignID,
				ScenarioID:      scenarioID,
				LifecycleStatus: "EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED",
				SummaryStatus:   "EVALUATION_VERDICT_STATUS_PASS",
				CompletedAt:     fmt.Sprintf("2026-12-29T12:00:%02dZ", seq%60),
			},
		})
		require.NoError(t, err)
		return taskIndexTestRawRecord(seq, body)
	}

	batch := env.buildBatch([]models.PublicFeedRecord{
		makeSummary(1, "run-keep"),
		makeResult(2, "run-keep", "assign-keep", "task-alpha@1.0.0"),
		makeSummary(3, "run-drop"),
		makeResult(4, "run-drop", "assign-drop", "task-alpha@1.0.0"),
	}, constants.PublicFeedZeroHashHex)
	_, accepted := env.sendIngest(batch)
	require.True(t, accepted.Accepted)

	// Warm the in-memory snapshot index.
	resp, _ := layoutGet(t, client, env.publicServer.URL, "/bootstrap")
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var coldSeeds atomic.Int64
	env.mirror.afterColdSeed = func(_ string, _ int64) {
		coldSeeds.Add(1)
	}

	// Withdraw run-drop: must prune in-memory with zero cold seeds while keeping run-keep.
	require.NoError(t, env.mirror.WithdrawCampaignDataset(ctx, "run-drop"))
	resp, bodyIncremental := layoutGet(t, client, env.publicServer.URL, "/bootstrap")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, int64(0), coldSeeds.Load())

	var incBootstrap models.PublicFeedBootstrap
	require.NoError(t, json.Unmarshal(bodyIncremental, &incBootstrap))
	require.Len(t, incBootstrap.RecentProjections, 1)
	runID, _ := incBootstrap.RecentProjections[0].StringField("run_id")
	assert.Equal(t, "run-keep", runID)
	require.Len(t, incBootstrap.TaskIndex, 1)
	require.Len(t, incBootstrap.TaskIndex[0].Results, 1)
	assert.Equal(t, "run-keep", incBootstrap.TaskIndex[0].Results[0].RunID)

	// Force a cold seed from SQLite and verify identical projections and task index.
	env.mirror.writeMu.Lock()
	env.mirror.snapshotIndex = nil
	env.mirror.bootstrapCache = nil
	env.mirror.writeMu.Unlock()

	resp, bodyCold := layoutGet(t, client, env.publicServer.URL, "/bootstrap")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, int64(1), coldSeeds.Load())

	var coldBootstrap models.PublicFeedBootstrap
	require.NoError(t, json.Unmarshal(bodyCold, &coldBootstrap))
	assert.Equal(t, incBootstrap.RecentProjections, coldBootstrap.RecentProjections)
	assert.Equal(t, incBootstrap.TaskIndex, coldBootstrap.TaskIndex)
	assert.Equal(t, incBootstrap.DetailReleaseSeries, coldBootstrap.DetailReleaseSeries)
}

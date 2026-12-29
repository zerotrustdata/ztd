//go:build integration

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// layoutResponse is the status and headers of one layout GET; the body is already read and closed.
type layoutResponse struct {
	StatusCode int
	Header     http.Header
}

// layoutGet performs an anonymous GET and returns the stored response bytes.
// Transparent decompression is off, so Content-Encoding bodies stay gzipped.
func layoutGet(t *testing.T, client *http.Client, baseURL, path string) (layoutResponse, []byte) {
	t.Helper()
	response, err := client.Get(baseURL + path)
	require.NoError(t, err)
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	return layoutResponse{StatusCode: response.StatusCode, Header: response.Header}, body
}

// layoutClient returns a client that never adds Accept-Encoding or unpacks a
// Content-Encoding body, so tests compare the bytes the mirror served.
func layoutClient(t *testing.T) *http.Client {
	t.Helper()
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	t.Cleanup(client.CloseIdleConnections)
	return client
}

// gunzipLayout decodes one gzip body the mirror served.
func gunzipLayout(t *testing.T, body []byte) []byte {
	t.Helper()
	reader, err := gzip.NewReader(bytes.NewReader(body))
	require.NoError(t, err)
	plain, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	return plain
}

// layoutProjection builds a projection record with a dataset per sequence.
func layoutProjection(env *mirrorTestEnv, sequence int64) models.PublicFeedRecord {
	return env.makeRecord(sequence, models.NewPublicFeedObject(map[string]string{
		"kind":           "catalog_snapshot",
		"dataset_id":     fmt.Sprintf("ds-layout-%d", sequence),
		"schema_version": "1.0.0",
	}))
}

func TestPublicMirrorLayout_PointerNamesServedReadModel(t *testing.T) {
	env := newMirrorTestEnv(t)
	client := layoutClient(t)
	records := []models.PublicFeedRecord{
		env.makeRecord(1, models.NewPublicFeedObject(map[string]string{
			"kind":            "evaluation_summary",
			"dataset_id":      campaignMirrorDatasetID("run-1"),
			"run_id":          "run-1",
			"lifecycle_state": string(models.RunLifecycleStatusRunning),
			"schema_version":  "1.5.0",
		})),
	}
	_, accepted := env.sendIngest(env.buildBatch(records, constants.PublicFeedZeroHashHex))
	require.True(t, accepted.Accepted)

	pointerResponse, pointerBody := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
	require.Equal(t, http.StatusOK, pointerResponse.StatusCode)
	assert.Equal(t, constants.HeaderValueApplicationJSON, pointerResponse.Header.Get(constants.HeaderContentType))
	assert.Equal(t, constants.PublicLayoutCachePointer, pointerResponse.Header.Get(constants.HeaderCacheControl))
	assert.Equal(t, "*", pointerResponse.Header.Get(constants.HeaderAccessControlAllowOrigin))
	var pointer models.PublicFeedPointer
	require.NoError(t, json.Unmarshal(pointerBody, &pointer))
	assert.Equal(t, constants.PublicFeedPointerSchemaVersion, pointer.SchemaVersion)
	assert.Equal(t, env.sourceID, pointer.SourceID)
	assert.Equal(t, int64(1), pointer.HighWaterSequence)
	assert.Equal(t, int64(1), pointer.HistoryFirstSequence)
	assert.True(t, pointer.Active, "a running evaluation summary marks the pointer active")
	assert.NotContains(t, string(pointerBody), "proof_")

	readModelResponse, readModelBody := layoutGet(t, client, env.publicServer.URL, "/read-model/"+pointer.ReadModelSHA256+".json.gz")
	require.Equal(t, http.StatusOK, readModelResponse.StatusCode)
	assert.Equal(t, constants.HeaderValueApplicationJSON, readModelResponse.Header.Get(constants.HeaderContentType))
	assert.Equal(t, "gzip", readModelResponse.Header.Get("Content-Encoding"))
	assert.Equal(t, constants.PublicLayoutCacheImmutable, readModelResponse.Header.Get(constants.HeaderCacheControl))
	plain := gunzipLayout(t, readModelBody)
	digest := sha256.Sum256(plain)
	assert.Equal(t, pointer.ReadModelSHA256, hex.EncodeToString(digest[:]))

	_, bootstrapBody := layoutGet(t, client, env.publicServer.URL, "/bootstrap?source="+env.sourceID)
	assert.Equal(t, bootstrapBody, plain, "the read model is the bootstrap bytes")
}

func TestPublicMirrorLayout_AdvertisedReadModelSurvivesIngest(t *testing.T) {
	env := newMirrorTestEnv(t)
	client := layoutClient(t)
	first := env.buildBatch([]models.PublicFeedRecord{layoutProjection(env, 1)}, constants.PublicFeedZeroHashHex)
	_, accepted := env.sendIngest(first)
	require.True(t, accepted.Accepted)
	_, body := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
	var pointer models.PublicFeedPointer
	require.NoError(t, json.Unmarshal(body, &pointer))

	// A publisher can accept another batch between the browser's pointer and
	// read-model requests. The advertised digest must still be downloadable.
	second := env.buildBatch([]models.PublicFeedRecord{layoutProjection(env, 2)}, first.ContentHash)
	_, accepted = env.sendIngest(second)
	require.True(t, accepted.Accepted)
	path := "/read-model/" + pointer.ReadModelSHA256 + ".json.gz"
	response, body := layoutGet(t, client, env.publicServer.URL, path)
	require.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, pointer.ReadModelSHA256, models.SHA256Hex(gunzipLayout(t, body)))
	original := bytes.Clone(body)

	_, body = layoutGet(t, client, env.publicServer.URL, "/pointer.json")
	var current models.PublicFeedPointer
	require.NoError(t, json.Unmarshal(body, &current))
	require.NotEqual(t, pointer.ReadModelSHA256, current.ReadModelSHA256)
	response, body = layoutGet(t, client, env.publicServer.URL, path)
	require.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, original, body, "another reader's newer pointer must not invalidate an in-flight download")

	response, _ = layoutGet(t, client, env.publicServer.URL, path+"?source=another-source")
	assert.Equal(t, http.StatusNotFound, response.StatusCode, "retained objects stay source-scoped")
}

func TestPublicMirrorLayout_WithdrawalInvalidatesRetainedReadModels(t *testing.T) {
	for _, kind := range []string{"dataset", "artifact"} {
		t.Run(kind, func(t *testing.T) {
			env := newMirrorTestEnv(t)
			client := layoutClient(t)
			ctx := t.Context()
			batch := env.buildBatch([]models.PublicFeedRecord{env.makeRecord(1, models.NewPublicFeedObject(map[string]string{
				"kind": "evaluation_summary", "dataset_id": campaignMirrorDatasetID("run-1"),
				"run_id": "run-1", "schema_version": "1.5.0",
			}))}, constants.PublicFeedZeroHashHex)
			_, accepted := env.sendIngest(batch)
			require.True(t, accepted.Accepted)
			content := []byte("fixture")
			entry := makeTestCatalogEntry("scenario-test.input.json", content)
			segment := makeTestSegment(env, 1, constants.PublicFeedZeroHashHex, []models.PublicProofCatalogEntry{entry}, nil)
			require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
				SourceID: env.sourceID, Segment: &segment,
				Artifacts: []models.PublicProofIngestArtifact{{ArtifactID: entry.ArtifactID, Content: content}},
			}))
			_, body := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
			var pointer models.PublicFeedPointer
			require.NoError(t, json.Unmarshal(body, &pointer))

			if kind == "dataset" {
				require.NoError(t, env.mirror.WithdrawCampaignDataset(ctx, "run-1"))
			} else {
				withdrawal := makeTestSegment(env, 2, segment.ProofRootSHA256, nil, []string{entry.ArtifactID})
				require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{SourceID: env.sourceID, Segment: &withdrawal}))
			}
			response, _ := layoutGet(t, client, env.publicServer.URL, "/read-model/"+pointer.ReadModelSHA256+".json.gz")
			assert.Equal(t, http.StatusNotFound, response.StatusCode, "withdrawals leave no retention grace")
			_, body = layoutGet(t, client, env.publicServer.URL, "/pointer.json")
			var current models.PublicFeedPointer
			require.NoError(t, json.Unmarshal(body, &current))
			require.NotEqual(t, pointer.ReadModelSHA256, current.ReadModelSHA256)
			response, body = layoutGet(t, client, env.publicServer.URL, "/read-model/"+current.ReadModelSHA256+".json.gz")
			require.Equal(t, http.StatusOK, response.StatusCode)
			assert.Equal(t, current.ReadModelSHA256, models.SHA256Hex(gunzipLayout(t, body)))
		})
	}
}

func TestPublicMirrorLayout_ProofInvalidationRetainsFeedIndex(t *testing.T) {
	for _, trigger := range []string{"proof_withdrawal_segment", "legacy_full_manifest"} {
		t.Run(trigger, func(t *testing.T) {
			env := newMirrorTestEnv(t)
			client := layoutClient(t)
			ctx := t.Context()

			batch := env.buildBatch([]models.PublicFeedRecord{
				env.makeRecord(1, models.NewPublicFeedObject(map[string]string{
					"kind":            "evaluation_summary",
					"dataset_id":      campaignMirrorDatasetID("run-1"),
					"run_id":          "run-1",
					"lifecycle_state": string(models.RunLifecycleStatusCompleted),
					"release":         "v1.16.0",
					"release_basis":   constants.ReleaseBasisRecorded,
					"schema_version":  "1.18.0",
				})),
				taskIndexTestResultRecord(t, 2, "assign-1", "task-alpha@1.0.0", "2026-12-19T12:00:00Z"),
			}, constants.PublicFeedZeroHashHex)
			_, accepted := env.sendIngest(batch)
			require.True(t, accepted.Accepted)

			bundleBody := []byte("gzipped run bundle")
			bundleEntry := makeTestCatalogEntry("run-1"+constants.PublicRunBundleFilenameSuffix, bundleBody)
			var segment models.PublicProofManifestSegment
			if trigger == "proof_withdrawal_segment" {
				segment = makeTestSegment(env, 1, constants.PublicFeedZeroHashHex, []models.PublicProofCatalogEntry{bundleEntry}, nil)
				require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
					SourceID: env.sourceID,
					Segment:  &segment,
					Artifacts: []models.PublicProofIngestArtifact{
						{ArtifactID: bundleEntry.ArtifactID, Content: bundleBody},
					},
				}))
			} else {
				req := env.makeProofIngestRequest(bundleEntry.Filename, bundleBody)
				require.NoError(t, env.mirror.storeProofPackage(ctx, req))
			}

			// Warm the feed index, detail window, retained pointer/read model, and bootstrap cache.
			pointerResp, pointerBody := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
			require.Equal(t, http.StatusOK, pointerResp.StatusCode)
			var beforePointer models.PublicFeedPointer
			require.NoError(t, json.Unmarshal(pointerBody, &beforePointer))

			var coldSeeds atomic.Int64
			env.mirror.afterColdSeed = func(_ string, _ int64) {
				coldSeeds.Add(1)
			}

			env.mirror.writeMu.Lock()
			idxBefore := env.mirror.snapshotIndex[env.sourceID]
			detailBefore, detailBeforeOK := env.mirror.detailWindows[env.sourceID]
			_, cacheBeforeOK := env.mirror.bootstrapCache[env.sourceID]
			feedEpochBefore := env.mirror.layout.feedWithdrawalVersion
			layoutEpochBefore := env.mirror.layout.readModelWithdrawalVersion
			env.mirror.writeMu.Unlock()
			require.NotNil(t, idxBefore)
			require.True(t, detailBeforeOK)
			require.True(t, cacheBeforeOK)

			// Trigger proof-only invalidation.
			if trigger == "proof_withdrawal_segment" {
				withdrawal := makeTestSegment(env, 2, segment.ProofRootSHA256, nil, []string{bundleEntry.ArtifactID})
				require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
					SourceID: env.sourceID,
					Segment:  &withdrawal,
				}))
			} else {
				replacement := env.makeProofIngestRequest("scenario-replacement.input.json", []byte(`{"scenario_id":"new"}`))
				require.NoError(t, env.mirror.storeProofPackage(ctx, replacement))
			}

			// Feed epoch, snapshotIndex, and detail window must stay intact while
			// layout epoch advances and layout caches are cleared.
			env.mirror.writeMu.Lock()
			idxAfter := env.mirror.snapshotIndex[env.sourceID]
			detailAfter, detailAfterOK := env.mirror.detailWindows[env.sourceID]
			_, cacheAfterOK := env.mirror.bootstrapCache[env.sourceID]
			feedEpochAfter := env.mirror.layout.feedWithdrawalVersion
			layoutEpochAfter := env.mirror.layout.readModelWithdrawalVersion
			env.mirror.writeMu.Unlock()
			require.Same(t, idxBefore, idxAfter, "proof invalidation must retain the in-memory feed snapshot index")
			require.True(t, detailAfterOK, "proof invalidation must retain the cached detail window")
			require.Equal(t, detailBefore.feedEpoch, detailAfter.feedEpoch)
			require.Equal(t, feedEpochBefore, feedEpochAfter, "proof invalidation must not advance the feed epoch")
			require.Equal(t, layoutEpochBefore+1, layoutEpochAfter, "proof invalidation must advance the layout epoch")
			require.False(t, cacheAfterOK, "proof invalidation must clear bootstrap cache")

			// Old read model and removed artifact must be unavailable with no grace.
			oldReadModelResp, _ := layoutGet(t, client, env.publicServer.URL, "/read-model/"+beforePointer.ReadModelSHA256+".json.gz")
			assert.Equal(t, http.StatusNotFound, oldReadModelResp.StatusCode)
			withdrawnArtifactResp, _ := layoutGet(t, client, env.publicServer.URL, "/runs/"+bundleEntry.ArtifactID+".jsonl.gz")
			assert.Equal(t, http.StatusNotFound, withdrawnArtifactResp.StatusCode)

			// Subsequent pointer/bootstrap requests must serve fresh layout state
			// reusing the retained feed index without cold-seeding SQLite.
			afterPointerResp, afterPointerBody := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
			require.Equal(t, http.StatusOK, afterPointerResp.StatusCode)
			var afterPointer models.PublicFeedPointer
			require.NoError(t, json.Unmarshal(afterPointerBody, &afterPointer))
			require.NotEqual(t, beforePointer.ReadModelSHA256, afterPointer.ReadModelSHA256)

			newReadModelResp, newReadModelBody := layoutGet(t, client, env.publicServer.URL, "/read-model/"+afterPointer.ReadModelSHA256+".json.gz")
			require.Equal(t, http.StatusOK, newReadModelResp.StatusCode)
			assert.Equal(t, afterPointer.ReadModelSHA256, models.SHA256Hex(gunzipLayout(t, newReadModelBody)))

			bootstrapResp, bootstrapBody := layoutGet(t, client, env.publicServer.URL, "/bootstrap")
			require.Equal(t, http.StatusOK, bootstrapResp.StatusCode)
			var bootstrap models.PublicFeedBootstrap
			require.NoError(t, json.Unmarshal(bootstrapBody, &bootstrap))
			assert.Equal(t, int64(2), bootstrap.Snapshot.HighWaterSequence)
			require.Len(t, bootstrap.TaskIndex, 1)

			env.mirror.writeMu.Lock()
			idxPostRead := env.mirror.snapshotIndex[env.sourceID]
			env.mirror.writeMu.Unlock()
			require.Same(t, idxBefore, idxPostRead, "subsequent reads must reuse the retained feed index")
			assert.Equal(t, int64(0), coldSeeds.Load(), "proof invalidation must not trigger a SQLite cold seed")
		})
	}

	t.Run("entries_only_segment_preserves_epochs_and_caches", func(t *testing.T) {
		env := newMirrorTestEnv(t)
		client := layoutClient(t)
		ctx := t.Context()

		batch := env.buildBatch([]models.PublicFeedRecord{
			env.makeRecord(1, models.NewPublicFeedObject(map[string]string{
				"kind":            "evaluation_summary",
				"dataset_id":      campaignMirrorDatasetID("run-1"),
				"run_id":          "run-1",
				"lifecycle_state": string(models.RunLifecycleStatusCompleted),
				"release":         "v1.16.0",
				"release_basis":   constants.ReleaseBasisRecorded,
				"schema_version":  "1.18.0",
			})),
		}, constants.PublicFeedZeroHashHex)
		_, accepted := env.sendIngest(batch)
		require.True(t, accepted.Accepted)

		// Warm index, detail window, retained read model, and bootstrap cache.
		pointerResp, pointerBody := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
		require.Equal(t, http.StatusOK, pointerResp.StatusCode)
		var beforePointer models.PublicFeedPointer
		require.NoError(t, json.Unmarshal(pointerBody, &beforePointer))

		var coldSeeds atomic.Int64
		env.mirror.afterColdSeed = func(_ string, _ int64) {
			coldSeeds.Add(1)
		}

		env.mirror.writeMu.Lock()
		idxBefore := env.mirror.snapshotIndex[env.sourceID]
		feedEpochBefore := env.mirror.layout.feedWithdrawalVersion
		layoutEpochBefore := env.mirror.layout.readModelWithdrawalVersion
		env.mirror.writeMu.Unlock()

		// Ingest an entries-only proof segment (no withdrawals).
		fixtureBody := []byte(`{"scenario_id":"s1"}`)
		fixtureEntry := makeTestCatalogEntry("scenario-s1.input.json", fixtureBody)
		seg := makeTestSegment(env, 1, constants.PublicFeedZeroHashHex, []models.PublicProofCatalogEntry{fixtureEntry}, nil)
		require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
			SourceID:  env.sourceID,
			Segment:   &seg,
			Artifacts: []models.PublicProofIngestArtifact{{ArtifactID: fixtureEntry.ArtifactID, Content: fixtureBody}},
		}))

		// Both epochs and all caches must remain untouched.
		env.mirror.writeMu.Lock()
		assert.Same(t, idxBefore, env.mirror.snapshotIndex[env.sourceID])
		assert.Equal(t, feedEpochBefore, env.mirror.layout.feedWithdrawalVersion)
		assert.Equal(t, layoutEpochBefore, env.mirror.layout.readModelWithdrawalVersion)
		_, detailOK := env.mirror.detailWindows[env.sourceID]
		_, cacheOK := env.mirror.bootstrapCache[env.sourceID]
		retainedCount := len(env.mirror.layout.readModels)
		env.mirror.writeMu.Unlock()
		assert.True(t, detailOK)
		assert.True(t, cacheOK)
		assert.NotZero(t, retainedCount)

		// Previously advertised read model stays servable and pointer stays unchanged.
		rmResp, _ := layoutGet(t, client, env.publicServer.URL, "/read-model/"+beforePointer.ReadModelSHA256+".json.gz")
		assert.Equal(t, http.StatusOK, rmResp.StatusCode)
		afterResp, afterBody := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
		require.Equal(t, http.StatusOK, afterResp.StatusCode)
		var afterPointer models.PublicFeedPointer
		require.NoError(t, json.Unmarshal(afterBody, &afterPointer))
		assert.Equal(t, beforePointer.ReadModelSHA256, afterPointer.ReadModelSHA256)
		assert.Zero(t, coldSeeds.Load())
	})
}

func TestPublicMirrorLayout_DatasetWithdrawalInvalidatesFeedAndLayout(t *testing.T) {
	env := newMirrorTestEnv(t)
	client := layoutClient(t)
	ctx := t.Context()

	batch := env.buildBatch([]models.PublicFeedRecord{
		env.makeRecord(1, models.NewPublicFeedObject(map[string]string{
			"kind":            "evaluation_summary",
			"dataset_id":      campaignMirrorDatasetID("run-1"),
			"run_id":          "run-1",
			"lifecycle_state": string(models.RunLifecycleStatusRunning),
			"release":         "v1.16.0",
			"release_basis":   constants.ReleaseBasisRecorded,
			"schema_version":  "1.18.0",
		})),
		taskIndexTestResultRecord(t, 2, "assign-1", "task-alpha@1.0.0", "2026-12-19T12:00:00Z"),
	}, constants.PublicFeedZeroHashHex)
	_, accepted := env.sendIngest(batch)
	require.True(t, accepted.Accepted)

	// Warm feed index, detail window, retained read model, and bootstrap cache.
	pointerResp, pointerBody := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
	require.Equal(t, http.StatusOK, pointerResp.StatusCode)
	var beforePointer models.PublicFeedPointer
	require.NoError(t, json.Unmarshal(pointerBody, &beforePointer))

	// Open an anonymous SSE stream to confirm dataset withdrawal still triggers
	// the withdrawal resync snapshot event.
	sseCtx, sseCancel := context.WithTimeout(ctx, 15*time.Second)
	defer sseCancel()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, env.publicServer.URL+"/stream?source="+env.sourceID+"&since_id=2", nil)
	require.NoError(t, err)
	sseResp, err := env.client.Do(sseReq)
	require.NoError(t, err)
	defer func() { _ = sseResp.Body.Close() }()
	require.Equal(t, http.StatusOK, sseResp.StatusCode)
	reader := bufio.NewReader(sseResp.Body)
	initialSnap := readMirrorSSEEvent(t, reader)
	require.Equal(t, "snapshot", initialSnap.Event)

	env.mirror.writeMu.Lock()
	feedEpochBefore := env.mirror.layout.feedWithdrawalVersion
	layoutEpochBefore := env.mirror.layout.readModelWithdrawalVersion
	require.NotNil(t, env.mirror.snapshotIndex[env.sourceID])
	_, detailOK := env.mirror.detailWindows[env.sourceID]
	require.True(t, detailOK)
	env.mirror.writeMu.Unlock()

	var coldSeeds atomic.Int64
	env.mirror.afterColdSeed = func(_ string, _ int64) {
		coldSeeds.Add(1)
	}

	require.NoError(t, env.mirror.WithdrawCampaignDataset(ctx, "run-1"))

	// Both epochs must advance; layout caches and detail windows clear while the
	// warm snapshotIndex is pruned incrementally in memory without a cold SQLite scan.
	env.mirror.writeMu.Lock()
	assert.Equal(t, feedEpochBefore+1, env.mirror.layout.feedWithdrawalVersion)
	assert.Equal(t, layoutEpochBefore+1, env.mirror.layout.readModelWithdrawalVersion)
	require.NotNil(t, env.mirror.snapshotIndex[env.sourceID])
	assert.Equal(t, env.mirror.layout.feedWithdrawalVersion, env.mirror.snapshotIndex[env.sourceID].feedEpoch)
	assert.Empty(t, env.mirror.snapshotIndex[env.sourceID].nonResults)
	assert.Empty(t, env.mirror.snapshotIndex[env.sourceID].taskCandidates)
	assert.Nil(t, env.mirror.detailWindows)
	assert.Nil(t, env.mirror.bootstrapCache)
	assert.Nil(t, env.mirror.layout.readModels)
	env.mirror.writeMu.Unlock()

	// SSE stream receives an immediate withdrawal resync snapshot.
	resyncEvent := readMirrorSSEEvent(t, reader)
	assert.Equal(t, "snapshot", resyncEvent.Event)
	var resyncSnap models.PublicFeedSnapshot
	require.NoError(t, json.Unmarshal([]byte(resyncEvent.Data), &resyncSnap))
	assert.NotEqual(t, constants.PublicFeedZeroHashHex, resyncSnap.WithdrawalDigest)
	sseCancel()

	// Old read model is gone; subsequent read serves from the pruned in-memory index
	// without triggering a SQLite cold seed, and excludes run-1.
	oldResp, _ := layoutGet(t, client, env.publicServer.URL, "/read-model/"+beforePointer.ReadModelSHA256+".json.gz")
	assert.Equal(t, http.StatusNotFound, oldResp.StatusCode)

	bootstrapResp, bootstrapBody := layoutGet(t, client, env.publicServer.URL, "/bootstrap")
	require.Equal(t, http.StatusOK, bootstrapResp.StatusCode)
	var afterBootstrap models.PublicFeedBootstrap
	require.NoError(t, json.Unmarshal(bootstrapBody, &afterBootstrap))
	assert.Empty(t, afterBootstrap.RecentProjections)
	assert.Empty(t, afterBootstrap.TaskIndex)
	assert.Equal(t, int64(0), coldSeeds.Load(), "warm snapshot index must prune withdrawn datasets incrementally without cold-seeding SQLite")
}

func TestPublicMirrorLayout_AcceptBatchContinuesIncrementallyAfterProofWithdrawal(t *testing.T) {
	env := newMirrorTestEnv(t)
	client := layoutClient(t)
	ctx := t.Context()

	batch1 := env.buildBatch([]models.PublicFeedRecord{
		env.makeRecord(1, models.NewPublicFeedObject(map[string]string{
			"kind":            "evaluation_summary",
			"dataset_id":      campaignMirrorDatasetID("run-1"),
			"run_id":          "run-1",
			"lifecycle_state": string(models.RunLifecycleStatusRunning),
			"release":         "v1.16.0",
			"release_basis":   constants.ReleaseBasisRecorded,
			"schema_version":  "1.18.0",
		})),
		taskIndexTestResultRecord(t, 2, "assign-1", "task-alpha@1.0.0", "2026-12-19T12:00:00Z"),
	}, constants.PublicFeedZeroHashHex)
	_, accepted := env.sendIngest(batch1)
	require.True(t, accepted.Accepted)

	bundleBody := []byte("gzipped run bundle v1")
	bundleEntry := makeTestCatalogEntry("run-1"+constants.PublicRunBundleFilenameSuffix, bundleBody)
	seg1 := makeTestSegment(env, 1, constants.PublicFeedZeroHashHex, []models.PublicProofCatalogEntry{bundleEntry}, nil)
	require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
		SourceID:  env.sourceID,
		Segment:   &seg1,
		Artifacts: []models.PublicProofIngestArtifact{{ArtifactID: bundleEntry.ArtifactID, Content: bundleBody}},
	}))

	// Warm the index.
	resp, _ := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
	require.Equal(t, http.StatusOK, resp.StatusCode)

	env.mirror.writeMu.Lock()
	idxBefore := env.mirror.snapshotIndex[env.sourceID]
	env.mirror.writeMu.Unlock()
	require.NotNil(t, idxBefore)

	var coldSeeds atomic.Int64
	env.mirror.afterColdSeed = func(_ string, _ int64) {
		coldSeeds.Add(1)
	}

	// Withdraw the proof artifact (bumps layoutEpoch only; feedEpoch stays unchanged).
	seg2 := makeTestSegment(env, 2, seg1.ProofRootSHA256, nil, []string{bundleEntry.ArtifactID})
	require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
		SourceID: env.sourceID,
		Segment:  &seg2,
	}))

	// Publish ordinary batches immediately after proof withdrawal.
	batch2 := env.buildBatch([]models.PublicFeedRecord{
		taskIndexTestResultRecord(t, 3, "assign-2", "task-alpha@1.0.0", "2026-12-19T12:01:00Z"),
	}, batch1.ContentHash)
	_, accepted = env.sendIngest(batch2)
	require.True(t, accepted.Accepted)

	env.mirror.writeMu.Lock()
	idxAfter := env.mirror.snapshotIndex[env.sourceID]
	seqAfter := idxAfter.sequence
	env.mirror.writeMu.Unlock()
	require.Same(t, idxBefore, idxAfter, "acceptBatch must update the retained feed index incrementally after proof withdrawal")
	require.Equal(t, int64(3), seqAfter)

	// Reads serve sequence 3 directly from the incrementally updated index with zero cold seeds.
	pointerResp, pointerBody := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
	require.Equal(t, http.StatusOK, pointerResp.StatusCode)
	var pointer models.PublicFeedPointer
	require.NoError(t, json.Unmarshal(pointerBody, &pointer))
	assert.Equal(t, int64(3), pointer.HighWaterSequence)

	bootstrapResp, bootstrapBody := layoutGet(t, client, env.publicServer.URL, "/bootstrap")
	require.Equal(t, http.StatusOK, bootstrapResp.StatusCode)
	var bootstrap models.PublicFeedBootstrap
	require.NoError(t, json.Unmarshal(bootstrapBody, &bootstrap))
	assert.Equal(t, int64(3), bootstrap.Snapshot.HighWaterSequence)
	require.Len(t, bootstrap.TaskIndex, 1)
	assert.Len(t, bootstrap.TaskIndex[0].Results, 2)
	assert.Equal(t, int64(0), coldSeeds.Load(), "incremental ingest and reads after proof withdrawal must never cold-seed")
}

func TestPublicMirrorLayout_PointerInstallRechecksWithdrawalEpoch(t *testing.T) {
	t.Run("old_request_cannot_overwrite_newer_post_withdrawal_pointer", func(t *testing.T) {
		env := newMirrorTestEnv(t)
		client := layoutClient(t)
		ctx := t.Context()

		batch := env.buildBatch([]models.PublicFeedRecord{
			env.makeRecord(1, models.NewPublicFeedObject(map[string]string{
				"kind":            "evaluation_summary",
				"dataset_id":      campaignMirrorDatasetID("run-1"),
				"run_id":          "run-1",
				"lifecycle_state": string(models.RunLifecycleStatusCompleted),
				"release":         "v1.16.0",
				"release_basis":   constants.ReleaseBasisRecorded,
				"schema_version":  "1.18.0",
			})),
		}, constants.PublicFeedZeroHashHex)
		_, accepted := env.sendIngest(batch)
		require.True(t, accepted.Accepted)

		bundleBody := []byte("bundle-v1")
		bundleEntry := makeTestCatalogEntry("run-1"+constants.PublicRunBundleFilenameSuffix, bundleBody)
		seg1 := makeTestSegment(env, 1, constants.PublicFeedZeroHashHex, []models.PublicProofCatalogEntry{bundleEntry}, nil)
		require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
			SourceID:  env.sourceID,
			Segment:   &seg1,
			Artifacts: []models.PublicProofIngestArtifact{{ArtifactID: bundleEntry.ArtifactID, Content: bundleBody}},
		}))

		paused := make(chan models.PublicFeedPointer, 1)
		release := make(chan struct{})
		var releaseOnce sync.Once
		closeRelease := func() { releaseOnce.Do(func() { close(release) }) }
		var pausedOnce sync.Once
		env.mirror.afterLayoutState = func(_ string, state PublicLayoutState) {
			if state.layoutEpoch == 0 {
				pausedOnce.Do(func() {
					paused <- state.Pointer
					<-release
				})
			}
		}

		type pointerResult struct {
			status  int
			pointer models.PublicFeedPointer
			err     error
		}
		reqADone := make(chan pointerResult, 1)
		var reqAWG sync.WaitGroup
		reqAWG.Add(1)
		t.Cleanup(func() {
			closeRelease()
			reqAWG.Wait()
		})
		go func() {
			defer reqAWG.Done()
			resp, err := client.Get(env.publicServer.URL + "/pointer.json")
			if err != nil {
				reqADone <- pointerResult{err: err}
				return
			}
			defer func() { _ = resp.Body.Close() }()
			var p models.PublicFeedPointer
			if resp.StatusCode == http.StatusOK {
				err = json.NewDecoder(resp.Body).Decode(&p)
			}
			reqADone <- pointerResult{status: resp.StatusCode, pointer: p, err: err}
		}()

		// Wait until Request A has composed its pre-withdrawal LayoutState.
		var stalePointer models.PublicFeedPointer
		select {
		case stalePointer = <-paused:
		case <-time.After(10 * time.Second):
			t.Fatal("request A did not reach afterLayoutState")
		}

		// Commit a proof withdrawal (layoutEpoch 0 -> 1) and let Request B
		// install the newer post-withdrawal pointer.
		seg2 := makeTestSegment(env, 2, seg1.ProofRootSHA256, nil, []string{bundleEntry.ArtifactID})
		require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
			SourceID: env.sourceID,
			Segment:  &seg2,
		}))

		respB, bodyB := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
		require.Equal(t, http.StatusOK, respB.StatusCode)
		var pointerB models.PublicFeedPointer
		require.NoError(t, json.Unmarshal(bodyB, &pointerB))
		require.NotEqual(t, stalePointer.ReadModelSHA256, pointerB.ReadModelSHA256)

		// Release Request A; it must detect the epoch mismatch, retry, and
		// never overwrite pointerB with the pre-withdrawal pointer.
		closeRelease()
		resA := <-reqADone
		require.NoError(t, resA.err)
		require.Equal(t, http.StatusOK, resA.status)
		assert.Equal(t, pointerB.ReadModelSHA256, resA.pointer.ReadModelSHA256, "old request must not serve or install pre-withdrawal pointer")
		assert.Equal(t, pointerB.Revision, resA.pointer.Revision)

		// Verify the installed pointer stays at pointerB and its read model is servable.
		respC, bodyC := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
		require.Equal(t, http.StatusOK, respC.StatusCode)
		var pointerC models.PublicFeedPointer
		require.NoError(t, json.Unmarshal(bodyC, &pointerC))
		assert.Equal(t, pointerB.ReadModelSHA256, pointerC.ReadModelSHA256)

		rmResp, rmBody := layoutGet(t, client, env.publicServer.URL, "/read-model/"+pointerC.ReadModelSHA256+".json.gz")
		require.Equal(t, http.StatusOK, rmResp.StatusCode)
		assert.Equal(t, pointerC.ReadModelSHA256, models.SHA256Hex(gunzipLayout(t, rmBody)))

		staleRMResp, _ := layoutGet(t, client, env.publicServer.URL, "/read-model/"+stalePointer.ReadModelSHA256+".json.gz")
		assert.Equal(t, http.StatusNotFound, staleRMResp.StatusCode)
	})

	t.Run("early_return_rechecks_epoch_after_withdrawal", func(t *testing.T) {
		env := newMirrorTestEnv(t)
		client := layoutClient(t)
		ctx := t.Context()

		batch := env.buildBatch([]models.PublicFeedRecord{
			env.makeRecord(1, models.NewPublicFeedObject(map[string]string{
				"kind":            "evaluation_summary",
				"dataset_id":      campaignMirrorDatasetID("run-1"),
				"run_id":          "run-1",
				"lifecycle_state": string(models.RunLifecycleStatusCompleted),
				"release":         "v1.16.0",
				"release_basis":   constants.ReleaseBasisRecorded,
				"schema_version":  "1.18.0",
			})),
		}, constants.PublicFeedZeroHashHex)
		_, accepted := env.sendIngest(batch)
		require.True(t, accepted.Accepted)

		bundleBody := []byte("bundle-v1")
		bundleEntry := makeTestCatalogEntry("run-1"+constants.PublicRunBundleFilenameSuffix, bundleBody)
		seg1 := makeTestSegment(env, 1, constants.PublicFeedZeroHashHex, []models.PublicProofCatalogEntry{bundleEntry}, nil)
		require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
			SourceID:  env.sourceID,
			Segment:   &seg1,
			Artifacts: []models.PublicProofIngestArtifact{{ArtifactID: bundleEntry.ArtifactID, Content: bundleBody}},
		}))

		// Install initial pointer at layoutEpoch=0 so the next request at
		// layoutEpoch=0 enters the unchanged-content early-return branch.
		initResp, initBody := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
		require.Equal(t, http.StatusOK, initResp.StatusCode)
		var initPointer models.PublicFeedPointer
		require.NoError(t, json.Unmarshal(initBody, &initPointer))

		paused := make(chan struct{}, 1)
		release := make(chan struct{})
		var releaseOnce sync.Once
		closeRelease := func() { releaseOnce.Do(func() { close(release) }) }
		var pausedOnce sync.Once
		env.mirror.afterLayoutState = func(_ string, state PublicLayoutState) {
			if state.layoutEpoch == 0 {
				pausedOnce.Do(func() {
					paused <- struct{}{}
					<-release
				})
			}
		}

		type pointerResult struct {
			status  int
			pointer models.PublicFeedPointer
			err     error
		}
		reqDone := make(chan pointerResult, 1)
		var reqWG sync.WaitGroup
		reqWG.Add(1)
		t.Cleanup(func() {
			closeRelease()
			reqWG.Wait()
		})
		go func() {
			defer reqWG.Done()
			resp, err := client.Get(env.publicServer.URL + "/pointer.json")
			if err != nil {
				reqDone <- pointerResult{err: err}
				return
			}
			defer func() { _ = resp.Body.Close() }()
			var p models.PublicFeedPointer
			if resp.StatusCode == http.StatusOK {
				err = json.NewDecoder(resp.Body).Decode(&p)
			}
			reqDone <- pointerResult{status: resp.StatusCode, pointer: p, err: err}
		}()

		select {
		case <-paused:
		case <-time.After(10 * time.Second):
			t.Fatal("request did not reach afterLayoutState")
		}

		// Commit withdrawal without any newer pointer request installing yet.
		seg2 := makeTestSegment(env, 2, seg1.ProofRootSHA256, nil, []string{bundleEntry.ArtifactID})
		require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
			SourceID: env.sourceID,
			Segment:  &seg2,
		}))

		closeRelease()
		res := <-reqDone
		require.NoError(t, res.err)
		require.Equal(t, http.StatusOK, res.status)
		require.NotEqual(t, initPointer.ReadModelSHA256, res.pointer.ReadModelSHA256, "early return must not serve pre-withdrawal pointer")

		rmResp, rmBody := layoutGet(t, client, env.publicServer.URL, "/read-model/"+res.pointer.ReadModelSHA256+".json.gz")
		require.Equal(t, http.StatusOK, rmResp.StatusCode)
		assert.Equal(t, res.pointer.ReadModelSHA256, models.SHA256Hex(gunzipLayout(t, rmBody)))
	})
}

func TestPublicMirrorLayout_InternalProofRoutesRemoved(t *testing.T) {
	env := newMirrorTestEnv(t)
	client := layoutClient(t)
	content := []byte(`{"private":"historical"}`)
	entry := makeTestCatalogEntry("assignment-audit.db", content)
	segment := makeTestSegment(env, 1, constants.PublicFeedZeroHashHex, []models.PublicProofCatalogEntry{entry}, nil)
	require.NoError(t, env.mirror.storeProofPackage(t.Context(), models.PublicProofIngestRequest{SourceID: env.sourceID, Segment: &segment, Artifacts: []models.PublicProofIngestArtifact{{ArtifactID: entry.ArtifactID, Content: content}}}))
	for _, path := range []string{"/proofs/" + entry.ArtifactID, "/proof-catalog", "/proof-head", "/proof-segments", "/proof-catalog/" + entry.ArtifactID + ".json.gz", "/proof-meta/" + entry.ArtifactID + ".json", "/proof-head.json", "/proof-segments/1.jsonl.gz"} {
		response, body := layoutGet(t, client, env.publicServer.URL, path)
		assert.Equal(t, http.StatusNotFound, response.StatusCode, "%s: %s", path, body)
	}
	// Internal metadata and files remain intact on an existing root.
	_, found, err := env.store.proofCatalogEntry(t.Context(), env.sourceID, entry.ArtifactID)
	require.NoError(t, err)
	assert.True(t, found)
	file, err := env.store.openProofArtifact(t.Context(), entry.ArtifactID)
	require.NoError(t, err)
	require.NoError(t, file.Close())
}

func TestPublicMirrorLayout_LiveStatusTailBoundedAndOmitsResults(t *testing.T) {
	env := newMirrorTestEnv(t)
	client := layoutClient(t)
	const totalRecords = 130
	records := make([]models.PublicFeedRecord, 0, totalRecords)
	for sequence := int64(1); sequence <= totalRecords; sequence++ {
		if sequence%10 == 0 {
			records = append(records, taskIndexTestResultRecord(t, sequence, fmt.Sprintf("assignment-%d", sequence), "task-alpha@1.0.0", "2026-09-01T00:00:00Z"))
			continue
		}
		records = append(records, layoutProjection(env, sequence))
	}
	first := env.buildBatch(records[:constants.PublicFeedBatchMaxRecords], constants.PublicFeedZeroHashHex)
	_, accepted := env.sendIngest(first)
	require.True(t, accepted.Accepted)
	second := env.buildBatch(records[constants.PublicFeedBatchMaxRecords:], first.ContentHash)
	_, accepted = env.sendIngest(second)
	require.True(t, accepted.Accepted)

	var expected []int64
	for sequence := int64(totalRecords); sequence >= 1 && len(expected) < constants.PublicLiveStatusTailLimit; sequence-- {
		if sequence%10 != 0 {
			expected = append(expected, sequence)
		}
	}
	for left, right := 0, len(expected)-1; left < right; left, right = left+1, right-1 {
		expected[left], expected[right] = expected[right], expected[left]
	}

	response, body := layoutGet(t, client, env.publicServer.URL, "/live/status.json")
	require.Equal(t, http.StatusOK, response.StatusCode, string(body))
	assert.Equal(t, constants.PublicLayoutCacheLive, response.Header.Get(constants.HeaderCacheControl))
	var status models.PublicLiveStatus
	require.NoError(t, json.Unmarshal(body, &status))
	assert.Equal(t, constants.PublicLiveStatusSchemaVersion, status.SchemaVersion)
	assert.Equal(t, int64(totalRecords), status.Snapshot.HighWaterSequence)
	assert.NotNil(t, status.ActiveRuns)
	assert.Empty(t, status.ActiveRuns)
	require.Len(t, status.Tail, constants.PublicLiveStatusTailLimit)

	sequences := make([]int64, 0, len(status.Tail))
	for _, tailRecord := range status.Tail {
		sequences = append(sequences, tailRecord.Sequence)
		var item models.PublicFeedObject
		require.NoError(t, json.Unmarshal([]byte(tailRecord.RecordBytes), &item))
		messageType, _ := item.StringField("message_type")
		assert.NotEqual(t, publicSnapshotAssignmentResultKind, messageType, "the tail omits assignment results")
	}
	assert.Equal(t, expected, sequences, "the tail is the newest non-result records, oldest first")
}

func TestPublicMirrorLayout_RevisionAdvancesOnlyWhenContentChanges(t *testing.T) {
	env := newMirrorTestEnv(t)
	client := layoutClient(t)
	env.mirror.SetPointerSigner(func(pointer models.PublicFeedPointer) (models.PublicFeedPointer, error) {
		return models.SignPublicFeedPointer(pointer, env.priv, models.PublicProofSigningKeyID(env.pub))
	})
	first := env.buildBatch([]models.PublicFeedRecord{layoutProjection(env, 1)}, constants.PublicFeedZeroHashHex)
	_, accepted := env.sendIngest(first)
	require.True(t, accepted.Accepted)

	firstResponse, firstBody := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
	require.Equal(t, http.StatusOK, firstResponse.StatusCode)
	var firstPointer models.PublicFeedPointer
	require.NoError(t, json.Unmarshal(firstBody, &firstPointer))
	require.NoError(t, models.VerifyPublicFeedPointer(firstPointer, env.pub))

	_, unchangedBody := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
	assert.Equal(t, firstBody, unchangedBody, "unchanged content serves the same pointer")

	second := env.buildBatch([]models.PublicFeedRecord{layoutProjection(env, 2)}, first.ContentHash)
	_, accepted = env.sendIngest(second)
	require.True(t, accepted.Accepted)

	_, changedBody := layoutGet(t, client, env.publicServer.URL, "/pointer.json")
	var changed models.PublicFeedPointer
	require.NoError(t, json.Unmarshal(changedBody, &changed))
	assert.Greater(t, changed.Revision, firstPointer.Revision)
	assert.Equal(t, int64(2), changed.HighWaterSequence)
	require.NoError(t, models.VerifyPublicFeedPointer(changed, env.pub))
}

func TestPublicMirrorLayout_MalformedPathsReturnNotFound(t *testing.T) {
	env := newMirrorTestEnv(t)
	client := layoutClient(t)
	env.mirror.SetAnonymousReadRateLimit(1000, time.Minute)
	ctx := t.Context()
	content := []byte(`{"segment":"table"}`)
	entry := makeTestCatalogEntry("table.json", content)
	segment := makeTestSegment(env, 1, constants.PublicFeedZeroHashHex, []models.PublicProofCatalogEntry{entry}, nil)
	require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
		SourceID: env.sourceID, Segment: &segment,
		Artifacts: []models.PublicProofIngestArtifact{{ArtifactID: entry.ArtifactID, Content: content}},
	}))
	_, accepted := env.sendIngest(env.buildBatch([]models.PublicFeedRecord{layoutProjection(env, 1)}, constants.PublicFeedZeroHashHex))
	require.True(t, accepted.Accepted)

	zeroDigest := strings.Repeat("0", sha256.Size*2)
	tests := []struct {
		name string
		path string
	}{
		{name: "read model not a digest", path: "/read-model/not-a-digest.json.gz"},
		{name: "read model wrong digest", path: "/read-model/" + zeroDigest + ".json.gz"},
		{name: "proof catalog wrong digest", path: "/proof-catalog/" + zeroDigest + ".json.gz"},
		{name: "proof meta not hex", path: "/proof-meta/XYZ.json"},
		{name: "proof meta uppercase digest", path: "/proof-meta/" + strings.ToUpper(entry.ArtifactID) + ".json"},
		{name: "proof meta unknown digest", path: "/proof-meta/" + zeroDigest + ".json"},
		{name: "proof segments zero", path: "/proof-segments/0.jsonl.gz"},
		{name: "proof segments signed", path: "/proof-segments/+1.jsonl.gz"},
		{name: "proof segments leading zero", path: "/proof-segments/01.jsonl.gz"},
		{name: "proof segments unaligned", path: "/proof-segments/2.jsonl.gz"},
		{name: "proof segments wrong suffix", path: "/proof-segments/1.jsonl"},
		{name: "history zero", path: "/history/0.json.gz"},
		{name: "history not numeric", path: "/history/first.json.gz"},
		{name: "history unaligned", path: "/history/2.json.gz"},
		{name: "history wrong suffix", path: "/history/1.json"},
		{name: "live run slash", path: "/live/runs/a%2Fb.jsonl.gz"},
		{name: "live run not active", path: "/live/runs/run-absent.jsonl.gz"},
		{name: "live status trailing segment", path: "/live/status.json/extra"},
		{name: "pointer trailing segment", path: "/pointer.json/extra"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response, body := layoutGet(t, client, env.publicServer.URL, tt.path)
			assert.Equal(t, http.StatusNotFound, response.StatusCode, string(body))
		})
	}
}

func TestPublicMirrorLayout_LiveRunBundleServedWhileActive(t *testing.T) {
	env := newMirrorTestEnv(t)
	client := layoutClient(t)
	runID := "run-1"
	summary := env.makeRecord(1, models.NewPublicFeedObject(map[string]string{
		"kind":            "evaluation_summary",
		"dataset_id":      campaignMirrorDatasetID(runID),
		"run_id":          runID,
		"lifecycle_state": string(models.RunLifecycleStatusRunning),
		"schema_version":  "1.5.0",
	}))
	results := []models.PublicFeedRecord{
		taskIndexTestResultRecord(t, 2, "assignment-a", "task-alpha@1.0.0", "2026-09-01T00:00:00Z"),
		taskIndexTestResultRecord(t, 3, "assignment-b", "task-alpha@1.0.1", "2026-09-02T00:00:00Z"),
	}
	_, accepted := env.sendIngest(env.buildBatch(append([]models.PublicFeedRecord{summary}, results...), constants.PublicFeedZeroHashHex))
	require.True(t, accepted.Accepted)

	response, body := layoutGet(t, client, env.publicServer.URL, "/live/runs/"+runID+".jsonl.gz")
	require.Equal(t, http.StatusOK, response.StatusCode, string(body))
	assert.Equal(t, constants.MediaTypeGzip, response.Header.Get(constants.HeaderContentType))
	assert.Empty(t, response.Header.Get("Content-Encoding"), "the bundle is a gzip file, not a content-encoded body")
	assert.Equal(t, constants.PublicLayoutCacheLiveRun, response.Header.Get(constants.HeaderCacheControl))
	lines := strings.Split(strings.TrimSpace(string(gunzipLayout(t, body))), "\n")
	assert.Len(t, lines, len(results))
}

func TestPublicMirrorLayout_DatasetsSinceReportsDatasetsAboveSequence(t *testing.T) {
	env := newMirrorTestEnv(t)
	ctx := t.Context()
	runID := "run-1"
	records := []models.PublicFeedRecord{
		env.makeRecord(1, models.NewPublicFeedObject(map[string]string{
			"kind":            "evaluation_summary",
			"dataset_id":      campaignMirrorDatasetID(runID),
			"run_id":          runID,
			"lifecycle_state": string(models.RunLifecycleStatusRunning),
			"schema_version":  "1.5.0",
		})),
		taskIndexTestResultRecord(t, 2, "assignment-a", "task-alpha@1.0.0", "2026-09-01T00:00:00Z"),
		layoutProjection(env, 3),
	}
	_, accepted := env.sendIngest(env.buildBatch(records, constants.PublicFeedZeroHashHex))
	require.True(t, accepted.Accepted)

	all, err := env.mirror.LayoutDatasetsSince(ctx, env.sourceID, 0)
	require.NoError(t, err)
	assert.Equal(t, []string{"ds-layout-3", campaignMirrorDatasetID(runID)}, all, "datasets come back sorted")

	afterRun, err := env.mirror.LayoutDatasetsSince(ctx, env.sourceID, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"ds-layout-3"}, afterRun, "only records above the sequence count")

	none, err := env.mirror.LayoutDatasetsSince(ctx, env.sourceID, 3)
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestPublicMirrorLayout_IngestListenerServesNoLayoutRoutes(t *testing.T) {
	env := newMirrorTestEnv(t)
	zeroDigest := strings.Repeat("0", sha256.Size*2)
	paths := []string{
		"/pointer.json",
		"/read-model/" + zeroDigest + ".json.gz",
		"/runs/" + zeroDigest + ".jsonl.gz",
		"/fixtures/" + zeroDigest,
		"/proof-catalog/" + zeroDigest + ".json.gz",
		"/proof-meta/" + zeroDigest + ".json",
		"/proof-head.json",
		"/proof-segments/1.jsonl.gz",
		"/history/1.json.gz",
		"/live/status.json",
		"/live/runs/run-1.jsonl.gz",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			request, err := http.NewRequest(http.MethodGet, env.server.URL+path, nil)
			require.NoError(t, err)
			request.Header.Set("Authorization", "Bearer "+mirrorTestIngestToken)
			response, err := env.server.Client().Do(request)
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			assert.Equal(t, http.StatusNotFound, response.StatusCode)
			assert.Empty(t, response.Header.Get(constants.HeaderAccessControlAllowOrigin))
		})
	}
}

func TestPublicMirrorLayout_UIArtifactsAreSelectedAndWithdrawn(t *testing.T) {
	env := newMirrorTestEnv(t)
	client := layoutClient(t)
	ctx := t.Context()
	bundleBody := []byte("gzipped assignment bundle")
	fixtureBody := []byte(`{"scenario_id":"old"}`)
	traceBody := []byte("historical private trace")
	databaseBody := []byte("historical private database")
	bundle := makeTestCatalogEntry("old"+constants.PublicRunBundleFilenameSuffix, bundleBody)
	fixture := makeTestCatalogEntry("scenario-old.input.json", fixtureBody)
	trace := makeTestCatalogEntry("old.agent-trace.json", traceBody)
	database := makeTestCatalogEntry("old.audit.db", databaseBody)
	segment := makeTestSegment(env, 1, constants.PublicFeedZeroHashHex, []models.PublicProofCatalogEntry{bundle, fixture, trace, database}, nil)
	require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
		SourceID: env.sourceID, Segment: &segment,
		Artifacts: []models.PublicProofIngestArtifact{
			{ArtifactID: bundle.ArtifactID, Content: bundleBody},
			{ArtifactID: fixture.ArtifactID, Content: fixtureBody},
			{ArtifactID: trace.ArtifactID, Content: traceBody},
			{ArtifactID: database.ArtifactID, Content: databaseBody},
		},
	}))
	bundlePath := "/runs/" + bundle.ArtifactID + ".jsonl.gz"
	fixturePath := "/fixtures/" + fixture.ArtifactID
	for _, tc := range []struct {
		path string
		body []byte
	}{{bundlePath, bundleBody}, {fixturePath, fixtureBody}} {
		response, body := layoutGet(t, client, env.publicServer.URL, tc.path)
		require.Equal(t, http.StatusOK, response.StatusCode, string(body))
		assert.Equal(t, tc.body, body)
		assert.Empty(t, response.Header.Get("Content-Encoding"), "artifact digests cover the stored bytes, without transport decoding")
		assert.Equal(t, constants.PublicLayoutCacheImmutable, response.Header.Get(constants.HeaderCacheControl))
		assert.Equal(t, "*", response.Header.Get(constants.HeaderAccessControlAllowOrigin))
	}
	for _, path := range []string{
		"/fixtures/" + bundle.ArtifactID,
		"/runs/" + fixture.ArtifactID + ".jsonl.gz",
		"/runs/" + bundle.ArtifactID,
		"/runs/" + strings.ToUpper(bundle.ArtifactID) + ".jsonl.gz",
		"/fixtures/invalid",
		"/fixtures/" + strings.Repeat("0", 64),
		"/fixtures/" + trace.ArtifactID,
		"/runs/" + trace.ArtifactID + ".jsonl.gz",
		"/fixtures/" + database.ArtifactID,
		"/runs/" + database.ArtifactID + ".jsonl.gz",
	} {
		response, _ := layoutGet(t, client, env.publicServer.URL, path)
		assert.Equal(t, http.StatusNotFound, response.StatusCode, path)
	}
	withdrawal := makeTestSegment(env, 2, segment.ProofRootSHA256, nil, []string{bundle.ArtifactID, fixture.ArtifactID})
	require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{SourceID: env.sourceID, Segment: &withdrawal}))
	for _, path := range []string{bundlePath, fixturePath} {
		response, _ := layoutGet(t, client, env.publicServer.URL, path)
		assert.Equal(t, http.StatusNotFound, response.StatusCode, path)
	}
	// Layout withdrawal leaves the historical private artifacts in the store.
	for _, entry := range []models.PublicProofCatalogEntry{trace, database} {
		_, found, err := env.store.proofArtifact(ctx, entry.ArtifactID)
		require.NoError(t, err)
		assert.True(t, found)
	}
}

// A pointer request whose client went away before the store answered is not a
// store failure: it is logged at debug, never as an error, and nothing is
// written to the abandoned connection.
func TestPublicMirrorLayout_PointerClientCancellationIsNotAStoreFailure(t *testing.T) {
	env := newMirrorTestEnv(t)
	_, accepted := env.sendIngest(env.buildBatch([]models.PublicFeedRecord{layoutProjection(env, 1)}, constants.PublicFeedZeroHashHex))
	require.True(t, accepted.Accepted)
	logger, logs := testutil.NewBufferLogger(t)
	env.mirror.logger = logger
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := httptest.NewRequest(http.MethodGet, "/pointer.json", nil).WithContext(ctx)
	recorder := httptest.NewRecorder()

	env.mirror.PublicHandler().ServeHTTP(recorder, request)

	assert.Empty(t, recorder.Body.String(), "no response is written to a canceled request")
	assert.NotEqual(t, http.StatusInternalServerError, recorder.Code)
	assert.NotContains(t, logs.String(), "level=ERROR")
	assert.Contains(t, logs.String(), "client canceled the request")

	live := httptest.NewRecorder()
	env.mirror.PublicHandler().ServeHTTP(live, httptest.NewRequest(http.MethodGet, "/pointer.json", nil))
	assert.Equal(t, http.StatusOK, live.Code, "a live request is still served")
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/sqliteutil"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestPublicMirrorStore_ProofVerificationAllocations(t *testing.T) {
	env := newMirrorTestEnv(t)
	ctx := t.Context()
	const count = 100
	for i := range count {
		content := []byte(fmt.Sprintf("artifact-%d", i))
		digest := sha256.Sum256(content)
		id := hex.EncodeToString(digest[:])
		require.NoError(t, env.fileSvc.WriteFile(ctx, publicMirrorProofArtifactPath(id), content, constants.PermFilePrivate))
		_, err := env.store.db.ExecWithRetry(ctx, `INSERT INTO proof_artifacts (artifact_id, byte_size, stored_at) VALUES (?, ?, '')`, id, len(content))
		require.NoError(t, err)
	}
	// Warm database and filesystem paths before measuring. A fresh 32 KiB
	// io.Copy buffer per file alone would exceed this allocation budget.
	_, err := env.store.verifyProofArtifacts(ctx)
	require.NoError(t, err)
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	sizes, err := env.store.verifyProofArtifacts(ctx)
	runtime.ReadMemStats(&after)
	require.NoError(t, err)
	require.Len(t, sizes, count)
	allocated := after.TotalAlloc - before.TotalAlloc
	t.Logf("proof verification allocated %d bytes per artifact", allocated/count)
	assert.Less(t, allocated, uint64(count*16*1024))
}

type cancelOnProofOpenFileSvc struct {
	fs.RuntimeFileService
	cancel context.CancelFunc
}

func (s *cancelOnProofOpenFileSvc) OpenForRead(ctx context.Context, path string) (*os.File, error) {
	file, err := s.RuntimeFileService.OpenForRead(ctx, path)
	s.cancel()
	return file, err
}

func TestPublicMirrorStore_ProofHashingObservesCancellation(t *testing.T) {
	env := newMirrorTestEnv(t)
	content := []byte("proof bytes")
	digest := sha256.Sum256(content)
	id := hex.EncodeToString(digest[:])
	require.NoError(t, env.fileSvc.WriteFile(t.Context(), publicMirrorProofArtifactPath(id), content, constants.PermFilePrivate))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store := PublicMirrorStore{fileSvc: &cancelOnProofOpenFileSvc{RuntimeFileService: env.fileSvc, cancel: cancel}}
	_, err := store.hashProofArtifact(ctx, id, make([]byte, publicMirrorHashBufferBytes))
	require.ErrorIs(t, err, context.Canceled)
}

func TestPublicMirrorStore_ParallelVerificationAndSnapshotDeduplicationFailClosed(t *testing.T) {
	env := newMirrorTestEnv(t)
	ctx := t.Context()

	// Populate multiple batches, snapshots, proof segments, and artifacts so
	// every parallel worker stage exercises multiple items.
	prevHash := constants.PublicFeedZeroHashHex
	for i := range 12 {
		seq := int64(i + 1)
		rec := env.makeRecord(seq, models.NewPublicFeedObject(map[string]string{
			"kind":       "catalog_snapshot",
			"dataset_id": fmt.Sprintf("dataset-%d", i),
			"detail":     "parallel-verify-payload",
		}))
		batch := env.buildBatch([]models.PublicFeedRecord{rec}, prevHash)
		prevHash = batch.ContentHash
		require.NoError(t, env.mirror.acceptBatch(ctx, batch))
	}

	prevRoot := constants.PublicFeedZeroHashHex
	for segIdx := int64(1); segIdx <= 4; segIdx++ {
		content := []byte(fmt.Sprintf(`{"segment":%d,"payload":"artifact-body"}`, segIdx))
		entry := makeTestCatalogEntry(fmt.Sprintf("seg-%d.json", segIdx), content)
		seg := makeTestSegment(env, segIdx, prevRoot, []models.PublicProofCatalogEntry{entry}, nil)
		prevRoot = seg.ProofRootSHA256
		require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
			SourceID:  env.sourceID,
			Segment:   &seg,
			Artifacts: []models.PublicProofIngestArtifact{{ArtifactID: entry.ArtifactID, Content: content}},
		}))
	}

	// Reopen with progress tracking and verify all stages succeed.
	var mu sync.Mutex
	var stages []string
	reopened, err := OpenPublicMirrorStoreWithProgress(ctx, env.fileSvc, testutil.NewTestLogger(), func(stage string) {
		mu.Lock()
		stages = append(stages, stage)
		mu.Unlock()
	})
	require.NoError(t, err)
	require.NoError(t, reopened.Close())
	require.Contains(t, stages, "feed")
	require.Contains(t, stages, "manifests")
	require.Contains(t, stages, "snapshots")
	require.Contains(t, stages, "indexes")

	// Tamper a snapshot_batches header's record_hashes while keeping its
	// content_hash, signing_key_id, and signature identical to Stage 1's
	// verified feed batch. Stage 4 deduplication must still recompute the
	// content hash and fail closed.
	var rawGzip []byte
	require.NoError(t, env.store.db.QueryRowWithRetry(ctx, `SELECT batch_header_gzip FROM snapshot_batches WHERE source_id = ? AND first_sequence = 1`, env.sourceID).Scan(&rawGzip))
	decompressed, err := sqliteutil.Decompress(rawGzip)
	require.NoError(t, err)
	var header models.PublicFeedBatch
	require.NoError(t, json.Unmarshal(decompressed, &header))
	header.RecordHashes[0] = constants.PublicFeedZeroHashHex
	tamperedJSON, err := json.Marshal(header)
	require.NoError(t, err)
	tamperedGzip, err := sqliteutil.Compress(tamperedJSON)
	require.NoError(t, err)
	_, err = env.store.db.ExecWithRetry(ctx, `UPDATE snapshot_batches SET batch_header_gzip = ? WHERE source_id = ? AND first_sequence = 1`, tamperedGzip, env.sourceID)
	require.NoError(t, err)

	_, err = OpenPublicMirrorStore(ctx, env.fileSvc, testutil.NewTestLogger())
	require.ErrorIs(t, err, constants.ErrPublicFeedMirrorStoreCorrupt)
}

func TestPublicMirrorStore_ParallelArtifactAndSegmentTamperingFailClosed(t *testing.T) {
	ctx := t.Context()

	t.Run("tampered proof artifact file fails closed", func(t *testing.T) {
		env := newMirrorTestEnv(t)
		prevRoot := constants.PublicFeedZeroHashHex
		var tamperedID string
		for segIdx := int64(1); segIdx <= 3; segIdx++ {
			content := []byte(fmt.Sprintf(`{"segment":%d,"payload":"artifact-body"}`, segIdx))
			entry := makeTestCatalogEntry(fmt.Sprintf("seg-%d.json", segIdx), content)
			if segIdx == 2 {
				tamperedID = entry.ArtifactID
			}
			seg := makeTestSegment(env, segIdx, prevRoot, []models.PublicProofCatalogEntry{entry}, nil)
			prevRoot = seg.ProofRootSHA256
			require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
				SourceID:  env.sourceID,
				Segment:   &seg,
				Artifacts: []models.PublicProofIngestArtifact{{ArtifactID: entry.ArtifactID, Content: content}},
			}))
		}
		// Overwrite artifact 2 with same byte length but altered content so size matches and hash fails.
		altered := []byte(`{"segment":2,"payload":"artifact-BODY"}`)
		require.NoError(t, env.fileSvc.WriteFile(ctx, publicMirrorProofArtifactPath(tamperedID), altered, constants.PermFilePrivate))

		_, err := OpenPublicMirrorStore(ctx, env.fileSvc, testutil.NewTestLogger())
		require.ErrorIs(t, err, constants.ErrPublicFeedMirrorStoreCorrupt)
	})

	t.Run("tampered proof segment payload fails closed", func(t *testing.T) {
		env := newMirrorTestEnv(t)
		prevRoot := constants.PublicFeedZeroHashHex
		for segIdx := int64(1); segIdx <= 3; segIdx++ {
			content := []byte(fmt.Sprintf(`{"segment":%d,"payload":"segment-body"}`, segIdx))
			entry := makeTestCatalogEntry(fmt.Sprintf("seg-%d.json", segIdx), content)
			seg := makeTestSegment(env, segIdx, prevRoot, []models.PublicProofCatalogEntry{entry}, nil)
			prevRoot = seg.ProofRootSHA256
			require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
				SourceID:  env.sourceID,
				Segment:   &seg,
				Artifacts: []models.PublicProofIngestArtifact{{ArtifactID: entry.ArtifactID, Content: content}},
			}))
		}
		var rawGzip []byte
		require.NoError(t, env.store.db.QueryRowWithRetry(ctx, `SELECT segment_gzip FROM proof_manifest_segments WHERE source_id = ? AND segment_index = 2`, env.sourceID).Scan(&rawGzip))
		decompressed, err := sqliteutil.Decompress(rawGzip)
		require.NoError(t, err)
		var seg models.PublicProofManifestSegment
		require.NoError(t, json.Unmarshal(decompressed, &seg))
		seg.VerifierInstructions = "tampered instructions"
		tamperedJSON, err := json.Marshal(seg)
		require.NoError(t, err)
		tamperedGzip, err := sqliteutil.Compress(tamperedJSON)
		require.NoError(t, err)
		_, err = env.store.db.ExecWithRetry(ctx, `UPDATE proof_manifest_segments SET segment_gzip = ? WHERE source_id = ? AND segment_index = 2`, tamperedGzip, env.sourceID)
		require.NoError(t, err)

		_, err = OpenPublicMirrorStore(ctx, env.fileSvc, testutil.NewTestLogger())
		require.ErrorIs(t, err, constants.ErrPublicFeedMirrorStoreCorrupt)
	})
}

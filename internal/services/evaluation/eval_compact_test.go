// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
	"github.com/zerotrustdata/ztd/internal/services/sqliteutil"
	"github.com/zerotrustdata/ztd/internal/services/vault"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func newTestSealedEvalFiles(t *testing.T) (fs.RuntimeFileService, *vault.Vault) {
	t.Helper()
	root := testutil.TempDir(t)
	base, err := fs.NewRuntimeFileService(root, testutil.NewTestLogger())
	require.NoError(t, err)
	require.NoError(t, base.CreateRuntimeTree(context.Background()))
	ks, err := keystore.NewWithFS(base, testutil.NewTestLogger(), keystore.Options{Keyring: keystoretest.NewMemoryKeyring()})
	require.NoError(t, err)
	require.NoError(t, ks.Initialize())
	require.NoError(t, ks.InitVault())
	v, err := ks.OpenVault()
	require.NoError(t, err)
	sealed, err := NewEvidenceFileService(base, func(fs.RuntimeFileService) (EvidenceVault, error) {
		return v, nil
	})
	require.NoError(t, err)
	return sealed, v
}

func TestEvidenceFiles_CompressesBeforeEncryptionAndReadsLegacyUncompressed(t *testing.T) {
	ctx := context.Background()
	sealed, v := newTestSealedEvalFiles(t)
	rawFiles := SealedFiles(sealed)

	largeJSON := []byte(`{"entries":[` + strings.Repeat(`{"role":"assistant","content":"repeated trace content for compression"},`, 40) + `{}]}`)
	newPath := path.Join(constants.EvaluationRunsPath, "run-1", "assignments", "a1-agent-trace.json")
	require.NoError(t, sealed.WriteFile(ctx, newPath, largeJSON, constants.PermFileReadOnly))

	rawCipher, err := rawFiles.ReadFile(ctx, newPath)
	require.NoError(t, err)
	assert.Less(t, len(rawCipher), len(largeJSON)/2, "sealed trace on disk should be significantly smaller than plaintext")

	got, err := sealed.ReadFile(ctx, newPath)
	require.NoError(t, err)
	assert.JSONEq(t, string(largeJSON), string(got))

	// Simulate a pre-existing uncompressed ciphertext written under evidenceAAD.
	legacyPath := path.Join(constants.EvaluationRunsPath, "run-1", "assignments", "a2-agent-trace.json")
	legacyCipher, err := v.EncryptWithAAD(largeJSON, evidenceAAD)
	require.NoError(t, err)
	require.NoError(t, rawFiles.WriteFile(ctx, legacyPath, legacyCipher, constants.PermFileReadOnly))

	gotLegacy, err := sealed.ReadFile(ctx, legacyPath)
	require.NoError(t, err)
	assert.JSONEq(t, string(largeJSON), string(gotLegacy))
}

func TestCompactEvalStorage_DeduplicatesScenarioArtifactsAndCompressesLegacyFiles(t *testing.T) {
	ctx := context.Background()
	sealed, v := newTestSealedEvalFiles(t)
	rawFiles := SealedFiles(sealed)

	// Seed two campaigns with identical legacy per-campaign scenario artifacts (uncompressed).
	fixtureBody := []byte(`{"prompt":"` + strings.Repeat("scenario fixture content ", 30) + `"}`)
	sum := sha256.Sum256(fixtureBody)
	digest := hex.EncodeToString(sum[:])
	legacyCipherFixture, err := v.EncryptWithAAD(fixtureBody, evidenceAAD)
	require.NoError(t, err)

	legacyA := path.Join(constants.EvaluationCampaignsPath, "camp-a", constants.EvaluationScenarioArtifactsDirname, digest+constants.FileExtJSON)
	legacyB := path.Join(constants.EvaluationCampaignsPath, "camp-b", constants.EvaluationScenarioArtifactsDirname, digest+constants.FileExtJSON)
	require.NoError(t, rawFiles.WriteFile(ctx, legacyA, legacyCipherFixture, constants.PermFileReadOnly))
	require.NoError(t, rawFiles.WriteFile(ctx, legacyB, legacyCipherFixture, constants.PermFileReadOnly))

	// Seed one legacy uncompressed trace and one tiny file.
	traceBody := []byte(`{"turns":[` + strings.Repeat(`{"text":"verbose model turn output"},`, 50) + `{}]}`)
	legacyTraceCipher, err := v.EncryptWithAAD(traceBody, evidenceAAD)
	require.NoError(t, err)
	tracePath := path.Join(constants.EvaluationRunsPath, "run-1", "assignments", "a1-agent-trace.json")
	require.NoError(t, rawFiles.WriteFile(ctx, tracePath, legacyTraceCipher, constants.PermFileReadOnly))

	tinyPath := path.Join(constants.EvaluationRunsPath, "run-1", "run.json")
	tinyCipher, err := v.EncryptWithAAD([]byte(`{"ok":true}`), evidenceAAD)
	require.NoError(t, err)
	require.NoError(t, rawFiles.WriteFile(ctx, tinyPath, tinyCipher, constants.PermFileReadOnly))

	// Dry-run changes nothing on disk.
	dryReport, err := CompactEvalStorage(ctx, sealed, EvalCompactOptions{DryRun: true})
	require.NoError(t, err)
	assert.True(t, dryReport.DryRun)
	assert.Equal(t, 2, dryReport.DeduplicatedFiles)
	assert.Equal(t, 1, dryReport.SharedArtifactsCreated)
	assert.Positive(t, dryReport.BytesReclaimed)
	existsA, err := rawFiles.FileExists(ctx, legacyA)
	require.NoError(t, err)
	assert.True(t, existsA, "dry-run must not delete legacy files")

	// Live compaction deduplicates and compresses in place.
	report, err := CompactEvalStorage(ctx, sealed, EvalCompactOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, report.DeduplicatedFiles)
	assert.Equal(t, 1, report.SharedArtifactsCreated)
	assert.Equal(t, 1, report.CompressedFiles)
	assert.Equal(t, 1, report.AlreadyCompressedFiles) // shared artifact written in Pass 1
	assert.Equal(t, 1, report.SkippedSmallFiles)
	assert.Positive(t, report.BytesReclaimed)

	// Legacy duplicates are gone; shared artifact exists and reads cleanly.
	existsA, err = rawFiles.FileExists(ctx, legacyA)
	require.NoError(t, err)
	assert.False(t, existsA)
	existsB, err := rawFiles.FileExists(ctx, legacyB)
	require.NoError(t, err)
	assert.False(t, existsB)

	sharedPath := path.Join(constants.EvaluationScenarioArtifactsPath, digest+constants.FileExtJSON)
	gotFixture, err := sealed.ReadFile(ctx, sharedPath)
	require.NoError(t, err)
	assert.Equal(t, fixtureBody, gotFixture)

	// Trace is now compressed on disk and still decrypts identically.
	gotTrace, err := sealed.ReadFile(ctx, tracePath)
	require.NoError(t, err)
	assert.Equal(t, traceBody, gotTrace)
	rawTrace, err := rawFiles.ReadFile(ctx, tracePath)
	require.NoError(t, err)
	decryptedTrace, err := v.DecryptWithAAD(rawTrace, evidenceAAD)
	require.NoError(t, err)
	assert.True(t, sqliteutil.IsFramedCompressed(decryptedTrace))

	// Re-running compaction is a clean idempotent no-op.
	second, err := CompactEvalStorage(ctx, sealed, EvalCompactOptions{})
	require.NoError(t, err)
	assert.Zero(t, second.DeduplicatedFiles)
	assert.Zero(t, second.CompressedFiles)
	assert.Zero(t, second.BytesReclaimed)
}

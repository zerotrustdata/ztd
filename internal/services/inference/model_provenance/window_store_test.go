// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package model_provenance

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/sqliteutil"
	"github.com/zerotrustdata/ztd/internal/services/storage/storagetest"
	"github.com/zerotrustdata/ztd/internal/testutil"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func TestWindowStore_SaveLoadRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fileSvc := storagetest.NewTestFileSvc(t, testutil.TempDir(t))
	store, err := NewWindowStore(fileSvc)
	require.NoError(t, err)

	window := testAttestationWindow(t, "attempt-1")
	require.NoError(t, store.Save(ctx, window))

	loaded, err := store.Load(ctx, "attempt-1")
	require.NoError(t, err)
	assert.Equal(t, window.GetProviderAttemptId(), loaded.GetProviderAttemptId())
	assert.Equal(t, window.GetAttestationDigest(), loaded.GetAttestationDigest())
	assert.Equal(t, window.GetObservedModelDigest(), loaded.GetObservedModelDigest())
}

func TestValidateAttestationWindow_RejectsDigestMismatch(t *testing.T) {
	t.Parallel()
	window := testAttestationWindow(t, "attempt-1")
	window.AttestationDigest = "deadbeef"
	err := ValidateAttestationWindow(window)
	require.ErrorIs(t, err, constants.ErrChecksumMismatch)
	assert.Contains(t, err.Error(), "digest mismatch")
}

func TestValidateAttestationWindow_RequiresWeightVerificationMode(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*evalv1.ModelWeightAttestation){
		"unspecified mode": func(w *evalv1.ModelWeightAttestation) {
			w.VerificationMode = evalv1.ModelWeightVerificationMode_MODEL_WEIGHT_VERIFICATION_MODE_UNSPECIFIED
		},
		"missing hash time": func(w *evalv1.ModelWeightAttestation) { w.FullHashCompletedAtUnixMs = 0 },
	} {
		window := testAttestationWindow(t, "attempt-1")
		mutate(window.GetWeightAttestations()[0])
		digest, err := ComputeAttestationDigest(window)
		require.NoError(t, err)
		window.AttestationDigest = digest
		require.Error(t, ValidateAttestationWindow(window), name)
	}
}

func TestWindowStore_LoadMissingWindow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fileSvc := storagetest.NewTestFileSvc(t, testutil.TempDir(t))
	store, err := NewWindowStore(fileSvc)
	require.NoError(t, err)

	_, err = store.Load(ctx, "missing-attempt")
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrNotFound)
}

func TestComputeAttestationDigest_RequiresProviderAttemptID(t *testing.T) {
	t.Parallel()
	_, err := ComputeAttestationDigest(&evalv1.ModelProvenanceAttestationWindow{
		ProvenanceOperatorId: "test-provenance-operator",
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrMissingRequiredField)
}

func TestWindowStore_SaveAndLoadRejectPathHostileAttemptID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, err := NewWindowStore(storagetest.NewTestFileSvc(t, testutil.TempDir(t)))
	require.NoError(t, err)

	require.ErrorIs(t, store.Save(ctx, testAttestationWindow(t, "a/b")), constants.ErrInferenceProviderAttemptIDInvalid)
	_, err = store.Load(ctx, "a/b")
	assert.ErrorIs(t, err, constants.ErrInferenceProviderAttemptIDInvalid)
}

func TestWindowStore_CompressesReadsLegacyAndPrunes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fileSvc := storagetest.NewTestFileSvc(t, testutil.TempDir(t))
	store, err := NewWindowStore(fileSvc)
	require.NoError(t, err)

	window := testAttestationWindow(t, "attempt-compressed")
	require.NoError(t, store.Save(ctx, window))

	relPath := filepath.Join(constants.DataDirname, constants.InferenceDirname, constants.InferenceModelProvenanceDirname, constants.InferenceModelProvenanceWindowsDirname, "attempt-compressed.json")
	rawOnDisk, err := fileSvc.ReadFile(ctx, relPath)
	require.NoError(t, err)
	assert.True(t, sqliteutil.IsFramedCompressed(rawOnDisk), "saved attestation window should be compressed on disk")

	loaded, err := store.Load(ctx, "attempt-compressed")
	require.NoError(t, err)
	assert.Equal(t, window.GetAttestationDigest(), loaded.GetAttestationDigest())

	// Legacy uncompressed window remains readable.
	legacy := testAttestationWindow(t, "attempt-legacy")
	plain, err := evalv1.MarshalCanonical(legacy)
	require.NoError(t, err)
	legacyRel := filepath.Join(constants.DataDirname, constants.InferenceDirname, constants.InferenceModelProvenanceDirname, constants.InferenceModelProvenanceWindowsDirname, "attempt-legacy.json")
	require.NoError(t, fileSvc.WriteFile(ctx, legacyRel, plain, constants.PermFilePrivate))
	loadedLegacy, err := store.Load(ctx, "attempt-legacy")
	require.NoError(t, err)
	assert.Equal(t, legacy.GetAttestationDigest(), loadedLegacy.GetAttestationDigest())

	removed, err := PruneWindowsOlderThan(ctx, fileSvc, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.Zero(t, removed)
	removed, err = PruneWindowsOlderThan(ctx, fileSvc, time.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 2, removed)
}

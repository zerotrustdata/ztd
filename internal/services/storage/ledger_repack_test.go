// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package storage

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestGitLedgerService_RepackIfNeeded_PacksLooseObjectsAndPreservesHistory(t *testing.T) {
	ctx := context.Background()
	root := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(root, testutil.NewTestLogger())
	require.NoError(t, err)
	require.NoError(t, fileSvc.CreateRuntimeTree(ctx))
	ks, err := keystore.NewWithFS(fileSvc, testutil.NewTestLogger(), keystore.Options{Keyring: keystoretest.NewMemoryKeyring()})
	require.NoError(t, err)
	require.NoError(t, ks.Initialize())
	require.NoError(t, ks.InitVault())
	v, err := ks.OpenVault()
	require.NoError(t, err)

	ledger, err := NewGitLedgerService(&LedgerConfig{EncryptionVault: v}, testutil.NewTestLogger(), fileSvc)
	require.NoError(t, err)

	sessionID := "repack-session"
	sessionAbs, err := ledger.createSessionLedger(sessionID)
	require.NoError(t, err)
	seedLedgerSnapshots(t, sessionAbs, 10)

	sessionRel := filepath.Join(constants.DataDirname, constants.LedgerDirname, constants.SessionsDirname, sessionID)
	looseBefore, err := ledger.countLooseObjects(ctx, sessionRel)
	require.NoError(t, err)
	require.GreaterOrEqual(t, looseBefore, 20, "seeded snapshots should produce loose objects")

	// Threshold above loose count repacks nothing.
	repacked, err := ledger.RepackIfNeeded(ctx, looseBefore+100)
	require.NoError(t, err)
	assert.Zero(t, repacked)

	// Threshold at or below loose count packs all loose objects into a packfile.
	repacked, err = ledger.RepackIfNeeded(ctx, 10)
	require.NoError(t, err)
	assert.Equal(t, 1, repacked)

	looseAfter, err := ledger.countLooseObjects(ctx, sessionRel)
	require.NoError(t, err)
	assert.Less(t, looseAfter, looseBefore, "repack should remove loose objects after packing")

	// Packfile exists and commits remain readable via openLedgerHead.
	packDir := filepath.Join(sessionRel, constants.GitDirname, constants.GitObjectsDirname, "pack")
	packEntries, err := fileSvc.ReadDir(ctx, packDir)
	require.NoError(t, err)
	assert.NotEmpty(t, packEntries, "packfile should be created")

	repo, head, err := openLedgerHead(sessionAbs)
	require.NoError(t, err)
	commit, err := repo.CommitObject(head.Hash())
	require.NoError(t, err)
	assert.Contains(t, commit.Message, "seed")
}

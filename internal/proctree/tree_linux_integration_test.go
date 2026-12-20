// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration && linux

package proctree_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/testutil"
)

// The owner helper starts its child with StartLocked; SIGKILLing the owner
// must take the child with it although nothing ever stops the child's tree.
func TestTree_ParentDeathSignalKillsChildWhenOwnerIsKilled(t *testing.T) {
	dir := testutil.TempDir(t)
	owner := newHelperCmd(t, helperOwner, dir)
	require.NoError(t, owner.Start())
	t.Cleanup(func() {
		_ = owner.Process.Kill()
		_ = owner.Wait()
	})
	child := waitForPID(t, dir, rootPIDFile)
	t.Cleanup(func() { testutil.KillPID(child) })
	require.True(t, testutil.ProcessAlive(child))

	require.NoError(t, owner.Process.Kill())
	_ = owner.Wait()

	testutil.RequireProcessesGone(t, child)
}

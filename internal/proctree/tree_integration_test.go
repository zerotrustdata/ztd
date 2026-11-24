// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration && (unix || windows)

package proctree_test

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/proctree"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// startSpawningTree starts a helper that starts a grandchild, and returns the
// tree with the root and grandchild PIDs. Cleanup kills whatever is left.
func startSpawningTree(t *testing.T, cmd *exec.Cmd, dir string) (*proctree.Tree, int, int) {
	t.Helper()
	tree, err := proctree.Start(cmd, proctree.Options{})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = tree.Kill()
		_ = tree.Close()
	})
	root := waitForPID(t, dir, rootPIDFile)
	grandchild := waitForPID(t, dir, grandchildPIDFile)
	require.True(t, testutil.ProcessAlive(grandchild), "grandchild must be running before the tree is stopped")
	return tree, root, grandchild
}

func TestTree_KillReapsEveryDescendant(t *testing.T) {
	dir := testutil.TempDir(t)
	cmd := newHelperCmd(t, helperSpawnGrandchild, dir)
	tree, root, grandchild := startSpawningTree(t, cmd, dir)
	require.Equal(t, cmd.Process.Pid, root)

	require.NoError(t, tree.Kill())
	_ = cmd.Wait()

	testutil.RequireProcessesGone(t, root, grandchild)
	require.Eventually(t, func() bool { return !tree.Exists() }, settleTimeout, pollInterval)
}

// Release hands the tree back without killing it: a command that finished
// normally keeps whatever it deliberately left running, as on Unix.
func TestTree_ReleaseLeavesTheTreeRunning(t *testing.T) {
	dir := testutil.TempDir(t)
	cmd := newHelperCmd(t, helperSpawnGrandchild, dir)
	tree, _, grandchild := startSpawningTree(t, cmd, dir)
	t.Cleanup(func() { testutil.KillPID(grandchild) })

	require.NoError(t, tree.Release())
	require.NoError(t, cmd.Process.Kill())
	_ = cmd.Wait()

	require.True(t, testutil.ProcessAlive(grandchild), "a released tree's processes must keep running")
	require.False(t, tree.Exists(), "a released tree is no longer tracked")
	require.NoError(t, tree.Close(), "Close after Release is a no-op")
}

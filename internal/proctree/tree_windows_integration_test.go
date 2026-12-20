// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration && windows

package proctree_test

import (
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/testutil"
)

// A native root (cmd.exe) starts the helper, which starts its grandchild
// first. Every level was created inside the job, so Kill reaches all of them.
func TestTree_WindowsChildStartsInsideItsJob(t *testing.T) {
	dir := testutil.TempDir(t)
	executable, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.Command("cmd.exe", "/c", executable, helperArg, helperSpawnGrandchild, dir)
	tree, helper, grandchild := startSpawningTree(t, cmd, dir)

	require.NoError(t, tree.Kill())
	_ = cmd.Wait()

	testutil.RequireProcessesGone(t, cmd.Process.Pid, helper, grandchild)
	require.False(t, tree.Exists())
}

func TestTree_CloseOfJobHandleKillsTree(t *testing.T) {
	dir := testutil.TempDir(t)
	cmd := newHelperCmd(t, helperSpawnGrandchild, dir)
	tree, root, grandchild := startSpawningTree(t, cmd, dir)

	require.NoError(t, tree.Close())
	_ = cmd.Wait()

	testutil.RequireProcessesGone(t, root, grandchild)
}

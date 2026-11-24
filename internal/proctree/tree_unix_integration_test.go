// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration && unix

package proctree_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/proctree"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestTree_TerminateSignalsTheGroupBeforeKill(t *testing.T) {
	dir := testutil.TempDir(t)
	cmd := newHelperCmd(t, helperTrapTerm, dir)
	tree, err := proctree.Start(cmd, proctree.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tree.Kill() })
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	waitForFile(t, filepath.Join(dir, readyFile))

	require.NoError(t, tree.Terminate())

	select {
	case err := <-waited:
		require.NoError(t, err, "the helper exits cleanly from its SIGTERM handler")
	case <-time.After(settleTimeout):
		t.Fatal("the group did not exit after Terminate")
	}
	waitForFile(t, filepath.Join(dir, terminatedFile))
	require.False(t, tree.Exists())
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build unix || windows

package proctree_test

import (
	"os/exec"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/proctree"
)

// proctree owns the creation attributes; a caller's own SysProcAttr would
// silently drop the containment flags, so it is refused before anything runs.
func TestStart_RefusesCallerSysProcAttr(t *testing.T) {
	cmd := exec.Command("proctree-never-started")
	cmd.SysProcAttr = &syscall.SysProcAttr{}

	tree, err := proctree.Start(cmd, proctree.Options{})

	require.ErrorIs(t, err, constants.ErrProcessStartFailed)
	require.Nil(t, tree)
	require.Nil(t, cmd.Process)
}

func TestStart_WrapsCommandStartError(t *testing.T) {
	cmd := exec.Command("proctree-command-that-does-not-exist")

	tree, err := proctree.Start(cmd, proctree.Options{})

	require.ErrorIs(t, err, exec.ErrNotFound)
	require.Nil(t, tree)
}

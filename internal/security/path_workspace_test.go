// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package security

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestConfinePathToWorkspace(t *testing.T) {
	t.Parallel()
	base := testutil.OperatorDir(t)
	workspace := filepath.Join(base, "workspace")
	outside := filepath.Join(base, "outside")
	require.NoError(t, os.MkdirAll(filepath.Join(workspace, "notes"), constants.PermDirPrivate))
	require.NoError(t, os.MkdirAll(outside, constants.PermDirPrivate))

	insideFile := filepath.Join(workspace, "notes", "todo.txt")
	outsideFile := filepath.Join(outside, "secret.txt")
	require.NoError(t, os.WriteFile(insideFile, []byte("ok"), constants.PermFilePrivate))
	require.NoError(t, os.WriteFile(outsideFile, []byte("secret"), constants.PermFilePrivate))

	escapeLink := filepath.Join(workspace, "escape-link")
	testutil.Symlink(t, outsideFile, escapeLink)

	dirEscapeLink := filepath.Join(workspace, "escape-dir")
	testutil.Symlink(t, outside, dirEscapeLink)

	danglingEscapeFile := filepath.Join(workspace, "dangling-file")
	testutil.Symlink(t, filepath.Join(outside, "does-not-exist-yet.txt"), danglingEscapeFile)

	danglingEscapeDir := filepath.Join(workspace, "dangling-dir")
	testutil.Symlink(t, filepath.Join(outside, "missing-dir"), danglingEscapeDir)

	evalWorkspace, err := filepath.EvalSymlinks(workspace)
	require.NoError(t, err)

	t.Run("allows relative path inside workspace", func(t *testing.T) {
		got, err := ConfinePathToWorkspace("notes/todo.txt", workspace)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(evalWorkspace, "notes", "todo.txt"), got)
	})

	t.Run("allows valid filename containing double dots", func(t *testing.T) {
		got, err := ConfinePathToWorkspace("notes/report..v2.md", workspace)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(evalWorkspace, "notes", "report..v2.md"), got)
	})

	t.Run("allows absolute path inside workspace", func(t *testing.T) {
		got, err := ConfinePathToWorkspace(insideFile, workspace)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(evalWorkspace, "notes", "todo.txt"), got)
	})

	t.Run("allows non-existent nested file for creation inside workspace", func(t *testing.T) {
		got, err := ConfinePathToWorkspace("newdir/sub/draft.md", workspace)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(evalWorkspace, "newdir", "sub", "draft.md"), got)
	})

	t.Run("rejects relative parent traversal", func(t *testing.T) {
		_, err := ConfinePathToWorkspace("../outside/secret.txt", workspace)
		require.ErrorIs(t, err, constants.ErrOperatorWorkspacePathEscaped)
	})

	t.Run("rejects NUL byte in path", func(t *testing.T) {
		_, err := ConfinePathToWorkspace("notes/todo\x00.txt", workspace)
		require.ErrorIs(t, err, constants.ErrPathValidation)
	})

	t.Run("rejects absolute path outside workspace", func(t *testing.T) {
		_, err := ConfinePathToWorkspace(outsideFile, workspace)
		require.ErrorIs(t, err, constants.ErrOperatorWorkspacePathEscaped)
	})

	t.Run("rejects symlink pointing outside workspace", func(t *testing.T) {
		_, err := ConfinePathToWorkspace("escape-link", workspace)
		require.ErrorIs(t, err, constants.ErrOperatorWorkspacePathEscaped)
	})

	t.Run("rejects dangling symlink pointing to non-existent file outside workspace", func(t *testing.T) {
		_, err := ConfinePathToWorkspace("dangling-file", workspace)
		require.ErrorIs(t, err, constants.ErrOperatorWorkspacePathEscaped)
	})

	t.Run("rejects child beneath dangling symlink directory escaping workspace", func(t *testing.T) {
		_, err := ConfinePathToWorkspace("dangling-dir/new.txt", workspace)
		require.ErrorIs(t, err, constants.ErrOperatorWorkspacePathEscaped)
	})

	t.Run("rejects new file beneath symlink directory escaping workspace", func(t *testing.T) {
		_, err := ConfinePathToWorkspace("escape-dir/new.txt", workspace)
		require.ErrorIs(t, err, constants.ErrOperatorWorkspacePathEscaped)
	})

	t.Run("rejects protected runtime path inside workspace", func(t *testing.T) {
		_, err := ConfinePathToWorkspace(".ztd/data/ztd.db", workspace)
		require.ErrorIs(t, err, constants.ErrOperatorWorkspacePathEscaped)
		require.ErrorIs(t, err, constants.ErrFileEditProtectedRuntimePath)
	})

	t.Run("rejects empty workspace root", func(t *testing.T) {
		_, err := ConfinePathToWorkspace("notes/todo.txt", "")
		require.ErrorIs(t, err, constants.ErrOperatorWorkspacePathEscaped)
	})
}

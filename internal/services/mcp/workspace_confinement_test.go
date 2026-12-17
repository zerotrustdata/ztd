// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestNativeToolHandler_WorkspaceConfinedSelfEnforcesProfileAndPathBounds(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t)
	base := testutil.OperatorDir(t)
	workspace := filepath.Join(base, "workspace")
	outside := filepath.Join(base, "outside")
	require.NoError(t, os.MkdirAll(workspace, constants.PermDirPrivate))
	require.NoError(t, os.MkdirAll(outside, constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(filepath.Join(workspace, "hello.txt"), []byte("safe workspace content"), constants.PermFilePrivate))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("host secret"), constants.PermFilePrivate))

	handler, err := NewNativeToolHandler(testutil.NewTestLogger())
	require.NoError(t, err)
	handler.SetWorkspaceRoot(workspace)

	// Disallowed host tool fails closed directly at NativeToolHandler.
	shellArgs, err := json.Marshal(map[string]any{"command": "echo nope"})
	require.NoError(t, err)
	_, err = handler.HandleTool(ctx, constants.MCPToolRunShellCommand, shellArgs)
	require.ErrorIs(t, err, constants.ErrOperatorWorkspaceOnlyActionDenied)

	// Allowed read_file inside workspace succeeds.
	readOK, err := json.Marshal(FileReadRequest{Path: "hello.txt"})
	require.NoError(t, err)
	res, err := handler.HandleTool(ctx, constants.MCPToolReadFile, readOK)
	require.NoError(t, err)
	require.NotEmpty(t, res.Content)
	assert.Contains(t, res.Content[0].Text, "safe workspace content")

	// Path traversal fails closed uniformly across read_file, fs_file_checksum, and fs_file_match.
	readEscape, err := json.Marshal(FileReadRequest{Path: "../outside/secret.txt"})
	require.NoError(t, err)
	_, err = handler.HandleTool(ctx, constants.MCPToolReadFile, readEscape)
	require.ErrorIs(t, err, constants.ErrOperatorWorkspacePathEscaped)

	sumEscape, err := json.Marshal(FSFileChecksumRequest{FilePath: "../outside/secret.txt"})
	require.NoError(t, err)
	_, err = handler.HandleTool(ctx, constants.MCPToolFsFileChecksum, sumEscape)
	require.ErrorIs(t, err, constants.ErrOperatorWorkspacePathEscaped)

	matchEscape, err := json.Marshal(FSFileMatchRequest{FilePath: "../outside/secret.txt", Literals: []string{"host"}})
	require.NoError(t, err)
	_, err = handler.HandleTool(ctx, constants.MCPToolFsFileMatch, matchEscape)
	require.ErrorIs(t, err, constants.ErrOperatorWorkspacePathEscaped)
}

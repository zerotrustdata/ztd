// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package execution

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/testutil"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestFsListAndGrep_WorkspaceConfinedSkipsRuntimeDirAndExternalSymlinks(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t)
	base := testutil.OperatorDir(t)
	workspace := filepath.Join(base, "workspace")
	outside := filepath.Join(base, "outside")
	require.NoError(t, os.MkdirAll(filepath.Join(workspace, constants.RuntimeDirname, constants.SecretsDirname), constants.PermDirPrivate))
	require.NoError(t, os.MkdirAll(outside, constants.PermDirPrivate))

	require.NoError(t, os.WriteFile(filepath.Join(workspace, "public.txt"), []byte("hello needle\n"), constants.PermFilePrivate))
	secretPath := filepath.Join(workspace, constants.RuntimeDirname, constants.SecretsDirname, "key.txt")
	require.NoError(t, os.WriteFile(secretPath, []byte("secret needle\n"), constants.PermFilePrivate))
	outsidePath := filepath.Join(outside, "ext.txt")
	require.NoError(t, os.WriteFile(outsidePath, []byte("external needle\n"), constants.PermFilePrivate))

	testutil.Symlink(t, secretPath, filepath.Join(workspace, "link-to-ztd.txt"))
	testutil.Symlink(t, outsidePath, filepath.Join(workspace, "link-to-outside.txt"))

	listSvc := NewFsListService(workspace, testutil.NewTestLogger())
	listSvc.SetWorkspaceConfined(true)
	listRes, err := listSvc.ExecuteFsList(ctx, &models.FsListRequest{
		ExecutionID: "list-confined-1",
		Path:        ".",
		MaxDepth:    3,
	})
	require.NoError(t, err)
	require.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, listRes.Status)
	for _, entry := range listRes.Entries {
		assert.NotEqual(t, constants.RuntimeDirname, entry.Name, "protected .ztd directory must be hidden")
		if entry.Name == "link-to-outside.txt" {
			assert.Empty(t, entry.SymlinkTarget, "external symlink target must not be disclosed")
		}
	}

	grepSvc, err := NewFsGrepService(workspace, testutil.NewTestLogger())
	require.NoError(t, err)
	grepSvc.SetWorkspaceConfined(true)
	grepRes, err := grepSvc.ExecuteFsGrep(ctx, &models.FsGrepRequest{
		ExecutionID: "grep-confined-1",
		Path:        ".",
		Pattern:     "needle",
	})
	require.NoError(t, err)
	require.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, grepRes.Status)
	require.Len(t, grepRes.Matches, 1)
	assert.Equal(t, "public.txt", filepath.Base(grepRes.Matches[0].Path))
}

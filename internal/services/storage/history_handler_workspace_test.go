// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package storage

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestHistoryHandler_WorkspaceConfinedRejectsEscapingPaths(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t)
	base := testutil.OperatorDir(t)
	workspace := filepath.Join(base, "workspace")
	outside := filepath.Join(base, "outside")
	require.NoError(t, os.MkdirAll(workspace, constants.PermDirPrivate))
	require.NoError(t, os.MkdirAll(outside, constants.PermDirPrivate))
	outsideFile := filepath.Join(outside, "secret.txt")
	require.NoError(t, os.WriteFile(outsideFile, []byte("secret"), constants.PermFilePrivate))

	fileSvc := newTestFileSvc(t, base)
	hh, err := NewHistoryHandler(&mockEventsStore{
		getFileMutationByIDFunc: func(int64) (*FileMutationLog, error) {
			return &FileMutationLog{ID: 7, Filepath: outsideFile}, nil
		},
	}, &mockLedger{}, testutil.NewTestLogger(), fileSvc, workspace)
	require.NoError(t, err)
	hh.workspaceConfined = true

	t.Run("HandleRestoreFile rejects outside path", func(t *testing.T) {
		payload, err := proto.Marshal(&operatorv1.RestoreFileRequested{
			FilePath:          outsideFile,
			CommitHash:        "abc123",
			OperatorSessionId: "sess-1",
		})
		require.NoError(t, err)
		_, _, err = hh.HandleRestoreFile(ctx, "sess-1", payload)
		require.ErrorIs(t, err, constants.ErrOperatorWorkspacePathEscaped)
	})

	t.Run("HandleFetchFileHistory rejects parent traversal", func(t *testing.T) {
		payload, err := proto.Marshal(&operatorv1.FetchFileHistoryRequested{
			FilePath:          "../outside/secret.txt",
			OperatorSessionId: "sess-1",
		})
		require.NoError(t, err)
		_, err = hh.HandleFetchFileHistory(ctx, payload)
		require.ErrorIs(t, err, constants.ErrOperatorWorkspacePathEscaped)
	})

	t.Run("ListFileDiffs rejects escaping file filter", func(t *testing.T) {
		_, err := hh.ListFileDiffs(ctx, "sess-1", "../outside/secret.txt", 10)
		require.ErrorIs(t, err, constants.ErrOperatorWorkspacePathEscaped)
	})

	t.Run("FetchFileDiff rejects mutation outside workspace", func(t *testing.T) {
		_, err := hh.FetchFileDiff(7)
		require.ErrorIs(t, err, constants.ErrOperatorWorkspacePathEscaped)
	})
}

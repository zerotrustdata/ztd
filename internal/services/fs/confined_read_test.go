// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package fs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestReadConfinedFile_EnforcesRootConfinementAndLimits(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t)
	fileSvc, err := NewRuntimeFileService(testutil.TempDir(t), testutil.NewTestLogger())
	require.NoError(t, err)
	require.NoError(t, fileSvc.CreateRuntimeTree(ctx))

	appRoot := filepath.Join(constants.UIAppsDirname, "demo-app")
	require.NoError(t, fileSvc.WriteFile(ctx, filepath.Join(appRoot, "index.html"), []byte("<h1>hello</h1>"), constants.PermFilePrivate))
	require.NoError(t, fileSvc.WriteFile(ctx, filepath.Join(appRoot, "big.txt"), make([]byte, 2048), constants.PermFilePrivate))

	outsideDir := testutil.TempDir(t)
	outsideFile := filepath.Join(outsideDir, "secret.json")
	require.NoError(t, os.WriteFile(outsideFile, []byte(`{"secret":1}`), constants.PermFilePrivate))

	testutil.Symlink(t, outsideFile, filepath.Join(fileSvc.Resolve(appRoot), "leaf.json"))
	testutil.Symlink(t, outsideDir, filepath.Join(fileSvc.Resolve(appRoot), "sub"))
	testutil.Symlink(t, outsideDir, filepath.Join(fileSvc.Resolve(constants.UIAppsDirname), "linked-app"))

	t.Run("reads regular confined file", func(t *testing.T) {
		data, err := fileSvc.ReadConfinedFile(ctx, appRoot, "index.html", 1024)
		require.NoError(t, err)
		assert.Equal(t, "<h1>hello</h1>", string(data))
	})

	t.Run("returns ErrNotFound for missing file", func(t *testing.T) {
		_, err := fileSvc.ReadConfinedFile(ctx, appRoot, "missing.html", 1024)
		require.ErrorIs(t, err, constants.ErrNotFound)
	})

	t.Run("rejects file exceeding maxBytes", func(t *testing.T) {
		_, err := fileSvc.ReadConfinedFile(ctx, appRoot, "big.txt", 1024)
		require.ErrorIs(t, err, constants.ErrPayloadExceedsLimit)
	})

	t.Run("rejects leaf symlink escape", func(t *testing.T) {
		_, err := fileSvc.ReadConfinedFile(ctx, appRoot, "leaf.json", 1024)
		require.ErrorIs(t, err, constants.ErrPathValidation)
	})

	t.Run("rejects intermediate-directory symlink escape", func(t *testing.T) {
		_, err := fileSvc.ReadConfinedFile(ctx, appRoot, filepath.Join("sub", "secret.json"), 1024)
		require.ErrorIs(t, err, constants.ErrPathValidation)
	})

	t.Run("rejects symlinked root directory escape", func(t *testing.T) {
		_, err := fileSvc.ReadConfinedFile(ctx, filepath.Join(constants.UIAppsDirname, "linked-app"), "secret.json", 1024)
		require.ErrorIs(t, err, constants.ErrPathValidation)
	})
}

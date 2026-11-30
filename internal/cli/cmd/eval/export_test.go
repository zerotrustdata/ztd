// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package eval

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestExportImport_RoundTripThroughKeyFile(t *testing.T) {
	env := newStoreRunEnv(t)
	env.prepareStoredRun(t, "eval-a", "run-a-1")
	fileSvc := env.fileSvc(t)
	ctx := context.Background()
	require.NoError(t, env.runJSON(t, &evalBackupJSON{}, "backup"))
	keyFile := filepath.Join(testutil.TempDir(t), "transfer.key")

	var exported evalExportJSON
	require.NoError(t, env.runJSON(t, &exported, "export", "--key-file", keyFile))

	assert.Equal(t, filepath.Join(env.root, filepath.FromSlash(constants.EvaluationExportDefaultDir)), filepath.Dir(exported.BundlePath))
	assert.Equal(t, keyFile, exported.KeyFile)
	assert.Equal(t, 1, exported.SnapshotCount)
	require.NotEmpty(t, exported.Files)
	assert.Equal(t, len(exported.Files), exported.FileCount)
	key, err := os.ReadFile(keyFile)
	require.NoError(t, err)
	bundle, err := os.ReadFile(exported.BundlePath)
	require.NoError(t, err)
	assert.False(t, bytes.Contains(bundle, bytes.TrimSpace(key)), "the transfer key is never written into the bundle")

	want, err := fileSvc.ReadFile(ctx, exported.Files[0].Path)
	require.NoError(t, err)
	require.NoError(t, fileSvc.RemoveAll(ctx, constants.EvaluationDataPath))
	require.NoError(t, fileSvc.RemoveAll(ctx, constants.EvaluationDirname))

	var verified struct {
		WouldRestore []any `json:"would_restore"`
	}
	require.NoError(t, env.runJSON(t, &verified, "import", exported.BundlePath, "--verify", "--key-file", keyFile))
	assert.Len(t, verified.WouldRestore, exported.FileCount)
	_, err = fileSvc.ReadFile(ctx, exported.Files[0].Path)
	require.Error(t, err, "--verify writes nothing")

	var imported evalRestoreJSON
	require.NoError(t, env.runJSON(t, &imported, "import", exported.BundlePath, "--key-file", keyFile))

	assert.Equal(t, exported.BundlePath, imported.SnapshotDir)
	assert.Len(t, imported.Restored, exported.FileCount)
	got, err := fileSvc.ReadFile(ctx, exported.Files[0].Path)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestExport_WithoutTerminalRequiresKeyFile(t *testing.T) {
	env := newStoreRunEnv(t)
	env.prepareStoredRun(t, "eval-a", "run-a-1")
	require.NoError(t, env.runJSON(t, &evalBackupJSON{}, "backup"))

	_, err := env.run(t, "export")

	require.ErrorIs(t, err, constants.ErrEvaluationExportKeyDeliveryRequired)
	_, statErr := os.Stat(filepath.Join(env.root, filepath.FromSlash(constants.EvaluationExportDefaultDir)))
	assert.ErrorIs(t, statErr, os.ErrNotExist, "nothing is created before the key has somewhere to go")
}

func TestImport_ReadsKeyFromStandardInput(t *testing.T) {
	env := newStoreRunEnv(t)
	env.prepareStoredRun(t, "eval-a", "run-a-1")
	require.NoError(t, env.runJSON(t, &evalBackupJSON{}, "backup"))
	keyFile := filepath.Join(testutil.TempDir(t), "transfer.key")
	var exported evalExportJSON
	require.NoError(t, env.runJSON(t, &exported, "export", "--key-file", keyFile))
	key, err := os.ReadFile(keyFile)
	require.NoError(t, err)

	command := evalCmdWithConfig(env.deps)
	var out bytes.Buffer
	command.SetOut(&out)
	command.SetErr(&out)
	command.SetIn(bytes.NewReader(key))
	command.SetArgs([]string{"import", exported.BundlePath, "--project-root", env.root})
	require.NoError(t, command.ExecuteContext(testVersionContext()), out.String())

	assert.Contains(t, out.String(), "already identical")
	assert.NotContains(t, out.String(), string(bytes.TrimSpace(key)))

	command = evalCmdWithConfig(env.deps)
	command.SetOut(&out)
	command.SetErr(&out)
	command.SetIn(bytes.NewReader([]byte("wrong\n")))
	command.SetArgs([]string{"import", exported.BundlePath, "--project-root", env.root})
	assert.ErrorIs(t, command.ExecuteContext(testVersionContext()), constants.ErrEvaluationExportKeyInvalid)
}

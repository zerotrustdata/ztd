// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gw

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	runtimefs "github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func newTestUIFileSvcFactory(t *testing.T) (runtimefs.RuntimeFileService, func(string, *slog.Logger) (runtimefs.RuntimeFileService, error)) {
	t.Helper()
	runtimeRoot := testutil.TempDir(t)
	svc, err := runtimefs.NewRuntimeFileService(runtimeRoot, testutil.NewTestLogger())
	require.NoError(t, err)
	return svc, func(_ string, _ *slog.Logger) (runtimefs.RuntimeFileService, error) {
		return svc, nil
	}
}

func TestUIPromptCmd(t *testing.T) {
	t.Parallel()
	_, factory := newTestUIFileSvcFactory(t)
	cmd := uiCmdWithDeps(factory)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"prompt", "paper-co", "--gateway-url", "https://localhost:9443", "--backend-url", "http://127.0.0.1:9100"})

	require.NoError(t, cmd.Execute())
	got := out.String()
	assert.Contains(t, got, "paper-co")
	assert.Contains(t, got, "https://localhost:9443/apps/paper-co/")
	assert.Contains(t, got, ".ztd/ui-apps/paper-co/")
	assert.Contains(t, got, "/.well-known/ztd/client.js")
	assert.Contains(t, got, "createZtdClient")
	assert.Contains(t, got, "http://127.0.0.1:9100")
}

func TestUIPromptCmd_InvalidSlug(t *testing.T) {
	t.Parallel()
	_, factory := newTestUIFileSvcFactory(t)
	cmd := uiCmdWithDeps(factory)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"prompt", "../evil"})

	err := cmd.Execute()
	require.ErrorIs(t, err, constants.ErrValidationFailed)
}

func TestUIInstallListRemoveFlow(t *testing.T) {
	t.Parallel()
	svc, factory := newTestUIFileSvcFactory(t)

	srcDir := testutil.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "index.html"), []byte("<!doctype html><script type='module' src='./app.js'></script>"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "app.js"), []byte("import { createZtdClient } from '/.well-known/ztd/client.js';"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(srcDir, "assets"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "assets", "style.css"), []byte("body{color:#111}"), 0o600))

	// Install
	installCmd := uiCmdWithDeps(factory)
	var installOut bytes.Buffer
	installCmd.SetOut(&installOut)
	installCmd.SetErr(&installOut)
	installCmd.SetArgs([]string{"install", "paper-co", srcDir, "--gateway-url", "https://localhost:8443"})
	require.NoError(t, installCmd.Execute())
	assert.Contains(t, installOut.String(), "https://localhost:8443/apps/paper-co/")

	ok, err := svc.FileExists(testutil.Context(t), filepath.Join(constants.UIAppsDirname, "paper-co", "assets", "style.css"))
	require.NoError(t, err)
	assert.True(t, ok)

	// List JSON
	listCmd := uiCmdWithDeps(factory)
	var listOut bytes.Buffer
	listCmd.SetOut(&listOut)
	listCmd.SetErr(&listOut)
	listCmd.SetArgs([]string{"list", "--json", "--gateway-url", "https://localhost:8443"})
	require.NoError(t, listCmd.Execute())

	var payload installedUIAppsResponse
	require.NoError(t, json.Unmarshal(listOut.Bytes(), &payload))
	require.Len(t, payload.Apps, 1)
	assert.Equal(t, "paper-co", payload.Apps[0].Name)
	assert.Equal(t, "https://localhost:8443/apps/paper-co/", payload.Apps[0].URL)

	// Remove
	rmCmd := uiCmdWithDeps(factory)
	var rmOut bytes.Buffer
	rmCmd.SetOut(&rmOut)
	rmCmd.SetErr(&rmOut)
	rmCmd.SetArgs([]string{"remove", "paper-co"})
	require.NoError(t, rmCmd.Execute())

	ok, err = svc.FileExists(testutil.Context(t), filepath.Join(constants.UIAppsDirname, "paper-co", "index.html"))
	require.NoError(t, err)
	assert.False(t, ok)
	// Removing a nonexistent app returns ErrNotFound
	rmMissing := uiCmdWithDeps(factory)
	rmMissing.SetArgs([]string{"remove", "paper-co"})
	require.ErrorIs(t, rmMissing.Execute(), constants.ErrNotFound)
}

func TestUIInstall_RejectsUnsafeSources(t *testing.T) {
	t.Parallel()
	_, factory := newTestUIFileSvcFactory(t)

	t.Run("missing index.html", func(t *testing.T) {
		t.Parallel()
		src := testutil.TempDir(t)
		require.NoError(t, os.WriteFile(filepath.Join(src, "app.js"), []byte("console.log(1)"), constants.PermFilePrivate))
		cmd := uiCmdWithDeps(factory)
		cmd.SetArgs([]string{"install", "no-index", src})
		require.ErrorIs(t, cmd.Execute(), constants.ErrValidationFailed)
	})

	t.Run("dotfile rejected", func(t *testing.T) {
		t.Parallel()
		src := testutil.TempDir(t)
		require.NoError(t, os.WriteFile(filepath.Join(src, "index.html"), []byte("ok"), constants.PermFilePrivate))
		require.NoError(t, os.WriteFile(filepath.Join(src, ".env"), []byte("SECRET=1"), constants.PermFilePrivate))
		cmd := uiCmdWithDeps(factory)
		cmd.SetArgs([]string{"install", "dotfile-app", src})
		require.ErrorIs(t, cmd.Execute(), constants.ErrValidationFailed)
	})

	t.Run("disallowed extension rejected", func(t *testing.T) {
		t.Parallel()
		src := testutil.TempDir(t)
		require.NoError(t, os.WriteFile(filepath.Join(src, "index.html"), []byte("ok"), constants.PermFilePrivate))
		require.NoError(t, os.WriteFile(filepath.Join(src, "run.sh"), []byte("#!/bin/sh"), constants.PermFilePrivate))
		cmd := uiCmdWithDeps(factory)
		cmd.SetArgs([]string{"install", "shell-app", src})
		require.ErrorIs(t, cmd.Execute(), constants.ErrValidationFailed)
	})

	t.Run("symlink rejected", func(t *testing.T) {
		t.Parallel()
		src := testutil.TempDir(t)
		outside := filepath.Join(testutil.TempDir(t), "secret.txt")
		require.NoError(t, os.WriteFile(outside, []byte("secret"), constants.PermFilePrivate))
		require.NoError(t, os.WriteFile(filepath.Join(src, "index.html"), []byte("ok"), constants.PermFilePrivate))
		testutil.Symlink(t, outside, filepath.Join(src, "leak.txt"))
		cmd := uiCmdWithDeps(factory)
		cmd.SetArgs([]string{"install", "symlink-app", src})
		require.ErrorIs(t, cmd.Execute(), constants.ErrValidationFailed)
	})
}

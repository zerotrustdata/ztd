// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/agent"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func newAgentScratchFiles(t *testing.T) fs.RuntimeFileService {
	t.Helper()
	files, err := fs.NewRuntimeFileService(testutil.TempDir(t), nil)
	require.NoError(t, err)
	return files
}

func agentScratchFileSvcFactory(t *testing.T) func(string, *slog.Logger) (fs.RuntimeFileService, error) {
	t.Helper()
	files := newAgentScratchFiles(t)
	return func(string, *slog.Logger) (fs.RuntimeFileService, error) { return files, nil }
}

func createFakeAgentBinary(t *testing.T, agentName string) {
	t.Helper()
	binDir := testutil.TempDir(t)
	if runtime.GOOS == "windows" {
		agentName += ".exe"
	}
	binPath := filepath.Join(binDir, agentName)
	require.NoError(t, os.WriteFile(binPath, []byte("#!/bin/sh\nexit 0\n"), 0755))

	originalPath := os.Getenv("PATH")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+originalPath)
}

func TestPrepareAgentLaunch_AllRegisteredAgents_VerifyTrue(t *testing.T) {
	for _, integration := range agent.All() {
		t.Run(string(integration.ID), func(t *testing.T) {
			tmpHome := testutil.TempDir(t)
			t.Setenv("HOME", tmpHome)
			t.Setenv("USERPROFILE", tmpHome)
			createFakeAgentBinary(t, integration.BinaryName)

			configPath, cleanup, launchArgs, err := prepareAgentLaunch(context.Background(), newAgentScratchFiles(t), string(integration.ID), string(integration.ID), true)
			require.NoError(t, err)
			if cleanup != nil {
				t.Cleanup(cleanup)
			}

			assert.NotEmpty(t, configPath)
			assert.FileExists(t, configPath)

			switch integration.ID {
			case constants.AgentBinaryClaude:
				assert.Contains(t, launchArgs, "--strict-mcp-config")
				assert.Contains(t, launchArgs, "--disallowed-tools")
				assert.Contains(t, strings.Join(launchArgs, " "), "--mcp-config")
			case constants.AgentBinaryGoose:
				assert.Contains(t, launchArgs, "--no-profile")
				assert.Contains(t, launchArgs, "session")
				assert.Contains(t, launchArgs, "--with-extension")
			default:
				assert.Empty(t, launchArgs)
			}

			data, err := os.ReadFile(configPath)
			require.NoError(t, err)
			assert.Contains(t, string(data), string(integration.ID))
			assert.Contains(t, string(data), "stdio")
		})
	}
}

func TestPrepareAgentLaunch_CursorFallsBackToAgentAlias(t *testing.T) {
	tmpHome := testutil.TempDir(t)
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("PATH", "")
	createFakeAgentBinary(t, "agent")

	configPath, cleanup, launchArgs, err := prepareAgentLaunch(context.Background(), newAgentScratchFiles(t), "cursor", "cursor", true)
	require.NoError(t, err)
	if cleanup != nil {
		t.Cleanup(cleanup)
	}

	assert.Equal(t, filepath.Join(tmpHome, ".cursor", "mcp.json"), configPath)
	assert.FileExists(t, configPath)
	assert.Empty(t, launchArgs)
}

func TestPrepareAgentLaunch_VerifyFalse_SkipsVerification(t *testing.T) {
	tmpHome := testutil.TempDir(t)
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	createFakeAgentBinary(t, "claude")

	configPath, cleanup, launchArgs, err := prepareAgentLaunch(context.Background(), newAgentScratchFiles(t), "claude", "claude", false)
	require.NoError(t, err)
	if cleanup != nil {
		t.Cleanup(cleanup)
	}

	assert.NotEmpty(t, configPath)
	assert.FileExists(t, configPath)
	assert.Contains(t, launchArgs, "--strict-mcp-config")
}

func TestPrepareAgentLaunch_UnsupportedAgent(t *testing.T) {
	tmpHome := testutil.TempDir(t)
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	createFakeAgentBinary(t, "unknown-agent")

	_, _, _, err := prepareAgentLaunch(context.Background(), newAgentScratchFiles(t), "unknown-agent", "unknown-agent", true)
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrAgentNotFound)
}

func TestPrepareAgentLaunch_AgentNotInPath(t *testing.T) {
	tmpHome := testutil.TempDir(t)
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("PATH", "")

	_, _, _, err := prepareAgentLaunch(context.Background(), newAgentScratchFiles(t), "claude", "claude", true)
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrAgentNotInPath)
}

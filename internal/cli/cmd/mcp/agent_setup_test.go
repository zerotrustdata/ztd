// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/agent"
	authcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/auth"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestAgentSetup_ConfigOnlyWritesAndVerifiesEveryRegisteredAgent(t *testing.T) {
	for _, integration := range agent.All() {
		t.Run(string(integration.ID), func(t *testing.T) {
			home := testutil.TempDir(t)
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			// Binary need not exist in PATH for `agent setup` (e.g., IDE installs).
			t.Setenv("PATH", "")

			cmd := agentSetupCmdWithConfig(agentScratchFileSvcFactory(t), authcmd.PanickingEnrollerFactory())
			root, buf := wrapWithJSONRoot(t, cmd, false)
			root.SetArgs([]string{"setup", string(integration.ID), "--config-only"})
			require.NoError(t, root.Execute())

			out := buf.String()
			if integration.IsEphemeralConfig() {
				assert.Contains(t, out, "Ready "+string(integration.ID))
				assert.Contains(t, out, "ztd mcp agent run "+string(integration.ID))
			} else {
				assert.Contains(t, out, "Configured "+string(integration.ID))
				targetPath := integration.TargetConfigPath(home)
				assert.FileExists(t, targetPath)
				data, err := os.ReadFile(targetPath)
				require.NoError(t, err)
				assert.Contains(t, string(data), string(integration.ID))
			}
			assert.Contains(t, out, "tool-interception checks passed")
		})
	}
}

func TestAgentSetup_ConfigOnlyJSONOutput(t *testing.T) {
	home := testutil.TempDir(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cmd := agentSetupCmdWithConfig(agentScratchFileSvcFactory(t), authcmd.PanickingEnrollerFactory())
	root, buf := wrapWithJSONRoot(t, cmd, true)
	root.SetArgs([]string{"setup", "vscode", "--config-only"})
	require.NoError(t, root.Execute())

	var decoded agentSetupJSON
	require.NoError(t, json.Unmarshal(buf.Bytes(), &decoded))
	assert.Equal(t, "vscode", decoded.Agent)
	assert.Equal(t, "json", decoded.ConfigFormat)
	assert.NotEmpty(t, decoded.ConfigPath)
	assert.False(t, decoded.Ephemeral)
	assert.Equal(t, "partial", decoded.ToolLockdown)
	assert.False(t, decoded.Enrolled)
	assert.True(t, decoded.Verified)
}

func TestAgentSetup_UnknownAgentAndInvalidPostureFailClosed(t *testing.T) {
	t.Run("unknown agent", func(t *testing.T) {
		cmd := agentSetupCmdWithConfig(agentScratchFileSvcFactory(t), authcmd.PanickingEnrollerFactory())
		cmd.SetArgs([]string{"unknown-agent", "--config-only"})
		err := cmd.Execute()
		require.ErrorIs(t, err, constants.ErrAgentNotFound)
	})

	t.Run("invalid posture rejected before file service or enrollment", func(t *testing.T) {
		cmd := agentSetupCmdWithConfig(agentScratchFileSvcFactory(t), authcmd.PanickingEnrollerFactory())
		cmd.SetArgs([]string{"cursor", "--posture", "bogus"})
		err := cmd.Execute()
		require.ErrorIs(t, err, constants.ErrInvalidPosture)
	})
}

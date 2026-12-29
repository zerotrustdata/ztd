// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestAll_ListsExactlyTheSupportedAgents(t *testing.T) {
	ids := make([]constants.AgentBinary, 0, len(registry))
	for _, integration := range All() {
		ids = append(ids, integration.ID)
	}
	assert.Equal(t, []constants.AgentBinary{
		constants.AgentBinaryClaude,
		constants.AgentBinaryCline,
		constants.AgentBinaryCodex,
		constants.AgentBinaryCursor,
		constants.AgentBinaryDevin,
		constants.AgentBinaryGemini,
		constants.AgentBinaryGoose,
		constants.AgentBinaryHermes,
		constants.AgentBinaryOpenClaw,
		constants.AgentBinaryOpenCode,
		constants.AgentBinaryVSCode,
	}, ids)
}

func TestAll_ReturnsACopy(t *testing.T) {
	all := All()
	all[0].DisplayName = "mutated"
	assert.NotEqual(t, "mutated", All()[0].DisplayName)
}

func TestRegistry_EveryEntryIsFullyDefined(t *testing.T) {
	for _, integration := range All() {
		t.Run(string(integration.ID), func(t *testing.T) {
			assert.NotEmpty(t, integration.DisplayName)
			assert.NotEmpty(t, integration.BinaryName)
			assert.NotEmpty(t, integration.ConfigFormat)
			assert.NotEmpty(t, integration.ConfigStrategy)
			assert.NotEmpty(t, integration.LaunchStrategy)
			assert.NotEmpty(t, integration.ToolLockdown)
			assert.NotEmpty(t, integration.LockdownNote)
			assert.NotEmpty(t, integration.VerifyHooks, "an agent without verify hooks cannot prove its lockdown")
			if integration.IsEphemeralConfig() {
				assert.Empty(t, integration.TargetConfigPath("/home/user"))
			} else {
				assert.NotEmpty(t, integration.TargetConfigPath("/home/user"))
			}
		})
	}
}

func TestRegistry_LockdownLevelsAreAccurate(t *testing.T) {
	strictAgents := map[constants.AgentBinary]bool{
		constants.AgentBinaryClaude: true,
		constants.AgentBinaryGemini: true,
		constants.AgentBinaryGoose:  true,
	}
	for _, integration := range All() {
		want := LockdownPartial
		if strictAgents[integration.ID] {
			want = LockdownStrict
		}
		assert.Equal(t, want, integration.ToolLockdown, string(integration.ID))
	}
}

func TestResolveBinary_TriesPrimaryThenAliases(t *testing.T) {
	cursor := mustLookup(t, constants.AgentBinaryCursor)

	t.Run("prefers primary binary", func(t *testing.T) {
		got, err := cursor.ResolveBinary(func(name string) (string, error) {
			if name == "cursor-agent" {
				return "/usr/local/bin/cursor-agent", nil
			}
			return "", errors.New("not found")
		})
		require.NoError(t, err)
		assert.Equal(t, "/usr/local/bin/cursor-agent", got)
	})

	t.Run("falls back to alias", func(t *testing.T) {
		got, err := cursor.ResolveBinary(func(name string) (string, error) {
			if name == "agent" {
				return "/home/user/.local/bin/agent", nil
			}
			return "", errors.New("not found")
		})
		require.NoError(t, err)
		assert.Equal(t, "/home/user/.local/bin/agent", got)
	})

	t.Run("missing binary returns ErrAgentNotInPath with setup hint", func(t *testing.T) {
		_, err := cursor.ResolveBinary(func(string) (string, error) {
			return "", errors.New("not found")
		})
		require.ErrorIs(t, err, constants.ErrAgentNotInPath)
		assert.Contains(t, err.Error(), "cursor-agent / agent")
		assert.Contains(t, err.Error(), "ztd mcp agent setup cursor")
	})

	t.Run("nil lookPath fails closed", func(t *testing.T) {
		_, err := cursor.ResolveBinary(nil)
		require.ErrorIs(t, err, constants.ErrMissingRequiredField)
	})
}

func TestLookup(t *testing.T) {
	tests := []struct {
		name    string
		id      string
		want    constants.AgentBinary
		wantErr error
	}{
		{name: "exact", id: "claude", want: constants.AgentBinaryClaude},
		{name: "case insensitive", id: "CLAUDE", want: constants.AgentBinaryClaude},
		{name: "cursor", id: "cursor", want: constants.AgentBinaryCursor},
		{name: "opencode", id: "opencode", want: constants.AgentBinaryOpenCode},
		{name: "openclaw", id: "OpenClaw", want: constants.AgentBinaryOpenClaw},
		{name: "hermes", id: "hermes", want: constants.AgentBinaryHermes},
		{name: "vscode", id: "vscode", want: constants.AgentBinaryVSCode},
		{name: "cline", id: "cline", want: constants.AgentBinaryCline},
		{name: "goose", id: "goose", want: constants.AgentBinaryGoose},
		{name: "unknown agent", id: "unknown-agent", wantErr: constants.ErrAgentNotFound},
		{name: "empty", id: "", wantErr: constants.ErrAgentNotFound},
		{name: "shell-looking name is not executed or resolved", id: "npx", wantErr: constants.ErrAgentNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Lookup(tt.id)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got.ID)
		})
	}
}

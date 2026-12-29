// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func mustLookup(t *testing.T, id constants.AgentBinary) Integration {
	t.Helper()
	integration, err := Lookup(string(id))
	require.NoError(t, err)
	return integration
}

func TestStdioServerArgs_SelectsCredentialsByAppName(t *testing.T) {
	assert.Equal(t, []string{"mcp", "stdio", "--app", "claude"}, StdioServerArgs("claude"))
}

func TestWriteConfig_Goose_MergesExtensionAndPreservesExistingConfig(t *testing.T) {
	home := testutil.TempDir(t)
	configDir := filepath.Join(home, ".config", "goose")
	require.NoError(t, os.MkdirAll(configDir, 0o755))
	existingPath := filepath.Join(configDir, "config.yaml")
	existing := []byte("provider:\n  name: openai\n  model: gpt-4o\nextensions:\n  existing:\n    enabled: true\n    config:\n      type: stdio\n      name: existing\n      cmd: existing-cmd\n")
	require.NoError(t, os.WriteFile(existingPath, existing, 0o644))

	configPath, cleanup, err := mustLookup(t, constants.AgentBinaryGoose).WriteConfig(context.Background(), newScratchFiles(t), home, "/fake/ztd", "goose")
	require.NoError(t, err)
	assert.Nil(t, cleanup, "goose config is the user's real config, not a throwaway")
	assert.Equal(t, existingPath, configPath)

	backup, err := os.ReadFile(configPath + ".bak")
	require.NoError(t, err)
	assert.Equal(t, existing, backup)

	data, err := os.ReadFile(configPath)
	require.NoError(t, err)

	var cfg gooseConfig
	require.NoError(t, yaml.Unmarshal(data, &cfg))
	ztd := cfg.Extensions[constants.MCPServerNameZTD]
	assert.True(t, ztd.Enabled)
	assert.Equal(t, "/fake/ztd", ztd.Config.Cmd)
	assert.Equal(t, []string{"mcp", "stdio", "--app", "goose"}, ztd.Config.Args)
	assert.Contains(t, cfg.Extensions, "existing", "other extensions must survive the merge")

	var raw map[string]any
	require.NoError(t, yaml.Unmarshal(data, &raw))
	provider, ok := raw["provider"].(map[string]any)
	require.True(t, ok, "provider settings must survive the merge")
	assert.Equal(t, "openai", provider["name"])
}

func TestWriteConfig_Gemini_DisablesBuiltinToolsPreservesUserSettingsAndBacksUp(t *testing.T) {
	home := testutil.TempDir(t)
	geminiDir := filepath.Join(home, ".gemini")
	require.NoError(t, os.MkdirAll(geminiDir, 0o755))
	existing := []byte(`{"theme":"dark","selectedAuthType":"oauth","mcpServers":{"other":{"command":"other-cmd","args":[]}}}`)
	require.NoError(t, os.WriteFile(filepath.Join(geminiDir, "settings.json"), existing, 0o644))

	configPath, _, err := mustLookup(t, constants.AgentBinaryGemini).WriteConfig(context.Background(), newScratchFiles(t), home, "/fake/ztd", "gemini")
	require.NoError(t, err)

	backup, err := os.ReadFile(configPath + ".bak")
	require.NoError(t, err)
	assert.Equal(t, existing, backup)

	data, err := os.ReadFile(configPath)
	require.NoError(t, err)
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &raw))
	assert.Equal(t, `"dark"`, string(raw["theme"]), "unknown user settings must survive merge")
	assert.Equal(t, `"oauth"`, string(raw["selectedAuthType"]))

	var settings geminiSettings
	require.NoError(t, json.Unmarshal(data, &settings))
	assert.Contains(t, settings.MCPServers, "other")
	assert.Equal(t, []string{"mcp", "stdio", "--app", "gemini"}, settings.MCPServers[constants.MCPServerNameZTD].Args)
	require.NotNil(t, settings.Tools)
	assert.NotNil(t, settings.Tools.Core)
	assert.Empty(t, settings.Tools.Core)
}

func TestWriteConfig_Gemini_RejectsCorruptExistingSettings(t *testing.T) {
	home := testutil.TempDir(t)
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".gemini"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".gemini", "settings.json"), []byte(`{not json`), 0o644))

	_, _, err := mustLookup(t, constants.AgentBinaryGemini).WriteConfig(context.Background(), newScratchFiles(t), home, "/fake/ztd", "gemini")
	require.ErrorIs(t, err, constants.ErrInvalidJSONResponse)
}

func TestWriteConfig_Codex_UpsertsTOMLSectionAndPreservesExistingConfig(t *testing.T) {
	home := testutil.TempDir(t)
	codexDir := filepath.Join(home, ".codex")
	require.NoError(t, os.MkdirAll(codexDir, 0o755))
	existing := []byte("# user comment\nmodel = \"gpt-5.2-codex\"\n\n[mcp_servers.other]\ncommand = \"npx\"\nargs = [\"-y\", \"other\"]\n\n[mcp_servers.ztd]\ncommand = \"/old/ztd\"\nargs = [\"old\"]\n\n[mcp_servers.ztd.env]\nFOO = \"bar\"\n\n[profiles.fast]\nmodel = \"gpt-5-mini\"\n")
	require.NoError(t, os.WriteFile(filepath.Join(codexDir, "config.toml"), existing, 0o644))

	configPath, cleanup, err := mustLookup(t, constants.AgentBinaryCodex).WriteConfig(context.Background(), newScratchFiles(t), home, "/fake/ztd", "codex")
	require.NoError(t, err)
	assert.Nil(t, cleanup)

	backup, err := os.ReadFile(configPath + ".bak")
	require.NoError(t, err)
	assert.Equal(t, existing, backup)

	data, err := os.ReadFile(configPath)
	require.NoError(t, err)
	content := string(data)
	assert.Contains(t, content, "# user comment")
	assert.Contains(t, content, `model = "gpt-5.2-codex"`)
	assert.Contains(t, content, "[mcp_servers.other]")
	assert.Contains(t, content, "[profiles.fast]")
	assert.NotContains(t, content, "/old/ztd")
	assert.NotContains(t, content, "[mcp_servers.ztd.env]")

	cmd, args, found, err := parseTOMLMCPServer(data, constants.MCPServerNameZTD)
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, "/fake/ztd", cmd)
	assert.Equal(t, []string{"mcp", "stdio", "--app", "codex"}, args)
}

func TestWriteConfig_CursorAndCline_MergeExistingServers(t *testing.T) {
	for _, id := range []constants.AgentBinary{constants.AgentBinaryCursor, constants.AgentBinaryCline} {
		t.Run(string(id), func(t *testing.T) {
			home := testutil.TempDir(t)
			integration := mustLookup(t, id)
			targetPath := integration.TargetConfigPath(home)
			require.NoError(t, os.MkdirAll(filepath.Dir(targetPath), 0o755))
			require.NoError(t, os.WriteFile(targetPath, []byte(`{"mcpServers":{"other":{"command":"other","args":[]}}}`), 0o644))

			configPath, cleanup, err := integration.WriteConfig(context.Background(), newScratchFiles(t), home, "/fake/ztd", string(id))
			require.NoError(t, err)
			assert.Nil(t, cleanup)
			assert.Equal(t, targetPath, configPath)
			assert.FileExists(t, configPath+".bak")

			data, err := os.ReadFile(configPath)
			require.NoError(t, err)
			var cfg mcpConfig
			require.NoError(t, json.Unmarshal(data, &cfg))
			assert.Contains(t, cfg.MCPServers, "other")
			assert.Equal(t, "/fake/ztd", cfg.MCPServers[constants.MCPServerNameZTD].Command)
			assert.Equal(t, StdioServerArgs(string(id)), cfg.MCPServers[constants.MCPServerNameZTD].Args)
		})
	}
}

func TestWriteConfig_VSCode_WritesStdioServerAndPreservesOtherServers(t *testing.T) {
	home := testutil.TempDir(t)
	integration := mustLookup(t, constants.AgentBinaryVSCode)
	targetPath := integration.TargetConfigPath(home)
	require.NoError(t, os.MkdirAll(filepath.Dir(targetPath), 0o755))
	require.NoError(t, os.WriteFile(targetPath, []byte(`{"inputs":[],"servers":{"other":{"type":"stdio","command":"npx","args":[]}}}`), 0o644))

	configPath, cleanup, err := integration.WriteConfig(context.Background(), newScratchFiles(t), home, "/fake/ztd", "vscode")
	require.NoError(t, err)
	assert.Nil(t, cleanup)
	assert.Equal(t, targetPath, configPath)

	data, err := os.ReadFile(configPath)
	require.NoError(t, err)
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &raw))
	assert.Contains(t, raw, "inputs", "VS Code inputs array must survive merge")

	var cfg vsCodeConfig
	require.NoError(t, json.Unmarshal(data, &cfg))
	assert.Contains(t, cfg.Servers, "other")
	ztd := cfg.Servers[constants.MCPServerNameZTD]
	assert.Equal(t, constants.MCPTransportStdio, ztd.Type)
	assert.Equal(t, "/fake/ztd", ztd.Command)
	assert.Equal(t, []string{"mcp", "stdio", "--app", "vscode"}, ztd.Args)
}

func TestWriteConfig_OpenCode_WritesLocalServerAndDeniesBuiltinPermissions(t *testing.T) {
	home := testutil.TempDir(t)
	integration := mustLookup(t, constants.AgentBinaryOpenCode)
	targetPath := integration.TargetConfigPath(home)
	require.NoError(t, os.MkdirAll(filepath.Dir(targetPath), 0o755))
	require.NoError(t, os.WriteFile(targetPath, []byte(`{"model":"anthropic/claude-sonnet-4-5","mcp":{"servers":{"other":{"type":"local","command":["other"]}}}}`), 0o644))

	configPath, cleanup, err := integration.WriteConfig(context.Background(), newScratchFiles(t), home, "/fake/ztd", "opencode")
	require.NoError(t, err)
	assert.Nil(t, cleanup)

	data, err := os.ReadFile(configPath)
	require.NoError(t, err)
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &raw))
	assert.Equal(t, `"anthropic/claude-sonnet-4-5"`, string(raw["model"]))

	var cfg openCodeConfig
	require.NoError(t, json.Unmarshal(data, &cfg))
	assert.Equal(t, openCodeSchemaURL, cfg.Schema)
	require.NotNil(t, cfg.MCP)
	assert.Contains(t, cfg.MCP.Servers, "other")
	ztd := cfg.MCP.Servers[constants.MCPServerNameZTD]
	assert.Equal(t, "local", ztd.Type)
	assert.Equal(t, []string{"/fake/ztd", "mcp", "stdio", "--app", "opencode"}, ztd.Command)
	assert.False(t, ztd.Disabled)
	for _, tool := range openCodeDeniedPermissions {
		assert.Equal(t, "deny", cfg.Permission[tool])
	}
}

func TestWriteConfig_OpenClaw_WritesServerAndMergesToolGroupDenies(t *testing.T) {
	home := testutil.TempDir(t)
	integration := mustLookup(t, constants.AgentBinaryOpenClaw)
	targetPath := integration.TargetConfigPath(home)
	require.NoError(t, os.MkdirAll(filepath.Dir(targetPath), 0o755))
	require.NoError(t, os.WriteFile(targetPath, []byte(`{"gateway":{"port":18789},"tools":{"deny":["browser","group:fs"]}}`), 0o644))

	configPath, cleanup, err := integration.WriteConfig(context.Background(), newScratchFiles(t), home, "/fake/ztd", "openclaw")
	require.NoError(t, err)
	assert.Nil(t, cleanup)

	data, err := os.ReadFile(configPath)
	require.NoError(t, err)
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &raw))
	assert.Contains(t, raw, "gateway", "gateway config must survive merge")

	var cfg openClawConfig
	require.NoError(t, json.Unmarshal(data, &cfg))
	require.NotNil(t, cfg.MCP)
	assert.Equal(t, "/fake/ztd", cfg.MCP.Servers[constants.MCPServerNameZTD].Command)
	assert.Equal(t, []string{"mcp", "stdio", "--app", "openclaw"}, cfg.MCP.Servers[constants.MCPServerNameZTD].Args)
	require.NotNil(t, cfg.Tools)
	assert.Equal(t, []string{"browser", "group:fs", "group:runtime", "group:web"}, cfg.Tools.Deny)
}

func TestWriteConfig_Hermes_MergesYAMLAndDisablesBuiltinToolsets(t *testing.T) {
	home := testutil.TempDir(t)
	integration := mustLookup(t, constants.AgentBinaryHermes)
	targetPath := integration.TargetConfigPath(home)
	require.NoError(t, os.MkdirAll(filepath.Dir(targetPath), 0o755))
	existing := []byte("model:\n  default: hermes-4\nagent:\n  disabled_toolsets:\n    - memory\n    - web\nmcp_servers:\n  other:\n    command: other-cmd\n")
	require.NoError(t, os.WriteFile(targetPath, existing, 0o644))

	configPath, cleanup, err := integration.WriteConfig(context.Background(), newScratchFiles(t), home, "/fake/ztd", "hermes")
	require.NoError(t, err)
	assert.Nil(t, cleanup)
	assert.FileExists(t, configPath+".bak")

	data, err := os.ReadFile(configPath)
	require.NoError(t, err)
	var cfg hermesConfig
	require.NoError(t, yaml.Unmarshal(data, &cfg))
	assert.Contains(t, cfg.MCPServers, "other")
	assert.Equal(t, "/fake/ztd", cfg.MCPServers[constants.MCPServerNameZTD].Command)
	assert.Equal(t, []string{"mcp", "stdio", "--app", "hermes"}, cfg.MCPServers[constants.MCPServerNameZTD].Args)
	require.NotNil(t, cfg.Agent)
	assert.Equal(t, []string{"memory", "web", "terminal", "file", "browser"}, cfg.Agent.DisabledToolsets)
}

func TestWriteConfig_Devin_WritesOnlyTheZTDServer(t *testing.T) {
	home := testutil.TempDir(t)

	configPath, _, err := mustLookup(t, constants.AgentBinaryDevin).WriteConfig(context.Background(), newScratchFiles(t), home, "/fake/ztd", "devin")
	require.NoError(t, err)

	data, err := os.ReadFile(configPath)
	require.NoError(t, err)
	var cfg mcpConfig
	require.NoError(t, json.Unmarshal(data, &cfg))
	require.Len(t, cfg.MCPServers, 1)
	assert.Equal(t, []string{"mcp", "stdio", "--app", "devin"}, cfg.MCPServers[constants.MCPServerNameZTD].Args,
		"the agent's stdio bridge must select its credentials by app name, not env or paths")
}

func TestWriteConfig_TempJSON_ListsNativeToolsAndCleansUp(t *testing.T) {
	files := newScratchFiles(t)
	configPath, cleanup, err := mustLookup(t, constants.AgentBinaryClaude).WriteConfig(context.Background(), files, testutil.TempDir(t), "/fake/ztd", "claude")
	require.NoError(t, err)
	require.NotNil(t, cleanup)
	_, err = files.Rel(configPath)
	require.NoError(t, err, "the throwaway config must live under the runtime dir")

	data, err := os.ReadFile(configPath)
	require.NoError(t, err)
	var cfg mcpConfig
	require.NoError(t, json.Unmarshal(data, &cfg))
	assert.Equal(t, nativeToolsToDisable, cfg.ExcludeTools)
	assert.Contains(t, cfg.MCPServers, constants.MCPServerNameZTD)

	cleanup()
	_, err = os.Stat(configPath)
	require.ErrorIs(t, err, os.ErrNotExist)
	scratch, err := files.ReadDir(context.Background(), constants.TmpDirname)
	require.NoError(t, err)
	assert.Empty(t, scratch, "cleanup must remove the scratch directory")
}

func TestWriteConfig_UnknownStrategyFailsClosed(t *testing.T) {
	_, _, err := Integration{ID: "bogus", ConfigStrategy: "bogus"}.WriteConfig(context.Background(), newScratchFiles(t), testutil.TempDir(t), "/fake/ztd", "bogus")
	require.ErrorIs(t, err, constants.ErrAgentNotSupported)
}

func TestRenderConfig_EveryRegisteredAgentProducesNativeSnippet(t *testing.T) {
	for _, integration := range All() {
		t.Run(string(integration.ID), func(t *testing.T) {
			rendered, err := integration.RenderConfig("/home/user", "/fake/ztd", string(integration.ID))
			require.NoError(t, err)
			assert.Equal(t, integration.ConfigFormat, rendered.Format)
			assert.Contains(t, rendered.Snippet, "/fake/ztd")
			assert.Contains(t, rendered.Snippet, string(integration.ID))
			assert.Contains(t, rendered.Snippet, "stdio")
			if integration.IsEphemeralConfig() {
				assert.Empty(t, rendered.Path)
			} else {
				assert.NotEmpty(t, rendered.Path)
			}
		})
	}
}

func TestLaunchArgs(t *testing.T) {
	tests := []struct {
		id   constants.AgentBinary
		want []string
	}{
		{constants.AgentBinaryClaude, []string{"--mcp-config", "/tmp/cfg.json", "--strict-mcp-config", "--disallowed-tools", strings.Join(nativeToolsToDisable, ",")}},
		{constants.AgentBinaryCline, []string{}},
		{constants.AgentBinaryCodex, []string{}},
		{constants.AgentBinaryCursor, []string{}},
		{constants.AgentBinaryDevin, []string{}},
		{constants.AgentBinaryGemini, []string{}},
		{constants.AgentBinaryGoose, []string{"session", "--no-profile", "--with-extension", "/fake/ztd mcp stdio --app goose"}},
		{constants.AgentBinaryHermes, []string{}},
		{constants.AgentBinaryOpenClaw, []string{}},
		{constants.AgentBinaryOpenCode, []string{}},
		{constants.AgentBinaryVSCode, []string{}},
	}
	for _, tt := range tests {
		t.Run(string(tt.id), func(t *testing.T) {
			got, err := mustLookup(t, tt.id).LaunchArgs("/tmp/cfg.json", "/fake/ztd", string(tt.id))
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestRewriteGooseLaunch_OneShotUsesRun(t *testing.T) {
	base := []string{"session", "--no-profile", "--with-extension", "/fake/ztd mcp stdio --app goose"}
	cases := []struct {
		name  string
		extra []string
		want  string
	}{
		{name: "interactive", extra: []string{"--provider", "ollama"}, want: "session"},
		{name: "short text", extra: []string{"-t", "echo"}, want: "run"},
		{name: "long text equals", extra: []string{"--text=echo"}, want: "run"},
		{name: "instructions", extra: []string{"-i", "task.md"}, want: "run"},
		{name: "recipe", extra: []string{"--recipe", "demo"}, want: "run"},
		{name: "provider and model only", extra: []string{"--provider", "ollama", "--model", "qwen2.5:0.5b"}, want: "session"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got := RewriteGooseLaunch(base, tt.extra)
			assert.Equal(t, tt.want, got[0])
			assert.Equal(t, base[1:], got[1:])
			if tt.want == "session" {
				assert.Equal(t, base, got)
			} else {
				assert.Equal(t, "session", base[0], "the default launch args stay interactive")
			}
		})
	}
	assert.Equal(t, []string{"--mcp-config"}, RewriteGooseLaunch([]string{"--mcp-config"}, []string{"-t", "x"}))
}

func TestNativeToolsToDisable_CoversEveryExecutionAndEgressTool(t *testing.T) {
	required := []string{
		"Bash", "PowerShell", "Monitor",
		"Read", "Write", "Edit", "NotebookEdit", "Glob", "Grep",
		"EnterWorktree", "ExitWorktree",
		"WebSearch", "WebFetch", "PushNotification", "RemoteTrigger",
		"Artifact", "ArtifactComments", "ArtifactData", "DesignSync",
		"Agent", "Skill", "ListAgents", "SendMessage",
		"CronCreate", "CronDelete", "CronList", "ScheduleWakeup",
	}
	assert.ElementsMatch(t, required, nativeToolsToDisable,
		"every built-in that can execute, touch files, reach the network, spawn agents, or schedule work must be disallowed")
}

func TestLaunchArgs_ClaudeOmitsUnavailableToolRules(t *testing.T) {
	args, err := mustLookup(t, constants.AgentBinaryClaude).LaunchArgs("/tmp/cfg.json", "/fake/ztd", "claude")
	require.NoError(t, err)
	for index, arg := range args {
		if arg == "--disallowed-tools" {
			require.Less(t, index+1, len(args))
			denied := strings.Split(args[index+1], ",")
			assert.NotContains(t, denied, "REPL", "Claude warns when a deny rule matches no tool")
			assert.NotContains(t, denied, "MultiEdit", "Claude warns when a deny rule matches no tool")
			return
		}
	}
	t.Fatal("Claude launch args must disable native tools")
}

func TestLaunchArgs_UnknownStrategyFailsClosed(t *testing.T) {
	_, err := Integration{ID: "bogus", LaunchStrategy: "bogus"}.LaunchArgs("/tmp/cfg.json", "/fake/ztd", "bogus")
	require.ErrorIs(t, err, constants.ErrAgentNotSupported)
}

func TestResolveHomeDir_PrefersUserHomeDir(t *testing.T) {
	home := testutil.TempDir(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	got, err := ResolveHomeDir()
	require.NoError(t, err)
	assert.Equal(t, home, got)
}

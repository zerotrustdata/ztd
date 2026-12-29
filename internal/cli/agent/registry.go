// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Package agent is the single source of truth for the external coding agents
// that `ztd mcp agent` can configure, verify, and launch. Each supported agent
// is one Integration entry; config writing, config rendering, launch arguments,
// and tool-interception verification are all driven from that entry. The
// launcher prepares identity and config; the Gateway governs execution.
package agent

import (
	"fmt"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/paths"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// ConfigFormat identifies the serialization format of an agent's MCP config.
type ConfigFormat string

const (
	ConfigFormatJSON ConfigFormat = "json"
	ConfigFormatYAML ConfigFormat = "yaml"
	ConfigFormatTOML ConfigFormat = "toml"
)

// ConfigStrategy selects how an agent's MCP configuration is written.
type ConfigStrategy string

const (
	// ConfigTempJSON writes a throwaway mcpServers JSON file passed to the agent
	// by flag (Claude Code).
	ConfigTempJSON ConfigStrategy = "temp_json"
	// ConfigClineJSON merges the ztd server into Cline's cline_mcp_settings.json.
	ConfigClineJSON ConfigStrategy = "cline_json"
	// ConfigCodexTOML upserts [mcp_servers.ztd] in OpenAI Codex's config.toml.
	ConfigCodexTOML ConfigStrategy = "codex_toml"
	// ConfigCursorJSON merges the ztd server into Cursor's mcp.json.
	ConfigCursorJSON ConfigStrategy = "cursor_json"
	// ConfigDevinJSON writes mcpServers JSON to the Devin CLI config file.
	ConfigDevinJSON ConfigStrategy = "devin_json"
	// ConfigGeminiSettings merges the ztd server and an empty tools.core list
	// into Gemini's settings.json while preserving other user settings.
	ConfigGeminiSettings ConfigStrategy = "gemini_settings"
	// ConfigGooseYAML merges the ztd extension into Goose's config.yaml.
	ConfigGooseYAML ConfigStrategy = "goose_yaml"
	// ConfigHermesYAML merges the ztd server and disabled built-in toolsets into
	// Hermes Agent's config.yaml.
	ConfigHermesYAML ConfigStrategy = "hermes_yaml"
	// ConfigOpenClawJSON merges the ztd server and built-in tool group denials
	// into OpenClaw's openclaw.json.
	ConfigOpenClawJSON ConfigStrategy = "openclaw_json"
	// ConfigOpenCodeJSON merges the ztd local server and built-in tool permission
	// denials into OpenCode's opencode.json.
	ConfigOpenCodeJSON ConfigStrategy = "opencode_json"
	// ConfigVSCodeJSON merges the ztd stdio server into VS Code's user mcp.json.
	ConfigVSCodeJSON ConfigStrategy = "vscode_json"
)

// LaunchStrategy selects the argv the agent binary is started with.
type LaunchStrategy string

const (
	// LaunchMCPConfigFlags passes the generated config and native-tool lockdown
	// by flag (--mcp-config, --strict-mcp-config, --disallowed-tools).
	LaunchMCPConfigFlags LaunchStrategy = "mcp_config_flags"
	// LaunchGooseExtension starts a profile-less Goose session with ztd as the
	// only extension.
	LaunchGooseExtension LaunchStrategy = "goose_extension"
	// LaunchConfigOnly starts the agent with no extra arguments; everything the
	// agent needs is in its config file.
	LaunchConfigOnly LaunchStrategy = "config_only"
)

// ToolLockdown states how completely the launcher can disable an agent's
// built-in tools so that every action must route through the Gateway.
type ToolLockdown string

const (
	// LockdownHermetic means OS/kernel sandboxing confines the agent process
	// in addition to MCP tool configuration, closing native-tool side channels.
	LockdownHermetic ToolLockdown = "hermetic"
	// LockdownStrict means every built-in tool is disabled by the launcher.
	LockdownStrict ToolLockdown = "strict"
	// LockdownPartial means ztd is configured as an MCP server (with any
	// best-effort built-in tool denials the agent supports), but native side
	// channels may remain active unless --sandbox is enabled.
	LockdownPartial ToolLockdown = "partial"
)

// VerifyInput is what a VerifyHook inspects: the config the launcher just
// wrote and the argv it computed for the agent binary.
type VerifyInput struct {
	Files      fs.RuntimeFileService
	ConfigPath string
	LaunchArgs []string
}

// VerifyHook checks one aspect of tool interception. A failure wraps
// constants.ErrToolInterceptionVerification.
type VerifyHook func(VerifyInput) error

// Integration is the complete definition of one first-class supported agent.
// Adding an agent means adding one entry to registry, its config format
// handler, and its verify hooks.
type Integration struct {
	ID              constants.AgentBinary
	DisplayName     string
	BinaryName      string   // primary executable looked up on PATH
	BinaryAliases   []string // optional fallback executables looked up on PATH
	ConfigFormat    ConfigFormat
	ConfigStrategy  ConfigStrategy
	LaunchStrategy  LaunchStrategy
	ToolLockdown    ToolLockdown
	LockdownNote    string
	VerifyHooks     []VerifyHook
	SessionStrategy SessionStrategy
}

// registry lists every supported agent in alphabetical display order.
var registry = []Integration{
	{
		ID:             constants.AgentBinaryClaude,
		DisplayName:    "Anthropic Claude Desktop / Claude Code",
		BinaryName:     string(constants.AgentBinaryClaude),
		ConfigFormat:   ConfigFormatJSON,
		ConfigStrategy: ConfigTempJSON,
		LaunchStrategy: LaunchMCPConfigFlags,
		ToolLockdown:   LockdownStrict,
		LockdownNote:   "Disables built-in tools via --disallowed-tools and isolates MCP via --strict-mcp-config",
		VerifyHooks:    []VerifyHook{verifyMCPServersJSON, verifyStrictLaunchFlags},
	},
	{
		ID:             constants.AgentBinaryCline,
		DisplayName:    "Cline AI coding agent",
		BinaryName:     string(constants.AgentBinaryCline),
		ConfigFormat:   ConfigFormatJSON,
		ConfigStrategy: ConfigClineJSON,
		LaunchStrategy: LaunchConfigOnly,
		ToolLockdown:   LockdownPartial,
		LockdownNote:   "Configures ztd in cline_mcp_settings.json; native tools remain active without --sandbox",
		VerifyHooks:    []VerifyHook{verifyMCPServersJSON},
	},
	{
		ID:             constants.AgentBinaryCodex,
		DisplayName:    "OpenAI Codex / ChatGPT CLI",
		BinaryName:     string(constants.AgentBinaryCodex),
		ConfigFormat:   ConfigFormatTOML,
		ConfigStrategy: ConfigCodexTOML,
		LaunchStrategy: LaunchConfigOnly,
		ToolLockdown:   LockdownPartial,
		LockdownNote:   "Configures [mcp_servers.ztd] in config.toml; native tools remain active without --sandbox",
		VerifyHooks:    []VerifyHook{verifyCodexTOML},
	},
	{
		ID:             constants.AgentBinaryCursor,
		DisplayName:    "Cursor IDE / Cursor Agent CLI",
		BinaryName:     "cursor-agent",
		BinaryAliases:  []string{"agent"},
		ConfigFormat:   ConfigFormatJSON,
		ConfigStrategy: ConfigCursorJSON,
		LaunchStrategy: LaunchConfigOnly,
		ToolLockdown:   LockdownPartial,
		LockdownNote:   "Configures ztd in ~/.cursor/mcp.json; native tools remain active without --sandbox",
		VerifyHooks:    []VerifyHook{verifyMCPServersJSON},
	},
	{
		ID:             constants.AgentBinaryDevin,
		DisplayName:    "Devin CLI local coding agent",
		BinaryName:     string(constants.AgentBinaryDevin),
		ConfigFormat:   ConfigFormatJSON,
		ConfigStrategy: ConfigDevinJSON,
		LaunchStrategy: LaunchConfigOnly,
		ToolLockdown:   LockdownPartial,
		LockdownNote:   "Configures ztd as sole MCP server; native tools remain active without --sandbox",
		VerifyHooks:    []VerifyHook{verifyMCPServersJSON},
	},
	{
		ID:             constants.AgentBinaryGemini,
		DisplayName:    "Google Gemini CLI",
		BinaryName:     string(constants.AgentBinaryGemini),
		ConfigFormat:   ConfigFormatJSON,
		ConfigStrategy: ConfigGeminiSettings,
		LaunchStrategy: LaunchConfigOnly,
		ToolLockdown:   LockdownStrict,
		LockdownNote:   "Configures ztd in settings.json and sets tools.core to [] (empty allowlist)",
		VerifyHooks:    []VerifyHook{verifyMCPServersJSON, verifyGeminiToolsCoreEmpty},
	},
	{
		ID:              constants.AgentBinaryGoose,
		DisplayName:     "Goose AI coding assistant",
		BinaryName:      string(constants.AgentBinaryGoose),
		ConfigFormat:    ConfigFormatYAML,
		ConfigStrategy:  ConfigGooseYAML,
		LaunchStrategy:  LaunchGooseExtension,
		ToolLockdown:    LockdownStrict,
		LockdownNote:    "Launches with --no-profile --with-extension ztd (zero built-in extensions)",
		VerifyHooks:     []VerifyHook{verifyGooseLaunchFlags, verifyGooseExtensionEntry},
		SessionStrategy: SessionGooseRun,
	},
	{
		ID:             constants.AgentBinaryHermes,
		DisplayName:    "Nous Research Hermes Agent",
		BinaryName:     string(constants.AgentBinaryHermes),
		ConfigFormat:   ConfigFormatYAML,
		ConfigStrategy: ConfigHermesYAML,
		LaunchStrategy: LaunchConfigOnly,
		ToolLockdown:   LockdownPartial,
		LockdownNote:   "Configures mcp_servers.ztd and disables terminal/file/web/browser toolsets; pass --sandbox for kernel confinement",
		VerifyHooks:    []VerifyHook{verifyHermesYAML},
	},
	{
		ID:             constants.AgentBinaryOpenClaw,
		DisplayName:    "OpenClaw autonomous agent",
		BinaryName:     string(constants.AgentBinaryOpenClaw),
		ConfigFormat:   ConfigFormatJSON,
		ConfigStrategy: ConfigOpenClawJSON,
		LaunchStrategy: LaunchConfigOnly,
		ToolLockdown:   LockdownPartial,
		LockdownNote:   "Configures mcp.servers.ztd and denies group:runtime/fs/web; pass --sandbox for kernel confinement",
		VerifyHooks:    []VerifyHook{verifyOpenClawJSON},
	},
	{
		ID:             constants.AgentBinaryOpenCode,
		DisplayName:    "OpenCode CLI coding agent",
		BinaryName:     string(constants.AgentBinaryOpenCode),
		ConfigFormat:   ConfigFormatJSON,
		ConfigStrategy: ConfigOpenCodeJSON,
		LaunchStrategy: LaunchConfigOnly,
		ToolLockdown:   LockdownPartial,
		LockdownNote:   "Configures mcp.servers.ztd and denies built-in bash/read/edit/glob/grep/web permissions; pass --sandbox for kernel confinement",
		VerifyHooks:    []VerifyHook{verifyOpenCodeJSON},
	},
	{
		ID:             constants.AgentBinaryVSCode,
		DisplayName:    "Visual Studio Code (GitHub Copilot)",
		BinaryName:     "code",
		ConfigFormat:   ConfigFormatJSON,
		ConfigStrategy: ConfigVSCodeJSON,
		LaunchStrategy: LaunchConfigOnly,
		ToolLockdown:   LockdownPartial,
		LockdownNote:   "Configures ztd stdio server in VS Code user mcp.json; built-in editor tools remain active",
		VerifyHooks:    []VerifyHook{verifyVSCodeServersJSON},
	},
}

// All returns a copy of all supported integrations in display order.
func All() []Integration {
	out := make([]Integration, len(registry))
	for idx, integration := range registry {
		out[idx] = cloneIntegration(integration)
	}
	return out
}

// Lookup resolves an agent ID case-insensitively. An unknown ID wraps
// constants.ErrAgentNotFound.
func Lookup(id string) (Integration, error) {
	for _, integration := range registry {
		if strings.EqualFold(string(integration.ID), id) {
			return cloneIntegration(integration), nil
		}
	}
	return Integration{}, fmt.Errorf("%w: %q (supported agents: %s)", constants.ErrAgentNotFound, id, supportedIDs())
}

// IsEphemeralConfig reports whether the integration writes a throwaway config
// per launch rather than a persistent user configuration file.
func (i Integration) IsEphemeralConfig() bool {
	return i.ConfigStrategy == ConfigTempJSON
}

// TargetConfigPath returns the resolved persistent configuration path beneath
// homeDir, or an empty string for ephemeral-config integrations.
func (i Integration) TargetConfigPath(homeDir string) string {
	agentPaths := paths.GetAgentConfigPaths(homeDir)
	switch i.ConfigStrategy {
	case ConfigClineJSON:
		return agentPaths.ClineConfigPath
	case ConfigCodexTOML:
		return agentPaths.CodexConfigPath
	case ConfigCursorJSON:
		return agentPaths.CursorConfigPath
	case ConfigDevinJSON:
		return agentPaths.DevinConfigPath
	case ConfigGeminiSettings:
		return agentPaths.GeminiConfigPath
	case ConfigGooseYAML:
		return agentPaths.GooseYAMLConfigPath
	case ConfigHermesYAML:
		return agentPaths.HermesConfigPath
	case ConfigOpenClawJSON:
		return agentPaths.OpenClawConfigPath
	case ConfigOpenCodeJSON:
		return agentPaths.OpenCodeConfigPath
	case ConfigVSCodeJSON:
		return agentPaths.VSCodeConfigPath
	default:
		return ""
	}
}

// BinaryCandidates returns the ordered list of executable names to search on PATH.
func (i Integration) BinaryCandidates() []string {
	candidates := make([]string, 0, 1+len(i.BinaryAliases))
	if i.BinaryName != "" {
		candidates = append(candidates, i.BinaryName)
	}
	candidates = append(candidates, i.BinaryAliases...)
	return candidates
}

// ResolveBinary locates the agent's executable using lookPath, trying
// BinaryName first and then each entry in BinaryAliases.
func (i Integration) ResolveBinary(lookPath func(string) (string, error)) (string, error) {
	if lookPath == nil {
		return "", fmt.Errorf("agent %s: lookPath: %w", i.ID, constants.ErrMissingRequiredField)
	}
	candidates := i.BinaryCandidates()
	for _, candidate := range candidates {
		resolved, err := lookPath(candidate)
		if err == nil && resolved != "" {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("%w: %s not found in PATH — is it installed? (for IDE or manual setup, run: ztd mcp agent setup %s)",
		constants.ErrAgentNotInPath, strings.Join(candidates, " / "), i.ID)
}

func cloneIntegration(in Integration) Integration {
	out := in
	if len(in.BinaryAliases) > 0 {
		out.BinaryAliases = append([]string(nil), in.BinaryAliases...)
	}
	if len(in.VerifyHooks) > 0 {
		out.VerifyHooks = append([]VerifyHook(nil), in.VerifyHooks...)
	}
	return out
}

func supportedIDs() string {
	ids := make([]string, len(registry))
	for i, integration := range registry {
		ids[i] = string(integration.ID)
	}
	return strings.Join(ids, ", ")
}

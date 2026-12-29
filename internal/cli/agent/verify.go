// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// Prepared is a written agent config plus the argv to launch the agent with.
// Cleanup removes any throwaway config and is always safe to call.
type Prepared struct {
	ConfigPath string
	LaunchArgs []string
	Cleanup    func()
}

// Prepare writes the agent config beneath homeDir, computes the launch argv,
// and (when verify is set) runs the verify hooks. It never starts the agent
// binary, so `agent run`, `agent setup`, and `agent verify` share one path.
// Throwaway configs are written to a runtime scratch directory owned by files.
func (i Integration) Prepare(ctx context.Context, files fs.RuntimeFileService, homeDir, binaryPath, appName string, verify bool) (Prepared, error) {
	configPath, cleanup, err := i.WriteConfig(ctx, files, homeDir, binaryPath, appName)
	if err != nil {
		return Prepared{}, fmt.Errorf("agent %s: write config: %w", i.ID, err)
	}
	if cleanup == nil {
		cleanup = func() {}
	}

	launchArgs, err := i.LaunchArgs(configPath, binaryPath, appName)
	if err != nil {
		cleanup()
		return Prepared{}, fmt.Errorf("agent %s: launch args: %w", i.ID, err)
	}

	if verify {
		if err := i.Verify(files, configPath, launchArgs); err != nil {
			cleanup()
			return Prepared{}, err
		}
	}
	return Prepared{ConfigPath: configPath, LaunchArgs: launchArgs, Cleanup: cleanup}, nil
}

// VerifyIsolated writes the integration's config into a throwaway home
// directory under the runtime scratch directory, computes its launch argv, and
// runs the verify hooks. The agent binary is never started and the real agent
// config is never touched, so it is safe to run anywhere. It is the one
// verification path shared by `ztd mcp agent verify` and the evaluation
// environment canaries.
func (i Integration) VerifyIsolated(ctx context.Context, files fs.RuntimeFileService, binaryPath string) error {
	homeRelDir, err := files.MkdirTemp(ctx, "agent-verify-*")
	if err != nil {
		return fmt.Errorf("agent %s: verify home: %w", i.ID, err)
	}
	defer removeScratch(files, homeRelDir)

	prepared, err := i.Prepare(ctx, files, files.Resolve(homeRelDir), binaryPath, string(i.ID), true)
	if err != nil {
		return err
	}
	prepared.Cleanup()
	return nil
}

// Verify runs every VerifyHook of the integration against the config the
// launcher wrote and the argv it computed. It catches config write failures,
// missing launch flags, and config format drift before the agent starts.
func (i Integration) Verify(files fs.RuntimeFileService, configPath string, launchArgs []string) error {
	input := VerifyInput{Files: files, ConfigPath: configPath, LaunchArgs: launchArgs}
	for _, hook := range i.VerifyHooks {
		if err := hook(input); err != nil {
			return fmt.Errorf("agent %s: %w", i.ID, err)
		}
	}
	return nil
}

func readVerifyFile(in VerifyInput) ([]byte, error) {
	if in.Files != nil {
		if rel, err := in.Files.Rel(in.ConfigPath); err == nil {
			return in.Files.ReadFile(context.Background(), rel)
		}
	}
	return os.ReadFile(in.ConfigPath)
}

func verifyFailure(format string, args ...any) error {
	return fmt.Errorf("%w: %s", constants.ErrToolInterceptionVerification, fmt.Sprintf(format, args...))
}

func verifyWrapFailure(cause error, format string, args ...any) error {
	return fmt.Errorf("%w: %s: %w", constants.ErrToolInterceptionVerification, fmt.Sprintf(format, args...), cause)
}

// hasFlag reports whether args contains flag, and (when needValue) a value
// following it.
func hasFlag(args []string, flag string, needValue bool) bool {
	for idx, arg := range args {
		if arg != flag {
			continue
		}
		return !needValue || idx+1 < len(args)
	}
	return false
}

// verifyMCPServersJSON verifies the JSON config file exists and carries the
// ztd entry in its mcpServers map. It serves Claude temp files, Cline, Cursor,
// Devin, and Gemini, which share that shape.
func verifyMCPServersJSON(in VerifyInput) error {
	data, err := readVerifyFile(in)
	if err != nil {
		return verifyWrapFailure(err, "read mcp config %q", in.ConfigPath)
	}
	var cfg mcpConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return verifyWrapFailure(err, "parse mcp config")
	}
	server, ok := cfg.MCPServers[constants.MCPServerNameZTD]
	if !ok {
		return verifyFailure("mcp config missing %s server entry", constants.MCPServerNameZTD)
	}
	if server.Command == "" {
		return verifyFailure("mcp config %s entry missing command", constants.MCPServerNameZTD)
	}
	return nil
}

// verifyStrictLaunchFlags verifies the launch args lock Claude Code to the
// ztd MCP server and disable its native tools.
func verifyStrictLaunchFlags(in VerifyInput) error {
	if !hasFlag(in.LaunchArgs, "--strict-mcp-config", false) {
		return verifyFailure("launch args missing --strict-mcp-config flag")
	}
	if !hasFlag(in.LaunchArgs, "--disallowed-tools", true) {
		return verifyFailure("launch args missing --disallowed-tools flag")
	}
	return nil
}

// verifyGooseLaunchFlags verifies the launch args start Goose with zero
// profile extensions and ztd as the sole extension.
func verifyGooseLaunchFlags(in VerifyInput) error {
	if !hasFlag(in.LaunchArgs, "--no-profile", false) {
		return verifyFailure("launch args missing --no-profile flag")
	}
	if !hasFlag(in.LaunchArgs, "--with-extension", true) {
		return verifyFailure("launch args missing --with-extension flag")
	}
	return nil
}

// verifyGooseExtensionEntry verifies Goose's config.yaml carries the ztd extension.
func verifyGooseExtensionEntry(in VerifyInput) error {
	data, err := readVerifyFile(in)
	if err != nil {
		return verifyWrapFailure(err, "read goose config %q", in.ConfigPath)
	}
	var cfg gooseConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return verifyWrapFailure(err, "parse goose config")
	}
	if _, ok := cfg.Extensions[constants.MCPServerNameZTD]; !ok {
		return verifyFailure("goose config missing %s extension entry", constants.MCPServerNameZTD)
	}
	return nil
}

// verifyGeminiToolsCoreEmpty verifies Gemini's settings.json sets tools.core to
// an empty array, which disables every built-in tool.
func verifyGeminiToolsCoreEmpty(in VerifyInput) error {
	data, err := readVerifyFile(in)
	if err != nil {
		return verifyWrapFailure(err, "read gemini settings %q", in.ConfigPath)
	}
	var settings geminiSettings
	if err := json.Unmarshal(data, &settings); err != nil {
		return verifyWrapFailure(err, "parse gemini settings")
	}
	switch {
	case settings.Tools == nil:
		return verifyFailure("gemini settings missing tools.core configuration")
	case settings.Tools.Core == nil:
		return verifyFailure("gemini settings tools.core is null (expected empty array)")
	case len(settings.Tools.Core) != 0:
		return verifyFailure("gemini settings tools.core has %d entries (expected empty array to disable all built-in tools)", len(settings.Tools.Core))
	}
	return nil
}

// verifyCodexTOML verifies Codex's config.toml defines [mcp_servers.ztd] with a
// command and stdio bridge arguments.
func verifyCodexTOML(in VerifyInput) error {
	data, err := readVerifyFile(in)
	if err != nil {
		return verifyWrapFailure(err, "read codex config %q", in.ConfigPath)
	}
	command, args, found, err := parseTOMLMCPServer(data, constants.MCPServerNameZTD)
	if err != nil {
		return verifyWrapFailure(err, "parse codex config")
	}
	if !found {
		return verifyFailure("codex config missing [mcp_servers.%s] section", constants.MCPServerNameZTD)
	}
	if command == "" {
		return verifyFailure("codex config [mcp_servers.%s] missing command", constants.MCPServerNameZTD)
	}
	if !slices.Contains(args, "stdio") {
		return verifyFailure("codex config [mcp_servers.%s] args missing stdio bridge", constants.MCPServerNameZTD)
	}
	return nil
}

// verifyHermesYAML verifies Hermes Agent's config.yaml defines mcp_servers.ztd
// and disables the core built-in I/O toolsets.
func verifyHermesYAML(in VerifyInput) error {
	data, err := readVerifyFile(in)
	if err != nil {
		return verifyWrapFailure(err, "read hermes config %q", in.ConfigPath)
	}
	var cfg hermesConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return verifyWrapFailure(err, "parse hermes config")
	}
	server, ok := cfg.MCPServers[constants.MCPServerNameZTD]
	if !ok || server.Command == "" {
		return verifyFailure("hermes config missing mcp_servers.%s entry", constants.MCPServerNameZTD)
	}
	if cfg.Agent == nil {
		return verifyFailure("hermes config missing agent.disabled_toolsets")
	}
	for _, toolset := range hermesDisabledToolsets {
		if !slices.Contains(cfg.Agent.DisabledToolsets, toolset) {
			return verifyFailure("hermes config agent.disabled_toolsets missing %q", toolset)
		}
	}
	return nil
}

// verifyOpenClawJSON verifies OpenClaw's openclaw.json defines mcp.servers.ztd
// and denies the core built-in runtime/fs/web tool groups.
func verifyOpenClawJSON(in VerifyInput) error {
	data, err := readVerifyFile(in)
	if err != nil {
		return verifyWrapFailure(err, "read openclaw config %q", in.ConfigPath)
	}
	var cfg openClawConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return verifyWrapFailure(err, "parse openclaw config")
	}
	if cfg.MCP == nil {
		return verifyFailure("openclaw config missing mcp.servers.%s entry", constants.MCPServerNameZTD)
	}
	server, ok := cfg.MCP.Servers[constants.MCPServerNameZTD]
	if !ok || server.Command == "" {
		return verifyFailure("openclaw config missing mcp.servers.%s entry", constants.MCPServerNameZTD)
	}
	if cfg.Tools == nil {
		return verifyFailure("openclaw config missing tools.deny")
	}
	for _, group := range openClawDeniedToolGroups {
		if !slices.Contains(cfg.Tools.Deny, group) {
			return verifyFailure("openclaw config tools.deny missing %q", group)
		}
	}
	return nil
}

// verifyOpenCodeJSON verifies OpenCode's opencode.json defines mcp.servers.ztd
// with type "local" and denies core built-in tool permissions.
func verifyOpenCodeJSON(in VerifyInput) error {
	data, err := readVerifyFile(in)
	if err != nil {
		return verifyWrapFailure(err, "read opencode config %q", in.ConfigPath)
	}
	var cfg openCodeConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return verifyWrapFailure(err, "parse opencode config")
	}
	if cfg.MCP == nil {
		return verifyFailure("opencode config missing mcp.servers.%s entry", constants.MCPServerNameZTD)
	}
	server, ok := cfg.MCP.Servers[constants.MCPServerNameZTD]
	if !ok || server.Type != "local" || len(server.Command) == 0 {
		return verifyFailure("opencode config missing local mcp.servers.%s entry", constants.MCPServerNameZTD)
	}
	for _, tool := range openCodeDeniedPermissions {
		if cfg.Permission[tool] != "deny" {
			return verifyFailure("opencode config permission.%s must be \"deny\"", tool)
		}
	}
	return nil
}

// verifyVSCodeServersJSON verifies VS Code's mcp.json defines servers.ztd with
// stdio transport.
func verifyVSCodeServersJSON(in VerifyInput) error {
	data, err := readVerifyFile(in)
	if err != nil {
		return verifyWrapFailure(err, "read vscode mcp config %q", in.ConfigPath)
	}
	var cfg vsCodeConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return verifyWrapFailure(err, "parse vscode mcp config")
	}
	server, ok := cfg.Servers[constants.MCPServerNameZTD]
	if !ok || server.Type != constants.MCPTransportStdio || server.Command == "" {
		return verifyFailure("vscode mcp config missing stdio servers.%s entry", constants.MCPServerNameZTD)
	}
	return nil
}

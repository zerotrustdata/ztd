// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/paths"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// nativeToolsToDisable lists built-in tools that Claude Code must disable via
// --disallowed-tools to force all I/O through ztd's MCP gateway. Other agents
// use different mechanisms (see their Integration entries).
//
// The list covers every built-in that can execute commands, touch files, reach
// the network, spawn sub-agents, or schedule work outside the governed path.
// Only tools with no such effect (ReportFindings, TaskStop, ToolSearch, which is
// needed to reach deferred MCP tools) stay enabled. Verified against the
// Claude Code 2.1.293 session init tool list; re-check it on Claude Code upgrades.
// REPL and MultiEdit are unavailable in Claude Code 2.1.310 and must not be
// emitted as deny rules, which would produce unmatched-tool warnings.
var nativeToolsToDisable = []string{
	// Shell and code execution.
	"Bash", "PowerShell", "Monitor",
	// Filesystem reads and writes.
	"Read", "Write", "Edit", "NotebookEdit", "Glob", "Grep",
	"EnterWorktree", "ExitWorktree",
	// Network and external egress.
	"WebSearch", "WebFetch", "PushNotification", "RemoteTrigger",
	"Artifact", "ArtifactComments", "ArtifactData", "DesignSync",
	// Sub-agents, skills, and deferred or remote execution.
	"Agent", "Skill", "ListAgents", "SendMessage",
	"CronCreate", "CronDelete", "CronList", "ScheduleWakeup",
}

// StdioServerArgs returns the argv that makes an agent launch the stdio bridge
// under the enrolled application identity appName. The app name is the only
// credential selector passed to the agent child; the bridge loads the managed
// cert/key for that name itself.
func StdioServerArgs(appName string) []string {
	return []string{"mcp", "stdio", "--" + constants.Flag.App, appName}
}

// ResolveHomeDir returns the user's home directory, preferring
// os.UserHomeDir and falling back to the HOME host fact.
func ResolveHomeDir() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err == nil && homeDir != "" {
		return homeDir, nil
	}
	if fallback := os.Getenv(string(constants.EnvVar.Home)); fallback != "" {
		return fallback, nil
	}
	return "", fmt.Errorf("%w: %w", constants.ErrMCPGetHomeDirectory, err)
}

// WriteConfig writes the agent's MCP configuration beneath homeDir so that the
// ztd stdio bridge (binaryPath, running as application appName) is configured
// as the agent's MCP server. It returns the config path and a cleanup func
// (nil unless the config is a throwaway file in a runtime scratch directory
// owned by files). Persistent configs are backed up with a .bak copy before
// being overwritten and existing user settings outside the ztd entry are
// preserved where supported.
func (i Integration) WriteConfig(ctx context.Context, files fs.RuntimeFileService, homeDir, binaryPath, appName string) (string, func(), error) {
	server := mcpServer{Command: binaryPath, Args: StdioServerArgs(appName)}
	agentPaths := paths.GetAgentConfigPaths(homeDir)

	switch i.ConfigStrategy {
	case ConfigTempJSON:
		return writeTempMCPConfig(ctx, files, server)

	case ConfigClineJSON:
		return mergeAndWriteConfig(ctx, files, agentPaths.ClineConfigDir, agentPaths.ClineConfigPath, func(existing []byte) ([]byte, error) {
			return mergeClineJSON(existing, binaryPath, appName)
		})

	case ConfigCodexTOML:
		return mergeAndWriteConfig(ctx, files, agentPaths.CodexConfigDir, agentPaths.CodexConfigPath, func(existing []byte) ([]byte, error) {
			return upsertTOMLMCPServer(existing, constants.MCPServerNameZTD, binaryPath, StdioServerArgs(appName)), nil
		})

	case ConfigCursorJSON:
		return mergeAndWriteConfig(ctx, files, agentPaths.CursorConfigDir, agentPaths.CursorConfigPath, func(existing []byte) ([]byte, error) {
			return mergeCursorJSON(existing, server)
		})

	case ConfigDevinJSON:
		configJSON, err := json.MarshalIndent(mcpConfig{MCPServers: map[string]mcpServer{constants.MCPServerNameZTD: server}}, "", "  ")
		if err != nil {
			return "", nil, fmt.Errorf("agent: marshal %s config: %w", i.ID, err)
		}
		return writeConfigWithBackup(ctx, files, agentPaths.DevinConfigDir, agentPaths.DevinConfigPath, append(configJSON, '\n'))

	case ConfigGeminiSettings:
		return mergeAndWriteConfig(ctx, files, agentPaths.GeminiConfigDir, agentPaths.GeminiConfigPath, func(existing []byte) ([]byte, error) {
			return mergeGeminiJSON(existing, server)
		})

	case ConfigGooseYAML:
		return mergeAndWriteConfig(ctx, files, agentPaths.GooseYAMLConfigDir, agentPaths.GooseYAMLConfigPath, func(existing []byte) ([]byte, error) {
			return mergeGooseYAML(existing, binaryPath, appName)
		})

	case ConfigHermesYAML:
		return mergeAndWriteConfig(ctx, files, agentPaths.HermesConfigDir, agentPaths.HermesConfigPath, func(existing []byte) ([]byte, error) {
			return mergeHermesYAML(existing, binaryPath, appName)
		})

	case ConfigOpenClawJSON:
		return mergeAndWriteConfig(ctx, files, agentPaths.OpenClawConfigDir, agentPaths.OpenClawConfigPath, func(existing []byte) ([]byte, error) {
			return mergeOpenClawJSON(existing, server)
		})

	case ConfigOpenCodeJSON:
		return mergeAndWriteConfig(ctx, files, agentPaths.OpenCodeConfigDir, agentPaths.OpenCodeConfigPath, func(existing []byte) ([]byte, error) {
			return mergeOpenCodeJSON(existing, binaryPath, appName)
		})

	case ConfigVSCodeJSON:
		return mergeAndWriteConfig(ctx, files, agentPaths.VSCodeConfigDir, agentPaths.VSCodeConfigPath, func(existing []byte) ([]byte, error) {
			return mergeVSCodeJSON(existing, binaryPath, appName)
		})

	default:
		return "", nil, fmt.Errorf("%w: agent %q has unknown config strategy %q", constants.ErrAgentNotSupported, i.ID, i.ConfigStrategy)
	}
}

// writeTempMCPConfig writes the mcpServers file passed to Claude Code via
// --mcp-config, with the native tools listed for exclusion, into a runtime
// scratch directory that the returned cleanup removes.
func writeTempMCPConfig(ctx context.Context, files fs.RuntimeFileService, server mcpServer) (string, func(), error) {
	if files == nil {
		return "", nil, fmt.Errorf("agent: temp mcp config: file service: %w", constants.ErrMissingRequiredField)
	}
	configJSON, err := json.Marshal(mcpConfig{
		MCPServers:   map[string]mcpServer{constants.MCPServerNameZTD: server},
		ExcludeTools: nativeToolsToDisable,
	})
	if err != nil {
		return "", nil, fmt.Errorf("agent: marshal temp mcp config: %w", err)
	}
	relDir, err := files.MkdirTemp(ctx, "agent-mcp-*")
	if err != nil {
		return "", nil, fmt.Errorf("agent: temp mcp config: %w", err)
	}
	relPath := filepath.Join(relDir, constants.AgentConfigFileMCPTemp)
	if err := files.WriteFile(ctx, relPath, configJSON, constants.PermFilePrivate); err != nil {
		removeScratch(files, relDir)
		return "", nil, fmt.Errorf("agent: temp mcp config: %w", err)
	}
	return files.Resolve(relPath), func() { removeScratch(files, relDir) }, nil
}

// removeScratch removes a runtime scratch directory. It runs on a background
// context so a cancelled caller still cleans up, and logs a failure rather than
// masking the caller's result.
func removeScratch(files fs.RuntimeFileService, relDir string) {
	if err := files.RemoveAll(context.Background(), relDir); err != nil {
		slog.Warn("Failed to remove agent scratch directory", "path", relDir, "error", err)
	}
}

// mergeAndWriteConfig reads any existing config at configPath, transforms it
// with transform, backs up the prior file if present, and writes the result.
func mergeAndWriteConfig(
	ctx context.Context,
	files fs.RuntimeFileService,
	configDir, configPath string,
	transform func(existing []byte) ([]byte, error),
) (string, func(), error) {
	existing, err := readExistingConfig(ctx, files, configPath)
	if err != nil {
		return "", nil, err
	}
	updated, err := transform(existing)
	if err != nil {
		return "", nil, err
	}
	return writeConfigWithBackup(ctx, files, configDir, configPath, updated)
}

func readExistingConfig(ctx context.Context, files fs.RuntimeFileService, configPath string) ([]byte, error) {
	relPath, inRuntime, err := runtimePath(files, configPath)
	if err != nil {
		return nil, err
	}
	if inRuntime {
		data, err := files.ReadFile(ctx, relPath)
		if err != nil {
			if errors.Is(err, constants.ErrNotFound) {
				return nil, nil
			}
			return nil, fmt.Errorf("agent: read config %q: %w", configPath, err)
		}
		return data, nil
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("agent: read config %q: %w", configPath, err)
	}
	return data, nil
}

// writeConfigWithBackup creates the config dir, backs up an existing config
// beside it with constants.AgentConfigBackupExtension, and writes the new config.
func writeConfigWithBackup(ctx context.Context, files fs.RuntimeFileService, configDir, configPath string, content []byte) (string, func(), error) {
	runtimeConfigPath, inRuntime, err := runtimePath(files, configPath)
	if err != nil {
		return "", nil, err
	}
	if inRuntime {
		if err := files.MkdirAll(ctx, filepath.Dir(runtimeConfigPath), constants.PermDirStandard); err != nil {
			return "", nil, fmt.Errorf("%w: %w", constants.ErrDirCreateFailed, err)
		}
		existing, err := files.ReadFile(ctx, runtimeConfigPath)
		if err == nil {
			if err := files.WriteFile(ctx, runtimeConfigPath+constants.AgentConfigBackupExtension, existing, constants.PermFilePublic); err != nil {
				return "", nil, fmt.Errorf("%w: %w", constants.ErrFileWriteFailed, err)
			}
		} else if !errors.Is(err, constants.ErrNotFound) {
			return "", nil, fmt.Errorf("agent: read config backup source: %w", err)
		}
		if err := files.WriteFile(ctx, runtimeConfigPath, content, constants.PermFilePublic); err != nil {
			return "", nil, fmt.Errorf("%w: %w", constants.ErrFileWriteFailed, err)
		}
		return configPath, nil, nil
	}
	if err := os.MkdirAll(configDir, constants.PermDirStandard); err != nil {
		return "", nil, fmt.Errorf("%w: %w", constants.ErrDirCreateFailed, err)
	}
	if existing, err := os.ReadFile(configPath); err == nil {
		if err := os.WriteFile(configPath+constants.AgentConfigBackupExtension, existing, constants.PermFilePublic); err != nil {
			return "", nil, fmt.Errorf("%w: %w", constants.ErrFileWriteFailed, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", nil, fmt.Errorf("agent: read config backup source: %w", err)
	}
	if err := os.WriteFile(configPath, content, constants.PermFilePublic); err != nil {
		return "", nil, fmt.Errorf("%w: %w", constants.ErrFileWriteFailed, err)
	}
	return configPath, nil, nil
}

func runtimePath(files fs.RuntimeFileService, absPath string) (string, bool, error) {
	if files == nil {
		return "", false, nil
	}
	relPath, err := files.Rel(absPath)
	if err == nil {
		return relPath, true, nil
	}
	if errors.Is(err, constants.ErrPathValidation) {
		return "", false, nil
	}
	return "", false, fmt.Errorf("agent: resolve runtime config path: %w", err)
}

// LaunchArgs returns the argv to pass to the agent binary for a governed
// session. Governance is enforced by making ztd the configured MCP server;
// agents that can disable native tools by flag get those too.
func (i Integration) LaunchArgs(configPath, binaryPath, appName string) ([]string, error) {
	switch i.LaunchStrategy {
	case LaunchMCPConfigFlags:
		// --mcp-config          load ztd as the only MCP server
		// --strict-mcp-config   ignore all other configured MCP servers
		// --disallowed-tools    disable native tools so every I/O action must
		//                       go through ztd MCP tools and is therefore audited
		return []string{
			"--mcp-config", configPath,
			"--strict-mcp-config",
			"--disallowed-tools", strings.Join(nativeToolsToDisable, ","),
		}, nil
	case LaunchGooseExtension:
		// --no-profile starts goose with zero profile extensions; --with-extension
		// loads ztd as the sole MCP server, since --no-profile also skips
		// extensions defined in config.yaml. Interactive `session` is the default.
		// RewriteGooseLaunch switches this to `run` when the caller forwards a
		// one-shot instruction, which `session` rejects.
		return []string{"session", "--no-profile", "--with-extension", binaryPath + " " + strings.Join(StdioServerArgs(appName), " ")}, nil
	case LaunchConfigOnly:
		return []string{}, nil
	default:
		return nil, fmt.Errorf("%w: agent %q has unknown launch strategy %q", constants.ErrAgentNotSupported, i.ID, i.LaunchStrategy)
	}
}

// gooseOneShotFlags are goose run flags that goose session does not accept.
// A forwarded one-shot must launch `goose run` or the process exits before
// the model sees the task.
var gooseOneShotFlags = map[string]struct{}{
	"-t":             {},
	"--text":         {},
	"-i":             {},
	"--instructions": {},
	"--recipe":       {},
}

// RewriteGooseLaunch returns launchArgs unchanged, or a copy whose leading
// `session` is `run`, when extraArgs carry a one-shot goose flag. Other
// agents and an interactive goose session are left alone.
func RewriteGooseLaunch(launchArgs, extraArgs []string) []string {
	if len(launchArgs) == 0 || launchArgs[0] != "session" || !gooseOneShot(extraArgs) {
		return launchArgs
	}
	rewritten := make([]string, len(launchArgs))
	copy(rewritten, launchArgs)
	rewritten[0] = "run"
	return rewritten
}

func gooseOneShot(extraArgs []string) bool {
	for _, arg := range extraArgs {
		name := arg
		if eq := strings.IndexByte(arg, '='); eq > 0 {
			name = arg[:eq]
		}
		if _, ok := gooseOneShotFlags[name]; ok {
			return true
		}
	}
	return false
}

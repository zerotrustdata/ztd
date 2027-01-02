// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/agent"
	authcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pathutil"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

type agentListEntryJSON struct {
	Agent        string `json:"agent"`
	DisplayName  string `json:"display_name"`
	BinaryName   string `json:"binary_name"`
	ConfigFormat string `json:"config_format"`
	ConfigPath   string `json:"config_path,omitempty"`
	ToolLockdown string `json:"tool_lockdown"`
	LockdownNote string `json:"lockdown_note"`
}

type agentSetupOptions struct {
	Verify     bool
	Posture    constants.Posture
	ConfigOnly bool
}

type agentSetupJSON struct {
	Agent        string `json:"agent"`
	DisplayName  string `json:"display_name"`
	ConfigFormat string `json:"config_format"`
	ConfigPath   string `json:"config_path,omitempty"`
	Ephemeral    bool   `json:"ephemeral"`
	ToolLockdown string `json:"tool_lockdown"`
	LockdownNote string `json:"lockdown_note"`
	Enrolled     bool   `json:"enrolled"`
	Verified     bool   `json:"verified"`
}

func agentCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Agent integration commands for popular AI coding tools",
		Long: `Configure, verify, and launch popular AI agent platforms (Claude Code, Codex,
OpenClaw, Hermes, Cursor, OpenCode, Gemini CLI, VS Code, Devin, Cline, Goose)
with governed MCP tool access.

Use 'ztd mcp agent setup <agent>' to write an agent's native MCP configuration
and enroll its application identity without launching it (ideal for IDEs such
as Cursor and VS Code). Use 'ztd mcp agent run <agent>' to launch a CLI agent
with automatic enrollment and verification.`,
	}

	cmd.AddCommand(
		shared.DeclareNoCLIRenewal(agentListCmd()),
		shared.DeclareNoCLIRenewal(agentShowCmd()),
		shared.DeclareNoCLIRenewal(agentVerifyCmd(shared.NewFileSvc)),
		agentSetupCmd(),
		agentRunCmd(),
	)

	return cmd
}

func agentListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List supported agent binaries",
		Long:  `List all popular AI agent platforms that ztd supports for MCP integration.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			all := agent.All()
			homeDir, _ := agent.ResolveHomeDir()

			if output.JSONEnabled(cmd) {
				entries := make([]agentListEntryJSON, 0, len(all))
				for _, integration := range all {
					targetPath := ""
					if homeDir != "" {
						targetPath = pathutil.ToSlash(integration.TargetConfigPath(homeDir))
					}
					entries = append(entries, agentListEntryJSON{
						Agent:        string(integration.ID),
						DisplayName:  integration.DisplayName,
						BinaryName:   integration.BinaryName,
						ConfigFormat: string(integration.ConfigFormat),
						ConfigPath:   targetPath,
						ToolLockdown: string(integration.ToolLockdown),
						LockdownNote: integration.LockdownNote,
					})
				}
				return output.WriteJSON(cmd.OutOrStdout(), entries)
			}

			cmd.Println("Supported Agent Binaries:")
			cmd.Println()
			for _, integration := range all {
				cmd.Printf("  %-13s [%-7s] - %s\n", integration.ID, integration.ToolLockdown, integration.DisplayName)
			}
			cmd.Println()
			cmd.Println("Show native configuration for an agent with:")
			cmd.Println("  ztd mcp agent show <agent>")
			cmd.Println("Write configuration and enroll an agent without launching it:")
			cmd.Println("  ztd mcp agent setup <agent>")
			return nil
		},
	}
}

func agentShowCmd() *cobra.Command {
	return agentShowCmdWithConfig(shared.LoadConfig, authcmd.DefaultAPIClientFactory, shared.NewFileSvc)
}

func agentShowCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	clientFactory authcmd.APIClientFactory,
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) *cobra.Command {
	return &cobra.Command{
		Use:   "show <agent>",
		Short: "Print MCP client configuration for the Gateway",
		Long: `Print the native MCP client configuration for connecting a supported coding tool
to the ztd Gateway. Displays the agent's native Stdio Transport configuration
(JSON, YAML, or TOML), which runs the ztd binary as a local bridge that unseals
the enrolled application identity in process. For agents with a matching hosted
inference provider class, also reports whether an active Gateway Inference
Operator serves that class and which models of that class are in the eval registry.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return printAgentShowWithConfig(cmd, args[0], configLoader, clientFactory, fileSvcFactory)
		},
	}
}

func printAgentShow(cmd *cobra.Command, agentID string) error {
	return printAgentShowWithConfig(cmd, agentID, shared.LoadConfig, authcmd.DefaultAPIClientFactory, shared.NewFileSvc)
}

func printAgentShowWithConfig(
	cmd *cobra.Command,
	agentID string,
	configLoader func(string) (*config.Config, error),
	clientFactory authcmd.APIClientFactory,
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) error {
	integration, err := agent.Lookup(agentID)
	if err != nil {
		return fmt.Errorf("mcp: agent show: %w", err)
	}

	fileSvc, err := fileSvcFactory("", slog.Default())
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
	}

	binaryPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrPathNotFound, err)
	}

	homeDir, err := agent.ResolveHomeDir()
	if err != nil {
		return fmt.Errorf("mcp: agent show: %w", err)
	}

	rendered, err := integration.RenderConfig(homeDir, binaryPath, string(integration.ID))
	if err != nil {
		return fmt.Errorf("mcp: render agent config: %w", err)
	}

	mcpConfig, err := buildStdioConfig()
	if err != nil {
		return fmt.Errorf("mcp: print stdio config: %w", err)
	}

	report, err := inspectAgentHostedProvider(shared.CommandContext(cmd), integration.ID, configLoader, clientFactory, fileSvc)
	if err != nil {
		return fmt.Errorf("mcp: agent show: %w", err)
	}

	displayPath := pathutil.ToSlash(rendered.Path)
	if output.JSONEnabled(cmd) {
		return output.WriteJSON(cmd.OutOrStdout(), agentShowJSON{
			Agent:          string(integration.ID),
			DisplayName:    integration.DisplayName,
			ToolLockdown:   string(integration.ToolLockdown),
			LockdownNote:   integration.LockdownNote,
			ConfigPath:     displayPath,
			ConfigFormat:   string(rendered.Format),
			ConfigSnippet:  rendered.Snippet,
			MCPConfig:      mcpConfig,
			HostedProvider: report,
		})
	}

	cmd.Println("╔═════════════════════════════════════════════════════════════════════════")
	cmd.Println("║           ztd Gateway MCP Configurations")
	cmd.Printf("║  Use these configs to connect %s\n", integration.DisplayName)
	cmd.Println("║  to the ztd Gateway for agent orchestration and tool execution.")
	cmd.Println("╚═════════════════════════════════════════════════════════════════════════")
	cmd.Println()

	cmd.Println("┌─ Stdio Transport ────────────────────────────────────────────────────────────")
	cmd.Println("│ Use: Stdio bridge to gateway with L1–L5; requires running gateway + enrolled credentials")
	cmd.Printf("│ Agent: %s (%s tool lockdown, %s)\n", integration.DisplayName, integration.ToolLockdown, strings.ToUpper(string(rendered.Format)))
	if displayPath != "" {
		cmd.Printf("│ Target file: %s\n", displayPath)
	} else {
		cmd.Println("│ Target file: ephemeral (--mcp-config via ztd mcp agent run)")
	}
	cmd.Printf("│ Lockdown: %s\n", integration.LockdownNote)
	cmd.Printf("│ Auto-configure: ztd mcp agent setup %s\n", integration.ID)
	cmd.Println("└─────────────────────────────────────────────────────────────────────────────")
	cmd.Print(rendered.Snippet)

	if report != nil {
		printAgentHostedShowBox(cmd, report)
	}

	return nil
}

func agentVerifyCmd(fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) *cobra.Command {
	return agentVerifyCmdWithConfig(shared.LoadConfig, authcmd.DefaultAPIClientFactory, fileSvcFactory)
}

func agentVerifyCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	clientFactory authcmd.APIClientFactory,
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) *cobra.Command {
	return &cobra.Command{
		Use:   "verify <agent>",
		Short: "Verify an agent's launcher config and tool lockdown without starting it",
		Long: `Write the agent's MCP config into an isolated scratch home directory under .ztd/tmp/, compute
its launch arguments, and run the registry's tool-interception checks. For agents with a
matching hosted inference provider class, also reports whether an active Gateway Inference
Operator serves that class and which models of that class are in the eval registry. The
agent binary is never started and your real agent config is never touched, so this is
safe to run in CI without the agent installed.`,
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAgentVerifyWithConfig(cmd, args[0], configLoader, clientFactory, fileSvcFactory)
		},
	}
}

func runAgentVerify(cmd *cobra.Command, agentID string, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) error {
	return runAgentVerifyWithConfig(cmd, agentID, shared.LoadConfig, authcmd.DefaultAPIClientFactory, fileSvcFactory)
}

func runAgentVerifyWithConfig(
	cmd *cobra.Command,
	agentID string,
	configLoader func(string) (*config.Config, error),
	clientFactory authcmd.APIClientFactory,
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) error {
	integration, err := agent.Lookup(agentID)
	if err != nil {
		return fmt.Errorf("mcp: agent verify: %w", err)
	}

	fileSvc, err := fileSvcFactory("", slog.Default())
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
	}

	binaryPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrPathNotFound, err)
	}

	if err := integration.VerifyIsolated(shared.CommandContext(cmd), fileSvc, binaryPath); err != nil {
		return fmt.Errorf("mcp: agent verify: %w", err)
	}

	report, err := inspectAgentHostedProvider(shared.CommandContext(cmd), integration.ID, configLoader, clientFactory, fileSvc)
	if err != nil {
		return fmt.Errorf("mcp: agent verify: %w", err)
	}

	if output.JSONEnabled(cmd) {
		return output.WriteJSON(cmd.OutOrStdout(), agentVerifyJSON{
			Agent:          string(integration.ID),
			DisplayName:    integration.DisplayName,
			ToolLockdown:   string(integration.ToolLockdown),
			Passed:         true,
			HostedProvider: report,
		})
	}

	cmd.Printf("PASS %s: ztd is configured as MCP server (%s tool lockdown)\n", integration.ID, integration.ToolLockdown)
	if report != nil {
		printAgentHostedVerifyReport(cmd, report)
	}
	return nil
}

func agentSetupCmd() *cobra.Command {
	return agentSetupCmdWithConfig(shared.NewFileSvc, authcmd.NewDefaultEnrollmentCoordinator)
}

func agentSetupCmdWithConfig(
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
	enrollerFactory authcmd.EnrollerFactory,
) *cobra.Command {
	var verify bool
	var posture string
	var configOnly bool

	cmd := &cobra.Command{
		Use:   "setup <agent>",
		Short: "Configure an agent's MCP config and enroll its app identity without launching it",
		Long: `Write the agent's native MCP configuration file (backing up any existing file to
.bak and preserving user settings), verify tool-interception settings, and enroll
the agent's Gateway application identity (spiffe://ztd.local/app/<agent>) without
launching the agent binary.

Ideal for IDE and desktop platforms (Cursor, VS Code, Cline, Codex IDE/Desktop,
OpenClaw) where you want governed MCP wired up before opening the tool. Pass
--config-only to write and verify the local config file without contacting the
Gateway or enrolling an application identity.`,
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts := agentSetupOptions{
				Verify:     verify,
				Posture:    constants.Posture(posture),
				ConfigOnly: configOnly,
			}
			return runAgentSetupWithConfig(cmd, args[0], opts, fileSvcFactory, enrollerFactory)
		},
	}

	cmd.Flags().BoolVar(&verify, "verify", true, "Verify tool interception config after writing (use --verify=false to skip)")
	cmd.Flags().StringVar(&posture, "posture", "", "Governance posture for a gateway started during setup: doctrine, consensus, ratify, or notary")
	cmd.Flags().BoolVar(&configOnly, "config-only", false, "Write and verify the agent's MCP config file without starting the gateway or enrolling the app identity")
	return cmd
}

func runAgentSetupWithConfig(
	cmd *cobra.Command,
	agentID string,
	opts agentSetupOptions,
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
	enrollerFactory authcmd.EnrollerFactory,
) error {
	integration, err := agent.Lookup(agentID)
	if err != nil {
		return fmt.Errorf("mcp: agent setup: %w", err)
	}

	ctx := shared.CommandContext(cmd)
	var fileSvc fs.RuntimeFileService
	enrolled := false
	if opts.ConfigOnly {
		fileSvc, err = fileSvcFactory("", slog.Default())
		if err != nil {
			return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
		}
	} else {
		if err := validateRequestedPosture(opts.Posture); err != nil {
			return err
		}
		session, err := startAndEnrollAgentSession(ctx, integration, opts.Posture, "ztd mcp agent setup: enrolled by the authenticated owner", os.Stderr, fileSvcFactory, enrollerFactory)
		if err != nil {
			return err
		}
		fileSvc = session.fileSvc
		enrolled = true
	}

	binaryPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrPathNotFound, err)
	}

	homeDir, err := agent.ResolveHomeDir()
	if err != nil {
		return fmt.Errorf("mcp: agent setup: %w", err)
	}

	var configPath string
	if integration.IsEphemeralConfig() {
		if opts.Verify {
			if err := integration.VerifyIsolated(ctx, fileSvc, binaryPath); err != nil {
				return fmt.Errorf("mcp: agent setup: %w", err)
			}
		}
	} else {
		prepared, err := integration.Prepare(ctx, fileSvc, homeDir, binaryPath, string(integration.ID), opts.Verify)
		if err != nil {
			return fmt.Errorf("mcp: agent setup: %w", err)
		}
		configPath = pathutil.ToSlash(prepared.ConfigPath)
	}

	if output.JSONEnabled(cmd) {
		return output.WriteJSON(cmd.OutOrStdout(), agentSetupJSON{
			Agent:        string(integration.ID),
			DisplayName:  integration.DisplayName,
			ConfigFormat: string(integration.ConfigFormat),
			ConfigPath:   configPath,
			Ephemeral:    integration.IsEphemeralConfig(),
			ToolLockdown: string(integration.ToolLockdown),
			LockdownNote: integration.LockdownNote,
			Enrolled:     enrolled,
			Verified:     opts.Verify,
		})
	}

	if integration.IsEphemeralConfig() {
		cmd.Printf("Ready %s (%s tool lockdown)\n", integration.ID, integration.ToolLockdown)
		cmd.Printf("  Config: ephemeral per-launch (--mcp-config); launch with: ztd mcp agent run %s\n", integration.ID)
		cmd.Println("  IDE/external shell: install the Claude Code plugin (integrations/claude-plugin/)")
	} else {
		cmd.Printf("Configured %s (%s tool lockdown)\n", integration.ID, integration.ToolLockdown)
		cmd.Printf("  Config written: %s\n", configPath)
	}
	cmd.Printf("  Lockdown: %s\n", integration.LockdownNote)
	if enrolled {
		cmd.Printf("  Identity: enrolled as spiffe://ztd.local/app/%s\n", integration.ID)
	}
	if opts.Verify {
		cmd.Println("  Verified: tool-interception checks passed")
	}
	return nil
}

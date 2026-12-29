// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/agent"
	"github.com/zerotrustdata/ztd/internal/cli/auth"
	authcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/cli/platform"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pathutil"
	"github.com/zerotrustdata/ztd/internal/services/execution/sandbox"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/network"
)

func agentRunPostureHelp() string {
	var sb strings.Builder
	sb.WriteString("GATEWAY POSTURE:\n")
	sb.WriteString("  If the launcher has to start the gateway, it uses --posture, else the posture of\n")
	fmt.Fprintf(&sb, "  the previous managed gateway (its launch profile), else %s. Posture is\n", constants.DefaultPosture)
	sb.WriteString("  immutable on a running gateway; an explicit --posture that does not match it is\n")
	sb.WriteString("  an error. Available postures:\n")
	for _, p := range constants.AllPostures {
		fmt.Fprintf(&sb, "    - %-10s %s\n", p, p.Description())
	}
	sb.WriteString("  Change it with:\n    ztd gw restart\n  or with:\n    ztd gw start --posture <p>")
	return sb.String()
}

func agentRunCmd() *cobra.Command {
	return agentRunCmdWithConfig(shared.NewFileSvc, authcmd.NewDefaultEnrollmentCoordinator)
}

func agentRunCmdWithConfig(
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
	enrollerFactory authcmd.EnrollerFactory,
) *cobra.Command {
	var verify bool
	var posture string
	var enableSandbox bool
	var sandboxNet string

	cmd := &cobra.Command{
		Use:   "run <agent> [-- <args...>]",
		Short: "Launch an AI agent with ztd governance",
		Long: `Launch an AI agent configured to use ztd as its governed MCP provider.

LAUNCH AN AGENT (one command does everything):

  ztd mcp agent run claude       Claude Code (strict: --strict-mcp-config + --disallowed-tools)
  ztd mcp agent run gemini       Gemini CLI (strict: tools.core = [] in settings.json)
  ztd mcp agent run goose        Goose (strict: --no-profile --with-extension ztd)
  ztd mcp agent run codex        OpenAI Codex CLI (~/.codex/config.toml)
  ztd mcp agent run openclaw     OpenClaw (~/.openclaw/openclaw.json + tools.deny)
  ztd mcp agent run hermes       Hermes Agent (~/.hermes/config.yaml + disabled_toolsets)
  ztd mcp agent run opencode     OpenCode (~/.config/opencode/opencode.json + permission deny)
  ztd mcp agent run cursor       Cursor Agent CLI (~/.cursor/mcp.json)
  ztd mcp agent run vscode       VS Code / Copilot (user mcp.json)
  ztd mcp agent run cline        Cline (~/.cline/data/settings/cline_mcp_settings.json)
  ztd mcp agent run devin        Devin CLI (~/.config/devin/config.json)

  For IDE/desktop tools where you want config + enrollment without launching:
    ztd mcp agent setup <agent>

  Extra args are forwarded to the agent:
    ztd mcp agent run claude -- -p "fix the failing tests"
    ztd mcp agent run goose -- --provider ollama --model <tag> -t "run echo, then a denied command"

  Goose starts an interactive session unless the forwarded args are a one-shot
  (-t/--text, -i/--instructions, or --recipe). Those start goose run, which
  accepts them. goose session does not.

EXTERNAL MCP SERVERS:
  To govern external third-party MCP servers (stdio subprocess or HTTP), attach
  them directly to the gateway via downstream egress flags:
    ztd gw start --mcp-downstream-cmd npx --mcp-downstream-args '-y,@modelcontextprotocol/server-filesystem,/path'
    ztd gw start --mcp-downstream-url http://localhost:3000

` + agentRunPostureHelp() + `

AUDIT TRAIL:
  When launching an agent, the agent is automatically enrolled as an external app
  identity (SPIFFE ID: spiffe://ztd.local/app/<agent-name>). All MCP tool calls
  are recorded in the audit vault with this app identity, enabling per-agent audit
  trails separate from human operator activity.

  Query audit events for a specific agent:
    ztd audit events --app spiffe://ztd.local/app/claude
    ztd audit summary --app spiffe://ztd.local/app/claude

APPLICATION ENROLLMENT MODEL:
  Each agent is an application enrolled through the owner-approved platform
  enrollment protocol. The first launch submits the enrollment. Under doctrine
  and consensus the authenticated owner CLI approves that enrollment in-line,
  with no passkey and no second command. Under ratify and notary the decision
  suspends for a passkey approval at the URL the launcher prints. The approved
  mTLS certificate (7-day validity, revocable by request ID)
  carries both identities:
  - App SPIFFE ID: spiffe://ztd.local/app/<agent-name> (the agent's policy identity)
  - Approving User ID: spiffe://ztd.local/user/<id> (the human who approved the agent)

  Both identities are cryptographically bound in the certificate's URI SANs and
  presented at the TLS handshake. No trusted identity headers are used; the
  certificate IS the session. Every governed transaction includes both identities
  in the signed hash, ensuring end-to-end identity correctness and auditability.

L3 APPROVAL FLOW:
  When a tool requires L3 approval, ztd will:
  1. Automatically open your browser to the approval URL
  2. Wait for you to authorize via WebAuthn
  3. Return the signed receipt to the tool

  Sign-in follows the gateway posture. Under doctrine and consensus the launcher
  signs in like 'ztd login': a headless CLI session with no browser, OS trust
  installation, or passkey ceremony. Under ratify and notary L3 approval needs a
  registered passkey: if your user already has one the launcher stays headless;
  otherwise it installs OS trust and runs the passkey ceremony once, as
  'ztd login web' does.

For full L1-L5 governance (L2 consensus, L3 human approval via WebAuthn), start
the gateway, then run this command:
ztd mcp stdio`,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts := agentRunOptions{
				Verify:        verify,
				Posture:       constants.Posture(posture),
				Sandbox:       enableSandbox,
				SandboxNetRaw: sandboxNet,
			}
			return runMCPAgentRunWithOptions(shared.CommandContext(cmd), args, opts, fileSvcFactory, enrollerFactory)
		},
	}

	cmd.Flags().BoolVar(&verify, "verify", true, "Verify tool interception config before launching agent (use --verify=false to skip)")
	cmd.Flags().StringVar(&posture, "posture", "", "Governance posture for a gateway the launcher starts: doctrine, consensus, ratify, or notary (default: the previous managed gateway's posture, else doctrine). A running gateway keeps its posture; an explicit value that differs fails closed")
	cmd.Flags().BoolVar(&enableSandbox, "sandbox", false, "Confine the launched external agent process inside ztd's OS/kernel sandbox (Linux Landlock + seccomp-BPF / macOS Seatbelt), blocking writes outside the workspace and hiding .ztd/ secrets")
	cmd.Flags().StringVar(&sandboxNet, "sandbox-net", string(sandbox.NetworkHost), "Network mode when --sandbox is enabled: none (air-gapped), loopback, or host")
	return cmd
}

// validateRequestedPosture rejects an unrecognized --posture value. An empty
// value means "not requested".
func validateRequestedPosture(requested constants.Posture) error {
	if requested == "" || requested.Valid() {
		return nil
	}
	return fmt.Errorf("%w: %q (must be one of: %s, %s, %s, %s)", constants.ErrInvalidPosture, requested,
		constants.PostureDoctrine, constants.PostureConsensus, constants.PostureRatify, constants.PostureNotary)
}

// resolveGatewayLaunchConfig builds the config for a gateway the launcher must
// start. The persisted launch profile of the previous managed gateway is the
// base so its ports, origins, and downstream settings survive; without one the
// launcher starts a localhost gateway. The posture is the requested one, else
// the profile's, else the doctrine default. A corrupt profile fails closed.
func resolveGatewayLaunchConfig(fileSvc fs.RuntimeFileService, requested constants.Posture) (serve.GatewayConfig, error) {
	cfg := serve.GatewayConfig{LogLevel: "info", CertIdentityMode: "localhost"}
	profile, err := serve.ReadLaunchProfile(fileSvc)
	switch {
	case err == nil:
		cfg = profile.Config
	case !errors.Is(err, constants.ErrLaunchProfileMissing):
		return serve.GatewayConfig{}, fmt.Errorf("mcp: read launch profile: %w", err)
	}

	switch {
	case requested != "":
		cfg.Posture = requested
	case cfg.Posture == "":
		cfg.Posture = constants.DefaultPosture
	}
	return cfg, nil
}

// runningGatewayPosture returns the posture of the running gateway from its
// launch profile, which every managed gateway start persists. Posture is
// immutable at runtime and decides how the launcher signs in, so a posture
// that cannot be read fails closed, and an explicit --posture that differs
// fails closed rather than launching an agent under a different posture than
// the user asked for.
func runningGatewayPosture(fileSvc fs.RuntimeFileService, requested constants.Posture) (constants.Posture, error) {
	profile, err := serve.ReadLaunchProfile(fileSvc)
	if err != nil {
		if requested != "" {
			return "", fmt.Errorf("%w: cannot confirm the running gateway's posture is %q: %w", constants.ErrGatewayPostureMismatch, requested, err)
		}
		return "", fmt.Errorf("%w: %w; restart it with:\nztd gw restart", constants.ErrGatewayPostureUnknown, err)
	}
	if requested != "" && profile.Config.Posture != requested {
		return "", fmt.Errorf("%w: running gateway posture is %q, requested %q; restart it with:\nztd gw restart\nor omit --posture",
			constants.ErrGatewayPostureMismatch, profile.Config.Posture, requested)
	}
	return profile.Config.Posture, nil
}

type gatewaySession struct {
	cfg     *config.Config
	fileSvc fs.RuntimeFileService
	posture constants.Posture
}

// startGatewayIfNeeded validates requestedPosture, loads config and the runtime
// file service, starts the gateway if it is not already running, waits until it
// is healthy, and returns the resolved session.
func startGatewayIfNeeded(ctx context.Context, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error), requestedPosture constants.Posture) (*gatewaySession, error) {
	if err := validateRequestedPosture(requestedPosture); err != nil {
		return nil, err
	}

	cfg, err := shared.LoadConfig("")
	if err != nil {
		return nil, fmt.Errorf("mcp: load config: %w", err)
	}

	fileSvc, err := fileSvcFactory("", slog.Default())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
	}

	posture, err := startGatewayWithServices(ctx, fileSvc, cfg, requestedPosture)
	if err != nil {
		return nil, err
	}
	return &gatewaySession{
		cfg:     cfg,
		fileSvc: fileSvc,
		posture: posture,
	}, nil
}

// startAndEnrollAgentSession starts the gateway if needed, signs in the owner's
// CLI credentials for the active posture, and enrolls the agent's application
// identity. Shared by `ztd mcp agent run` and `ztd mcp agent setup`.
func startAndEnrollAgentSession(
	ctx context.Context,
	integration agent.Integration,
	requestedPosture constants.Posture,
	reason string,
	notices *os.File,
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
	enrollerFactory authcmd.EnrollerFactory,
) (*gatewaySession, error) {
	session, err := startGatewayIfNeeded(ctx, fileSvcFactory, requestedPosture)
	if err != nil {
		if errors.Is(err, constants.ErrFileServiceInit) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", constants.ErrGatewayNotReady, err)
	}

	fmt.Fprintf(notices, "[ztd] Verifying CLI credentials...\n")
	coordinator, err := enrollerFactory(func(format string, args ...any) {
		fmt.Fprintf(notices, format+"\n", args...)
	}, session.fileSvc, session.cfg)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrEnrollmentFailed, err)
	}
	enrollResult, err := coordinator.Enroll(ctx, auth.PostureLoginOptions(session.posture))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrEnrollmentFailed, err)
	}
	if enrollResult.UserID == "" || enrollResult.CLISessionID == "" {
		return nil, fmt.Errorf("%w: enrollment returned empty identity", constants.ErrEnrollmentFailed)
	}

	if err := agent.EnrollAppIdentity(ctx, session.fileSvc, session.cfg, string(integration.ID), reason, notices); err != nil {
		return nil, err
	}
	return session, nil
}

func startGatewayWithServices(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config, requestedPosture constants.Posture) (constants.Posture, error) {
	if err := validateRequestedPosture(requestedPosture); err != nil {
		return "", err
	}

	pm, err := platform.NewProcessManager(fileSvc)
	if err != nil {
		return "", fmt.Errorf("%w: %w", constants.ErrProcessStartFailed, err)
	}

	running, pid, err := pm.OperatorStatus()
	if err != nil {
		return "", fmt.Errorf("%w: %w", constants.ErrProcessStartFailed, err)
	}

	var posture constants.Posture
	if running {
		posture, err = runningGatewayPosture(fileSvc, requestedPosture)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(os.Stderr, "[ztd] Gateway already running (PID %d, posture: %s)\n", pid, posture)
		if profile, perr := serve.ReadLaunchProfile(fileSvc); perr == nil {
			config.SetLocalGatewayPort(profile.Config.HTTPSPort)
		}
	} else {
		gatewayCfg, err := resolveGatewayLaunchConfig(fileSvc, requestedPosture)
		if err != nil {
			return "", err
		}
		posture = gatewayCfg.Posture
		fmt.Fprintf(os.Stderr, "[ztd] Starting gateway (posture: %s)...\n", posture)
		startOpts := platform.OperatorStartOptions{GatewayConfig: gatewayCfg, Notices: os.Stderr}
		if err := pm.StartOperator(ctx, &startOpts); err != nil {
			return "", fmt.Errorf("%w: %w", constants.ErrProcessStartFailed, err)
		}
		if err := serve.WriteLaunchProfile(fileSvc, startOpts.GatewayConfig); err != nil {
			if stopErr := pm.StopOperator(); stopErr != nil {
				return "", fmt.Errorf("%w: persist launch profile: %w; stop untracked gateway: %w", constants.ErrInternal, err, stopErr)
			}
			return "", fmt.Errorf("%w: persist launch profile: %w", constants.ErrInternal, err)
		}
		config.SetLocalGatewayPort(startOpts.HTTPSPort)

		healthURL := network.LocalhostHTTPSURL(startOpts.HTTPSPort) + constants.APIPaths.Health
		trustedClient, err := auth.BuildTrustedClient(fileSvc, cfg, 2*time.Second)
		if err != nil {
			return "", fmt.Errorf("%w: build trusted health client: %w", constants.ErrGatewayNotReady, err)
		}
		const (
			maxAttempts  = 30
			pollInterval = 500 * time.Millisecond
		)
		for i := 0; i < maxAttempts; i++ {
			healthReq, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
			if reqErr == nil {
				resp, doErr := trustedClient.Do(healthReq)
				if doErr == nil {
					resp.Body.Close()
					if resp.StatusCode == http.StatusOK {
						break
					}
				}
			}
			if i == maxAttempts-1 {
				return "", fmt.Errorf("%w: gateway did not become healthy after %v",
					constants.ErrGatewayNotReady, time.Duration(maxAttempts)*pollInterval)
			}
			select {
			case <-ctx.Done():
				return "", fmt.Errorf("%w: %w", constants.ErrGatewayNotReady, ctx.Err())
			case <-time.After(pollInterval):
			}
		}
	}

	fmt.Fprintf(os.Stderr, "[ztd] Gateway ready (L1-L5 governance active)\n")
	return posture, nil
}

type agentRunOptions struct {
	Verify        bool
	Posture       constants.Posture
	Sandbox       bool
	SandboxNetRaw string
}

// launchAgentWithGovernance starts the gateway if needed, performs CLI auth,
// then launches the requested agent with 'ztd mcp stdio --app <agent>' as its
// configured MCP server. The stdio bridge loads the agent's managed application
// credentials by name; no credential material or paths are passed through the
// environment.
func launchAgentWithGovernance(ctx context.Context, agentID string, extraArgs []string, verify bool, posture constants.Posture, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error), enrollerFactory authcmd.EnrollerFactory) error {
	return launchAgentWithOptions(ctx, agentID, extraArgs, agentRunOptions{
		Verify:  verify,
		Posture: posture,
	}, fileSvcFactory, enrollerFactory)
}

func launchAgentWithOptions(ctx context.Context, agentID string, extraArgs []string, opts agentRunOptions, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error), enrollerFactory authcmd.EnrollerFactory) error {
	integration, err := agent.Lookup(agentID)
	if err != nil {
		return fmt.Errorf("mcp: launch agent: %w", err)
	}

	session, err := startAndEnrollAgentSession(ctx, integration, opts.Posture, "ztd mcp agent run: enrolled by the authenticated owner", os.Stderr, fileSvcFactory, enrollerFactory)
	if err != nil {
		return err
	}

	agentBin, configPath, cleanup, launchArgs, err := prepareResolvedAgentLaunch(ctx, session.fileSvc, integration, string(integration.ID), opts.Verify)
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer cleanup()
	}
	if !integration.IsEphemeralConfig() {
		fmt.Fprintf(os.Stderr, "[ztd] Configured %s MCP settings at %s\n", integration.ID, pathutil.ToSlash(configPath))
	}
	return launchAgentProcessWithSandbox(ctx, integration, agentBin, extraArgs, launchArgs, configPath, opts)
}

// prepareAgentLaunch validates the agent binary, writes the agent config, computes launch
// args, and optionally verifies tool interception. The stdio bridge the agent spawns runs
// as application appName. Returns configPath, cleanup func, launchArgs.
func prepareAgentLaunch(ctx context.Context, fileSvc fs.RuntimeFileService, agentID, appName string, verify bool) (string, func(), []string, error) {
	integration, err := agent.Lookup(agentID)
	if err != nil {
		return "", nil, nil, fmt.Errorf("mcp: prepare launch: %w", err)
	}
	_, configPath, cleanup, launchArgs, err := prepareResolvedAgentLaunch(ctx, fileSvc, integration, appName, verify)
	return configPath, cleanup, launchArgs, err
}

func prepareResolvedAgentLaunch(ctx context.Context, fileSvc fs.RuntimeFileService, integration agent.Integration, appName string, verify bool) (string, string, func(), []string, error) {
	agentBin, err := integration.ResolveBinary(exec.LookPath)
	if err != nil {
		return "", "", nil, nil, fmt.Errorf("mcp: prepare launch: %w", err)
	}

	binaryPath, err := os.Executable()
	if err != nil {
		return "", "", nil, nil, fmt.Errorf("%w: %w", constants.ErrPathNotFound, err)
	}

	homeDir, err := agent.ResolveHomeDir()
	if err != nil {
		return "", "", nil, nil, fmt.Errorf("mcp: prepare launch: %w", err)
	}

	prepared, err := integration.Prepare(ctx, fileSvc, homeDir, binaryPath, appName, verify)
	if err != nil {
		return "", "", nil, nil, fmt.Errorf("mcp: prepare launch: %w", err)
	}

	return agentBin, prepared.ConfigPath, prepared.Cleanup, prepared.LaunchArgs, nil
}

func launchAgentProcessWithSandbox(ctx context.Context, integration agent.Integration, agentBin string, extraArgs, launchArgs []string, configPath string, opts agentRunOptions) error {
	launchArgs = agent.RewriteGooseLaunch(launchArgs, extraArgs)

	agentCmd := exec.CommandContext(ctx, agentBin, append(launchArgs, extraArgs...)...) //nolint:gosec
	agentCmd.Stdin = os.Stdin
	agentCmd.Stdout = os.Stdout
	agentCmd.Stderr = os.Stderr

	if opts.Sandbox {
		netModeRaw := opts.SandboxNetRaw
		if strings.TrimSpace(netModeRaw) == "" {
			netModeRaw = string(sandbox.NetworkHost)
		}
		netMode, err := sandbox.ParseNetworkMode(netModeRaw)
		if err != nil {
			return fmt.Errorf("mcp: agent sandbox: %w", err)
		}
		workDir, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("mcp: agent sandbox: resolve cwd: %w", err)
		}
		prof := sandbox.ExternalAgentProfile(workDir, configPath, "", netMode)
		wrapped, cleanup, err := sandbox.WrapCmd(ctx, agentCmd, prof)
		if err != nil {
			return fmt.Errorf("mcp: agent sandbox: %w", err)
		}
		defer cleanup()
		agentCmd = wrapped
		if integration.ToolLockdown == agent.LockdownPartial {
			fmt.Fprintf(os.Stderr, "[ztd] Kernel sandbox active (%s): %s native filesystem/syscall side channels are confined to workspace\n", sandbox.ProbeCapabilities().Backend, integration.ID)
		}
	} else if integration.ToolLockdown == agent.LockdownPartial {
		fmt.Fprintf(os.Stderr, "[ztd] WARNING: %s has partial native tool lockdown; actions outside MCP bypass ztd governance (pass --sandbox for kernel confinement)\n", integration.ID)
	}
	fmt.Fprintf(os.Stderr, "[ztd] Launching %s with L1-L5 governance via gateway\n", integration.ID)

	return agentCmd.Run()
}

func runMCPAgentRunWithOptions(ctx context.Context, args []string, opts agentRunOptions, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error), enrollerFactory authcmd.EnrollerFactory) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: specify an agent name to launch with ztd governance\n\nUsage:\n  ztd mcp agent run <agent> [-- <args...>]\n\nList supported agents with:\nztd mcp agent list", constants.ErrAgentNotFound)
	}

	integration, err := agent.Lookup(args[0])
	if err != nil {
		return fmt.Errorf("mcp: agent run: %w", err)
	}
	return launchAgentWithOptions(ctx, string(integration.ID), args[1:], opts, fileSvcFactory, enrollerFactory)
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gw

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/auth"
	authcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/auth"
	evalcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/eval"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	cligateway "github.com/zerotrustdata/ztd/internal/cli/gateway"
	"github.com/zerotrustdata/ztd/internal/cli/platform"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	"github.com/zerotrustdata/ztd/internal/cli/wizard"
	coreconfig "github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/gateway"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keyring"
	"github.com/zerotrustdata/ztd/internal/services/logging"
	"github.com/zerotrustdata/ztd/internal/services/network"
	"github.com/zerotrustdata/ztd/internal/services/profiling"
	"github.com/zerotrustdata/ztd/internal/services/storage"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func getBinaryName() string {
	if runtime.GOOS == "windows" {
		return constants.LocalBinaryNameWindows
	}
	return constants.LocalBinaryName
}

// GatewayFlags holds all gateway CLI flag values shared by gatewayStartCmd.
// It is populated by addGatewayFlags and converted to serve.GatewayConfig
// via gatewayFlagsToServeConfig.
type GatewayFlags struct {
	OperatorCapabilities                 constants.OperatorCapabilities
	InferenceOllamaEndpoint              string
	InferenceLlamaCppEndpoint            string
	InferenceLlamaCppModelRoot           string
	InferenceLlamaCppManaged             bool
	InferenceEngine                      bool
	InferenceLlamaCppServerBin           string
	InferenceLlamaCppPort                int
	InferenceLlamaCppTuning              coreconfig.LlamaCppTuning
	InferenceKeepAlive                   string
	ProviderBoundaryObserverID           string
	ProvenanceOperatorID                 string
	ProvenanceOperatorModelStorageRoot   string
	ProvenanceOperatorModelStorageFormat string

	Posture               string
	HTTPSPort             int
	DataDir               string
	PKIDir                string
	SecretsDir            string
	VaultDir              string
	PasskeyRpID           string
	PasskeyRpName         string
	PasskeyRpOrigins      []string
	RateLimitRPS          float64
	RateLimitBurst        int
	LogLevel              string
	CertIdentityMode      string
	MCPDownstreamURL      string
	MCPDownstreamCmd      string
	MCPDownstreamArgs     string
	A2ADownstreamURL      string
	PublicBaseURL         string
	AllowedOrigins        []string
	DoctrineDir           string
	PolicyGuardEnabled    bool
	PolicyGuardProfile    string
	PolicyGuardBundlePath string

	ListenHost                        string
	EvalExplorerEnabled               bool
	PublicSpectatorEnabled            bool
	PublicSpectatorPrivateAddr        string
	PublicSpectatorPublicAddr         string
	PublicSpectatorAllowContainerBind bool
	EvalExplorerAddr                  string
	EvalExplorerRoot                  string
	PublicSpectatorTrustedProxyCIDRs  []string
	PublicSpectatorDetailSeries       int
	AuditRetentionDays                int
	PprofListenAddr                   string
}

// addGatewayFlags registers all shared gateway flags on the given cobra command,
// binding them to the provided GatewayFlags struct.
func addGatewayFlags(cmd *cobra.Command, f *GatewayFlags) {
	cmd.Flags().Var(&f.OperatorCapabilities, "capabilities", "Comma-separated embedded Operator capabilities: data,inference,provenance,observer (repeatable; default: data)")
	cmd.Flags().StringVar(&f.InferenceOllamaEndpoint, "inference-ollama-endpoint", "", "Optional external Ollama local provider endpoint for embedded inference (default when no ZTD Engine or llama.cpp flag is set: ZTD_OLLAMA_ENDPOINT, else http://127.0.0.1:11434)")
	cmd.Flags().StringVar(&f.InferenceLlamaCppEndpoint, "inference-llamacpp-endpoint", "", "Optional external llama-server router endpoint for embedded inference; selects the llamacpp local provider")
	cmd.Flags().StringVar(&f.InferenceLlamaCppModelRoot, "inference-llamacpp-model-root", "", "GGUF model directory as seen by the Gateway (required with --inference-engine, --inference-llamacpp-managed, or --inference-llamacpp-endpoint)")
	cmd.Flags().BoolVar(&f.InferenceLlamaCppManaged, "inference-llamacpp-managed", false, "Supervise a loopback llama-server router over --inference-llamacpp-model-root for embedded inference; selects the llamacpp local provider")
	cmd.Flags().BoolVar(&f.InferenceEngine, "inference-engine", false, "Run ZTD Engine (built-in in-process inference engine) over --inference-llamacpp-model-root for embedded inference; selects the ztd-engine provider with no external daemon")
	cmd.Flags().StringVar(&f.InferenceLlamaCppServerBin, "inference-llamacpp-server-bin", "", "llama-server executable for --inference-llamacpp-managed (default: llama-server on PATH)")
	cmd.Flags().IntVar(&f.InferenceLlamaCppPort, "inference-llamacpp-port", 0, fmt.Sprintf("Loopback port of the managed llama-server router (default: %d with --inference-llamacpp-managed)", constants.InferenceLlamaCppManagedDefaultPort))
	config.RegisterLlamaCppTuningFlags(cmd.Flags(), &f.InferenceLlamaCppTuning)
	cmd.Flags().StringVar(&f.InferenceKeepAlive, "inference-keep-alive", "", "Provider keep-alive duration (llama.cpp accepts -1 or 0)")
	cmd.Flags().StringVar(&f.ProviderBoundaryObserverID, "provider-boundary-observer-id", "", "Stable observer identity")
	cmd.Flags().StringVar(&f.ProvenanceOperatorID, "provenance-operator-id", "", "Stable provenance identity")
	cmd.Flags().StringVar(&f.ProvenanceOperatorModelStorageRoot, "model-storage-root", "", "Root directory of the model weight store")
	cmd.Flags().StringVar(&f.ProvenanceOperatorModelStorageFormat, "model-storage-format", "", "Model store layout under --model-storage-root: ollama (default) or llamacpp")

	cmd.Flags().StringVar(&f.Posture, "posture", string(constants.DefaultPosture), postureFlagHelp())
	cmd.Flags().IntVar(&f.HTTPSPort, "https-port", 0, fmt.Sprintf("HTTPS port for mTLS API, Console, and TLS-pinned enrollment (default: %d)", constants.Ports.OperatorHttps))
	cmd.Flags().StringVar(&f.ListenHost, "listen-host", constants.LocalhostIP, "Bind host for the HTTPS listener (use 0.0.0.0 to listen on all interfaces, e.g. for container or LAN access)")
	cmd.Flags().StringVar(&f.DataDir, "data-dir", "", fmt.Sprintf("Data directory for SQLite database (default: %s in working directory)", constants.DefaultDataDir))
	cmd.Flags().StringVar(&f.PKIDir, "pki-dir", "", fmt.Sprintf("Directory for TLS certificates (default: %s)", constants.DefaultPKIDir))
	cmd.Flags().StringVar(&f.SecretsDir, "secrets-dir", "", fmt.Sprintf("Directory for platform secrets (default: %s)", constants.DefaultSecretsDir))
	cmd.Flags().StringVar(&f.VaultDir, "vault-dir", "", fmt.Sprintf("Directory for vault data (default: %s)", constants.DefaultVaultDirDesc))
	cmd.Flags().StringVar(&f.PasskeyRpID, "passkey-rp-id", "", "RP ID for passkey operations (default: localhost)")
	cmd.Flags().StringVar(&f.PasskeyRpName, "passkey-rp-name", "", "RP Name for passkey operations (default: ztd)")
	cmd.Flags().StringArrayVar(&f.PasskeyRpOrigins, "passkey-rp-origin", nil, "Additional RP origin for passkey operations (repeatable, e.g. http://localhost:8087)")
	cmd.Flags().Float64Var(&f.RateLimitRPS, "rate-limit-rps", 0, "Gateway requests per second limit (set to 0 to disable)")
	cmd.Flags().IntVar(&f.RateLimitBurst, "rate-limit-burst", 0, "Gateway rate limit burst size")
	cmd.Flags().StringVar(&f.LogLevel, "log", "info", "Log level: info, error, debug")
	cmd.Flags().StringVar(&f.CertIdentityMode, "cert-mode", "", "Certificate mode: full (all hostnames/IPs), localhost (only localhost)")
	cmd.Flags().StringVar(&f.MCPDownstreamURL, "mcp-downstream-url", "", "URL of a downstream MCP server to proxy discovery and execution to (default: none)")
	cmd.Flags().StringVar(&f.MCPDownstreamCmd, "mcp-downstream-cmd", "", "Command of a downstream MCP subprocess to proxy discovery and execution to (default: none)")
	cmd.Flags().StringVar(&f.MCPDownstreamArgs, "mcp-downstream-args", "", "Comma-separated arguments for the downstream MCP subprocess (default: none)")
	cmd.Flags().StringVar(&f.A2ADownstreamURL, "a2a-downstream-url", "", "URL of a downstream A2A server to proxy execution to (default: none)")
	cmd.Flags().StringVar(&f.PublicBaseURL, "public-base-url", "", "Public base URL for approval links and host validation (e.g., https://demo.zerotrustdata.io)")
	cmd.Flags().StringArrayVar(&f.AllowedOrigins, "cors-origin", nil, "Allowed CORS origin for cross-origin browser access (repeatable, e.g. https://lovable.dev)")
	cmd.Flags().StringVar(&f.DoctrineDir, "doctrine-dir", "", "Directory containing doctrine JSON files for L1 threat detection (default: hardcoded MITRE patterns only)")
	cmd.Flags().BoolVar(&f.PolicyGuardEnabled, "policy-guard", false, "Attach Phase 2 DataFlowPolicyGuard (ztd-policy-v1: taint tracking, capability scopes, CEL rules, secret handles) to L1/L4 governance")
	cmd.Flags().StringVar(&f.PolicyGuardProfile, "policy-guard-profile", "", "Built-in DataFlowPolicyGuard bundle profile when --policy-guard is enabled: strict (default) or devops")
	cmd.Flags().StringVar(&f.PolicyGuardBundlePath, "policy-bundle", "", "Path to a JSON PolicyBundle file for DataFlowPolicyGuard when --policy-guard is enabled (mutually exclusive with --policy-guard-profile)")
	cmd.Flags().BoolVar(&f.EvalExplorerEnabled, "eval-explorer", true, "Start the in-process evaluation feed (ingest and store) and the evaluation explorer listener that serves it (false starts no feed listener, so --public-spectator has no effect)")
	cmd.Flags().BoolVar(&f.PublicSpectatorEnabled, "public-spectator", true, "Mirror the evaluation feed to the anonymous public read listener and the configured bucket (false keeps the feed local to the evaluation explorer listener)")
	cmd.Flags().StringVar(&f.PublicSpectatorPrivateAddr, "public-spectator-private-listen", "", fmt.Sprintf("Loopback address for authenticated evaluation feed ingest (default: 127.0.0.1:%d)", constants.PublicSpectatorPrivatePort))
	cmd.Flags().StringVar(&f.PublicSpectatorPublicAddr, "public-spectator-public-listen", "", fmt.Sprintf("Loopback address for anonymous public mirror reads (default: 127.0.0.1:%d)", constants.PublicSpectatorPublicPort))
	cmd.Flags().BoolVar(&f.PublicSpectatorAllowContainerBind, "public-spectator-allow-container-bind", false, "Allow the public mirror read and evaluation explorer listeners to bind 0.0.0.0 for container or direct cloud VM ingress (private ingest always remains loopback-only)")
	cmd.Flags().StringVar(&f.EvalExplorerAddr, "eval-explorer-listen", "", fmt.Sprintf("Loopback address for the evaluation explorer SPA (default: 127.0.0.1:%d)", constants.EvalExplorerDefaultPort))
	cmd.Flags().StringVar(&f.EvalExplorerRoot, "eval-explorer-root", "", "Directory containing the built evaluation explorer dist assets")
	cmd.Flags().StringArrayVar(&f.PublicSpectatorTrustedProxyCIDRs, "public-spectator-trusted-proxy-cidr", nil, "Trusted proxy CIDR allowed to provide exactly one CF-Connecting-IP address (repeatable)")
	cmd.Flags().IntVar(&f.PublicSpectatorDetailSeries, "public-spectator-detail-release-series", constants.PublicDetailReleaseSeriesDefault, "Newest release series (vMAJOR.MINOR.x) whose runs the evaluation feed publishes in full; older runs keep only their run and model summaries")
	cmd.Flags().IntVar(&f.AuditRetentionDays, "audit-retention-days", storage.DefaultAuditRetentionDays, "Days to retain chained audit events in ztd.db before signed checkpoint pruning")
	cmd.Flags().StringVar(&f.PprofListenAddr, "pprof-listen", "", fmt.Sprintf("Loopback address serving Go pprof profiles at /debug/pprof/, e.g. 127.0.0.1:%d (default: disabled)", constants.ProfilingSuggestedPort))
}

func validateAuditRetentionDays(days int) error {
	if days < 1 {
		return fmt.Errorf("gateway: --audit-retention-days %d must be >= 1: %w", days, constants.ErrValidationFailed)
	}
	return nil
}

// validateDetailReleaseSeries rejects a public mirror detail window below one
// series. The flag defaults to constants.PublicDetailReleaseSeriesDefault, so a
// smaller value arrives only when typed.
func validateDetailReleaseSeries(series int) error {
	if series < 1 {
		return fmt.Errorf("gateway: --public-spectator-detail-release-series %d: %w", series, constants.ErrPublicFeedDetailWindowConfig)
	}
	return nil
}

// validateAndNormalizePolicyGuardFlags canonicalizes a relative --policy-bundle
// path at the CLI edge and fails closed on inconsistent or invalid policy guard
// configuration before network detection or process launch.
func validateAndNormalizePolicyGuardFlags(f *GatewayFlags) error {
	f.PolicyGuardProfile = strings.TrimSpace(f.PolicyGuardProfile)
	f.PolicyGuardBundlePath = strings.TrimSpace(f.PolicyGuardBundlePath)
	if !f.PolicyGuardEnabled && (f.PolicyGuardProfile != "" || f.PolicyGuardBundlePath != "") {
		return fmt.Errorf("gateway: --policy-guard-profile and --policy-bundle require --policy-guard: %w", constants.ErrPolicyBundleInvalid)
	}
	if f.PolicyGuardProfile != "" && f.PolicyGuardBundlePath != "" {
		return fmt.Errorf("gateway: --policy-guard-profile and --policy-bundle are mutually exclusive: %w", constants.ErrPolicyBundleInvalid)
	}
	if f.PolicyGuardBundlePath != "" {
		absPath, err := filepath.Abs(f.PolicyGuardBundlePath)
		if err != nil {
			return fmt.Errorf("gateway: resolve --policy-bundle %q: %w", f.PolicyGuardBundlePath, err)
		}
		f.PolicyGuardBundlePath = absPath
	}
	if f.PolicyGuardEnabled {
		if _, err := governance.ResolvePolicyBundle(f.PolicyGuardProfile, f.PolicyGuardBundlePath); err != nil {
			return fmt.Errorf("gateway: validate policy guard: %w", err)
		}
	}
	return nil
}

// postureFlagHelp describes every posture for the --posture flag, generated
// from the constants.Posture owner so the help cannot drift from enforcement.
func postureFlagHelp() string {
	descriptions := make([]string, 0, len(constants.AllPostures))
	for _, p := range constants.AllPostures {
		descriptions = append(descriptions, p.Description())
	}
	return "Gateway posture: " + strings.Join(descriptions, ", ")
}

// resolveGatewayFlags finalizes gateway flag values. Gateway configuration is
// flag-only, except that the user_endpoint ZTD_OLLAMA_ENDPOINT supplies
// --inference-ollama-endpoint when the flag is blank and neither
// --inference-llamacpp-endpoint nor --inference-llamacpp-managed selects
// llama.cpp.
func resolveGatewayFlags(f GatewayFlags) GatewayFlags {
	f.InferenceOllamaEndpoint = config.InferenceOllamaEndpoint(f.InferenceOllamaEndpoint, f.InferenceLlamaCppEndpoint, f.InferenceLlamaCppManaged || f.InferenceEngine)
	return f
}

// gatewayFlagsToServeConfig converts GatewayFlags into serve.GatewayConfig.
// This is the single conversion point between CLI flags and the foreground
// gateway config struct.
// tribunalConsensusSignerFactory unseals the Gateway-hosted Tribunal member
// signing keys from the runtime tree at workingDir.
func tribunalConsensusSignerFactory(workingDir string) func(context.Context, fs.RuntimeFileService, keyring.Keyring) (gateway.ConsensusMemberSigner, error) {
	return func(ctx context.Context, fileSvc fs.RuntimeFileService, kr keyring.Keyring) (gateway.ConsensusMemberSigner, error) {
		cfg, err := config.Load(workingDir)
		if err != nil {
			return nil, fmt.Errorf("gateway: load consensus signer config: %w", err)
		}
		cfg.Keyring = kr
		return auth.NewTribunalConsensusSigner(ctx, fileSvc, cfg), nil
	}
}

func gatewayFlagsToServeConfig(f GatewayFlags) serve.GatewayConfig {
	return serve.GatewayConfig{
		OperatorCapabilities:                 f.OperatorCapabilities,
		InferenceOllamaEndpoint:              f.InferenceOllamaEndpoint,
		InferenceLlamaCppEndpoint:            f.InferenceLlamaCppEndpoint,
		InferenceLlamaCppModelRoot:           f.InferenceLlamaCppModelRoot,
		InferenceLlamaCppManaged:             f.InferenceLlamaCppManaged,
		InferenceEngine:                      f.InferenceEngine,
		InferenceLlamaCppServerBin:           f.InferenceLlamaCppServerBin,
		InferenceLlamaCppPort:                f.InferenceLlamaCppPort,
		InferenceLlamaCppTuning:              f.InferenceLlamaCppTuning,
		InferenceKeepAlive:                   f.InferenceKeepAlive,
		ProviderBoundaryObserverID:           f.ProviderBoundaryObserverID,
		ProvenanceOperatorID:                 f.ProvenanceOperatorID,
		ProvenanceOperatorModelStorageRoot:   f.ProvenanceOperatorModelStorageRoot,
		ProvenanceOperatorModelStorageFormat: f.ProvenanceOperatorModelStorageFormat,
		Posture:                              constants.Posture(f.Posture),
		HTTPSPort:                            f.HTTPSPort,
		ListenHost:                           f.ListenHost,
		DataDir:                              f.DataDir,
		PKIDir:                               f.PKIDir,
		SecretsDir:                           f.SecretsDir,
		VaultDir:                             f.VaultDir,
		PasskeyRpID:                          f.PasskeyRpID,
		PasskeyRpName:                        f.PasskeyRpName,
		PasskeyRpOrigins:                     f.PasskeyRpOrigins,
		RateLimitRPS:                         f.RateLimitRPS,
		RateLimitBurst:                       f.RateLimitBurst,
		LogLevel:                             f.LogLevel,
		CertIdentityMode:                     f.CertIdentityMode,
		MCPDownstreamURL:                     f.MCPDownstreamURL,
		MCPDownstreamCmd:                     f.MCPDownstreamCmd,
		MCPDownstreamArgs:                    parseDownstreamArgs(f.MCPDownstreamArgs),
		A2ADownstreamURL:                     f.A2ADownstreamURL,
		PublicBaseURL:                        f.PublicBaseURL,
		AllowedOrigins:                       f.AllowedOrigins,
		DoctrineDir:                          f.DoctrineDir,
		PolicyGuardEnabled:                   f.PolicyGuardEnabled,
		PolicyGuardProfile:                   f.PolicyGuardProfile,
		PolicyGuardBundlePath:                f.PolicyGuardBundlePath,
		EvalExplorerEnabled:                  f.EvalExplorerEnabled,
		PublicSpectatorEnabled:               f.PublicSpectatorEnabled,
		PublicSpectatorPrivateAddr:           f.PublicSpectatorPrivateAddr,
		PublicSpectatorPublicAddr:            f.PublicSpectatorPublicAddr,
		PublicSpectatorAllowContainerBind:    f.PublicSpectatorAllowContainerBind,
		EvalExplorerAddr:                     f.EvalExplorerAddr,
		EvalExplorerRoot:                     f.EvalExplorerRoot,
		PublicSpectatorTrustedProxyCIDRs:     f.PublicSpectatorTrustedProxyCIDRs,
		PublicSpectatorDetailSeries:          f.PublicSpectatorDetailSeries,
		AuditRetentionDays:                   f.AuditRetentionDays,
		PprofListenAddr:                      f.PprofListenAddr,
	}
}

func parseDownstreamArgs(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	res := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			res = append(res, trimmed)
		}
	}
	return res
}

// wizardRunner is the function signature for launching the interactive wizard.
// Tests inject a fake runner to avoid starting a real Bubble Tea program.
type wizardRunner func(wizard.Options) (wizard.Result, error)

// defaultWizardRunner calls wizard.Run with the given options.
func defaultWizardRunner(opts wizard.Options) (wizard.Result, error) {
	return wizard.Run(opts)
}

// wizardConfigFromFlags maps resolved GatewayFlags into the focused wizard.Config.
// Only wizard-owned fields are included — the wizard never sees flags it cannot edit.
func wizardConfigFromFlags(f GatewayFlags) wizard.Config {
	return wizard.Config{
		PublicBaseURL:    f.PublicBaseURL,
		CertIdentityMode: f.CertIdentityMode,
		AllowedOrigins:   f.AllowedOrigins,
		Posture:          f.Posture,
		PasskeyRpID:      f.PasskeyRpID,
		PasskeyRpName:    f.PasskeyRpName,
		PasskeyRpOrigins: f.PasskeyRpOrigins,
		MCPDownstreamURL: f.MCPDownstreamURL,
		A2ADownstreamURL: f.A2ADownstreamURL,
	}
}

// applyWizardConfig merges wizard-owned fields from the wizard result back into
// resolved GatewayFlags. Only fields the wizard edits are overwritten; all other
// flags (ports, directories, log level, rate limits, etc.) are preserved.
func applyWizardConfig(f GatewayFlags, wc wizard.Config) GatewayFlags {
	f.PublicBaseURL = wc.PublicBaseURL
	f.CertIdentityMode = wc.CertIdentityMode
	f.AllowedOrigins = wc.AllowedOrigins
	f.Posture = wc.Posture
	f.PasskeyRpID = wc.PasskeyRpID
	f.PasskeyRpName = wc.PasskeyRpName
	f.PasskeyRpOrigins = wc.PasskeyRpOrigins
	f.MCPDownstreamURL = wc.MCPDownstreamURL
	f.A2ADownstreamURL = wc.A2ADownstreamURL
	return f
}

// detectIdentityResult holds the result of network identity detection.
type detectIdentityResult struct {
	Identity       *network.NetworkIdentity
	CertMode       string
	IdentityData   []byte
	ShouldFallback bool
}

// detectIdentity performs network identity detection and returns the result.
func detectIdentity(ctx context.Context, logger *slog.Logger, certIdentityMode string) detectIdentityResult {
	netDetector := network.NewDetector(logger)
	netIdentity, err := netDetector.DetectAll(ctx)
	if err != nil {
		return detectIdentityResult{
			CertMode:       "localhost",
			ShouldFallback: true,
		}
	}

	// Default to full identity mode if not specified via flag
	if certIdentityMode == "" {
		certIdentityMode = "full"
	}

	// Serialize network identity to pass to subprocess
	var identityData []byte
	if certIdentityMode == "full" && netIdentity != nil {
		identityData, err = json.Marshal(netIdentity)
		if err != nil {
			return detectIdentityResult{
				CertMode:       "localhost",
				ShouldFallback: true,
			}
		}
	}

	return detectIdentityResult{
		Identity:     netIdentity,
		CertMode:     certIdentityMode,
		IdentityData: identityData,
	}
}

func Cmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "gw",
		Aliases: []string{"gateway"},
		Short:   "Manage the ztd Gateway (ztdg) lifecycle",
		Long:    `Gateway lifecycle commands for starting, stopping, and checking the status of the ztd Gateway.`,
	}

	cmd.AddCommand(
		shared.DeclareNoCLIRenewal(gatewayStartCmd()),
		shared.DeclareNoCLIRenewal(gatewayRecoverCmd()),
		shared.DeclareNoCLIRenewal(gatewayStopCmd()),
		shared.DeclareNoCLIRenewal(gatewayStatusCmd()),
		shared.DeclareNoCLIRenewal(gatewayRestartCmd()),
		shared.DeclareNoCLIRenewal(gatewayConnectCmd()),
		shared.DeclareNoCLIRenewal(gatewayLogsCmd()),
		gatewaySettingsCmd(),
		shared.DeclareNoCLIRenewal(gatewayResetCmd()),
		shared.DeclareNoCLIRenewal(gatewayCleanCmd()),
		shared.DeclareNoCLIRenewal(gatewaySetupCmd()),
		dataCmd(),
		shared.DeclareNoCLIRenewal(securityCmd()),
		shared.DeclareNoCLIRenewal(tunnelCmd()),
		shared.DeclareNoCLIRenewal(uiCmd()),
	)

	return cmd
}

func gatewaySetupCmd() *cobra.Command {
	return gatewaySetupCmdWithConfig(defaultWizardRunner)
}

func gatewaySetupCmdWithConfig(runWizard wizardRunner) *cobra.Command {
	var flags GatewayFlags

	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Run the interactive setup wizard",
		Long: `Launch the interactive onboarding wizard to configure gateway settings
such as posture, consensus, passkey, CORS, and certificate options.
The wizard guides you through each setting and produces a resolved configuration.

Any flags provided on the command line are used as initial values in the wizard.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateDetailReleaseSeries(flags.PublicSpectatorDetailSeries); err != nil {
				return err
			}
			if err := validateAuditRetentionDays(flags.AuditRetentionDays); err != nil {
				return err
			}
			resolved := resolveGatewayFlags(flags)

			result, err := runWizard(wizard.Options{
				InitialConfig: wizardConfigFromFlags(resolved),
				ProgramOptions: []tea.ProgramOption{
					tea.WithInput(cmd.InOrStdin()),
					tea.WithOutput(cmd.OutOrStdout()),
				},
			})
			if err != nil {
				return fmt.Errorf("gateway: wizard: %w", err)
			}
			if result.Cancel {
				cmd.Println("Setup cancelled.")
				return nil
			}

			resolved = applyWizardConfig(resolved, result.Config)

			cmd.Println("Setup complete. Configuration:")
			cmd.Printf("  Posture:            %s\n", resolved.Posture)
			cmd.Printf("  Public Base URL:    %s\n", resolved.PublicBaseURL)
			cmd.Printf("  Cert Identity Mode: %s\n", resolved.CertIdentityMode)
			cmd.Printf("  MCP Downstream URL: %s\n", resolved.MCPDownstreamURL)
			cmd.Printf("  A2A Downstream URL: %s\n", resolved.A2ADownstreamURL)
			cmd.Printf("  Passkey RP ID:      %s\n", resolved.PasskeyRpID)
			cmd.Printf("  Passkey RP Name:    %s\n", resolved.PasskeyRpName)
			if len(resolved.AllowedOrigins) > 0 {
				cmd.Printf("  Allowed Origins:    %s\n", strings.Join(resolved.AllowedOrigins, ", "))
			}
			if len(resolved.PasskeyRpOrigins) > 0 {
				cmd.Printf("  Passkey RP Origins: %s\n", strings.Join(resolved.PasskeyRpOrigins, ", "))
			}
			cmd.Println()
			cmd.Println("Launch the gateway with these settings:")
			cmd.Println(getBinaryName() + " gw start")

			return nil
		},
	}

	addGatewayFlags(cmd, &flags)

	return cmd
}

func gatewayStartCmd() *cobra.Command {
	return gatewayStartCmdWithConfig(shared.LoadConfig, shared.NewFileSvc, defaultWizardRunner)
}

func gatewayStartCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
	runWizard wizardRunner,
) *cobra.Command {
	var flags GatewayFlags
	var follow bool
	var interactive bool
	var quiet bool
	var acceptUnrecoverable bool

	cmd := &cobra.Command{
		Use:   string(constants.ThinkingPhaseStart),
		Short: "Start the ztd Gateway",
		Long: `Start the ztd Gateway as a background process. The gateway runs in its own
session (setsid) so Ctrl+C in the terminal does not affect it.

When --follow (-f) is used, the gateway runs in the foreground instead of the
background. Ctrl+C will stop the gateway directly.

When --cert-mode full is selected, the CLI detects network identity once, writes
it to a temporary JSON file in the runtime directory, and passes that file to
the Gateway subprocess. --cert-mode localhost continues to use loopback-only
identities, including IPv6 localhost when available.

On Linux, an existing ssh-agent-sealed vault is checked before startup. If its
key is missing, the CLI prints copy-and-paste commands to load that key, and
names 'gw recover' when the original key is gone. In a terminal it can ask to
load the matching local key into the current agent for 24 hours; OpenSSH handles
the SSH key passphrase. Loading that key never replaces the vault key.
'gw recover' installs a saved recovery key and re-seals it under the key the
agent holds now.

The first start that creates a master key prints a recovery key once and stores
it only after you type it back. There is no second copy. Lose that key and the
OS key store, and this gateway cannot be restored. A start without a terminal
refuses to create the key unless --accept-unrecoverable is set. Install a saved
key with 'gw recover'.

Posture Persistence: The complete launch configuration is persisted in
.ztd/pids/operator-launch-profile.json on every successful background start. When
using 'gateway restart', the full configuration (CORS, passkey, ports, posture,
downstream routes, rate limits, doctrine, consensus, vault, cert mode, public
base URL, listen host) is read from this profile and restored. If the profile is missing or
malformed, the restart fails closed rather than falling back to default settings.
Valid posture values are 'doctrine', 'consensus', 'ratify', and 'notary'.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if quiet {
				previousOut := cmd.OutOrStdout()
				defer cmd.SetOut(previousOut)
				cmd.SetOut(io.Discard)
			}
			cfg, err := configLoader("")
			if err != nil {
				return fmt.Errorf("gateway: load config: %w", err)
			}

			resolved := resolveGatewayFlags(flags)

			if interactive {
				result, err := runWizard(wizard.Options{
					InitialConfig: wizardConfigFromFlags(resolved),
					ProgramOptions: []tea.ProgramOption{
						tea.WithInput(cmd.InOrStdin()),
						tea.WithOutput(cmd.OutOrStdout()),
					},
				})
				if err != nil {
					return fmt.Errorf("gateway: wizard: %w", err)
				}
				if result.Cancel {
					cmd.Println("Onboarding cancelled.")
					return nil
				}
				resolved = applyWizardConfig(resolved, result.Config)
			}

			// Validate posture at CLI edge for clean error messages (before
			// network detection to fail fast on invalid input)
			posture, err := constants.ParsePosture(resolved.Posture)
			if err != nil {
				return err
			}
			if err := validateDetailReleaseSeries(resolved.PublicSpectatorDetailSeries); err != nil {
				return err
			}
			if err := validateAuditRetentionDays(resolved.AuditRetentionDays); err != nil {
				return err
			}
			if resolved.PprofListenAddr != "" {
				if err := profiling.ValidateListenAddress(resolved.PprofListenAddr); err != nil {
					return err
				}
			}
			if err := validateAndNormalizePolicyGuardFlags(&resolved); err != nil {
				return err
			}

			// A running Gateway is checked before identity detection so a
			// rerun reports reuse or a configuration conflict without first
			// printing the startup network inventory.
			fileSvc, err := fileSvcFactory("", slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			pm, err := platform.NewProcessManager(fileSvc)
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInternal, err)
			}
			if !follow {
				running, pid, err := pm.OperatorStatus()
				if err != nil {
					return fmt.Errorf("%w: %w", constants.ErrPIDReadFailed, err)
				}
				if running {
					return reuseRunningGateway(cmd, fileSvc, gatewayFlagsToServeConfig(resolved), pid)
				}
			}
			if err := prepareGatewayKeystore(cmd, fileSvc); err != nil {
				return err
			}
			if err := shared.EnsureRecoveryKey(cmd.InOrStdin(), cmd.ErrOrStderr(), fileSvc, cfg.Keyring, keystore.RecoveryRoleGateway, acceptUnrecoverable); err != nil {
				return err
			}

			logger, err := logging.NewLogger(constants.LogLevelInfo, os.Stderr)
			if err != nil {
				return fmt.Errorf("gateway: create logger: %w", err)
			}
			identityResult := detectIdentity(cmd.Context(), logger, resolved.CertIdentityMode)

			if identityResult.ShouldFallback {
				cmd.Printf("Warning: Failed to detect network identity\n")
				cmd.Println("Falling back to localhost-only mode")
			} else {
				printNetworkIdentity(cmd, resolved.ListenHost, identityResult.Identity)
			}

			gatewayCfg := gatewayFlagsToServeConfig(resolved)
			gatewayCfg.CertIdentityMode = identityResult.CertMode

			// Foreground mode: run gateway directly in the current process
			if follow {
				cmd.Println("[ztd] Starting ztd Gateway in foreground...")
				cmd.Printf("[ztd] Gateway posture: %s\n", posture.Description())

				if len(identityResult.IdentityData) > 0 {
					if err := pm.CreateDirectories(); err != nil {
						return fmt.Errorf("%w: %w", constants.ErrInternal, err)
					}
					gatewayCfg.NetworkIdentityFile, err = pm.WriteNetworkIdentityFile(identityResult.IdentityData)
					if err != nil {
						return fmt.Errorf("%w: %w", constants.ErrInternal, err)
					}
				}
				gatewayCfg.ConsensusMemberSignerFactory = tribunalConsensusSignerFactory(gatewayCfg.WorkingDir)
				evalCatalog := evalcmd.BuildManageCatalog()
				gatewayCfg.EvalCatalog = &evalCatalog

				// Run gateway (this blocks until shutdown)
				return serve.RunGateway(gatewayCfg, shared.VersionInfoFromCmd(cmd))
			}

			// Background mode: start gateway as a background process
			cmd.Println("[ztd] Starting ztd Gateway service...")
			cmd.Printf("[ztd] Gateway posture: %s\n", posture.Description())

			startOpts := platform.OperatorStartOptions{GatewayConfig: gatewayCfg, Notices: cmd.ErrOrStderr()}
			if err := pm.StartOperator(cmd.Context(), &startOpts); err != nil {
				return err
			}
			gatewayCfg = startOpts.GatewayConfig

			_, pid, err := pm.OperatorStatus()
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrPIDReadFailed, err)
			}

			// Persist the complete validated launch profile so `gw restart`
			// can reconstruct the full configuration rather than falling back
			// to posture-only defaults. Written only after StartOperator
			// succeeds so the profile always reflects a known-good launch.
			if err := serve.WriteLaunchProfile(fileSvc, gatewayCfg); err != nil {
				if stopErr := pm.StopOperator(); stopErr != nil {
					return fmt.Errorf("%w: persist launch profile: %w; stop untracked gateway: %w", constants.ErrInternal, err, stopErr)
				}
				return fmt.Errorf("%w: persist launch profile: %w", constants.ErrInternal, err)
			}

			cmd.Printf("[ztd] Gateway started (PID: %d)\n", pid)
			cmd.Println()
			printListenHostNotice(cmd, gatewayCfg.ListenHost)
			printNextSteps(cmd, posture, gatewayCfg, network.GetExternalInterfaceIP())

			return nil
		},
	}

	addGatewayFlags(cmd, &flags)
	cmd.Flags().BoolVar(&quiet, "quiet", false, "Suppress startup guidance")
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "Run gateway in foreground (Ctrl+C stops gateway)")
	cmd.Flags().BoolVarP(&interactive, "interactive", "i", false, "Launch interactive onboarding wizard")
	cmd.Flags().BoolVar(&acceptUnrecoverable, shared.FlagAcceptUnrecoverable, false, shared.AcceptUnrecoverableHelp)

	return cmd
}

func gatewayStopCmd() *cobra.Command {
	return gatewayStopCmdWithConfig(shared.LoadConfig, shared.NewFileSvc)
}

func gatewayStopCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop the ztd Gateway",
		Long: `Stop the running ztd Gateway process by sending a termination signal to the
managed process. If the gateway is not running, this command is a no-op.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := configLoader("")
			if err != nil {
				return fmt.Errorf("gateway: load config: %w", err)
			}

			fileSvc, err := fileSvcFactory("", slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			pm, err := platform.NewProcessManager(fileSvc)
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInternal, err)
			}

			running, pid, err := pm.OperatorStatus()
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrPIDReadFailed, err)
			}
			if !running {
				cmd.Println("ztd Gateway is not running")
				return nil
			}

			cmd.Printf("Stopping ztd Gateway (PID: %d)...\n", pid)
			if err := pm.StopOperator(); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrProcessStopFailed, err)
			}
			if running, pid, err := pm.OperatorStatus(); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrPIDReadFailed, err)
			} else if running {
				return fmt.Errorf("%w: Gateway still running (PID: %d)", constants.ErrProcessStopFailed, pid)
			}

			cmd.Println("ztd Gateway stopped successfully")
			return nil
		},
	}
	return cmd
}

func gatewayStatusCmd() *cobra.Command {
	return gatewayStatusCmdWithConfig(shared.LoadConfig, authcmd.DefaultAPIClientFactory, shared.NewFileSvc)
}

func gatewayStatusCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	clientFactory authcmd.APIClientFactory,
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Check Gateway health and status",
		Long:  "Show Gateway status, Operator capabilities, and enrollment counts.",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := configLoader("")
			if err != nil {
				return fmt.Errorf("gateway: load config: %w", err)
			}
			return printGatewayStatus(cmd, cfg, clientFactory, fileSvcFactory)
		},
	}

	return cmd
}

func printEnrollmentSummary(w io.Writer, client authcmd.APIClient) {
	if client == nil {
		fmt.Fprintln(w, "Enrollments  unavailable (CLI not enrolled)")
		return
	}
	pendingCount, userCount, appCount, dashboardCount := "?", "?", "?", "?"
	body, err := client.Get(constants.APIPaths.AuthPlatformEnrollmentPending)
	var pending models.PlatformEnrollmentPendingResponse
	if err == nil && json.Unmarshal(body, &pending) == nil {
		pendingCount = strconv.Itoa(len(pending.Requests))
	}
	body, err = client.Get(constants.APIPaths.Users)
	var users []models.User
	if err == nil && json.Unmarshal(body, &users) == nil {
		userCount = strconv.Itoa(len(users))
	}
	enrolled, ok := cligateway.FetchEnrolled(client.Get)
	if ok {
		apps, dashboards := 0, 0
		for _, entry := range enrolled {
			switch entry.ComponentKind {
			case models.PlatformComponentApplication:
				apps++
			case models.PlatformComponentDashboard:
				dashboards++
			}
		}
		appCount, dashboardCount = strconv.Itoa(apps), strconv.Itoa(dashboards)
	}
	fmt.Fprintf(w, "Enrollments  users %s | pending %s | apps %s | dashboards %s\n", userCount, pendingCount, appCount, dashboardCount)
}

func operatorHostnameDisplay(op *operatorv1.OperatorDocument) string {
	if op.CurrentHostname != "" {
		return op.CurrentHostname
	}
	if constants.OperatorType(op.OperatorType) == constants.OperatorTypeEmbedded {
		return "local"
	}
	if op.GetName() != "" {
		return op.GetName()
	}
	return "-"
}

func gatewayRestartCmd() *cobra.Command {
	return gatewayRestartCmdWithConfig(shared.LoadConfig, shared.NewFileSvc)
}

func gatewayRestartCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) *cobra.Command {
	var acceptUnrecoverable bool
	cmd := &cobra.Command{
		Use:   "restart",
		Short: "Restart the ztd Gateway",
		Long: `Restart the ztd Gateway by stopping the current process and starting a new
one. The complete launch configuration is read from the persisted launch profile
(.ztd/pids/operator-launch-profile.json) and restored across the restart. If the
profile is missing, malformed, or unsupported, the restart fails closed rather
than falling back to default settings. Network identity is re-detected on every
restart.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := configLoader("")
			if err != nil {
				return fmt.Errorf("gateway: load config: %w", err)
			}

			fileSvc, err := fileSvcFactory("", slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			pm, err := platform.NewProcessManager(fileSvc)
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInternal, err)
			}

			// Read the complete launch profile before stopping the
			// gateway. Missing, malformed, or unsupported profiles fail
			// closed — restart no longer falls back to posture-only
			// defaults.
			profile, err := serve.ReadLaunchProfile(fileSvc)
			if err != nil {
				return fmt.Errorf("gateway: read launch profile: %w", err)
			}
			previousConfig := profile.Config
			if err := prepareGatewayKeystore(cmd, fileSvc); err != nil {
				return err
			}
			if err := shared.EnsureRecoveryKey(cmd.InOrStdin(), cmd.ErrOrStderr(), fileSvc, cfg.Keyring, keystore.RecoveryRoleGateway, acceptUnrecoverable); err != nil {
				return err
			}

			running, _, err := pm.OperatorStatus()
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrPIDReadFailed, err)
			}

			if running {
				cmd.Println("Stopping ztd Gateway...")
				if err := pm.StopOperator(); err != nil {
					return fmt.Errorf("%w: %w", constants.ErrProcessStopFailed, err)
				}
			}

			cmd.Println("Starting ztd Gateway...")
			cmd.Printf("[ztd] Restarting with posture: %s\n", profile.Config.Posture)

			// Re-run network identity detection with the persisted cert
			// mode so the subprocess gets fresh identity state. The
			// subprocess re-detects identity in foreground; the parent
			// detection is for display and to resolve the effective mode
			// (which may fall back to "localhost" on detection failure).
			logger, err := logging.NewLogger(constants.LogLevelInfo, os.Stderr)
			if err != nil {
				return fmt.Errorf("gateway: create logger: %w", err)
			}
			identityResult := detectIdentity(cmd.Context(), logger, profile.Config.CertIdentityMode)

			if identityResult.ShouldFallback {
				cmd.Printf("Warning: Failed to detect network identity, falling back to localhost-only mode\n")
			} else {
				printNetworkIdentity(cmd, profile.Config.ListenHost, identityResult.Identity)
			}

			// Apply the resolved cert mode (may differ from the persisted
			// value if detection failed and fell back to "localhost").
			profile.Config.CertIdentityMode = identityResult.CertMode

			startOpts := platform.OperatorStartOptions{GatewayConfig: profile.Config, Notices: cmd.ErrOrStderr()}
			if err := pm.StartOperator(cmd.Context(), &startOpts); err != nil {
				// Only identity detection changed the requested configuration.
				// Retrying identical settings with the same executable repeats
				// verification; it cannot restore the previously running binary.
				if running && profile.Config.CertIdentityMode != previousConfig.CertIdentityMode && cmd.Context().Err() == nil {
					cmd.Println("Restoring the previous certificate configuration with the current executable...")
					rollbackOpts := platform.OperatorStartOptions{GatewayConfig: previousConfig, Notices: cmd.ErrOrStderr()}
					if rollbackErr := pm.StartOperator(cmd.Context(), &rollbackOpts); rollbackErr != nil {
						return fmt.Errorf("%w: restart: %w; rollback: %w", constants.ErrProcessStartFailed, err, rollbackErr)
					}
				}
				return fmt.Errorf("%w: %w", constants.ErrProcessStartFailed, err)
			}
			profile.Config = startOpts.GatewayConfig

			// Re-persist the profile with the resolved cert mode so the
			// next restart uses the effective configuration.
			if err := serve.WriteLaunchProfile(fileSvc, profile.Config); err != nil {
				if stopErr := pm.StopOperator(); stopErr != nil {
					return fmt.Errorf("%w: persist launch profile: %w; stop untracked gateway: %w", constants.ErrInternal, err, stopErr)
				}
				if running {
					rollbackOpts := platform.OperatorStartOptions{GatewayConfig: previousConfig, Notices: cmd.ErrOrStderr()}
					if rollbackErr := pm.StartOperator(cmd.Context(), &rollbackOpts); rollbackErr != nil {
						return fmt.Errorf("%w: persist launch profile: %w; rollback: %w", constants.ErrInternal, err, rollbackErr)
					}
				}
				return fmt.Errorf("%w: persist launch profile: %w", constants.ErrInternal, err)
			}

			cmd.Println("ztd Gateway restarted successfully")
			cmd.Printf("[ztd] Gateway posture: %s\n", profile.Config.Posture.Description())
			cmd.Println()
			printListenHostNotice(cmd, profile.Config.ListenHost)
			printNextSteps(cmd, profile.Config.Posture, profile.Config, network.GetExternalInterfaceIP())
			return nil
		},
	}
	cmd.Flags().BoolVar(&acceptUnrecoverable, shared.FlagAcceptUnrecoverable, false, shared.AcceptUnrecoverableHelp)

	return cmd
}

func gatewayLogsCmd() *cobra.Command {
	return gatewayLogsCmdWithConfig(shared.LoadConfig, shared.NewFileSvc)
}

func gatewayLogsCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) *cobra.Command {
	var follow bool

	cmd := &cobra.Command{
		Use:   "logs",
		Short: "View Gateway logs",
		Long: `View the ztd Gateway log file (.ztd/logs/ztd.log). Use --follow to
continuously tail the log output (like tail -f); following continues across a
rotation. The Gateway rotates ztd.log by size into ztd.log.1 (newest) through
ztd.log.5; read earlier records from those backups.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := configLoader("")
			if err != nil {
				return fmt.Errorf("gateway: load config: %w", err)
			}

			fileSvc, err := fileSvcFactory("", slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			pm, err := platform.NewProcessManager(fileSvc)
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInternal, err)
			}

			logSvc := pm.LogService()
			exists, err := logSvc.LogFileExists(context.Background())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInternal, err)
			}
			if !exists {
				cmd.Printf("No log file found at %s\n", logSvc.LogFilePath())
				return nil
			}
			handle, err := logSvc.OpenLogForRead(context.Background())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInternal, err)
			}
			defer handle.Close()
			return platform.TailLog(handle, follow)
		},
	}

	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "Follow log output (like tail -f)")

	return cmd
}

func gatewaySettingsCmd() *cobra.Command {
	return gatewaySettingsCmdWithConfig(shared.LoadConfig, authcmd.DefaultAPIClientFactory, shared.NewFileSvc)
}

func gatewaySettingsCmdWithConfig(configLoader func(string) (*config.Config, error), clientFactory authcmd.APIClientFactory, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "settings",
		Short: "Manage Gateway settings",
		Long: `Fetch and display the current gateway platform settings from the running
Gateway over mTLS.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := configLoader("")
			if err != nil {
				return fmt.Errorf("gateway: load config: %w", err)
			}

			fileSvc, err := fileSvcFactory("", slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			client, err := clientFactory(fileSvc, cfg)
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInternal, err)
			}

			resp, err := client.Get("/api/settings")
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrHTTPRequestExecuteFailed, err)
			}

			cmd.Println(string(resp))
			return nil
		},
	}
	return cmd
}

func gatewayResetCmd() *cobra.Command {
	var force bool
	var skipBackup bool

	cmd := &cobra.Command{
		Use:   string(constants.HistoryEventTypeReset),
		Short: "Reset Gateway data and secrets, then restart (.ztd is renamed to .ztd-<MMDDHHMM>)",
		Long: `Reset the ztd Gateway by stopping all services, running the same full runtime
cleanup as 'gw clean', then starting a new gateway. The runtime directory is not
deleted: it is renamed to .ztd-<MMDDHHMM> so it can be recovered.

Before proceeding, reset asks whether to back up evaluation evidence first.
Use --skip-backup to opt out and --yes/--force to skip the prompts (the backup
still runs unless --skip-backup is also given).`,
		RunE: func(cmd *cobra.Command, args []string) error {
			proceed, err := shared.ConfirmDestructive(cmd, shared.DestructiveOptions{
				Effects: []string{
					"Stop all running ztd services",
					"Rename the runtime directory (.ztd) aside to .ztd-<MMDDHHMM>; databases, secrets, logs and TLS/PKI are no longer used",
					"Remove ztd root CA anchors from the OS trust store; CLI credentials become invalid",
					"Start a fresh gateway with a new trust domain",
				},
				AssumeYes:  force,
				SkipBackup: skipBackup,
				Backup:     shared.EvalEvidenceBackup(shared.LoadConfig, shared.NewEvidenceFileSvc),
			})
			if err != nil || !proceed {
				return err
			}

			stopCmd := gatewayStopCmd()
			stopCmd.SetArgs([]string{})
			stopCmd.SetOut(cmd.OutOrStdout())
			stopCmd.SetErr(cmd.ErrOrStderr())
			stopCmd.SetIn(cmd.InOrStdin())
			if err := stopCmd.Execute(); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrProcessStopFailed, err)
			}

			cleanCmd := gatewayCleanCmd()
			// Reset already confirmed and offered the backup above.
			cleanCmd.SetArgs([]string{"--force", "--" + shared.FlagSkipBackup})
			cleanCmd.SetOut(cmd.OutOrStdout())
			cleanCmd.SetErr(cmd.ErrOrStderr())
			cleanCmd.SetIn(cmd.InOrStdin())
			if err := cleanCmd.Execute(); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInternal, err)
			}

			startCmd := gatewayStartCmd()
			startCmd.SetArgs([]string{})
			startCmd.SetOut(cmd.OutOrStdout())
			startCmd.SetErr(cmd.ErrOrStderr())
			startCmd.SetIn(cmd.InOrStdin())
			if err := startCmd.Execute(); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrProcessStartFailed, err)
			}

			return nil
		},
	}

	cmd.Flags().BoolVar(&force, "force", false, "Skip confirmation prompt")
	cmd.Flags().BoolVar(&force, "y", false, "Skip confirmation prompt (shorthand)")
	cmd.Flags().BoolVar(&force, "yes", false, "Skip confirmation prompt (shorthand)")
	shared.AddSkipBackupFlag(cmd, &skipBackup)

	return cmd
}

func gatewayCleanCmd() *cobra.Command {
	return gatewayCleanCmdWithConfig(shared.LoadConfig, shared.NewEvidenceFileSvc, defaultTrustInstallerFactory)
}

// systemTrustCleaner is the subset of platform.SystemTrustInstaller used by
// `gw clean` to remove ztd root CA anchors from the OS trust store before
// wiping the runtime directory. Defining it in the cmd package lets Tier 1
// tests inject a mock without touching the real OS trust store.
type systemTrustCleaner interface {
	ListStaleAnchors(ctx context.Context, currentFingerprint string) ([]platform.StaleAnchor, error)
	RemoveStaleAnchors(ctx context.Context, anchors []platform.StaleAnchor) error
}

// defaultTrustInstallerFactory returns the production SystemTrustInstaller.
// It is the default injected into gatewayCleanCmdWithConfig; tests pass a
// mock factory instead.
func defaultTrustInstallerFactory(fileSvc fs.RuntimeFileService) (systemTrustCleaner, error) {
	return platform.NewSystemTrustInstaller(fileSvc), nil
}

func gatewayCleanCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
	trustInstallerFactory func(fs.RuntimeFileService) (systemTrustCleaner, error),
) *cobra.Command {
	var force bool
	var skipBackup bool

	cmd := &cobra.Command{
		Use:   "clean",
		Short: "Destructively remove all Gateway state (.ztd is renamed to .ztd-<MMDDHHMM>)",
		Long: `Remove all ztd Gateway state: stops all services and moves the entire runtime
directory (SQLite databases, bootstrap secrets, logs, TLS/PKI certificates/keys)
out of the way. The directory is not deleted: it is renamed to
.ztd-<MMDDHHMM> (for example .ztd-09301401) so it can be recovered by hand.
Trust routes and credentials in the new runtime are gone, and CLI credentials
become invalid after this operation.

Before proceeding, clean asks whether to back up evaluation evidence first.
Use --skip-backup to opt out and --yes/--force to skip the prompts (the backup
still runs unless --skip-backup is also given).`,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, err := configLoader("")
			if err != nil {
				return fmt.Errorf("gateway: load config: %w", err)
			}
			reportWorkloadIdentities(cmd)

			proceed, err := shared.ConfirmDestructive(cmd, shared.DestructiveOptions{
				Effects: []string{
					"Stop all running ztd services",
					"Rename the runtime directory (.ztd) aside to .ztd-<MMDDHHMM>; nothing is deleted, but the gateway starts over with no databases, secrets, logs, or TLS/PKI",
					"Remove ztd root CA anchors from the OS trust store",
					"CLI credentials become invalid; after restarting the gateway, run ./ztd auth enroll user",
				},
				AssumeYes:  force,
				SkipBackup: skipBackup,
				Backup:     shared.EvalEvidenceBackup(configLoader, fileSvcFactory),
			})
			if err != nil || !proceed {
				return err
			}

			fileSvc, err := fileSvcFactory("", slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			pm, err := platform.NewProcessManager(fileSvc)
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInternal, err)
			}

			// Remove ztd root CA anchors from the OS trust store BEFORE
			// wiping the runtime directory. An empty keep-fingerprint lists
			// every ztd anchor (after clean there is no "current" one). This
			// runs before the runtime wipe so that, if OS cleanup fails with
			// an elevation error, the user can retry while the runtime state
			// is still intact. Best-effort: on ErrSystemTrustUnsupported
			// (stub platform) or any trust-store error, proceed with the
			// runtime wipe (the runtime wipe is the destructive primary
			// action). Log the error for visibility.
			trustCleaner, terr := trustInstallerFactory(fileSvc)
			if terr != nil {
				cmd.Println(fmt.Sprintf("Warning: could not initialize OS trust cleaner (%v). Proceeding with runtime wipe.", terr))
			} else {
				anchors, lerr := trustCleaner.ListStaleAnchors(context.Background(), "")
				if lerr != nil {
					if !errors.Is(lerr, constants.ErrSystemTrustUnsupported) {
						cmd.Println(fmt.Sprintf("Warning: could not enumerate OS trust anchors (%v). Proceeding with runtime wipe.", lerr))
					}
				} else if len(anchors) > 0 {
					cmd.Println(fmt.Sprintf("Removing %d ztd root CA anchor(s) from the OS trust store...", len(anchors)))
					if rerr := trustCleaner.RemoveStaleAnchors(context.Background(), anchors); rerr != nil {
						cmd.Println(fmt.Sprintf("Warning: could not remove all OS trust anchors (%v). Proceeding with runtime wipe. You may need to remove them manually.", rerr))
					} else {
						cmd.Println("OS trust anchors removed.")
					}
				}
			}

			archived, err := pm.Clean()
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInternal, err)
			}

			if archived == "" {
				cmd.Println("Clean complete. No runtime directory existed.")
			} else {
				cmd.Printf("Clean complete. Previous runtime state moved to %s (delete it manually once you no longer need it).\n", archived)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&force, "force", false, "Skip confirmation prompt")
	cmd.Flags().BoolVar(&force, "y", false, "Skip confirmation prompt (shorthand)")
	cmd.Flags().BoolVar(&force, "yes", false, "Skip confirmation prompt (shorthand)")
	shared.AddSkipBackupFlag(cmd, &skipBackup)

	return cmd
}

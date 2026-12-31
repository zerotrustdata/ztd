// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package operatorcmd

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"

	"github.com/spf13/cobra"
	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/cli/auth"
	authcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/auth"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	"github.com/zerotrustdata/ztd/internal/cli/stream"
	coreconfig "github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
	"github.com/zerotrustdata/ztd/internal/services/operatordeploy"
)

type operatorListEntry struct {
	OperatorID                   string                         `json:"operator_id"`
	OperatorSessionID            string                         `json:"operator_session_id"`
	OperatorType                 constants.OperatorType         `json:"operator_type"`
	OperatorCapabilities         constants.OperatorCapabilities `json:"operator_capabilities"`
	Status                       constants.OperatorStatus       `json:"status"`
	Component                    constants.ComponentName        `json:"component"`
	Hostname                     string                         `json:"hostname,omitempty"`
	Name                         string                         `json:"name,omitempty"`
	ExternalBindingID            string                         `json:"external_binding_id,omitempty"`
	LastHeartbeatAt              *time.Time                     `json:"last_heartbeat_at,omitempty"`
	InferenceOllamaEndpoint      string                         `json:"inference_ollama_endpoint,omitempty"`
	InferenceLlamaCppEndpoint    string                         `json:"inference_llamacpp_endpoint,omitempty"`
	InferenceLlamaCppModelRoot   string                         `json:"inference_llamacpp_model_root,omitempty"`
	InferenceLlamaCppManaged     bool                           `json:"inference_llamacpp_managed,omitempty"`
	InferenceEngine              bool                           `json:"inference_engine,omitempty"`
	ProvenanceModelStorageRoot   string                         `json:"provenance_operator_model_storage_root,omitempty"`
	ProvenanceModelStorageFormat string                         `json:"provenance_operator_model_storage_format,omitempty"`
}

type operatorListOutput struct {
	Operators []operatorListEntry `json:"operators"`
}

func Cmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "operator",
		Aliases: []string{"operators"},
		Short:   "Manage Operator instances",
		Long:    `Manage and view ztd Operator instances connected to the Gateway.`,
	}

	cmd.AddCommand(
		operatorListCmd(),
		operatorShowCmd(),
		operatorBindCmd(),
		operatorLinkKeyCmd(),
		operatorRunCmd(),
		operatorStopCmd(),
		shared.DeclareNoCLIRenewal(operatorResetIdentityCmd()),
		operatorTerminateCmd(),
		shared.DeclareNoCLIRenewal(operatorStartCmd()),
		shared.DeclareNoCLIRenewal(operatorJoinCmd()),
		shared.DeclareNoCLIRenewal(operatorRecoverCmd()),
		shared.DeclareNoCLIRenewal(operatorCpCmd()),
		shared.DeclareNoCLIRenewal(operatorScpCmd()),
		operatorDeployCmd(),
		shared.DeclareNoCLIRenewal(operatorDeploymentStateCmd()),
		shared.DeclareNoCLIRenewal(operatorGatewayPreflightCmd()),
		shared.DeclareNoCLIRenewal(operatorStreamCmd()),
		shared.DeclareNoCLIRenewal(operatorDeployHostCmd()),
	)

	return cmd
}

func operatorLinkKeyCmd() *cobra.Command {
	return authcmd.LinkKeyCmd()
}

func operatorLinkKeyCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	clientFactory authcmd.APIClientFactory,
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) *cobra.Command {
	return authcmd.LinkKeyCmdWithConfig(configLoader, clientFactory, fileSvcFactory)
}

func operatorListCmd() *cobra.Command {
	return operatorListCmdWithConfig(shared.LoadConfig, authcmd.DefaultAPIClientFactory, shared.NewFileSvc)
}

func operatorListCmdWithConfig(configLoader func(string) (*config.Config, error), clientFactory authcmd.APIClientFactory, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List all Operator instances",
		Long:  `List all Operator instances currently connected to the Gateway.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := configLoader("")
			if err != nil {
				return err
			}

			fileSvc, err := fileSvcFactory("", slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}

			creds, err := auth.LoadCredentials(fileSvc, cfg)
			if err != nil || creds == nil {
				return fmt.Errorf("%w\nEnroll first with:\n./ztd auth enroll user", constants.ErrNotAuthenticated)
			}

			client, err := clientFactory(fileSvc, cfg)
			if err != nil {
				return err
			}

			resp, err := client.Get(constants.APIPaths.Operators + "?user_id=" + creds.UserID)
			if err != nil {
				return err
			}

			var slotResp models.OperatorSlotResponse
			if err := json.Unmarshal(resp, &slotResp); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrInvalidJSONResponse, err)
			}

			operators := slotResp.Operators
			if len(operators) == 0 {
				if output.JSONEnabled(cmd) {
					return output.WriteJSON(cmd.OutOrStdout(), operatorListOutput{Operators: []operatorListEntry{}})
				}
				cmd.Println("No operators found")
				return nil
			}

			if output.JSONEnabled(cmd) {
				entries := make([]operatorListEntry, 0, len(operators))
				for _, op := range operators {
					entry := operatorListEntry{
						OperatorID:           op.Id,
						OperatorSessionID:    op.OperatorSessionId,
						OperatorType:         constants.OperatorType(op.OperatorType),
						OperatorCapabilities: operatorcapability.GetOperatorCapabilities(op),
						Status:               constants.OperatorStatus(op.Status),
						Component:            constants.ComponentName(op.Component),
						Hostname:             operatorHostnameValue(op),
						ExternalBindingID:    op.ExternalBindingId,
					}
					if op.LastHeartbeatAt != nil {
						heartbeatAt := op.LastHeartbeatAt.AsTime()
						entry.LastHeartbeatAt = &heartbeatAt
					}
					if op.RuntimeConfig != nil {
						entry.InferenceOllamaEndpoint = op.RuntimeConfig.InferenceOllamaEndpoint
						entry.InferenceLlamaCppEndpoint = op.RuntimeConfig.InferenceLlamacppEndpoint
						entry.InferenceLlamaCppModelRoot = op.RuntimeConfig.InferenceLlamacppModelRoot
						entry.InferenceLlamaCppManaged = op.RuntimeConfig.InferenceLlamacppManaged
						entry.InferenceEngine = op.RuntimeConfig.InferenceEngine
						entry.ProvenanceModelStorageRoot = op.RuntimeConfig.ProvenanceOperatorModelStorageRoot
						entry.ProvenanceModelStorageFormat = op.RuntimeConfig.ProvenanceOperatorModelStorageFormat
					}
					entries = append(entries, entry)
				}
				return output.WriteJSON(cmd.OutOrStdout(), operatorListOutput{Operators: entries})
			}

			cmd.Printf("Operators (%d total)\n", len(operators))
			cmd.Println(strings.Repeat("=", operatorTableWidth))
			printOperatorTable(cmd, operators)
			return nil
		},
	}
	return cmd
}

// resolveOperatorWorkingDir expands a leading ~ and makes a non-blank working
// directory absolute. cmd.exe, PowerShell, and GNU make on Windows pass ~ to
// native commands unexpanded, and the Gateway records the directory as the
// Operator's local_dir, so the CLI resolves it rather than the shell.
func resolveOperatorWorkingDir(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", nil
	}
	expanded, err := operatordeploy.ResolveHomePath(dir)
	if err != nil {
		return "", err
	}
	return filepath.Abs(expanded)
}

func operatorStartCmd() *cobra.Command {
	return operatorStartCmdWithConfig(shared.LoadConfig, shared.NewFileSvc)
}

func operatorStartCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) *cobra.Command {
	var trustBundle string
	var linkKey string
	var inviteToken string
	var workingDir string
	var deploymentID string
	var cloud bool
	var provider string
	var logLevel string
	var heartbeatInterval int
	var gatewayHTTPSPort int
	var capabilities constants.OperatorCapabilities
	var inferenceOllamaEndpoint string
	var inferenceLlamaCppEndpoint string
	var inferenceLlamaCppModelRoot string
	var inferenceLlamaCppManaged bool
	var inferenceEngine bool
	var inferenceEngineDecodeGuard bool
	var inferenceLlamaCppServerBin string
	var inferenceLlamaCppPort int
	var inferenceLlamaCppTuning coreconfig.LlamaCppTuning
	var inferenceKeepAlive string
	var inferenceAllowHostedDecision bool
	var inferenceDecisionModels []string
	var inferenceDecisionOnly bool
	var providerBoundaryObserverID string
	var provenanceOperatorID string
	var provenanceOperatorModelStorageRoot string
	var provenanceOperatorModelStorageFormat string
	var webEgressBudget int
	var webEgressReplayFile string
	var acceptUnrecoverable bool

	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start the ztd Operator in foreground",
		Long: `Start the ztd Operator in foreground. This connects to the Gateway and executes commands. This is the re-exec target for remote deployment and can also be run directly for debugging.

The first start that creates a master key prints a recovery key once and stores it only after you type it back. Lose that key and the OS key store, and this operator cannot be restored. A start without a terminal refuses to create the key unless --accept-unrecoverable is set. Install a saved key with 'operator recover'.`,
		// Anything after "--" is positional and would otherwise be silently
		// dropped, starting the Operator without the intended flags.
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateHeartbeatInterval(heartbeatInterval); err != nil {
				return err
			}
			if err := operatordeploy.ValidateGatewayPort("gateway-https-port", gatewayHTTPSPort); err != nil {
				return err
			}
			workingDir, err := resolveOperatorWorkingDir(workingDir)
			if err != nil {
				return fmt.Errorf("operator start: --working-dir: %w", err)
			}
			endpoint, _ := cmd.Flags().GetString("endpoint")
			if strings.TrimSpace(inviteToken) != "" {
				inv, invErr := certs.ParseOperatorInvite(inviteToken)
				if invErr != nil {
					return fmt.Errorf("operator start: --invite: %w", invErr)
				}
				if strings.TrimSpace(endpoint) == "" {
					endpoint = inv.Endpoint
				}
				if gatewayHTTPSPort == 0 && inv.Port > 0 {
					gatewayHTTPSPort = inv.Port
				}
				if strings.TrimSpace(linkKey) == "" {
					linkKey = inv.LinkKey
				}
				if len(capabilities) == 0 && len(inv.Capabilities) > 0 {
					capabilities = inv.Capabilities
				}
			}
			opts := serve.ServeOperatorOptions{
				OperatorCapabilities:         capabilities,
				LogLevel:                     logLevel,
				Endpoint:                     endpoint,
				HTTPSPort:                    gatewayHTTPSPort,
				TrustBundlePath:              trustBundle,
				DeviceLinkKey:                strings.TrimSpace(linkKey),
				WorkingDir:                   workingDir,
				DeploymentID:                 deploymentID,
				LaunchDir:                    workingDir,
				CloudMode:                    cloud,
				CloudProvider:                provider,
				HeartbeatInterval:            time.Duration(heartbeatInterval) * time.Second,
				InferenceOllamaEndpoint:      config.InferenceOllamaEndpoint(inferenceOllamaEndpoint, inferenceLlamaCppEndpoint, inferenceLlamaCppManaged || inferenceEngine),
				InferenceLlamaCppEndpoint:    inferenceLlamaCppEndpoint,
				InferenceLlamaCppModelRoot:   inferenceLlamaCppModelRoot,
				InferenceLlamaCppManaged:     inferenceLlamaCppManaged,
				InferenceEngine:              inferenceEngine,
				InferenceEngineDecodeGuard:   inferenceEngineDecodeGuard,
				InferenceLlamaCppServerBin:   inferenceLlamaCppServerBin,
				InferenceLlamaCppPort:        inferenceLlamaCppPort,
				InferenceLlamaCppTuning:      inferenceLlamaCppTuning,
				InferenceAllowHostedDecision: inferenceAllowHostedDecision,
				InferenceDecisionModels:      inferenceDecisionModels, InferenceDecisionOnly: inferenceDecisionOnly,
				InferenceKeepAlive:         inferenceKeepAlive,
				ProviderBoundaryObserverID: providerBoundaryObserverID,

				ProvenanceOperatorID:                 provenanceOperatorID,
				ProvenanceOperatorModelStorageRoot:   provenanceOperatorModelStorageRoot,
				ProvenanceOperatorModelStorageFormat: provenanceOperatorModelStorageFormat,
				WebEgressBudget:                      webEgressBudget,
				WebEgressReplayFile:                  webEgressReplayFile,
			}

			cfg, err := configLoader("")
			if err != nil {
				return fmt.Errorf("operator start: load config: %w", err)
			}
			fileSvc, err := fileSvcFactory(workingDir, slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			if cfg.Keyring == nil {
				if err := shared.PrepareSSHAgentKeystore(cmd, fileSvc, shared.SSHAgentUnlockOptions{
					Subject:         "operator vault",
					RecoveryCommand: "./ztd operator recover",
					ContinueMessage: "[ztd] Master key unlocked; continuing Operator startup.",
					AfterUnlockNote: fmt.Sprintf("Enter the SSH key's passphrase if asked. The key expires from the agent after %s; the running Operator keeps its unlocked key until it stops.", constants.KeyStoreSSHAgentKeyLifetime),
				}); err != nil {
					return err
				}
			}
			if err := shared.EnsureRecoveryKey(cmd.InOrStdin(), cmd.ErrOrStderr(), fileSvc, cfg.Keyring, keystore.RecoveryRoleOperator, acceptUnrecoverable); err != nil {
				return err
			}

			// Run operator (this blocks until shutdown)
			serve.RunOperator(opts, shared.VersionInfoFromCmd(cmd))
			return nil
		},
	}

	cmd.Flags().StringVar(&trustBundle, "trust-bundle", "", "Path to an explicit CA trust bundle (read-only; overrides the bundle delivered at enrollment)")
	cmd.Flags().StringVar(&linkKey, constants.Flag.LinkKey, "", "One-time Device Link Key minted on the Gateway for TLS 1.3 handshake pinning and enrollment without a prior CA bundle pull")
	cmd.Flags().StringVar(&inviteToken, "invite", "", "Compact Operator invite token (ztd_inv1_...) bundling Gateway endpoint, TLS-pinned link key, and capabilities")
	cmd.Flags().BoolVar(&acceptUnrecoverable, shared.FlagAcceptUnrecoverable, false, shared.AcceptUnrecoverableHelp)
	cmd.Flags().StringVar(&workingDir, "working-dir", "", "Working directory for command execution")
	cmd.Flags().StringVar(&deploymentID, "deployment-id", "", "Launch identifier for structured deployment progress")
	_ = cmd.Flags().MarkHidden("deployment-id")
	cmd.Flags().BoolVarP(&cloud, "cloud", "c", false, "Cloud operator mode")
	cmd.Flags().StringVar(&provider, "provider", "", "Cloud provider (aws, gcp, azure)")
	cmd.Flags().StringVarP(&logLevel, "log", "l", "info", "Log level: info, error, debug")
	cmd.Flags().IntVar(&heartbeatInterval, "heartbeat-interval", 30, "Heartbeat send interval in seconds (0-300; 0 selects 30; declared to the Gateway at session start, which marks the Operator stale after twice this interval, minimum 60 seconds)")
	cmd.Flags().IntVar(&gatewayHTTPSPort, "gateway-https-port", 0, "Gateway HTTPS/mTLS port to dial (default: platform default)")

	// Inference flags. Enable when the Operator runs as an Inference Operator using
	// built-in ZTD Engine (--inference-engine) or an external local provider
	// (llama-server or Ollama).
	cmd.Flags().Var(&capabilities, "capabilities", "Comma-separated operator capabilities: data,inference,provenance,observer,web (repeatable; default: data)")
	cmd.Flags().StringVar(&inferenceOllamaEndpoint, "inference-ollama-endpoint", "", "Optional external Ollama local provider endpoint (default when no ZTD Engine or llama.cpp flag is set: ZTD_OLLAMA_ENDPOINT, else http://127.0.0.1:11434)")
	cmd.Flags().StringVar(&inferenceLlamaCppEndpoint, "inference-llamacpp-endpoint", "", "Optional external llama-server router endpoint; selects the llamacpp local provider")
	cmd.Flags().StringVar(&inferenceLlamaCppModelRoot, "inference-llamacpp-model-root", "", "GGUF model directory as seen by this Operator; served GGUF files are hashed from it (required with --inference-engine, --inference-llamacpp-managed, or --inference-llamacpp-endpoint)")
	cmd.Flags().BoolVar(&inferenceLlamaCppManaged, "inference-llamacpp-managed", false, "Supervise a loopback llama-server router over --inference-llamacpp-model-root; selects the llamacpp local provider")
	cmd.Flags().BoolVar(&inferenceEngine, "inference-engine", false, "Run ZTD Engine (built-in in-process inference engine) over --inference-llamacpp-model-root; selects the ztd-engine provider with no external daemon")
	cmd.Flags().BoolVar(&inferenceEngineDecodeGuard, "inference-engine-decode-guard", false, "Enable opt-in taint-aware tool narrowing and decode-time secret-literal suppression inside ZTD Engine (requires --inference-engine)")
	cmd.Flags().StringVar(&inferenceLlamaCppServerBin, "inference-llamacpp-server-bin", "", "llama-server executable for --inference-llamacpp-managed (default: llama-server on PATH)")
	cmd.Flags().IntVar(&inferenceLlamaCppPort, "inference-llamacpp-port", 0, fmt.Sprintf("Loopback port of the managed llama-server router (default: %d with --inference-llamacpp-managed)", constants.InferenceLlamaCppManagedDefaultPort))
	config.RegisterLlamaCppTuningFlags(cmd.Flags(), &inferenceLlamaCppTuning)
	cmd.Flags().StringSliceVar(&inferenceDecisionModels, "decision-model", nil, "Decision models this Operator is provisioned to serve (repeat or comma-separate)")
	cmd.Flags().BoolVar(&inferenceDecisionOnly, "decision-only", false, "Reserve this Inference Operator for decisions and exclude it from campaign/chat routing")
	cmd.Flags().BoolVar(&inferenceAllowHostedDecision, "allow-hosted-decision", false, "Allow decision requests to use hosted Jev with the runtime vault credential")
	cmd.Flags().StringVar(&inferenceKeepAlive, "inference-keep-alive", "", fmt.Sprintf("Provider keep-alive duration (default: %s for infinite; llama.cpp accepts -1 or 0)", constants.InferenceDefaultKeepAlive))
	cmd.Flags().StringVar(&providerBoundaryObserverID, "provider-boundary-observer-id", "", "Stable observer identity pseudonym")
	cmd.Flags().StringVar(&provenanceOperatorID, "provenance-operator-id", "", "Stable provenance operator identity pseudonym")
	cmd.Flags().StringVar(&provenanceOperatorModelStorageRoot, "model-storage-root", "", "Root directory of the model weight store (for example ~/models for ZTD Engine / llama.cpp, or ~/.ollama/models for Ollama)")
	cmd.Flags().StringVar(&provenanceOperatorModelStorageFormat, "model-storage-format", "", "Model store layout under --model-storage-root: ollama (default) or llamacpp")
	cmd.Flags().IntVar(&webEgressBudget, "web-budget", constants.DefaultWebEgressBudget, "Maximum governed web_search/web_fetch calls per run/investigation on a web-capable Operator")
	cmd.Flags().StringVar(&webEgressReplayFile, "web-replay-file", "", "Path to a frozen web-replay.v1 JSON fixture for deterministic web_search/web_fetch evaluation without live network calls")

	return cmd
}

// validateHeartbeatInterval rejects heartbeat intervals the Gateway would
// refuse at session start. The Operator declares its interval and the Gateway
// derives the stale deadline from it, up to
// constants.OperatorHeartbeatMaxInterval. Zero selects the default.
func validateHeartbeatInterval(seconds int) error {
	interval := time.Duration(seconds) * time.Second
	if interval < 0 || interval > constants.OperatorHeartbeatMaxInterval {
		return fmt.Errorf("%w: %s is outside 0 (default) to %s",
			constants.ErrOperatorHeartbeatIntervalInvalid, interval, constants.OperatorHeartbeatMaxInterval)
	}
	return nil
}

func operatorCpCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cp <target>",
		Short: "Copy the operator binary to a target location",
		Long:  `Copy the ztd operator binary to a specified directory or file. If a directory is provided, the binary will be copied with its default name. If a filename is provided, the binary will be copied with that name.`,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := args[0]

			sourceBinary, err := os.Executable()
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrStatFailed, err)
			}

			if _, err := os.Stat(sourceBinary); os.IsNotExist(err) {
				return fmt.Errorf("%w: %s", constants.ErrPathNotFound, sourceBinary)
			}

			targetInfo, err := os.Stat(target)
			if err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("%w: %w", constants.ErrStatFailed, err)
			}

			var destPath string
			if err == nil && targetInfo.IsDir() {
				basename := filepath.Base(sourceBinary)
				destPath = filepath.Join(target, basename)
			} else {
				destPath = target
			}

			if err := CopyFile(sourceBinary, destPath); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrPathValidation, err)
			}

			cmd.Printf("Copied operator binary to %s\n", destPath)
			return nil
		},
	}
	return cmd
}

func operatorScpCmd() *cobra.Command {
	var port int
	var identityFile string
	var recursive bool
	var preserve bool
	var verbose bool
	var compression bool
	var prompt bool

	cmd := &cobra.Command{
		Use:   "scp <user@host:path>",
		Short: "Copy the operator binary to a remote host using scp",
		Long:  `Copy the ztd operator binary to a remote host using scp. Supports common scp flags. If the target path is a directory, the binary will be copied with its default name. Use --prompt to interactively configure scp options.`,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := args[0]

			sourceBinary, err := os.Executable()
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrStatFailed, err)
			}

			if _, err := os.Stat(sourceBinary); os.IsNotExist(err) {
				return fmt.Errorf("%w: %s", constants.ErrPathNotFound, sourceBinary)
			}

			if prompt {
				if err := promptForScpOptions(cmd, &port, &identityFile, &preserve, &verbose, &compression); err != nil {
					return err
				}
			}

			scpArgs := BuildScpArgs(port, identityFile, recursive, preserve, verbose, compression, sourceBinary, target)

			cmd.Printf("Copying operator binary to %s\n", target)
			if verbose {
				cmd.Printf("Command: scp %s\n", strings.Join(scpArgs, " "))
			}

			scpCmd := exec.Command("scp", scpArgs...)
			scpCmd.Stdout = cmd.OutOrStdout()
			scpCmd.Stderr = cmd.ErrOrStderr()
			scpCmd.Stdin = cmd.InOrStdin()

			if err := scpCmd.Run(); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrMCPRunShellCommandSSHDial, err)
			}

			cmd.Printf("Successfully copied operator binary to %s\n", target)
			return nil
		},
	}

	cmd.Flags().IntVarP(&port, "port", "P", 0, "Port to connect to on the remote host")
	cmd.Flags().StringVarP(&identityFile, "identity", "i", "", "Selects the file from which the identity (private key) for public key authentication is read")
	cmd.Flags().BoolVarP(&recursive, "recursive", "r", false, "Pass -r through to scp")
	cmd.Flags().BoolVar(&preserve, "preserve", false, "Preserves modification times, access times, and modes from the source file")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "Verbose mode")
	cmd.Flags().BoolVarP(&compression, "compression", "C", false, "Enable compression")
	cmd.Flags().BoolVar(&prompt, "prompt", false, "Prompt for scp options interactively")

	return cmd
}

func promptForScpOptions(cmd *cobra.Command, port *int, identityFile *string, preserve, verbose, compression *bool) error {
	reader := bufio.NewReader(cmd.InOrStdin())

	cmd.Println("\nSCP Configuration (press Enter to use default/skip):")

	if *port == 0 {
		cmd.Print("SSH Port [default: 22]: ")
		input, _ := reader.ReadString('\n')
		input = strings.TrimSpace(input)
		if input != "" {
			var p int
			if _, err := fmt.Sscanf(input, "%d", &p); err == nil {
				*port = p
			}
		}
	}

	if *identityFile == "" {
		cmd.Print("Identity file path (SSH private key) [default: none]: ")
		input, _ := reader.ReadString('\n')
		input = strings.TrimSpace(input)
		if input != "" {
			*identityFile = input
		}
	}

	cmd.Print("Preserve file attributes (times, modes) [y/N]: ")
	input, _ := reader.ReadString('\n')
	input = strings.TrimSpace(input)
	if input == "y" || input == "Y" {
		*preserve = true
	}

	cmd.Print("Enable compression [y/N]: ")
	input, _ = reader.ReadString('\n')
	input = strings.TrimSpace(input)
	if input == "y" || input == "Y" {
		*compression = true
	}

	cmd.Print("Verbose output [y/N]: ")
	input, _ = reader.ReadString('\n')
	input = strings.TrimSpace(input)
	if input == "y" || input == "Y" {
		*verbose = true
	}

	cmd.Println()
	return nil
}

func BuildScpArgs(port int, identityFile string, recursive, preserve, verbose, compression bool, source, target string) []string {
	args := []string{}

	if port != 0 {
		args = append(args, "-P", fmt.Sprintf("%d", port))
	}

	if identityFile != "" {
		args = append(args, "-i", identityFile)
	}

	if recursive {
		args = append(args, "-r")
	}

	if preserve {
		args = append(args, "-p")
	}

	if verbose {
		args = append(args, "-v")
	}

	if compression {
		args = append(args, "-C")
	}

	args = append(args, source, target)
	return args
}

func CopyFile(src, dst string) error {
	sourceFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer sourceFile.Close()

	destFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer destFile.Close()

	if _, err := io.Copy(destFile, sourceFile); err != nil {
		return err
	}

	sourceInfo, err := os.Stat(src)
	if err != nil {
		return err
	}

	return os.Chmod(dst, sourceInfo.Mode())
}

func operatorStreamCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "stream [host...] [flags]",
		Short: "Stream and execute the operator on remote hosts via SSH",
		Long:  `Stream the ztd operator binary via native Go crypto/ssh and execute it directly on remote hosts. Supports concurrent streaming, structured JSON output, and advanced SSH configuration. This is the canonical stream implementation (replaces the old exec.Command version).`,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Convert cobra args to the format expected by RunStream
			// RunStream expects args like ["host1", "host2", "--arch", "amd64", "--endpoint", "..."]
			stream.RunStream(args)
			return nil
		},
	}

	// Flags that match the native stream implementation
	cmd.Flags().String("arch", "amd64", "Target architecture: amd64, arm64, 386")
	cmd.Flags().String("hosts", "", "File of hosts (one per line) or - for stdin")
	cmd.Flags().Int("concurrency", 50, "Max parallel SSH sessions")
	cmd.Flags().Int("timeout", 60, "Per-host dial+inject timeout in seconds")
	cmd.Flags().StringP("endpoint", "e", "", "Platform endpoint: if set, starts Operator on each remote host")
	cmd.Flags().Int("gateway-https-port", constants.Ports.OperatorHttps, "Gateway HTTPS/mTLS port to forward")
	cmd.Flags().String(constants.Flag.LinkKey, "", "One-time Device Link Key (for single-host stream; multi-host streams mint per-host keys automatically)")
	cmd.Flags().String("ssh-config", "", "Path to SSH config file (default: ~/.ssh/config)")
	cmd.Flags().String("known-hosts", "", "Path to SSH known_hosts file (default: ~/.ssh/known_hosts)")
	cmd.Flags().String("binary-dir", "", "Directory containing arch-specific Operator builds")
	cmd.Flags().String("ssh-identity-file", "", "SSH identity file path")
	cmd.Flags().String("ssh-user", "", "SSH username")
	cmd.Flags().String("ssh-passphrase", "", "Passphrase for encrypted SSH private keys")
	cmd.Flags().Bool("preflight", false, "Enable pre-flight SSH connectivity check before binary transfer")

	return cmd
}

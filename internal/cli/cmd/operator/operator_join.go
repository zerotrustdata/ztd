// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package operatorcmd

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	coreconfig "github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/operatordeploy"
)

func operatorJoinCmd() *cobra.Command {
	return operatorJoinCmdWithConfig(shared.LoadConfig, shared.NewFileSvc, serve.RunOperator)
}

func operatorJoinCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
	runner func(serve.ServeOperatorOptions, serve.VersionInfo),
) *cobra.Command {
	var (
		modelsDir           string
		ollamaEndpoint      string
		workingDir          string
		logLevel            string
		heartbeatInterval   int
		gpuLayers           string
		ctxSize             int
		acceptUnrecoverable bool
	)

	cmd := &cobra.Command{
		Use:   "join <invite-token>",
		Short: "Join a Gateway as an Operator using a compact one-time invite token",
		Long: `Join a ztd Gateway with a single compact invite token (ztd_inv1_...).

The invite token embeds the Gateway endpoint, Root CA SHA-256 TLS pin, one-time
Device Link Key, and requested capabilities (default: inference). Point --models
at a local GGUF directory to serve models natively through built-in ZTD Engine,
or pass --ollama to connect an existing Ollama daemon.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			inv, err := certs.ParseOperatorInvite(args[0])
			if err != nil {
				return fmt.Errorf("operator join: %w", err)
			}
			if err := validateHeartbeatInterval(heartbeatInterval); err != nil {
				return err
			}
			if err := operatordeploy.ValidateGatewayPort("port", inv.Port); err != nil {
				return err
			}
			resolvedDir, err := resolveOperatorWorkingDir(workingDir)
			if err != nil {
				return fmt.Errorf("operator join: --working-dir: %w", err)
			}
			resolvedModels, err := resolveOperatorWorkingDir(modelsDir)
			if err != nil {
				return fmt.Errorf("operator join: --models: %w", err)
			}

			caps := inv.Capabilities
			if len(caps) == 0 {
				caps = constants.OperatorCapabilities{constants.OperatorCapabilityInference}
			}

			useEngine := resolvedModels != ""
			var tuning coreconfig.LlamaCppTuning
			if useEngine {
				tuning.GPULayers = strings.TrimSpace(gpuLayers)
				tuning.CtxSize = ctxSize
			}

			opts := serve.ServeOperatorOptions{
				OperatorCapabilities:       caps,
				LogLevel:                   logLevel,
				Endpoint:                   inv.Endpoint,
				HTTPSPort:                  inv.Port,
				DeviceLinkKey:              inv.LinkKey,
				WorkingDir:                 resolvedDir,
				LaunchDir:                  resolvedDir,
				HeartbeatInterval:          time.Duration(heartbeatInterval) * time.Second,
				InferenceOllamaEndpoint:    config.InferenceOllamaEndpoint(ollamaEndpoint, "", useEngine),
				InferenceLlamaCppModelRoot: resolvedModels,
				InferenceEngine:            useEngine,
				InferenceLlamaCppTuning:    tuning,
			}
			if useEngine {
				opts.ProvenanceOperatorModelStorageRoot = resolvedModels
				opts.ProvenanceOperatorModelStorageFormat = "llamacpp"
			}

			cfg, err := configLoader("")
			if err != nil {
				return fmt.Errorf("operator join: load config: %w", err)
			}
			fileSvc, err := fileSvcFactory(resolvedDir, slog.Default())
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

			runner(opts, shared.VersionInfoFromCmd(cmd))
			return nil
		},
	}

	cmd.Flags().StringVar(&modelsDir, "models", "", "Directory of local GGUF models to serve with built-in ZTD Engine")
	cmd.Flags().StringVar(&ollamaEndpoint, "ollama", "", "Optional Ollama endpoint (used when --models is not set)")
	cmd.Flags().StringVar(&gpuLayers, "gpu-layers", "all", "GPU layer offload for ZTD Engine (--models): all, auto, 0, or integer count")
	cmd.Flags().IntVar(&ctxSize, "ctx-size", 32768, "Context size for ZTD Engine (--models)")
	cmd.Flags().StringVar(&workingDir, "working-dir", "", "Working directory for Operator runtime state")
	cmd.Flags().StringVarP(&logLevel, "log", "l", "info", "Log level: info, error, debug")
	cmd.Flags().IntVar(&heartbeatInterval, "heartbeat-interval", 30, "Heartbeat send interval in seconds (0-300)")
	cmd.Flags().BoolVar(&acceptUnrecoverable, shared.FlagAcceptUnrecoverable, false, shared.AcceptUnrecoverableHelp)
	return cmd
}

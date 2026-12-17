// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package serve

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/netutil"
	"github.com/zerotrustdata/ztd/internal/services/auth"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keyring"
	"github.com/zerotrustdata/ztd/internal/services/logging"
	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
	"github.com/zerotrustdata/ztd/internal/services/operatordeploy"
)

// ServeOperatorOptions holds the configuration for running the operator in standalone mode.
type ServeOperatorOptions struct {
	OperatorCapabilities constants.OperatorCapabilities
	ExecutionProfile     constants.OperatorExecutionProfile
	LogLevel             string
	Endpoint             string
	// HTTPSPort overrides the Gateway HTTPS/mTLS port the Operator dials; zero
	// selects the platform default.
	HTTPSPort         int
	DeviceLinkKey     string
	TrustBundlePath   string
	// TrustBundlePEM supplies an explicit Gateway CA PEM bundle in memory
	// (used by embedded/mobile runtimes). Mutually exclusive with TrustBundlePath.
	TrustBundlePEM    []byte
	WorkingDir        string
	// RuntimeBaseDir optionally separates the parent of .ztd/ from WorkingDir
	// (used by mobile runtimes to keep .ztd/ outside user workspace files).
	RuntimeBaseDir    string
	DeviceID          string
	Hostname          string
	DeploymentID      string
	LaunchDir         string
	CloudMode         bool
	CloudProvider     string
	HeartbeatInterval time.Duration
	// Keyring holds the master key. Nil selects the OS key store; in-process
	// test Operators inject an isolated in-memory keyring.
	Keyring keyring.Keyring

	// Inference (ztdllama) settings for an Operator with the inference
	// capability calling the configured Ollama or llama.cpp provider.
	InferenceOllamaEndpoint      string
	InferenceLlamaCppEndpoint    string
	InferenceLlamaCppModelRoot   string
	InferenceLlamaCppManaged     bool
	InferenceLlamaCppServerBin   string
	InferenceLlamaCppPort        int
	InferenceLlamaCppTuning      config.LlamaCppTuning
	InferenceKeepAlive           string
	InferenceAllowHostedDecision bool
	InferenceDecisionModels      []string
	InferenceDecisionOnly        bool

	ProviderBoundaryObserverID string

	ProvenanceOperatorID                 string
	ProvenanceOperatorModelStorageRoot   string
	ProvenanceOperatorModelStorageFormat string

	WebEgressBudget     int
	WebEgressReplayFile string

	// OperatorDeployLocalTargets stages named OPERATOR_DEPLOY hosts on this
	// machine without SSH. Only test fixtures set it.
	OperatorDeployLocalTargets operatordeploy.LocalTargets
}

// resolveOperatorGateway splits the --endpoint value (host or host:port,
// default constants.DefaultEndpoint) into the Gateway host to dial and the
// HTTPS port. An endpoint port is the HTTPS port and must agree with a non-zero
// --gateway-https-port. The Operator derives its own wss URLs from the host,
// so a URL scheme is rejected.
func resolveOperatorGateway(endpoint string, httpsPort int) (string, int, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return constants.DefaultEndpoint, httpsPort, nil
	}
	if strings.Contains(endpoint, "://") {
		return "", 0, fmt.Errorf("%w: %q", constants.ErrGatewayEndpointInvalid, endpoint)
	}
	host, port, err := netutil.SplitEndpoint(endpoint)
	if err != nil {
		return "", 0, err
	}
	if port == 0 {
		return host, httpsPort, nil
	}
	if httpsPort != 0 && httpsPort != port {
		return "", 0, fmt.Errorf("%w: endpoint port %d conflicts with --gateway-https-port %d", constants.ErrGatewayEndpointInvalid, port, httpsPort)
	}
	return host, port, nil
}

// resolveWorkingDir returns workingDir if set, otherwise falls back to launchDir.
func resolveWorkingDir(workingDir, launchDir string) string {
	if workingDir != "" {
		return workingDir
	}
	return launchDir
}

// classifyConfigLoadError inspects a config.Load error and returns the
// appropriate exit code and an actionable user-facing message. All
// config.Load errors return ExitConfigError with no actionable message.
// The operator no longer requires config posture to start (it reads
// posture per-envelope from GovernanceEnvelope.Posture at L4 verification
// time), so the former posture-required enrollment-pending path is gone.
func classifyConfigLoadError(err error) (exitCode int, actionable string) {
	return constants.ExitConfigError, ""
}

// resolveRuntimeBaseDir returns opts.RuntimeBaseDir when set, otherwise
// falls back to effectiveWorkDir so .ztd/ lives under the working directory.
func resolveRuntimeBaseDir(runtimeBaseDir, effectiveWorkDir string) string {
	if trimmed := strings.TrimSpace(runtimeBaseDir); trimmed != "" {
		return trimmed
	}
	return effectiveWorkDir
}

// buildOperatorLoadOptions creates config.LoadOptions from ServeOperatorOptions and
// resolved runtime parameters.
func buildOperatorLoadOptions(opts ServeOperatorOptions, operatorEndpoint, effectiveWorkDir string) config.LoadOptions {
	return config.LoadOptions{
		OperatorCapabilities: opts.OperatorCapabilities,
		ExecutionProfile:     opts.ExecutionProfile,
		OperatorEndpoint:     operatorEndpoint,
		HTTPSPort:            opts.HTTPSPort,
		TrustBundlePath:      opts.TrustBundlePath,
		CloudMode:            opts.CloudMode,
		CloudProvider:        opts.CloudProvider,
		LogLevel:             opts.LogLevel,
		WorkDir:              effectiveWorkDir,
		RuntimeBaseDir:       resolveRuntimeBaseDir(opts.RuntimeBaseDir, effectiveWorkDir),
		Hostname:             opts.Hostname,
		PKIDir:               "",
		SecretsDir:           "",
		HeartbeatInterval:    opts.HeartbeatInterval,
		Keyring:              opts.Keyring,
		Shell:                os.Getenv(string(constants.EnvVar.Shell)),
		Lang:                 os.Getenv(string(constants.EnvVar.Lang)),
		Term:                 os.Getenv(string(constants.EnvVar.Term)),
		TZ:                   os.Getenv(string(constants.EnvVar.TZ)),

		InferenceOllamaEndpoint:      opts.InferenceOllamaEndpoint,
		InferenceLlamaCppEndpoint:    opts.InferenceLlamaCppEndpoint,
		InferenceLlamaCppModelRoot:   opts.InferenceLlamaCppModelRoot,
		InferenceLlamaCppManaged:     opts.InferenceLlamaCppManaged,
		InferenceLlamaCppServerBin:   opts.InferenceLlamaCppServerBin,
		InferenceLlamaCppPort:        opts.InferenceLlamaCppPort,
		InferenceLlamaCppTuning:      opts.InferenceLlamaCppTuning,
		InferenceKeepAlive:           opts.InferenceKeepAlive,
		InferenceAllowHostedDecision: opts.InferenceAllowHostedDecision,
		InferenceDecisionModels:      opts.InferenceDecisionModels, InferenceDecisionOnly: opts.InferenceDecisionOnly,

		ProviderBoundaryObserverID: opts.ProviderBoundaryObserverID,
		WebEgressBudget:            opts.WebEgressBudget,
		WebEgressReplayFile:        opts.WebEgressReplayFile,

		ProvenanceOperatorID:                 opts.ProvenanceOperatorID,
		ProvenanceOperatorModelStorageRoot:   opts.ProvenanceOperatorModelStorageRoot,
		ProvenanceOperatorModelStorageFormat: opts.ProvenanceOperatorModelStorageFormat,
	}
}

func newOperatorRuntimeFileService(opts ServeOperatorOptions, logger *slog.Logger) (fs.RuntimeFileService, string, error) {
	effectiveWorkDir := resolveWorkingDir(opts.WorkingDir, opts.LaunchDir)
	effectiveRuntimeBaseDir := resolveRuntimeBaseDir(opts.RuntimeBaseDir, effectiveWorkDir)
	fileSvc, err := fs.NewRuntimeFileService(effectiveRuntimeBaseDir, logger)
	return fileSvc, effectiveWorkDir, err
}

// RunOperator runs the operator in standalone mode with the given options.
func RunOperator(opts ServeOperatorOptions, vi VersionInfo) {
	logger, err := logging.NewStdoutLogger(opts.LogLevel)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid log level '%s': %v\n", opts.LogLevel, err)
		os.Exit(constants.ExitConfigError)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rt, err := StartOperator(ctx, opts, vi, OperatorRuntimeDeps{
		Logger:         logger,
		ClientIdentity: certs.NewClientIdentity(tls.Certificate{}),
	})
	if err != nil {
		os.Exit(operatorExitCode(err))
	}

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-rt.Failed():
		logger.Error("Service failed, shutting down", string(constants.ConnectionStateError), err)
	case sig := <-sigChan:
		logger.Info("Received signal, shutting down", "signal", sig.String())
	case <-rt.Done():
		logger.Info("Operator service requested shutdown")
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), time.Duration(constants.ShutdownTimeout)*time.Second)
	if err := rt.Stop(shutdownCtx); err != nil {
		logger.Error("Graceful shutdown failed", string(constants.ConnectionStateError), err)
	}
	shutdownCancel()

	os.Exit(constants.ExitSuccess)
}

func operatorCapabilities(opts ServeOperatorOptions) constants.OperatorCapabilities {
	return operatorcapability.ResolveOperatorCapabilities(&operatorv1.OperatorRuntimeConfig{Capabilities: models.OperatorCapabilitiesToProto(opts.OperatorCapabilities)})
}

// operatorFingerprintOptions identifies the Operator by where it runs. Capabilities
// are deliberately absent so a capability change re-enrolls the same Operator.
func operatorFingerprintOptions(localDir, account string) auth.FingerprintOptions {
	return auth.FingerprintOptions{
		LocalDir: localDir,
		Account:  account,
		Port:     constants.Ports.OperatorHttps,
	}
}

// Include the canonical runtime directory so same-host workers with the same capabilities enroll independently.
func operatorInstanceID(hostname string, capabilities constants.OperatorCapabilities, dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	if absolute, err := filepath.Abs(dir); err == nil {
		dir = absolute
	}
	digest := sha256.Sum256([]byte(dir))
	capabilityNames := strings.ReplaceAll(capabilities.String(), ",", "_")
	hostnameLimit := constants.PlatformEnrollmentMaxInstanceIDBytes - len("operator--") - len(capabilityNames) - 1 - 32
	if hostnameLimit > 64 {
		hostnameLimit = 64
	}
	return fmt.Sprintf("operator-%.*s-%s-%x", hostnameLimit, hostname, capabilityNames, digest[:16])
}

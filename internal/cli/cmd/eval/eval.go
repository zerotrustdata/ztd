// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/buildinfo"
	"github.com/zerotrustdata/ztd/internal/cli/auth"
	version "github.com/zerotrustdata/ztd/internal/cli/cmd/version"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	harnessclient "github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
	harnessconfig "github.com/zerotrustdata/ztd/internal/tools/agent_harness/config"
	"github.com/zerotrustdata/ztd/internal/uuid"
	compliancev1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/compliance/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

type nativeEvalClientFactory func(harnessconfig.Config) (*harnessclient.Client, error)
type nativeEvalAuthLoader func(fs.RuntimeFileService, *config.Config) (*auth.ClientAuthContext, error)

type nativeEvalDeps struct {
	configLoader               func(string) (*config.Config, error)
	fileSvcFactory             func(string, *slog.Logger) (fs.RuntimeFileService, error)
	createRuntimeTree          func(context.Context, fs.RuntimeFileService) error
	clientFactory              nativeEvalClientFactory
	authLoader                 nativeEvalAuthLoader
	bindClientFactory          func(*config.Config) evalBindClient
	campaignPublicationFactory campaignVerificationPublicationFactory
	agentExecutorFactory       campaignAgentExecutorFactory
	appCertLoader              evalAppCertLoader
	appEnroller                evalAppEnroller
	modelMaintenance           func(*cobra.Command, nativeEvalDeps) (governedModelMaintenanceEnv, error)
	runControl                 runControlDeps
	conformance                conformanceDeps
	now                        func() time.Time
	newID                      func() (string, error)
}

// evalAppCertLoader loads and verifies the managed ztd-eval TLS certificate.
type evalAppCertLoader func(fs.RuntimeFileService, *config.Config) (*tls.Certificate, error)

// evalAppEnroller enrolls the ztd-eval application identity, writing progress
// to out.
type evalAppEnroller func(ctx context.Context, out io.Writer, fileSvc fs.RuntimeFileService, cfg *config.Config) error

// adaptNewID adapts a fallible ID generator to the evaluation framework's
// infallible func(string) string seams
// (NewCampaignController and friends), which predate error-aware ID
// generation and cannot propagate errors. An OS random-source failure
// (practically impossible) yields a visibly-invalid ID rather than a
// silent empty string or a panic (INV-CODE-06).
func adaptNewID(newID func() (string, error)) func(string) string {
	return func(prefix string) string {
		id, err := newID()
		if err != nil {
			return prefix + "-uuid-generation-failed"
		}
		return prefix + "-" + id
	}
}

// gatewayDeps projects the shared dependencies onto the operator-facing helpers.
func (d nativeEvalDeps) gatewayDeps() gatewayEvalDeps {
	return gatewayEvalDeps{
		configLoader:      d.configLoader,
		fileSvcFactory:    d.fileSvcFactory,
		authLoader:        d.authLoader,
		clientFactory:     d.clientFactory,
		bindClientFactory: d.bindClientFactory,
		now:               d.now,
		newID:             d.newID,
	}
}

func Cmd() *cobra.Command {
	return evalCmdWithConfig(nativeEvalDeps{
		configLoader:      config.Load,
		fileSvcFactory:    heldRuntimeFiles(shared.NewEvidenceFileSvc),
		createRuntimeTree: func(ctx context.Context, fileSvc fs.RuntimeFileService) error { return fileSvc.CreateRuntimeTree(ctx) },
		clientFactory:     harnessclient.New,
		authLoader:        auth.LoadClientAuthContext,
		bindClientFactory: defaultEvalBindClient,
		campaignPublicationFactory: func(cmd *cobra.Command, fileSvc fs.RuntimeFileService, cfg *config.Config) (campaignVerificationPublication, error) {
			return NewCampaignPublicationCoordinator(cmd, fileSvc, cfg)
		},
		agentExecutorFactory: newProductionCampaignAgentExecutor,
		appCertLoader:        heldEvalAppIdentity(resolveInferenceProbeAppCredentials),
		appEnroller:          enrollEvalAppIdentity,
		runControl:           defaultRunControlDeps(),
		conformance:          defaultConformanceDeps(),
		now:                  time.Now,
		newID:                uuid.NewString,
	})
}

// heldRuntimeFiles returns factory's file service for each runtime root once
// per eval process. Its evidence vault is unlocked from the master key store
// on first use and held in memory until the process exits, the way a running
// Gateway holds its vault, so a rollout that starts a run every few minutes
// for hours does not need the master key store again after it opened the
// vault (an ssh-agent key loaded with a lifetime can expire mid-rollout). A
// failed open is not held: the next read asks the key store again.
func heldRuntimeFiles(factory func(string, *slog.Logger) (fs.RuntimeFileService, error)) func(string, *slog.Logger) (fs.RuntimeFileService, error) {
	var mu sync.Mutex
	held := make(map[string]fs.RuntimeFileService)
	return func(baseDir string, logger *slog.Logger) (fs.RuntimeFileService, error) {
		root, err := filepath.Abs(baseDir)
		if err != nil {
			return nil, fmt.Errorf("evaluation: resolve runtime root %q: %w", baseDir, err)
		}
		mu.Lock()
		defer mu.Unlock()
		if files, ok := held[root]; ok {
			return files, nil
		}
		files, err := factory(baseDir, logger)
		if err != nil {
			return nil, err
		}
		held[root] = files
		return files, nil
	}
}

type heldAppCertificate struct {
	certPEM        []byte
	trustBundlePEM []byte
	cert           *tls.Certificate
}

// heldEvalAppIdentity caches the unlocked ztd-eval application certificate in
// process memory per certificate path, mirroring heldRuntimeFiles and
// auth.NewCLICertificateSource. A long-running eval process (such as a rollout
// that starts runs over many hours) unseals apps/ztd-eval.key once from the
// isolated client-identity keystore and keeps using it even if an ssh-agent key
// expires mid-rollout. Changing the certificate or trust bundle on disk, or
// reaching certificate expiry, drops the cached entry and loads again. A failed
// load is never held.
func heldEvalAppIdentity(loader evalAppCertLoader) evalAppCertLoader {
	var mu sync.Mutex
	held := make(map[string]heldAppCertificate)
	return func(fileSvc fs.RuntimeFileService, cfg *config.Config) (*tls.Certificate, error) {
		if fileSvc == nil || cfg == nil {
			return loader(fileSvc, cfg)
		}
		certPath := cfg.AppCertFile(constants.EvaluationAppName)
		certRel, err := fileSvc.RelFromAbs(certPath)
		if err != nil {
			certRel = certPath
		}
		certPEM, certErr := fileSvc.ReadFile(context.Background(), certRel)
		trustBundlePEM, _ := auth.ReadTrustBundle(fileSvc, cfg)

		if certErr == nil {
			mu.Lock()
			entry, ok := held[certPath]
			if ok &&
				entry.cert != nil &&
				entry.cert.Leaf != nil &&
				time.Now().Before(entry.cert.Leaf.NotAfter) &&
				bytes.Equal(entry.certPEM, certPEM) &&
				bytes.Equal(entry.trustBundlePEM, trustBundlePEM) {
				mu.Unlock()
				return entry.cert, nil
			}
			delete(held, certPath)
			mu.Unlock()
		}

		cert, err := loader(fileSvc, cfg)
		if err != nil {
			return nil, err
		}
		if certErr == nil && cert != nil && cert.Leaf != nil {
			mu.Lock()
			held[certPath] = heldAppCertificate{
				certPEM:        bytes.Clone(certPEM),
				trustBundlePEM: bytes.Clone(trustBundlePEM),
				cert:           cert,
			}
			mu.Unlock()
		}
		return cert, nil
	}
}

func evalCmdWithConfig(deps nativeEvalDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "eval",
		Short: "Run and verify ztd evaluation programs",
		Long:  `Platform evaluation programs and their supporting workflows.`,
	}
	cmd.PersistentFlags().String("project-root", "", "Override the repository root (defaults to cwd)")
	cmd.AddCommand(
		jsonLeaf(quickstartEvalCmd(deps)),
		modelsEvalCmd(deps),
		campaignsEvalCmd(deps),
		runsEvalCmd(deps),
		missionsEvalCmd(deps),
		shared.DeclareNoCLIRenewal(suitesEvalCmd(deps)),
		rolloutEvalCmd(deps),
		jobsEvalCmd(deps),
		shared.DeclareNoCLIRenewal(formationsEvalCmd(deps)),
		gatesEvalCmd(deps),
		conformanceEvalCmd(deps),
		paretoEvalCmd(deps),
		jsonLeaf(backupEvalCmd(deps)),
		jsonLeaf(restoreEvalCmd(deps)),
		jsonLeaf(exportEvalCmd(deps)),
		jsonLeaf(importEvalCmd(deps)),
		jsonLeaf(shared.DeclareNoCLIRenewal(compactEvalCmd(deps))),
		jsonLeaf(shared.DeclareNoCLIRenewal(queryEvalCmd(deps))),
	)
	return cmd
}

func formationsEvalCmd(deps nativeEvalDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "formations",
		Short: "Heterogeneous model sets",
	}
	cmd.AddCommand(
		formationsListEvalCmd(),
		formationsShowEvalCmd(),
		formationsCreateEvalCmd(deps),
		formationsRemoveEvalCmd(),
	)
	return cmd
}

func gatesEvalCmd(deps nativeEvalDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "gates",
		Short: "Pre-campaign acceptance gates",
	}
	cmd.AddCommand(
		jsonLeaf(gatesInferenceEvalCmd(deps)),
		jsonLeaf(gatesProbeEvalCmd(deps)),
	)
	return cmd
}

func nativeEvalEnvironment(cmd *cobra.Command, deps nativeEvalDeps) (*config.Config, fs.RuntimeFileService, error) {
	projectRoot, err := cmd.Flags().GetString("project-root")
	if err != nil {
		return nil, nil, fmt.Errorf("evaluation: read project root: %w", err)
	}
	cfg, err := deps.configLoader(projectRoot)
	if err != nil {
		return nil, nil, fmt.Errorf("evaluation: load config: %w", err)
	}
	fileSvc, err := deps.fileSvcFactory(cfg.ProjectRoot, slog.Default())
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
	}
	if err := deps.createRuntimeTree(cmd.Context(), fileSvc); err != nil {
		return nil, nil, fmt.Errorf("evaluation: create runtime tree: %w", err)
	}
	return cfg, fileSvc, nil
}

func nativeEvalClientConfig(cfg *config.Config, authContext *auth.ClientAuthContext) harnessconfig.Config {
	credentials := harnessconfig.Auth{ClientCert: authContext.ClientCert, ClientKey: authContext.ClientKey, GetClientCertificate: authContext.GetClientCertificate, CABundle: cfg.ResolvedTrustBundlePath()}
	return harnessconfig.Config{MTLSBaseURL: cfg.OperatorPublicURL(), PublicBaseURL: cfg.OperatorPublicURL(), Auth: credentials, CLIAuth: credentials, UseCLIConfig: true, UserID: authContext.UserID, CLISessionID: authContext.CLISessionID, OperatorSessionID: authContext.OperatorSessionID}
}

func nativeEvalDeployment(cfg *config.Config, authContext *auth.ClientAuthContext, runID, target string) *evalv1.EvaluationDeploymentIdentity {
	return &evalv1.EvaluationDeploymentIdentity{
		DeploymentId:        runID,
		TopologyRef:         &compliancev1.VersionedReference{Id: evaluation.TopologyID, Version: evaluation.TopologyVersion},
		ControlledTarget:    target,
		IndependentObserver: constants.EvaluationRuntimeTargetObserverID,
		RuntimeBoundaries: []*evalv1.EvaluationRuntimeBoundary{
			{Component: evalv1.EvaluationRuntimeComponent_EVALUATION_RUNTIME_COMPONENT_EVALUATOR, ProcessIdentity: "host-side ztd eval process", RuntimeNamespace: "host workspace", Endpoint: cfg.OperatorPublicURL(), AuthenticatedIdentity: authContext.UserID},
			{Component: evalv1.EvaluationRuntimeComponent_EVALUATION_RUNTIME_COMPONENT_GATEWAY, ProcessIdentity: "ztd gateway (host process)", RuntimeNamespace: "host runtime root", PersistentStore: "Gateway runtime root", Endpoint: cfg.OperatorPublicURL(), AuthenticatedIdentity: authContext.CLISessionID},
			{Component: evalv1.EvaluationRuntimeComponent_EVALUATION_RUNTIME_COMPONENT_OPERATOR, ProcessIdentity: "ztd data operator (host process)", RuntimeNamespace: "host runtime root", MountedFilesystems: []string{"Operator runtime root", "controlled target directory"}, PersistentStore: "Operator runtime root"},
			{Component: evalv1.EvaluationRuntimeComponent_EVALUATION_RUNTIME_COMPONENT_CONTROLLED_TARGET, ProcessIdentity: target, RuntimeNamespace: "host runtime root", MountedFilesystems: []string{"controlled target directory"}},
		},
	}
}

// platformIdentity returns the build identity the root command attached, the
// release a campaign freezes and a run must execute under.
func platformIdentity(cmd *cobra.Command) evaluation.PlatformIdentity {
	vi := shared.VersionInfoFromCmd(cmd)
	identity := evaluation.PlatformIdentity{Release: vi.Version}
	if rev := version.EffectiveSourceRevision(vi, buildinfo.ReadVCSStamp()); !version.IsUnstampedMetadata(rev) {
		identity.SourceRevision = rev
	}
	return identity
}

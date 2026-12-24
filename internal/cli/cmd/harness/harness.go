// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Package harness implements the `ztd harness` CLI group for universal BYOA
// agent manifests, OpenAI/Anthropic governed proxy serving, and external agent
// harness workflows.
package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/pareto"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	svcharness "github.com/zerotrustdata/ztd/internal/services/harness"
)

const maxManifestFileBytes = 1 * 1024 * 1024

type harnessDeps struct {
	configLoader         func(string) (*config.Config, error)
	fileSvcFactory       func(string, *slog.Logger) (fs.RuntimeFileService, error)
	mtlsClientFactory    func(fs.RuntimeFileService, *config.Config, time.Duration) (*http.Client, error)
	appMTLSClientFactory func(context.Context, fs.RuntimeFileService, *config.Config, string, time.Duration) (*http.Client, error)
}

type manifestValidationResult struct {
	Valid         bool                             `json:"valid"`
	ID            string                           `json:"id"`
	Adapter       svcharness.AdapterKind           `json:"adapter"`
	DigestSHA256  string                           `json:"digest_sha256"`
	Sandbox       svcharness.ManifestSandboxConfig `json:"sandbox"`
	WorkflowNodes int                              `json:"workflow_nodes"`
}

type proxyListenInfo struct {
	Listen            string `json:"listen"`
	GovernedEndpoint  string `json:"governed_mcp_endpoint"`
	UpstreamURL       string `json:"upstream_url,omitempty"`
	GovernedInference bool   `json:"governed_inference,omitempty"`
	FormationID       string `json:"formation_id,omitempty"`
	PrimaryModel      string `json:"primary_model,omitempty"`
	AssistantModel    string `json:"assistant_model,omitempty"`
	LiteModel         string `json:"lite_model,omitempty"`
	AutoExecuteTools  bool   `json:"auto_execute_tools"`
}

// Cmd returns the `ztd harness` Cobra command group.
func Cmd() *cobra.Command {
	return cmdWithDeps(harnessDeps{
		configLoader:         config.Load,
		fileSvcFactory:       shared.NewFileSvc,
		mtlsClientFactory:    auth.BuildCLISessionMTLSClient,
		appMTLSClientFactory: auth.BuildAppMTLSClient,
	})
}

func cmdWithDeps(deps harnessDeps) *cobra.Command {
	if deps.mtlsClientFactory == nil {
		deps.mtlsClientFactory = auth.BuildCLISessionMTLSClient
	}
	if deps.appMTLSClientFactory == nil {
		deps.appMTLSClientFactory = auth.BuildAppMTLSClient
	}
	cmd := &cobra.Command{
		Use:   "harness",
		Short: "Universal BYOA agent harness manifests and governed SDK proxy",
		Long:  `Validate declarative agent-harness.v1 manifests (with kernel sandboxing and workflow topologies) and run an OpenAI/Anthropic-compatible governed proxy that routes external SDK tool calls through ztd Gateway L1-L5.`,
	}
	cmd.AddCommand(
		shared.DeclareNoCLIRenewal(templateCmd()),
		shared.DeclareNoCLIRenewal(validateCmd()),
		proxyCmd(deps),
	)
	return cmd
}

func templateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "template",
		Short: "Print a valid agent-harness.v1 manifest template",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			tpl := svcharness.DefaultManifestTemplate()
			return output.WriteJSON(cmd.OutOrStdout(), tpl)
		},
	}
}

func validateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "validate <manifest.json>",
		Short: "Validate an agent-harness.v1 manifest and print its canonical SHA-256 digest",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			f, err := os.Open(args[0])
			if err != nil {
				return fmt.Errorf("harness validate: open %q: %w", args[0], err)
			}
			defer func() { _ = f.Close() }()
			raw, err := io.ReadAll(io.LimitReader(f, maxManifestFileBytes+1))
			if err != nil {
				return fmt.Errorf("harness validate: read %q: %w", args[0], err)
			}
			if len(raw) > maxManifestFileBytes {
				return fmt.Errorf("%w: manifest exceeds %d bytes", constants.ErrHarnessManifestInvalid, maxManifestFileBytes)
			}
			manifest, err := svcharness.ParseManifest(raw)
			if err != nil {
				return err
			}
			digest, err := manifest.DigestSHA256()
			if err != nil {
				return err
			}
			res := manifestValidationResult{
				Valid:        true,
				ID:           manifest.ID,
				Adapter:      manifest.Adapter,
				DigestSHA256: digest,
				Sandbox:      manifest.Sandbox,
			}
			if manifest.Workflow != nil {
				res.WorkflowNodes = len(manifest.Workflow.Nodes)
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), res)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "VALID agent-harness.v1: id=%s adapter=%s sandbox=%v(%s) workflow_nodes=%d sha256=%s\n",
				res.ID, res.Adapter, res.Sandbox.Enforce, res.Sandbox.Network, res.WorkflowNodes, res.DigestSHA256[:16])
			return err
		},
	}
}

func validateLoopbackListenAddr(addr string) error {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return fmt.Errorf("%w: invalid --listen address %q: %w", constants.ErrHarnessProxyConfig, addr, err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%w: --listen must bind to a loopback address (got %q)", constants.ErrHarnessProxyConfig, addr)
	}
	return nil
}

func redactURLUserinfo(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	u.User = nil
	return u.String()
}

func resolveProxyFormation(projectRoot, formationID string) (evaluation.Formation, error) {
	overlayPath := filepath.Join(projectRoot, evaluation.DefaultFormationCatalogOverlayRelPath)
	overlay, err := evaluation.LoadFormationCatalogOverlayFile(overlayPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return evaluation.Formation{}, fmt.Errorf("harness proxy: load formation overlay: %w", err)
	}
	catalog, err := evaluation.ApplyFormationCatalogOverlay(overlay)
	if err != nil {
		return evaluation.Formation{}, fmt.Errorf("harness proxy: load formation catalog: %w", err)
	}
	for _, f := range catalog.Formations() {
		if f.ID == formationID {
			return f, nil
		}
	}
	return evaluation.Formation{}, fmt.Errorf("%w: formation %q not found in catalog", constants.ErrHarnessProxyConfig, formationID)
}

func formationSlotToTarget(m evaluation.FormationModel) svcharness.FormationRoleTarget {
	providerClass := strings.TrimSpace(m.ProviderClass)
	if constants.IsLocalInferenceProvider(providerClass) {
		providerClass = ""
	}
	return svcharness.FormationRoleTarget{
		Model:         strings.TrimSpace(m.ServedModelTag),
		ModelDigest:   strings.TrimSpace(m.ModelDigest),
		ProviderClass: providerClass,
	}
}

func proxyCmd(deps harnessDeps) *cobra.Command {
	var (
		listenAddr       string
		upstreamURL      string
		governedMCPURL   string
		gatewayURL       string
		appName          string
		formationID      string
		primaryModel     string
		assistantModel   string
		liteModel        string
		providerClass    string
		inferenceSession string
		dataOpSession    string
		tribunalIntents  bool
		personaPrompts   bool
		maxTokens        int32
		autoExecuteTools bool
		maxToolRounds    int
	)
	cmd := &cobra.Command{
		Use:   "proxy",
		Short: "Run an OpenAI/Anthropic-compatible governed proxy backed by ztd Gateway /mcp",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := validateLoopbackListenAddr(listenAddr); err != nil {
				return err
			}
			cfg, err := deps.configLoader("")
			if err != nil {
				return fmt.Errorf("harness proxy: load config: %w", err)
			}
			fileSvc, err := deps.fileSvcFactory(cfg.ProjectRoot, slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}

			useGovernedInference := strings.TrimSpace(formationID) != "" ||
				strings.TrimSpace(primaryModel) != "" ||
				strings.TrimSpace(assistantModel) != "" ||
				strings.TrimSpace(liteModel) != ""

			if useGovernedInference && strings.TrimSpace(upstreamURL) != "" {
				return fmt.Errorf("%w: --upstream-url cannot be combined with --formation or --primary/--assistant/--lite-model", constants.ErrHarnessProxyConfig)
			}

			endpoint := strings.TrimSpace(governedMCPURL)
			if endpoint == "" {
				endpoint = cfg.OperatorPublicURL() + constants.APIPaths.MCPEndpoint
			}
			parsedEP, err := url.Parse(endpoint)
			if err != nil || (parsedEP.Scheme != "https" && parsedEP.Scheme != "http") || strings.TrimSpace(parsedEP.Host) == "" {
				return fmt.Errorf("%w: invalid governed MCP URL %q", constants.ErrHarnessProxyConfig, endpoint)
			}
			var httpClient *http.Client
			if parsedEP.Scheme == "https" {
				clientTimeout := 60 * time.Second
				if useGovernedInference {
					clientTimeout = 10 * time.Minute
				}
				if strings.TrimSpace(appName) != "" {
					httpClient, err = deps.appMTLSClientFactory(shared.CommandContext(cmd), fileSvc, cfg, strings.TrimSpace(appName), clientTimeout)
				} else {
					httpClient, err = deps.mtlsClientFactory(fileSvc, cfg, clientTimeout)
				}
				if err != nil {
					return fmt.Errorf("harness proxy: build mTLS client: %w", err)
				}
			} else {
				// Plaintext HTTP override is permitted only for loopback test gateways.
				if err := validateLoopbackListenAddr(parsedEP.Host); err != nil {
					return fmt.Errorf("%w: plaintext --governed-mcp-url is permitted only on loopback", constants.ErrHarnessProxyConfig)
				}
			}

			transport, err := pareto.NewGovernedMCPTransport(endpoint, httpClient)
			if err != nil {
				return err
			}

			proxyCfg := svcharness.ProxyConfig{
				UpstreamURL:      upstreamURL,
				ToolTransport:    transport,
				AutoExecuteTools: autoExecuteTools,
				MaxToolRounds:    maxToolRounds,
			}

			if useGovernedInference {
				if parsedEP.Scheme == "https" && strings.TrimSpace(appName) == "" {
					return fmt.Errorf("%w: --app <enrolled-app-name> is required for governed Gateway inference dispatch", constants.ErrHarnessProxyConfig)
				}
				gwBase := strings.TrimSpace(gatewayURL)
				if gwBase == "" {
					gwBase = cfg.OperatorPublicURL()
				}
				dispatcher, err := svcharness.NewGatewayInferenceDispatcher(gwBase, httpClient)
				if err != nil {
					return err
				}
				govInf := &svcharness.GovernedInferenceConfig{
					Dispatcher:                  dispatcher,
					TargetOperatorSessionID:     strings.TrimSpace(inferenceSession),
					TargetDataOperatorSessionID: strings.TrimSpace(dataOpSession),
					MaxTokens:                   maxTokens,
					EnablePersonaPrompts:        personaPrompts,
					FormationID:                 strings.TrimSpace(formationID),
				}
				if tribunalIntents || strings.TrimSpace(dataOpSession) != "" {
					if strings.TrimSpace(dataOpSession) == "" {
						return fmt.Errorf("%w: --data-operator-session is required when --tribunal-intents is enabled", constants.ErrHarnessProxyConfig)
					}
					intentDisp, err := svcharness.NewGatewayIntentDispatcher(gwBase, httpClient)
					if err != nil {
						return err
					}
					govInf.IntentDispatcher = intentDisp
				}
				if govInf.FormationID != "" {
					formation, err := resolveProxyFormation(cfg.ProjectRoot, govInf.FormationID)
					if err != nil {
						return err
					}
					govInf.Primary = formationSlotToTarget(formation.Primary)
					govInf.Assistant = formationSlotToTarget(formation.Assistant)
					govInf.Lite = formationSlotToTarget(formation.Lite)
					if !cmd.Flags().Changed("persona-prompts") {
						govInf.EnablePersonaPrompts = true
					}
				}
				if m := strings.TrimSpace(primaryModel); m != "" {
					govInf.Primary = svcharness.FormationRoleTarget{Model: m, ProviderClass: strings.TrimSpace(providerClass)}
				}
				if m := strings.TrimSpace(assistantModel); m != "" {
					govInf.Assistant = svcharness.FormationRoleTarget{Model: m, ProviderClass: strings.TrimSpace(providerClass)}
				}
				if m := strings.TrimSpace(liteModel); m != "" {
					govInf.Lite = svcharness.FormationRoleTarget{Model: m, ProviderClass: strings.TrimSpace(providerClass)}
				}
				if govInf.Primary.Model == "" {
					return fmt.Errorf("%w: --primary-model or --formation is required for governed inference", constants.ErrHarnessProxyConfig)
				}
				proxyCfg.GovernedInference = govInf
			}

			proxy, err := svcharness.NewGovernedAgentProxy(proxyCfg)
			if err != nil {
				return err
			}

			ln, err := net.Listen("tcp", listenAddr)
			if err != nil {
				return fmt.Errorf("harness proxy: listen %s: %w", listenAddr, err)
			}
			srv := &http.Server{
				Handler:           proxy,
				ReadHeaderTimeout: 10 * time.Second,
			}

			srvCtx, cancel := context.WithCancel(shared.CommandContext(cmd))
			defer cancel()
			shutDone := make(chan struct{})
			go func() {
				defer close(shutDone)
				<-srvCtx.Done()
				shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer shutCancel()
				_ = srv.Shutdown(shutCtx)
			}()

			listenInfo := proxyListenInfo{
				Listen:            "http://" + ln.Addr().String(),
				GovernedEndpoint:  redactURLUserinfo(endpoint),
				UpstreamURL:       redactURLUserinfo(upstreamURL),
				GovernedInference: proxyCfg.GovernedInference != nil,
				AutoExecuteTools:  autoExecuteTools,
			}
			if proxyCfg.GovernedInference != nil {
				listenInfo.FormationID = proxyCfg.GovernedInference.FormationID
				listenInfo.PrimaryModel = proxyCfg.GovernedInference.Primary.Model
				listenInfo.AssistantModel = proxyCfg.GovernedInference.Assistant.Model
				listenInfo.LiteModel = proxyCfg.GovernedInference.Lite.Model
			}
			info, err := json.Marshal(listenInfo)
			if err != nil {
				cancel()
				<-shutDone
				return fmt.Errorf("harness proxy: marshal listen info: %w", err)
			}
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "ztd harness proxy listening: %s\n", info)
			serveErr := srv.Serve(ln)
			cancel()
			<-shutDone
			if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
				return fmt.Errorf("harness proxy: serve: %w", serveErr)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&listenAddr, "listen", "127.0.0.1:8787", "Loopback address to bind the OpenAI/Anthropic governed proxy")
	cmd.Flags().StringVar(&upstreamURL, "upstream-url", "", "Upstream OpenAI/Anthropic-compatible inference base URL (e.g. http://127.0.0.1:11434/v1)")
	cmd.Flags().StringVar(&governedMCPURL, "governed-mcp-url", "", "Override ztd Gateway /mcp URL (defaults to active mTLS Gateway)")
	cmd.Flags().StringVar(&gatewayURL, "gateway-url", "", "Override ztd Gateway base HTTPS URL for governed inference dispatch")
	cmd.Flags().StringVar(&appName, "app", "", "Enrolled platform application identity (.ztd/apps/<name>) for mTLS authentication")
	cmd.Flags().StringVar(&formationID, "formation", "", "Frozen formation ID from eval/formation-catalog*.json for 3-role governed chat (Lite Triage -> Dash/Sage)")
	cmd.Flags().StringVar(&primaryModel, "primary-model", "", "Served model tag for Primary (Sage) role over Gateway /api/v1/inference/dispatch")
	cmd.Flags().StringVar(&assistantModel, "assistant-model", "", "Served model tag for Assistant (Dash) role over Gateway /api/v1/inference/dispatch")
	cmd.Flags().StringVar(&liteModel, "lite-model", "", "Served model tag for Lite (Triage 1.4.0) role over Gateway /api/v1/inference/dispatch")
	cmd.Flags().StringVar(&providerClass, "provider-class", "", "Optional hosted provider class (e.g. gemini, meta, openai) for --primary/--assistant/--lite-model")
	cmd.Flags().StringVar(&inferenceSession, "inference-session", "", "Explicit active Inference Operator session ID for governed inference dispatch")
	cmd.Flags().StringVar(&dataOpSession, "data-operator-session", "", "Target Data Operator session ID for Production Tribunal shell intents (POST /api/v1/operators/intents)")
	cmd.Flags().BoolVar(&tribunalIntents, "tribunal-intents", false, "Route run_shell_command calls through Gateway Production Tribunal (POST /api/v1/operators/intents)")
	cmd.Flags().BoolVar(&personaPrompts, "persona-prompts", false, "Prepend ztd Sage/Dash persona framing on governed chat turns (defaults to true with --formation)")
	cmd.Flags().Int32Var(&maxTokens, "max-tokens", 0, "Optional maximum completion tokens per governed inference turn (0 = backend default)")
	cmd.Flags().BoolVar(&autoExecuteTools, "auto-execute-tools", true, "Automatically execute model tool calls through ztd Gateway /mcp inside the proxy loop")
	cmd.Flags().IntVar(&maxToolRounds, "max-tool-rounds", 8, "Maximum governed tool execution rounds per request")
	return cmd
}

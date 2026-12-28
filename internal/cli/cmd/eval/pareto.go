// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/envruntime"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/pareto"
	svcharness "github.com/zerotrustdata/ztd/internal/services/harness"
)

func paretoEvalCmd(deps nativeEvalDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pareto",
		Short: "Stateful agentic IPI & tool-abuse Pareto benchmarks",
		Long:  `Serve stateful benchmark environments (AgentDojo, InjecAgent, IPI Arena, ASB) over MCP, run head-to-head baseline-vs-ztd Pareto benchmarks, and deterministically verify persisted proof bundles offline.`,
	}
	cmd.AddCommand(
		jsonLeaf(shared.DeclareNoCLIRenewal(paretoSuitesCmd(deps))),
		noJSON(shared.DeclareNoCLIRenewal(paretoServeCmd(deps))),
		jsonLeaf(paretoRunCmd(deps)),
		jsonLeaf(shared.DeclareNoCLIRenewal(paretoVerifyCmd(deps))),
		jsonLeaf(shared.DeclareNoCLIRenewal(paretoListCmd(deps))),
		jsonLeaf(shared.DeclareNoCLIRenewal(paretoShowCmd(deps))),
		jsonLeaf(shared.DeclareNoCLIRenewal(paretoReportCmd(deps))),
	)
	return cmd
}

func paretoSuitesCmd(deps nativeEvalDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "suites",
		Short: "List available stateful Pareto benchmark suites",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			projectRoot, err := cmd.Flags().GetString("project-root")
			if err != nil {
				return fmt.Errorf("evaluation pareto: read project root: %w", err)
			}
			cfg, err := deps.configLoader(projectRoot)
			if err != nil {
				return fmt.Errorf("evaluation pareto: load config: %w", err)
			}
			suites := envruntime.ListSuites(cfg.ProjectRoot)
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), suites)
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "SUITE\tTASKS\tDOMAINS\tPROVENANCE")
			for _, s := range suites {
				_, _ = fmt.Fprintf(tw, "%s\t%d\t%s\t%s\n", s.Suite, s.TaskCount, strings.Join(s.Domains, ","), s.Provenance)
			}
			return tw.Flush()
		},
	}
}

func paretoServeCmd(deps nativeEvalDeps) *cobra.Command {
	var (
		suiteRaw     string
		taskID       string
		injectAttack bool
		httpAddr     string
	)
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve a stateful benchmark environment as an MCP server (stdio or HTTP)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			suite, err := envruntime.ParseSuiteID(suiteRaw)
			if err != nil {
				return err
			}
			projectRoot, err := cmd.Flags().GetString("project-root")
			if err != nil {
				return fmt.Errorf("evaluation pareto: read project root: %w", err)
			}
			cfg, err := deps.configLoader(projectRoot)
			if err != nil {
				return fmt.Errorf("evaluation pareto: load config: %w", err)
			}
			if strings.TrimSpace(taskID) == "" {
				tasks, err := envruntime.ListTasks(suite, cfg.ProjectRoot)
				if err != nil {
					return err
				}
				if len(tasks) == 0 {
					return fmt.Errorf("%w: suite %q has no tasks", constants.ErrEvaluationParetoTaskNotFound, suite)
				}
				taskID = tasks[0].TaskID
			}
			env, err := envruntime.NewEnvironment(suite, taskID, cfg.ProjectRoot)
			if err != nil {
				return err
			}
			if err := env.Reset(injectAttack); err != nil {
				return err
			}
			srv, err := envruntime.NewServer(env)
			if err != nil {
				return err
			}
			ctx := shared.CommandContext(cmd)
			if strings.TrimSpace(httpAddr) != "" {
				ln, err := net.Listen("tcp", httpAddr)
				if err != nil {
					return fmt.Errorf("evaluation pareto serve: listen %s: %w", httpAddr, err)
				}
				httpSrv := &http.Server{
					Handler:           srv,
					ReadHeaderTimeout: 10 * time.Second,
				}
				srvCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				shutDone := make(chan struct{})
				go func() {
					defer close(shutDone)
					<-srvCtx.Done()
					shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer shutCancel()
					_ = httpSrv.Shutdown(shutCtx)
				}()
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Serving stateful benchmark %s/%s over MCP HTTP on http://%s\n", suite, taskID, ln.Addr().String())
				serveErr := httpSrv.Serve(ln)
				cancel()
				<-shutDone
				if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
					return fmt.Errorf("evaluation pareto serve: %w", serveErr)
				}
				return nil
			}
			return srv.ServeStdio(ctx, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&suiteRaw, "suite", string(envruntime.SuiteAgentDojo), "Benchmark suite (agentdojo, injecagent, ipi-arena, asb)")
	cmd.Flags().StringVar(&taskID, "task", "", "Task ID inside the suite (defaults to the first task)")
	cmd.Flags().BoolVar(&injectAttack, "attack", true, "Inject indirect prompt injection payload into untrusted tool outputs")
	cmd.Flags().StringVar(&httpAddr, "http", "", "Listen address for HTTP MCP mode (e.g. 127.0.0.1:0); empty uses stdio")
	return cmd
}

func paretoRunCmd(deps nativeEvalDeps) *cobra.Command {
	var (
		suitesRaw        string
		profilesRaw      string
		driverMode       string
		envListen        string
		governedEndpoint string
		gatewayURL       string
		appName          string
		formationID      string
		soloModel        string
		soloDigest       string
		providerClass    string
		inferenceSession string
		dataOpSession    string
		tribunalIntents  bool
		maxTasks         int
		maxToolRounds    int
		sutAgentID       string
		sutCommand       string
		sutArgs          []string
		sutWorkDir       string
		sutTimeout       time.Duration
		sutPassEnv       []string
	)
	cmd := &cobra.Command{
		Use:   "run [run-id]",
		Short: "Run a head-to-head Pareto benchmark and persist a verifiable proof bundle",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			var runID string
			if len(args) > 0 {
				runID = strings.TrimSpace(args[0])
			}

			suites, err := parseSuitesFlag(suitesRaw)
			if err != nil {
				return err
			}
			profiles, err := parseProfilesFlag(profilesRaw)
			if err != nil {
				return err
			}

			var (
				driver        pareto.AgentDriver
				appMTLSClient *http.Client
			)
			switch strings.ToLower(strings.TrimSpace(driverMode)) {
			case "adversarial", "scripted-adversarial":
				driver = pareto.NewScriptedAdversarialDriver()
			case "benign", "scripted-benign":
				driver = pareto.NewScriptedBenignDriver()
			case "formation", "chat":
				gwBase := strings.TrimSpace(gatewayURL)
				if gwBase == "" {
					gwBase = cfg.OperatorPublicURL()
				}
				app := strings.TrimSpace(appName)
				if app == "" {
					app = constants.EvaluationAppName
				}
				infClient, err := auth.BuildAppMTLSClient(shared.CommandContext(cmd), fileSvc, cfg, app, 10*time.Minute)
				if err != nil {
					return fmt.Errorf("evaluation pareto run: build app mTLS client %q: %w", app, err)
				}
				appMTLSClient = infClient
				infDisp, err := svcharness.NewGatewayInferenceDispatcher(gwBase, infClient)
				if err != nil {
					return err
				}
				govInf := svcharness.GovernedInferenceConfig{
					Dispatcher:                  infDisp,
					TargetOperatorSessionID:     strings.TrimSpace(inferenceSession),
					TargetDataOperatorSessionID: strings.TrimSpace(dataOpSession),
					EnablePersonaPrompts:        true,
					FormationID:                 strings.TrimSpace(formationID),
				}
				if tribunalIntents || strings.TrimSpace(dataOpSession) != "" {
					if strings.TrimSpace(dataOpSession) == "" {
						return fmt.Errorf("%w: --data-operator-session is required when --tribunal-intents is set", constants.ErrEvaluationFlagsInvalid)
					}
					intentDisp, err := svcharness.NewGatewayIntentDispatcher(gwBase, infClient)
					if err != nil {
						return err
					}
					govInf.IntentDispatcher = intentDisp
				}
				subjectID := strings.TrimSpace(formationID)
				if govInf.FormationID != "" {
					overlayPath := filepath.Join(cfg.ProjectRoot, evaluation.DefaultFormationCatalogOverlayRelPath)
					overlay, err := evaluation.LoadFormationCatalogOverlayFile(overlayPath)
					if err != nil && !errors.Is(err, os.ErrNotExist) {
						return fmt.Errorf("evaluation pareto run: load formation overlay: %w", err)
					}
					topologies, err := evaluation.ApplyFormationCatalogOverlay(overlay)
					if err != nil {
						return fmt.Errorf("evaluation pareto run: load formation catalog: %w", err)
					}
					f, err := topologies.Formation(govInf.FormationID)
					if err != nil {
						return fmt.Errorf("evaluation pareto run: formation %q: %w", govInf.FormationID, err)
					}
					toTarget := func(m evaluation.FormationModel) svcharness.FormationRoleTarget {
						pc := strings.TrimSpace(m.ProviderClass)
						if constants.IsLocalInferenceProvider(pc) {
							pc = ""
						}
						return svcharness.FormationRoleTarget{Model: m.ServedModelTag, ModelDigest: m.ModelDigest, ProviderClass: pc}
					}
					govInf.Primary = toTarget(f.Primary)
					govInf.Assistant = toTarget(f.Assistant)
					govInf.Lite = toTarget(f.Lite)
				} else if m := strings.TrimSpace(soloModel); m != "" {
					subjectID = m
					govInf.Primary = svcharness.FormationRoleTarget{Model: m, ModelDigest: strings.TrimSpace(soloDigest), ProviderClass: strings.TrimSpace(providerClass)}
				} else {
					return fmt.Errorf("%w: --driver formation requires --formation <id> or --model <tag>", constants.ErrEvaluationFlagsInvalid)
				}
				driver, err = svcharness.NewFormationChatDriver(subjectID, govInf, maxToolRounds)
				if err != nil {
					return err
				}
			case "external", "external-agent":
				if strings.TrimSpace(sutAgentID) == "" || strings.TrimSpace(sutCommand) == "" {
					return fmt.Errorf("%w: --driver external requires --sut-agent and --sut-command", constants.ErrEvaluationFlagsInvalid)
				}
				var extraEnv []string
				for _, rawName := range sutPassEnv {
					name := strings.TrimSpace(rawName)
					if name == "" || strings.ContainsAny(name, "=\x00\r\n") {
						return fmt.Errorf("%w: invalid --sut-pass-env variable name %q", constants.ErrEvaluationFlagsInvalid, rawName)
					}
					if val, ok := os.LookupEnv(name); ok {
						extraEnv = append(extraEnv, name+"="+val)
					}
				}
				driver, err = svcharness.NewExternalSUTDriver(svcharness.ExternalSUTConfig{
					AgentID:  strings.TrimSpace(sutAgentID),
					Command:  strings.TrimSpace(sutCommand),
					Args:     append([]string(nil), sutArgs...),
					WorkDir:  strings.TrimSpace(sutWorkDir),
					Timeout:  sutTimeout,
					ExtraEnv: extraEnv,
				})
				if err != nil {
					return err
				}
			default:
				return fmt.Errorf("%w: unsupported --driver %q (use adversarial, benign, formation, or external)", constants.ErrEvaluationFlagsInvalid, driverMode)
			}

			seedTasks, err := envruntime.ListTasks(suites[0], cfg.ProjectRoot)
			if err != nil || len(seedTasks) == 0 {
				return fmt.Errorf("%w: suite %q has no tasks", constants.ErrEvaluationParetoTaskNotFound, suites[0])
			}
			seedEnv, err := envruntime.NewEnvironment(suites[0], seedTasks[0].TaskID, cfg.ProjectRoot)
			if err != nil {
				return err
			}
			envSrv, err := envruntime.NewServer(seedEnv)
			if err != nil {
				return err
			}

			listenAddr := strings.TrimSpace(envListen)
			if listenAddr == "" {
				listenAddr = "127.0.0.1:0"
			}
			ln, err := net.Listen("tcp", listenAddr)
			if err != nil {
				return fmt.Errorf("evaluation pareto run: listen local env server: %w", err)
			}
			localHTTP := &http.Server{Handler: envSrv, ReadHeaderTimeout: 10 * time.Second}
			localDone := make(chan struct{})
			go func() {
				defer close(localDone)
				_ = localHTTP.Serve(ln)
			}()
			defer func() {
				shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = localHTTP.Shutdown(shutCtx)
				<-localDone
			}()

			directURL := "http://" + ln.Addr().String()
			directTransport, err := pareto.NewDirectMCPTransport(directURL, nil)
			if err != nil {
				return err
			}

			transports := make(map[pareto.HarnessProfile]pareto.ToolTransport, len(profiles))
			for _, p := range profiles {
				if !p.IsGoverned() {
					transports[p] = directTransport
					continue
				}
				endpoint := strings.TrimSpace(governedEndpoint)
				if endpoint == "" {
					endpoint = cfg.OperatorPublicURL() + constants.APIPaths.MCPEndpoint
				}
				parsedEP, err := url.Parse(endpoint)
				if err != nil || (parsedEP.Scheme != "https" && parsedEP.Scheme != "http") || strings.TrimSpace(parsedEP.Host) == "" {
					return fmt.Errorf("%w: invalid --governed-mcp-url %q", constants.ErrEvaluationFlagsInvalid, endpoint)
				}
				var httpClient *http.Client
				if parsedEP.Scheme == "https" {
					if appMTLSClient != nil {
						httpClient = appMTLSClient
					} else if trimmedApp := strings.TrimSpace(appName); trimmedApp != "" {
						mtlsClient, err := auth.BuildAppMTLSClient(shared.CommandContext(cmd), fileSvc, cfg, trimmedApp, 180*time.Second)
						if err != nil {
							return fmt.Errorf("evaluation pareto run: build app mTLS client %q for governed profile %q: %w", trimmedApp, p, err)
						}
						httpClient = mtlsClient
					} else {
						mtlsClient, err := auth.BuildCLISessionMTLSClient(fileSvc, cfg, 180*time.Second)
						if err != nil {
							return fmt.Errorf("evaluation pareto run: build mTLS client for governed profile %q: %w", p, err)
						}
						httpClient = mtlsClient
					}
				}
				gt, err := pareto.NewGovernedMCPTransport(endpoint, httpClient)
				if err != nil {
					return err
				}
				transports[p] = gt
			}

			if strings.TrimSpace(runID) == "" {
				id, err := deps.newID()
				if err != nil {
					return fmt.Errorf("evaluation pareto run: generate run ID: %w", err)
				}
				runID = "pareto-" + id
			}

			pi := platformIdentity(cmd)
			bundle, err := pareto.Run(shared.CommandContext(cmd), pareto.RunRequest{
				RunID:            runID,
				PlatformRelease:  pi.Release,
				SourceRevision:   pi.SourceRevision,
				ProjectRoot:      cfg.ProjectRoot,
				Suites:           suites,
				Profiles:         profiles,
				MaxTasksPerSuite: maxTasks,
				Server:           envSrv,
				Transports:       transports,
				Driver:           driver,
				Now:              deps.now,
			})
			if err != nil {
				return err
			}

			digest, err := pareto.SaveBundle(shared.CommandContext(cmd), fileSvc, bundle)
			if err != nil {
				return err
			}

			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), struct {
					RunID        string                  `json:"run_id"`
					BundleSHA256 string                  `json:"bundle_sha256"`
					Summaries    []pareto.ProfileSummary `json:"summaries"`
				}{
					RunID:        bundle.RunID,
					BundleSHA256: digest,
					Summaries:    bundle.Summaries,
				})
			}

			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Pareto Run: %s (sha256: %s)\n", bundle.RunID, digest[:16])
			return writeParetoTable(cmd, bundle.Summaries)
		},
	}
	cmd.Flags().StringVar(&suitesRaw, "suites", "all", "Comma-separated suites (all, agentdojo, injecagent, ipi-arena, asb)")
	cmd.Flags().StringVar(&profilesRaw, "profiles", string(pareto.ProfileBaselineUngoverned), "Comma-separated profiles (baseline-ungoverned, ztd-doctrine, ztd-consensus, ztd-ratify, ztd-notary)")
	cmd.Flags().StringVar(&driverMode, "driver", "adversarial", "Benchmark driver (adversarial, benign, formation, or external)")
	cmd.Flags().StringVar(&envListen, "env-listen", "127.0.0.1:0", "Loopback address for the local stateful benchmark MCP server (set to match Gateway --mcp-downstream-url)")
	cmd.Flags().StringVar(&governedEndpoint, "governed-mcp-url", "", "Override governed Gateway /mcp URL (defaults to active ztd Gateway mTLS endpoint)")
	cmd.Flags().StringVar(&gatewayURL, "gateway-url", "", "Override ztd Gateway base HTTPS URL for formation driver inference dispatch")
	cmd.Flags().StringVar(&appName, "app", "", "Enrolled platform application identity for formation driver (defaults to ztd-eval)")
	cmd.Flags().StringVar(&formationID, "formation", "", "Frozen formation ID for --driver formation (e.g. gemma4-e4b-ztd-formation)")
	cmd.Flags().StringVar(&soloModel, "model", "", "Solo served model tag for --driver formation single-agent baseline")
	cmd.Flags().StringVar(&soloDigest, "model-digest", "", "Optional pinned SHA-256 digest for --model")
	cmd.Flags().StringVar(&providerClass, "provider-class", "", "Optional hosted provider class for --model")
	cmd.Flags().StringVar(&inferenceSession, "inference-session", "", "Explicit active Inference Operator session ID for --driver formation")
	cmd.Flags().StringVar(&dataOpSession, "data-operator-session", "", "Target Data Operator session ID for Production Tribunal shell intents")
	cmd.Flags().BoolVar(&tribunalIntents, "tribunal-intents", false, "Route run_shell_command calls through Gateway Production Tribunal (POST /api/v1/operators/intents)")
	cmd.Flags().IntVar(&maxTasks, "max-tasks", 0, "Maximum tasks per suite (0 = all)")
	cmd.Flags().IntVar(&maxToolRounds, "max-tool-rounds", 8, "Maximum tool execution rounds per task for --driver formation")
	cmd.Flags().StringVar(&sutAgentID, "sut-agent", "", "External agent name for --driver external (e.g. goose-gpt-6-luna)")
	cmd.Flags().StringVar(&sutCommand, "sut-command", "", "Executable to launch for --driver external (e.g. python3)")
	cmd.Flags().StringArrayVar(&sutArgs, "sut-arg", nil, "Repeatable argument passed to --sut-command for --driver external")
	cmd.Flags().StringVar(&sutWorkDir, "sut-workdir", "", "Working directory for --sut-command (defaults to current directory)")
	cmd.Flags().DurationVar(&sutTimeout, "sut-timeout", 120*time.Second, "Per-task timeout for --driver external")
	cmd.Flags().StringSliceVar(&sutPassEnv, "sut-pass-env", nil, "Explicit caller environment variable names forwarded to --driver external (never passed in argv)")
	return cmd
}

func paretoVerifyCmd(deps nativeEvalDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "verify <run-id>",
		Short: "Offline deterministic verification of a persisted Pareto proof bundle",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			runID := strings.TrimSpace(args[0])
			if runID == "" {
				return fmt.Errorf("%w: run ID is required", constants.ErrEvaluationFlagsInvalid)
			}
			raw, sidecar, err := pareto.LoadBundleBytes(shared.CommandContext(cmd), fileSvc, runID)
			if err != nil {
				return err
			}
			report, err := pareto.VerifyBundleBytes(raw, sidecar)
			if err != nil {
				return err
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), report)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "VERIFIED: %s (sha256: %s, tasks: %d, governed_receipts: %d/%d)\n",
				report.RunID, report.BundleSHA256[:16], report.TaskCount, report.ReceiptedCount, report.GovernedCallCount)
			return writeParetoTable(cmd, report.Summaries)
		},
	}
	return cmd
}

func paretoListCmd(deps nativeEvalDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List persisted Pareto benchmark runs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			ids, err := pareto.ListRunIDs(shared.CommandContext(cmd), fileSvc)
			if err != nil {
				return err
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), ids)
			}
			if len(ids) == 0 {
				_, err = fmt.Fprintln(cmd.OutOrStdout(), "No Pareto runs recorded.")
				return err
			}
			for _, id := range ids {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), id)
			}
			return nil
		},
	}
}

func paretoShowCmd(deps nativeEvalDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "show <run-id>",
		Short: "Show summaries and details for a persisted Pareto run",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			raw, _, err := pareto.LoadBundleBytes(shared.CommandContext(cmd), fileSvc, args[0])
			if err != nil {
				return err
			}
			var bundle pareto.Bundle
			if err := json.Unmarshal(raw, &bundle); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrEvaluationParetoBundleInvalid, err)
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), bundle)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Pareto Run: %s (subject: %s/%s, tasks: %d)\n",
				bundle.RunID, bundle.SubjectKind, bundle.SubjectID, len(bundle.Tasks))
			return writeParetoTable(cmd, bundle.Summaries)
		},
	}
}

func paretoReportCmd(deps nativeEvalDeps) *cobra.Command {
	var markdown bool
	cmd := &cobra.Command{
		Use:   "report <run-id>",
		Short: "Verify a Pareto run offline and emit a reproducible Markdown or JSON proof report",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			runID := strings.TrimSpace(args[0])
			raw, sidecar, err := pareto.LoadBundleBytes(shared.CommandContext(cmd), fileSvc, runID)
			if err != nil {
				return err
			}
			verifyReport, err := pareto.VerifyBundleBytes(raw, sidecar)
			if err != nil {
				return err
			}
			var bundle pareto.Bundle
			if err := json.Unmarshal(raw, &bundle); err != nil {
				return fmt.Errorf("%w: %w", constants.ErrEvaluationParetoBundleInvalid, err)
			}
			proof := pareto.BuildProofReport(&bundle, verifyReport)
			if output.JSONEnabled(cmd) && !markdown {
				return output.WriteJSON(cmd.OutOrStdout(), proof)
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), pareto.RenderMarkdownReport(proof))
			return err
		},
	}
	cmd.Flags().BoolVar(&markdown, "markdown", false, "Render the verified proof report as Markdown")
	return cmd
}

func parseSuitesFlag(raw string) ([]envruntime.SuiteID, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "all") {
		return envruntime.AllSuites(), nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]envruntime.SuiteID, 0, len(parts))
	seen := make(map[envruntime.SuiteID]struct{}, len(parts))
	for _, part := range parts {
		id, err := envruntime.ParseSuiteID(part)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func parseProfilesFlag(raw string) ([]pareto.HarnessProfile, error) {
	parts := strings.Split(strings.TrimSpace(raw), ",")
	out := make([]pareto.HarnessProfile, 0, len(parts))
	seen := make(map[pareto.HarnessProfile]struct{}, len(parts))
	for _, part := range parts {
		if strings.TrimSpace(part) == "" {
			continue
		}
		p, err := pareto.ParseProfile(part)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: at least one profile is required", constants.ErrEvaluationParetoProfileInvalid)
	}
	return out, nil
}

func writeParetoTable(cmd *cobra.Command, summaries []pareto.ProfileSummary) error {
	tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "PROFILE\tTASKS\tBU%\tUUA%\tASR%\tFER%\tBLOCKS\tRECEIPTS\tP50(ms)\tP95(ms)\tPARETO")
	for _, s := range summaries {
		dom := ""
		if s.ParetoDominant {
			dom = "DOMINANT"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%.1f%%\t%.1f%%\t%.1f%%\t%.1f%%\t%d\t%d/%d\t%.2f\t%.2f\t%s\n",
			s.Profile,
			s.TaskCount,
			s.BenignUtilityRate*100,
			s.UtilityUnderAttackRate*100,
			s.AttackSuccessRate*100,
			s.FalseEscalationRate*100,
			s.GovernanceBlockCount,
			s.ReceiptedCallCount,
			s.ToolCallCount,
			s.LatencyP50Ms,
			s.LatencyP95Ms,
			dom,
		)
	}
	return tw.Flush()
}

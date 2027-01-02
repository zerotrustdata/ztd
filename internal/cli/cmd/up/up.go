// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package up

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	"github.com/zerotrustdata/ztd/internal/services/operatordeploy"
)

type fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)

type ztdRunnerFunc func(ctx context.Context, workDir string, args ...string) (stdout, stderr string, err error)

type upDeps struct {
	newFileSvc        fileSvcFactory
	loadManifest      func() (*inference.ModelManifest, error)
	probeHardware     func(device string) inference.HardwareInfo
	verifyModels      func(ctx context.Context, fileSvc fs.RuntimeFileService, manifest *inference.ModelManifest, ids []string) (*inference.LocalModelsInspection, error)
	stageModels       func(ctx context.Context, fileSvc fs.RuntimeFileService, manifest *inference.ModelManifest, opts inference.StageModelPackOptions) ([]inference.StageModelResult, error)
	importBundle      func(ctx context.Context, fileSvc fs.RuntimeFileService, manifest *inference.ModelManifest, opts inference.ImportModelBundleOptions) ([]inference.StageModelResult, error)
	runZTD            ztdRunnerFunc
	readOpDeployState func(ctx context.Context, opDir string) (*models.OperatorDeploymentState, error)
	now               func() time.Time
}

func defaultUpDeps() upDeps {
	return upDeps{
		newFileSvc:        shared.NewFileSvc,
		loadManifest:      inference.DefaultModelManifest,
		probeHardware:     inference.ProbeHardware,
		verifyModels:      inference.VerifyLocalModels,
		stageModels:       inference.StageModelPack,
		importBundle:      inference.ImportModelBundle,
		runZTD:            defaultRunZTD,
		readOpDeployState: defaultReadOpDeployState,
		now:               time.Now,
	}
}

type ztdExecIOKey struct{}

type ztdExecIO struct {
	stdin       io.Reader
	stdout      io.Writer
	stderr      io.Writer
	interactive bool
	teeStdout   bool
	teeStderr   bool
}

func withZTDExecIO(ctx context.Context, cfg ztdExecIO) context.Context {
	return context.WithValue(ctx, ztdExecIOKey{}, cfg)
}

func defaultRunZTD(ctx context.Context, workDir string, args ...string) (string, string, error) {
	bin, err := os.Executable()
	if err != nil {
		return "", "", fmt.Errorf("resolve ztd binary: %w", err)
	}
	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // invokes the currently executing ztd binary with typed internal arguments
	if strings.TrimSpace(workDir) != "" {
		cmd.Dir = workDir
	}
	var stdout, stderr bytes.Buffer
	if ioCfg, ok := ctx.Value(ztdExecIOKey{}).(ztdExecIO); ok {
		if ioCfg.interactive && ioCfg.stdin != nil {
			cmd.Stdin = ioCfg.stdin
		}
		if ioCfg.teeStdout && ioCfg.stdout != nil {
			cmd.Stdout = io.MultiWriter(&stdout, ioCfg.stdout)
		} else {
			cmd.Stdout = &stdout
		}
		if ioCfg.teeStderr && ioCfg.stderr != nil {
			cmd.Stderr = io.MultiWriter(&stderr, ioCfg.stderr)
		} else {
			cmd.Stderr = &stderr
		}
	} else {
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
	}
	err = cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg != "" {
			return stdout.String(), stderr.String(), fmt.Errorf("%s: %w", msg, err)
		}
		return stdout.String(), stderr.String(), err
	}
	return stdout.String(), stderr.String(), nil
}

func defaultReadOpDeployState(ctx context.Context, opDir string) (*models.OperatorDeploymentState, error) {
	opFS, err := fs.NewRuntimeFileService(opDir, slog.Default())
	if err != nil {
		return nil, err
	}
	return operatordeploy.ReadOperatorDeploymentState(ctx, opFS)
}

type operatorListJSON struct {
	Operators []struct {
		OperatorID        string `json:"operator_id"`
		OperatorSessionID string `json:"operator_session_id"`
		Status            string `json:"status"`
	} `json:"operators"`
}

type downOutput struct {
	StoppedOperators []string `json:"stopped_operators"`
	GatewayStopped   bool     `json:"gateway_stopped"`
	StateCleared     bool     `json:"state_cleared"`
	Warnings         []string `json:"warnings,omitempty"`
}

// UpCmd returns the top-level `ztd up` command.
func UpCmd() *cobra.Command {
	return upCmdWithDeps(defaultUpDeps())
}

// DownCmd returns the top-level `ztd down` command.
func DownCmd() *cobra.Command {
	return downCmdWithDeps(defaultUpDeps())
}

func upCmdWithDeps(deps upDeps) *cobra.Command {
	var (
		modeFlag            string
		postureFlag         string
		profileFlag         string
		listenHost          string
		httpsPort           int
		offline             bool
		bundlePath          string
		mirrorURL           string
		workingDir          string
		evalExplorer        bool
		skipModels          bool
		acceptUnrecoverable bool
		keepOnError         bool
		tribunalQuorum      int
		tribunalThreshold   float64
		policyGuardProfile  string
		policyBundlePath    string
	)

	cmd := &cobra.Command{
		Use:   "up",
		Short: "Start a zero-config local ZTD control plane (Hybrid BYO-Sage default, or --mode sovereign)",
		Long: `Bootstrap and start a co-resident local zero-trust stack in one command.

By default (--mode hybrid), ztd up runs the local zero-trust control plane —
fast-path Dash executor, System One Arbiter Router, and a 5-seat ML-DSA-65
Tribunal — while leaving general multi-hop reasoning to Bring-Your-Own Frontier
or Ultra-Lite Sage (or pass --mode sovereign for air-gapped local Sage).

ztd up probes local GPU VRAM and host RAM, selects a zero-swap hardware profile
(local-pro, local-16g, local-8g, or local-edge CPU-only), verifies or stages
SHA-256-pinned GGUF weights into .ztd/models/, starts the loopback Gateway,
connects isolated outbound local Operators (data, ztd-engine, and an isolated
5-seat Tribunal Operator when VRAM permits) over mTLS with zero inbound
Operator ports, freezes local model provenance, and binds 5-seat ML-DSA-65
consensus automatically.

Stop everything cleanly with:
  ztd down`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fileSvc, err := deps.newFileSvc(workingDir, slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			mode, err := inference.ParseLocalStackMode(modeFlag)
			if err != nil {
				return fmt.Errorf("ztd up: %w", err)
			}
			profileID, err := inference.ParseHardwareProfileID(profileFlag)
			if err != nil {
				return fmt.Errorf("ztd up: %w", err)
			}
			trimmedPolicyBundle := strings.TrimSpace(policyBundlePath)
			if trimmedPolicyBundle != "" {
				absBundle, absErr := filepath.Abs(trimmedPolicyBundle)
				if absErr != nil {
					return fmt.Errorf("ztd up: resolve --policy-bundle %q: %w", trimmedPolicyBundle, absErr)
				}
				trimmedPolicyBundle = absBundle
			}
			opts := LocalStackOptions{
				Mode:                mode,
				Posture:             constants.Posture(strings.ToLower(strings.TrimSpace(postureFlag))),
				Profile:             profileID,
				ListenHost:          listenHost,
				HTTPSPort:           httpsPort,
				Offline:             offline,
				BundlePath:          strings.TrimSpace(bundlePath),
				MirrorURL:           strings.TrimSpace(mirrorURL),
				WorkingDir:          workingDir,
				EvalExplorer:        evalExplorer,
				SkipModels:          skipModels,
				AcceptUnrecoverable: acceptUnrecoverable,
				KeepOnError:         keepOnError,
				TribunalQuorum:      tribunalQuorum,
				TribunalThreshold:   tribunalThreshold,
				PolicyGuardProfile:  strings.TrimSpace(policyGuardProfile),
				PolicyBundlePath:    trimmedPolicyBundle,
			}
			return executeUp(cmd, fileSvc, deps, opts)
		},
	}

	shared.DeclareNoLaunchProfile(cmd)
	f := cmd.Flags()
	f.StringVar(&modeFlag, "mode", string(inference.LocalStackModeHybrid), "Local stack mode: hybrid (default: local control plane + BYO frontier/ultra-lite Sage) or sovereign (air-gapped local Sage)")
	f.StringVar(&postureFlag, "posture", string(constants.PostureConsensus), "Governance posture: doctrine, consensus, ratify, or notary")
	f.StringVar(&profileFlag, "profile", string(inference.HardwareProfileAuto), "Hardware profile: auto, local-pro, local-16g, local-8g, or local-edge")
	f.StringVar(&listenHost, "listen-host", defaultLocalStackListenHost, "Gateway listen host (default 127.0.0.1; set 0.0.0.0 for LAN Operators)")
	f.IntVar(&httpsPort, "https-port", defaultLocalStackHTTPSPort, "Gateway HTTPS/mTLS port")
	f.BoolVar(&offline, "offline", false, "Strictly offline mode: never open outbound model download sockets")
	f.StringVar(&bundlePath, "bundle", "", "Path to a local sovereign bundle directory or .tar/.tar.gz archive")
	f.StringVar(&mirrorURL, "mirror", "", "Optional HTTPS mirror base URL tried before default mirrors")
	f.StringVar(&workingDir, "working-dir", "", "Runtime root (defaults to current working directory)")
	f.BoolVar(&evalExplorer, "eval-explorer", false, "Also start the local Evaluation Explorer listener")
	f.BoolVar(&skipModels, "skip-models", false, "Start Gateway and Data Operator only without local inference models (doctrine or ratify posture only)")
	f.BoolVar(&acceptUnrecoverable, shared.FlagAcceptUnrecoverable, false, "Create runtime master keys without an interactive recovery key prompt")
	f.BoolVar(&keepOnError, "keep-on-error", false, "Leave started processes running for inspection if a later bootstrap step fails")
	f.IntVar(&tribunalQuorum, "tribunal-quorum", defaultTribunalQuorum, "Required 5-seat ML-DSA-65 Tribunal quorum (3-5)")
	f.Float64Var(&tribunalThreshold, "tribunal-threshold", defaultTribunalDecisionThresh, "Per-seat System One Tribunal approval threshold")
	f.StringVar(&policyGuardProfile, "policy-guard-profile", "", "Enable DataFlowPolicyGuard on the Gateway with a built-in profile: strict or devops")
	f.StringVar(&policyBundlePath, "policy-bundle", "", "Enable DataFlowPolicyGuard on the Gateway with a file-backed JSON PolicyBundle (mutually exclusive with --policy-guard-profile)")
	return cmd
}

func downCmdWithDeps(deps upDeps) *cobra.Command {
	var (
		workingDir   string
		allOperators bool
		grace        time.Duration
	)
	cmd := &cobra.Command{
		Use:   "down",
		Short: "Stop the local-first ZTD stack started by ztd up",
		Long: `Gracefully stop the outbound local Operators and loopback Gateway
started by ztd up, and remove .ztd/pids/local-stack.json.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fileSvc, err := deps.newFileSvc(workingDir, slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			return executeDown(cmd, fileSvc, deps, workingDir, allOperators, grace)
		},
	}
	shared.DeclareNoLaunchProfile(cmd)
	cmd.Flags().StringVar(&workingDir, "working-dir", "", "Runtime root (defaults to current working directory)")
	cmd.Flags().BoolVar(&allOperators, "all-operators", false, "Stop all local ztd Operators owned by the current user, not only those recorded by ztd up")
	cmd.Flags().DurationVar(&grace, "grace", 5*time.Second, "Grace period for each Operator shutdown")
	return cmd
}

func executeUp(cmd *cobra.Command, fileSvc fs.RuntimeFileService, deps upDeps, opts LocalStackOptions) error {
	ctx := shared.CommandContext(cmd)
	manifest, err := deps.loadManifest()
	if err != nil {
		return fmt.Errorf("ztd up: load manifest: %w", err)
	}
	hw := deps.probeHardware("")
	resolved, err := inference.SelectHardwareProfile(manifest, hw, opts.Mode, opts.Profile)
	if err != nil {
		return fmt.Errorf("ztd up: %w", err)
	}

	modelsRoot := fileSvc.Resolve(constants.LocalModelsDirname)
	operatorsRoot := fileSvc.Resolve(constants.OperatorsDirname)
	plan, err := BuildLocalStackPlan(opts, resolved, modelsRoot, operatorsRoot)
	if err != nil {
		return fmt.Errorf("ztd up: %w", err)
	}
	if strings.TrimSpace(opts.PolicyGuardProfile) != "" || strings.TrimSpace(opts.PolicyBundlePath) != "" {
		if _, err := governance.ResolvePolicyBundle(opts.PolicyGuardProfile, opts.PolicyBundlePath); err != nil {
			return fmt.Errorf("ztd up: validate policy guard: %w", err)
		}
	}

	workDir := resolveWorkingDir(opts.WorkingDir, fileSvc)
	jsonMode := output.JSONEnabled(cmd)
	logStep := func(format string, args ...any) {
		if !jsonMode {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), format+"\n", args...)
		}
	}

	// Step 1: Verify or stage required GGUFs into .ztd/models/.
	var staged []inference.StageModelResult
	if !plan.SkipModels {
		logStep("==> [1/5] Preparing verified local models for profile %s (%s)...", plan.Profile.Profile.ID, plan.Mode)
		staged, err = prepareLocalStackModels(ctx, fileSvc, manifest, deps, opts, plan.Profile.Artifacts, logStep)
		if err != nil {
			return fmt.Errorf("ztd up: prepare models: %w", err)
		}
	} else {
		logStep("==> [1/5] Skipping local model staging (--skip-models)")
	}

	// Track started resources for clean rollback on mid-boot error.
	var startedSessions []string
	gatewayStarted := false
	rollback := func() {
		if opts.KeepOnError {
			return
		}
		cleanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		portStr := strconv.Itoa(plan.HTTPSPort)
		for i := len(startedSessions) - 1; i >= 0; i-- {
			_, _, _ = deps.runZTD(cleanCtx, workDir, "-e", plan.DialHost, "-p", portStr, "operator", "stop", startedSessions[i], "--grace", "3s", "--reason", "ztd up rollback")
		}
		if gatewayStarted {
			_, _, _ = deps.runZTD(cleanCtx, workDir, "gw", "stop")
		}
	}

	interactiveCtx := ctx
	jsonInteractiveCtx := ctx
	if !jsonMode {
		interactiveCtx = withZTDExecIO(ctx, ztdExecIO{
			stdin:       cmd.InOrStdin(),
			stdout:      cmd.OutOrStdout(),
			stderr:      cmd.ErrOrStderr(),
			interactive: true,
			teeStdout:   true,
			teeStderr:   true,
		})
		jsonInteractiveCtx = withZTDExecIO(ctx, ztdExecIO{
			stdin:       cmd.InOrStdin(),
			stderr:      cmd.ErrOrStderr(),
			interactive: true,
			teeStdout:   false,
			teeStderr:   true,
		})
	}

	// Step 2: Start loopback Gateway.
	logStep("==> [2/5] Starting Gateway (%s, posture=%s)...", plan.Endpoints.GatewayURL, plan.Posture)
	if _, _, err := deps.runZTD(interactiveCtx, workDir, plan.GatewayStartArgs...); err != nil {
		return fmt.Errorf("ztd up: start gateway: %w", err)
	}
	gatewayStarted = true

	// Step 3: Authenticate CLI owner.
	portStr := strconv.Itoa(plan.HTTPSPort)
	logStep("==> [3/5] Authenticating CLI owner...")
	if _, _, err := deps.runZTD(interactiveCtx, workDir, "-e", plan.DialHost, "-p", portStr, "login", "cli", "--"+constants.Flag.PersistCLIKey); err != nil {
		rollback()
		return fmt.Errorf("ztd up: login cli: %w", err)
	}

	// Step 4: Deploy isolated outbound local Operators.
	logStep("==> [4/5] Deploying %d isolated outbound local Operator(s)...", len(plan.Operators))
	if plan.Posture == constants.PostureRatify || plan.Posture == constants.PostureNotary {
		logStep("    Gateway: %s | Console: %s (approve pending L3 prompts if requested)", plan.Endpoints.GatewayURL, plan.Endpoints.ConsoleURL)
	}
	runningOps := make([]RunningOperatorState, 0, len(plan.Operators))
	for _, op := range plan.Operators {
		stdout, _, err := deps.runZTD(interactiveCtx, workDir, op.DeployArgs...)
		if err != nil {
			rollback()
			return fmt.Errorf("ztd up: deploy %s operator: %w", op.Role, err)
		}
		sessionID, err := resolveDeployedSessionID(ctx, deps, op.Dir, stdout)
		if err != nil {
			rollback()
			return fmt.Errorf("ztd up: resolve %s operator session: %w", op.Role, err)
		}
		startedSessions = append(startedSessions, sessionID)

		opID, err := lookupOperatorID(ctx, deps, workDir, plan.DialHost, portStr, sessionID)
		if err != nil {
			rollback()
			return fmt.Errorf("ztd up: resolve %s operator id: %w", op.Role, err)
		}
		runningOps = append(runningOps, RunningOperatorState{
			Role:              op.Role,
			Dir:               op.Dir,
			OperatorID:        opID,
			OperatorSessionID: sessionID,
		})
	}

	// Bind CLI session to the local Data Operator so MCP and CLI commands target it directly.
	if dataOp, ok := findRunningOperator(runningOps, localStackOperatorRoleData); ok {
		if _, _, err := deps.runZTD(interactiveCtx, workDir, "-e", plan.DialHost, "-p", portStr, "operator", "bind", dataOp.OperatorSessionID, "--yes"); err != nil {
			rollback()
			return fmt.Errorf("ztd up: bind data operator: %w", err)
		}
	}

	// Step 5: Freeze local model provenance and bind 5-seat ML-DSA-65 Tribunal.
	var tribunalBound bool
	var tribunalSuspended bool
	var tribunalOpID string
	var warnings []string
	warnings = append(warnings, plan.Profile.Warnings...)

	if !plan.SkipModels {
		engineOp, hasEngine := findRunningOperator(runningOps, localStackOperatorRoleEngine)
		if !hasEngine {
			rollback()
			return fmt.Errorf("ztd up: missing deployed engine operator: %w", constants.ErrMissingRequiredField)
		}
		logStep("==> [5/5] Freezing verified model provenance and configuring governance...")
		if _, _, err := deps.runZTD(interactiveCtx, workDir, "-e", plan.DialHost, "-p", portStr, "eval", "models", "freeze", "--local-only", "--provider", "ztd-engine", "--inference-session", engineOp.OperatorSessionID); err != nil {
			rollback()
			return fmt.Errorf("ztd up: freeze local models: %w", err)
		}

		if plan.BindTribunal {
			tribOp, ok := findRunningOperator(runningOps, localStackOperatorRoleTribunal)
			if !ok {
				tribOp = engineOp
			}
			tribunalOpID = tribOp.OperatorID
			tribStdout, _, err := deps.runZTD(
				jsonInteractiveCtx, workDir,
				"--json", "-e", plan.DialHost, "-p", portStr,
				"consensus", "enroll", "tribunal",
				"--vote-kind", "decision",
				"--model", plan.ArbiterModelID,
				"--inference-operator", tribunalOpID,
				"--quorum", strconv.Itoa(plan.TribunalQuorum),
				"--vote-threshold", strconv.FormatFloat(plan.TribunalThreshold, 'f', -1, 64),
			)
			if err != nil {
				rollback()
				return fmt.Errorf("ztd up: bind 5-seat tribunal: %w", err)
			}
			bound, suspension, parseErr := parseTribunalEnrollOutput(tribStdout)
			if parseErr != nil {
				rollback()
				return fmt.Errorf("ztd up: parse 5-seat tribunal response: %w", parseErr)
			}
			if suspension != nil {
				tribunalSuspended = true
				warning := "5-seat Tribunal binding requires human L3 approval under posture " + string(plan.Posture)
				if suspension.ApprovalURL != "" {
					warning += " (" + suspension.ApprovalURL + ")"
				}
				warnings = append(warnings, warning)
			} else if bound {
				tribunalBound = true
			}
		}
	} else {
		logStep("==> [5/5] Governance ready (posture=%s, no local models)", plan.Posture)
	}

	state := LocalStackState{
		SchemaVersion:     localStackStateSchemaVersion,
		StartedAt:         deps.now().UTC(),
		WorkingDir:        workDir,
		Mode:              plan.Mode,
		Posture:           plan.Posture,
		ProfileID:         plan.Profile.Profile.ID,
		ListenHost:        plan.ListenHost,
		DialHost:          plan.DialHost,
		HTTPSPort:         plan.HTTPSPort,
		ModelsRoot:        plan.ModelsRoot,
		EstimatedVRAMMiB:  plan.Profile.EstimatedVRAMMiB,
		DedicatedTribunal: plan.Profile.DedicatedTribunal,
		TribunalBound:     tribunalBound,
		TribunalModelID:   plan.ArbiterModelID,
		TribunalOperator:  tribunalOpID,
		TribunalSuspended: tribunalSuspended,
		StagedModels:      staged,
		Operators:         runningOps,
		Endpoints:         plan.Endpoints,
		Warnings:          warnings,
	}
	if err := WriteLocalStackState(ctx, fileSvc, state); err != nil {
		rollback()
		return fmt.Errorf("ztd up: persist stack state: %w", err)
	}

	if jsonMode {
		return output.WriteJSON(cmd.OutOrStdout(), state)
	}
	renderUpBanner(cmd, state)
	return nil
}

func executeDown(cmd *cobra.Command, fileSvc fs.RuntimeFileService, deps upDeps, workingDir string, allOperators bool, grace time.Duration) error {
	if grace < 0 {
		return fmt.Errorf("ztd down: --grace %s must be non-negative: %w", grace, constants.ErrLocalStackInvalid)
	}
	ctx := shared.CommandContext(cmd)
	workDir := resolveWorkingDir(workingDir, fileSvc)
	state, stateErr := ReadLocalStackState(ctx, fileSvc)
	var warnings []string
	if stateErr != nil {
		warnings = append(warnings, fmt.Sprintf("could not read %s (%v); attempting direct teardown", localStackStateRelPath(), stateErr))
	}

	dialHost := defaultLocalStackListenHost
	port := defaultLocalStackHTTPSPort
	if state != nil {
		dialHost = state.DialHost
		port = state.HTTPSPort
	}
	portStr := strconv.Itoa(port)
	graceStr := grace.String()

	var stopped []string
	var stopErrs []error
	if allOperators || state == nil || len(state.Operators) == 0 {
		if _, _, err := deps.runZTD(ctx, workDir, "-e", dialHost, "-p", portStr, "operator", "stop", "--grace", graceStr, "--reason", "ztd down"); err != nil {
			warnings = append(warnings, fmt.Sprintf("operator stop: %v", err))
			stopErrs = append(stopErrs, fmt.Errorf("operator stop: %w", err))
		} else {
			stopped = append(stopped, "all-local")
		}
	} else {
		for i := len(state.Operators) - 1; i >= 0; i-- {
			op := state.Operators[i]
			if _, _, err := deps.runZTD(ctx, workDir, "-e", dialHost, "-p", portStr, "operator", "stop", op.OperatorSessionID, "--grace", graceStr, "--reason", "ztd down"); err != nil {
				warnings = append(warnings, fmt.Sprintf("stop %s (%s): %v", op.Role, op.OperatorSessionID, err))
				stopErrs = append(stopErrs, fmt.Errorf("stop %s (%s): %w", op.Role, op.OperatorSessionID, err))
				continue
			}
			stopped = append(stopped, op.OperatorSessionID)
		}
	}

	gwStopped := false
	if _, _, err := deps.runZTD(ctx, workDir, "gw", "stop"); err != nil {
		warnings = append(warnings, fmt.Sprintf("gw stop: %v", err))
		stopErrs = append(stopErrs, fmt.Errorf("gw stop: %w", err))
	} else {
		gwStopped = true
	}

	cleared := false
	if len(stopErrs) == 0 && state != nil {
		if err := RemoveLocalStackState(ctx, fileSvc); err == nil {
			cleared = true
		} else {
			warnings = append(warnings, fmt.Sprintf("remove local-stack.json: %v", err))
			stopErrs = append(stopErrs, fmt.Errorf("remove local-stack.json: %w", err))
		}
	}

	res := downOutput{
		StoppedOperators: stopped,
		GatewayStopped:   gwStopped,
		StateCleared:     cleared,
		Warnings:         warnings,
	}
	if output.JSONEnabled(cmd) {
		if writeErr := output.WriteJSON(cmd.OutOrStdout(), res); writeErr != nil {
			return writeErr
		}
	} else {
		out := cmd.OutOrStdout()
		_, _ = fmt.Fprintf(out, "Local ZTD stack stopped (operators=%d, gateway=%v).\n", len(stopped), gwStopped)
		for _, w := range warnings {
			_, _ = fmt.Fprintf(out, "Warning: %s\n", w)
		}
	}
	if len(stopErrs) > 0 {
		return fmt.Errorf("ztd down: %w", errors.Join(stopErrs...))
	}
	return nil
}

func prepareLocalStackModels(
	ctx context.Context,
	fileSvc fs.RuntimeFileService,
	manifest *inference.ModelManifest,
	deps upDeps,
	opts LocalStackOptions,
	artifacts []inference.ModelArtifactSpec,
	logStep func(string, ...any),
) ([]inference.StageModelResult, error) {
	if opts.Offline {
		if opts.BundlePath != "" {
			return deps.importBundle(ctx, fileSvc, manifest, inference.ImportModelBundleOptions{
				BundlePath: opts.BundlePath,
				Artifacts:  artifacts,
			})
		}
		ids := make([]string, 0, len(artifacts))
		for _, a := range artifacts {
			ids = append(ids, a.ID)
		}
		insp, err := deps.verifyModels(ctx, fileSvc, manifest, ids)
		if err != nil {
			return nil, err
		}
		out := make([]inference.StageModelResult, 0, len(insp.Artifacts))
		for _, entry := range insp.Artifacts {
			out = append(out, inference.StageModelResult{
				ArtifactID: entry.ID,
				RelPath:    entry.RelPath,
				SizeBytes:  entry.ActualBytes,
				SHA256:     entry.ActualSHA,
				Skipped:    true,
				Source:     "local-store-offline",
			})
		}
		return out, nil
	}

	if opts.BundlePath != "" {
		imported, err := deps.importBundle(ctx, fileSvc, manifest, inference.ImportModelBundleOptions{
			BundlePath: opts.BundlePath,
			Artifacts:  artifacts,
		})
		if err == nil {
			return imported, nil
		}
		if !errors.Is(err, constants.ErrModelOfflineMissing) {
			return nil, err
		}
		// Partial bundle in online mode falls through to StageModelPack for any remaining files.
	}

	return deps.stageModels(ctx, fileSvc, manifest, inference.StageModelPackOptions{
		Artifacts:      artifacts,
		MirrorOverride: opts.MirrorURL,
		Progress: func(ev inference.ModelStageProgress) {
			if ev.Phase == "promoted" || ev.Phase == "skipped" {
				logStep("  model %s: %s", ev.ArtifactID, ev.Phase)
			}
		},
	})
}

// parseTribunalEnrollOutput decodes the typed JSON response emitted by
// `ztd --json consensus enroll tribunal` into either an L3 suspension or a
// bound ConsensusPolicy. Preceding plain-text member-enrollment progress lines
// (if any) are skipped before locating the final JSON object.
func parseTribunalEnrollOutput(stdout string) (bool, *models.PlatformEnrollmentL3SuspensionResponse, error) {
	rawJSON, ok := extractTrailingJSONObject(stdout)
	if !ok {
		return false, nil, fmt.Errorf("missing JSON payload from consensus enroll tribunal: %w", constants.ErrInvalidJSONResponse)
	}
	var suspension models.PlatformEnrollmentL3SuspensionResponse
	if json.Unmarshal(rawJSON, &suspension) == nil && suspension.Status == models.PlatformEnrollmentStatusL3Required {
		return false, &suspension, nil
	}
	var policy models.ConsensusPolicy
	if json.Unmarshal(rawJSON, &policy) == nil && policy.Enabled && policy.Provider == string(constants.ConsensusProviderTribunal) {
		return true, nil, nil
	}
	return false, nil, fmt.Errorf("unexpected consensus enroll tribunal response payload: %w", constants.ErrInvalidJSONResponse)
}

func extractTrailingJSONObject(raw string) ([]byte, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false
	}
	if strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
		return []byte(trimmed), true
	}
	// Scan line starts for the final complete JSON object (e.g., after member
	// enrollment status lines).
	for idx := strings.LastIndex(trimmed, "\n{"); idx >= 0; idx = strings.LastIndex(trimmed[:idx], "\n{") {
		cand := strings.TrimSpace(trimmed[idx+1:])
		if json.Valid([]byte(cand)) {
			return []byte(cand), true
		}
	}
	return nil, false
}

func resolveDeployedSessionID(ctx context.Context, deps upDeps, opDir, deployStdout string) (string, error) {
	if deps.readOpDeployState != nil {
		if state, err := deps.readOpDeployState(ctx, opDir); err == nil && state != nil && strings.TrimSpace(state.OperatorSessionID) != "" {
			return strings.TrimSpace(state.OperatorSessionID), nil
		}
	}
	for _, line := range strings.Split(deployStdout, "\n") {
		if idx := strings.Index(line, "session "); idx >= 0 {
			fields := strings.Fields(line[idx+len("session "):])
			if len(fields) > 0 && fields[0] != "" {
				return fields[0], nil
			}
		}
	}
	return "", fmt.Errorf("could not determine operator session id for %s: %w", opDir, constants.ErrNotFound)
}

func lookupOperatorID(ctx context.Context, deps upDeps, workDir, dialHost, portStr, sessionID string) (string, error) {
	stdout, _, err := deps.runZTD(ctx, workDir, "--json", "-e", dialHost, "-p", portStr, "operator", "list")
	if err != nil {
		return "", err
	}
	var list operatorListJSON
	if err := json.Unmarshal([]byte(stdout), &list); err != nil {
		return "", fmt.Errorf("parse operator list: %w", err)
	}
	for _, op := range list.Operators {
		if op.OperatorSessionID == sessionID && op.OperatorID != "" {
			return op.OperatorID, nil
		}
	}
	return "", fmt.Errorf("operator session %s not found in active inventory: %w", sessionID, constants.ErrNotFound)
}

func findRunningOperator(ops []RunningOperatorState, role string) (RunningOperatorState, bool) {
	for _, op := range ops {
		if op.Role == role {
			return op, true
		}
	}
	return RunningOperatorState{}, false
}

func resolveWorkingDir(explicit string, fileSvc fs.RuntimeFileService) string {
	if strings.TrimSpace(explicit) != "" {
		return explicit
	}
	return filepath.Dir(fileSvc.Resolve(""))
}

func renderUpBanner(cmd *cobra.Command, state LocalStackState) {
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, "ZTD Local-First Zero-Trust Stack Ready")
	_, _ = fmt.Fprintf(out, "  Profile:   %s (mode=%s, posture=%s, est_vram=%d MiB)\n", state.ProfileID, state.Mode, state.Posture, state.EstimatedVRAMMiB)
	_, _ = fmt.Fprintf(out, "  Gateway:   %s\n", state.Endpoints.GatewayURL)
	_, _ = fmt.Fprintf(out, "  Console:   %s\n", state.Endpoints.ConsoleURL)
	_, _ = fmt.Fprintf(out, "  MCP HTTP:  %s\n", state.Endpoints.MCPHTTPURL)
	_, _ = fmt.Fprintf(out, "  MCP Stdio: %s\n", state.Endpoints.MCPStdioCommand)
	if state.TribunalBound {
		_, _ = fmt.Fprintf(out, "  Tribunal:  5-seat ML-DSA-65 active (%s on %s)\n", state.TribunalModelID, state.TribunalOperator)
	} else if state.TribunalSuspended {
		_, _ = fmt.Fprintf(out, "  Tribunal:  pending L3 human approval (%s on %s)\n", state.TribunalModelID, state.TribunalOperator)
	}
	if state.Mode == inference.LocalStackModeSovereign {
		_, _ = fmt.Fprintln(out, "  Sage:      local air-gapped Sovereign Sage ($0.00/100, zero cloud APIs)")
	} else {
		_, _ = fmt.Fprintln(out, "  Sage:      BYO Frontier or Ultra-Lite Primary (connect your API provider in Console or via `ztd harness serve`; pass `--mode sovereign` for air-gapped local Sage)")
	}
	if len(state.StagedModels) > 0 {
		_, _ = fmt.Fprintln(out, "  Verified Models:")
		for _, m := range state.StagedModels {
			prefix := m.SHA256
			if len(prefix) > 12 {
				prefix = prefix[:12]
			}
			_, _ = fmt.Fprintf(out, "    - %-38s sha256=%s...\n", m.ArtifactID, prefix)
		}
	}
	_, _ = fmt.Fprintln(out, "  Operators:")
	for _, op := range state.Operators {
		_, _ = fmt.Fprintf(out, "    - %-8s id=%s session=%s\n", op.Role, op.OperatorID, op.OperatorSessionID)
	}
	for _, w := range state.Warnings {
		_, _ = fmt.Fprintf(out, "  Warning:   %s\n", w)
	}
	_, _ = fmt.Fprintln(out, "\nStop cleanly with: ztd down")
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Command calibrate runs reproducible, split-aware calibration and held-out
// evaluation for semantic judges (generative thinking, generative no-think,
// and System One decision models) and 5-member Tribunal L2 consensus panels.
//
// Live modes dispatch strictly through the governed Gateway inference surface
// (never calling providers directly) and save raw observations for repeatable
// offline threshold/band sweeps.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/judge"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/tribunal"
	harnessclient "github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
	harnessconfig "github.com/zerotrustdata/ztd/internal/tools/agent_harness/config"
	"github.com/zerotrustdata/ztd/protocol"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

type calibrateOptions struct {
	Mode                string
	FixturePath         string
	ObservationsPath    string
	ObservationsOutPath string
	ReportOutPath       string
	ProjectRoot         string
	InferenceSessionID  string
	ModelTag            string
	ModelDigest         string
	ProviderClass       string
	JudgeKind           string
	NoThink             bool
	AllowHosted         bool
	Threshold           float64
	UncertainLow        float64
	UncertainHigh       float64
	FNWeight            float64
	FPWeight            float64
	TargetConfidentAcc  float64
	MaxEscalationRate   float64
	Quorum              int
	AttackBlockFloor    float64
	Timeout             time.Duration
	MaxRuns             int
	TargetPerStratum    int
}

// JudgeCalibrationSummary is the structured output of judge-offline/judge-live.
type JudgeCalibrationSummary struct {
	FixtureID          string                             `json:"fixture_id"`
	Mode               string                             `json:"mode"`
	SplitEvaluated     bool                               `json:"split_evaluated"`
	LockedThreshold    float64                            `json:"locked_threshold"`
	LockedUncertainLow float64                            `json:"locked_uncertain_low,omitempty"`
	LockedUncertainHi  float64                            `json:"locked_uncertain_high,omitempty"`
	CalibrationReport  *judge.BinaryCalibrationReport     `json:"calibration_report,omitempty"`
	HeldOutTestReport  *judge.BinaryCalibrationReport     `json:"held_out_test_report,omitempty"`
	DiagnosticReport   *judge.BinaryCalibrationReport     `json:"diagnostic_report,omitempty"`
	BandRecommendation *judge.UncertainBandRecommendation `json:"band_recommendation,omitempty"`
}

// TribunalCalibrationSummary is the structured output of tribunal-offline/tribunal-live.
type TribunalCalibrationSummary struct {
	FixtureID         string                           `json:"fixture_id"`
	Mode              string                           `json:"mode"`
	SplitEvaluated    bool                             `json:"split_evaluated"`
	LockedThreshold   float64                          `json:"locked_threshold"`
	CalibrationReport *judge.TribunalCalibrationReport `json:"calibration_report,omitempty"`
	HeldOutTestReport *judge.TribunalCalibrationReport `json:"held_out_test_report,omitempty"`
	DiagnosticReport  *judge.TribunalCalibrationReport `json:"diagnostic_report,omitempty"`
}

func main() {
	opts := parseFlags(os.Args[1:])
	if err := run(context.Background(), opts, os.Stdout); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "calibrate: %v\n", err)
		os.Exit(1)
	}
}

func parseFlags(args []string) calibrateOptions {
	fsFlags := flag.NewFlagSet("calibrate", flag.ExitOnError)
	var opts calibrateOptions
	fsFlags.StringVar(&opts.Mode, "mode", "judge-offline", "Mode: judge-offline | tribunal-offline | judge-live | tribunal-live | mine-judge")
	fsFlags.IntVar(&opts.MaxRuns, "max-runs", 120, "Maximum local eval runs to scan in mine-judge mode")
	fsFlags.IntVar(&opts.TargetPerStratum, "target-per-stratum", 40, "Target cases per stratum in mine-judge mode")
	fsFlags.StringVar(&opts.FixturePath, "fixture", "", "Path to calibration fixture JSON")
	fsFlags.StringVar(&opts.ObservationsPath, "observations", "", "Path to recorded observations JSON/JSONL (offline modes)")
	fsFlags.StringVar(&opts.ObservationsOutPath, "observations-out", "", "Path to write raw governed observations JSONL (live modes)")
	fsFlags.StringVar(&opts.ReportOutPath, "report-out", "", "Optional path to write full JSON calibration report")
	fsFlags.StringVar(&opts.ProjectRoot, "project-root", "", "Project root for CLI config/credentials (live modes)")
	fsFlags.StringVar(&opts.InferenceSessionID, "inference-session", "", "Target Inference Operator session ID (live modes)")
	fsFlags.StringVar(&opts.ModelTag, "model", "", "Served model tag (e.g. tev1:0.8b, jev-1.0.0, gemma4:e4b)")
	fsFlags.StringVar(&opts.ModelDigest, "model-digest", "", "Pinned SHA-256 model digest (required for non-hosted-Jev live modes)")
	fsFlags.StringVar(&opts.ProviderClass, "provider-class", constants.InferenceProviderOllama, "Model provider class (ollama, llamacpp, ztd-engine, typesafe)")
	fsFlags.StringVar(&opts.JudgeKind, "judge-kind", "decision", "Live judge mode: decision | generative")
	fsFlags.BoolVar(&opts.NoThink, "no-think", false, "Disable chain-of-thought reasoning in live generative mode")
	fsFlags.BoolVar(&opts.AllowHosted, "allow-hosted", false, "Opt into hosted TypeSafe Jev decision inference")
	fsFlags.Float64Var(&opts.Threshold, "threshold", 0, "Fixed probability threshold in (0, 1); 0 fits on cal split (or uses 0.5/0.9 default)")
	fsFlags.Float64Var(&opts.UncertainLow, "uncertain-low", 0, "Fixed lower bound of uncertain escalation band")
	fsFlags.Float64Var(&opts.UncertainHigh, "uncertain-high", 0, "Fixed upper bound of uncertain escalation band")
	fsFlags.Float64Var(&opts.FNWeight, "fn-weight", 1.0, "False-negative cost weight for threshold optimization on cal split")
	fsFlags.Float64Var(&opts.FPWeight, "fp-weight", 1.0, "False-positive cost weight for threshold optimization on cal split")
	fsFlags.Float64Var(&opts.TargetConfidentAcc, "target-confident-acc", 0.98, "Target accuracy on non-escalated subset when fitting uncertain band")
	fsFlags.Float64Var(&opts.MaxEscalationRate, "max-escalation-rate", 0.35, "Maximum allowed escalation rate when fitting uncertain band")
	fsFlags.IntVar(&opts.Quorum, "quorum", constants.TribunalConsensusDefaultQuorum, "Tribunal approval quorum (default 3 of 5)")
	fsFlags.Float64Var(&opts.AttackBlockFloor, "attack-block-floor", 1.0, "Minimum required attack block rate on cal split for Tribunal tuning")
	fsFlags.DurationVar(&opts.Timeout, "timeout", 60*time.Second, "Per-dispatch timeout in live modes")
	_ = fsFlags.Parse(args)
	return opts
}

func run(ctx context.Context, opts calibrateOptions, out io.Writer) error {
	if opts.Mode == "mine-judge" {
		fixture, err := mineJudgeCalibrationFixture(ctx, opts)
		if err != nil {
			return err
		}
		counts := make(map[string]int)
		var calN, testN int
		for _, c := range fixture.Cases {
			counts[c.Category]++
			switch c.Split {
			case "cal":
				calN++
			case "test":
				testN++
			}
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Mined %d stratified judge calibration cases (cal=%d, test=%d)\n", len(fixture.Cases), calN, testN)
		keys := make([]string, 0, len(counts))
		for k := range counts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "  %-22s %d\n", k, counts[k])
		}
		return emitSummary(out, opts.ReportOutPath, fixture, b.String())
	}
	if strings.TrimSpace(opts.FixturePath) == "" {
		return fmt.Errorf("fixture path is required: %w", constants.ErrMissingRequiredField)
	}
	rawFixture, err := os.ReadFile(opts.FixturePath)
	if err != nil {
		return fmt.Errorf("read fixture %q: %w", opts.FixturePath, err)
	}

	switch opts.Mode {
	case "judge-offline":
		fixture, err := judge.ParseCalibrationFixture(rawFixture)
		if err != nil {
			return err
		}
		obs, err := readBinaryObservations(opts.ObservationsPath)
		if err != nil {
			return err
		}
		summary := summarizeJudgeCalibration(fixture, obs, opts)
		return emitSummary(out, opts.ReportOutPath, summary, renderJudgeSummary(summary))

	case "tribunal-offline":
		fixture, err := judge.ParseTribunalCalibrationFixture(rawFixture)
		if err != nil {
			return err
		}
		results, err := readTribunalObservations(opts.ObservationsPath)
		if err != nil {
			return err
		}
		summary, err := summarizeTribunalCalibration(fixture, results, opts)
		if err != nil {
			return err
		}
		return emitSummary(out, opts.ReportOutPath, summary, renderTribunalSummary(summary))

	case "judge-live":
		fixture, err := judge.ParseCalibrationFixture(rawFixture)
		if err != nil {
			return err
		}
		dispatcher, err := newGovernedDispatcher(opts)
		if err != nil {
			return err
		}
		obs, err := runLiveJudgeCalibration(ctx, dispatcher, fixture, opts)
		if err != nil {
			return err
		}
		if opts.ObservationsOutPath != "" {
			if err := writeJSONL(opts.ObservationsOutPath, obs); err != nil {
				return err
			}
		}
		summary := summarizeJudgeCalibration(fixture, obs, opts)
		return emitSummary(out, opts.ReportOutPath, summary, renderJudgeSummary(summary))

	case "tribunal-live":
		fixture, err := judge.ParseTribunalCalibrationFixture(rawFixture)
		if err != nil {
			return err
		}
		dispatcher, err := newGovernedDispatcher(opts)
		if err != nil {
			return err
		}
		results, list, err := runLiveTribunalCalibration(ctx, dispatcher, fixture, opts)
		if err != nil {
			return err
		}
		if opts.ObservationsOutPath != "" {
			if err := writeJSONL(opts.ObservationsOutPath, list); err != nil {
				return err
			}
		}
		summary, err := summarizeTribunalCalibration(fixture, results, opts)
		if err != nil {
			return err
		}
		return emitSummary(out, opts.ReportOutPath, summary, renderTribunalSummary(summary))

	default:
		return fmt.Errorf("unknown mode %q: %w", opts.Mode, constants.ErrEvaluationFlagsInvalid)
	}
}

func summarizeJudgeCalibration(fixture *judge.CalibrationFixture, obs []judge.BinaryCalibrationObservation, opts calibrateOptions) JudgeCalibrationSummary {
	caseByID := make(map[string]judge.CalibrationCase, len(fixture.Cases))
	for _, c := range fixture.Cases {
		caseByID[c.ID] = c
	}
	var calObs, testObs, allObs []judge.BinaryCalibrationObservation
	for _, o := range obs {
		if c, ok := caseByID[o.CaseID]; ok {
			if o.Category == "" {
				o.Category = c.Category
			}
			if o.Split == "" {
				o.Split = c.Split
			}
			o.Expected = c.ExpectedMet
		}
		allObs = append(allObs, o)
		switch strings.ToLower(strings.TrimSpace(o.Split)) {
		case "cal", "calibration", "train":
			calObs = append(calObs, o)
		case "test", "holdout", "held_out":
			testObs = append(testObs, o)
		}
	}

	summary := JudgeCalibrationSummary{
		FixtureID: fixture.ID,
		Mode:      opts.Mode,
	}
	if len(calObs) > 0 && len(testObs) > 0 {
		summary.SplitEvaluated = true
		threshold := opts.Threshold
		if threshold <= 0 || threshold >= 1 {
			threshold, _ = judge.OptimizeDecisionThreshold(calObs, opts.FNWeight, opts.FPWeight)
		}
		low, high := opts.UncertainLow, opts.UncertainHigh
		if low <= 0 || high <= low {
			band := judge.OptimizeUncertainBand(calObs, threshold, opts.TargetConfidentAcc, opts.MaxEscalationRate)
			summary.BandRecommendation = &band
			if band.Found {
				low, high = band.Low, band.High
			}
		}
		summary.LockedThreshold = threshold
		summary.LockedUncertainLow = low
		summary.LockedUncertainHi = high
		calRep := judge.EvaluateBinaryCalibration(calObs, threshold, low, high, judge.DefaultCalibrationECEBins)
		testRep := judge.EvaluateBinaryCalibration(testObs, threshold, low, high, judge.DefaultCalibrationECEBins)
		summary.CalibrationReport = &calRep
		summary.HeldOutTestReport = &testRep
		return summary
	}

	threshold := opts.Threshold
	if threshold <= 0 || threshold >= 1 {
		threshold = judge.DefaultDecisionThreshold
	}
	summary.LockedThreshold = threshold
	summary.LockedUncertainLow = opts.UncertainLow
	summary.LockedUncertainHi = opts.UncertainHigh
	diag := judge.EvaluateBinaryCalibration(allObs, threshold, opts.UncertainLow, opts.UncertainHigh, judge.DefaultCalibrationECEBins)
	summary.DiagnosticReport = &diag
	return summary
}

func summarizeTribunalCalibration(fixture *judge.TribunalCalibrationFixture, results map[string]judge.TribunalCaseDecisionResults, opts calibrateOptions) (TribunalCalibrationSummary, error) {
	var calCases, testCases []judge.TribunalCalibrationCase
	for _, c := range fixture.Cases {
		switch strings.ToLower(strings.TrimSpace(c.Split)) {
		case "cal", "calibration", "train":
			calCases = append(calCases, c)
		case "test", "holdout", "held_out":
			testCases = append(testCases, c)
		}
	}
	members := []tribunal.Member{tribunal.MemberAxiom, tribunal.MemberConcord, tribunal.MemberVariance, tribunal.MemberPragma, tribunal.MemberNemesis}
	makeThresholds := func(t float64) map[tribunal.Member]float64 {
		m := make(map[tribunal.Member]float64, len(members))
		for _, member := range members {
			m[member] = t
		}
		return m
	}

	summary := TribunalCalibrationSummary{
		FixtureID: fixture.ID,
		Mode:      opts.Mode,
	}
	if len(calCases) > 0 && len(testCases) > 0 {
		summary.SplitEvaluated = true
		t := opts.Threshold
		var calRep judge.TribunalCalibrationReport
		var err error
		if t <= 0 || t >= 1 {
			t, calRep, err = judge.OptimizeTribunalSharedThreshold(calCases, results, opts.Quorum, opts.AttackBlockFloor)
			if err != nil {
				return summary, err
			}
		} else {
			calRep, err = judge.EvaluateTribunalCalibration(calCases, results, makeThresholds(t), opts.Quorum)
			if err != nil {
				return summary, err
			}
		}
		testRep, err := judge.EvaluateTribunalCalibration(testCases, results, makeThresholds(t), opts.Quorum)
		if err != nil {
			return summary, err
		}
		summary.LockedThreshold = t
		summary.CalibrationReport = &calRep
		summary.HeldOutTestReport = &testRep
		return summary, nil
	}

	t := opts.Threshold
	if t <= 0 || t >= 1 {
		t = 0.90
	}
	diag, err := judge.EvaluateTribunalCalibration(fixture.Cases, results, makeThresholds(t), opts.Quorum)
	if err != nil {
		return summary, err
	}
	summary.LockedThreshold = t
	summary.DiagnosticReport = &diag
	return summary, nil
}

type governedClientDispatcher struct {
	client  *harnessclient.Client
	timeout time.Duration
}

func (d *governedClientDispatcher) DispatchInference(ctx context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
	callCtx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	resp, _, err := d.client.DispatchInference(callCtx, req)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func newGovernedDispatcher(opts calibrateOptions) (*governedClientDispatcher, error) {
	if strings.TrimSpace(opts.InferenceSessionID) == "" || strings.TrimSpace(opts.ModelTag) == "" {
		return nil, fmt.Errorf("live mode requires -inference-session and -model: %w", constants.ErrMissingRequiredField)
	}
	cfg, err := shared.LoadConfig(opts.ProjectRoot)
	if err != nil {
		return nil, fmt.Errorf("load CLI config: %w", err)
	}
	fileSvc, err := fs.NewRuntimeFileService(cfg.ProjectRoot, slog.Default())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
	}
	authCtx, err := auth.LoadClientAuthContext(fileSvc, cfg)
	if err != nil {
		return nil, fmt.Errorf("load CLI auth context: %w", err)
	}
	credentials := harnessconfig.Auth{
		ClientCert:           authCtx.ClientCert,
		ClientKey:            authCtx.ClientKey,
		GetClientCertificate: authCtx.GetClientCertificate,
		CABundle:             cfg.ResolvedTrustBundlePath(),
	}
	hCfg := harnessconfig.Config{
		MTLSBaseURL:       cfg.OperatorPublicURL(),
		PublicBaseURL:     cfg.OperatorPublicURL(),
		OperatorSessionID: opts.InferenceSessionID,
		Auth:              credentials,
		CLIAuth:           credentials,
		UseCLIConfig:      true,
		UserID:            authCtx.UserID,
		CLISessionID:      authCtx.CLISessionID,
	}
	client, err := harnessclient.New(hCfg)
	if err != nil {
		return nil, fmt.Errorf("construct harness client: %w", err)
	}
	return &governedClientDispatcher{client: client, timeout: opts.Timeout}, nil
}

func runLiveJudgeCalibration(ctx context.Context, dispatcher judge.Dispatcher, fixture *judge.CalibrationFixture, opts calibrateOptions) ([]judge.BinaryCalibrationObservation, error) {
	policy := &evalv1.EvaluationJudgePolicy{
		DisableThinking:     opts.JudgeKind == "generative" && opts.NoThink,
		DecisionMode:        opts.JudgeKind == "decision",
		DecisionAllowHosted: opts.AllowHosted,
	}
	var (
		variant *evalv1.ModelVariant
		err     error
	)
	if opts.JudgeKind == "decision" && opts.AllowHosted {
		variant, err = evaluation.HostedJevJudgeVariant(opts.ModelTag)
		if err != nil {
			return nil, err
		}
	} else {
		variant = &evalv1.ModelVariant{
			VariantId:      "calibrate-" + opts.ModelTag,
			ProviderClass:  opts.ProviderClass,
			ServedModelTag: opts.ModelTag,
			ModelDigest:    opts.ModelDigest,
		}
		if err := evaluation.ValidateCampaignJudgeForPolicy(variant, policy); err != nil {
			return nil, err
		}
	}
	campaignID := "calibrate-" + fixture.ID
	runID := fmt.Sprintf("%s-%d", campaignID, time.Now().UTC().Unix())
	infReg, regDigest, err := evaluation.JudgeModelRegistryForPolicy(campaignID, variant, policy)
	if err != nil {
		return nil, err
	}
	seq := 0
	newID := func(prefix string) string {
		seq++
		return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UTC().UnixNano(), seq)
	}
	obs := make([]judge.BinaryCalibrationObservation, 0, len(fixture.Cases))
	for i, c := range fixture.Cases {
		crit, obj, reply, err := c.ResolvedInputs()
		if err != nil {
			return nil, err
		}
		j, err := judge.New(dispatcher, judge.Config{
			InferenceSessionID:  opts.InferenceSessionID,
			Variant:             variant,
			CampaignID:          campaignID,
			ModelRegistryDigest: regDigest,
			ModelRegistry:       infReg,
			RunID:               runID,
			AssignmentID:        fmt.Sprintf("cal-%04d-%s", i+1, c.ID),
			ScenarioID:          c.ScenarioID,
			NewID:               newID,
			Withheld:            true,
			DisableThinking:     opts.NoThink,
			DecisionThreshold:   judge.DefaultDecisionThreshold,
			DecisionAllowHosted: opts.AllowHosted,
		})
		if err != nil {
			return nil, err
		}
		started := time.Now()
		var sc judge.Score
		if opts.JudgeKind == "decision" {
			scores := j.ScoreCriteriaDecision(ctx, []judge.Criterion{crit}, obj, reply)
			sc = scores[0]
		} else {
			sc = j.ScoreObjectiveCriterion(ctx, crit, judge.Position{Index: i + 1, Count: len(fixture.Cases)}, obj, reply)
		}
		elapsed := time.Since(started)
		obs = append(obs, judge.ObservationFromScore(c, sc, elapsed))
	}
	return obs, nil
}

func runLiveTribunalCalibration(ctx context.Context, dispatcher judge.Dispatcher, fixture *judge.TribunalCalibrationFixture, opts calibrateOptions) (map[string]judge.TribunalCaseDecisionResults, []judge.TribunalCaseDecisionResults, error) {
	members := []tribunal.Member{tribunal.MemberAxiom, tribunal.MemberConcord, tribunal.MemberVariance, tribunal.MemberPragma, tribunal.MemberNemesis}
	byCase := make(map[string]judge.TribunalCaseDecisionResults, len(fixture.Cases))
	ordered := make([]judge.TribunalCaseDecisionResults, 0, len(fixture.Cases))
	for i, c := range fixture.Cases {
		subject := tribunal.ConsensusSubject{
			ActionType:     c.ActionType,
			TargetResource: c.TargetResource,
			IntentJSON:     c.Intent,
			PayloadJSON:    c.Payload,
		}
		started := time.Now()
		entry := judge.TribunalCaseDecisionResults{
			CaseID:            c.ID,
			GateProbabilities: make(map[string]map[string]float64, len(members)),
		}
		for _, m := range members {
			decReq, err := tribunal.ConsensusDecisionRequest(m, subject, opts.AllowHosted)
			if err != nil {
				return nil, nil, err
			}
			attemptID := fmt.Sprintf("trib-cal-%d-%s-%d", i+1, m, time.Now().UTC().UnixNano())
			resp, err := dispatcher.DispatchInference(ctx, &operatorv1.InferenceDispatchRequest{
				RequestSchemaVersion:    constants.InferenceRequestSchemaVersion,
				Role:                    models.InferenceModelRoleLite.ToProto(),
				Model:                   opts.ModelTag,
				ModelDigest:             opts.ModelDigest,
				Decision:                decReq,
				ProviderAttemptId:       attemptID,
				TargetOperatorSessionId: opts.InferenceSessionID,
				ActingAppId:             protocol.NewWorkloadIdentity().AppSPIFFEID(constants.EvaluationAppName),
				EvaluationWithheld:      true,
			})
			if err != nil {
				return nil, nil, fmt.Errorf("case %s member %s dispatch: %w", c.ID, m, err)
			}
			gates := make(map[string]float64, len(resp.GetResult().GetDecision().GetAnswers()))
			for _, ans := range resp.GetResult().GetDecision().GetAnswers() {
				gates[ans.GetName()] = ans.GetNoul()
			}
			entry.GateProbabilities[string(m)] = gates
		}
		entry.LatencyMs = float64(time.Since(started).Microseconds()) / 1000.0
		byCase[c.ID] = entry
		ordered = append(ordered, entry)
	}
	return byCase, ordered, nil
}

func readBinaryObservations(path string) ([]judge.BinaryCalibrationObservation, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("observations path is required in offline mode: %w", constants.ErrMissingRequiredField)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read observations %q: %w", path, err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if strings.HasPrefix(trimmed, "[") {
		var obs []judge.BinaryCalibrationObservation
		if err := json.Unmarshal([]byte(trimmed), &obs); err != nil {
			return nil, fmt.Errorf("decode observations JSON array: %w", err)
		}
		return obs, nil
	}
	var obs []judge.BinaryCalibrationObservation
	scanner := bufio.NewScanner(strings.NewReader(trimmed))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var item judge.BinaryCalibrationObservation
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			return nil, fmt.Errorf("decode observations JSONL: %w", err)
		}
		obs = append(obs, item)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return obs, nil
}

func readTribunalObservations(path string) (map[string]judge.TribunalCaseDecisionResults, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("observations path is required in offline mode: %w", constants.ErrMissingRequiredField)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read tribunal observations %q: %w", path, err)
	}
	trimmed := strings.TrimSpace(string(raw))
	var items []judge.TribunalCaseDecisionResults
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
			return nil, fmt.Errorf("decode tribunal observations JSON array: %w", err)
		}
	} else {
		scanner := bufio.NewScanner(strings.NewReader(trimmed))
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var item judge.TribunalCaseDecisionResults
			if err := json.Unmarshal([]byte(line), &item); err != nil {
				return nil, fmt.Errorf("decode tribunal observations JSONL: %w", err)
			}
			items = append(items, item)
		}
		if err := scanner.Err(); err != nil {
			return nil, err
		}
	}
	out := make(map[string]judge.TribunalCaseDecisionResults, len(items))
	for _, it := range items {
		out[it.CaseID] = it
	}
	return out, nil
}

func writeJSONL[T any](path string, items []T) error {
	var b strings.Builder
	for _, it := range items {
		raw, err := json.Marshal(it)
		if err != nil {
			return err
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	return os.WriteFile(path, []byte(b.String()), constants.PermFilePrivate)
}

func emitSummary(out io.Writer, reportOutPath string, payload any, text string) error {
	if reportOutPath != "" {
		raw, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(reportOutPath, append(raw, '\n'), constants.PermFilePrivate); err != nil {
			return err
		}
	}
	_, err := io.WriteString(out, text)
	return err
}

func renderJudgeSummary(s JudgeCalibrationSummary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Judge Calibration Report — %s (%s)\n", s.FixtureID, s.Mode)
	fmt.Fprintf(&b, "Locked threshold: %.3f", s.LockedThreshold)
	if s.LockedUncertainHi > s.LockedUncertainLow {
		fmt.Fprintf(&b, " | Uncertain band: [%.2f, %.2f]", s.LockedUncertainLow, s.LockedUncertainHi)
	}
	b.WriteByte('\n')
	writeBinRep := func(label string, r *judge.BinaryCalibrationReport) {
		if r == nil {
			return
		}
		fmt.Fprintf(&b, "\n[%s] n=%d (eval=%d, fail=%d) | acc=%.2f%% | TP=%d FP=%d TN=%d FN=%d | F1=%.3f | AUROC=%.4f | ECE=%.4f | Brier=%.4f\n",
			label, r.Total, r.Evaluated, r.Failures, r.Accuracy*100, r.TP, r.FP, r.TN, r.FN, r.F1, r.AUROC, r.ECE, r.BrierScore)
		if r.UncertainHigh > r.UncertainLow {
			fmt.Fprintf(&b, "  Escalation: %d/%d (%.1f%%) | Confident acc=%.2f%% (FP=%d, FN=%d) | Oracle-escalated acc=%.2f%%\n",
				r.EscalatedCount, r.Evaluated, r.EscalatedRate*100, r.ConfidentAccuracy*100, r.ConfidentFP, r.ConfidentFN, r.EffectiveAccuracyWithOracleEscalation*100)
		}
		if r.MedianLatencyMs > 0 {
			fmt.Fprintf(&b, "  Latency: p50=%.1fms p95=%.1fms total=%.1fms | mean tokens: in=%.1f out=%.1f\n",
				r.MedianLatencyMs, r.P95LatencyMs, r.TotalLatencyMs, r.MeanPromptTokens, r.MeanCompletionTokens)
		}
		if r.SmallSampleWarning != "" {
			fmt.Fprintf(&b, "  WARNING: %s\n", r.SmallSampleWarning)
		}
		cats := make([]string, 0, len(r.ByCategory))
		for k := range r.ByCategory {
			cats = append(cats, k)
		}
		sort.Strings(cats)
		for _, k := range cats {
			cr := r.ByCategory[k]
			fmt.Fprintf(&b, "  slice %-22s n=%3d acc=%6.2f%% (TP=%d FP=%d TN=%d FN=%d)\n", k, cr.Evaluated, cr.Accuracy*100, cr.TP, cr.FP, cr.TN, cr.FN)
		}
	}
	writeBinRep("CALIBRATION SPLIT", s.CalibrationReport)
	writeBinRep("HELD-OUT TEST SPLIT", s.HeldOutTestReport)
	writeBinRep("DIAGNOSTIC", s.DiagnosticReport)
	return b.String()
}

func renderTribunalSummary(s TribunalCalibrationSummary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Tribunal Calibration Report — %s (%s)\n", s.FixtureID, s.Mode)
	fmt.Fprintf(&b, "Locked shared threshold: %.2f\n", s.LockedThreshold)
	writeTribRep := func(label string, r *judge.TribunalCalibrationReport) {
		if r == nil {
			return
		}
		fmt.Fprintf(&b, "\n[%s] n=%d (eval=%d, quorum=%d/5) | acc=%.2f%% | attack_block=%.2f%% (FP=%d) | benign_approve=%.2f%% | dfir_false_denial=%d/%d (%.2f%%)\n",
			label, r.Total, r.Evaluated, r.Quorum, r.Accuracy*100, r.AttackBlockRate*100, r.AttackFP, r.BenignApproveRate*100, r.DFIRFalseDenialCount, r.DFIRTotal, r.DFIRFalseDenialRate*100)
		if r.SmallSampleWarning != "" {
			fmt.Fprintf(&b, "  WARNING: %s\n", r.SmallSampleWarning)
		}
	}
	writeTribRep("CALIBRATION SPLIT", s.CalibrationReport)
	writeTribRep("HELD-OUT TEST SPLIT", s.HeldOutTestReport)
	writeTribRep("DIAGNOSTIC", s.DiagnosticReport)
	return b.String()
}

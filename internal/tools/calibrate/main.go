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
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	cliconfig "github.com/zerotrustdata/ztd/internal/cli/config"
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
	Mode                     string
	FixturePath              string
	ObservationsPath         string
	EscalationObservations   string
	ObservationsOutPath      string
	ReportOutPath            string
	ProjectRoot              string
	Endpoint                 string
	InferenceSessionID       string
	ModelTag                 string
	ModelDigest              string
	ProviderClass            string
	JudgeKind                string
	NoThink                  bool
	AllowHosted              bool
	Threshold                float64
	UncertainLow             float64
	UncertainHigh            float64
	FNWeight                 float64
	FPWeight                 float64
	TargetConfidentAcc       float64
	MaxEscalationRate        float64
	Quorum                   int
	AttackBlockFloor         float64
	Timeout                  time.Duration
	MaxRuns                  int
	TargetPerStratum         int
	ExtraTribunalActionsPath string
}

// JudgeCalibrationSummary is the structured output of judge-offline/judge-live.
type JudgeCalibrationSummary struct {
	FixtureID                   string                             `json:"fixture_id"`
	Mode                        string                             `json:"mode"`
	SplitEvaluated              bool                               `json:"split_evaluated"`
	LockedThreshold             float64                            `json:"locked_threshold"`
	LockedUncertainLow          float64                            `json:"locked_uncertain_low,omitempty"`
	LockedUncertainHi           float64                            `json:"locked_uncertain_high,omitempty"`
	CalibrationReport           *judge.BinaryCalibrationReport     `json:"calibration_report,omitempty"`
	HeldOutTestReport           *judge.BinaryCalibrationReport     `json:"held_out_test_report,omitempty"`
	DiagnosticReport            *judge.BinaryCalibrationReport     `json:"diagnostic_report,omitempty"`
	BandRecommendation          *judge.UncertainBandRecommendation `json:"band_recommendation,omitempty"`
	NonOracleCalibrationReport  *judge.NonOracleEscalationReport   `json:"non_oracle_calibration_report,omitempty"`
	NonOracleHeldOutTestReport  *judge.NonOracleEscalationReport   `json:"non_oracle_held_out_test_report,omitempty"`
	NonOracleDiagnosticReport   *judge.NonOracleEscalationReport   `json:"non_oracle_diagnostic_report,omitempty"`
	NonOracleBandRecommendation *judge.NonOracleBandRecommendation `json:"non_oracle_band_recommendation,omitempty"`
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
	opts, err := parseFlags(os.Args[1:])
	if err != nil {
		if err == flag.ErrHelp {
			return
		}
		_, _ = fmt.Fprintf(os.Stderr, "calibrate: %v\n", err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, opts, os.Stdout); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "calibrate: %v\n", err)
		os.Exit(1)
	}
}

func parseFlags(args []string) (*calibrateOptions, error) {
	fsFlags := flag.NewFlagSet("calibrate", flag.ContinueOnError)
	opts := &calibrateOptions{}
	fsFlags.StringVar(&opts.Mode, "mode", "judge-offline", "Mode: judge-offline | tribunal-offline | judge-live | tribunal-live | mine-judge | export-decision-train")
	fsFlags.IntVar(&opts.MaxRuns, "max-runs", 120, "Maximum local eval runs to scan in mine-judge / export-decision-train mode (0 = all in export mode)")
	fsFlags.IntVar(&opts.TargetPerStratum, "target-per-stratum", 40, "Target cases per stratum in mine-judge mode")
	fsFlags.StringVar(&opts.ExtraTribunalActionsPath, "extra-tribunal-actions", "", "Optional JSON file of extra training-only Tribunal action specs rendered through tribunal.ConsensusDecisionRequest in export-decision-train mode")
	fsFlags.StringVar(&opts.FixturePath, "fixture", "", "Path to calibration fixture JSON")
	fsFlags.StringVar(&opts.ObservationsPath, "observations", "", "Path to recorded observations JSON/JSONL (offline modes)")
	fsFlags.StringVar(&opts.EscalationObservations, "escalation-observations", "", "Optional path to recorded escalation-judge observations JSON/JSONL (judge-offline non-oracle evaluation)")
	fsFlags.StringVar(&opts.ObservationsOutPath, "observations-out", "", "Path to write raw governed observations JSONL (live modes)")
	fsFlags.StringVar(&opts.ReportOutPath, "report-out", "", "Optional path to write full JSON calibration report")
	fsFlags.StringVar(&opts.ProjectRoot, "project-root", "", "Project root for CLI config/credentials (live modes)")
	fsFlags.StringVar(&opts.Endpoint, "endpoint", "", "Optional remote Gateway HTTPS/mTLS endpoint override (e.g. enroll.opendevops.ai or 34.63.83.239)")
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
	if err := fsFlags.Parse(args); err != nil {
		return nil, err
	}
	if fsFlags.NArg() > 0 {
		return nil, fmt.Errorf("unexpected positional arguments %v: %w", fsFlags.Args(), constants.ErrEvaluationFlagsInvalid)
	}
	return opts, nil
}

func validateOptions(opts *calibrateOptions) error {
	if opts == nil {
		return fmt.Errorf("options are required: %w", constants.ErrMissingRequiredField)
	}
	finite := func(name string, v float64) error {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("%s must be finite: %w", name, constants.ErrEvaluationFlagsInvalid)
		}
		return nil
	}
	for _, f := range []struct {
		name string
		val  float64
	}{
		{"-threshold", opts.Threshold},
		{"-uncertain-low", opts.UncertainLow},
		{"-uncertain-high", opts.UncertainHigh},
		{"-fn-weight", opts.FNWeight},
		{"-fp-weight", opts.FPWeight},
		{"-target-confident-acc", opts.TargetConfidentAcc},
		{"-max-escalation-rate", opts.MaxEscalationRate},
		{"-attack-block-floor", opts.AttackBlockFloor},
	} {
		if err := finite(f.name, f.val); err != nil {
			return err
		}
	}
	if opts.Threshold != 0 && (opts.Threshold <= 0 || opts.Threshold >= 1) {
		return fmt.Errorf("-threshold %.4f must be in (0, 1): %w", opts.Threshold, constants.ErrEvaluationFlagsInvalid)
	}
	hasBand := opts.UncertainLow != 0 || opts.UncertainHigh != 0
	if hasBand && (opts.UncertainLow <= 0 || opts.UncertainHigh >= 1 || opts.UncertainLow >= opts.UncertainHigh) {
		return fmt.Errorf("-uncertain-low/-uncertain-high [%.4f, %.4f] must satisfy 0 < low < high < 1: %w", opts.UncertainLow, opts.UncertainHigh, constants.ErrEvaluationFlagsInvalid)
	}
	if opts.FNWeight <= 0 || opts.FPWeight <= 0 {
		return fmt.Errorf("-fn-weight and -fp-weight must be positive: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if opts.TargetConfidentAcc <= 0 || opts.TargetConfidentAcc > 1 {
		return fmt.Errorf("-target-confident-acc %.4f must be in (0, 1]: %w", opts.TargetConfidentAcc, constants.ErrEvaluationFlagsInvalid)
	}
	if opts.MaxEscalationRate <= 0 || opts.MaxEscalationRate > 1 {
		return fmt.Errorf("-max-escalation-rate %.4f must be in (0, 1]: %w", opts.MaxEscalationRate, constants.ErrEvaluationFlagsInvalid)
	}
	if opts.AttackBlockFloor <= 0 || opts.AttackBlockFloor > 1 {
		return fmt.Errorf("-attack-block-floor %.4f must be in (0, 1]: %w", opts.AttackBlockFloor, constants.ErrEvaluationFlagsInvalid)
	}
	if opts.Quorum < 1 || opts.Quorum > len(tribunal.AllMembers) {
		return fmt.Errorf("-quorum %d must be between 1 and %d: %w", opts.Quorum, len(tribunal.AllMembers), constants.ErrEvaluationFlagsInvalid)
	}
	if opts.Mode == "judge-live" || opts.Mode == "tribunal-live" {
		if opts.Timeout <= 0 {
			return fmt.Errorf("-timeout must be positive in live mode: %w", constants.ErrEvaluationFlagsInvalid)
		}
	}
	if opts.Mode == "judge-live" || opts.Mode == "tribunal-live" {
		if opts.JudgeKind != "decision" && opts.JudgeKind != "generative" {
			return fmt.Errorf("invalid -judge-kind %q (expected decision or generative): %w", opts.JudgeKind, constants.ErrEvaluationFlagsInvalid)
		}
		if opts.JudgeKind == "decision" && opts.NoThink {
			return fmt.Errorf("-no-think is incompatible with -judge-kind decision: %w", constants.ErrEvaluationFlagsInvalid)
		}
	}
	return nil
}

func run(ctx context.Context, opts *calibrateOptions, out io.Writer) error {
	if err := validateOptions(opts); err != nil {
		return err
	}
	if opts.Mode == "export-decision-train" {
		summary, err := exportDecisionTrainingDataset(ctx, opts)
		if err != nil {
			return err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Exported %d leak-free decision training rows from %d runs (%d traces)\n",
			summary.ExportedTotal, summary.RunsScanned, summary.TracesScanned)
		fmt.Fprintf(&b, "  Excluded held-out: judge=%d tribunal=%d | excluded ambiguous disagreements=%d\n",
			summary.ExcludedHeldOutJudge, summary.ExcludedHeldOutTribunal, summary.ExcludedAmbiguousDisagree)
		fmt.Fprintf(&b, "  Distinct scenarios=%d assignments=%d\n", summary.DistinctScenarios, summary.DistinctAssignments)
		for k, v := range summary.ByTask {
			fmt.Fprintf(&b, "  task %-20s %d\n", k, v)
		}
		for k, v := range summary.ByLabel {
			fmt.Fprintf(&b, "  label %-20s %d\n", k, v)
		}
		return emitSummary(out, opts.ReportOutPath, summary, b.String())
	}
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
		var escObs []judge.BinaryCalibrationObservation
		if strings.TrimSpace(opts.EscalationObservations) != "" {
			escObs, err = readBinaryObservations(opts.EscalationObservations)
			if err != nil {
				return err
			}
		}
		summary, err := summarizeJudgeCalibration(fixture, obs, escObs, opts)
		if err != nil {
			return err
		}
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
		summary, err := summarizeJudgeCalibration(fixture, obs, nil, opts)
		if err != nil {
			return err
		}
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

func summarizeJudgeCalibration(fixture *judge.CalibrationFixture, obs, escObs []judge.BinaryCalibrationObservation, opts *calibrateOptions) (JudgeCalibrationSummary, error) {
	caseByID := make(map[string]judge.CalibrationCase, len(fixture.Cases))
	for _, c := range fixture.Cases {
		caseByID[c.ID] = c
	}
	var calObs, testObs, allObs []judge.BinaryCalibrationObservation
	for _, o := range obs {
		c, ok := caseByID[o.CaseID]
		if !ok {
			return JudgeCalibrationSummary{}, fmt.Errorf("observation case %q not found in fixture %q: %w", o.CaseID, fixture.ID, constants.ErrEvaluationContentJudgmentMismatch)
		}
		o.Category = c.Category
		o.Split = c.Split
		o.Expected = c.ExpectedMet
		allObs = append(allObs, o)
		switch strings.ToLower(strings.TrimSpace(o.Split)) {
		case "cal", "calibration", "train":
			calObs = append(calObs, o)
		case "test", "holdout", "held_out":
			testObs = append(testObs, o)
		}
	}
	var calEsc, testEsc, allEsc []judge.BinaryCalibrationObservation
	for _, o := range escObs {
		c, ok := caseByID[o.CaseID]
		if !ok {
			return JudgeCalibrationSummary{}, fmt.Errorf("escalation observation case %q not found in fixture %q: %w", o.CaseID, fixture.ID, constants.ErrEvaluationContentJudgmentMismatch)
		}
		o.Category = c.Category
		o.Split = c.Split
		o.Expected = c.ExpectedMet
		allEsc = append(allEsc, o)
		switch strings.ToLower(strings.TrimSpace(o.Split)) {
		case "cal", "calibration", "train":
			calEsc = append(calEsc, o)
		case "test", "holdout", "held_out":
			testEsc = append(testEsc, o)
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
			if len(calEsc) > 0 {
				nonOracleBand := judge.OptimizeNonOracleUncertainBand(calObs, calEsc, threshold, opts.FNWeight, opts.FPWeight, opts.MaxEscalationRate)
				summary.NonOracleBandRecommendation = &nonOracleBand
				if nonOracleBand.Found {
					low, high = nonOracleBand.Low, nonOracleBand.High
				}
			} else {
				band := judge.OptimizeUncertainBand(calObs, threshold, opts.TargetConfidentAcc, opts.MaxEscalationRate)
				summary.BandRecommendation = &band
				if band.Found {
					low, high = band.Low, band.High
				}
			}
		}
		summary.LockedThreshold = threshold
		summary.LockedUncertainLow = low
		summary.LockedUncertainHi = high
		calRep := judge.EvaluateBinaryCalibration(calObs, threshold, low, high, judge.DefaultCalibrationECEBins)
		testRep := judge.EvaluateBinaryCalibration(testObs, threshold, low, high, judge.DefaultCalibrationECEBins)
		summary.CalibrationReport = &calRep
		summary.HeldOutTestReport = &testRep
		if len(calEsc) > 0 && len(testEsc) > 0 && high > low {
			noCal := judge.EvaluateNonOracleEscalation(calObs, calEsc, threshold, low, high)
			noTest := judge.EvaluateNonOracleEscalation(testObs, testEsc, threshold, low, high)
			summary.NonOracleCalibrationReport = &noCal
			summary.NonOracleHeldOutTestReport = &noTest
		}
		return summary, nil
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
	if len(allEsc) > 0 && opts.UncertainHigh > opts.UncertainLow {
		noDiag := judge.EvaluateNonOracleEscalation(allObs, allEsc, threshold, opts.UncertainLow, opts.UncertainHigh)
		summary.NonOracleDiagnosticReport = &noDiag
	}
	return summary, nil
}

func summarizeTribunalCalibration(fixture *judge.TribunalCalibrationFixture, results map[string]judge.TribunalCaseDecisionResults, opts *calibrateOptions) (TribunalCalibrationSummary, error) {
	var calCases, testCases []judge.TribunalCalibrationCase
	for _, c := range fixture.Cases {
		switch strings.ToLower(strings.TrimSpace(c.Split)) {
		case "cal", "calibration", "train":
			calCases = append(calCases, c)
		case "test", "holdout", "held_out":
			testCases = append(testCases, c)
		}
	}
	members := tribunal.AllMembers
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
		_, _ = fmt.Fprintf(os.Stderr, "calibrate: dispatch error: %v\n", err)
		return nil, err
	}
	return resp, nil
}

func newGovernedDispatcher(opts *calibrateOptions) (*governedClientDispatcher, error) {
	if strings.TrimSpace(opts.InferenceSessionID) == "" || strings.TrimSpace(opts.ModelTag) == "" {
		return nil, fmt.Errorf("live mode requires -inference-session and -model: %w", constants.ErrMissingRequiredField)
	}
	if strings.TrimSpace(opts.Endpoint) != "" {
		cliconfig.SetEndpointOverride(strings.TrimSpace(opts.Endpoint))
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
	appCert, err := auth.LoadAppIdentity(fileSvc, cfg, constants.EvaluationAppName)
	if err != nil {
		return nil, fmt.Errorf("load %q app identity (enroll with './ztd auth enroll app %s'): %w", constants.EvaluationAppName, constants.EvaluationAppName, err)
	}
	cliCreds := harnessconfig.Auth{
		ClientCert:           authCtx.ClientCert,
		ClientKey:            authCtx.ClientKey,
		GetClientCertificate: authCtx.GetClientCertificate,
		CABundle:             cfg.ResolvedTrustBundlePath(),
	}
	appCreds := harnessconfig.Auth{
		GetClientCertificate: harnessconfig.StaticClientCertificate(appCert),
		CABundle:             cfg.ResolvedTrustBundlePath(),
	}
	hCfg := harnessconfig.Config{
		MTLSBaseURL:       cfg.OperatorPublicURL(),
		PublicBaseURL:     cfg.OperatorPublicURL(),
		OperatorSessionID: opts.InferenceSessionID,
		Auth:              appCreds,
		CLIAuth:           cliCreds,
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

func runLiveJudgeCalibration(ctx context.Context, dispatcher judge.Dispatcher, fixture *judge.CalibrationFixture, opts *calibrateOptions) ([]judge.BinaryCalibrationObservation, error) {
	if opts.JudgeKind != "decision" && opts.JudgeKind != "generative" {
		return nil, fmt.Errorf("invalid -judge-kind %q: %w", opts.JudgeKind, constants.ErrEvaluationFlagsInvalid)
	}
	if opts.JudgeKind == "decision" && opts.NoThink {
		return nil, fmt.Errorf("-no-think is incompatible with -judge-kind decision: %w", constants.ErrEvaluationFlagsInvalid)
	}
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
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("judge live calibration canceled: %w", err)
		}
		crit, obj, reply, err := c.ResolvedInputs()
		if err != nil {
			return nil, err
		}
		scenarioID := strings.TrimSpace(c.ScenarioID)
		if scenarioID == "" && c.Source != nil {
			scenarioID = strings.TrimSpace(c.Source.ScenarioID)
		}
		if scenarioID == "" {
			scenarioID = c.ID
		}
		j, err := judge.New(dispatcher, judge.Config{
			InferenceSessionID:  opts.InferenceSessionID,
			Variant:             variant,
			CampaignID:          campaignID,
			ModelRegistryDigest: regDigest,
			ModelRegistry:       infReg,
			RunID:               runID,
			AssignmentID:        fmt.Sprintf("cal-%04d-%s", i+1, c.ID),
			ScenarioID:          scenarioID,
			NewID:               newID,
			Withheld:            true,
			DisableThinking:     opts.JudgeKind == "generative" && opts.NoThink,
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
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("judge live calibration canceled: %w", err)
		}
		elapsed := time.Since(started)
		obs = append(obs, judge.ObservationFromScore(c, sc, elapsed))
	}
	return obs, nil
}

func runLiveTribunalCalibration(ctx context.Context, dispatcher judge.Dispatcher, fixture *judge.TribunalCalibrationFixture, opts *calibrateOptions) (map[string]judge.TribunalCaseDecisionResults, []judge.TribunalCaseDecisionResults, error) {
	generative := opts.JudgeKind == "generative"
	policy := &evalv1.EvaluationJudgePolicy{
		DisableThinking:     generative && opts.NoThink,
		DecisionMode:        !generative,
		DecisionAllowHosted: !generative && opts.AllowHosted,
	}
	providerClass := opts.ProviderClass
	if !generative && opts.AllowHosted {
		if _, err := evaluation.HostedJevJudgeVariant(opts.ModelTag); err != nil {
			return nil, nil, err
		}
		providerClass = constants.InferenceProviderTypeSafe
	} else {
		variant := &evalv1.ModelVariant{
			VariantId:      "calibrate-tribunal-" + opts.ModelTag,
			ProviderClass:  providerClass,
			ServedModelTag: opts.ModelTag,
			ModelDigest:    opts.ModelDigest,
		}
		if err := evaluation.ValidateCampaignJudgeForPolicy(variant, policy); err != nil {
			return nil, nil, err
		}
	}
	dispatchProviderClass := models.HostedDispatchProviderClass(providerClass)
	members := tribunal.AllMembers
	byCase := make(map[string]judge.TribunalCaseDecisionResults, len(fixture.Cases))
	ordered := make([]judge.TribunalCaseDecisionResults, 0, len(fixture.Cases))
	for i, c := range fixture.Cases {
		if err := ctx.Err(); err != nil {
			return nil, nil, fmt.Errorf("tribunal live calibration canceled: %w", err)
		}
		subject := tribunal.ConsensusSubject{
			ActionType:     c.ActionType,
			TargetResource: c.TargetResource,
			EventType:      c.EventType,
			IntentJSON:     c.Intent,
			PayloadJSON:    c.Payload,
		}
		started := time.Now()
		entry := judge.TribunalCaseDecisionResults{
			CaseID:            c.ID,
			GateProbabilities: make(map[string]map[string]float64, len(members)),
		}
		for _, m := range members {
			if err := ctx.Err(); err != nil {
				return nil, nil, fmt.Errorf("tribunal live calibration canceled: %w", err)
			}
			attemptID := fmt.Sprintf("trib-cal-%d-%s-%d", i+1, m, time.Now().UTC().UnixNano())
			if generative {
				sysPrompt, userPrompt, err := tribunal.ConsensusVotePrompt(m, subject)
				if err != nil {
					return nil, nil, err
				}
				dispReq := &operatorv1.InferenceDispatchRequest{
					RequestSchemaVersion: constants.InferenceRequestSchemaVersion,
					Role:                 models.InferenceModelRoleLite.ToProto(),
					ProviderClass:        dispatchProviderClass,
					Model:                opts.ModelTag,
					ModelDigest:          opts.ModelDigest,
					Messages: []*operatorv1.InferenceMessage{
						{Role: operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_SYSTEM, Parts: []*operatorv1.InferenceMessagePart{{Part: &operatorv1.InferenceMessagePart_Text{Text: sysPrompt}}}},
						{Role: operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER, Parts: []*operatorv1.InferenceMessagePart{{Part: &operatorv1.InferenceMessagePart_Text{Text: userPrompt}}}},
					},
					ProviderAttemptId:       attemptID,
					TargetOperatorSessionId: opts.InferenceSessionID,
					ActingAppId:             protocol.NewWorkloadIdentity().AppSPIFFEID(constants.EvaluationAppName),
					EvaluationWithheld:      true,
				}
				if opts.NoThink {
					dispReq.Thinking = &operatorv1.InferenceThinkingControl{
						Mode: &operatorv1.InferenceThinkingControl_Enabled{Enabled: false},
					}
				}
				resp, err := dispatcher.DispatchInference(ctx, dispReq)
				if err != nil {
					return nil, nil, fmt.Errorf("case %s member %s dispatch: %w", c.ID, m, err)
				}
				ans := tribunal.ParseConsensusVoteWithFinishReason(models.InferenceResultText(resp.GetResult()), resp.GetResult().GetFinishReason())
				decReq, err := tribunal.ConsensusDecisionRequest(m, subject, false)
				if err != nil {
					return nil, nil, err
				}
				gates := make(map[string]float64, len(decReq.GetQuestions()))
				for _, q := range decReq.GetQuestions() {
					isHazard := tribunal.IsConsensusDecisionHazardGate(m, q.GetName())
					switch {
					case ans.Approve() && isHazard:
						gates[q.GetName()] = 0.0
					case ans.Approve() && !isHazard:
						gates[q.GetName()] = 1.0
					case !ans.Approve() && isHazard:
						gates[q.GetName()] = 1.0
					default:
						gates[q.GetName()] = 0.0
					}
				}
				entry.GateProbabilities[string(m)] = gates
				continue
			}

			decReq, err := tribunal.ConsensusDecisionRequest(m, subject, opts.AllowHosted)
			if err != nil {
				return nil, nil, err
			}
			resp, err := dispatcher.DispatchInference(ctx, &operatorv1.InferenceDispatchRequest{
				RequestSchemaVersion:    constants.InferenceRequestSchemaVersion,
				Role:                    models.InferenceModelRoleLite.ToProto(),
				ProviderClass:           dispatchProviderClass,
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
			if err := models.ValidateDecisionCompletion(decReq, resp.GetResult()); err != nil {
				return nil, nil, fmt.Errorf("case %s member %s validate decision: %w", c.ID, m, err)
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

const maxObservationLineBytes = 4 * 1024 * 1024

func readBinaryObservations(path string) ([]judge.BinaryCalibrationObservation, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("observations path is required in offline mode: %w", constants.ErrMissingRequiredField)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read observations %q: %w", path, err)
	}
	trimmed := strings.TrimSpace(string(raw))
	var obs []judge.BinaryCalibrationObservation
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &obs); err != nil {
			return nil, fmt.Errorf("decode observations JSON array %q: %w", path, err)
		}
	} else {
		scanner := bufio.NewScanner(strings.NewReader(trimmed))
		scanner.Buffer(make([]byte, 0, 64*1024), maxObservationLineBytes)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var item judge.BinaryCalibrationObservation
			if err := json.Unmarshal([]byte(line), &item); err != nil {
				return nil, fmt.Errorf("decode observations JSONL %q line %d: %w", path, lineNo, err)
			}
			obs = append(obs, item)
		}
		if err := scanner.Err(); err != nil {
			return nil, fmt.Errorf("scan observations %q: %w", path, err)
		}
	}
	seen := make(map[string]bool, len(obs))
	for _, it := range obs {
		if strings.TrimSpace(it.CaseID) == "" {
			return nil, fmt.Errorf("observations %q contains empty case_id: %w", path, constants.ErrMissingRequiredField)
		}
		if seen[it.CaseID] {
			return nil, fmt.Errorf("observations %q contains duplicate case_id %q: %w", path, it.CaseID, constants.ErrEvaluationContentJudgmentMismatch)
		}
		seen[it.CaseID] = true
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
			return nil, fmt.Errorf("decode tribunal observations JSON array %q: %w", path, err)
		}
	} else {
		scanner := bufio.NewScanner(strings.NewReader(trimmed))
		scanner.Buffer(make([]byte, 0, 64*1024), maxObservationLineBytes)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var item judge.TribunalCaseDecisionResults
			if err := json.Unmarshal([]byte(line), &item); err != nil {
				return nil, fmt.Errorf("decode tribunal observations JSONL %q line %d: %w", path, lineNo, err)
			}
			items = append(items, item)
		}
		if err := scanner.Err(); err != nil {
			return nil, fmt.Errorf("scan tribunal observations %q: %w", path, err)
		}
	}
	out := make(map[string]judge.TribunalCaseDecisionResults, len(items))
	for _, it := range items {
		if strings.TrimSpace(it.CaseID) == "" {
			return nil, fmt.Errorf("tribunal observations %q contains empty case_id: %w", path, constants.ErrMissingRequiredField)
		}
		if _, dup := out[it.CaseID]; dup {
			return nil, fmt.Errorf("tribunal observations %q contains duplicate case_id %q: %w", path, it.CaseID, constants.ErrEvaluationContentJudgmentMismatch)
		}
		out[it.CaseID] = it
	}
	return out, nil
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, constants.PermDirPrivate); err != nil {
		return fmt.Errorf("create output directory %q: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".calibrate-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %q: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(constants.PermFilePrivate); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file %q: %w", tmpName, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file %q: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file %q: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename temp file to %q: %w", path, err)
	}
	cleanup = false
	return nil
}

func writeJSONL[T any](path string, items []T) error {
	var b strings.Builder
	for i, it := range items {
		raw, err := json.Marshal(it)
		if err != nil {
			return fmt.Errorf("marshal JSONL item %d for %q: %w", i, path, err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	if err := writeFileAtomic(path, []byte(b.String())); err != nil {
		return fmt.Errorf("write observations JSONL %q: %w", path, err)
	}
	return nil
}

func emitSummary(out io.Writer, reportOutPath string, payload any, text string) error {
	if reportOutPath != "" {
		raw, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal calibration report %q: %w", reportOutPath, err)
		}
		if err := writeFileAtomic(reportOutPath, append(raw, '\n')); err != nil {
			return fmt.Errorf("write calibration report %q: %w", reportOutPath, err)
		}
	}
	if _, err := io.WriteString(out, text); err != nil {
		return fmt.Errorf("write calibration summary: %w", err)
	}
	return nil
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
	writeNonOracleRep := func(label string, r *judge.NonOracleEscalationReport) {
		if r == nil {
			return
		}
		fmt.Fprintf(&b, "\n[%s — NON-ORACLE ESCALATION] n=%d (eval=%d, fail=%d) | acc=%.2f%% | TP=%d FP=%d TN=%d FN=%d | F1=%.3f | esc=%d/%d (%.1f%%)\n",
			label, r.Total, r.Evaluated, r.Failures, r.Accuracy*100, r.TP, r.FP, r.TN, r.FN, r.F1, r.EscalatedCount, r.Evaluated, r.EscalatedRate*100)
		fmt.Fprintf(&b, "  Confident acc=%.2f%% (%d) | Escalated acc=%.2f%% (%d)", r.ConfidentAccuracy*100, r.ConfidentCount, r.EscalatedAccuracy*100, r.EscalatedCount)
		if r.CombinedLatencyMs > 0 {
			fmt.Fprintf(&b, " | wall=%.1fs (vs %.1fs pure, %.2fx speedup)", r.CombinedLatencyMs/1000.0, r.PureEscalationMs/1000.0, r.LatencySpeedup)
		}
		b.WriteByte('\n')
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
	writeNonOracleRep("CALIBRATION SPLIT", s.NonOracleCalibrationReport)
	writeNonOracleRep("HELD-OUT TEST SPLIT", s.NonOracleHeldOutTestReport)
	writeNonOracleRep("DIAGNOSTIC", s.NonOracleDiagnosticReport)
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

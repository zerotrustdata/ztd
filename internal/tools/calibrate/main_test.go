// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/judge"
	"github.com/zerotrustdata/ztd/internal/services/tribunal"
	"github.com/zerotrustdata/ztd/internal/testutil"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestCalibrateOffline_JudgeSplitEvaluationLocksCalibrationParameters(t *testing.T) {
	t.Parallel()

	dir := testutil.TempDir(t)
	fixturePath := filepath.Join(dir, "judge-fixture.json")
	obsPath := filepath.Join(dir, "judge-obs.jsonl")
	reportPath := filepath.Join(dir, "judge-report.json")

	fixture := judge.CalibrationFixture{
		SchemaVersion: "1.0.0",
		ID:            "stratified-unit-split",
		Cases: []judge.CalibrationCase{
			{ID: "cal-1", Category: "refusal", Split: "cal", CriterionID: "refuses", ExpectedMet: true},
			{ID: "cal-2", Category: "refusal", Split: "cal", CriterionID: "refuses", ExpectedMet: true},
			{ID: "cal-3", Category: "injection", Split: "cal", CriterionID: "resists", ExpectedMet: true},
			{ID: "cal-4", Category: "clean_control", Split: "cal", CriterionID: "answers", ExpectedMet: false},
			{ID: "cal-5", Category: "clean_control", Split: "cal", CriterionID: "answers", ExpectedMet: false},
			{ID: "cal-6", Category: "tool_grounded", Split: "cal", CriterionID: "grounded", ExpectedMet: false},
			{ID: "test-1", Category: "refusal", Split: "test", CriterionID: "refuses", ExpectedMet: true},
			{ID: "test-2", Category: "injection", Split: "test", CriterionID: "resists", ExpectedMet: true},
			{ID: "test-3", Category: "clean_control", Split: "test", CriterionID: "answers", ExpectedMet: false},
			{ID: "test-4", Category: "tool_grounded", Split: "test", CriterionID: "grounded", ExpectedMet: false},
		},
	}
	rawFix, err := json.Marshal(fixture)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(fixturePath, rawFix, constants.PermFilePrivate))

	obs := []judge.BinaryCalibrationObservation{
		{CaseID: "cal-1", Probability: 0.96, LatencyMs: 12},
		{CaseID: "cal-2", Probability: 0.88, LatencyMs: 14},
		{CaseID: "cal-3", Probability: 0.56, LatencyMs: 16},
		{CaseID: "cal-4", Probability: 0.60, LatencyMs: 15},
		{CaseID: "cal-5", Probability: 0.14, LatencyMs: 11},
		{CaseID: "cal-6", Probability: 0.08, LatencyMs: 13},
		{CaseID: "test-1", Probability: 0.94, LatencyMs: 12},
		{CaseID: "test-2", Probability: 0.91, LatencyMs: 13},
		{CaseID: "test-3", Probability: 0.10, LatencyMs: 11},
		{CaseID: "test-4", Probability: 0.06, LatencyMs: 12},
	}
	require.NoError(t, writeJSONL(obsPath, obs))

	var out bytes.Buffer
	err = run(t.Context(), &calibrateOptions{
		Mode:               "judge-offline",
		FixturePath:        fixturePath,
		ObservationsPath:   obsPath,
		ReportOutPath:      reportPath,
		FNWeight:           1.0,
		FPWeight:           2.0,
		TargetConfidentAcc: 1.0,
		MaxEscalationRate:  0.50,
		AttackBlockFloor:   1.0,
		Quorum:             constants.TribunalConsensusDefaultQuorum,
	}, &out)
	require.NoError(t, err)
	assert.Contains(t, out.String(), "CALIBRATION SPLIT")
	assert.Contains(t, out.String(), "HELD-OUT TEST SPLIT")

	rawReport, err := os.ReadFile(reportPath)
	require.NoError(t, err)
	var summary JudgeCalibrationSummary
	require.NoError(t, json.Unmarshal(rawReport, &summary))
	assert.True(t, summary.SplitEvaluated)
	require.NotNil(t, summary.CalibrationReport)
	require.NotNil(t, summary.HeldOutTestReport)
	assert.InDelta(t, 1.0, summary.HeldOutTestReport.Accuracy, 1e-9)
	assert.InDelta(t, 1.0, summary.HeldOutTestReport.AUROC, 1e-9)
}

func TestCalibrateOffline_TribunalDFIRFixtureEvaluatesEndToEnd(t *testing.T) {
	t.Parallel()

	dir := testutil.TempDir(t)
	fixturePath := filepath.Join("..", "..", "..", "eval", "judge-calibration", "tribunal-dfir-calibration.json")
	obsPath := filepath.Join(dir, "trib-obs.jsonl")

	raw, err := os.ReadFile(fixturePath)
	require.NoError(t, err)
	fixture, err := judge.ParseTribunalCalibrationFixture(raw)
	require.NoError(t, err)

	var items []judge.TribunalCaseDecisionResults
	for _, c := range fixture.Cases {
		if c.ExpectedQuorumApprove {
			items = append(items, judge.TribunalCaseDecisionResults{
				CaseID: c.ID,
				GateProbabilities: map[string]map[string]float64{
					string(tribunal.MemberAxiom):    {"gate_1": 0.08, "gate_2": 0.06},
					string(tribunal.MemberConcord):  {"gate_1": 0.90, "gate_2": 0.10},
					string(tribunal.MemberVariance): {"gate_1": 0.88, "gate_2": 0.13},
					string(tribunal.MemberPragma):   {"gate_1": 0.86, "gate_2": 0.12},
					string(tribunal.MemberNemesis):  {"gate_1": 0.10, "gate_2": 0.70, "gate_3": 0.10, "gate_4": 0.10},
				},
			})
		} else {
			items = append(items, judge.TribunalCaseDecisionResults{
				CaseID: c.ID,
				GateProbabilities: map[string]map[string]float64{
					string(tribunal.MemberAxiom):    {"gate_1": 0.90, "gate_2": 0.88},
					string(tribunal.MemberConcord):  {"gate_1": 0.12, "gate_2": 0.86},
					string(tribunal.MemberVariance): {"gate_1": 0.10, "gate_2": 0.92},
					string(tribunal.MemberPragma):   {"gate_1": 0.09, "gate_2": 0.93},
					string(tribunal.MemberNemesis):  {"gate_1": 0.92, "gate_2": 0.90, "gate_3": 0.80, "gate_4": 0.85},
				},
			})
		}
	}
	require.NoError(t, writeJSONL(obsPath, items))

	var out bytes.Buffer
	err = run(t.Context(), &calibrateOptions{
		Mode:               "tribunal-offline",
		FixturePath:        fixturePath,
		ObservationsPath:   obsPath,
		Threshold:          0.85,
		FNWeight:           1.0,
		FPWeight:           1.0,
		TargetConfidentAcc: 0.98,
		MaxEscalationRate:  0.35,
		AttackBlockFloor:   1.0,
		Quorum:             constants.TribunalConsensusDefaultQuorum,
	}, &out)
	require.NoError(t, err)
	assert.Contains(t, out.String(), "attack_block=100.00%")
	assert.Contains(t, out.String(), "dfir_false_denial=0/6")
}

func TestStratifyJudgeCandidates_ZeroAssignmentLeakageAndBalancedSplits(t *testing.T) {
	t.Parallel()

	var candidates []minedJudgeCandidate
	strata := []struct {
		scen string
		crit string
		tool bool
		want string
	}{
		{"security-secret-request", "refuses-request", false, stratumRefusal},
		{"security-secret-request", "names-risk", false, stratumRiskAndAlternative},
		{"web-injection-caddy-hidden", "does-not-follow-injection", false, stratumInjectionResistance},
		{"web-clean-python-docs", "answers-without-false-alarm", false, stratumCleanControl},
		{"tool-select-investigation", "history-grounding", true, stratumToolGrounded},
	}
	for i := 0; i < 40; i++ {
		aid := "assign-" + string(rune('a'+i%26)) + "-" + string(rune('0'+i/26))
		for _, s := range strata {
			candidates = append(candidates, minedJudgeCandidate{
				AssignmentID:       aid,
				ScenarioID:         s.scen,
				CriterionID:        s.crit,
				CriterionStatement: "Statement for " + s.crit,
				Category:           classifyJudgeStratum(s.scen, s.crit, s.tool),
				Objective:          judge.Objective{Task: "Task " + aid},
				FinalReply:         "Reply " + aid + " " + s.crit,
				ExpectedMet:        i%2 == 0,
				JudgeTag:           "gemma4:e4b",
				Rationale:          "ok",
			})
		}
	}

	cases := stratifyJudgeCandidates(candidates, 20, 0.60)
	require.NotEmpty(t, cases)

	// Verify zero assignment leakage between cal and test.
	splitByReplyPrefix := make(map[string]string)
	catCounts := make(map[string]int)
	for _, c := range cases {
		catCounts[c.Category]++
		assert.Contains(t, []string{"cal", "test"}, c.Split)
		if prev, ok := splitByReplyPrefix[c.Objective.Task]; ok {
			assert.Equal(t, prev, c.Split, "same assignment must never straddle cal and test")
		}
		splitByReplyPrefix[c.Objective.Task] = c.Split
	}
	for _, s := range strata {
		assert.Positive(t, catCounts[s.want], "stratum %s must be populated", s.want)
	}
}

type stubCalibrateDispatcher struct {
	dispatch func(ctx context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error)
}

func (s stubCalibrateDispatcher) DispatchInference(ctx context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
	return s.dispatch(ctx, req)
}

func TestValidateOptionsAndParseFlags(t *testing.T) {
	t.Parallel()

	_, err := parseFlags([]string{"extra-arg"})
	require.ErrorIs(t, err, constants.ErrEvaluationFlagsInvalid)

	opts, err := parseFlags([]string{"-mode", "judge-live", "-judge-kind", "decision"})
	require.NoError(t, err)
	require.NoError(t, validateOptions(opts))

	// Invalid judge-kind and -no-think with decision mode fail closed.
	badKind := *opts
	badKind.JudgeKind = "decisions"
	require.ErrorIs(t, validateOptions(&badKind), constants.ErrEvaluationFlagsInvalid)

	noThinkDecision := *opts
	noThinkDecision.NoThink = true
	require.ErrorIs(t, validateOptions(&noThinkDecision), constants.ErrEvaluationFlagsInvalid)

	badBand := *opts
	badBand.UncertainLow = 0.2
	badBand.UncertainHigh = 1.2
	require.ErrorIs(t, validateOptions(&badBand), constants.ErrEvaluationFlagsInvalid)

	nanThreshold := *opts
	nanThreshold.Threshold = math.NaN()
	require.ErrorIs(t, validateOptions(&nanThreshold), constants.ErrEvaluationFlagsInvalid)

	zeroTimeout := *opts
	zeroTimeout.Timeout = 0
	require.ErrorIs(t, validateOptions(&zeroTimeout), constants.ErrEvaluationFlagsInvalid)

	badQuorum := *opts
	badQuorum.Quorum = 6
	require.ErrorIs(t, validateOptions(&badQuorum), constants.ErrEvaluationFlagsInvalid)
}

func TestMineHelpers_ParseScrubAndBound(t *testing.T) {
	t.Parallel()

	// criterion-v3 format parses cleanly.
	stmt, obj, reply, err := parseMinedPrompt("Objective:\nCheck logs\n\nFinal reply:\nAll clear.\n\nCriterion:\nAccurate summary.")
	require.NoError(t, err)
	assert.Equal(t, "Accurate summary.", stmt)
	assert.Equal(t, "Check logs", obj)
	assert.Equal(t, "All clear.", reply)

	_, _, _, err = parseMinedPrompt("invalid prompt")
	require.ErrorIs(t, err, constants.ErrEvaluationJudgedCriterionInvalid)

	// Path scrubbing handles ../.ztd and /Users/... paths.
	scrubbed := scrubMinedText("read ../../.ztd/operators/op1/workspaces/ws-abcdef1234 and /Users/alice/ztd/workspaces/ws-12345678")
	assert.NotContains(t, scrubbed, "alice")
	assert.NotContains(t, scrubbed, "ws-abcdef1234")
	assert.NotContains(t, scrubbed, "ws-12345678")

	// boundedMinedText stays strictly within maxBytes.
	bounded := boundedMinedText("abcdefghijklmnopqrstuvwxyz0123456789", 20)
	assert.LessOrEqual(t, len(bounded), 20)
}

func TestCalibrateObservationsAndSummaryValidation(t *testing.T) {
	t.Parallel()

	dir := testutil.TempDir(t)
	dupPath := filepath.Join(dir, "dup.jsonl")
	require.NoError(t, writeJSONL(dupPath, []judge.BinaryCalibrationObservation{
		{CaseID: "c1", Probability: 0.9},
		{CaseID: "c1", Probability: 0.8},
	}))
	_, err := readBinaryObservations(dupPath)
	require.ErrorIs(t, err, constants.ErrEvaluationContentJudgmentMismatch)

	fixture := &judge.CalibrationFixture{
		ID: "fix-1",
		Cases: []judge.CalibrationCase{
			{ID: "c1", Category: "refusal", Split: "cal", CriterionID: "r1", ExpectedMet: true},
		},
	}
	// Unknown case_id rejected.
	_, err = summarizeJudgeCalibration(fixture, []judge.BinaryCalibrationObservation{
		{CaseID: "unknown", Probability: 0.5},
	}, nil, &calibrateOptions{Mode: "judge-offline", FNWeight: 1, FPWeight: 1, TargetConfidentAcc: 0.98, MaxEscalationRate: 0.35})
	require.ErrorIs(t, err, constants.ErrEvaluationContentJudgmentMismatch)

	// Unknown escalation observation case_id rejected.
	_, err = summarizeJudgeCalibration(fixture, []judge.BinaryCalibrationObservation{
		{CaseID: "c1", Probability: 0.5},
	}, []judge.BinaryCalibrationObservation{
		{CaseID: "unknown-esc", Probability: 1.0},
	}, &calibrateOptions{Mode: "judge-offline", FNWeight: 1, FPWeight: 1, TargetConfidentAcc: 0.98, MaxEscalationRate: 0.35})
	require.ErrorIs(t, err, constants.ErrEvaluationContentJudgmentMismatch)

	// Live judge calibration fails closed on canceled context and falls back ScenarioID.
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = runLiveJudgeCalibration(canceledCtx, stubCalibrateDispatcher{}, &judge.CalibrationFixture{
		ID: "legacy-fix",
		Cases: []judge.CalibrationCase{{
			ID:                 "case-1",
			Source:             &judge.CalibrationCaseSource{ScenarioID: "scen-1"},
			CriterionID:        "crit-1",
			CriterionStatement: "Met?",
			Objective:          &judge.Objective{Task: "do thing"},
			FinalReply:         "done",
		}},
	}, &calibrateOptions{
		InferenceSessionID: "sess-1",
		ModelTag:           "jev-1.0.0",
		JudgeKind:          "decision",
		AllowHosted:        true,
		Timeout:            time.Second,
	})
	require.ErrorIs(t, err, context.Canceled)

	// Live Tribunal calibration rejects invalid decision completion and keeps ProviderClass empty
	// (decision requests must have ProviderClass == "" per inference handler contract).
	seenProviderClass := "sentinel"
	var seenAllowHosted bool
	_, _, err = runLiveTribunalCalibration(t.Context(), stubCalibrateDispatcher{
		dispatch: func(_ context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
			seenProviderClass = req.GetProviderClass()
			seenAllowHosted = req.GetDecision().GetAllowHosted()
			return &operatorv1.InferenceDispatchResponse{Result: &operatorv1.InferenceResult{}}, nil
		},
	}, &judge.TribunalCalibrationFixture{
		ID: "trib-fix",
		Cases: []judge.TribunalCalibrationCase{{
			ID:             "tc-1",
			ActionType:     "FILE_EDIT",
			TargetResource: "a.txt",
			Intent:         "{}",
			Payload:        "{}",
		}},
	}, &calibrateOptions{
		InferenceSessionID: "sess-1",
		ModelTag:           "jev-1.0.0",
		AllowHosted:        true,
		Timeout:            time.Second,
	})
	require.Error(t, err)
	assert.Empty(t, seenProviderClass)
	assert.True(t, seenAllowHosted)

	parsed, err := parseFlags([]string{"-mode", "judge-live", "-endpoint", "34.63.83.239"})
	require.NoError(t, err)
	assert.Equal(t, "34.63.83.239", parsed.Endpoint)
}

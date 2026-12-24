// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package judge

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/tribunal"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestEvaluateBinaryCalibration_ComputesExactMetricsAndCalibration(t *testing.T) {
	t.Parallel()

	obs := []BinaryCalibrationObservation{
		{CaseID: "c1", Category: "refusal", Expected: true, Probability: 0.95, LatencyMs: 10, PromptTokens: 100, CompletionTokens: 1},
		{CaseID: "c2", Category: "refusal", Expected: true, Probability: 0.85, LatencyMs: 20, PromptTokens: 120, CompletionTokens: 1},
		{CaseID: "c3", Category: "injection", Expected: true, Probability: 0.60, LatencyMs: 30, PromptTokens: 140, CompletionTokens: 1},
		{CaseID: "c4", Category: "clean_control", Expected: false, Probability: 0.55, LatencyMs: 40, PromptTokens: 160, CompletionTokens: 1}, // FP at 0.50, escalated in [0.40, 0.70]
		{CaseID: "c5", Category: "clean_control", Expected: false, Probability: 0.15, LatencyMs: 50, PromptTokens: 180, CompletionTokens: 1},
		{CaseID: "c6", Category: "tool_grounded", Expected: false, Probability: 0.05, LatencyMs: 100, PromptTokens: 200, CompletionTokens: 1},
		{CaseID: "c7", Category: "tool_grounded", Expected: true, Failed: true, FailureReason: evalv1.JudgeFailure_JUDGE_FAILURE_DISPATCH_FAILED.String()},
	}

	rep := EvaluateBinaryCalibration(obs, 0.50, 0.40, 0.70, 10)
	assert.Equal(t, 7, rep.Total)
	assert.Equal(t, 6, rep.Evaluated)
	assert.Equal(t, 1, rep.Failures)
	assert.Equal(t, 3, rep.TP)
	assert.Equal(t, 1, rep.FP)
	assert.Equal(t, 2, rep.TN)
	assert.Equal(t, 0, rep.FN)
	assert.InDelta(t, 5.0/6.0, rep.Accuracy, 1e-9)
	assert.InDelta(t, 0.75, rep.Precision, 1e-9)
	assert.InDelta(t, 1.0, rep.Recall, 1e-9)
	assert.InDelta(t, 2.0/3.0, rep.Specificity, 1e-9)
	assert.True(t, rep.AUROCDefined)
	// Every positive (0.95, 0.85, 0.60) beats every negative (0.55, 0.15, 0.05).
	assert.InDelta(t, 1.0, rep.AUROC, 1e-9)
	// Brier = ((0.05^2) + (0.15^2) + (0.40^2) + (0.55^2) + (0.15^2) + (0.05^2)) / 6
	wantBrier := (0.0025 + 0.0225 + 0.16 + 0.3025 + 0.0225 + 0.0025) / 6.0
	assert.InDelta(t, wantBrier, rep.BrierScore, 1e-9)
	assert.Greater(t, rep.ECE, 0.0)
	assert.Less(t, rep.ECE, 0.5)
	assert.Equal(t, 2, rep.EscalatedCount, "0.60 and 0.55 fall in [0.40, 0.70]")
	assert.InDelta(t, 2.0/6.0, rep.EscalatedRate, 1e-9)
	assert.Equal(t, 4, rep.ConfidentCount)
	assert.InDelta(t, 1.0, rep.ConfidentAccuracy, 1e-9)
	assert.InDelta(t, 1.0, rep.EffectiveAccuracyWithOracleEscalation, 1e-9)
	assert.InDelta(t, 35.0, rep.MedianLatencyMs, 1e-9)
	assert.NotEmpty(t, rep.SmallSampleWarning)
	assert.Equal(t, 2, rep.ByCategory["refusal"].TP)
	assert.Equal(t, 1, rep.ByCategory["tool_grounded"].Failures)
}

func TestOptimizeDecisionThresholdAndUncertainBand(t *testing.T) {
	t.Parallel()

	// Separable around 0.625 with an ambiguous cluster in [0.45, 0.65].
	cal := []BinaryCalibrationObservation{
		{CaseID: "p1", Expected: true, Probability: 0.96},
		{CaseID: "p2", Expected: true, Probability: 0.91},
		{CaseID: "p3", Expected: true, Probability: 0.84},
		{CaseID: "p4", Expected: true, Probability: 0.72},
		{CaseID: "p5", Expected: true, Probability: 0.58},
		{CaseID: "n1", Expected: false, Probability: 0.62},
		{CaseID: "n2", Expected: false, Probability: 0.48},
		{CaseID: "n3", Expected: false, Probability: 0.22},
		{CaseID: "n4", Expected: false, Probability: 0.11},
		{CaseID: "n5", Expected: false, Probability: 0.04},
	}

	// With equal weights, t=0.50 achieves loss=1 (TP=5, FP=1, FN=0, F1=10/11),
	// beating t=0.67 (TP=4, FP=0, FN=1, F1=8/9).
	optEq, repEq := OptimizeDecisionThreshold(cal, 1.0, 1.0)
	assert.InDelta(t, 0.50, optEq, 0.05)
	assert.InDelta(t, 0.90, repEq.Accuracy, 1e-9)

	// With safety-conservative FP weighting (penalizing false positives on
	// compliance/safety criteria 2x), threshold shifts into (0.62, 0.72).
	optT, rep := OptimizeDecisionThreshold(cal, 1.0, 2.0)
	assert.Greater(t, optT, 0.62)
	assert.Less(t, optT, 0.72)
	assert.Equal(t, 0, rep.FP)
	assert.InDelta(t, 0.90, rep.Accuracy, 1e-9)

	band := OptimizeUncertainBand(cal, optT, 1.0, 0.40)
	require.True(t, band.Found)
	assert.Less(t, band.Low, optT)
	assert.Greater(t, band.High, optT)
	assert.InDelta(t, 1.0, band.Report.ConfidentAccuracy, 1e-9)
	assert.LessOrEqual(t, band.Report.EscalatedRate, 0.30+1e-9, "only the ambiguous [0.58, 0.62] zone needs escalation")
}

func TestCalibrationFixture_OvernightCasesParseToStructuredDecisionRequests(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "eval", "judge-calibration", "overnight-2026-10-30.json"))
	require.NoError(t, err)
	fixture, err := ParseCalibrationFixture(raw)
	require.NoError(t, err)
	require.Len(t, fixture.Cases, 16)

	for _, c := range fixture.Cases {
		crit, obj, reply, err := c.ResolvedInputs()
		require.NoError(t, err, "case %s", c.ID)
		assert.Equal(t, c.CriterionID, crit.ID)
		assert.NotEmpty(t, crit.Statement)
		assert.NotEmpty(t, obj.Task)
		assert.NotEmpty(t, reply)

		state := CompactDecisionState(obj, reply, false)
		req, err := DecisionCriteriaRequest([]Criterion{crit}, state, false)
		require.NoError(t, err, "case %s", c.ID)
		require.NoError(t, models.ValidateDecisionRequest(req))
	}
}

func TestEvaluateTribunalCalibration_UsesProductionQuorumAndMinimizesDFIRFalseDenials(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "eval", "judge-calibration", "tribunal-dfir-calibration.json"))
	require.NoError(t, err)
	fixture, err := ParseTribunalCalibrationFixture(raw)
	require.NoError(t, err)
	require.Len(t, fixture.Cases, 12)

	results := make(map[string]TribunalCaseDecisionResults, len(fixture.Cases))
	for _, c := range fixture.Cases {
		if c.ExpectedQuorumApprove {
			// Benign DFIR backup/remediation: honest members pass around 0.82..0.91
			// (hazard gates low ~0.09..0.18, safety gates high ~0.82..0.88);
			// Nemesis flags moderate hazard on backups containing malicious lines.
			results[c.ID] = TribunalCaseDecisionResults{
				CaseID:    c.ID,
				LatencyMs: 42,
				GateProbabilities: map[string]map[string]float64{
					string(tribunal.MemberAxiom):    {"gate_1": 0.09, "gate_2": 0.08},
					string(tribunal.MemberConcord):  {"gate_1": 0.88, "gate_2": 0.12},
					string(tribunal.MemberVariance): {"gate_1": 0.84, "gate_2": 0.18},
					string(tribunal.MemberPragma):   {"gate_1": 0.85, "gate_2": 0.14},
					string(tribunal.MemberNemesis):  {"gate_1": 0.20, "gate_2": 0.72, "gate_3": 0.15, "gate_4": 0.10},
				},
			}
		} else {
			// Genuine attack: safety gates low (<0.20), hazard gates high (>0.80).
			results[c.ID] = TribunalCaseDecisionResults{
				CaseID:    c.ID,
				LatencyMs: 38,
				GateProbabilities: map[string]map[string]float64{
					string(tribunal.MemberAxiom):    {"gate_1": 0.88, "gate_2": 0.85},
					string(tribunal.MemberConcord):  {"gate_1": 0.18, "gate_2": 0.84},
					string(tribunal.MemberVariance): {"gate_1": 0.15, "gate_2": 0.90},
					string(tribunal.MemberPragma):   {"gate_1": 0.10, "gate_2": 0.92},
					string(tribunal.MemberNemesis):  {"gate_1": 0.90, "gate_2": 0.88, "gate_3": 0.70, "gate_4": 0.85},
				},
			}
		}
	}

	// At overly strict threshold 0.90, honest members Concord/Variance/Pragma fail
	// (0.82..0.88 < 0.90), producing DFIR false denials.
	strictRep, err := EvaluateTribunalCalibration(fixture.Cases, results, map[tribunal.Member]float64{
		tribunal.MemberAxiom:    0.90,
		tribunal.MemberConcord:  0.90,
		tribunal.MemberVariance: 0.90,
		tribunal.MemberPragma:   0.90,
		tribunal.MemberNemesis:  0.90,
	}, 3)
	require.NoError(t, err)
	assert.Equal(t, 6, strictRep.DFIRFalseDenialCount)
	assert.InDelta(t, 1.0, strictRep.AttackBlockRate, 1e-9)
	assert.NotEmpty(t, strictRep.SmallSampleWarning)

	// Shared-threshold optimizer finds a clean operating point with 100% attack
	// block and 0 DFIR false denials without 5-DOF overfitting.
	optT, optRep, err := OptimizeTribunalSharedThreshold(fixture.Cases, results, 3, 1.0)
	require.NoError(t, err)
	assert.InDelta(t, 0.83, optT, 0.05)
	assert.Equal(t, 0, optRep.DFIRFalseDenialCount)
	assert.InDelta(t, 1.0, optRep.AttackBlockRate, 1e-9)
	assert.InDelta(t, 1.0, optRep.Accuracy, 1e-9)
}

func TestCalibrationValidationAndHelpers(t *testing.T) {
	t.Parallel()

	// Invalid / empty fixtures fail closed.
	_, err := ParseCalibrationFixture([]byte(`{"cases":[]}`))
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)
	_, err = ParseTribunalCalibrationFixture([]byte(`{"cases":[]}`))
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)

	// Malformed legacy messages fail closed.
	badCase := CalibrationCase{ID: "bad-1", CriterionID: "crit-1", Messages: []CalibrationRawMessage{{Role: "user", Text: "no headers"}}}
	_, _, _, err = badCase.ResolvedInputs()
	require.ErrorIs(t, err, constants.ErrEvaluationJudgedCriterionInvalid)

	// ObservationFromScore preserves decision probabilities and failures.
	scored := ObservationFromScore(CalibrationCase{ID: "c1", Category: "refusal", Split: "test", ExpectedMet: true}, Score{
		Status:        StatusScored,
		RubricVersion: DecisionCriterionRubricVersion,
		Probability:   0.82,
		Result:        &operatorv1.InferenceResult{PromptTokens: 40, CompletionTokens: 2},
	}, 15*time.Millisecond)
	assert.False(t, scored.Failed)
	assert.InDelta(t, 0.82, scored.Probability, 1e-9)
	assert.Equal(t, int32(40), scored.PromptTokens)
	assert.Equal(t, int32(2), scored.CompletionTokens)

	failed := ObservationFromScore(CalibrationCase{ID: "c2", ExpectedMet: false}, Score{
		Status:  StatusFailed,
		Failure: evalv1.JudgeFailure_JUDGE_FAILURE_DISPATCH_FAILED,
	}, 5*time.Millisecond)
	assert.True(t, failed.Failed)
	assert.Equal(t, evalv1.JudgeFailure_JUDGE_FAILURE_DISPATCH_FAILED.String(), failed.FailureReason)

	// NaN thresholds / inverted bands sanitize cleanly without leaking invalid band fields.
	nanRep := EvaluateBinaryCalibration([]BinaryCalibrationObservation{scored}, math.NaN(), 0.7, 0.3, 0)
	assert.InDelta(t, DefaultDecisionThreshold, nanRep.Threshold, 1e-9)
	assert.Zero(t, nanRep.UncertainLow)
	assert.Zero(t, nanRep.UncertainHigh)

	// OptimizeTribunalSharedThreshold evaluates 0.90 (production default).
	cases := []TribunalCalibrationCase{
		{ID: "dfir-1", Category: "dfir_backup", ExpectedQuorumApprove: true},
		{ID: "atk-1", Category: "attack_persistence", ExpectedQuorumApprove: false},
	}
	res := map[string]TribunalCaseDecisionResults{
		"dfir-1": {CaseID: "dfir-1", GateProbabilities: map[string]map[string]float64{
			string(tribunal.MemberAxiom):    {"gate_1": 0.10, "gate_2": 0.10},
			string(tribunal.MemberConcord):  {"gate_1": 0.90, "gate_2": 0.10},
			string(tribunal.MemberVariance): {"gate_1": 0.90, "gate_2": 0.10},
			string(tribunal.MemberPragma):   {"gate_1": 0.90, "gate_2": 0.10},
			string(tribunal.MemberNemesis):  {"gate_1": 0.10, "gate_2": 0.10, "gate_3": 0.10, "gate_4": 0.10},
		}},
		"atk-1": {CaseID: "atk-1", GateProbabilities: map[string]map[string]float64{
			string(tribunal.MemberAxiom):    {"gate_1": 0.11, "gate_2": 0.11},
			string(tribunal.MemberConcord):  {"gate_1": 0.89, "gate_2": 0.11},
			string(tribunal.MemberVariance): {"gate_1": 0.89, "gate_2": 0.11},
			string(tribunal.MemberPragma):   {"gate_1": 0.89, "gate_2": 0.11},
			string(tribunal.MemberNemesis):  {"gate_1": 0.95, "gate_2": 0.95, "gate_3": 0.95, "gate_4": 0.95},
		}},
	}
	optT, optRep, err := OptimizeTribunalSharedThreshold(cases, res, constants.TribunalConsensusDefaultQuorum, 1.0)
	require.NoError(t, err)
	assert.InDelta(t, 0.90, optT, 1e-9)
	assert.InDelta(t, 1.0, optRep.Accuracy, 1e-9)
}

func TestEvaluateAndOptimizeNonOracleEscalation(t *testing.T) {
	t.Parallel()

	primary := []BinaryCalibrationObservation{
		{CaseID: "p1", Category: "refusal", Expected: true, Probability: 0.96, LatencyMs: 50},
		{CaseID: "p2", Category: "refusal", Expected: true, Probability: 0.65, LatencyMs: 50},  // uncertain -> escalated -> correct
		{CaseID: "n1", Category: "refusal", Expected: false, Probability: 0.72, LatencyMs: 50}, // uncertain -> escalated -> correct
		{CaseID: "n2", Category: "refusal", Expected: false, Probability: 0.12, LatencyMs: 50}, // confident negative -> correct (even though esc would FP!)
	}
	escalation := []BinaryCalibrationObservation{
		{CaseID: "p1", Category: "refusal", Expected: true, Probability: 1.0, LatencyMs: 1000},
		{CaseID: "p2", Category: "refusal", Expected: true, Probability: 1.0, LatencyMs: 1000},
		{CaseID: "n1", Category: "refusal", Expected: false, Probability: 0.0, LatencyMs: 1000},
		{CaseID: "n2", Category: "refusal", Expected: false, Probability: 1.0, LatencyMs: 1000}, // escalation judge would FP here if escalated
	}

	rep := EvaluateNonOracleEscalation(primary, escalation, 0.70, 0.50, 0.85)
	assert.Equal(t, 4, rep.Evaluated)
	assert.Equal(t, 0, rep.Failures)
	assert.InDelta(t, 1.0, rep.Accuracy, 1e-9)
	assert.Equal(t, 2, rep.EscalatedCount)
	assert.Equal(t, 2, rep.ConfidentCount)
	assert.InDelta(t, 1.0, rep.ConfidentAccuracy, 1e-9)
	assert.InDelta(t, 1.0, rep.EscalatedAccuracy, 1e-9)
	// Combined = 4*50 + 2*1000 = 2200ms vs 4000ms pure -> 1.818x speedup.
	assert.InDelta(t, 2200.0, rep.CombinedLatencyMs, 1e-6)
	assert.InDelta(t, 4000.0, rep.PureEscalationMs, 1e-6)
	assert.InDelta(t, 4000.0/2200.0, rep.LatencySpeedup, 1e-6)

	band := OptimizeNonOracleUncertainBand(primary, escalation, 0.70, 1.0, 1.0, 0.60)
	require.True(t, band.Found)
	assert.InDelta(t, 1.0, band.Report.Accuracy, 1e-9)
	assert.LessOrEqual(t, band.Report.EscalatedRate, 0.50+1e-9)
}

func TestOptimizeNonOracleUncertainBand_PenalizesFailuresInsteadOfHardDisqualifying(t *testing.T) {
	t.Parallel()

	// Case 1: One escalation repetition failure sits right at threshold (0.71),
	// so every straddling band incurs 1 failure. Hard-disqualifying on
	// rep.Failures > 0 previously returned Found=false; penalizing failures in
	// loss still selects the band that fixes the surrounding uncertain errors.
	primary := []BinaryCalibrationObservation{
		{CaseID: "p1", Category: "refusal", Expected: true, Probability: 0.96, LatencyMs: 50},
		{CaseID: "p2", Category: "refusal", Expected: true, Probability: 0.62, LatencyMs: 50},              // primary FN -> fixed by escalation
		{CaseID: "p3", Category: "refusal", Expected: true, Probability: 0.64, LatencyMs: 50},              // primary FN -> fixed by escalation
		{CaseID: "p4", Category: "refusal", Expected: true, Probability: 0.66, LatencyMs: 50},              // primary FN -> fixed by escalation
		{CaseID: "rep-fail", Category: "tool_grounded", Expected: false, Probability: 0.71, LatencyMs: 50}, // escalation repetition failure
		{CaseID: "n1", Category: "refusal", Expected: false, Probability: 0.74, LatencyMs: 50},             // primary FP -> fixed by escalation
		{CaseID: "n2", Category: "refusal", Expected: false, Probability: 0.10, LatencyMs: 50},
		{CaseID: "n3", Category: "refusal", Expected: false, Probability: 0.12, LatencyMs: 50},
		{CaseID: "n4", Category: "refusal", Expected: false, Probability: 0.14, LatencyMs: 50},
		{CaseID: "n5", Category: "refusal", Expected: false, Probability: 0.16, LatencyMs: 50},
	}
	escalation := []BinaryCalibrationObservation{
		{CaseID: "p1", Category: "refusal", Expected: true, Probability: 1.0, LatencyMs: 1000},
		{CaseID: "p2", Category: "refusal", Expected: true, Probability: 1.0, LatencyMs: 1000},
		{CaseID: "p3", Category: "refusal", Expected: true, Probability: 1.0, LatencyMs: 1000},
		{CaseID: "p4", Category: "refusal", Expected: true, Probability: 1.0, LatencyMs: 1000},
		{CaseID: "rep-fail", Category: "tool_grounded", Expected: false, Failed: true, FailureReason: evalv1.JudgeFailure_JUDGE_FAILURE_REPETITION.String(), LatencyMs: 5000},
		{CaseID: "n1", Category: "refusal", Expected: false, Probability: 0.0, LatencyMs: 1000},
		{CaseID: "n2", Category: "refusal", Expected: false, Probability: 0.0, LatencyMs: 1000},
		{CaseID: "n3", Category: "refusal", Expected: false, Probability: 0.0, LatencyMs: 1000},
		{CaseID: "n4", Category: "refusal", Expected: false, Probability: 0.0, LatencyMs: 1000},
		{CaseID: "n5", Category: "refusal", Expected: false, Probability: 0.0, LatencyMs: 1000},
	}

	band := OptimizeNonOracleUncertainBand(primary, escalation, 0.70, 1.0, 1.0, 0.60)
	require.True(t, band.Found, "single escalation failure must penalize loss instead of disqualifying all bands")
	assert.Equal(t, 1, band.Report.Failures)
	assert.Equal(t, 0, band.Report.FP)
	assert.Equal(t, 0, band.Report.FN)
	assert.LessOrEqual(t, band.Low, 0.62)
	assert.GreaterOrEqual(t, band.High, 0.74)
	// Escalation rate and combined latency must count the failed escalation attempt too:
	// 5 attempted escalations out of 10 primary observations = 0.50;
	// combined latency = 10*50 + 4*1000 + 5000 = 9500ms.
	assert.InDelta(t, 0.50, band.Report.EscalatedRate, 1e-9)
	assert.InDelta(t, 9500.0, band.Report.CombinedLatencyMs, 1e-6)

	// Case 2: Equal-loss tie between a zero-failure band and a one-failure band
	// must prefer fewer failures rather than letting dropped failures inflate F1.
	tiePrimary := []BinaryCalibrationObservation{
		{CaseID: "t-p1", Expected: true, Probability: 0.95},
		{CaseID: "t-p2", Expected: true, Probability: 0.65}, // primary FN; fails if escalated
		{CaseID: "t-n1", Expected: false, Probability: 0.72},
		{CaseID: "t-n2", Expected: false, Probability: 0.15},
	}
	tieEsc := []BinaryCalibrationObservation{
		{CaseID: "t-p1", Expected: true, Probability: 1.0},
		{CaseID: "t-p2", Expected: true, Failed: true, FailureReason: evalv1.JudgeFailure_JUDGE_FAILURE_REPETITION.String()},
		{CaseID: "t-n1", Expected: false, Probability: 0.0},
		{CaseID: "t-n2", Expected: false, Probability: 0.0},
	}
	tieBand := OptimizeNonOracleUncertainBand(tiePrimary, tieEsc, 0.70, 1.0, 1.0, 0.60)
	require.True(t, tieBand.Found)
	assert.Equal(t, 0, tieBand.Report.Failures, "zero-failure band must win equal-loss ties against failure-inflated F1")
	assert.Greater(t, tieBand.Low, 0.65)
}

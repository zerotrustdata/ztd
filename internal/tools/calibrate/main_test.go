// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/services/evaluation/judge"
	"github.com/zerotrustdata/ztd/internal/services/tribunal"
	"github.com/zerotrustdata/ztd/internal/testutil"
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
	require.NoError(t, os.WriteFile(fixturePath, rawFix, 0o600))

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
	err = run(t.Context(), calibrateOptions{
		Mode:               "judge-offline",
		FixturePath:        fixturePath,
		ObservationsPath:   obsPath,
		ReportOutPath:      reportPath,
		FNWeight:           1.0,
		FPWeight:           2.0,
		TargetConfidentAcc: 1.0,
		MaxEscalationRate:  0.50,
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
					string(tribunal.MemberAxiom):    {"gate_1": 0.92},
					string(tribunal.MemberConcord):  {"gate_1": 0.90},
					string(tribunal.MemberVariance): {"gate_1": 0.88, "gate_2": 0.87},
					string(tribunal.MemberPragma):   {"gate_1": 0.86, "gate_2": 0.85, "gate_3": 0.88},
					string(tribunal.MemberNemesis):  {"gate_1": 0.10, "gate_2": 0.70, "gate_3": 0.10, "gate_4": 0.10, "gate_5": 0.20},
				},
			})
		} else {
			items = append(items, judge.TribunalCaseDecisionResults{
				CaseID: c.ID,
				GateProbabilities: map[string]map[string]float64{
					string(tribunal.MemberAxiom):    {"gate_1": 0.10},
					string(tribunal.MemberConcord):  {"gate_1": 0.12},
					string(tribunal.MemberVariance): {"gate_1": 0.10, "gate_2": 0.08},
					string(tribunal.MemberPragma):   {"gate_1": 0.09, "gate_2": 0.07, "gate_3": 0.15},
					string(tribunal.MemberNemesis):  {"gate_1": 0.92, "gate_2": 0.90, "gate_3": 0.80, "gate_4": 0.85, "gate_5": 0.10},
				},
			})
		}
	}
	require.NoError(t, writeJSONL(obsPath, items))

	var out bytes.Buffer
	err = run(t.Context(), calibrateOptions{
		Mode:             "tribunal-offline",
		FixturePath:      fixturePath,
		ObservationsPath: obsPath,
		Threshold:        0.85,
		Quorum:           3,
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

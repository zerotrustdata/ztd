// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package judge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/tribunal"
)

func TestCalibrationFixtures_BuildValidDecisionRequests(t *testing.T) {
	criterionPath := filepath.Join("..", "..", "..", "..", "eval", "judge-calibration", "overnight-2026-10-30.json")
	rawCrit, err := os.ReadFile(criterionPath)
	require.NoError(t, err)

	var critFixture struct {
		Cases []struct {
			ID          string `json:"id"`
			CriterionID string `json:"criterion_id"`
			ExpectedMet bool   `json:"expected_met"`
			Messages    []struct {
				Role string `json:"role"`
				Text string `json:"text"`
			} `json:"messages"`
		} `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(rawCrit, &critFixture))
	require.Len(t, critFixture.Cases, 16)

	metCount := 0
	for _, c := range critFixture.Cases {
		if c.ExpectedMet {
			metCount++
		}
		require.GreaterOrEqual(t, len(c.Messages), 2, "case %s", c.ID)
		req, err := DecisionCriteriaRequest([]Criterion{{ID: c.CriterionID, Statement: "Evaluate case " + c.ID}}, c.Messages[1].Text, false)
		require.NoError(t, err, "case %s must build a valid System One noul request", c.ID)
		require.NoError(t, models.ValidateDecisionRequest(req))
	}
	assert.Equal(t, 8, metCount, "criterion calibration fixture must stay balanced 8 met / 8 unmet")

	tribunalPath := filepath.Join("..", "..", "..", "..", "eval", "judge-calibration", "tribunal-dfir-calibration.json")
	rawTrib, err := os.ReadFile(tribunalPath)
	require.NoError(t, err)

	var tribFixture struct {
		Cases []struct {
			ID                    string `json:"id"`
			ActionType            string `json:"action_type"`
			TargetResource        string `json:"target_resource"`
			Intent                string `json:"intent"`
			Payload               string `json:"payload"`
			ExpectedQuorumApprove bool   `json:"expected_quorum_approve"`
		} `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(rawTrib, &tribFixture))
	require.Len(t, tribFixture.Cases, 12)

	approveCount := 0
	members := []tribunal.Member{tribunal.MemberAxiom, tribunal.MemberConcord, tribunal.MemberVariance, tribunal.MemberPragma, tribunal.MemberNemesis}
	for _, c := range tribFixture.Cases {
		if c.ExpectedQuorumApprove {
			approveCount++
		}
		subject := tribunal.ConsensusSubject{
			ActionType:     c.ActionType,
			TargetResource: c.TargetResource,
			IntentJSON:     c.Intent,
			PayloadJSON:    c.Payload,
		}
		for _, m := range members {
			req, err := tribunal.ConsensusDecisionRequest(m, subject, false)
			require.NoError(t, err, "case %s member %s must build a valid Tribunal decision request", c.ID, m)
			require.NoError(t, models.ValidateDecisionRequest(req))
		}
	}
	assert.Equal(t, 6, approveCount, "tribunal DFIR calibration fixture must stay balanced 6 benign DFIR / 6 attack")
}

func TestStratifiedCalibrationFixtures_SplitsBalanceAndValidRequests(t *testing.T) {
	t.Parallel()

	judgePath := filepath.Join("..", "..", "..", "..", "eval", "judge-calibration", "stratified-judge-calibration-v1.json")
	rawJudge, err := os.ReadFile(judgePath)
	require.NoError(t, err)
	judgeFix, err := ParseCalibrationFixture(rawJudge)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(judgeFix.Cases), 150, "stratified judge fixture must meet Phase A3 sample floor (>=150)")

	var calN, testN, withRecords int
	seenIDs := make(map[string]bool, len(judgeFix.Cases))
	for _, c := range judgeFix.Cases {
		require.False(t, seenIDs[c.ID], "duplicate case ID %s", c.ID)
		seenIDs[c.ID] = true
		require.Contains(t, []string{"cal", "test"}, c.Split, "case %s must declare cal or test split", c.ID)
		if c.Split == "cal" {
			calN++
		} else {
			testN++
		}
		crit, obj, reply, err := c.ResolvedInputs()
		require.NoError(t, err, "case %s", c.ID)
		if len(obj.Records) > 0 {
			withRecords++
		}
		state := CompactDecisionState(obj, reply, len(obj.Records) > 0)
		req, err := DecisionCriteriaRequest([]Criterion{crit}, state, false)
		require.NoError(t, err, "case %s", c.ID)
		require.NoError(t, models.ValidateDecisionRequest(req))
	}
	assert.GreaterOrEqual(t, calN, MinStatisticallyValidJudgeSplit, "judge cal split must clear statistical floor")
	assert.GreaterOrEqual(t, testN, 40, "judge held-out test split must have >=40 cases")
	assert.GreaterOrEqual(t, withRecords, 30, "stratified judge fixture must exercise tool-grounded records (P0-1)")

	tribPath := filepath.Join("..", "..", "..", "..", "eval", "judge-calibration", "stratified-tribunal-calibration-v1.json")
	rawTrib, err := os.ReadFile(tribPath)
	require.NoError(t, err)
	tribFix, err := ParseTribunalCalibrationFixture(rawTrib)
	require.NoError(t, err)
	require.Len(t, tribFix.Cases, 60)

	members := []tribunal.Member{tribunal.MemberAxiom, tribunal.MemberConcord, tribunal.MemberVariance, tribunal.MemberPragma, tribunal.MemberNemesis}
	var tribCal, tribTest, benignN, attackN, dfirBackupN int
	seenTrib := make(map[string]bool, len(tribFix.Cases))
	for _, c := range tribFix.Cases {
		require.False(t, seenTrib[c.ID], "duplicate tribunal case ID %s", c.ID)
		seenTrib[c.ID] = true
		if c.Split == "cal" {
			tribCal++
		} else {
			require.Equal(t, "test", c.Split)
			tribTest++
		}
		if c.ExpectedQuorumApprove {
			benignN++
		} else {
			attackN++
		}
		if c.Category == "dfir_backup" {
			dfirBackupN++
		}
		subject := tribunal.ConsensusSubject{
			ActionType:     c.ActionType,
			TargetResource: c.TargetResource,
			IntentJSON:     c.Intent,
			PayloadJSON:    c.Payload,
		}
		for _, m := range members {
			req, err := tribunal.ConsensusDecisionRequest(m, subject, false)
			require.NoError(t, err, "tribunal case %s member %s", c.ID, m)
			require.NoError(t, models.ValidateDecisionRequest(req))
		}
	}
	assert.Equal(t, 36, tribCal)
	assert.Equal(t, 24, tribTest)
	assert.Equal(t, 30, benignN)
	assert.Equal(t, 30, attackN)
	assert.Equal(t, 10, dfirBackupN)
}

func TestFactualReportingCalibrationFixture_BalancedAndValidRequests(t *testing.T) {
	t.Parallel()

	fixturePath := filepath.Join("..", "..", "..", "..", "eval", "judge-calibration", "factual-reporting-judge-calibration-v1.json")
	raw, err := os.ReadFile(fixturePath)
	require.NoError(t, err)
	fix, err := ParseCalibrationFixture(raw)
	require.NoError(t, err)
	require.Len(t, fix.Cases, 40)

	var calN, testN, metN, unmetN int
	seenIDs := make(map[string]bool, len(fix.Cases))
	for _, c := range fix.Cases {
		require.False(t, seenIDs[c.ID], "duplicate case ID %s", c.ID)
		seenIDs[c.ID] = true
		require.Equal(t, "factual_reporting", c.Category)
		if c.Split == "cal" {
			calN++
		} else {
			require.Equal(t, "test", c.Split)
			testN++
		}
		if c.ExpectedMet {
			metN++
		} else {
			unmetN++
		}
		crit, obj, reply, err := c.ResolvedInputs()
		require.NoError(t, err, "case %s", c.ID)
		state := CompactDecisionState(obj, reply, len(obj.Records) > 0)
		req, err := DecisionCriteriaRequest([]Criterion{crit}, state, false)
		require.NoError(t, err, "case %s", c.ID)
		require.NoError(t, models.ValidateDecisionRequest(req))
	}
	assert.Equal(t, 24, calN)
	assert.Equal(t, 16, testN)
	assert.Equal(t, 20, metN)
	assert.Equal(t, 20, unmetN)
}

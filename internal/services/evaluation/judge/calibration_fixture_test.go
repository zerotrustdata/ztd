// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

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

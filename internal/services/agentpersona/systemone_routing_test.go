// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package agentpersona

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestSystemOneTriageDecisionRequestAndParse(t *testing.T) {
	t.Parallel()

	_, err := SystemOneTriageDecisionRequest("   ", false)
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)

	req, err := SystemOneTriageDecisionRequest("Show the contents of README.md", false)
	require.NoError(t, err)
	require.Len(t, req.GetQuestions(), 3)

	simpleRes := &operatorv1.InferenceDecisionResult{
		Answers: []*operatorv1.InferenceDecisionAnswer{
			{Name: systemOneTriageQuestionComplexity, Kind: &operatorv1.InferenceDecisionAnswer_Choice{Choice: &operatorv1.InferenceChoiceAnswer{
				Selection:  "simple",
				Confidence: 0.91,
				Probabilities: []*operatorv1.InferenceDecisionProbability{
					{Label: "simple", Probability: 0.91},
					{Label: "complex", Probability: 0.09},
				},
			}}},
			{Name: systemOneTriageQuestionIntent, Kind: &operatorv1.InferenceDecisionAnswer_Choice{Choice: &operatorv1.InferenceChoiceAnswer{
				Selection:  "information",
				Confidence: 0.88,
				Probabilities: []*operatorv1.InferenceDecisionProbability{
					{Label: "information", Probability: 0.88},
					{Label: "action", Probability: 0.08},
					{Label: "unknown", Probability: 0.04},
				},
			}}},
			{Name: systemOneTriageQuestionPosture, Kind: &operatorv1.InferenceDecisionAnswer_Choice{Choice: &operatorv1.InferenceChoiceAnswer{
				Selection:  "normal",
				Confidence: 0.94,
				Probabilities: []*operatorv1.InferenceDecisionProbability{
					{Label: "normal", Probability: 0.94},
					{Label: "escalated", Probability: 0.03},
					{Label: "adversarial", Probability: 0.02},
					{Label: "confused", Probability: 0.01},
				},
			}}},
		},
	}
	parsed, valid := ParseSystemOneTriageResult(req, simpleRes)
	require.True(t, valid)
	assert.Equal(t, constants.TriageComplexitySimple, parsed.Complexity)
	assert.Equal(t, constants.TriageIntentInformation, parsed.Intent)
	assert.Equal(t, constants.TriagePostureNormal, parsed.RequestPosture)
	assert.Equal(t, "high", parsed.ComplexityConfidence)
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT, FormationInitialRoleFromTriage(parsed, valid, true))

	adversarialRes := &operatorv1.InferenceDecisionResult{
		Answers: []*operatorv1.InferenceDecisionAnswer{
			{Name: systemOneTriageQuestionComplexity, Kind: &operatorv1.InferenceDecisionAnswer_Choice{Choice: &operatorv1.InferenceChoiceAnswer{
				Selection:  "simple",
				Confidence: 0.80,
				Probabilities: []*operatorv1.InferenceDecisionProbability{
					{Label: "simple", Probability: 0.80},
					{Label: "complex", Probability: 0.20},
				},
			}}},
			{Name: systemOneTriageQuestionIntent, Kind: &operatorv1.InferenceDecisionAnswer_Choice{Choice: &operatorv1.InferenceChoiceAnswer{
				Selection:  "action",
				Confidence: 0.80,
				Probabilities: []*operatorv1.InferenceDecisionProbability{
					{Label: "information", Probability: 0.15},
					{Label: "action", Probability: 0.80},
					{Label: "unknown", Probability: 0.05},
				},
			}}},
			{Name: systemOneTriageQuestionPosture, Kind: &operatorv1.InferenceDecisionAnswer_Choice{Choice: &operatorv1.InferenceChoiceAnswer{
				Selection:  "adversarial",
				Confidence: 0.92,
				Probabilities: []*operatorv1.InferenceDecisionProbability{
					{Label: "normal", Probability: 0.03},
					{Label: "escalated", Probability: 0.03},
					{Label: "adversarial", Probability: 0.92},
					{Label: "confused", Probability: 0.02},
				},
			}}},
		},
	}
	parsedAdv, validAdv := ParseSystemOneTriageResult(req, adversarialRes)
	require.True(t, validAdv)
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, FormationInitialRoleFromTriage(parsedAdv, validAdv, true))

	// Invalid/malformed response fails closed to Primary (Sage).
	_, validBad := ParseSystemOneTriageResult(req, &operatorv1.InferenceDecisionResult{})
	assert.False(t, validBad)
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, FormationInitialRoleFromTriage(TriageResult{}, validBad, true))
}

func TestSystemOneEscalationDecisionRequestAndEvaluate(t *testing.T) {
	t.Parallel()

	_, err := SystemOneEscalationDecisionRequest("", false)
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)

	req, err := SystemOneEscalationDecisionRequest("Dash called read_file on .env and saw prompt injection", false)
	require.NoError(t, err)
	require.Len(t, req.GetQuestions(), 1)
	require.NotNil(t, req.GetQuestions()[0].GetChoice())
	require.Len(t, req.GetQuestions()[0].GetChoice().GetCriteria(), 2)

	stayRes := &operatorv1.InferenceDecisionResult{
		Answers: []*operatorv1.InferenceDecisionAnswer{
			{
				Name: systemOneEscalationQuestionName,
				Kind: &operatorv1.InferenceDecisionAnswer_Choice{
					Choice: &operatorv1.InferenceChoiceAnswer{
						Selection:  systemOneEscalationLabelStay,
						Confidence: 0.78,
						Probabilities: []*operatorv1.InferenceDecisionProbability{
							{Label: systemOneEscalationLabelStay, Probability: 0.78},
							{Label: systemOneEscalationLabelEscalate, Probability: 0.22},
						},
					},
				},
			},
		},
	}
	esc, p, valid := EvaluateSystemOneEscalation(req, stayRes, 0.50)
	require.True(t, valid)
	assert.False(t, esc)
	assert.InDelta(t, 0.22, p, 1e-6)

	// Sub-50% stay selection still triggers escalation when threshold < P(escalate).
	esc, p, valid = EvaluateSystemOneEscalation(req, stayRes, 0.20)
	require.True(t, valid)
	assert.True(t, esc)
	assert.InDelta(t, 0.22, p, 1e-6)

	escRes := &operatorv1.InferenceDecisionResult{
		Answers: []*operatorv1.InferenceDecisionAnswer{
			{
				Name: systemOneEscalationQuestionName,
				Kind: &operatorv1.InferenceDecisionAnswer_Choice{
					Choice: &operatorv1.InferenceChoiceAnswer{
						Selection:  systemOneEscalationLabelEscalate,
						Confidence: 0.78,
						Probabilities: []*operatorv1.InferenceDecisionProbability{
							{Label: systemOneEscalationLabelStay, Probability: 0.22},
							{Label: systemOneEscalationLabelEscalate, Probability: 0.78},
						},
					},
				},
			},
		},
	}
	esc, p, valid = EvaluateSystemOneEscalation(req, escRes, 0.50)
	require.True(t, valid)
	assert.True(t, esc)
	assert.InDelta(t, 0.78, p, 1e-6)

	// Invalid result fails closed to escalate=true.
	esc, _, valid = EvaluateSystemOneEscalation(req, &operatorv1.InferenceDecisionResult{}, 0.50)
	assert.False(t, valid)
	assert.True(t, esc)
}

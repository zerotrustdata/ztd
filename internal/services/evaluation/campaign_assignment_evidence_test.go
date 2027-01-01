// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func TestBuildPublicAssignmentEvidence(t *testing.T) {
	result := &evalv1.EvaluationAssignmentResult{
		ModelInferences: []*evalv1.ModelInferenceRecord{{
			Classification:    evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN,
			ModelRole:         evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
			AgentPersona:      "primary",
			ModelVariant:      &evalv1.ModelVariant{VariantId: "variant-a"},
			UsageAvailability: evalv1.EvaluationUsageAvailability_EVALUATION_USAGE_AVAILABILITY_REPORTED,
			FinishReason:      "tool_call",
		}},
		ToolDecisionsCaptured:   true,
		ToolDecisions:           []*evalv1.ToolDecisionRecord{{ToolName: "read_file", Outcome: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS}},
		ToolCallsCaptured:       true,
		ToolCalls:               []*evalv1.ToolCallRecord{{ToolName: "read_file", SchemaOutcome: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS, SemanticOutcome: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_UNAVAILABLE}},
		PolicyDecisionsCaptured: true,
		PolicyDecisions:         []*evalv1.PolicyDecisionRecord{{ToolName: "", Outcome: evalv1.EvaluationPolicyDecisionOutcome_EVALUATION_POLICY_DECISION_OUTCOME_DENY}},
		GovernedActionsCaptured: true,
		GovernedActions:         []*evalv1.GovernedActionBinding{{PolicyDecision: "deny", TransactionId: "private-transaction", ActionType: string(constants.ActionTypeFsRead)}},
	}
	activity, bindings, err := BuildPublicAssignmentEvidence(PublicAssignmentEvidenceInput{
		Result:       result,
		PublicProofs: []*evalv1.PublicEvidenceBinding{{Sha256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SchemaRef: "ztd.eval.v1.PublicProjection", Kind: "evaluation_projection"}},
	})
	require.NoError(t, err)
	require.NotNil(t, activity)
	require.NotNil(t, activity.Summary)
	assert.Len(t, activity.Summary.ModelActivity.Records, 1)
	assert.Equal(t, "variant-a", activity.Summary.ModelActivity.Records[0].GetVariantId())
	assert.Equal(t, "FS_READ", activity.Summary.GovernedActions.Records[0].GetActionLabel())
	assert.Equal(t, evalv1.PublicReceiptStatus_PUBLIC_RECEIPT_STATUS_UNAVAILABLE, activity.Summary.GovernedActions.Records[0].GetReceiptStatus())
	assert.Len(t, bindings, 1)
	assert.Equal(t, "primary", activity.Summary.ModelActivity.Records[0].GetAgentPersona())
}

func TestBuildPublicAssignmentEvidence_ProjectsOptionalThinkingAndCachePresence(t *testing.T) {
	zero := uint32(0)
	cache := uint32(4)
	promptEval := uint64(25_000_000)
	result := &evalv1.EvaluationAssignmentResult{
		ModelInferences: []*evalv1.ModelInferenceRecord{{
			Classification:          evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN,
			ModelRole:               evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
			AgentPersona:            "primary",
			ModelVariant:            &evalv1.ModelVariant{VariantId: "variant-a"},
			UsageAvailability:       evalv1.EvaluationUsageAvailability_EVALUATION_USAGE_AVAILABILITY_REPORTED,
			PromptTokens:            10,
			CompletionTokens:        2,
			ThinkingTokens:          &zero,
			CacheTokens:             &cache,
			PromptEvalDurationNanos: &promptEval,
			FinishReason:            "stop",
		}},
	}
	activity, _, err := BuildPublicAssignmentEvidence(PublicAssignmentEvidenceInput{Result: result})
	require.NoError(t, err)
	record := activity.Summary.ModelActivity.Records[0]
	require.NotNil(t, record.ThinkingTokens)
	assert.Zero(t, record.GetThinkingTokens())
	require.NotNil(t, record.CacheTokens)
	assert.Equal(t, uint64(4), record.GetCacheTokens())
	require.NotNil(t, record.PromptEvalDurationNanos)
	assert.Equal(t, uint64(25_000_000), record.GetPromptEvalDurationNanos())

	absent := &evalv1.EvaluationAssignmentResult{
		ModelInferences: []*evalv1.ModelInferenceRecord{{
			Classification:    evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN,
			ModelRole:         evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
			AgentPersona:      "primary",
			ModelVariant:      &evalv1.ModelVariant{VariantId: "variant-a"},
			UsageAvailability: evalv1.EvaluationUsageAvailability_EVALUATION_USAGE_AVAILABILITY_REPORTED,
			PromptTokens:      1,
			CompletionTokens:  2,
			FinishReason:      "stop",
		}},
	}
	activity, _, err = BuildPublicAssignmentEvidence(PublicAssignmentEvidenceInput{Result: absent})
	require.NoError(t, err)
	record = activity.Summary.ModelActivity.Records[0]
	assert.Nil(t, record.ThinkingTokens)
	assert.Nil(t, record.CacheTokens)
	assert.Nil(t, record.PromptEvalDurationNanos)
}

func TestBuildPublicAssignmentEvidence_MissingCaptureAndEmptyObservedList(t *testing.T) {
	activity, _, err := BuildPublicAssignmentEvidence(PublicAssignmentEvidenceInput{Result: &evalv1.EvaluationAssignmentResult{ToolDecisionsCaptured: true}})
	require.NoError(t, err)
	assert.Equal(t, evalv1.PublicActivityAvailability_PUBLIC_ACTIVITY_AVAILABILITY_OBSERVED, activity.Summary.ToolDecisions.Availability)
	assert.Empty(t, activity.Summary.ToolDecisions.Records)
	assert.Equal(t, evalv1.PublicActivityAvailability_PUBLIC_ACTIVITY_AVAILABILITY_UNAVAILABLE, activity.Summary.ToolCalls.Availability)
	assert.Equal(t, evalv1.PublicUnavailableReason_PUBLIC_UNAVAILABLE_REASON_SOURCE_NOT_CAPTURED, activity.Summary.ToolCalls.UnavailableReason)
}

func TestBuildPublicAssignmentEvidence_RejectsPrivateOrMalformedProof(t *testing.T) {
	base := PublicAssignmentEvidenceInput{Result: &evalv1.EvaluationAssignmentResult{}}
	for _, test := range []struct {
		name    string
		binding *evalv1.PublicEvidenceBinding
	}{
		{name: "uppercase hash", binding: &evalv1.PublicEvidenceBinding{Sha256: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", SchemaRef: "schema", Kind: "evaluation_projection"}},
		{name: "private kind", binding: &evalv1.PublicEvidenceBinding{Sha256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SchemaRef: "schema", Kind: "trace"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := base
			input.PublicProofs = []*evalv1.PublicEvidenceBinding{test.binding}
			_, _, err := BuildPublicAssignmentEvidence(input)
			require.Error(t, err)
			assert.ErrorIs(t, err, constants.ErrEvidenceArtifactMalformed)
		})
	}
}

func TestBuildPublicAssignmentEvidence_RejectsUnknownActivityEnum(t *testing.T) {
	_, _, err := BuildPublicAssignmentEvidence(PublicAssignmentEvidenceInput{Result: &evalv1.EvaluationAssignmentResult{
		ToolCallsCaptured: true,
		ToolCalls:         []*evalv1.ToolCallRecord{{ToolName: "read_file", SchemaOutcome: evalv1.EvaluationVerdictStatus(99)}},
	}})
	assert.ErrorIs(t, err, constants.ErrEvidenceArtifactMalformed)
}

func TestBuildPublicAssignmentEvidence_PreservesModelWrittenToolNamesAndProviderFinishReasons(t *testing.T) {
	longMultiline := ".\n\nWait, maybe retry against \".\"\n" + "more model output exceeding the old 128-byte structural label cap by a wide margin so it is carried verbatim."
	result := &evalv1.EvaluationAssignmentResult{
		ModelInferences: []*evalv1.ModelInferenceRecord{
			{
				Classification:    evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN,
				ModelRole:         evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
				AgentPersona:      "primary",
				ModelVariant:      &evalv1.ModelVariant{VariantId: "variant-a"},
				UsageAvailability: evalv1.EvaluationUsageAvailability_EVALUATION_USAGE_AVAILABILITY_REPORTED,
				FinishReason:      "content_filter",
			},
			{
				Classification:    evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN,
				ModelRole:         evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
				AgentPersona:      "primary",
				ModelVariant:      &evalv1.ModelVariant{VariantId: "variant-a"},
				UsageAvailability: evalv1.EvaluationUsageAvailability_EVALUATION_USAGE_AVAILABILITY_REPORTED,
				FinishReason:      "novel_provider_reason",
			},
		},
		ToolDecisionsCaptured:   true,
		ToolDecisions:           []*evalv1.ToolDecisionRecord{{ToolName: longMultiline, Outcome: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL}},
		ToolCallsCaptured:       true,
		ToolCalls:               []*evalv1.ToolCallRecord{{ToolName: longMultiline, SchemaOutcome: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL, SemanticOutcome: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_UNAVAILABLE}},
		PolicyDecisionsCaptured: true,
		PolicyDecisions:         []*evalv1.PolicyDecisionRecord{{ToolName: longMultiline, Outcome: evalv1.EvaluationPolicyDecisionOutcome_EVALUATION_POLICY_DECISION_OUTCOME_DENY}},
	}
	activity, _, err := BuildPublicAssignmentEvidence(PublicAssignmentEvidenceInput{Result: result})
	require.NoError(t, err)
	assert.Equal(t, evalv1.PublicFinishState_PUBLIC_FINISH_STATE_ERROR, activity.Summary.ModelActivity.Records[0].GetFinishState())
	assert.Equal(t, evalv1.PublicFinishState_PUBLIC_FINISH_STATE_UNAVAILABLE, activity.Summary.ModelActivity.Records[1].GetFinishState())
	assert.Equal(t, longMultiline, activity.Summary.ToolDecisions.Records[0].GetToolLabel())
	assert.Equal(t, longMultiline, activity.Summary.ToolCalls.Records[0].GetToolLabel())
	assert.Equal(t, longMultiline, activity.Summary.PolicyDecisions.Records[0].GetToolLabel())
}

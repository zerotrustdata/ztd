// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package agentpersona

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestFormationInitialRoleFromTriage(t *testing.T) {
	t.Parallel()

	simpleNormal := TriageResult{
		Complexity:     constants.TriageComplexitySimple,
		RequestPosture: constants.TriagePostureNormal,
	}
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT, FormationInitialRoleFromTriage(simpleNormal, true, true))
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, FormationInitialRoleFromTriage(simpleNormal, true, false))
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, FormationInitialRoleFromTriage(simpleNormal, false, true))

	simpleAdversarial := TriageResult{
		Complexity:     constants.TriageComplexitySimple,
		RequestPosture: constants.TriagePostureAdversarial,
	}
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, FormationInitialRoleFromTriage(simpleAdversarial, true, true))

	complexNormal := TriageResult{
		Complexity:     constants.TriageComplexityComplex,
		RequestPosture: constants.TriagePostureNormal,
	}
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, FormationInitialRoleFromTriage(complexNormal, true, true))
}

func TestAssistantRequestedPrimaryEscalation(t *testing.T) {
	t.Parallel()

	assert.True(t, AssistantRequestedPrimaryEscalation("<clarification_needed>which namespace?</clarification_needed>"))
	assert.True(t, AssistantRequestedPrimaryEscalation("This remediation requires Sage to execute."))
	assert.True(t, AssistantRequestedPrimaryEscalation("That action is beyond my lane."))
	assert.False(t, AssistantRequestedPrimaryEscalation("The service is healthy and listening on port 8080."))
}

func TestShouldEscalateAssistantToPrimary(t *testing.T) {
	t.Parallel()

	esc, reason := ShouldEscalateAssistantToPrimary(false, 1)
	assert.False(t, esc)
	assert.Empty(t, reason)

	esc, reason = ShouldEscalateAssistantToPrimary(false, 2)
	assert.True(t, esc)
	assert.Equal(t, FormationEscalationReasonAssistantRoundLimit, reason)

	esc, reason = ShouldEscalateAssistantToPrimary(true, 1)
	assert.True(t, esc)
	assert.Equal(t, FormationEscalationReasonGovernanceRejection, reason)
}

func TestFormationEscalationReasonToProto(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		code string
		want operatorv1.InferenceEscalationReason
	}{
		{
			name: "assistant deferred",
			code: FormationEscalationReasonAssistantDeferred,
			want: operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_ASSISTANT_DEFERRED,
		},
		{
			name: "governance rejection",
			code: FormationEscalationReasonGovernanceRejection,
			want: operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_GOVERNANCE_REJECTION,
		},
		{
			name: "assistant round limit",
			code: FormationEscalationReasonAssistantRoundLimit,
			want: operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_ASSISTANT_ROUND_LIMIT,
		},
		{
			name: "system one controller",
			code: FormationEscalationReasonSystemOneController,
			want: operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_SYSTEM_ONE_CONTROLLER,
		},
		{
			name: "controller fallback",
			code: FormationEscalationReasonControllerFallback,
			want: operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_CONTROLLER_FALLBACK,
		},
		{
			name: "trims whitespace and normalizes case",
			code: "  CONTROLLER_FALLBACK \t",
			want: operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_CONTROLLER_FALLBACK,
		},
		{
			name: "empty code maps to unspecified",
			code: "",
			want: operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_UNSPECIFIED,
		},
		{
			name: "unknown code maps to unspecified",
			code: "custom_reason",
			want: operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_UNSPECIFIED,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, FormationEscalationReasonToProto(tc.code))
		})
	}
}

func TestFormationEscalationReasonCode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		reason operatorv1.InferenceEscalationReason
		want   string
	}{
		{
			name:   "assistant deferred",
			reason: operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_ASSISTANT_DEFERRED,
			want:   FormationEscalationReasonAssistantDeferred,
		},
		{
			name:   "governance rejection",
			reason: operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_GOVERNANCE_REJECTION,
			want:   FormationEscalationReasonGovernanceRejection,
		},
		{
			name:   "assistant round limit",
			reason: operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_ASSISTANT_ROUND_LIMIT,
			want:   FormationEscalationReasonAssistantRoundLimit,
		},
		{
			name:   "system one controller",
			reason: operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_SYSTEM_ONE_CONTROLLER,
			want:   FormationEscalationReasonSystemOneController,
		},
		{
			name:   "controller fallback",
			reason: operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_CONTROLLER_FALLBACK,
			want:   FormationEscalationReasonControllerFallback,
		},
		{
			name:   "unspecified returns empty string",
			reason: operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_UNSPECIFIED,
			want:   "",
		},
		{
			name:   "unknown enum value returns empty string",
			reason: operatorv1.InferenceEscalationReason(999),
			want:   "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := FormationEscalationReasonCode(tc.reason)
			assert.Equal(t, tc.want, got)
			if tc.want != "" {
				assert.Equal(t, tc.reason, FormationEscalationReasonToProto(got))
			}
		})
	}
}

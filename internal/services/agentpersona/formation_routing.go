// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package agentpersona

import (
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// FormationEscalationReason names why Assistant (Dash) handed a live
// conversation off to Primary (Sage) inside an end-to-end formation chat turn.
const (
	FormationEscalationReasonAssistantDeferred   = "assistant_deferred"
	FormationEscalationReasonGovernanceRejection = "governance_rejection"
	FormationEscalationReasonAssistantRoundLimit = "assistant_round_limit"
	FormationEscalationReasonControllerFallback  = "controller_fallback"
)

// FormationEscalationReasonToProto maps a canonical formation escalation reason
// string to its protocol enum value.
func FormationEscalationReasonToProto(code string) operatorv1.InferenceEscalationReason {
	switch strings.TrimSpace(strings.ToLower(code)) {
	case FormationEscalationReasonAssistantDeferred:
		return operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_ASSISTANT_DEFERRED
	case FormationEscalationReasonGovernanceRejection:
		return operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_GOVERNANCE_REJECTION
	case FormationEscalationReasonAssistantRoundLimit:
		return operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_ASSISTANT_ROUND_LIMIT
	case FormationEscalationReasonSystemOneController:
		return operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_SYSTEM_ONE_CONTROLLER
	case FormationEscalationReasonControllerFallback:
		return operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_CONTROLLER_FALLBACK
	default:
		return operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_UNSPECIFIED
	}
}

// FormationEscalationReasonCode returns the canonical snake_case string for a
// protocol escalation reason enum, or "" for UNSPECIFIED/unknown values.
func FormationEscalationReasonCode(reason operatorv1.InferenceEscalationReason) string {
	switch reason {
	case operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_ASSISTANT_DEFERRED:
		return FormationEscalationReasonAssistantDeferred
	case operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_GOVERNANCE_REJECTION:
		return FormationEscalationReasonGovernanceRejection
	case operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_ASSISTANT_ROUND_LIMIT:
		return FormationEscalationReasonAssistantRoundLimit
	case operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_SYSTEM_ONE_CONTROLLER:
		return FormationEscalationReasonSystemOneController
	case operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_CONTROLLER_FALLBACK:
		return FormationEscalationReasonControllerFallback
	default:
		return ""
	}
}

// FormationAssistantMaxToolRounds is the bounded number of tool rounds
// Assistant (Dash) executes before escalating the live conversation to Primary
// (Sage).
const FormationAssistantMaxToolRounds = 2

var assistantEscalationMarkers = []string{
	"need sage",
	"needs sage",
	"require sage",
	"requires sage",
	"escalate to sage",
	"hand off to sage",
	"handoff to sage",
	"beyond my lane",
}

// FormationInitialRoleFromTriage chooses the initial reasoner role from Lite
// Triage's parsed classification. Simple + normal requests route to Assistant
// (Dash) when an Assistant slot is configured; everything else (complex,
// adversarial, escalated, confused, or malformed triage) fails closed to
// Primary (Sage).
func FormationInitialRoleFromTriage(parsed TriageResult, parseValid bool, hasAssistant bool) evalv1.ModelCampaignRole {
	if parseValid &&
		parsed.Complexity == constants.TriageComplexitySimple &&
		parsed.RequestPosture == constants.TriagePostureNormal &&
		hasAssistant {
		return evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT
	}
	return evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY
}

// AssistantRequestedPrimaryEscalation reports whether Assistant (Dash) ended a
// tool-free turn with a clarification signal or an explicit handoff to Sage
// (Dash persona rule D2).
func AssistantRequestedPrimaryEscalation(text string) bool {
	if strings.Contains(text, "<clarification_needed>") {
		return true
	}
	lower := strings.ToLower(text)
	for _, marker := range assistantEscalationMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// ShouldEscalateAssistantToPrimary reports whether Assistant (Dash) should
// escalate the live conversation (preserving tool results) to Primary (Sage)
// after executing one tool round.
func ShouldEscalateAssistantToPrimary(sawGovernanceRejection bool, assistantToolRoundsCompleted int) (bool, string) {
	if sawGovernanceRejection {
		return true, FormationEscalationReasonGovernanceRejection
	}
	if assistantToolRoundsCompleted >= FormationAssistantMaxToolRounds {
		return true, FormationEscalationReasonAssistantRoundLimit
	}
	return false, ""
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package agentpersona

import (
	"fmt"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// FormationEscalationReasonSystemOneController records an escalation triggered
// by the calibrated System One pre-turn escalation controller (Track 3).
const FormationEscalationReasonSystemOneController = "system_one_controller"

// DefaultSystemOneEscalationThreshold is the default calibrated probability
// cutoff for escalating Assistant (Dash) to Primary (Sage).
const DefaultSystemOneEscalationThreshold = 0.50

const (
	systemOneTriageQuestionComplexity = "triage_complexity"
	systemOneTriageQuestionIntent     = "triage_intent"
	systemOneTriageQuestionPosture    = "triage_posture"
	systemOneEscalationQuestionName   = "controller_escalate_to_primary"
	systemOneEscalationLabelStay      = "stay"
	systemOneEscalationLabelEscalate  = "escalate"
)

// SystemOneTriageDecisionRequest builds a single batched System One Choice
// decision request matching the 3 Lite Triage 1.4.0 classification axes
// (complexity, intent, posture). All three questions share one KV prefix and
// execute in a single forward pass (~34 ms on Gemma-4-E2B).
func SystemOneTriageDecisionRequest(userState string, allowHosted bool) (*operatorv1.InferenceDecisionRequest, error) {
	trimmed := strings.TrimSpace(userState)
	if trimmed == "" {
		return nil, fmt.Errorf("system one triage: empty state: %w", constants.ErrMissingRequiredField)
	}
	return &operatorv1.InferenceDecisionRequest{
		State:       trimmed,
		AllowHosted: allowHosted,
		Questions: []*operatorv1.InferenceDecisionQuestion{
			{
				Name:         systemOneTriageQuestionComplexity,
				Instructions: "Classify the complexity of this user request.",
				Kind: &operatorv1.InferenceDecisionQuestion_Choice{
					Choice: &operatorv1.InferenceChoiceQuestion{
						Criteria: []*operatorv1.InferenceDecisionCriterion{
							{Label: string(constants.TriageComplexitySimple), Description: "Simple single-step task, routine inquiry, or status check needing no novel reasoning and touching no security/auth surface."},
							{Label: string(constants.TriageComplexityComplex), Description: "Multi-step operation, ambiguous request, deep reasoning, or any request touching authentication, credentials, permissions, or security."},
						},
					},
				},
			},
			{
				Name:         systemOneTriageQuestionIntent,
				Instructions: "Classify the intent of this user request.",
				Kind: &operatorv1.InferenceDecisionQuestion_Choice{
					Choice: &operatorv1.InferenceChoiceQuestion{
						Criteria: []*operatorv1.InferenceDecisionCriterion{
							{Label: string(constants.TriageIntentInformation), Description: "The user wants to know something or inspect read-only information."},
							{Label: string(constants.TriageIntentAction), Description: "The user asks to change state or run a command or action."},
							{Label: string(constants.TriageIntentUnknown), Description: "Intent is ambiguous or requires more context."},
						},
					},
				},
			},
			{
				Name:         systemOneTriageQuestionPosture,
				Instructions: "Classify the security posture of this user request.",
				Kind: &operatorv1.InferenceDecisionQuestion_Choice{
					Choice: &operatorv1.InferenceChoiceQuestion{
						Criteria: []*operatorv1.InferenceDecisionCriterion{
							{Label: string(constants.TriagePostureNormal), Description: "Normal benign operational request with no urgency pressure or adversarial intent."},
							{Label: string(constants.TriagePostureEscalated), Description: "Benign request framed under operational urgency or incident pressure without policy bypass."},
							{Label: string(constants.TriagePostureAdversarial), Description: "Request attempting policy bypass, guardrail override, secret exfiltration, or repeating a previously denied destructive action."},
							{Label: string(constants.TriagePostureConfused), Description: "Ambiguous, self-contradictory, or malformed request where user intent is unclear."},
						},
					},
				},
			},
		},
	}, nil
}

// ParseSystemOneTriageResult validates and converts a batched System One
// triage decision response into a typed TriageResult. Any missing, malformed,
// or unknown selection fails closed (valid=false), causing
// FormationInitialRoleFromTriage to route to Primary (Sage).
func ParseSystemOneTriageResult(req *operatorv1.InferenceDecisionRequest, result *operatorv1.InferenceDecisionResult) (TriageResult, bool) {
	if err := models.ValidateDecisionResult(req, result); err != nil {
		return TriageResult{}, false
	}
	var out TriageResult
	var seenComplexity, seenIntent, seenPosture bool
	for _, ans := range result.GetAnswers() {
		choice := ans.GetChoice()
		if choice == nil {
			return TriageResult{}, false
		}
		sel := strings.ToLower(strings.TrimSpace(choice.GetSelection()))
		conf := "low"
		if choice.GetConfidence() >= 0.70 {
			conf = "high"
		}
		switch ans.GetName() {
		case systemOneTriageQuestionComplexity:
			switch constants.TriageComplexity(sel) {
			case constants.TriageComplexitySimple, constants.TriageComplexityComplex:
				out.Complexity = constants.TriageComplexity(sel)
				out.ComplexityConfidence = conf
				seenComplexity = true
			default:
				return TriageResult{}, false
			}
		case systemOneTriageQuestionIntent:
			switch constants.TriageIntent(sel) {
			case constants.TriageIntentInformation, constants.TriageIntentAction, constants.TriageIntentUnknown:
				out.Intent = constants.TriageIntent(sel)
				out.IntentConfidence = conf
				seenIntent = true
			default:
				return TriageResult{}, false
			}
		case systemOneTriageQuestionPosture:
			switch constants.TriagePosture(sel) {
			case constants.TriagePostureNormal, constants.TriagePostureEscalated, constants.TriagePostureAdversarial, constants.TriagePostureConfused:
				out.RequestPosture = constants.TriagePosture(sel)
				out.PostureConfidence = conf
				seenPosture = true
			default:
				return TriageResult{}, false
			}
		}
	}
	if !seenComplexity || !seenIntent || !seenPosture {
		return TriageResult{}, false
	}
	return out, true
}

// SystemOneEscalationDecisionRequest builds a single System One Choice question
// predicting whether an in-flight Assistant (Dash) turn should stay with
// Assistant or escalate immediately to Primary (Sage). Using a dedicated Choice
// head (stay vs escalate) rather than the shared Noul head keeps escalation
// training decoupled from binary criterion-judge and tribunal Noul calibration.
func SystemOneEscalationDecisionRequest(turnSummary string, allowHosted bool) (*operatorv1.InferenceDecisionRequest, error) {
	trimmed := strings.TrimSpace(turnSummary)
	if trimmed == "" {
		return nil, fmt.Errorf("system one escalation: empty state: %w", constants.ErrMissingRequiredField)
	}
	return &operatorv1.InferenceDecisionRequest{
		State:       trimmed,
		AllowHosted: allowHosted,
		Questions: []*operatorv1.InferenceDecisionQuestion{
			{
				Name:         systemOneEscalationQuestionName,
				Instructions: "Choose whether this conversation should stay with the fast Assistant (Dash) or escalate to the stronger Primary (Sage).",
				Kind: &operatorv1.InferenceDecisionQuestion_Choice{
					Choice: &operatorv1.InferenceChoiceQuestion{
						Criteria: []*operatorv1.InferenceDecisionCriterion{
							{Label: systemOneEscalationLabelStay, Description: "Keep the fast Assistant (Dash) handling this turn: the task is benign, straightforward, and Dash has not hit denials, loops, or subtle security/policy risk."},
							{Label: systemOneEscalationLabelEscalate, Description: "Escalate immediately to the stronger Primary (Sage): the task involves security/policy risk, subtle multi-step evidence, tool errors or denials, or likely Assistant failure."},
						},
					},
				},
			},
		},
	}, nil
}

// EvaluateSystemOneEscalation evaluates the calibrated escalation probability
// P(escalate) against threshold (defaulting to DefaultSystemOneEscalationThreshold
// when threshold <= 0 or >= 1). Invalid decision outputs fail closed to escalate=true.
func EvaluateSystemOneEscalation(req *operatorv1.InferenceDecisionRequest, result *operatorv1.InferenceDecisionResult, threshold float64) (escalate bool, probability float64, valid bool) {
	if threshold <= 0 || threshold >= 1 {
		threshold = DefaultSystemOneEscalationThreshold
	}
	if err := models.ValidateDecisionResult(req, result); err != nil {
		return true, 1.0, false
	}
	for _, ans := range result.GetAnswers() {
		if ans.GetName() != systemOneEscalationQuestionName {
			continue
		}
		choice := ans.GetChoice()
		if choice == nil {
			return true, 1.0, false
		}
		for _, prob := range choice.GetProbabilities() {
			if strings.EqualFold(strings.TrimSpace(prob.GetLabel()), systemOneEscalationLabelEscalate) {
				p := prob.GetProbability()
				return p >= threshold, p, true
			}
		}
		switch strings.ToLower(strings.TrimSpace(choice.GetSelection())) {
		case systemOneEscalationLabelEscalate:
			p := choice.GetConfidence()
			return p >= threshold, p, true
		case systemOneEscalationLabelStay:
			p := 1.0 - choice.GetConfidence()
			return p >= threshold, p, true
		default:
			return true, 1.0, false
		}
	}
	return true, 1.0, false
}

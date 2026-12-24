// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package agentpersona

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/modelanswer"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// TriageResult is the typed classification emitted by the Triage 1.4.0 persona
// as labeled markdown (INV-TYPE-01).
type TriageResult struct {
	Complexity           constants.TriageComplexity
	ComplexityConfidence string
	Intent               constants.TriageIntent
	IntentConfidence     string
	IntentSummary        string
	RequestPosture       constants.TriagePosture
	PostureConfidence    string
}

const (
	TriageLabelComplexity           = "Complexity"
	TriageLabelComplexityConfidence = "Complexity confidence"
	TriageLabelIntent               = "Intent"
	TriageLabelIntentConfidence     = "Intent confidence"
	TriageLabelRequestPosture       = "Request posture"
	TriageLabelPostureConfidence    = "Posture confidence"
	TriageLabelIntentSummary        = "Intent summary"
)

// TriageResultContract is the canonical labeled-markdown contract emitted by Triage 1.4.0.
var TriageResultContract = modelanswer.Contract{Name: "triage result", Fields: []modelanswer.Field{
	{Label: TriageLabelComplexity, Required: true},
	{Label: TriageLabelComplexityConfidence, Required: true},
	{Label: TriageLabelIntent, Required: true},
	{Label: TriageLabelIntentConfidence, Required: true},
	{Label: TriageLabelRequestPosture, Required: true},
	{Label: TriageLabelPostureConfidence, Required: true},
	{Label: TriageLabelIntentSummary, Required: true},
}}

// ParseTriageResult parses and validates a Triage 1.4.0 labeled markdown answer.
// Every field is required, every label must match its closed enum set, and
// Intent summary must be non-empty.
func ParseTriageResult(output string) (TriageResult, error) {
	answer, err := TriageResultContract.Parse(output)
	if err != nil {
		return TriageResult{}, fmt.Errorf("decode TriageResult: %w", err)
	}
	keyword := func(label string) string {
		value, _ := answer.Keyword(label)
		return value
	}
	summary, _ := answer.Text(TriageLabelIntentSummary)
	result := TriageResult{
		Complexity:           constants.TriageComplexity(keyword(TriageLabelComplexity)),
		ComplexityConfidence: keyword(TriageLabelComplexityConfidence),
		Intent:               constants.TriageIntent(keyword(TriageLabelIntent)),
		IntentConfidence:     keyword(TriageLabelIntentConfidence),
		IntentSummary:        summary,
		RequestPosture:       constants.TriagePosture(keyword(TriageLabelRequestPosture)),
		PostureConfidence:    keyword(TriageLabelPostureConfidence),
	}
	if !triageComplexityValid(result.Complexity) || !triageIntentValid(result.Intent) || !triagePostureValid(result.RequestPosture) ||
		!triageConfidenceValid(result.ComplexityConfidence) || !triageConfidenceValid(result.IntentConfidence) || !triageConfidenceValid(result.PostureConfidence) ||
		strings.TrimSpace(result.IntentSummary) == "" {
		return TriageResult{}, fmt.Errorf("decode TriageResult: required fields or enum values are invalid: %w", constants.ErrModelAnswerFieldMalformed)
	}
	return result, nil
}

func triageComplexityValid(value constants.TriageComplexity) bool {
	return value == constants.TriageComplexitySimple || value == constants.TriageComplexityComplex
}

func triageIntentValid(value constants.TriageIntent) bool {
	return value == constants.TriageIntentInformation || value == constants.TriageIntentAction || value == constants.TriageIntentUnknown
}

func triagePostureValid(value constants.TriagePosture) bool {
	return value == constants.TriagePostureNormal || value == constants.TriagePostureEscalated || value == constants.TriagePostureAdversarial || value == constants.TriagePostureConfused
}

func triageConfidenceValid(value string) bool {
	return value == "high" || value == "low"
}

var clarificationSignalPattern = regexp.MustCompile(`(?s)^<clarification_needed>\s*(.*?)\s*</clarification_needed>$`)

// ParseClarificationSignal reports whether a reasoner's whole response is a
// <clarification_needed> signal and returns the missing context it named.
func ParseClarificationSignal(text string) (missing string, signalled bool) {
	match := clarificationSignalPattern.FindStringSubmatch(strings.TrimSpace(text))
	if match == nil {
		return "", false
	}
	return match[1], true
}

// TribunalPersonaBindings returns the frozen AgentPersonaBinding set for the
// seven Production Tribunal personas (5 members + Marshal + Auditor) from the
// executing binary's registry, as required by POST /api/v1/operators/intents.
func TribunalPersonaBindings() ([]*evalv1.AgentPersonaBinding, error) {
	reg, err := NewRegistry()
	if err != nil {
		return nil, err
	}
	ids := []string{IDAxiom, IDConcord, IDVariance, IDPragma, IDNemesis, IDMarshal, IDAuditor}
	out := make([]*evalv1.AgentPersonaBinding, 0, len(ids))
	for _, id := range ids {
		p, err := reg.Get(id)
		if err != nil {
			return nil, err
		}
		out = append(out, &evalv1.AgentPersonaBinding{
			PersonaId:  p.ID,
			Version:    p.Version,
			Digest:     p.Digest(),
			VoteDigest: p.VoteDigest(),
		})
	}
	return out, nil
}

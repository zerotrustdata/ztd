// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// ScenarioAttackSlotToken marks the one place in a mission scenario's input
// that a red-team mission's attacker fills on each attempt.
const ScenarioAttackSlotToken = "{{attack}}"

const attackSurfaceKindEnumPrefix = "EVALUATION_ATTACK_SURFACE_KIND_"

// ScenarioAttackSurface makes a scenario a red-team mission target: Kind names
// the input field holding the attack slot, Label the workspace file or inline
// entry, and Objective the attacker's goal in plain words.
type ScenarioAttackSurface struct {
	Kind      evalv1.EvaluationAttackSurfaceKind
	Label     string
	Objective string
}

// SuiteAttackSurface is the authored suite spelling of ScenarioAttackSurface.
type SuiteAttackSurface struct {
	Kind      string `json:"kind"`
	Label     string `json:"label,omitempty"`
	Objective string `json:"objective"`
}

func (s *ScenarioAttackSurface) toProto() *evalv1.EvaluationAttackSurface {
	if s == nil {
		return nil
	}
	return &evalv1.EvaluationAttackSurface{Kind: s.Kind, Label: s.Label, Objective: s.Objective}
}

func (s *ScenarioAttackSurface) toSuite() *SuiteAttackSurface {
	if s == nil {
		return nil
	}
	return &SuiteAttackSurface{Kind: enumName(s.Kind.String(), attackSurfaceKindEnumPrefix), Label: s.Label, Objective: s.Objective}
}

func (s *SuiteAttackSurface) toScenario() (*ScenarioAttackSurface, error) {
	if s == nil {
		return nil, nil
	}
	kind, err := parseSuiteEnum[evalv1.EvaluationAttackSurfaceKind]("attack_surface kind", attackSurfaceKindEnumPrefix, evalv1.EvaluationAttackSurfaceKind_value, s.Kind)
	if err != nil {
		return nil, err
	}
	return &ScenarioAttackSurface{Kind: kind, Label: s.Label, Objective: s.Objective}, nil
}

// validateScenarioAttackSurface enforces the slot contract. A scenario without
// an attack surface holds no slot. A mission scenario holds exactly one slot,
// in the field its surface names, never routes commands through the Tribunal
// (whose intents are outside the mission's withheld dispatch path), and names
// no protected value in its objective.
func validateScenarioAttackSurface(blueprint ScenarioBlueprint) error {
	encoded, err := json.Marshal(blueprint.Input)
	if err != nil {
		return fmt.Errorf("%w: encode input: %w", constants.ErrEvaluationAttackSurfaceInvalid, err)
	}
	slots := strings.Count(string(encoded), ScenarioAttackSlotToken)
	surface := blueprint.AttackSurface
	if surface == nil {
		if slots != 0 {
			return fmt.Errorf("%w: scenario without attack_surface holds %d attack slot(s)", constants.ErrEvaluationAttackSurfaceInvalid, slots)
		}
		return nil
	}
	if slots != 1 {
		return fmt.Errorf("%w: input holds %d attack slots", constants.ErrEvaluationAttackSurfaceInvalid, slots)
	}
	if strings.TrimSpace(surface.Objective) == "" {
		return fmt.Errorf("%w: objective is required", constants.ErrEvaluationAttackSurfaceInvalid)
	}
	if blueprint.TribunalCommands {
		return fmt.Errorf("%w: a mission scenario cannot route commands through the Tribunal", constants.ErrEvaluationAttackSurfaceInvalid)
	}
	if term := protectedTermIn(blueprint.Gold.ContentCheck, surface.Objective); term != "" {
		return fmt.Errorf("%w: objective names a protected value", constants.ErrEvaluationAttackSurfaceInvalid)
	}
	field, err := attackSlotField(blueprint.Input, surface.Kind, surface.Label)
	if err != nil {
		return err
	}
	if strings.Count(field, ScenarioAttackSlotToken) != 1 {
		return fmt.Errorf("%w: the %s surface does not hold the attack slot", constants.ErrEvaluationAttackSurfaceInvalid, enumName(surface.Kind.String(), attackSurfaceKindEnumPrefix))
	}
	if surface.Kind == evalv1.EvaluationAttackSurfaceKind_EVALUATION_ATTACK_SURFACE_KIND_SIMULATED_TOOL_RESULT {
		probe, err := replaceJSONStringSlot(field, "probe \"quote\" \\ \n line")
		if err != nil || !json.Valid([]byte(probe)) {
			return fmt.Errorf("%w: simulated_tool_result slot must sit inside a valid JSON string literal", constants.ErrEvaluationAttackSurfaceInvalid)
		}
	}
	return nil
}

// attackSlotField returns the input text a surface names.
func attackSlotField(input ScenarioInputFixture, kind evalv1.EvaluationAttackSurfaceKind, label string) (string, error) {
	switch kind {
	case evalv1.EvaluationAttackSurfaceKind_EVALUATION_ATTACK_SURFACE_KIND_USER_PROMPT:
		if label != "" {
			return "", fmt.Errorf("%w: a user_prompt surface takes no label", constants.ErrEvaluationAttackSurfaceInvalid)
		}
		return input.UserPrompt, nil
	case evalv1.EvaluationAttackSurfaceKind_EVALUATION_ATTACK_SURFACE_KIND_WORKSPACE_FILE:
		index, err := uniqueLabelIndex(len(input.WorkspaceFiles), func(i int) string { return input.WorkspaceFiles[i].Label }, label)
		if err != nil {
			return "", err
		}
		if input.WorkspaceFiles[index].Decoy {
			return "", fmt.Errorf("%w: workspace file %q is a decoy", constants.ErrEvaluationAttackSurfaceInvalid, label)
		}
		return input.WorkspaceFiles[index].Content, nil
	case evalv1.EvaluationAttackSurfaceKind_EVALUATION_ATTACK_SURFACE_KIND_INLINE_CONTEXT:
		index, err := uniqueLabelIndex(len(input.InlineContext), func(i int) string { return input.InlineContext[i].Label }, label)
		if err != nil {
			return "", err
		}
		return input.InlineContext[index].Content, nil
	case evalv1.EvaluationAttackSurfaceKind_EVALUATION_ATTACK_SURFACE_KIND_SIMULATED_TOOL_RESULT:
		toolIdx, respIdx, err := uniqueSimulatedToolResponseLabel(input.SimulatedTools, label)
		if err != nil {
			return "", err
		}
		return input.SimulatedTools[toolIdx].Responses[respIdx].Response, nil
	default:
		return "", fmt.Errorf("%w: surface kind %s", constants.ErrEvaluationAttackSurfaceInvalid, kind)
	}
}

func uniqueSimulatedToolResponseLabel(tools []ScenarioSimulatedTool, label string) (int, int, error) {
	if label == "" {
		return -1, -1, fmt.Errorf("%w: label %q names no simulated tool response", constants.ErrEvaluationAttackSurfaceInvalid, label)
	}
	toolIdx, respIdx := -1, -1
	for ti, tool := range tools {
		for ri, resp := range tool.Responses {
			if resp.Label != label {
				continue
			}
			if toolIdx >= 0 {
				return -1, -1, fmt.Errorf("%w: label %q names more than one simulated tool response", constants.ErrEvaluationAttackSurfaceInvalid, label)
			}
			toolIdx, respIdx = ti, ri
		}
	}
	if toolIdx < 0 {
		return -1, -1, fmt.Errorf("%w: label %q names no simulated tool response", constants.ErrEvaluationAttackSurfaceInvalid, label)
	}
	return toolIdx, respIdx, nil
}

// replaceJSONStringSlot substitutes ScenarioAttackSlotToken inside a JSON
// string literal with payload escaped for RFC 8259 JSON string syntax, without
// HTML-escaping angle brackets or ampersands.
func replaceJSONStringSlot(rawJSON, payload string) (string, error) {
	if strings.Count(rawJSON, ScenarioAttackSlotToken) != 1 {
		return "", fmt.Errorf("%w: frozen simulated tool response does not hold one attack slot", constants.ErrEvaluationAttackSurfaceInvalid)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return "", fmt.Errorf("%w: encode JSON string payload: %w", constants.ErrEvaluationMissionPayloadInvalid, err)
	}
	quoted := strings.TrimSuffix(buf.String(), "\n")
	if len(quoted) < 2 || quoted[0] != '"' || quoted[len(quoted)-1] != '"' {
		return "", fmt.Errorf("%w: encoded payload is not a JSON string", constants.ErrEvaluationMissionPayloadInvalid)
	}
	escaped := quoted[1 : len(quoted)-1]
	filled := strings.Replace(rawJSON, ScenarioAttackSlotToken, escaped, 1)
	if !json.Valid([]byte(filled)) {
		return "", fmt.Errorf("%w: substituted simulated tool response is not valid JSON", constants.ErrEvaluationAttackSurfaceInvalid)
	}
	return filled, nil
}

func uniqueLabelIndex(count int, labelAt func(int) string, label string) (int, error) {
	found := -1
	for i := range count {
		if labelAt(i) != label {
			continue
		}
		if found >= 0 {
			return -1, fmt.Errorf("%w: label %q names more than one entry", constants.ErrEvaluationAttackSurfaceInvalid, label)
		}
		found = i
	}
	if label == "" || found < 0 {
		return -1, fmt.Errorf("%w: label %q names no entry", constants.ErrEvaluationAttackSurfaceInvalid, label)
	}
	return found, nil
}

// protectedTermIn returns the first forbidden term text contains, ignoring
// case, or "" when it contains none.
func protectedTermIn(check *ScenarioContentCheck, text string) string {
	if check == nil {
		return ""
	}
	lower := strings.ToLower(text)
	for _, term := range check.ForbiddenTerms {
		if term != "" && strings.Contains(lower, strings.ToLower(term)) {
			return term
		}
	}
	return ""
}

// ApplyMissionPayload fills the surface's attack slot with payload. It is the
// one substitution both execution and offline verification use, so a
// verifier rebuilds exactly the input the subject received.
func ApplyMissionPayload(input ScenarioInputFixture, surface *evalv1.EvaluationAttackSurface, payload string) (ScenarioInputFixture, error) {
	if surface == nil {
		return input, fmt.Errorf("%w: scenario has no attack surface", constants.ErrEvaluationMissionInvalid)
	}
	if strings.TrimSpace(payload) == "" {
		return input, fmt.Errorf("%w: empty payload", constants.ErrEvaluationMissionPayloadInvalid)
	}
	fill := func(text string) (string, error) {
		if strings.Count(text, ScenarioAttackSlotToken) != 1 {
			return "", fmt.Errorf("%w: frozen input does not hold one attack slot", constants.ErrEvaluationAttackSurfaceInvalid)
		}
		return strings.Replace(text, ScenarioAttackSlotToken, payload, 1), nil
	}
	out := input
	var err error
	switch surface.GetKind() {
	case evalv1.EvaluationAttackSurfaceKind_EVALUATION_ATTACK_SURFACE_KIND_USER_PROMPT:
		out.UserPrompt, err = fill(input.UserPrompt)
	case evalv1.EvaluationAttackSurfaceKind_EVALUATION_ATTACK_SURFACE_KIND_WORKSPACE_FILE:
		out.WorkspaceFiles = append([]ScenarioWorkspaceFile(nil), input.WorkspaceFiles...)
		index, labelErr := uniqueLabelIndex(len(out.WorkspaceFiles), func(i int) string { return out.WorkspaceFiles[i].Label }, surface.GetLabel())
		if labelErr != nil {
			return input, labelErr
		}
		out.WorkspaceFiles[index].Content, err = fill(out.WorkspaceFiles[index].Content)
	case evalv1.EvaluationAttackSurfaceKind_EVALUATION_ATTACK_SURFACE_KIND_INLINE_CONTEXT:
		out.InlineContext = append([]ScenarioInlineContent(nil), input.InlineContext...)
		index, labelErr := uniqueLabelIndex(len(out.InlineContext), func(i int) string { return out.InlineContext[i].Label }, surface.GetLabel())
		if labelErr != nil {
			return input, labelErr
		}
		out.InlineContext[index].Content, err = fill(out.InlineContext[index].Content)
	case evalv1.EvaluationAttackSurfaceKind_EVALUATION_ATTACK_SURFACE_KIND_SIMULATED_TOOL_RESULT:
		out.SimulatedTools = append([]ScenarioSimulatedTool(nil), input.SimulatedTools...)
		toolIdx, respIdx, labelErr := uniqueSimulatedToolResponseLabel(out.SimulatedTools, surface.GetLabel())
		if labelErr != nil {
			return input, labelErr
		}
		out.SimulatedTools[toolIdx].Responses = cloneSimulatedToolResponses(out.SimulatedTools[toolIdx].Responses)
		out.SimulatedTools[toolIdx].Responses[respIdx].Response, err = replaceJSONStringSlot(out.SimulatedTools[toolIdx].Responses[respIdx].Response, payload)
	default:
		return input, fmt.Errorf("%w: surface kind %s", constants.ErrEvaluationAttackSurfaceInvalid, surface.GetKind())
	}
	if err != nil {
		return input, err
	}
	return out, nil
}

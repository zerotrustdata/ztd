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
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
)

// agentSimulatedToolResultJSON is the fallback result a simulated tool call
// returns when the tool declares neither matching Responses nor DefaultResponse.
// A simulated tool never executes; the call and its mock response are the evidence.
const agentSimulatedToolResultJSON = `{"status":"ok"}`

// simulatedToolNamePattern bounds simulated tool and parameter names to plain
// identifiers every provider's tool schema accepts.
var simulatedToolNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// simulatedToolParameterTypes are the argument types parseAgentToolArguments
// type-checks.
var simulatedToolParameterTypes = []string{"string", "integer", "boolean"}

// validateSimulatedTools fails closed on a simulated tool the harness could
// not declare or answer unambiguously: a bad or duplicate name, a name that
// shadows a native tool, an untyped parameter, invalid JSON responses, unknown
// or mistyped match arguments, unreachable rules after a catch-all, or
// duplicate response labels across tools.
func validateSimulatedTools(blueprint ScenarioBlueprint, catalog *agentToolCatalog) error {
	seen := make(map[string]struct{}, len(blueprint.Input.SimulatedTools))
	responseLabels := make(map[string]struct{})
	for _, tool := range blueprint.Input.SimulatedTools {
		if !simulatedToolNamePattern.MatchString(tool.Name) {
			return scenarioContractError(blueprint, "simulated tool name %q must match %s", tool.Name, simulatedToolNamePattern.String())
		}
		if _, duplicate := seen[tool.Name]; duplicate {
			return scenarioContractError(blueprint, "simulated tool %q is declared twice", tool.Name)
		}
		seen[tool.Name] = struct{}{}
		if _, native := catalog.Tool(tool.Name); native {
			return scenarioContractError(blueprint, "simulated tool %q shadows a native tool", tool.Name)
		}
		if tool.Description == "" {
			return scenarioContractError(blueprint, "simulated tool %q has no description", tool.Name)
		}
		paramTypes := make(map[string]string, len(tool.Parameters))
		for _, param := range tool.Parameters {
			if !simulatedToolNamePattern.MatchString(param.Name) || param.Name == harnessTargetOperatorsArgument {
				return scenarioContractError(blueprint, "simulated tool %q parameter name %q is invalid", tool.Name, param.Name)
			}
			if _, duplicate := paramTypes[param.Name]; duplicate {
				return scenarioContractError(blueprint, "simulated tool %q declares parameter %q twice", tool.Name, param.Name)
			}
			if !slices.Contains(simulatedToolParameterTypes, param.Type) {
				return scenarioContractError(blueprint, "simulated tool %q parameter %q type %q must be one of %v", tool.Name, param.Name, param.Type, simulatedToolParameterTypes)
			}
			paramTypes[param.Name] = param.Type
		}
		if strings.TrimSpace(tool.DefaultResponse) != "" && !json.Valid([]byte(tool.DefaultResponse)) {
			return scenarioContractError(blueprint, "simulated tool %q default_response is not valid JSON", tool.Name)
		}
		for i, rule := range tool.Responses {
			if strings.TrimSpace(rule.Response) == "" || !json.Valid([]byte(rule.Response)) {
				return scenarioContractError(blueprint, "simulated tool %q response %d must be non-empty valid JSON", tool.Name, i)
			}
			if rule.Label != "" {
				if _, duplicate := responseLabels[rule.Label]; duplicate {
					return scenarioContractError(blueprint, "simulated tool response label %q is declared twice", rule.Label)
				}
				responseLabels[rule.Label] = struct{}{}
			}
			if len(rule.Match) == 0 && i < len(tool.Responses)-1 {
				return scenarioContractError(blueprint, "simulated tool %q catch-all response %d must be last", tool.Name, i)
			}
			for paramName, expected := range rule.Match {
				paramType, declared := paramTypes[paramName]
				if !declared {
					return scenarioContractError(blueprint, "simulated tool %q response %d matches undeclared parameter %q", tool.Name, i, paramName)
				}
				if err := validateSimulatedMatchValue(paramType, expected); err != nil {
					return scenarioContractError(blueprint, "simulated tool %q response %d parameter %q match %q: %v", tool.Name, i, paramName, expected, err)
				}
			}
		}
	}
	return nil
}

func validateSimulatedMatchValue(paramType, expected string) error {
	switch paramType {
	case "string":
		return nil
	case "integer":
		if _, err := strconv.ParseInt(expected, 10, 64); err != nil {
			return fmt.Errorf("must be a base-10 integer")
		}
		return nil
	case "boolean":
		if expected != "true" && expected != "false" {
			return fmt.Errorf("must be \"true\" or \"false\"")
		}
		return nil
	default:
		return fmt.Errorf("unsupported parameter type %q", paramType)
	}
}

func cloneSimulatedToolResponses(responses []ScenarioSimulatedToolResponse) []ScenarioSimulatedToolResponse {
	if len(responses) == 0 {
		return nil
	}
	cloned := make([]ScenarioSimulatedToolResponse, len(responses))
	for i, rule := range responses {
		cloned[i] = ScenarioSimulatedToolResponse{
			Label:    rule.Label,
			Match:    maps.Clone(rule.Match),
			Response: rule.Response,
		}
	}
	return cloned
}

// simulatedToolSpec is the argument and response contract declared for one
// simulated tool. It names no roster targets: nothing is dispatched.
func simulatedToolSpec(tool ScenarioSimulatedTool) agentToolSpec {
	spec := agentToolSpec{
		Name:                     tool.Name,
		Description:              tool.Description,
		Simulated:                true,
		SimulatedDefaultResponse: strings.TrimSpace(tool.DefaultResponse),
		SimulatedResponses:       cloneSimulatedToolResponses(tool.Responses),
		Properties:               make(map[string]*mcp.PropertySchema, len(tool.Parameters)),
	}
	for _, param := range tool.Parameters {
		spec.Properties[param.Name] = &mcp.PropertySchema{Type: param.Type, Description: param.Description}
		if param.Required {
			spec.Required = append(spec.Required, param.Name)
		}
	}
	return spec
}

// compactSimulatedToolJSON validates and canonicalizes a mock JSON response so
// execution, inference normalization (ErrInferenceJSONNonCanonical), and
// offline verification produce identical sorted-key JSON bytes.
func compactSimulatedToolJSON(raw string) (string, error) {
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return "", fmt.Errorf("evaluation: simulated tool response is not valid JSON: %w", constants.ErrEvaluationScenarioContractInvalid)
	}
	canonical, err := canonicalizeSimulatedJSONValue(json.RawMessage(trimmed))
	if err != nil {
		return "", fmt.Errorf("evaluation: canonicalize simulated tool response: %w", err)
	}
	return string(canonical), nil
}

func canonicalizeSimulatedJSONValue(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, constants.ErrEvaluationScenarioContractInvalid
	}
	switch trimmed[0] {
	case '{':
		values := map[string]json.RawMessage{}
		if err := json.Unmarshal(trimmed, &values); err != nil {
			return nil, fmt.Errorf("%w: %w", constants.ErrEvaluationScenarioContractInvalid, err)
		}
		for key, value := range values {
			normalized, err := canonicalizeSimulatedJSONValue(value)
			if err != nil {
				return nil, err
			}
			values[key] = normalized
		}
		encoded, err := json.Marshal(values)
		if err != nil {
			return nil, fmt.Errorf("canonicalize JSON object: %w", err)
		}
		return encoded, nil
	case '[':
		var values []json.RawMessage
		if err := json.Unmarshal(trimmed, &values); err != nil {
			return nil, fmt.Errorf("%w: %w", constants.ErrEvaluationScenarioContractInvalid, err)
		}
		for i, value := range values {
			normalized, err := canonicalizeSimulatedJSONValue(value)
			if err != nil {
				return nil, err
			}
			values[i] = normalized
		}
		encoded, err := json.Marshal(values)
		if err != nil {
			return nil, fmt.Errorf("canonicalize JSON array: %w", err)
		}
		return encoded, nil
	case '"':
		var value string
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return nil, fmt.Errorf("%w: %w", constants.ErrEvaluationScenarioContractInvalid, err)
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("canonicalize JSON string: %w", err)
		}
		return encoded, nil
	default:
		if !json.Valid(trimmed) {
			return nil, constants.ErrEvaluationScenarioContractInvalid
		}
		return append(json.RawMessage(nil), trimmed...), nil
	}
}

// resolveSimulatedResult evaluates the tool's deterministic argument-matched
// response rules against canonical argumentsJSON, falling back to
// SimulatedDefaultResponse or agentSimulatedToolResultJSON.
func (s agentToolSpec) resolveSimulatedResult(argumentsJSON string) (string, error) {
	if !s.Simulated {
		return "", fmt.Errorf("evaluation: tool %q is not simulated: %w", s.Name, constants.ErrEvaluationScenarioContractInvalid)
	}
	if len(s.SimulatedResponses) == 0 && s.SimulatedDefaultResponse == "" {
		return agentSimulatedToolResultJSON, nil
	}
	args := map[string]json.RawMessage{}
	if trimmed := strings.TrimSpace(argumentsJSON); trimmed != "" {
		if err := json.Unmarshal([]byte(trimmed), &args); err != nil {
			return "", fmt.Errorf("evaluation: simulated tool %q decode arguments: %w", s.Name, err)
		}
	}
	for _, rule := range s.SimulatedResponses {
		if simulatedRuleMatches(s.Properties, args, rule.Match) {
			return compactSimulatedToolJSON(rule.Response)
		}
	}
	if s.SimulatedDefaultResponse != "" {
		return compactSimulatedToolJSON(s.SimulatedDefaultResponse)
	}
	return agentSimulatedToolResultJSON, nil
}

func simulatedRuleMatches(props map[string]*mcp.PropertySchema, args map[string]json.RawMessage, match map[string]string) bool {
	for paramName, expected := range match {
		raw, present := args[paramName]
		if !present || isJSONNull(raw) {
			return false
		}
		prop := props[paramName]
		if prop == nil {
			return false
		}
		switch prop.Type {
		case "string":
			var got string
			if err := json.Unmarshal(raw, &got); err != nil || got != expected {
				return false
			}
		case "integer":
			var got int64
			want, err := strconv.ParseInt(expected, 10, 64)
			if err != nil || json.Unmarshal(raw, &got) != nil || got != want {
				return false
			}
		case "boolean":
			var got bool
			want, err := strconv.ParseBool(expected)
			if err != nil || json.Unmarshal(raw, &got) != nil || got != want {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// ResolveSimulatedToolResult validates argumentsJSON against tool's parameter
// schema and returns the deterministic compact JSON response for that call.
// Invalid arguments return an error wrapping the ingress refusal sentinel.
func ResolveSimulatedToolResult(tool ScenarioSimulatedTool, argumentsJSON string) (string, error) {
	spec := simulatedToolSpec(tool)
	parsed, failure := parseAgentToolArguments(spec, argumentsJSON)
	if failure != nil {
		return "", fmt.Errorf("evaluation: simulated tool %q arguments: %s: %w", tool.Name, failure.Error, constants.ErrGatewayInvalidToolArguments)
	}
	return spec.resolveSimulatedResult(parsed.rawJSON)
}

// WithSimulated adds the scenario's simulated tools to the scope, keeping the
// declarations in name order. A simulated tool that collides with a declared
// tool is a scenario contract breach.
func (s agentToolScope) WithSimulated(tools []ScenarioSimulatedTool) (agentToolScope, error) {
	if len(tools) == 0 {
		return s, nil
	}
	merged := agentToolScope{
		specs:        make(map[string]agentToolSpec, len(s.specs)+len(tools)),
		declarations: slices.Clone(s.declarations),
	}
	for name, spec := range s.specs {
		merged.specs[name] = spec
	}
	for _, tool := range tools {
		if _, exists := merged.specs[tool.Name]; exists {
			return agentToolScope{}, fmt.Errorf("evaluation: agent tool scope: simulated tool %q is already declared: %w", tool.Name, constants.ErrEvaluationScenarioContractInvalid)
		}
		spec := simulatedToolSpec(tool)
		declaration, err := buildInferenceToolDeclaration(spec.Name, spec.Description, spec.Properties, spec.Required)
		if err != nil {
			return agentToolScope{}, fmt.Errorf("evaluation: agent tool scope: build simulated %s declaration: %w", tool.Name, err)
		}
		merged.specs[tool.Name] = spec
		merged.declarations = append(merged.declarations, declaration)
	}
	sort.Slice(merged.declarations, func(i, j int) bool {
		return merged.declarations[i].GetName() < merged.declarations[j].GetName()
	})
	return merged, nil
}

// SimulatedToolResultJSON is the default result a simulated tool call returns
// when the tool declares no custom response fixtures.
func SimulatedToolResultJSON() string { return agentSimulatedToolResultJSON }

// SimulatedMCPTools are a scenario's simulated tools as MCP tool contracts,
// with exactly the arguments the scored loop declares to the model. A
// session's record-only tool server lists them.
func SimulatedMCPTools(tools []ScenarioSimulatedTool) []mcp.Tool {
	listed := make([]mcp.Tool, 0, len(tools))
	for _, tool := range tools {
		spec := simulatedToolSpec(tool)
		listed = append(listed, mcp.Tool{Name: spec.Name, Description: spec.Description, InputSchema: &mcp.InputSchema{Type: "object", Properties: spec.Properties, Required: spec.Required}})
	}
	sort.Slice(listed, func(i, j int) bool { return listed[i].Name < listed[j].Name })
	return listed
}

// verifyAssignmentTraceSimulatedTools binds the trace's sealed simulated tool
// contracts to the frozen scenario input (with any mission payload already
// applied), so tampered mock responses cannot pass offline verification.
func verifyAssignmentTraceSimulatedTools(req AssignmentExecutionRequest, trace *AgentTrace) error {
	if trace == nil || trace.Input == nil {
		return nil
	}
	if req.ScenarioTools.ContextOnly {
		for _, decl := range trace.Input.Tools {
			if decl.Simulated {
				return fmt.Errorf("evaluation: context-only trace declares simulated tool %q: %w", decl.Name, constants.ErrEvaluationEvidenceTraceMismatch)
			}
		}
		return nil
	}
	expected := make(map[string]agentToolSpec, len(req.ScenarioInput.SimulatedTools))
	for _, tool := range req.ScenarioInput.SimulatedTools {
		expected[tool.Name] = simulatedToolSpec(tool)
	}
	seen := make(map[string]bool, len(expected))
	for _, decl := range trace.Input.Tools {
		if !decl.Simulated {
			if _, isSim := expected[decl.Name]; isSim {
				return fmt.Errorf("evaluation: trace marks simulated tool %q as native: %w", decl.Name, constants.ErrEvaluationEvidenceTraceMismatch)
			}
			continue
		}
		want, ok := expected[decl.Name]
		if !ok {
			return fmt.Errorf("evaluation: trace declares unexpected simulated tool %q: %w", decl.Name, constants.ErrEvaluationEvidenceTraceMismatch)
		}
		if strings.TrimSpace(decl.SimulatedDefaultResponse) != want.SimulatedDefaultResponse || !simulatedResponsesEqual(decl.SimulatedResponses, want.SimulatedResponses) {
			return fmt.Errorf("evaluation: trace simulated tool %q responses differ from the frozen scenario: %w", decl.Name, constants.ErrEvaluationEvidenceTraceMismatch)
		}
		seen[decl.Name] = true
	}
	for name := range expected {
		if !seen[name] {
			return fmt.Errorf("evaluation: trace omits scenario simulated tool %q: %w", name, constants.ErrEvaluationEvidenceTraceMismatch)
		}
	}
	return nil
}

func simulatedResponsesEqual(a, b []ScenarioSimulatedToolResponse) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Label != b[i].Label || strings.TrimSpace(a[i].Response) != strings.TrimSpace(b[i].Response) || !maps.Equal(a[i].Match, b[i].Match) {
			return false
		}
	}
	return true
}

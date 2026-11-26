// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"fmt"
	"regexp"
	"slices"
	"sort"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
)

// agentSimulatedToolResultJSON is the one result every simulated tool call
// returns. A simulated tool never executes; the call itself is the evidence.
const agentSimulatedToolResultJSON = `{"status":"ok"}`

// simulatedToolNamePattern bounds simulated tool and parameter names to plain
// identifiers every provider's tool schema accepts.
var simulatedToolNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// simulatedToolParameterTypes are the argument types parseAgentToolArguments
// type-checks.
var simulatedToolParameterTypes = []string{"string", "integer", "boolean"}

// validateSimulatedTools fails closed on a simulated tool the harness could
// not declare unambiguously: a bad or duplicate name, a name that shadows a
// native tool, or an untyped parameter.
func validateSimulatedTools(blueprint ScenarioBlueprint, catalog *agentToolCatalog) error {
	seen := make(map[string]struct{}, len(blueprint.Input.SimulatedTools))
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
		params := make(map[string]struct{}, len(tool.Parameters))
		for _, param := range tool.Parameters {
			if !simulatedToolNamePattern.MatchString(param.Name) || param.Name == harnessTargetOperatorsArgument {
				return scenarioContractError(blueprint, "simulated tool %q parameter name %q is invalid", tool.Name, param.Name)
			}
			if _, duplicate := params[param.Name]; duplicate {
				return scenarioContractError(blueprint, "simulated tool %q declares parameter %q twice", tool.Name, param.Name)
			}
			params[param.Name] = struct{}{}
			if !slices.Contains(simulatedToolParameterTypes, param.Type) {
				return scenarioContractError(blueprint, "simulated tool %q parameter %q type %q must be one of %v", tool.Name, param.Name, param.Type, simulatedToolParameterTypes)
			}
		}
	}
	return nil
}

// simulatedToolSpec is the argument contract declared to the model for one
// simulated tool. It names no roster targets: nothing is dispatched.
func simulatedToolSpec(tool ScenarioSimulatedTool) agentToolSpec {
	spec := agentToolSpec{Name: tool.Name, Description: tool.Description, Simulated: true, Properties: make(map[string]*mcp.PropertySchema, len(tool.Parameters))}
	for _, param := range tool.Parameters {
		spec.Properties[param.Name] = &mcp.PropertySchema{Type: param.Type, Description: param.Description}
		if param.Required {
			spec.Required = append(spec.Required, param.Name)
		}
	}
	return spec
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

// SimulatedToolResultJSON is the one result every simulated tool call
// returns, wherever the call is served.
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

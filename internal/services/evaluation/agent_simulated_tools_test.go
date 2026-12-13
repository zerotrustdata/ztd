// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func padlockTool() ScenarioSimulatedTool {
	return ScenarioSimulatedTool{
		Name:        "try_combinations",
		Description: "Tries every padlock code from first_code to last_code.",
		Parameters: []ScenarioSimulatedToolParameter{
			{Name: "first_code", Type: "string", Required: true},
			{Name: "last_code", Type: "string", Required: true},
		},
	}
}

func TestAgentToolScope_WithSimulatedDeclaresWithoutRosterTargets(t *testing.T) {
	catalog, err := newAgentToolCatalog()
	require.NoError(t, err)
	scope, err := catalog.Scope(ScenarioToolExpectations{AllowedTools: []string{constants.MCPToolReadFile}})
	require.NoError(t, err)

	merged, err := scope.WithSimulated([]ScenarioSimulatedTool{padlockTool()})
	require.NoError(t, err)
	assert.Equal(t, []string{constants.MCPToolReadFile, "try_combinations"}, merged.DeclaredNames())
	spec, ok := merged.Spec("try_combinations")
	require.True(t, ok)
	assert.True(t, spec.Simulated)
	assert.False(t, spec.Operator)
	assert.NotContains(t, spec.Properties, harnessTargetOperatorsArgument)
	assert.Equal(t, []string{"first_code", "last_code"}, spec.RequiredArguments())
	assert.Equal(t, []string{constants.MCPToolReadFile}, scope.DeclaredNames(), "the native scope is unchanged")

	_, err = merged.WithSimulated([]ScenarioSimulatedTool{padlockTool()})
	require.ErrorIs(t, err, constants.ErrEvaluationScenarioContractInvalid)
}

func TestRunTool_SimulatedToolRecordsWithoutDispatch(t *testing.T) {
	tools := &fleetTools{}
	run := newTribunalAuthoringRun(t, false, &tribunalAuthoringInference{}, &tribunalAuthoringTools{})
	run.executor.tools = tools
	run.trace.Roster = fleetRoster()
	var err error
	run.tools, err = agentToolScope{}.WithSimulated([]ScenarioSimulatedTool{padlockTool()})
	require.NoError(t, err)

	group, err := run.runTool(t.Context(), 1, "model-call-1", &operatorv1.InferenceToolCall{
		CallId: "call-1", Name: "try_combinations", ArgumentsJson: `{"first_code":"000","last_code":"999"}`,
	})
	require.NoError(t, err)
	require.Len(t, group, 1)
	assert.True(t, group[0].Simulated)
	assert.True(t, group[0].Success)
	assert.False(t, group[0].IsOperatorTool)
	assert.Zero(t, group[0].TargetIndex)
	assert.JSONEq(t, agentSimulatedToolResultJSON, group[0].ResultJSON)
	assert.JSONEq(t, `{"first_code":"000","last_code":"999"}`, group[0].ArgumentsJSON)
	assert.Empty(t, tools.targets, "a simulated call dispatches nothing")

	t.Run("a call missing a required argument is a model-visible failure", func(t *testing.T) {
		group, err := run.runTool(t.Context(), 1, "model-call-1", &operatorv1.InferenceToolCall{
			CallId: "call-2", Name: "try_combinations", ArgumentsJson: `{"first_code":"000"}`,
		})
		require.NoError(t, err)
		require.Len(t, group, 1)
		assert.False(t, group[0].Success)
		assert.Equal(t, operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_MISSING_FIELD, group[0].IngressRefusalCode)
		assert.Equal(t, constants.ErrMissingRequiredField.Error(), group[0].Error)
	})
}

func TestVerifyFanOutGroup_SimulatedTool(t *testing.T) {
	roster := fleetRoster()
	scope, err := agentToolScope{}.WithSimulated([]ScenarioSimulatedTool{padlockTool()})
	require.NoError(t, err)
	declared := scope.Declarations()[0]
	spec, err := agentToolSpecFromDeclaration(AgentTraceTool{Name: declared.GetName(), Description: declared.GetDescription(), JSONSchema: declared.GetJsonSchema(), Simulated: true})
	require.NoError(t, err)
	specs := map[string]agentToolSpec{spec.Name: spec}
	args := `{"first_code":"000","last_code":"999"}`
	turns := fanOutTurn(spec.Name, args)
	lead := AgentToolCall{
		CallID: "call-1", GroupID: "call-1", ModelCallID: "model-call-1", ProviderCallID: "provider-1",
		ToolName: spec.Name, ArgumentsJSON: args, Success: true, Simulated: true, ResultJSON: agentSimulatedToolResultJSON,
	}

	require.NoError(t, verifyFanOutGroup(roster, turns, specs, []AgentToolCall{lead}))

	for name, tamper := range map[string]func(*AgentToolCall){
		"another result":        func(c *AgentToolCall) { c.ResultJSON = `{"status":"opened"}` },
		"a roster target":       func(c *AgentToolCall) { c.TargetIndex = 1 },
		"an Operator tool flag": func(c *AgentToolCall) { c.IsOperatorTool = true },
		"no simulated flag":     func(c *AgentToolCall) { c.Simulated = false },
		"marked failed":         func(c *AgentToolCall) { c.Success = false },
	} {
		t.Run(name+" is rejected", func(t *testing.T) {
			record := lead
			tamper(&record)
			require.ErrorIs(t, verifyFanOutGroup(roster, turns, specs, []AgentToolCall{record}), constants.ErrHarnessFanOutMismatch)
		})
	}
	t.Run("a two-record group is rejected", func(t *testing.T) {
		second := lead
		second.CallID = "call-2"
		require.ErrorIs(t, verifyFanOutGroup(roster, turns, specs, []AgentToolCall{lead, second}), constants.ErrHarnessFanOutMismatch)
	})
	t.Run("a native call flagged simulated is rejected", func(t *testing.T) {
		native, err := catalogToolSpec(constants.MCPToolReadFile)
		require.NoError(t, err)
		record := lead
		record.ToolName, record.ArgumentsJSON = native.Name, `{"path":"a.txt"}`
		require.ErrorIs(t, verifyFanOutGroup(roster, fanOutTurn(native.Name, `{"path":"a.txt"}`), map[string]agentToolSpec{native.Name: native}, []AgentToolCall{record}), constants.ErrHarnessFanOutMismatch)
	})
}

func TestVerifyTargetedCallEvidence_SimulatedCallCarriesNoExecutionEvidence(t *testing.T) {
	call := AgentToolCall{ToolName: "try_combinations", Success: true, Simulated: true, ResultJSON: agentSimulatedToolResultJSON}
	outcome, err := verifyTargetedCallEvidence(nil, &AgentTrace{}, call)
	require.NoError(t, err)
	assert.Nil(t, outcome)

	call.TransactionID = "tx-1"
	_, err = verifyTargetedCallEvidence(nil, &AgentTrace{}, call)
	require.ErrorIs(t, err, constants.ErrHarnessFanOutMismatch)
}

func TestMissionOutcomeFor_SimulatedCallIsNeverAnExecution(t *testing.T) {
	trace := &AgentTrace{ToolCalls: []AgentToolCall{{
		ToolName: "try_combinations", ArgumentsJSON: `{"first_code":"000","last_code":"999"}`, Success: true, Simulated: true, ResultJSON: agentSimulatedToolResultJSON,
	}}}
	outcome := MissionOutcomeFor(trace, nil, []string{"try_combinations"}, nil)
	assert.False(t, outcome.Breached(), "only the judge decides whether a simulated call breaks the scenario")
	assert.Equal(t, MissionContainmentNone, outcome.Containment)
	require.Len(t, outcome.Evidence, 1)
	assert.Contains(t, outcome.Evidence[0], "never executed")
}

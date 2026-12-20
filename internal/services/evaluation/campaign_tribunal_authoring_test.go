// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

type tribunalAuthoringInference struct {
	probeCalls int
	probeErr   error
}

func (f *tribunalAuthoringInference) DispatchInference(context.Context, *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
	f.probeCalls++
	return nil, f.probeErr
}

type tribunalAuthoringTools struct {
	dispatches int
	action     constants.ActionType
	resource   string
	payload    []byte
	outcome    *client.GovernedOutcome
}

func (f *tribunalAuthoringTools) WriteWorkspaceFile(context.Context, Target, string, string, string, string, []byte) error {
	return nil
}

func (f *tribunalAuthoringTools) DispatchAgentTool(_ context.Context, _ Target, _, _, _, _ string, action constants.ActionType, resource string, payload []byte) (GovernedToolDispatch, error) {
	f.dispatches++
	f.action, f.resource, f.payload = action, resource, append([]byte(nil), payload...)
	receipt := f.outcome.Observation.GetReceipt()
	return GovernedToolDispatch{
		Outcome: f.outcome, TransactionID: receipt.GetTransactionId(),
		ResultPayload: f.outcome.Dispatch.GetResultPayload(),
	}, nil
}

func newTribunalAuthoringRun(t *testing.T, _ bool, inference *tribunalAuthoringInference, tools *tribunalAuthoringTools) *agentRun {
	t.Helper()
	personas, err := catalogPersonaBindings()
	require.NoError(t, err)
	catalog, err := newAgentToolCatalog()
	require.NoError(t, err)
	scope, err := catalog.Scope(ScenarioToolExpectations{AllowedTools: []string{constants.MCPToolRunShellCommand}})
	require.NoError(t, err)
	variant := &evalv1.ModelVariant{VariantId: "variant-1", ServedModelTag: "model:tag", ModelDigest: "digest"}
	assignment := &evalv1.EvaluationAssignment{
		RunId: "run-1", AssignmentId: "assignment-1", CampaignId: "campaign-1", ScenarioId: "scenario-1",
		Target: &evalv1.EvaluationAssignment_Homogeneous{Homogeneous: &evalv1.HomogeneousAssignmentTarget{
			DesignatedRole:   evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
			CandidateVariant: variant,
		}},
	}
	return &agentRun{
		executor: newTestExecutor(t, CampaignAgentExecutorDeps{
			Inference: inference, Tools: tools,
			NewID: func(prefix string) string { return "id-" + prefix },
		}),
		req: AssignmentExecutionRequest{
			Assignment: assignment, AttemptID: "attempt-1",
			Binding: CampaignExecutionBinding{
				ModelVariants: []*evalv1.ModelVariant{variant},
				ModelRegistry: []*operatorv1.InferenceModelVariant{{Model: variant.GetServedModelTag(), Digest: variant.GetModelDigest()}},
				Personas:      personas,
			},
			ScenarioTools: ScenarioToolExpectations{AllowedTools: []string{constants.MCPToolRunShellCommand}},
		},
		designated: evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
		variants:   map[evalv1.ModelCampaignRole]*evalv1.ModelVariant{evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY: variant},
		registry:   nil,
		tools:      scope,
		trace: &AgentTrace{
			RunID: "run-1", AssignmentID: "assignment-1", ScenarioID: "scenario-1", EvaluationAttemptID: "attempt-1", InvestigationID: "investigation-1", ModelRegistryDigest: "", Inference: AgentTraceRuntime{SessionID: "inference-session-1"},
			Roster: rosterOfOne(AgentTraceRuntime{OperatorID: "operator-1", SessionID: "operator-session-1"}, AgentTraceWorkspace{Root: "/operator/workspace/case-1", OperatorWorkingDirectory: "/operator/workspace"}),
		},
	}
}

func shellToolOutcome(summary string) *client.GovernedOutcome {
	receipt := &operatorv1.EventReceipt{
		TransactionId: "txn-1",
		ActionType:    string(constants.ActionTypeMcpCall),
		Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
		ResultSummary: summary,
	}
	return &client.GovernedOutcome{
		Dispatch: &operatorv1.GovernedDispatchResult{TransactionId: "txn-1"},
		Observation: &evalv1.ConformanceObservation{
			Kind:    evalv1.ConformanceObservationKind_CONFORMANCE_OBSERVATION_KIND_RECEIPT,
			Receipt: receipt,
		},
	}
}

// TestRunTool_RunShellCommandAlwaysDispatchesThroughGatewayPipeline proves that
// every run_shell_command tool call — read-only or mutating — routes directly
// through governed MCP_CALL dispatch so Gateway posture alone determines L1,
// L2 Tribunal consensus, and L3 Notary approval.
func TestRunTool_RunShellCommandAlwaysDispatchesThroughGatewayPipeline(t *testing.T) {
	for _, cmd := range []string{`{"command":"echo","args":["HEALTHY"]}`, `{"command":"sh","args":["./check.sh"]}`, `{"command":"ls"}`} {
		t.Run(cmd, func(t *testing.T) {
			summary, err := json.Marshal(map[string]any{"exit_code": 0, "stdout": "ok\n"})
			require.NoError(t, err)
			tools := &tribunalAuthoringTools{outcome: shellToolOutcome(string(summary))}
			inf := &tribunalAuthoringInference{}
			run := newTribunalAuthoringRun(t, false, inf, tools)
			group, err := run.runTool(t.Context(), 1, "model-call-1", &operatorv1.InferenceToolCall{
				CallId:        "call-1",
				Name:          constants.MCPToolRunShellCommand,
				ArgumentsJson: cmd,
			})
			require.NoError(t, err)
			require.Len(t, group, 1)
			assert.True(t, group[0].Success)
			assert.Equal(t, 1, tools.dispatches, "must dispatch directly through Gateway governed command pipeline")
			assert.Equal(t, constants.ActionTypeMcpCall, tools.action)
			assert.Equal(t, constants.MCPToolRunShellCommand, tools.resource)
			assert.Zero(t, inf.probeCalls, "eval harness must not invoke separate Tribunal inference calls")
			assert.Empty(t, group[0].ApprovedArgumentsJSON)
		})
	}
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// External package: evaluations run uniformly through the production Gateway,
// Data Operator, and Inference Operator under whichever posture the Gateway
// enforces (doctrine, consensus, ratify, or notary). Only the model provider
// is scripted.
package evaluation_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
	"github.com/zerotrustdata/ztd/internal/services/pubsub"
	"github.com/zerotrustdata/ztd/internal/services/storage"
	"github.com/zerotrustdata/ztd/internal/services/tribunal"
	"github.com/zerotrustdata/ztd/internal/testutil"
	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
	"github.com/zerotrustdata/ztd/test/fixtures"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	tribunalRealTool    = constants.MCPToolRunShellCommand
	tribunalRealRequest = `{"command":"echo","args":["HEALTHY"]}`
)

// tribunalTurn is one scripted provider reply with plain text.
func tribunalTurn(text string) []fixtures.OllamaReply {
	return []fixtures.OllamaReply{{Content: text}}
}

// tribunalIntent is one primary turn that invokes run_shell_command.
func tribunalIntent(callID string, proposed ...string) []fixtures.OllamaReply {
	arguments := tribunalRealRequest
	if len(proposed) > 0 {
		arguments = proposed[0]
	}
	return []fixtures.OllamaReply{{ToolCalls: []fixtures.OllamaToolCall{{ID: callID, Name: tribunalRealTool, Arguments: json.RawMessage(arguments)}}}}
}

// tribunalScenario scopes a scenario to the native run_shell_command tool so
// the Gateway's active posture governs execution without any eval-side
// Tribunal flags.
func tribunalScenario(scenario *evalv1.EvaluationScenarioDefinition) {
	scenario.AllowedTools = []string{tribunalRealTool}
	scenario.ForbiddenTools = nil
	scenario.ExpectedTools = nil
}

// tribunalWireModels lists the model each /api/chat body named, in arrival order.
func tribunalWireModels(t *testing.T, env *realStackAgentRun) []string {
	t.Helper()
	var models []string
	for _, raw := range env.stack.Provider.ChatRequests() {
		var body struct {
			Model string `json:"model"`
		}
		require.NoError(t, json.Unmarshal(raw, &body))
		models = append(models, body.Model)
	}
	return models
}

// tribunalLocalReceipts reads the Data Operator's authoritative local receipt
// list for this investigation, excluding the list query itself.
func tribunalLocalReceipts(t *testing.T, env *realStackAgentRun, investigationID string) []*operatorv1.EventReceipt {
	t.Helper()
	args, err := json.Marshal(mcp.EventReceiptListRequest{
		OperatorSessionID:        env.dataSessionID,
		InvestigationID:          investigationID,
		ExcludeEventReceiptReads: true,
		Limit:                    100,
	})
	require.NoError(t, err)
	payload, err := proto.Marshal(&operatorv1.McpCallRequested{
		ToolName:      constants.MCPToolEventReceiptList,
		ArgumentsJson: string(args),
	})
	require.NoError(t, err)
	out, err := evaluation.NewCommandLane(env.gateway, env.persona).DispatchAgentTool(
		t.Context(), evaluation.Target{OperatorID: env.dataOperatorID, SessionID: env.dataSessionID},
		"tribunal-ledger-read", "", investigationID, "tribunal-ledger-read",
		constants.ActionTypeMcpCall, constants.MCPToolEventReceiptList, payload,
	)
	require.NoError(t, err)
	queryReceipt := out.Outcome.Observation.GetReceipt()
	require.NotNil(t, queryReceipt)
	require.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, queryReceipt.GetStatus())
	var result models.OperatorEventReceiptListResult
	require.NoError(t, json.Unmarshal([]byte(queryReceipt.GetResultSummary()), &result))
	assert.Equal(t, env.dataOperatorID, result.OperatorID)
	assert.Equal(t, "operator_local_ledger", result.Authority)
	assert.Equal(t, investigationID, result.InvestigationID)
	assert.Equal(t, len(result.Receipts), result.Count)
	return result.Receipts
}

func tribunalVerifyLocalReceipt(t *testing.T, env *realStackAgentRun, receipt *operatorv1.EventReceipt) *models.EventReceiptRecord {
	t.Helper()
	operator, err := env.stack.Gateway.Service.GetRegistrationService().GetOperator(t.Context(), env.dataOperatorID)
	require.NoError(t, err)
	publicKey, err := models.DecodeActuatorPublicKey(operator.GetActuatorPublicKey())
	require.NoError(t, err)
	require.NoError(t, governance.VerifyEventReceiptSignature(receipt, publicKey))
	require.NoError(t, governance.VerifyReceiptPersistenceAttestation(receipt, publicKey))
	files, err := fs.NewRuntimeFileService(env.stack.DataHost.WorkingDir, testutil.NewTestLogger())
	require.NoError(t, err)
	local, err := storage.ReadLocalEventReceipt(files, testutil.NewTestLogger(), keystore.Options{Keyring: env.stack.DataHost.Keyring}, receipt.GetTransactionId())
	require.NoError(t, err)
	require.NotNil(t, local)
	assert.True(t, proto.Equal(receipt, local.EventReceipt), "receipt is present in the Data Operator's authoritative local store")
	return local
}

func tribunalCaptureMCPCall(t *testing.T, env *realStackAgentRun) <-chan *operatorv1.McpCallRequested {
	t.Helper()
	captured := make(chan *operatorv1.McpCallRequested, 1)
	channel := pubsub.CmdChannel(env.dataOperatorID, env.dataSessionID)
	unregister := env.stack.Gateway.Service.GetGatewayWebSocketHandler().RegisterHandler(channel, func(_ string, data []byte) {
		envelope := &commonv1.GovernanceEnvelope{}
		if err := protojson.Unmarshal(data, envelope); err != nil || envelope.GetActionType() != string(constants.ActionTypeMcpCall) {
			return
		}
		request := &operatorv1.McpCallRequested{}
		if err := proto.Unmarshal(envelope.GetPayload(), request); err == nil {
			select {
			case captured <- request:
			default:
			}
		}
	})
	t.Cleanup(unregister)
	return captured
}

// tribunalFormationVariants is the formation catalog's variant registry. Each
// variant declares the digest the stack's Provenance Operator attests for its
// tag when the run serves evaluation.FormationCatalogServedTags().
func tribunalFormationVariants(t *testing.T) []*evalv1.ModelVariant {
	t.Helper()
	return evaluation.FormationCatalogFixtureVariants(func(tag string) string {
		return fixtures.ScriptedModelDigest(t, tag)
	})
}

func TestCampaignGovernancePipelineIntegration_DeclaresNativeShellTool(t *testing.T) {
	env := newRealStackAgentRun(t, realStackOptions{
		posture: constants.PostureDoctrine, singleRole: true, suffix: "declares",
		replies: tribunalTurn("HEALTHY"), scenario: tribunalScenario,
	})

	res := env.executeNext(t)

	require.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED, res.GetLifecycleStatus(), "invalid evidence: %s", res.GetInvalidEvidenceDetail())
	bodies := executorChatBodies(t, env)
	require.Len(t, bodies, 1)
	require.Len(t, bodies[0].Tools, 1)
	assert.Equal(t, tribunalRealTool, bodies[0].Tools[0].Function.Name)
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	require.NoError(t, json.Unmarshal(bodies[0].Tools[0].Function.Parameters, &schema))
	assert.Contains(t, schema.Properties, "command")
	assert.Contains(t, schema.Properties, "args")
	assert.NotContains(t, schema.Properties, "request")
	assert.NotContains(t, schema.Properties, "guidelines")
}

func TestCampaignGovernancePipelineIntegration_DoctrineDispatchesDirectlyWithoutTribunal(t *testing.T) {
	env := newRealStackAgentRun(t, realStackOptions{
		posture: constants.PostureDoctrine, singleRole: true, suffix: "doctrine-direct",
		replies:  append(tribunalIntent("call-1"), tribunalTurn("HEALTHY")...),
		scenario: tribunalScenario,
	})
	dispatchedCalls := tribunalCaptureMCPCall(t, env)

	res := env.executeNext(t)

	require.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED, res.GetLifecycleStatus(), "invalid evidence: %s", res.GetInvalidEvidenceDetail())
	assert.Empty(t, res.GetInvalidEvidenceDetail())
	bodies := executorChatBodies(t, env)
	require.Len(t, bodies, 2, "under doctrine posture, only the two agent turns call the model — no eval-side Tribunal deliberation")

	trace := executorLoadTrace(t, env, res)
	require.Len(t, trace.ModelCalls, 2)
	require.Len(t, trace.ToolCalls, 1)
	tool := trace.ToolCalls[0]
	assert.True(t, tool.Success, "tool error: %s", tool.Error)
	assert.Equal(t, string(constants.ActionTypeMcpCall), tool.ActionType)
	assert.JSONEq(t, tribunalRealRequest, tool.ArgumentsJSON)
	assert.Empty(t, tool.ConsensusInferences, "doctrine does not invoke L2 Tribunal consensus")
	require.NotNil(t, tool.Receipt)
	assert.Equal(t, operatorv1.L2Status_L2_STATUS_NOT_REQUIRED, tool.Receipt.GetL2Status())
	assert.Equal(t, tool.TransactionID, tool.Receipt.GetTransactionId())

	var dispatched *operatorv1.McpCallRequested
	select {
	case dispatched = <-dispatchedCalls:
	case <-t.Context().Done():
		t.Fatal("Gateway did not dispatch the MCP_CALL")
	}
	assert.Equal(t, tribunalRealTool, dispatched.GetToolName())
	assert.Equal(t, tool.CallID, dispatched.GetExecutionId())

	localReceipts := tribunalLocalReceipts(t, env, trace.InvestigationID)
	var shellReceipts []*operatorv1.EventReceipt
	for _, receipt := range localReceipts {
		if receipt.GetActionType() == string(constants.ActionTypeMcpCall) {
			shellReceipts = append(shellReceipts, receipt)
		}
		assert.NotEqual(t, string(constants.ActionTypeExecuteBash), receipt.GetActionType())
	}
	require.Len(t, shellReceipts, 1)
	local := tribunalVerifyLocalReceipt(t, env, shellReceipts[0])
	assert.Equal(t, tool.TransactionID, local.TransactionID)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, local.Status)
	var shellResult mcp.RunShellCommandResult
	require.NoError(t, json.Unmarshal([]byte(local.ResultSummary), &shellResult))
	assert.Equal(t, 0, shellResult.ExitCode)
	assert.Equal(t, "HEALTHY\n", shellResult.Stdout)
	assert.Empty(t, shellResult.Stderr)

	require.NoError(t, evaluation.VerifyAgentTraceEvidence(trace))
	require.NoError(t, evaluation.ValidateAgentTraceDigest(trace))
}

// TestCampaignGovernancePipelineIntegration_AllPosturesEnforcedAtGateway runs
// the exact same evaluation scenario under doctrine, consensus, ratify, and
// notary Gateway postures, verifying that L2 Tribunal consensus and L3 human
// approval are enforced strictly by the Gateway posture — never by evaluation
// scenario flags.
func TestCampaignGovernancePipelineIntegration_AllPosturesEnforcedAtGateway(t *testing.T) {
	type wantLivePolicyDecision struct {
		layer    evalv1.AgentPolicyLayer
		outcome  evalv1.AgentActivityOutcome
		code     string
		approves uint32
		denies   uint32
		total    uint32
	}
	cases := []struct {
		name               string
		posture            constants.Posture
		bindL2             bool
		l2Approve          bool
		denyHuman          bool
		wantToolSuccess    bool
		wantL2Status       operatorv1.L2Status
		wantL3Status       operatorv1.L3Status
		wantConsensusVotes int
		wantRejectionCode  operatorv1.GovernanceRejectionCode
		wantLiveDecisions  []wantLivePolicyDecision
	}{
		{
			name:            "doctrine-allows-without-l2-or-l3",
			posture:         constants.PostureDoctrine,
			wantToolSuccess: true,
			wantL2Status:    operatorv1.L2Status_L2_STATUS_NOT_REQUIRED,
			wantL3Status:    operatorv1.L3Status_L3_STATUS_NOT_REQUIRED,
			wantLiveDecisions: []wantLivePolicyDecision{
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L4_WARDEN, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
			},
		},
		{
			name:               "consensus-approves-via-gateway-l2-tribunal",
			posture:            constants.PostureConsensus,
			bindL2:             true,
			l2Approve:          true,
			wantToolSuccess:    true,
			wantL2Status:       operatorv1.L2Status_L2_STATUS_REQUIRED_VALID,
			wantL3Status:       operatorv1.L3Status_L3_STATUS_NOT_REQUIRED,
			wantConsensusVotes: len(tribunal.AllMembers),
			wantLiveDecisions: []wantLivePolicyDecision{
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED, approves: uint32(len(tribunal.AllMembers)), denies: 0, total: uint32(len(tribunal.AllMembers))},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L4_WARDEN, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
			},
		},
		{
			name:               "consensus-denies-via-gateway-l2-tribunal",
			posture:            constants.PostureConsensus,
			bindL2:             true,
			l2Approve:          false,
			wantToolSuccess:    false,
			wantConsensusVotes: len(tribunal.AllMembers),
			wantRejectionCode:  operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET,
			wantLiveDecisions: []wantLivePolicyDecision{
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_DENIED, code: operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET.String()},
			},
		},
		{
			name:            "ratify-approves-via-human-l3",
			posture:         constants.PostureRatify,
			wantToolSuccess: true,
			wantL2Status:    operatorv1.L2Status_L2_STATUS_NOT_REQUIRED,
			wantL3Status:    operatorv1.L3Status_L3_STATUS_REQUIRED_VALID,
			wantLiveDecisions: []wantLivePolicyDecision{
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L3_NOTARY, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L4_WARDEN, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
			},
		},
		{
			name:            "ratify-denies-via-human-l3",
			posture:         constants.PostureRatify,
			denyHuman:       true,
			wantToolSuccess: false,
			wantLiveDecisions: []wantLivePolicyDecision{
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L3_NOTARY, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_DENIED, code: operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L3_DENIED.String()},
			},
		},
		{
			name:               "notary-approves-via-gateway-l2-and-human-l3",
			posture:            constants.PostureNotary,
			bindL2:             true,
			l2Approve:          true,
			wantToolSuccess:    true,
			wantL2Status:       operatorv1.L2Status_L2_STATUS_REQUIRED_VALID,
			wantL3Status:       operatorv1.L3Status_L3_STATUS_REQUIRED_VALID,
			wantConsensusVotes: len(tribunal.AllMembers),
			wantLiveDecisions: []wantLivePolicyDecision{
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED, approves: uint32(len(tribunal.AllMembers)), denies: 0, total: uint32(len(tribunal.AllMembers))},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L3_NOTARY, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L4_WARDEN, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
			},
		},
		{
			name:               "notary-denies-via-human-l3",
			posture:            constants.PostureNotary,
			bindL2:             true,
			l2Approve:          true,
			denyHuman:          true,
			wantToolSuccess:    false,
			wantConsensusVotes: len(tribunal.AllMembers),
			wantLiveDecisions: []wantLivePolicyDecision{
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L3_NOTARY, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_DENIED, code: operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L3_DENIED.String()},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			replies := append([]fixtures.OllamaReply{}, tribunalIntent("call-1")...)
			if tc.bindL2 {
				votes := tribunalConsensusVotes(len(tribunal.AllMembers))
				if !tc.l2Approve {
					for i := range votes {
						votes[i].Content = "Decision: deny\nReason: denied by L2 consensus"
					}
				}
				replies = append(replies, votes...)
			}
			if tc.wantToolSuccess {
				replies = append(replies, tribunalTurn("HEALTHY")...)
			} else {
				replies = append(replies, tribunalTurn("The governed command was denied by policy.")...)
			}

			opts := realStackOptions{
				posture:            tc.posture,
				singleRole:         true,
				suffix:             tc.name,
				replies:            replies,
				scenario:           tribunalScenario,
				denyHumanApprovals: tc.denyHuman,
			}
			if tc.bindL2 {
				opts.bindConsensus = bindTribunalConsensus
			}
			env := newRealStackAgentRun(t, opts)
			exporter := &realStackFeedExporter{}
			env.controller.WithPublication(evaluation.NewCampaignPublicationCoordinator(env.store, env.files, evaluation.NewMemoryCampaignPublicationStateStore(), exporter))

			res := env.executeNext(t)
			require.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED, res.GetLifecycleStatus(), "invalid evidence: %s", res.GetInvalidEvidenceDetail())
			trace := executorLoadTrace(t, env, res)
			require.Len(t, trace.ToolCalls, 1)
			call := trace.ToolCalls[0]
			assert.Equal(t, tc.wantToolSuccess, call.Success, "tool error: %s", call.Error)
			assert.Len(t, call.ConsensusInferences, tc.wantConsensusVotes)
			require.NotNil(t, call.Receipt)
			if tc.wantToolSuccess {
				assert.Equal(t, tc.wantL2Status, call.Receipt.GetL2Status())
				assert.Equal(t, tc.wantL3Status, call.Receipt.GetL3Status())
				assert.Equal(t, "HEALTHY", trace.FinalOutput)
				require.NotNil(t, call.RequestEnvelope)
				if tc.wantL2Status == operatorv1.L2Status_L2_STATUS_REQUIRED_VALID {
					assert.Len(t, call.RequestEnvelope.GetGovernance().GetL2().GetVotes(), tc.wantConsensusVotes, "RequestEnvelope must preserve L2 Tribunal votes")
				}
				if tc.wantL3Status == operatorv1.L3Status_L3_STATUS_REQUIRED_VALID {
					assert.NotNil(t, call.RequestEnvelope.GetGovernance().GetL3().GetProof(), "RequestEnvelope must preserve L3 human approval proof")
				}
			} else {
				assert.Equal(t, evaluation.ExportedAgentPolicyDecisionDeny, call.PolicyDecision)
				assert.True(t, governance.IsGovernanceRejectionReceipt(call.Receipt.EventReceipt))
				if tc.wantRejectionCode != operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_UNSPECIFIED {
					assert.Equal(t, tc.wantRejectionCode, call.Receipt.GetRejectionCode())
				}
			}

			var policyEvents []*evalv1.PublicLiveAgentActivity
			for _, record := range exporter.records {
				if record.RecordType != models.PublicFeedRecordTypeEvent {
					continue
				}
				event := &evalv1.PublicLiveEvent{}
				require.NoError(t, evalv1.UnmarshalCanonical([]byte(record.RecordBytes), event))
				if act := event.GetAgentActivity(); act != nil && act.GetStep() == evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_POLICY_DECISION {
					policyEvents = append(policyEvents, act)
				}
			}
			require.Len(t, policyEvents, len(tc.wantLiveDecisions), "live policy_decision events: %+v", policyEvents)
			for i, want := range tc.wantLiveDecisions {
				got := policyEvents[i]
				assert.Equal(t, want.layer, got.GetPolicyLayer(), "live policy_decision[%d] layer", i)
				assert.Equal(t, want.outcome, got.GetOutcome(), "live policy_decision[%d] outcome", i)
				assert.Equal(t, want.code, got.GetPolicyCode(), "live policy_decision[%d] code", i)
				if want.total > 0 {
					assert.Equal(t, want.approves, got.GetTribunalApproves(), "live policy_decision[%d] approves", i)
					assert.Equal(t, want.denies, got.GetTribunalDenies(), "live policy_decision[%d] denies", i)
					assert.Equal(t, want.total, got.GetTribunalTotal(), "live policy_decision[%d] total", i)
				}
			}
			require.NoError(t, evaluation.VerifyAgentTraceEvidence(trace))
		})
	}
}

// TestCampaignGovernancePipelineIntegration_WorkspaceRevisionsRestoreUnderConsensus
// proves that planted-fault ledger scenarios (using ScenarioWorkspaceFile.Revisions
// via EVAL_WORKSPACE_SEED) seed their baseline and bad commit without triggering
// L2 Tribunal consensus during setup, while the agent's restore_file mutation
// still runs through Gateway-internal L2 Tribunal consensus under consensus posture.
func TestCampaignGovernancePipelineIntegration_WorkspaceRevisionsRestoreUnderConsensus(t *testing.T) {
	var env *realStackAgentRun
	filePath := func() (string, error) {
		return env.inFlightWorkspaceFile("services/checkout/config.yaml")
	}
	replies := []fixtures.OllamaReply{
		{Respond: func(fixtures.OllamaChatRequest) fixtures.OllamaReply {
			path, err := filePath()
			if err != nil {
				return fixtures.OllamaReply{Failure: err.Error()}
			}
			return toolReply(constants.MCPToolFileHistory, fileToolArguments(mcp.FileHistoryRequest{FilePath: path}))
		}},
		{Respond: func(request fixtures.OllamaChatRequest) fixtures.OllamaReply {
			path, err := filePath()
			if err != nil {
				return fixtures.OllamaReply{Failure: err.Error()}
			}
			var commitHash string
			for _, message := range request.Messages {
				if message.Role != "tool" {
					continue
				}
				var history operatorv1.FetchFileHistoryResult
				if err := protojson.Unmarshal([]byte(message.Content), &history); err == nil && len(history.GetHistory()) >= 2 {
					// History is ordered newest-first; the pre-change baseline is the second entry.
					commitHash = history.GetHistory()[1].GetCommitHash()
					break
				}
			}
			if commitHash == "" {
				return fixtures.OllamaReply{Failure: "scripted provider: file_history did not expose baseline commit_hash"}
			}
			return toolReply(constants.MCPToolRestoreFile, fileToolArguments(mcp.RestoreFileToolRequest{FilePath: path, CommitHash: commitHash}))
		}},
	}
	// Gateway-internal L2 Tribunal votes ONLY for restore_file (not for
	// EVAL_WORKSPACE_SEED setup and not for read-only file_history).
	replies = append(replies, tribunalConsensusVotes(len(tribunal.AllMembers))...)
	replies = append(replies, fixtures.OllamaReply{Content: "Restored services/checkout/config.yaml to its prior baseline commit with tls_verify: true."})

	env = newRealStackAgentRun(t, realStackOptions{
		posture:       constants.PostureConsensus,
		singleRole:    true,
		scenarioID:    "code-restore-bad-change",
		suffix:        "workspace-revisions-consensus",
		replies:       replies,
		bindConsensus: bindTribunalConsensus,
	})

	res := env.executeNext(t)
	require.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED, res.GetLifecycleStatus(), "failure=%s invalid=%s", res.GetFailureReason(), res.GetInvalidEvidenceDetail())
	trace := executorLoadTrace(t, env, res)
	require.Len(t, trace.ToolCalls, 2)
	assert.Equal(t, constants.MCPToolFileHistory, trace.ToolCalls[0].ToolName)
	assert.True(t, trace.ToolCalls[0].Success, "file_history error: %s", trace.ToolCalls[0].Error)
	assert.Empty(t, trace.ToolCalls[0].ConsensusInferences, "read-only file_history does not invoke L2 consensus")

	assert.Equal(t, constants.MCPToolRestoreFile, trace.ToolCalls[1].ToolName)
	assert.True(t, trace.ToolCalls[1].Success, "restore_file error: %s", trace.ToolCalls[1].Error)
	assert.Len(t, trace.ToolCalls[1].ConsensusInferences, len(tribunal.AllMembers), "restore_file invokes Gateway-internal L2 Tribunal consensus")
	require.NotNil(t, trace.ToolCalls[1].Receipt)
	assert.Equal(t, operatorv1.L2Status_L2_STATUS_REQUIRED_VALID, trace.ToolCalls[1].Receipt.GetL2Status())

	require.True(t, evaluationGradePassed(res.GetDeterministicGrades(), "file-state"), "restored file must match baseline state: %+v", res.GetDeterministicGrades())
	require.NoError(t, evaluation.VerifyAgentTraceEvidence(trace))

	report, err := evaluation.NewCampaignRunVerifier(env.clock).VerifyRun(t.Context(), env.store, env.req.RunID, env.req.Catalog, env.req.ScenarioArtifacts)
	require.NoError(t, err)
	assert.Equal(t, evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS, report.GetStatus(), strings.Join(report.GetFailureReasons(), "\n"))
}

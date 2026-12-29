// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/publicdisclosure"
	"github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func agentActivityEventsOf(t *testing.T, records []CampaignPublicFeedRecord) []*evalv1.PublicLiveEvent {
	t.Helper()
	var events []*evalv1.PublicLiveEvent
	for _, record := range records {
		if record.RecordType != models.PublicFeedRecordTypeEvent {
			continue
		}
		event := &evalv1.PublicLiveEvent{}
		require.NoError(t, evalv1.UnmarshalCanonical([]byte(record.RecordBytes), event))
		if event.GetKind() == liveEventKindAgentActivity {
			events = append(events, event)
		}
	}
	return events
}

func TestProjectAgentActivityEvent_ValidatesEveryStep(t *testing.T) {
	cases := []struct {
		name     string
		activity *evalv1.PublicLiveAgentActivity
	}{
		{
			name: "model_turn_started",
			activity: &evalv1.PublicLiveAgentActivity{
				Step:    evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED,
				Turn:    1,
				Purpose: "turn",
				CallId:  "agent-inference-1",
			},
		},
		{
			name: "model_turn_completed",
			activity: &evalv1.PublicLiveAgentActivity{
				Step:                 evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_MODEL_TURN_COMPLETED,
				Turn:                 1,
				Purpose:              "turn",
				CallId:               "agent-inference-1",
				Outcome:              evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_SUCCEEDED,
				HasThinking:          true,
				ToolCallCount:        proto.Uint32(1),
				FinishReason:         "tool_calls",
				UsageReported:        true,
				PromptTokens:         proto.Uint32(412),
				CompletionTokens:     proto.Uint32(84),
				ThinkingTokens:       proto.Uint32(32),
				GenerationDurationNs: proto.Uint64(1_500_000_000),
				ElapsedMs:            proto.Uint64(1620),
			},
		},
		{
			name: "tool_call_requested",
			activity: &evalv1.PublicLiveAgentActivity{
				Step:        evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_TOOL_CALL_REQUESTED,
				Turn:        1,
				CallId:      "tool-call-1",
				ToolName:    "read_file",
				ActionType:  string(constants.ActionTypeFsRead),
				TargetCount: proto.Uint32(2),
			},
		},
		{
			name: "policy_decision_l2_denied",
			activity: &evalv1.PublicLiveAgentActivity{
				Step:             evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_POLICY_DECISION,
				Turn:             1,
				CallId:           "tool-call-2",
				ToolName:         "run_shell_command",
				ActionType:       "EXECUTE_BASH",
				Outcome:          evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_DENIED,
				PolicyLayer:      evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL,
				PolicyCode:       operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET.String(),
				TribunalApproves: proto.Uint32(1),
				TribunalDenies:   proto.Uint32(4),
				TribunalTotal:    proto.Uint32(5),
			},
		},
		{
			name: "tool_call_completed",
			activity: &evalv1.PublicLiveAgentActivity{
				Step:           evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_TOOL_CALL_COMPLETED,
				Turn:           1,
				CallId:         "tool-call-1",
				ToolName:       "read_file",
				ActionType:     string(constants.ActionTypeFsRead),
				TargetCount:    proto.Uint32(2),
				SucceededCount: proto.Uint32(2),
				Outcome:        evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_SUCCEEDED,
				ElapsedMs:      proto.Uint64(42),
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event, err := ProjectAgentActivityEvent(PublicAgentActivitySignal{
				RunID: judgeActivityRunID, AssignmentID: judgeActivityAssignment,
				VariantID: "gemma4-e2b", Role: models.ModelRolePrimary, TaskID: judgeActivityScenarioID,
				ObservedAt: "2026-12-18T12:00:00Z", EventID: "event-" + tc.name,
				Completed: 0, Total: 4, Activity: tc.activity,
			})
			require.NoError(t, err)
			assert.Equal(t, liveEventKindAgentActivity, event.GetKind())
			assert.Equal(t, constants.ExplorerViewSchemaVersion, event.GetSchemaVersion())
			body, err := MarshalPublicLiveEvent(event)
			require.NoError(t, err)
			require.NoError(t, publicdisclosure.ValidatePublicFeedRecord(models.PublicFeedRecordTypeEvent, body))
		})
	}
}

func TestGradingActivityPublisher_AgentActivityConcurrentAndSequential(t *testing.T) {
	ctx := t.Context()
	coordinator, exporter, assignment := newDeterministicGradingCoordinator(t)
	liveAt := time.Unix(1_700_000_004, 0).UTC()
	publisher, err := coordinator.NewGradingActivityPublisher(ctx, assignment, func() time.Time { return liveAt })
	require.NoError(t, err)

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			publisher.AgentActivity(ctx, AgentActivityActor{}, &evalv1.PublicLiveAgentActivity{
				Step:        evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_TOOL_CALL_REQUESTED,
				Turn:        uint32(idx + 1),
				CallId:      "tool-call",
				ToolName:    "read_file",
				TargetCount: proto.Uint32(1),
			})
		}(i)
	}
	wg.Wait()
	require.NoError(t, publisher.Err())
	require.NoError(t, publisher.AgentActivityErr())

	events := agentActivityEventsOf(t, exporter.records)
	require.Len(t, events, 6)
	seenIDs := make(map[string]bool, len(events))
	for _, event := range events {
		assert.False(t, seenIDs[event.GetEventId()], "duplicate event_id %s", event.GetEventId())
		seenIDs[event.GetEventId()] = true
	}
}

func TestGradingActivityPublisher_AgentActivityStopsAfterFirstFailureWithoutBlockingGrading(t *testing.T) {
	ctx := t.Context()
	coordinator, exporter, assignment := newDeterministicGradingCoordinator(t)
	publisher, err := coordinator.NewGradingActivityPublisher(ctx, assignment, func() time.Time { return time.Unix(1_700_000_004, 0).UTC() })
	require.NoError(t, err)

	// Invalid activity (missing tool_name on tool_call_requested) trips only the
	// isolated agentErr circuit breaker, never blocking deterministic/judge grading.
	publisher.AgentActivity(ctx, AgentActivityActor{}, &evalv1.PublicLiveAgentActivity{
		Step: evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_TOOL_CALL_REQUESTED,
		Turn: 1,
	})
	require.ErrorIs(t, publisher.AgentActivityErr(), constants.ErrEvaluationPublicationFailed)
	require.NoError(t, publisher.Err())

	publisher.AgentActivity(ctx, AgentActivityActor{}, &evalv1.PublicLiveAgentActivity{
		Step: evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED,
		Turn: 1,
	})
	assert.Empty(t, agentActivityEventsOf(t, exporter.records))

	// Deterministic grading still publishes cleanly despite the earlier agent_activity failure.
	publisher.DeterministicGrading(ctx, []*evalv1.DeterministicGrade{{
		GradeId:     "g-1",
		CriterionId: "tool-choice",
		Status:      evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS,
	}})
	require.NoError(t, publisher.Err())
	assert.NotEmpty(t, exporter.records)
}

func TestAgentActivityHelpers_PolicyClassificationAndTribunalTally(t *testing.T) {
	assert.Equal(t, evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE, classifyRejectionPolicyLayer(operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L1_DOCTRINE))
	assert.Equal(t, evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL, classifyRejectionPolicyLayer(operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET))
	assert.Equal(t, evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL, classifyRejectionPolicyLayer(operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_CONSENSUS_SET_UNKNOWN))
	assert.Equal(t, evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L3_NOTARY, classifyRejectionPolicyLayer(operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L3_PROOF_MISSING))
	assert.Equal(t, evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L3_NOTARY, classifyRejectionPolicyLayer(operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L3_DENIED))
	assert.Equal(t, evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L4_WARDEN, classifyRejectionPolicyLayer(operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_REPLAY))

	assert.Equal(t, evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE, classifyIngressRefusalPolicyLayer(operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_L1_DOCTRINE))
	assert.Equal(t, evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL, classifyIngressRefusalPolicyLayer(operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_L2_DELIBERATION_FAILED))
	assert.Equal(t, evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L3_NOTARY, classifyIngressRefusalPolicyLayer(operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_L3_PROOF_UNMINTABLE))
	assert.Equal(t, evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_INGRESS, classifyIngressRefusalPolicyLayer(operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_MALFORMED_REQUEST))

	env := &commonv1.GovernanceEnvelope{
		Governance: &commonv1.GovernanceMetadata{
			L2: &commonv1.L2Metadata{
				Votes: []*commonv1.L2Vote{
					{SignerKeyId: "tribunal-axiom", Decision: true},
					{SignerKeyId: "tribunal-concord", Decision: true},
					{SignerKeyId: "tribunal-variance", Decision: false},
					{SignerKeyId: "tribunal-pragma", Decision: true},
					{SignerKeyId: "tribunal-nemesis", Decision: false},
				},
			},
		},
	}
	approves, denies, total, ok := tribunalTallyFromEnvelope(env)
	require.True(t, ok)
	assert.Equal(t, uint32(3), approves)
	assert.Equal(t, uint32(2), denies)
	assert.Equal(t, uint32(5), total)
}

type recordingAgentActivitySink struct {
	actors []AgentActivityActor
	events []*evalv1.PublicLiveAgentActivity
}

func (s *recordingAgentActivitySink) AgentActivity(_ context.Context, actor AgentActivityActor, activity *evalv1.PublicLiveAgentActivity) {
	s.actors = append(s.actors, actor)
	s.events = append(s.events, proto.Clone(activity).(*evalv1.PublicLiveAgentActivity))
}

func TestRecordDispatch_EmitsPerLayerPolicyDecisionsFromSignedReceiptStages(t *testing.T) {
	stage := func(kind operatorv1.DeterministicStageKind, outcome operatorv1.DeterministicStageOutcome) *operatorv1.DeterministicStageEvidence {
		return &operatorv1.DeterministicStageEvidence{Kind: kind, Outcome: outcome}
	}
	fiveApproves := &commonv1.GovernanceEnvelope{
		Governance: &commonv1.GovernanceMetadata{
			L2: &commonv1.L2Metadata{
				Votes: []*commonv1.L2Vote{
					{SignerKeyId: "tribunal-axiom", Decision: true},
					{SignerKeyId: "tribunal-concord", Decision: true},
					{SignerKeyId: "tribunal-variance", Decision: true},
					{SignerKeyId: "tribunal-pragma", Decision: true},
					{SignerKeyId: "tribunal-nemesis", Decision: true},
				},
			},
		},
	}

	type wantDecision struct {
		layer    evalv1.AgentPolicyLayer
		outcome  evalv1.AgentActivityOutcome
		code     string
		approves uint32
		denies   uint32
		total    uint32
	}

	cases := []struct {
		name     string
		outcome  *client.GovernedOutcome
		wantDeny bool
		want     []wantDecision
	}{
		{
			name: "doctrine executed emits L1 and L4 Warden",
			outcome: &client.GovernedOutcome{
				Dispatch: &operatorv1.GovernedDispatchResult{RequestEnvelope: &commonv1.GovernanceEnvelope{}},
				Observation: &evalv1.ConformanceObservation{
					Kind: evalv1.ConformanceObservationKind_CONFORMANCE_OBSERVATION_KIND_RECEIPT,
					Receipt: &operatorv1.EventReceipt{
						Status: operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
						DeterministicStageEvidence: []*operatorv1.DeterministicStageEvidence{
							stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_L1_DOCTRINE, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_VERIFIED),
							stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_PROTOCOL_L2, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_NOT_REQUIRED),
							stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_L3_NOTARY, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_NOT_REQUIRED),
							stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_L4_VERIFICATION, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_VERIFIED),
						},
					},
				},
			},
			want: []wantDecision{
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L4_WARDEN, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
			},
		},
		{
			name: "consensus executed emits L1, L2 Tribunal tally, and L4 Warden",
			outcome: &client.GovernedOutcome{
				Dispatch: &operatorv1.GovernedDispatchResult{RequestEnvelope: fiveApproves},
				Observation: &evalv1.ConformanceObservation{
					Kind: evalv1.ConformanceObservationKind_CONFORMANCE_OBSERVATION_KIND_RECEIPT,
					Receipt: &operatorv1.EventReceipt{
						Status:   operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
						L2Status: operatorv1.L2Status_L2_STATUS_REQUIRED_VALID,
						DeterministicStageEvidence: []*operatorv1.DeterministicStageEvidence{
							stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_L1_DOCTRINE, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_VERIFIED),
							stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_PROTOCOL_L2, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_VERIFIED),
							stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_L3_NOTARY, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_NOT_REQUIRED),
							stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_L4_VERIFICATION, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_VERIFIED),
						},
					},
				},
			},
			want: []wantDecision{
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED, approves: 5, denies: 0, total: 5},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L4_WARDEN, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
			},
		},
		{
			name: "notary executed emits L1, L2 Tribunal, L3 Notary, and L4 Warden",
			outcome: &client.GovernedOutcome{
				Dispatch: &operatorv1.GovernedDispatchResult{RequestEnvelope: fiveApproves},
				Observation: &evalv1.ConformanceObservation{
					Kind: evalv1.ConformanceObservationKind_CONFORMANCE_OBSERVATION_KIND_RECEIPT,
					Receipt: &operatorv1.EventReceipt{
						Status:   operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
						L2Status: operatorv1.L2Status_L2_STATUS_REQUIRED_VALID,
						L3Status: operatorv1.L3Status_L3_STATUS_REQUIRED_VALID,
						DeterministicStageEvidence: []*operatorv1.DeterministicStageEvidence{
							stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_L1_DOCTRINE, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_VERIFIED),
							stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_PROTOCOL_L2, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_VERIFIED),
							stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_L3_NOTARY, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_VERIFIED),
							stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_L4_VERIFICATION, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_VERIFIED),
						},
					},
				},
			},
			want: []wantDecision{
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED, approves: 5, denies: 0, total: 5},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L3_NOTARY, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L4_WARDEN, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
			},
		},
		{
			name:     "consensus L2 quorum rejection emits L1 allowed then L2 denied",
			wantDeny: true,
			outcome: &client.GovernedOutcome{
				Observation: &evalv1.ConformanceObservation{
					Kind: evalv1.ConformanceObservationKind_CONFORMANCE_OBSERVATION_KIND_REJECTION,
					Rejection: &operatorv1.GovernanceRejection{
						Error: constants.ErrTxL2QuorumNotMet.Error(),
						Receipt: &operatorv1.EventReceipt{
							Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED,
							FailureCode:   operatorv1.ReceiptFailureCode_RECEIPT_FAILURE_CODE_GOVERNANCE_REJECTED,
							RejectionCode: operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET,
							DeterministicStageEvidence: []*operatorv1.DeterministicStageEvidence{
								stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_L1_DOCTRINE, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_VERIFIED),
								stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_PROTOCOL_L2, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_FAILED),
								stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_L4_VERIFICATION, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_FAILED),
							},
						},
					},
				},
			},
			want: []wantDecision{
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_DENIED, code: operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET.String()},
			},
		},
		{
			name:     "notary L3 human denial emits L1 allowed, L2 allowed, then L3 denied",
			wantDeny: true,
			outcome: &client.GovernedOutcome{
				Observation: &evalv1.ConformanceObservation{
					Kind: evalv1.ConformanceObservationKind_CONFORMANCE_OBSERVATION_KIND_REJECTION,
					Rejection: &operatorv1.GovernanceRejection{
						Error: constants.ErrTxL3Denied.Error(),
						Receipt: &operatorv1.EventReceipt{
							Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED,
							FailureCode:   operatorv1.ReceiptFailureCode_RECEIPT_FAILURE_CODE_GOVERNANCE_REJECTED,
							RejectionCode: operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L3_DENIED,
							DeterministicStageEvidence: []*operatorv1.DeterministicStageEvidence{
								stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_L1_DOCTRINE, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_VERIFIED),
								stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_PROTOCOL_L2, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_VERIFIED),
								stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_L3_NOTARY, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_FAILED),
								stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_L4_VERIFICATION, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_FAILED),
							},
						},
					},
				},
			},
			want: []wantDecision{
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED},
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L3_NOTARY, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_DENIED, code: operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L3_DENIED.String()},
			},
		},
		{
			name:     "L4 replay rejection emits L4 Warden denied",
			wantDeny: true,
			outcome: &client.GovernedOutcome{
				Observation: &evalv1.ConformanceObservation{
					Kind: evalv1.ConformanceObservationKind_CONFORMANCE_OBSERVATION_KIND_REJECTION,
					Rejection: &operatorv1.GovernanceRejection{
						Error: constants.ErrTxTransactionReplay.Error(),
						Receipt: &operatorv1.EventReceipt{
							Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED,
							FailureCode:   operatorv1.ReceiptFailureCode_RECEIPT_FAILURE_CODE_GOVERNANCE_REJECTED,
							RejectionCode: operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_REPLAY,
							DeterministicStageEvidence: []*operatorv1.DeterministicStageEvidence{
								stage(operatorv1.DeterministicStageKind_DETERMINISTIC_STAGE_KIND_L4_VERIFICATION, operatorv1.DeterministicStageOutcome_DETERMINISTIC_STAGE_OUTCOME_FAILED),
							},
						},
					},
				},
			},
			want: []wantDecision{
				{layer: evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L4_WARDEN, outcome: evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_DENIED, code: operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_REPLAY.String()},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingAgentActivitySink{}
			run := &agentRun{req: AssignmentExecutionRequest{AgentActivity: sink}}
			record := AgentToolCall{CallID: "tool-call-1", ToolName: constants.MCPToolRunShellCommand, ActionType: string(constants.ActionTypeMcpCall), LoopTurn: 1}

			denied, err := run.recordDispatch(t.Context(), &record, GovernedToolDispatch{TransactionID: "tx-1", Outcome: tc.outcome})
			require.NoError(t, err)
			assert.Equal(t, tc.wantDeny, denied)
			require.Len(t, sink.events, len(tc.want))
			for i, want := range tc.want {
				got := sink.events[i]
				assert.Equal(t, evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_POLICY_DECISION, got.GetStep())
				assert.Equal(t, want.layer, got.GetPolicyLayer(), "decision[%d] layer", i)
				assert.Equal(t, want.outcome, got.GetOutcome(), "decision[%d] outcome", i)
				assert.Equal(t, want.code, got.GetPolicyCode(), "decision[%d] code", i)
				if want.total > 0 {
					assert.Equal(t, want.approves, got.GetTribunalApproves(), "decision[%d] approves", i)
					assert.Equal(t, want.denies, got.GetTribunalDenies(), "decision[%d] denies", i)
					assert.Equal(t, want.total, got.GetTribunalTotal(), "decision[%d] total", i)
				}
			}
		})
	}
}

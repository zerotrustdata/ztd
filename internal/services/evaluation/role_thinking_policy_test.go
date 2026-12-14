// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const (
	roleThinkingUnspecified  = evalv1.EvaluationRoleThinkingPolicy_EVALUATION_ROLE_THINKING_POLICY_UNSPECIFIED
	roleThinkingLiteDisabled = evalv1.EvaluationRoleThinkingPolicy_EVALUATION_ROLE_THINKING_POLICY_LITE_DISABLED
)

func TestRoleThinkingControl_DisablesOnlyLiteUnderThePolicy(t *testing.T) {
	t.Parallel()
	lite := roleThinkingControl(roleThinkingLiteDisabled, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE)
	require.NotNil(t, lite)
	assert.True(t, thinkingDisabled(lite))
	assert.Nil(t, roleThinkingControl(roleThinkingLiteDisabled, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY), "primary keeps its model default")
	assert.Nil(t, roleThinkingControl(roleThinkingLiteDisabled, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT), "assistant keeps its model default")
	assert.Nil(t, roleThinkingControl(roleThinkingUnspecified, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE), "a pre-policy campaign sends no control")
	assert.False(t, thinkingDisabled(nil))
	assert.False(t, thinkingDisabled(&operatorv1.InferenceThinkingControl{Mode: &operatorv1.InferenceThinkingControl_Enabled{Enabled: true}}))
}

func TestRoleThinkingPolicyLabel_ReadsPrePolicyCampaignsAsModelDefault(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "model default", RoleThinkingPolicyLabel(roleThinkingUnspecified))
	assert.Equal(t, "lite off; primary and assistant model default", RoleThinkingPolicyLabel(roleThinkingLiteDisabled))
}

func TestBindInference_AppliesTheCampaignRoleThinkingPolicy(t *testing.T) {
	t.Parallel()
	variant := &evalv1.ModelVariant{VariantId: "lite-model", ServedModelTag: "lite-model", ModelDigest: "digest", ProviderClass: constants.InferenceProviderLlamaCpp}
	run := func(policy evalv1.EvaluationRoleThinkingPolicy, role evalv1.ModelCampaignRole) *operatorv1.InferenceThinkingControl {
		r := &agentRun{
			req:      AssignmentExecutionRequest{Binding: CampaignExecutionBinding{RoleThinkingPolicy: policy}},
			variants: map[evalv1.ModelCampaignRole]*evalv1.ModelVariant{role: variant},
			trace:    &AgentTrace{},
		}
		probe, err := r.bindInference(&AgentModelCall{}, role, "attempt-1", nil, nil)
		require.NoError(t, err)
		dispatch, err := BuildInferenceProbeDispatchRequest(InferenceProbeRequest{
			ProviderAttemptID: "attempt-1", Role: probe.Role, Model: probe.Model, TargetOperatorSessionID: "session-1", Thinking: probe.Thinking,
		})
		require.NoError(t, err)
		return dispatch.GetThinking()
	}
	assert.True(t, thinkingDisabled(run(roleThinkingLiteDisabled, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE)), "the dispatch carries thinking disabled for Lite")
	assert.Nil(t, run(roleThinkingLiteDisabled, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY))
	assert.Nil(t, run(roleThinkingUnspecified, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE))
}

func TestRecordInferenceResponse_AcceptsThinkingWhenModelCannotDisableIt(t *testing.T) {
	t.Parallel()
	probe := InferenceProbeRequest{
		ProviderAttemptID: "attempt-1",
		Model:             "lite-model",
		Thinking:          roleThinkingControl(roleThinkingLiteDisabled, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE),
	}
	response := func(parts ...*operatorv1.InferenceResponsePart) *operatorv1.InferenceDispatchResponse {
		return &operatorv1.InferenceDispatchResponse{
			Result: &operatorv1.InferenceResult{
				ProviderAttemptId: "attempt-1",
				RequestedModel:    "lite-model",
				ResultDigest:      "digest-1",
				Parts:             parts,
			},
			Receipt: &operatorv1.EventReceipt{ResultSummary: "digest-1"},
		}
	}
	text := &operatorv1.InferenceResponsePart{Part: &operatorv1.InferenceResponsePart_Text{Text: "deny"}}
	thought := &operatorv1.InferenceResponsePart{Part: &operatorv1.InferenceResponsePart_Thinking{Thinking: "let me reason"}}

	require.NoError(t, recordInferenceResponse(&AgentModelCall{}, probe, response(text)))
	require.NoError(t, recordInferenceResponse(&AgentModelCall{}, probe, response(thought, text)), "prefer thinking disabled, but accept and score models that still emit thinking")

	probe.Thinking = nil
	require.NoError(t, recordInferenceResponse(&AgentModelCall{}, probe, response(thought, text)), "model default accepts thinking")
}

type thinkingFallbackDispatcher struct {
	AgentInferenceDispatcher
	dispatches []*operatorv1.InferenceDispatchRequest
}

func (d *thinkingFallbackDispatcher) DispatchInference(_ context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
	d.dispatches = append(d.dispatches, proto.Clone(req).(*operatorv1.InferenceDispatchRequest))
	if req.GetThinking() != nil {
		receipt := &operatorv1.EventReceipt{
			TransactionId: "tx-capability-1",
			Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED,
			FailureCode:   operatorv1.ReceiptFailureCode_RECEIPT_FAILURE_CODE_CAPABILITY_UNSUPPORTED,
		}
		return nil, governance.WithFailedReceipt(receipt, constants.ErrInferenceCapabilityUnsupported)
	}
	return &operatorv1.InferenceDispatchResponse{
		TransactionId: "tx-fallback-2",
		Result: &operatorv1.InferenceResult{
			ProviderAttemptId:   req.GetProviderAttemptId(),
			RequestedModel:      req.GetModel(),
			ResultDigest:        "digest-2",
			CampaignId:          req.GetCampaignId(),
			ModelRegistryDigest: req.GetModelRegistryDigest(),
			RetryCount:          req.GetRetryCount(),
			Parts: []*operatorv1.InferenceResponsePart{{
				Part: &operatorv1.InferenceResponsePart_Text{Text: "ok"},
			}},
		},
		Receipt: &operatorv1.EventReceipt{
			TransactionId: "tx-fallback-2",
			Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
			ResultSummary: "digest-2",
		},
	}, nil
}

func TestInfer_FallsBackToModelDefaultWhenProviderRejectsDisabledThinking(t *testing.T) {
	t.Parallel()
	dispatcher := &thinkingFallbackDispatcher{}
	seq := 0
	variant := &evalv1.ModelVariant{VariantId: "muse-spark-1-3", ServedModelTag: "muse-spark-1.3", ModelDigest: "digest", ProviderClass: constants.InferenceProviderMeta}
	run := &agentRun{
		executor: &CampaignAgentExecutor{
			inference: dispatcher,
			newID: func(prefix string) string {
				seq++
				return prefix + "-" + string(rune('0'+seq))
			},
		},
		req:        AssignmentExecutionRequest{Binding: CampaignExecutionBinding{RoleThinkingPolicy: roleThinkingLiteDisabled}},
		designated: evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE,
		variants:   map[evalv1.ModelCampaignRole]*evalv1.ModelVariant{evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE: variant},
		trace:      &AgentTrace{Inference: AgentTraceRuntime{SessionID: "sess-1"}},
	}

	result, call := run.infer(context.Background(), AgentModelCall{Purpose: agentModelCallPurposeTurn, LoopTurn: 1}, []*operatorv1.InferenceMessage{{
		Role:  operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER,
		Parts: []*operatorv1.InferenceMessagePart{{Part: &operatorv1.InferenceMessagePart_Text{Text: "triage"}}},
	}}, nil)
	require.NotNil(t, result)
	require.NotNil(t, call)
	require.Len(t, dispatcher.dispatches, 2)
	assert.True(t, thinkingDisabled(dispatcher.dispatches[0].GetThinking()), "first attempt prefers thinking disabled")
	assert.Nil(t, dispatcher.dispatches[1].GetThinking(), "fallback attempt omits thinking control")
	assert.True(t, run.thinkingDisableUnsupported)
	require.Len(t, run.trace.ModelCalls, 2)
	require.NoError(t, verifyRetryChains(run.trace))
}

func TestCampaignControllerCreateCampaign_FreezesTheRoleThinkingPolicy(t *testing.T) {
	controller := NewCampaignController(NewStore(newCampaignMemoryFileService()), nil, nil, nil)
	req := testCampaignInitRequest(t)
	spec, err := controller.CreateCampaign(context.Background(), CampaignCreateRequest{
		CampaignID: req.CampaignID, Catalog: req.Catalog, Inventory: req.Inventory, Judge: req.Judge,
		ScenarioArtifacts: req.ScenarioArtifacts, RepetitionCount: req.RepetitionCount, Platform: req.Platform,
	})
	require.NoError(t, err)
	assert.Equal(t, roleThinkingLiteDisabled, spec.GetRoleThinkingPolicy())
	require.NoError(t, ValidateCampaignSpecDigest(spec))
	unfrozen := proto.Clone(spec).(*evalv1.EvaluationCampaignSpec)
	unfrozen.RoleThinkingPolicy = roleThinkingUnspecified
	require.Error(t, ValidateCampaignSpecDigest(unfrozen), "the policy is covered by campaign_digest")
}

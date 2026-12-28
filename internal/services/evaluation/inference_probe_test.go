// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestBuildInferenceProbeDispatchRequest_CampaignModeRequiresCompleteBinding(t *testing.T) {
	t.Parallel()
	modelDigest := strings.Repeat("a", 64)
	variants := []*operatorv1.InferenceModelVariant{{Model: "probe-model", Digest: modelDigest}}
	registryDigest, err := models.ComputeInferenceModelRegistryDigest("campaign-1", variants)
	require.NoError(t, err)
	req, err := BuildInferenceProbeDispatchRequest(InferenceProbeRequest{
		ProviderAttemptID:       "attempt-1",
		Role:                    models.InferenceModelRolePrimary,
		Model:                   "probe-model",
		ModelDigest:             modelDigest,
		TargetOperatorSessionID: "sess-inf-1",
		CampaignID:              "campaign-1",
		ModelRegistryDigest:     registryDigest,
		ModelRegistry:           variants,
	})
	require.NoError(t, err)
	assert.Equal(t, "campaign-1", req.GetCampaignId())
	assert.Equal(t, modelDigest, req.GetModelDigest())
	assert.Equal(t, registryDigest, req.GetModelRegistryDigest())
}

func TestBuildInferenceProbeDispatchRequest_RejectsIncompleteCampaignBinding(t *testing.T) {
	t.Parallel()
	_, err := BuildInferenceProbeDispatchRequest(InferenceProbeRequest{
		ProviderAttemptID:       "attempt-1",
		Role:                    models.InferenceModelRolePrimary,
		Model:                   "probe-model",
		TargetOperatorSessionID: "sess-inf-1",
		CampaignID:              "campaign-1",
	})
	require.ErrorIs(t, err, constants.ErrInferenceModelRegistryInvalid)
}

func TestBuildInferenceProbeDispatchRequest_UsesCustomMessagesWhenProvided(t *testing.T) {
	t.Parallel()
	req, err := BuildInferenceProbeDispatchRequest(InferenceProbeRequest{
		ProviderAttemptID:       "attempt-1",
		Role:                    models.InferenceModelRolePrimary,
		Model:                   "probe-model",
		TargetOperatorSessionID: "sess-inf-1",
		Messages: []*operatorv1.InferenceMessage{{
			Role:  operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER,
			Parts: []*operatorv1.InferenceMessagePart{{Part: &operatorv1.InferenceMessagePart_Text{Text: "custom"}}},
		}},
		Stream: true,
	})
	require.NoError(t, err)
	assert.True(t, req.GetStream())
	assert.Equal(t, "custom", req.GetMessages()[0].GetParts()[0].GetText())
}

func TestBuildInferenceProbeDispatchRequest_DecisionClearsChatAndSeedFields(t *testing.T) {
	t.Parallel()
	seed := int32(42)
	req, err := BuildInferenceProbeDispatchRequest(InferenceProbeRequest{
		ProviderAttemptID:       "attempt-dec-1",
		Role:                    models.InferenceModelRoleLite,
		Model:                   "controller-model",
		TargetOperatorSessionID: "sess-inf-1",
		Decision: &operatorv1.InferenceDecisionRequest{
			State: "status check",
		},
		Messages: []*operatorv1.InferenceMessage{{
			Role:  operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER,
			Parts: []*operatorv1.InferenceMessagePart{{Part: &operatorv1.InferenceMessagePart_Text{Text: "ignored"}}},
		}},
		Tools: []*operatorv1.InferenceToolDeclaration{{Name: "read_file"}},
		ToolChoice: &operatorv1.InferenceToolChoice{
			Mode: operatorv1.InferenceToolChoiceMode_INFERENCE_TOOL_CHOICE_MODE_AUTO,
		},
		Thinking: &operatorv1.InferenceThinkingControl{
			Mode: &operatorv1.InferenceThinkingControl_Enabled{Enabled: true},
		},
		Stream: true,
		Seed:   &seed,
	})
	require.NoError(t, err)
	require.NotNil(t, req.GetDecision())
	assert.Empty(t, req.GetMessages())
	assert.Empty(t, req.GetTools())
	assert.Nil(t, req.GetToolChoice())
	assert.Nil(t, req.GetThinking())
	assert.False(t, req.GetStream())
	assert.Nil(t, req.Seed, "decision dispatch must not carry a generative seed")
}

func TestValidateInferenceProbeResponse_BindsIdentityAndDigest(t *testing.T) {
	t.Parallel()
	req := InferenceProbeRequest{
		ProviderAttemptID: "attempt-1",
		Model:             "probe-model",
	}
	resp := &operatorv1.InferenceDispatchResponse{
		Result: &operatorv1.InferenceResult{
			ProviderAttemptId: "attempt-1",
			RequestedModel:    "probe-model",
			ResultDigest:      "digest-1",
			Parts: []*operatorv1.InferenceResponsePart{{
				Part: &operatorv1.InferenceResponsePart_Text{Text: "ok"},
			}},
		},
		Receipt: &operatorv1.EventReceipt{ResultSummary: "digest-1"},
	}
	require.NoError(t, ValidateInferenceProbeResponse(req, resp))
}

func TestValidateInferenceProbeResponse_RejectsMismatchedBindings(t *testing.T) {
	t.Parallel()
	req := InferenceProbeRequest{
		ProviderAttemptID: "attempt-1",
		Model:             "probe-model",
	}
	tests := []struct {
		name string
		resp *operatorv1.InferenceDispatchResponse
		want error
	}{
		{
			name: "missing result",
			resp: &operatorv1.InferenceDispatchResponse{Receipt: &operatorv1.EventReceipt{}},
			want: constants.ErrMissingRequiredField,
		},
		{
			name: "provider attempt mismatch",
			resp: &operatorv1.InferenceDispatchResponse{
				Result: &operatorv1.InferenceResult{
					ProviderAttemptId: "other",
					RequestedModel:    "probe-model",
					ResultDigest:      "digest-1",
					Parts: []*operatorv1.InferenceResponsePart{{
						Part: &operatorv1.InferenceResponsePart_Text{Text: "ok"},
					}},
				},
				Receipt: &operatorv1.EventReceipt{ResultSummary: "digest-1"},
			},
			want: constants.ErrIdentityBindingFailed,
		},
		{
			name: "retry ordinal mismatch",
			resp: &operatorv1.InferenceDispatchResponse{
				Result: &operatorv1.InferenceResult{
					ProviderAttemptId: "attempt-1",
					RequestedModel:    "probe-model",
					ResultDigest:      "digest-1",
					RetryCount:        1,
					Parts: []*operatorv1.InferenceResponsePart{{
						Part: &operatorv1.InferenceResponsePart_Text{Text: "ok"},
					}},
				},
				Receipt: &operatorv1.EventReceipt{ResultSummary: "digest-1"},
			},
			want: constants.ErrIdentityBindingFailed,
		},
		{
			name: "digest mismatch",
			resp: &operatorv1.InferenceDispatchResponse{
				Result: &operatorv1.InferenceResult{
					ProviderAttemptId: "attempt-1",
					RequestedModel:    "probe-model",
					ResultDigest:      "digest-1",
					Parts: []*operatorv1.InferenceResponsePart{{
						Part: &operatorv1.InferenceResponsePart_Text{Text: "ok"},
					}},
				},
				Receipt: &operatorv1.EventReceipt{ResultSummary: "digest-2"},
			},
			want: constants.ErrInferenceResultDigest,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateInferenceProbeResponse(req, test.resp)
			require.ErrorIs(t, err, test.want)
		})
	}
}

func TestValidateInferenceProbeStream_RequiresProgressEvents(t *testing.T) {
	t.Parallel()
	req := InferenceProbeRequest{
		ProviderAttemptID: "attempt-1",
		Model:             "probe-model",
		Stream:            true,
	}
	resp := &operatorv1.InferenceDispatchResponse{
		Result: &operatorv1.InferenceResult{
			ProviderAttemptId: "attempt-1",
			RequestedModel:    "probe-model",
			ResultDigest:      "digest-1",
			Parts: []*operatorv1.InferenceResponsePart{{
				Part: &operatorv1.InferenceResponsePart_Text{Text: "ok"},
			}},
		},
		Receipt: &operatorv1.EventReceipt{ResultSummary: "digest-1"},
	}
	err := ValidateInferenceProbeStream(req, nil, resp)
	require.ErrorIs(t, err, constants.ErrInferenceProgressHashMismatch)
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package dispatch

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestValidateCampaignModelRegistry_HostedJevDecision(t *testing.T) {
	req := baseRequest()
	req.CampaignID = "camp-1"
	req.RunID = "run-1"
	req.AssignmentID = "asg-1"
	req.EvaluationAttemptID = "att-1"
	req.ScenarioID = "scen-1"
	req.Model = "jev-1.2.3"
	req.ModelDigest = ""
	req.ModelRegistryDigest = ""
	req.ModelRegistry = nil
	req.Decision = &operatorv1.InferenceDecisionRequest{AllowHosted: true}
	require.NoError(t, validateCampaignModelRegistry(req))

	// Non-decision request with empty digest/registry fails closed.
	nonDecision := req
	nonDecision.Decision = nil
	require.ErrorIs(t, validateCampaignModelRegistry(nonDecision), constants.ErrInferenceCampaignBindingInvalid)

	// Unpinned model name fails closed even with decision+AllowHosted.
	unpinned := req
	unpinned.Model = "custom-model:latest"
	require.ErrorIs(t, validateCampaignModelRegistry(unpinned), constants.ErrInferenceCampaignBindingInvalid)
}

func TestDecisionPinnedOperatorNeverFallsBack(t *testing.T) {
	pinned := capableOp("decision-session")
	pinned.RuntimeConfig.InferenceDecisionBackend = "ollama-systemone"
	pinned.RuntimeConfig.InferenceDecisionModels = []string{"tev1:0.8b"}
	other := proto.Clone(pinned).(*operatorv1.OperatorDocument)
	other.Id, other.OperatorSessionId = "other", "other-session"
	req := baseRequest()
	req.Messages = nil
	req.Model = "tev1:0.8b"
	req.Decision = &operatorv1.InferenceDecisionRequest{}
	req.TargetOperatorID = pinned.Id
	lister := &stubOperatorLister{ops: []*operatorv1.OperatorDocument{pinned, other}}
	service := NewDispatchService(&stubCommandDispatcher{}, lister, testLogger())
	session, err := service.ResolveInferenceOperator(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, pinned.OperatorSessionId, session.GetOperatorSessionId())
	lister.ops = []*operatorv1.OperatorDocument{other}
	_, err = service.ResolveInferenceOperator(t.Context(), req)
	require.ErrorIs(t, err, constants.ErrInferenceOperatorNotFound)
	lister.ops = []*operatorv1.OperatorDocument{pinned, pinned}
	_, err = service.ResolveInferenceOperator(t.Context(), req)
	require.ErrorIs(t, err, constants.ErrInferenceOperatorAmbiguous)
	lister.ops = []*operatorv1.OperatorDocument{pinned, other}
	pinned.RuntimeConfig.InferenceDecisionModels = nil
	_, err = service.ResolveInferenceOperator(t.Context(), req)
	require.ErrorIs(t, err, constants.ErrInferenceOperatorNotFound)
	pinned.RuntimeConfig.InferenceDecisionModels = []string{req.Model}
	req.Decision.AllowHosted = true
	_, err = service.ResolveInferenceOperator(t.Context(), req)
	require.ErrorIs(t, err, constants.ErrInferenceOperatorNotFound)
}

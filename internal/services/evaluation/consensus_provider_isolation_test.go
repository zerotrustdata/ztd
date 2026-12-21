// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestDecisionConsensusProviderIsolation(t *testing.T) {
	binding := &models.ConsensusPolicy{ID: "consensus-binding", VoteKind: models.ConsensusVoteKindDecision, InferenceOperatorID: "consensus"}
	ops := []*operatorv1.OperatorDocument{
		{Id: "consensus", RuntimeConfig: &operatorv1.OperatorRuntimeConfig{InferenceOllamaEndpoint: "http://localhost:11434/a"}},
		{Id: "campaign", RuntimeConfig: &operatorv1.OperatorRuntimeConfig{InferenceOllamaEndpoint: "http://127.0.0.1:11434/b/"}},
	}
	require.ErrorIs(t, ValidateConsensusProviderIsolation(binding, ops, "campaign"), constants.ErrEvaluationConsensusProviderShared)
	ops[1].RuntimeConfig.InferenceOllamaEndpoint = "http://separate-host:11434"
	require.NoError(t, ValidateConsensusProviderIsolation(binding, ops, "campaign"))
	require.ErrorIs(t, ValidateConsensusProviderIsolation(binding, ops, "consensus"), constants.ErrEvaluationConsensusProviderShared)
	ops[1].RuntimeConfig.InferenceOllamaEndpoint = ""
	require.ErrorIs(t, ValidateConsensusProviderIsolation(binding, ops, "campaign"), constants.ErrEvaluationConsensusProviderShared)

	// A distinct hosted-only campaign Operator (no local endpoint, hosted providers configured)
	// does not overlap a local or TypeSafe decision consensus provider.
	ops[1].RuntimeConfig.InferenceHostedProviders = []string{constants.InferenceProviderGemini}
	require.NoError(t, ValidateConsensusProviderIsolation(binding, ops, "campaign"))
	binding.AllowHosted = true
	require.NoError(t, ValidateConsensusProviderIsolation(binding, ops, "campaign"))

	ops[1].RuntimeConfig.InferenceHostedProviders = nil
	ops[1].RuntimeConfig.InferenceOllamaEndpoint = "http://separate-host:11434"
	require.NoError(t, ValidateConsensusProviderIsolation(binding, ops, "campaign"))
	ops[1].RuntimeConfig.InferenceOllamaEndpoint = "HTTPS://api.typesafe.ai"
	require.ErrorIs(t, ValidateConsensusProviderIsolation(binding, ops, "campaign"), constants.ErrEvaluationConsensusProviderShared)
}

func TestDecisionConsensusProviderIsolation_ComparesLlamaCppEndpoints(t *testing.T) {
	binding := &models.ConsensusPolicy{ID: "consensus-binding", VoteKind: models.ConsensusVoteKindDecision, InferenceOperatorID: "consensus"}
	ops := []*operatorv1.OperatorDocument{
		{Id: "consensus", RuntimeConfig: &operatorv1.OperatorRuntimeConfig{InferenceLlamacppEndpoint: "http://localhost:8080"}},
		{Id: "campaign", RuntimeConfig: &operatorv1.OperatorRuntimeConfig{InferenceLlamacppEndpoint: "http://127.0.0.1:8080/"}},
	}
	require.ErrorIs(t, ValidateConsensusProviderIsolation(binding, ops, "campaign"), constants.ErrEvaluationConsensusProviderShared)
	ops[1].RuntimeConfig = &operatorv1.OperatorRuntimeConfig{InferenceOllamaEndpoint: "http://separate-host:11434"}
	require.NoError(t, ValidateConsensusProviderIsolation(binding, ops, "campaign"), "a llama.cpp consensus provider is isolated from a separate Ollama campaign provider")
	ops[1].RuntimeConfig = &operatorv1.OperatorRuntimeConfig{InferenceEngine: true, InferenceLlamacppModelRoot: "/models"}
	require.NoError(t, ValidateConsensusProviderIsolation(binding, ops, "campaign"), "an in-process engine campaign Operator is isolated from a separate consensus Operator")
	require.ErrorIs(t, ValidateConsensusProviderIsolation(binding, ops, "consensus"), constants.ErrEvaluationConsensusProviderShared, "same Operator still fails closed")
}

func TestDecisionOnlyOperatorExcludedFromDefaultCampaignSelection(t *testing.T) {
	ops := []*operatorv1.OperatorDocument{
		{Id: "decision", OperatorType: string(constants.OperatorTypeRemote), OperatorSessionId: "decision-session", Status: string(constants.OperatorStatusActive), RuntimeConfig: &operatorv1.OperatorRuntimeConfig{Capabilities: []string{string(constants.OperatorCapabilityInference)}, InferenceDecisionOnly: true}},
		{Id: "campaign", OperatorType: string(constants.OperatorTypeRemote), OperatorSessionId: "campaign-session", Status: string(constants.OperatorStatusActive), RuntimeConfig: &operatorv1.OperatorRuntimeConfig{Capabilities: []string{string(constants.OperatorCapabilityInference)}}},
	}
	selected, err := SelectInferenceOperator(ops, "", nil)
	require.NoError(t, err)
	require.Equal(t, "campaign", selected.OperatorID)
}

func TestResolveTribunalVoteOperatorID(t *testing.T) {
	t.Parallel()

	embedded := &operatorv1.OperatorDocument{
		Id:                "embedded-operator",
		OperatorType:      string(constants.OperatorTypeEmbedded),
		OperatorSessionId: "sess-embedded",
		Status:            string(constants.OperatorStatusActive),
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
			Capabilities:             []string{string(constants.OperatorCapabilityData), string(constants.OperatorCapabilityInference)},
			InferenceHostedProviders: []string{constants.InferenceProviderGemini, constants.InferenceProviderOpenAI},
		},
	}
	remoteGemini := &operatorv1.OperatorDocument{
		Id:                "op-gemini",
		OperatorType:      string(constants.OperatorTypeRemote),
		OperatorSessionId: "sess-gemini",
		Status:            string(constants.OperatorStatusActive),
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
			Capabilities:             []string{string(constants.OperatorCapabilityData), string(constants.OperatorCapabilityInference)},
			InferenceHostedProviders: []string{constants.InferenceProviderGemini},
		},
	}
	binding := &models.ConsensusPolicy{
		ID:                 "consensus-binding",
		Enabled:            true,
		Provider:           string(constants.ConsensusProviderTribunal),
		ModelTag:           "gemini-3.8-flash",
		ModelProviderClass: constants.InferenceProviderGemini,
	}

	// Doctrine posture does not enforce L2 Tribunal voting.
	require.Empty(t, ResolveTribunalVoteOperatorID(evalv1.EvaluationGovernancePosture_EVALUATION_GOVERNANCE_POSTURE_DOCTRINE, binding, []*operatorv1.OperatorDocument{embedded, remoteGemini}))

	// Consensus posture prefers embedded-operator when both serve gemini (matching DispatchService).
	require.Equal(t, "embedded-operator", ResolveTribunalVoteOperatorID(evalv1.EvaluationGovernancePosture_EVALUATION_GOVERNANCE_POSTURE_CONSENSUS, binding, []*operatorv1.OperatorDocument{embedded, remoteGemini}))

	// Explicit InferenceOperatorID takes precedence when pinned.
	pinned := *binding
	pinned.InferenceOperatorID = "op-gemini"
	require.Equal(t, "op-gemini", ResolveTribunalVoteOperatorID(evalv1.EvaluationGovernancePosture_EVALUATION_GOVERNANCE_POSTURE_CONSENSUS, &pinned, []*operatorv1.OperatorDocument{embedded, remoteGemini}))
}

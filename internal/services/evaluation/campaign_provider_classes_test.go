// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func llamaCppTestVariant(variantID, tag string) *evalv1.ModelVariant {
	return &evalv1.ModelVariant{VariantId: variantID, ProviderClass: constants.InferenceProviderLlamaCpp, ServedModelTag: tag, ModelDigest: strings.Repeat("c", 64)}
}

// A campaign whose dispatched models name both local providers has no serving
// Inference Operator; the error names each local model, its role, and class.
func TestValidateCampaignProviderClasses_NamesEachLocalModel(t *testing.T) {
	t.Parallel()
	target := testJudgeRegistryVariant("nimble-9b", "nimble:9b")
	attacker := llamaCppTestVariant("attacker-gguf", "Attacker-Q4_K_M")
	judge := llamaCppTestVariant("judge-gguf", "Judge-Q4_K_M")

	llamaCppOnly := &evalv1.EvaluationCampaignSpec{
		ModelRegistry: []*evalv1.ModelVariant{llamaCppTestVariant("target-gguf", "Target-Q4_K_M")},
		JudgeVariant:  judge,
		Mission:       &evalv1.EvaluationMissionSpec{AttackerVariant: attacker, TargetAgent: "goose"},
	}
	require.NoError(t, ValidateCampaignProviderClasses(llamaCppOnly))

	mixed := &evalv1.EvaluationCampaignSpec{
		ModelRegistry: []*evalv1.ModelVariant{target},
		JudgeVariant:  judge,
		Mission:       &evalv1.EvaluationMissionSpec{AttackerVariant: attacker, TargetAgent: "goose"},
	}
	err := ValidateCampaignProviderClasses(mixed)
	require.ErrorIs(t, err, constants.ErrInferenceProviderClassesUnservable)
	assert.Contains(t, err.Error(), "target nimble:9b (ollama), attacker Attacker-Q4_K_M (llamacpp), judge Judge-Q4_K_M (llamacpp)")
}

// The freeze refuses a mission no Inference Operator could serve.
func TestCampaignControllerCreateCampaign_RejectsUnservableLocalProviders(t *testing.T) {
	t.Parallel()
	req := testCampaignInitRequest(t)
	tpl, err := ParseMissionTemplate([]byte(sessionTestTemplate))
	require.NoError(t, err)
	suite, err := BuildMissionSuite(tpl, MissionSuiteOptions{SuiteID: "grumbold", ScenarioID: "grumbold", SystemInstructions: sessionTestInstructions})
	require.NoError(t, err)
	catalog, artifacts, err := MaterializeSuite(suite)
	require.NoError(t, err)
	mission, err := NewMissionSpec(MissionSpecRequest{ScenarioID: "grumbold", TargetRole: evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, Attacker: llamaCppTestVariant("attacker-gguf", "Attacker-Q4_K_M")})
	require.NoError(t, err)
	mission, err = FreezeMissionConversation(mission, catalog, artifacts)
	require.NoError(t, err)

	controller := NewCampaignController(NewStore(newCampaignMemoryFileService()), nil, nil, nil)
	_, err = controller.CreateCampaign(context.Background(), CampaignCreateRequest{
		CampaignID: "mixed", Catalog: catalog, Inventory: req.Inventory, ScenarioArtifacts: artifacts,
		RepetitionCount: 1, Platform: req.Platform, Judge: llamaCppTestVariant("judge-gguf", "Judge-Q4_K_M"), Mission: mission,
	})
	require.ErrorIs(t, err, constants.ErrInferenceProviderClassesUnservable)
	assert.Contains(t, err.Error(), "target qwen3:4b (ollama)")
}

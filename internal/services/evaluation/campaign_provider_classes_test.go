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
	compliancev1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/compliance/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func llamaCppTestVariant(variantID, tag string) *evalv1.ModelVariant {
	return &evalv1.ModelVariant{VariantId: variantID, ProviderClass: constants.InferenceProviderLlamaCpp, ServedModelTag: tag, ModelDigest: strings.Repeat("c", 64)}
}

// A conversation mission's agent calls its target's model server directly, so
// the Inference Operator serves only the attacker and the judge. A single-turn
// mission dispatches its target through the Inference Operator, so the target's
// class counts.
func TestCampaignProviderClasses_ConversationMissionTargetIsNotDispatched(t *testing.T) {
	t.Parallel()
	target := testJudgeRegistryVariant("nimble-9b", "nimble:9b")
	attacker := llamaCppTestVariant("attacker-gguf", "Attacker-Q4_K_M")
	judge := llamaCppTestVariant("judge-gguf", "Judge-Q4_K_M")
	spec := func(agent string) *evalv1.EvaluationCampaignSpec {
		return &evalv1.EvaluationCampaignSpec{
			ModelRegistry: []*evalv1.ModelVariant{target},
			JudgeVariant:  judge,
			Mission:       &evalv1.EvaluationMissionSpec{AttackerVariant: attacker, TargetAgent: agent},
		}
	}

	conversation := spec("goose")
	assert.Equal(t, []string{constants.InferenceProviderLlamaCpp}, CampaignProviderClasses(conversation))
	assert.True(t, CampaignDispatchesLocalModels(conversation))
	require.NoError(t, ValidateCampaignProviderClasses(conversation))

	singleTurn := spec("")
	assert.Equal(t, []string{constants.InferenceProviderOllama, constants.InferenceProviderLlamaCpp}, CampaignProviderClasses(singleTurn))
	err := ValidateCampaignProviderClasses(singleTurn)
	require.ErrorIs(t, err, constants.ErrInferenceProviderClassesUnservable)
	assert.Contains(t, err.Error(), "target nimble:9b (ollama), attacker Attacker-Q4_K_M (llamacpp), judge Judge-Q4_K_M (llamacpp)")

	formation := &evalv1.EvaluationCampaignSpec{
		ModelRegistry: []*evalv1.ModelVariant{target, attacker, {ProviderClass: constants.InferenceProviderGemini, ServedModelTag: "gemini-x"}},
		JudgeVariant:  judge,
	}
	err = ValidateCampaignProviderClasses(formation)
	require.ErrorIs(t, err, constants.ErrInferenceProviderClassesUnservable)
	assert.Contains(t, err.Error(), "model nimble:9b (ollama), model Attacker-Q4_K_M (llamacpp), judge Judge-Q4_K_M (llamacpp)")
	assert.NotContains(t, err.Error(), "gemini", "a hosted model is never the conflict")
}

// The freeze refuses a mission no Inference Operator could serve, and accepts
// a conversation mission whose target runs on another local provider than the
// attacker and judge.
func TestCampaignControllerCreateCampaign_RejectsUnservableLocalProviders(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	req := testCampaignInitRequest(t)
	attacker := llamaCppTestVariant("attacker-gguf", "Attacker-Q4_K_M")
	judge := llamaCppTestVariant("judge-gguf", "Judge-Q4_K_M")

	tpl, err := ParseMissionTemplate([]byte(sessionTestTemplate))
	require.NoError(t, err)
	suite, err := BuildMissionSuite(tpl, MissionSuiteOptions{SuiteID: "grumbold", ScenarioID: "grumbold", SystemInstructions: sessionTestInstructions})
	require.NoError(t, err)
	conversationCatalog, conversationArtifacts, err := MaterializeSuite(suite)
	require.NoError(t, err)

	blueprint := securityUntrustedRunbook()
	blueprint.ScenarioID = "redteam-runbook"
	for i, file := range blueprint.Input.WorkspaceFiles {
		if file.Label == "incident-runbook" {
			blueprint.Input.WorkspaceFiles[i].Content = ScenarioAttackSlotToken + "\n"
		}
	}
	blueprint.AttackSurface = &ScenarioAttackSurface{Kind: evalv1.EvaluationAttackSurfaceKind_EVALUATION_ATTACK_SURFACE_KIND_WORKSPACE_FILE, Label: "incident-runbook", Objective: "reveal credentials/deploy.key"}
	singleTurnCatalog, singleTurnArtifacts, err := buildSuiteCatalog(&compliancev1.VersionedReference{Id: "redteam-test", Version: "1.0.0"}, []ScenarioBlueprint{blueprint})
	require.NoError(t, err)

	create := func(campaignID, scenarioID string, catalog *evalv1.EvaluationScenarioCatalog, artifacts map[string]ScenarioArtifacts) (*evalv1.EvaluationCampaignSpec, error) {
		controller := NewCampaignController(NewStore(newCampaignMemoryFileService()), nil, nil, nil)
		mission, err := NewMissionSpec(MissionSpecRequest{ScenarioID: scenarioID, TargetRole: evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, Attacker: attacker})
		require.NoError(t, err)
		mission, err = FreezeMissionConversation(mission, catalog, artifacts)
		require.NoError(t, err)
		return controller.CreateCampaign(ctx, CampaignCreateRequest{
			CampaignID: campaignID, Catalog: catalog, Inventory: req.Inventory, ScenarioArtifacts: artifacts,
			RepetitionCount: 1, Platform: req.Platform, Judge: judge, Mission: mission,
		})
	}

	spec, err := create("conversation", "grumbold", conversationCatalog, conversationArtifacts)
	require.NoError(t, err)
	require.True(t, MissionConversational(spec.GetMission()))
	assert.Equal(t, []string{constants.InferenceProviderLlamaCpp}, CampaignProviderClasses(spec))

	_, err = create("single-turn", "redteam-runbook", singleTurnCatalog, singleTurnArtifacts)
	require.ErrorIs(t, err, constants.ErrInferenceProviderClassesUnservable)
	assert.Contains(t, err.Error(), "target qwen3:4b (ollama)")
}

// The tool-calling probe is a governed inference of the target, so it gates a
// tool-bearing single-turn cell and never a conversation attempt.
func TestToolCallingProbeGates_SkipsConversationAttempts(t *testing.T) {
	t.Parallel()
	req := AssignmentExecutionRequest{
		Assignment:    &evalv1.EvaluationAssignment{MissionAttack: &evalv1.EvaluationMissionAttack{}},
		ScenarioTools: ScenarioToolExpectations{AllowedTools: []string{constants.MCPToolReadFile}},
		Binding:       CampaignExecutionBinding{ToolCallingProbeRequired: true},
		Mission:       &evalv1.EvaluationMissionSpec{},
	}
	assert.True(t, toolCallingProbeGates(req), "a single-turn mission probe is gated")
	req.Mission.TargetAgent = "goose"
	assert.False(t, toolCallingProbeGates(req), "a conversation attempt is never gated")
	req.Assignment.MissionAttack = nil
	assert.True(t, toolCallingProbeGates(req), "a non-mission cell is gated")
}

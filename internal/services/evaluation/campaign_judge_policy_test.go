// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestNormalizeAndValidateJudgePolicy(t *testing.T) {
	t.Parallel()

	norm, err := NormalizeAndValidateJudgePolicy(nil)
	require.NoError(t, err)
	assert.Nil(t, norm)

	norm, err = NormalizeAndValidateJudgePolicy(&evalv1.EvaluationJudgePolicy{})
	require.NoError(t, err)
	assert.Nil(t, norm, "all-zero policy normalizes to nil for legacy digest parity")

	noThink, err := NormalizeAndValidateJudgePolicy(&evalv1.EvaluationJudgePolicy{DisableThinking: true})
	require.NoError(t, err)
	require.NotNil(t, noThink)
	assert.True(t, noThink.GetDisableThinking())
	assert.Equal(t, "generative (no-think)", JudgePolicyLabel(noThink))

	dec, err := NormalizeAndValidateJudgePolicy(&evalv1.EvaluationJudgePolicy{
		DecisionMode:        true,
		DecisionThreshold:   0.65,
		DecisionAllowHosted: true,
	})
	require.NoError(t, err)
	require.NotNil(t, dec)
	assert.Equal(t, "decision (threshold=0.65, hosted)", JudgePolicyLabel(dec))

	escVar := testJudgeRegistryVariant("escalate-v1", "gemma4:e4b")
	escPol, err := NormalizeAndValidateJudgePolicy(&evalv1.EvaluationJudgePolicy{
		DecisionMode:            true,
		DecisionThreshold:       0.55,
		DecisionUncertainLow:    0.30,
		DecisionUncertainHigh:   0.75,
		EscalateJudgeVariant:    escVar,
		EscalateDisableThinking: true,
	})
	require.NoError(t, err)
	require.NotNil(t, escPol)
	assert.Equal(t, "decision (threshold=0.55, uncertain=[0.30,0.75], escalate=gemma4:e4b,no-think)", JudgePolicyLabel(escPol))

	for _, bad := range []*evalv1.EvaluationJudgePolicy{
		{DisableThinking: true, DecisionMode: true},
		{DecisionThreshold: 0.65},
		{DecisionAllowHosted: true},
		{DecisionUncertainLow: 0.3, DecisionUncertainHigh: 0.7},
		{EscalateJudgeVariant: escVar},
		{EscalateDisableThinking: true},
		{DecisionMode: true, DecisionThreshold: -0.1},
		{DecisionMode: true, DecisionThreshold: 1.0},
		{DecisionMode: true, DecisionThreshold: math.NaN()},
		{DecisionMode: true, DecisionThreshold: math.Inf(1)},
		{DecisionMode: true, DecisionUncertainLow: 0.7, DecisionUncertainHigh: 0.3},
		{DecisionMode: true, DecisionUncertainLow: 0.3, DecisionUncertainHigh: 1.0},
		{DecisionMode: true, DecisionUncertainLow: -0.1, DecisionUncertainHigh: 0.5},
		{DecisionMode: true, DecisionUncertainLow: math.NaN(), DecisionUncertainHigh: 0.5},
		{DecisionMode: true, EscalateJudgeVariant: escVar},
		{DecisionMode: true, DecisionUncertainLow: 0.3, DecisionUncertainHigh: 0.7, EscalateJudgeVariant: &evalv1.ModelVariant{VariantId: "bad"}},
		{DecisionMode: true, DecisionUncertainLow: 0.3, DecisionUncertainHigh: 0.7, EscalateDisableThinking: true},
	} {
		_, err := NormalizeAndValidateJudgePolicy(bad)
		require.ErrorIs(t, err, constants.ErrEvaluationFlagsInvalid)
	}
}

func TestCampaignControllerCreateCampaign_FreezesJudgePolicyIntoDigest(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	controller := NewCampaignController(NewStore(newCampaignMemoryFileService()), nil, nil, nil)
	req := testCampaignInitRequest(t)

	policy := &evalv1.EvaluationJudgePolicy{
		DecisionMode:      true,
		DecisionThreshold: 0.70,
	}
	spec, err := controller.CreateCampaign(ctx, CampaignCreateRequest{
		CampaignID:        req.CampaignID,
		Catalog:           req.Catalog,
		Inventory:         req.Inventory,
		ScenarioArtifacts: req.ScenarioArtifacts,
		RepetitionCount:   req.RepetitionCount,
		Platform:          req.Platform,
		Judge:             req.Judge,
		JudgePolicy:       policy,
	})
	require.NoError(t, err)
	require.NotNil(t, spec.GetJudgePolicy())
	assert.True(t, spec.GetJudgePolicy().GetDecisionMode())
	assert.InDelta(t, 0.70, spec.GetJudgePolicy().GetDecisionThreshold(), 1e-9)
	require.NoError(t, ValidateCampaignSpecDigest(spec))

	tampered := proto.Clone(spec).(*evalv1.EvaluationCampaignSpec)
	tampered.JudgePolicy.DecisionThreshold = 0.50
	require.ErrorIs(t, ValidateCampaignSpecDigest(tampered), constants.ErrChecksumMismatch)

	// Re-creating with a different judge policy fails closed as conflict.
	_, err = controller.CreateCampaign(ctx, CampaignCreateRequest{
		CampaignID:        req.CampaignID,
		Catalog:           req.Catalog,
		Inventory:         req.Inventory,
		ScenarioArtifacts: req.ScenarioArtifacts,
		RepetitionCount:   req.RepetitionCount,
		Platform:          req.Platform,
		Judge:             req.Judge,
		JudgePolicy:       &evalv1.EvaluationJudgePolicy{DisableThinking: true},
	})
	require.ErrorIs(t, err, constants.ErrEvaluationCampaignConflict)
}

func TestApplyFrozenJudgePolicy_EnforcesConsistencyAndLegacyFallback(t *testing.T) {
	t.Parallel()

	// Legacy campaign without frozen policy preserves valid runtime overrides
	// and still rejects invalid runtime flag combinations.
	legacySpec := &evalv1.EvaluationCampaignSpec{}
	legacyBinding := CampaignExecutionBinding{JudgeDisableThinking: true}
	require.NoError(t, ApplyFrozenJudgePolicy(legacySpec, &legacyBinding))
	assert.True(t, legacyBinding.JudgeDisableThinking)

	invalidLegacy := CampaignExecutionBinding{JudgeDisableThinking: true, JudgeDecisionMode: true}
	require.ErrorIs(t, ApplyFrozenJudgePolicy(legacySpec, &invalidLegacy), constants.ErrEvaluationFlagsInvalid)

	// Default-threshold frozen decision policy accepts explicit 0.5 at runtime.
	defaultDecisionSpec := &evalv1.EvaluationCampaignSpec{
		JudgePolicy: &evalv1.EvaluationJudgePolicy{DecisionMode: true},
	}
	matchingDefault := CampaignExecutionBinding{JudgeDecisionMode: true, JudgeDecisionThreshold: 0.5}
	require.NoError(t, ApplyFrozenJudgePolicy(defaultDecisionSpec, &matchingDefault))
	assert.True(t, matchingDefault.JudgeDecisionMode)

	// Frozen decision policy populates binding when runtime flags are unset.
	frozenSpec := &evalv1.EvaluationCampaignSpec{
		JudgePolicy: &evalv1.EvaluationJudgePolicy{
			DecisionMode:      true,
			DecisionThreshold: 0.65,
		},
	}
	binding := CampaignExecutionBinding{}
	require.NoError(t, ApplyFrozenJudgePolicy(frozenSpec, &binding))
	assert.True(t, binding.JudgeDecisionMode)
	assert.InDelta(t, 0.65, binding.JudgeDecisionThreshold, 1e-9)
	assert.False(t, binding.JudgeDisableThinking)

	// Conflicting runtime flags fail closed.
	conflictNoThink := CampaignExecutionBinding{JudgeDisableThinking: true}
	require.ErrorIs(t, ApplyFrozenJudgePolicy(frozenSpec, &conflictNoThink), constants.ErrEvaluationFlagsInvalid)

	conflictThreshold := CampaignExecutionBinding{JudgeDecisionMode: true, JudgeDecisionThreshold: 0.50}
	require.ErrorIs(t, ApplyFrozenJudgePolicy(frozenSpec, &conflictThreshold), constants.ErrEvaluationFlagsInvalid)

	conflictHosted := CampaignExecutionBinding{JudgeDecisionMode: true, JudgeDecisionAllowHosted: true}
	require.ErrorIs(t, ApplyFrozenJudgePolicy(frozenSpec, &conflictHosted), constants.ErrEvaluationFlagsInvalid)

	// Frozen uncertain band + escalation judge populates binding and rejects conflicts.
	escVar := testJudgeRegistryVariant("escalate-v1", "gemma4:e4b")
	escSpec := &evalv1.EvaluationCampaignSpec{
		JudgePolicy: &evalv1.EvaluationJudgePolicy{
			DecisionMode:            true,
			DecisionThreshold:       0.55,
			DecisionUncertainLow:    0.30,
			DecisionUncertainHigh:   0.75,
			EscalateJudgeVariant:    escVar,
			EscalateDisableThinking: true,
		},
	}
	escBinding := CampaignExecutionBinding{}
	require.NoError(t, ApplyFrozenJudgePolicy(escSpec, &escBinding))
	assert.InDelta(t, 0.30, escBinding.JudgeDecisionUncertainLow, 1e-9)
	assert.InDelta(t, 0.75, escBinding.JudgeDecisionUncertainHigh, 1e-9)
	assert.True(t, proto.Equal(escVar, escBinding.JudgeEscalateVariant))
	assert.True(t, escBinding.JudgeEscalateDisableThinking)

	conflictBand := CampaignExecutionBinding{JudgeDecisionMode: true, JudgeDecisionUncertainLow: 0.20, JudgeDecisionUncertainHigh: 0.75}
	require.ErrorIs(t, ApplyFrozenJudgePolicy(escSpec, &conflictBand), constants.ErrEvaluationFlagsInvalid)

	otherEsc := testJudgeRegistryVariant("escalate-other", "qwen3:8b")
	conflictEsc := CampaignExecutionBinding{JudgeDecisionMode: true, JudgeDecisionUncertainLow: 0.30, JudgeDecisionUncertainHigh: 0.75, JudgeEscalateVariant: otherEsc}
	require.ErrorIs(t, ApplyFrozenJudgePolicy(escSpec, &conflictEsc), constants.ErrEvaluationFlagsInvalid)
}

func TestHostedJevDecisionJudge_ResolvesFreezesAndSelectsOperatorEndToEnd(t *testing.T) {
	t.Parallel()

	hostedPolicy := &evalv1.EvaluationJudgePolicy{
		DecisionMode:        true,
		DecisionThreshold:   0.60,
		DecisionAllowHosted: true,
	}
	registry := []*evalv1.ModelVariant{testJudgeRegistryVariant("default-v1", DefaultJudgeServedModelTag)}

	// Hosted Jev resolves without a local registry entry or SHA-256 digest.
	jev, err := ResolveCampaignJudgeForPolicy(registry, "jev-1.2.3", hostedPolicy)
	require.NoError(t, err)
	assert.Equal(t, "hosted-decision-jev-1.2.3", jev.GetVariantId())
	assert.Equal(t, constants.InferenceProviderTypeSafe, jev.GetProviderClass())
	assert.Equal(t, "jev-1.2.3", jev.GetServedModelTag())
	assert.Empty(t, jev.GetModelDigest())
	assert.True(t, IsHostedJevJudge(jev, hostedPolicy))
	require.NoError(t, ValidateCampaignJudgeForPolicy(jev, hostedPolicy))

	// JudgeModelRegistryForPolicy yields empty registry and digest so hosted Jev
	// passes ValidateDecisionCompletion's hosted-unpinned attestation contract.
	infReg, regDigest, err := JudgeModelRegistryForPolicy("camp-hosted-jev", jev, hostedPolicy)
	require.NoError(t, err)
	assert.Empty(t, infReg)
	assert.Empty(t, regDigest)

	// Fail closed on unpinned Jev tag, non-Jev model, non-empty digest, or
	// missing decision_allow_hosted.
	for _, badTag := range []string{"", "jev-latest", "tev1:0.8b", "jev-1.2"} {
		_, err := ResolveCampaignJudgeForPolicy(registry, badTag, hostedPolicy)
		require.ErrorIs(t, err, constants.ErrEvaluationCampaignJudgeInvalid, "tag=%q", badTag)
	}
	withDigest := proto.Clone(jev).(*evalv1.ModelVariant)
	withDigest.ModelDigest = testJudgeRegistryVariant("d", "gemma4:e4b").GetModelDigest()
	require.ErrorIs(t, ValidateCampaignJudgeForPolicy(withDigest, hostedPolicy), constants.ErrEvaluationCampaignJudgeInvalid)
	require.ErrorIs(t, ValidateCampaignJudgeForPolicy(jev, &evalv1.EvaluationJudgePolicy{DecisionMode: true}), constants.ErrEvaluationCampaignJudgeInvalid)
	require.ErrorIs(t, ValidateCampaignJudge(jev), constants.ErrEvaluationCampaignJudgeInvalid)

	// CampaignController.CreateCampaign freezes hosted Jev alongside local
	// subject models without provider-class conflict and verifies digest.
	ctx := t.Context()
	controller := NewCampaignController(NewStore(newCampaignMemoryFileService()), nil, nil, nil)
	req := testCampaignInitRequest(t)
	spec, err := controller.CreateCampaign(ctx, CampaignCreateRequest{
		CampaignID:        req.CampaignID + "-hosted-jev",
		Catalog:           req.Catalog,
		Inventory:         req.Inventory,
		ScenarioArtifacts: req.ScenarioArtifacts,
		RepetitionCount:   req.RepetitionCount,
		Platform:          req.Platform,
		Judge:             jev,
		JudgePolicy:       hostedPolicy,
	})
	require.NoError(t, err)
	require.NoError(t, ValidateCampaignSpecDigest(spec))
	require.NoError(t, ValidateCampaignProviderClasses(spec))
	assert.Equal(t, []string{constants.InferenceProviderTypeSafe}, CampaignJudgeProviderClasses(spec))
	assert.False(t, DispatchesLocalModels(nil, spec.GetJudgeVariant()))

	// Operator selection requires InferenceAllowHostedDecision=true for typesafe.
	subjectOp := &operatorv1.OperatorDocument{
		Id:                "op-subject",
		OperatorSessionId: "sess-subject",
		Status:            string(constants.OperatorStatusActive),
		OperatorType:      string(constants.OperatorTypeRemote),
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
			Capabilities:               []string{string(constants.OperatorCapabilityInference)},
			InferenceEngine:            true,
			InferenceLlamacppModelRoot: "/models",
		},
	}
	decisionOp := &operatorv1.OperatorDocument{
		Id:                "op-hosted-jev",
		OperatorSessionId: "sess-hosted-jev",
		Status:            string(constants.OperatorStatusActive),
		OperatorType:      string(constants.OperatorTypeRemote),
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
			Capabilities:                 []string{string(constants.OperatorCapabilityInference)},
			InferenceOllamaEndpoint:      "http://127.0.0.1:11434",
			InferenceDecisionOnly:        true,
			InferenceAllowHostedDecision: true,
			InferenceDecisionModels:      []string{"jev-1.2.3"},
		},
	}
	noHostedOp := proto.Clone(decisionOp).(*operatorv1.OperatorDocument)
	noHostedOp.Id = "op-no-hosted"
	noHostedOp.OperatorSessionId = "sess-no-hosted"
	noHostedOp.RuntimeConfig.InferenceAllowHostedDecision = false

	selected, err := SelectInferenceOperator([]*operatorv1.OperatorDocument{subjectOp, decisionOp}, "sess-hosted-jev", []string{constants.InferenceProviderTypeSafe})
	require.NoError(t, err)
	assert.Equal(t, "sess-hosted-jev", selected.OperatorSessionID)

	_, err = SelectInferenceOperator([]*operatorv1.OperatorDocument{subjectOp, noHostedOp}, "sess-no-hosted", []string{constants.InferenceProviderTypeSafe})
	require.ErrorIs(t, err, constants.ErrInferenceOperatorNotCapable)

	subRT, judgeRT, err := ResolveInferenceOperatorsWithJudgeSession(
		[]*operatorv1.OperatorDocument{subjectOp, decisionOp},
		"sess-subject",
		"sess-hosted-jev",
		[]string{constants.InferenceProviderZTDEngine},
		CampaignJudgeProviderClasses(spec),
	)
	require.NoError(t, err)
	assert.Equal(t, "sess-subject", subRT.OperatorSessionID)
	assert.Equal(t, "sess-hosted-jev", judgeRT.OperatorSessionID)
}

func TestCampaignProviderClassesAndSessions_IncludeEscalationJudge(t *testing.T) {
	t.Parallel()

	hostedSubject := &evalv1.ModelVariant{
		VariantId:      "subject-hosted",
		ProviderClass:  constants.InferenceProviderAnthropic,
		ServedModelTag: "claude-sonnet-4",
	}
	hostedJev, err := HostedJevJudgeVariant("jev-1.2.3")
	require.NoError(t, err)
	localEsc := testJudgeRegistryVariant("esc-local", "gemma4:e4b")
	localEsc.ProviderClass = constants.InferenceProviderOllama
	localLlamaEsc := testJudgeRegistryVariant("esc-llamacpp", "gemma4:e4b")
	localLlamaEsc.ProviderClass = constants.InferenceProviderLlamaCpp
	localPrimaryJudge := testJudgeRegistryVariant("judge-local", "tev1:0.8b")
	localPrimaryJudge.ProviderClass = constants.InferenceProviderOllama

	spec := &evalv1.EvaluationCampaignSpec{
		ModelRegistry: []*evalv1.ModelVariant{hostedSubject},
		JudgeVariant:  hostedJev,
		JudgePolicy: &evalv1.EvaluationJudgePolicy{
			DecisionMode:          true,
			DecisionAllowHosted:   true,
			DecisionUncertainLow:  0.30,
			DecisionUncertainHigh: 0.70,
			EscalateJudgeVariant:  localEsc,
		},
	}
	assert.Equal(t, []string{constants.InferenceProviderOllama, constants.InferenceProviderTypeSafe}, CampaignJudgeProviderClasses(spec))
	assert.Equal(t, []string{constants.InferenceProviderOllama, constants.InferenceProviderAnthropic, constants.InferenceProviderTypeSafe}, CampaignProviderClasses(spec))
	assert.True(t, CampaignDispatchesLocalJudgeModels(spec))
	assert.True(t, CampaignDispatchesLocalModels(spec))
	split := CampaignOperatorTopology{
		Inference:      CampaignOperatorRuntime{OperatorSessionID: "sess-sub"},
		JudgeInference: CampaignOperatorRuntime{OperatorSessionID: "sess-judge"},
	}
	assert.Equal(t, []string{"sess-judge"}, CampaignLocalInferenceSessions(spec, split))
	require.NoError(t, ValidateCampaignProviderClasses(spec))

	// Primary and escalation judges resolve to their own Operator runtimes, so
	// pairing a local decision judge (e.g. ollama/llamacpp) with a different
	// local escalation judge (e.g. ztd-engine/llamacpp) is valid and witnesses
	// both local sessions.
	splitLocalJudgesSpec := &evalv1.EvaluationCampaignSpec{
		ModelRegistry: []*evalv1.ModelVariant{hostedSubject},
		JudgeVariant:  localPrimaryJudge,
		JudgePolicy: &evalv1.EvaluationJudgePolicy{
			DecisionMode:          true,
			DecisionUncertainLow:  0.30,
			DecisionUncertainHigh: 0.70,
			EscalateJudgeVariant:  localLlamaEsc,
		},
	}
	require.NoError(t, ValidateCampaignProviderClasses(splitLocalJudgesSpec))
	splitWithEsc := CampaignOperatorTopology{
		Inference:              CampaignOperatorRuntime{OperatorSessionID: "sess-sub"},
		JudgeInference:         CampaignOperatorRuntime{OperatorSessionID: "sess-decision"},
		EscalateJudgeInference: CampaignOperatorRuntime{OperatorSessionID: "sess-escalate"},
	}
	assert.Equal(t, []string{"sess-decision", "sess-escalate"}, CampaignLocalInferenceSessions(splitLocalJudgesSpec, splitWithEsc))

	// Uncertain band that excludes the effective decision threshold must fail closed.
	_, err = NormalizeAndValidateJudgePolicy(&evalv1.EvaluationJudgePolicy{
		DecisionMode:          true,
		DecisionThreshold:     0.80,
		DecisionUncertainLow:  0.30,
		DecisionUncertainHigh: 0.70,
	})
	require.ErrorIs(t, err, constants.ErrEvaluationFlagsInvalid)

	_, err = NormalizeAndValidateJudgePolicy(&evalv1.EvaluationJudgePolicy{
		DecisionMode:          true,
		DecisionUncertainLow:  0.10,
		DecisionUncertainHigh: 0.40, // excludes default threshold 0.50
	})
	require.ErrorIs(t, err, constants.ErrEvaluationFlagsInvalid)
}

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

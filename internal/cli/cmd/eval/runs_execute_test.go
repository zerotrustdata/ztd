// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// Only a provider that served no model output counts toward the rollout's
// consecutive-failure stop: a generation it could not run or a model it could
// not load. A stream the provider ended with an error, a capability rejection,
// or a graded result resets the count.
func TestProviderFailureStreakCause_CountsOnlyUnservedModels(t *testing.T) {
	counted := map[inference.AttemptFailureClass]error{
		inference.AttemptFailureGenerateFailed:      constants.ErrInferenceGenerateFailed,
		inference.AttemptFailureModelLoadFailed:     constants.ErrInferenceModelLoadFailed,
		inference.AttemptFailureModelDigestMismatch: constants.ErrInferenceModelDigestMismatch,
	}
	for _, class := range inference.AttemptFailureClasses() {
		want, ok := counted[class]
		if !ok {
			require.NoError(t, providerFailureStreakCause(class), string(class))
			continue
		}
		require.ErrorIs(t, providerFailureStreakCause(class), want, string(class))
	}
	assert.NoError(t, providerFailureStreakCause(""), "a result with no provider failure resets the count")
}

// The stop names and unwraps to the provider sentinel that reached the limit,
// so callers classify it with errors.Is, and it is recognized as a provider
// stop through any join with publication failures.
func TestRunProviderFailureError_UnwrapsItsCause(t *testing.T) {
	stop := &runProviderFailureError{RunID: "run-1", Count: 3, Cause: constants.ErrInferenceModelLoadFailed}
	require.ErrorIs(t, stop, constants.ErrInferenceModelLoadFailed)
	require.NotErrorIs(t, stop, constants.ErrInferenceGenerateFailed)
	assert.Contains(t, stop.Error(), "3 consecutive provider failures")
	assert.Equal(t, inference.AttemptFailureModelLoadFailed, inference.ClassifyAttemptFailure(stop))

	joined := errors.Join(fmt.Errorf("publish: %w", constants.ErrEvaluationPublicationFailed), stop)
	assert.True(t, runStoppedByProvider(joined))
	assert.True(t, runStoppedByProvider(errors.Join(fmt.Errorf("publish: %w", constants.ErrEvaluationPublicationFailed), &runModelNotFoundError{RunID: "run-1"})))
	assert.False(t, runStoppedByProvider(fmt.Errorf("publish: %w", constants.ErrEvaluationPublicationFailed)))
}

func TestRunResidencyTarget_SelectsOwnerAndReleasePolicy(t *testing.T) {
	localVariant := &evalv1.ModelVariant{ServedModelTag: "qwen3:4b", ProviderClass: constants.InferenceProviderOllama}
	hostedVariant := &evalv1.ModelVariant{ServedModelTag: "gpt-4o", ProviderClass: constants.InferenceProviderOpenAI}

	sharedTopology := evaluation.CampaignOperatorTopology{
		Inference: evaluation.CampaignOperatorRuntime{OperatorID: "op-main", OperatorSessionID: "sess-main"},
	}
	separateTopology := evaluation.CampaignOperatorTopology{
		Inference:      evaluation.CampaignOperatorRuntime{OperatorID: "op-main", OperatorSessionID: "sess-main"},
		JudgeInference: evaluation.CampaignOperatorRuntime{OperatorID: "op-judge", OperatorSessionID: "sess-judge"},
	}

	cases := []struct {
		name        string
		spec        *evalv1.EvaluationCampaignSpec
		topology    evaluation.CampaignOperatorTopology
		wantSession string
		wantRelease bool
	}{
		{
			name:        "local subject on shared session releases on finish",
			spec:        &evalv1.EvaluationCampaignSpec{ModelRegistry: []*evalv1.ModelVariant{localVariant}, JudgeVariant: localVariant},
			topology:    sharedTopology,
			wantSession: "sess-main",
			wantRelease: true,
		},
		{
			name:        "local subject with separate judge owns subject session and releases",
			spec:        &evalv1.EvaluationCampaignSpec{ModelRegistry: []*evalv1.ModelVariant{localVariant}, JudgeVariant: localVariant},
			topology:    separateTopology,
			wantSession: "sess-main",
			wantRelease: true,
		},
		{
			name:        "hosted subject with local judge on separate session does not unload shared judge",
			spec:        &evalv1.EvaluationCampaignSpec{ModelRegistry: []*evalv1.ModelVariant{hostedVariant}, JudgeVariant: localVariant},
			topology:    separateTopology,
			wantSession: "sess-judge",
			wantRelease: false,
		},
		{
			name:        "hosted subject with local judge on same session targets judge and releases",
			spec:        &evalv1.EvaluationCampaignSpec{ModelRegistry: []*evalv1.ModelVariant{hostedVariant}, JudgeVariant: localVariant},
			topology:    sharedTopology,
			wantSession: "sess-main",
			wantRelease: true,
		},
		{
			name:        "all hosted with separate judge keeps inference session without release",
			spec:        &evalv1.EvaluationCampaignSpec{ModelRegistry: []*evalv1.ModelVariant{hostedVariant}, JudgeVariant: hostedVariant},
			topology:    separateTopology,
			wantSession: "sess-main",
			wantRelease: false,
		},
	}
	for _, tc := range cases {
		sessionID, releaseOnFinish := runResidencyTarget(tc.spec, tc.topology)
		assert.Equal(t, tc.wantSession, sessionID, tc.name)
		assert.Equal(t, tc.wantRelease, releaseOnFinish, tc.name)
	}
}

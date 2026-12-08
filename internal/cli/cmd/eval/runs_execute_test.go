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
	"github.com/zerotrustdata/ztd/internal/services/inference"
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

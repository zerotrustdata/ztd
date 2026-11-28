// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// A trace sealed under an earlier agent-trace version is retired evidence:
// still malformed for this release, and also classified as retired so callers
// such as the mirror restore queue can tell it apart from corrupted evidence.
func TestDecodeAgentTrace_EarlierSchemaIsRetired(t *testing.T) {
	for _, version := range []string{agentTraceSchemaVersionV10, "agent-trace.v11", agentTraceSchemaVersionV12, "agent-trace.v13"} {
		t.Run(version, func(t *testing.T) {
			trace, _ := validEvidenceTrace(t)
			relabelHistoricalTrace(t, trace, version)
			body, err := MarshalCanonicalJSONObject(trace)
			require.NoError(t, err)

			_, err = DecodeAgentTrace(body)

			require.ErrorIs(t, err, constants.ErrEvidenceSchemaRetired)
			assert.ErrorIs(t, err, constants.ErrEvidenceArtifactMalformed)
		})
	}
}

// A version this release never sealed (a later one, or not an agent-trace
// version at all) is malformed, never retired.
func TestDecodeAgentTrace_UnknownSchemaIsNotRetired(t *testing.T) {
	for _, version := range []string{"agent-trace.v15", "not-a-trace"} {
		t.Run(version, func(t *testing.T) {
			trace, _ := validEvidenceTrace(t)
			relabelHistoricalTrace(t, trace, version)
			body, err := MarshalCanonicalJSONObject(trace)
			require.NoError(t, err)

			_, err = DecodeAgentTrace(body)

			require.ErrorIs(t, err, constants.ErrEvidenceArtifactMalformed)
			assert.NotErrorIs(t, err, constants.ErrEvidenceSchemaRetired)
		})
	}
}

func TestCampaignMirrorRestoreFailureStatus(t *testing.T) {
	retired := fmt.Errorf("evaluation: publish assignment agent trace: %w",
		fmt.Errorf("evaluation: validate agent trace: %w: %w", constants.ErrEvidenceSchemaRetired, constants.ErrEvidenceArtifactMalformed))

	assert.Equal(t, CampaignMirrorReconcileRetired, campaignMirrorRestoreFailureStatus(retired))
	assert.Equal(t, CampaignMirrorReconcileFailed, campaignMirrorRestoreFailureStatus(constants.ErrEvidenceArtifactMalformed))
}

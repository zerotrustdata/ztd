// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// relabelHistoricalTrace restamps trace under an earlier schema version
// without validating it, so a test can check how the validator treats that
// version. SealAgentTrace refuses to produce earlier versions.
func relabelHistoricalTrace(t *testing.T, trace *AgentTrace, version string) {
	t.Helper()
	trace.SchemaVersion = version
	trace.EvidenceDigest = ""
	digest, err := ComputeAgentTraceDigest(trace)
	require.NoError(t, err)
	trace.EvidenceDigest = digest
}

// Content judgments are v10 evidence. A v9 trace that carries them is refused
// with ErrEvidenceArtifactMalformed, while the same judgments sealed under the
// current version validate.
func TestAgentTraceV10_RejectsV9ContentJudgments(t *testing.T) {
	judgments := []AgentContentJudgment{{CriterionID: "criterion-1", Met: true, Rationale: "judged"}}

	current, _ := v7EvidenceTrace(t)
	current.ContentJudgments = judgments
	relabelAgentTrace(t, current, agentTraceSchemaVersion)

	historical, _ := v7EvidenceTrace(t)
	historical.ContentJudgments = judgments
	relabelHistoricalTrace(t, historical, agentTraceSchemaVersionV9)

	body, err := MarshalCanonicalJSONObject(historical)
	require.NoError(t, err)
	_, err = DecodeAgentTrace(body)
	require.ErrorIs(t, err, constants.ErrEvidenceArtifactMalformed)
	assert.ErrorIs(t, ValidateAgentTraceDigest(historical), constants.ErrEvidenceArtifactMalformed)
}

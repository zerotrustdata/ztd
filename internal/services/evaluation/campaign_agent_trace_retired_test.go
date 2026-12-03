// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// agent-trace.v14 stays verifiable after v15: a sealed v14 trace decodes, and
// the campaign executor accepts it as a version it seals so it is graded with
// the final observations it froze.
func TestDecodeAgentTrace_V14StaysVerifiable(t *testing.T) {
	trace, _ := validEvidenceTrace(t)
	relabelHistoricalTrace(t, trace, agentTraceSchemaVersionV14)
	body, err := MarshalCanonicalJSONObject(trace)
	require.NoError(t, err)

	decoded, err := DecodeAgentTrace(body)

	require.NoError(t, err)
	assert.Equal(t, agentTraceSchemaVersionV14, decoded.SchemaVersion)
	assert.NoError(t, agentTraceSchemaPinError(&AgentTrace{SchemaVersion: agentTraceSchemaVersionV14}))
	assert.NoError(t, agentTraceSchemaPinError(&AgentTrace{SchemaVersion: agentTraceSchemaVersion}))
	assert.ErrorIs(t, agentTraceSchemaPinError(&AgentTrace{SchemaVersion: "agent-trace.v13"}), constants.ErrEvidenceArtifactMalformed)
}

// A version this release never sealed (a later one, or not an agent-trace
// version at all) is malformed, never retired.
func TestDecodeAgentTrace_UnknownSchemaIsNotRetired(t *testing.T) {
	for _, version := range []string{"agent-trace.v16", "not-a-trace"} {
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

// sealRetiredTraceBody returns a sealed body under a retired version carrying
// a field this release dropped (data) and one it reshaped (roster as a string).
func sealRetiredTraceBody(version, finalOutput string) []byte {
	rest := `"run_id":"run-1","assignment_id":"assignment-1","designated_role":"primary","data":{"operator_id":"data-op"},"roster":"legacy","final_output":"` + finalOutput + `"}`
	preimage := `{"schema_version":"` + version + `","evidence_digest":"",` + rest
	digest := sha256.Sum256([]byte(preimage))
	return []byte(`{"schema_version":"` + version + `","evidence_digest":"` + hex.EncodeToString(digest[:]) + `",` + rest)
}

// A forced mirror restore admits a retired trace once its digest matches the
// sealed bytes, and publishes those bytes unchanged.
func TestLoadAssignmentAgentTraceArtifact_AdmittingRetiredReturnsSealedBody(t *testing.T) {
	ctx := context.Background()
	store := NewStore(newCampaignRuntimeFileService(t))
	body := sealRetiredTraceBody("agent-trace.v13", "sealed answer")
	require.NoError(t, store.SaveAssignmentAgentTrace(ctx, "run-1", "assignment-1", body))

	_, _, err := store.LoadAssignmentAgentTraceArtifact(ctx, "run-1", "assignment-1")
	require.ErrorIs(t, err, constants.ErrEvidenceSchemaRetired, "the default store still refuses retired evidence")

	trace, loaded, err := store.AdmittingRetiredAgentTraces().LoadAssignmentAgentTraceArtifact(ctx, "run-1", "assignment-1")
	require.NoError(t, err)
	assert.Equal(t, body, loaded)
	assert.Equal(t, "agent-trace.v13", trace.SchemaVersion)
	assert.Equal(t, "primary", trace.DesignatedRole)
	assert.Equal(t, "sealed answer", trace.FinalOutput)
	assert.Empty(t, trace.Roster, "a reshaped field decodes as its zero value")
}

func TestDecodeAgentTrace_AdmittingRetiredStillChecksDigestAndVersion(t *testing.T) {
	tampered := bytes.Replace(sealRetiredTraceBody("agent-trace.v13", "sealed answer"), []byte("sealed answer"), []byte("edited answer"), 1)
	_, err := decodeAgentTrace(tampered, true)
	require.ErrorIs(t, err, constants.ErrChecksumMismatch)

	_, err = decodeAgentTrace(sealRetiredTraceBody("agent-trace.v15", "sealed answer"), true)
	require.ErrorIs(t, err, constants.ErrEvidenceArtifactMalformed, "a version never sealed is not admitted as retired")
	assert.NotErrorIs(t, err, constants.ErrEvidenceSchemaRetired)
}

func TestCampaignMirrorRestoreFailureStatus(t *testing.T) {
	retired := fmt.Errorf("evaluation: publish assignment agent trace: %w",
		fmt.Errorf("evaluation: validate agent trace: %w: %w", constants.ErrEvidenceSchemaRetired, constants.ErrEvidenceArtifactMalformed))

	assert.Equal(t, CampaignMirrorReconcileRetired, campaignMirrorRestoreFailureStatus(retired))
	assert.Equal(t, CampaignMirrorReconcileFailed, campaignMirrorRestoreFailureStatus(constants.ErrEvidenceArtifactMalformed))
}

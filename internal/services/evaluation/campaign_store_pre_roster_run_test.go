// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"path"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func storeTestRun(runID string) *evalv1.EvaluationRun {
	return &evalv1.EvaluationRun{
		SchemaVersion: CampaignSchemaVersion,
		RunId:         runID,
		CampaignBinding: &evalv1.ModelCampaignBinding{
			CampaignId:                 "campaign-a",
			CampaignDigest:             "sha256:campaign",
			InferenceOperatorSessionId: "inference-session",
		},
		StartedAt: timestamppb.Now(),
	}
}

// preRosterTestRun is a run as a binary before the harness roster recorded
// it: one Data Operator session in binding field 7 and no data_roster.
func preRosterTestRun(runID string) *evalv1.EvaluationRun {
	run := storeTestRun(runID)
	run.CampaignBinding.DataOperatorSessionId = "pre-roster-data-session"
	return run
}

func TestStore_LoadRunReadsPreRosterBindingWithoutRewritingIt(t *testing.T) {
	ctx := context.Background()
	files := newCampaignRuntimeFileService(t)
	store := NewStore(files)
	run := preRosterTestRun("run-pre-roster")
	require.NoError(t, store.SaveRun(ctx, run))
	statePath := path.Join(constants.EvaluationRunsPath, run.GetRunId(), constants.EvaluationRunStateFilename)
	stored, err := files.ReadFile(ctx, statePath)
	require.NoError(t, err)

	loaded, err := store.LoadRun(ctx, run.GetRunId())
	require.NoError(t, err)
	assert.Equal(t, "pre-roster-data-session", loaded.GetCampaignBinding().GetDataOperatorSessionId())
	assert.Empty(t, loaded.GetCampaignBinding().GetDataRoster())

	after, err := files.ReadFile(ctx, statePath)
	require.NoError(t, err)
	assert.Equal(t, stored, after, "loading never rewrites the record")
}

func TestStore_LoadRunKeepsMalformedErrorForOtherDecodeFailures(t *testing.T) {
	ctx := context.Background()
	files := newCampaignRuntimeFileService(t)
	dir := path.Join(constants.EvaluationRunsPath, "run-garbage")
	require.NoError(t, files.MkdirAll(ctx, dir, constants.PermDirPrivate))
	require.NoError(t, files.WriteFile(ctx, path.Join(dir, constants.EvaluationRunStateFilename), []byte("not a run"), constants.PermFilePrivate))

	_, err := NewStore(files).LoadRun(ctx, "run-garbage")
	require.ErrorIs(t, err, constants.ErrEvidenceArtifactMalformed)
}

func TestStore_ListRunIDsIncludesPreRosterRuns(t *testing.T) {
	ctx := context.Background()
	store := NewStore(newCampaignRuntimeFileService(t))
	require.NoError(t, store.SaveRun(ctx, storeTestRun("run-current")))
	require.NoError(t, store.SaveRun(ctx, preRosterTestRun("run-old-1")))
	require.NoError(t, store.SaveRun(ctx, preRosterTestRun("run-old-2")))

	runIDs, err := store.ListRunIDs(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"run-current", "run-old-1", "run-old-2"}, runIDs)
	_, err = RunFeedVerificationDrift(ctx, store, map[string]string{"run-current": "verified"})
	require.NoError(t, err)
}

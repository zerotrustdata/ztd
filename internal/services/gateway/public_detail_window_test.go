// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License.

package gateway

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

// detailWindowTestSummary is an evaluation summary record naming a release.
func detailWindowTestSummary(t *testing.T, sequence int64, runID, release, basis string) models.PublicFeedRecord {
	t.Helper()
	body, err := json.Marshal(map[string]string{
		"kind":           publicEvaluationSummaryKind,
		"dataset_id":     campaignMirrorDatasetID(runID),
		"run_id":         runID,
		"release":        release,
		"release_basis":  basis,
		"schema_version": constants.ExplorerViewSchemaVersion,
	})
	require.NoError(t, err)
	return taskIndexTestRawRecord(sequence, body)
}

// The window orders series numerically, so v1.10.x is newer than v1.9.x, and
// keeps the newest limit series. Patch releases share their series.
func TestBuildPublicDetailWindowKeepsNewestSeries(t *testing.T) {
	summaries := []models.PublicFeedRecord{
		detailWindowTestSummary(t, 1, "run-v19", "v1.9.1", constants.ReleaseBasisRecorded),
		detailWindowTestSummary(t, 2, "run-v1100", "v1.10.0", constants.ReleaseBasisRecorded),
		detailWindowTestSummary(t, 3, "run-v1102", "v1.10.2", constants.ReleaseBasisRecorded),
		detailWindowTestSummary(t, 4, "run-v111", "v1.11.0", constants.ReleaseBasisRecorded),
		detailWindowTestSummary(t, 5, "run-v17", "v1.7.3", constants.ReleaseBasisAsserted),
	}
	window, err := buildPublicDetailWindow(summaries, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"v1.11.x", "v1.10.x"}, window.series)
	assert.Equal(t, map[string]bool{"run-v19": true, "run-v17": true}, window.summaryOnlyRuns)
	assert.Equal(t, map[string]bool{campaignMirrorDatasetID("run-v19"): true, campaignMirrorDatasetID("run-v17"): true}, window.summaryOnlyDatasets)

	wide, err := buildPublicDetailWindow(summaries, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"v1.11.x", "v1.10.x", "v1.9.x", "v1.7.x"}, wide.series)
	assert.Empty(t, wide.summaryOnlyRuns)
}

// A run with no recorded or asserted release names no series and is summary-only.
func TestBuildPublicDetailWindowUnknownReleaseIsSummaryOnly(t *testing.T) {
	window, err := buildPublicDetailWindow([]models.PublicFeedRecord{
		detailWindowTestSummary(t, 1, "run-new", "v1.11.0", constants.ReleaseBasisRecorded),
		detailWindowTestSummary(t, 2, "run-unknown", "", constants.ReleaseBasisUnknown),
		detailWindowTestSummary(t, 3, "run-unattributed", "v1.11.0", constants.ReleaseBasisUnknown),
	}, constants.PublicDetailReleaseSeriesDefault)
	require.NoError(t, err)
	assert.Equal(t, []string{"v1.11.x"}, window.series)
	assert.Equal(t, map[string]bool{"run-unknown": true, "run-unattributed": true}, window.summaryOnlyRuns)
}

// A summary-only dataset keeps its catalog and summaries and drops per-run
// detail and activity. Records of other datasets and of no dataset are carried.
func TestPublicDetailWindowCarriesOnlySummariesOfSummaryOnlyRuns(t *testing.T) {
	old := campaignMirrorDatasetID("run-old")
	window := publicDetailWindow{series: []string{"v1.11.x"}, summaryOnlyDatasets: map[string]bool{old: true}, summaryOnlyRuns: map[string]bool{"run-old": true}}
	for _, kind := range []string{publicSnapshotCatalogKind, publicEvaluationSummaryKind, publicSnapshotModelSummaryKind, publicSnapshotSuiteSummaryKind} {
		assert.True(t, window.carries(publicSnapshotIdentity{Kind: kind, DatasetID: old}, false), kind)
	}
	for _, kind := range []string{"PublicAssignmentLifecycleRecord", publicSnapshotAssignmentResultKind, "methodology_snapshot"} {
		assert.False(t, window.carries(publicSnapshotIdentity{Kind: kind, DatasetID: old}, false), kind)
	}
	assert.False(t, window.carries(publicSnapshotIdentity{Kind: "stage_updated", DatasetID: old, EventID: "e1"}, true))
	assert.True(t, window.carries(publicSnapshotIdentity{Kind: "methodology_snapshot", DatasetID: campaignMirrorDatasetID("run-new")}, false))
	assert.True(t, window.carries(publicSnapshotIdentity{Kind: "stage_updated", EventID: "e2"}, true))

	oldBundle := models.PublicProofCatalogEntry{Filename: "run-old" + constants.PublicRunBundleFilenameSuffix, SourceRunID: "run-old"}
	newBundle := models.PublicProofCatalogEntry{Filename: "run-new" + constants.PublicRunBundleFilenameSuffix, SourceRunID: "run-new"}
	fixture := models.PublicProofCatalogEntry{Filename: "scenario-a.input.json", SourceRunID: "run-old"}
	assert.False(t, window.carriesArtifact(oldBundle))
	assert.True(t, window.carriesArtifact(newBundle))
	assert.True(t, window.carriesArtifact(fixture), "fixtures are shared by scenario and stay")
	assert.True(t, publicDetailWindow{}.carriesArtifact(oldBundle), "the zero window carries everything")
}

// A negative window is a configuration error; zero selects the default.
func TestNewPublicMirrorServerValidatesDetailWindow(t *testing.T) {
	store := openTestPublicMirrorStore(t, newProducerFileSvc(t))
	_, err := NewPublicMirrorServer(nil, store, PublicMirrorConfig{DetailReleaseSeries: -1})
	require.ErrorIs(t, err, constants.ErrPublicFeedDetailWindowConfig)
	mirror, err := NewPublicMirrorServer(nil, store, PublicMirrorConfig{})
	require.NoError(t, err)
	assert.Equal(t, constants.PublicDetailReleaseSeriesDefault, mirror.detailReleaseSeries)
}

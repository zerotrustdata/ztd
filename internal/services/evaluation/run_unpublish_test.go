// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

func (f *archiveFixture) unpublisher(live bool, publication CampaignPublicationStateStore, now time.Time) *Unpublisher {
	return NewUnpublisher(f.files, func(RunLease) bool { return live }, publication, func() time.Time { return now })
}

func TestUnpublisherUnpublishRunMarksRunDiscardsPublicationAndKeepsEvidence(t *testing.T) {
	f := newArchiveFixture(t)
	ctx := context.Background()
	publication := newRecordingPublicationStateStore()

	report, err := f.unpublisher(false, publication, archiveTestNow).UnpublishRun(ctx, "run-a")
	require.NoError(t, err)
	assert.Equal(t, "run-a", report.RunID)
	assert.False(t, report.Archived)
	assert.Equal(t, archiveTestNow.UTC(), report.UnpublishedAt)
	assert.Equal(t, []string{"run-a"}, publication.discarded)

	_, err = f.store.LoadRun(ctx, "run-a")
	require.NoError(t, err, "unpublish keeps the run's evidence")
	unpublished, err := f.store.RunUnpublished(ctx, "run-a")
	require.NoError(t, err)
	assert.True(t, unpublished)
	unpublished, err = f.store.RunUnpublished(ctx, "run-b")
	require.NoError(t, err)
	assert.False(t, unpublished)

	backupDir := f.backUp(t)
	assert.Contains(t, backedUpPaths(t, backupDir), activeEvalLayout().runUnpublishedPath("run-a"), "backups and exports carry the marker")
}

func TestUnpublisherUnpublishRunMarksArchivedRunAndMarkerSurvivesUnarchive(t *testing.T) {
	f := newArchiveFixture(t)
	ctx := context.Background()
	_, err := f.archiver(false).ArchiveRun(ctx, "run-a", "operator-1")
	require.NoError(t, err)
	publication := newRecordingPublicationStateStore()

	report, err := f.unpublisher(false, publication, archiveTestNow).UnpublishRun(ctx, "run-a")
	require.NoError(t, err)
	assert.True(t, report.Archived)
	assert.Equal(t, []string{"run-a"}, publication.discarded)

	_, err = f.archiver(false).UnarchiveRun(ctx, "run-a")
	require.NoError(t, err)
	unpublished, err := f.store.RunUnpublished(ctx, "run-a")
	require.NoError(t, err)
	assert.True(t, unpublished, "the marker moves with the run")
}

func TestUnpublisherUnpublishRunRejectsRunningRun(t *testing.T) {
	f := newArchiveFixture(t)
	ctx := context.Background()
	f.holdLease(t, "run-a")
	publication := newRecordingPublicationStateStore()

	_, err := f.unpublisher(true, publication, archiveTestNow).UnpublishRun(ctx, "run-a")
	require.ErrorIs(t, err, constants.ErrEvaluationRunRunning)
	assert.Empty(t, publication.discarded)
	unpublished, err := f.store.RunUnpublished(ctx, "run-a")
	require.NoError(t, err)
	assert.False(t, unpublished)
}

func TestUnpublisherUnpublishRunRejectsUnknownRun(t *testing.T) {
	f := newArchiveFixture(t)
	publication := newRecordingPublicationStateStore()

	_, err := f.unpublisher(false, publication, archiveTestNow).UnpublishRun(context.Background(), "run-missing")
	require.ErrorIs(t, err, constants.ErrNotFound)
	assert.Empty(t, publication.discarded)
}

// A failed discard leaves the run marked, so no publish path sends it again,
// and a second unpublish retries the discard and keeps the first time.
func TestUnpublisherUnpublishRunKeepsMarkerWhenDiscardFailsAndRetries(t *testing.T) {
	f := newArchiveFixture(t)
	ctx := context.Background()
	publication := newRecordingPublicationStateStore()
	publication.failOn = "run-a"

	_, err := f.unpublisher(false, publication, archiveTestNow).UnpublishRun(ctx, "run-a")
	require.ErrorIs(t, err, constants.ErrPublicFeedDisabled)
	unpublished, err := f.store.RunUnpublished(ctx, "run-a")
	require.NoError(t, err)
	assert.True(t, unpublished)

	publication.failOn = ""
	report, err := f.unpublisher(false, publication, archiveTestNow.Add(time.Hour)).UnpublishRun(ctx, "run-a")
	require.NoError(t, err)
	assert.Equal(t, archiveTestNow.UTC(), report.UnpublishedAt)
	assert.Equal(t, []string{"run-a"}, publication.discarded)
}

func TestCampaignPublicationCoordinatorRefusesUnpublishedRun(t *testing.T) {
	f := newArchiveFixture(t)
	ctx := context.Background()
	_, err := f.unpublisher(false, newRecordingPublicationStateStore(), archiveTestNow).UnpublishRun(ctx, "run-a")
	require.NoError(t, err)
	exporter := &batchRecordingCampaignFeedExporter{}
	state := NewMemoryCampaignPublicationStateStore()
	coordinator := NewCampaignPublicationCoordinator(f.store, f.files, state, exporter)
	request := campaignFeedPublishRequest{IdempotencyKey: "run-a:record", RecordType: models.PublicFeedRecordTypeProjection, Body: []byte(`{}`)}

	_, err = coordinator.exportFeedRecords(ctx, "run-a", []campaignFeedPublishRequest{request})
	require.ErrorIs(t, err, constants.ErrEvaluationRunUnpublished)
	assert.Empty(t, exporter.batches)

	_, err = coordinator.exportFeedRecords(ctx, "run-b", []campaignFeedPublishRequest{{IdempotencyKey: "run-b:record", RecordType: models.PublicFeedRecordTypeProjection, Body: []byte(`{}`)}})
	require.NoError(t, err)
	assert.Len(t, exporter.batches, 1)

	_, err = NewCampaignMirrorReconciler(coordinator, f.store, nil).ReconcileRun(ctx, "run-a", true)
	require.ErrorIs(t, err, constants.ErrEvaluationRunUnpublished)
}

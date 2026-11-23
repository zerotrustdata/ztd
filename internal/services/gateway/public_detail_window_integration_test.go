//go:build integration

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License.

package gateway

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

// detailWindowRunRecords are one run's current records: catalog, evaluation
// and model summaries, methodology, a queued assignment's lifecycle record, and
// another assignment's result.
func detailWindowRunRecords(t *testing.T, env *mirrorTestEnv, first int64, runID, release string) []models.PublicFeedRecord {
	t.Helper()
	datasetID := campaignMirrorDatasetID(runID)
	identity := func(kind string) map[string]string {
		return map[string]string{"kind": kind, "dataset_id": datasetID, "run_id": runID, "release": release, "release_basis": constants.ReleaseBasisRecorded, "schema_version": constants.ExplorerViewSchemaVersion}
	}
	model := identity(constants.ExplorerKindModelSummary)
	model["variant_id"], model["role"] = "variant-"+runID, "primary"
	lifecycleBody, err := json.Marshal(map[string]any{
		"schema_version":  "1.0.0",
		"message_type":    "PublicAssignmentLifecycleRecord",
		"idempotency_key": runID + ":queued:lifecycle",
		"record":          map[string]string{"run_id": runID, "assignment_id": runID + "-queued", "scenario_id": "task-" + runID + "@1.0.0", "lifecycle_status": "EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_QUEUED"},
	})
	require.NoError(t, err)
	resultBody, err := json.Marshal(taskIndexTestEnvelope{
		SchemaVersion:  "1.0.0",
		MessageType:    publicSnapshotAssignmentResultKind,
		IdempotencyKey: runID + ":assignment",
		Record: publicAssignmentResultWire{
			RunID: runID, AssignmentID: runID + "-assignment", ScenarioID: "task-" + runID + "@1.0.0",
			LifecycleStatus: "EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED", SummaryStatus: "EVALUATION_VERDICT_STATUS_PASS",
			CompletedAt: "2026-11-01T00:00:00Z",
		},
	})
	require.NoError(t, err)
	return []models.PublicFeedRecord{
		env.makeRecord(first, models.NewPublicFeedObject(identity(constants.ExplorerKindCatalogSnapshot))),
		env.makeRecord(first+1, models.NewPublicFeedObject(identity(constants.ExplorerKindEvaluationSummary))),
		env.makeRecord(first+2, models.NewPublicFeedObject(model)),
		env.makeRecord(first+3, models.NewPublicFeedObject(identity(constants.ExplorerKindMethodologySnapshot))),
		taskIndexTestRawRecord(first+4, lifecycleBody),
		taskIndexTestRawRecord(first+5, resultBody),
	}
}

// detailWindowKinds maps each dataset to the record kinds the read model carries for it.
func detailWindowKinds(bootstrap models.PublicFeedBootstrap) map[string][]string {
	kinds := map[string][]string{}
	for _, item := range bootstrap.RecentProjections {
		kind, _ := item.StringField("kind")
		datasetID, _ := item.StringField("dataset_id")
		if messageType, ok := item.StringField("message_type"); ok {
			kind = messageType
			var envelope struct {
				Record struct {
					RunID string `json:"run_id"`
				} `json:"record"`
			}
			raw, _ := json.Marshal(item)
			_ = json.Unmarshal(raw, &envelope)
			datasetID = campaignMirrorDatasetID(envelope.Record.RunID)
		}
		kinds[datasetID] = append(kinds[datasetID], kind)
	}
	return kinds
}

// The read model carries runs of the two newest series in full and keeps only
// the catalog, evaluation, and model summaries of older runs. Their task index
// results and run bundles are not published; the signed store keeps every row.
func TestPublicDetailWindow_OlderSeriesAreSummaryOnly(t *testing.T) {
	ctx := t.Context()
	env := newMirrorTestEnv(t)
	client := layoutClient(t)
	var records []models.PublicFeedRecord
	for index, run := range []struct{ runID, release string }{
		{"run-v19", "v1.9.1"}, {"run-v110", "v1.10.2"}, {"run-v111", "v1.11.0"},
	} {
		records = append(records, detailWindowRunRecords(t, env, int64(index*6+1), run.runID, run.release)...)
	}
	_, accepted := env.sendIngest(env.buildBatch(records, constants.PublicFeedZeroHashHex))
	require.True(t, accepted.Accepted)

	var bootstrap models.PublicFeedBootstrap
	require.Equal(t, http.StatusOK, env.getJSON("/bootstrap?source="+env.sourceID, &bootstrap))
	assert.Equal(t, constants.PublicReadModelSchemaVersion, bootstrap.SchemaVersion)
	assert.Equal(t, []string{"v1.11.x", "v1.10.x"}, bootstrap.DetailReleaseSeries)
	kinds := detailWindowKinds(bootstrap)
	full := []string{"PublicAssignmentLifecycleRecord", "catalog_snapshot", "evaluation_summary", "methodology_snapshot", "model_summary"}
	assert.ElementsMatch(t, full, kinds[campaignMirrorDatasetID("run-v111")])
	assert.ElementsMatch(t, full, kinds[campaignMirrorDatasetID("run-v110")])
	assert.ElementsMatch(t, []string{"catalog_snapshot", "evaluation_summary", "model_summary"}, kinds[campaignMirrorDatasetID("run-v19")])
	taskIDs := make([]string, 0, len(bootstrap.TaskIndex))
	for _, entry := range bootstrap.TaskIndex {
		taskIDs = append(taskIDs, entry.TaskID)
	}
	assert.ElementsMatch(t, []string{"task-run-v110", "task-run-v111"}, taskIDs)
	stored, err := env.store.snapshotRecords(ctx, env.sourceID)
	require.NoError(t, err)
	assert.Len(t, stored, len(records), "the signed store keeps every current row")

	// The summary-only dataset is still published for restore's dataset lookup.
	var snapshot models.PublicFeedSnapshot
	assert.Equal(t, http.StatusOK, env.getJSON("/snapshot?dataset="+campaignMirrorDatasetID("run-v19")+"&source="+env.sourceID, &snapshot))

	oldBody, newBody := []byte("old run bundle"), []byte("new run bundle")
	oldBundle := makeTestCatalogEntry("run-v19"+constants.PublicRunBundleFilenameSuffix, oldBody)
	oldBundle.SourceRunID = "run-v19"
	newBundle := makeTestCatalogEntry("run-v111"+constants.PublicRunBundleFilenameSuffix, newBody)
	newBundle.SourceRunID = "run-v111"
	segment := makeTestSegment(env, 1, constants.PublicFeedZeroHashHex, []models.PublicProofCatalogEntry{oldBundle, newBundle}, nil)
	require.NoError(t, env.mirror.storeProofPackage(ctx, models.PublicProofIngestRequest{
		SourceID: env.sourceID, Segment: &segment,
		Artifacts: []models.PublicProofIngestArtifact{{ArtifactID: oldBundle.ArtifactID, Content: oldBody}, {ArtifactID: newBundle.ArtifactID, Content: newBody}},
	}))
	selected, err := env.mirror.LayoutArtifacts(ctx, env.sourceID)
	require.NoError(t, err)
	require.Len(t, selected, 1)
	assert.Equal(t, newBundle.ArtifactID, selected[0].ArtifactID)
	response, body := layoutGet(t, client, env.publicServer.URL, "/runs/"+newBundle.ArtifactID+".jsonl.gz")
	require.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, newBody, body)
	response, _ = layoutGet(t, client, env.publicServer.URL, "/runs/"+oldBundle.ArtifactID+".jsonl.gz")
	assert.Equal(t, http.StatusNotFound, response.StatusCode, "a summary-only run's bundle is not served")
	_, found, err := env.store.proofArtifact(ctx, oldBundle.ArtifactID)
	require.NoError(t, err)
	assert.True(t, found, "the store keeps the bundle")
}

// A wider window carries every series in full.
func TestPublicDetailWindow_ConfiguredWindowWidens(t *testing.T) {
	env := newMirrorTestEnv(t)
	var records []models.PublicFeedRecord
	for index, run := range []struct{ runID, release string }{
		{"run-v19", "v1.9.1"}, {"run-v110", "v1.10.2"}, {"run-v111", "v1.11.0"},
	} {
		records = append(records, detailWindowRunRecords(t, env, int64(index*6+1), run.runID, run.release)...)
	}
	_, accepted := env.sendIngest(env.buildBatch(records, constants.PublicFeedZeroHashHex))
	require.True(t, accepted.Accepted)
	reopened, err := NewPublicMirrorServer(env.mirror.logger, env.store, PublicMirrorConfig{DetailReleaseSeries: 3})
	require.NoError(t, err)
	bootstrap, err := reopened.currentBootstrap(t.Context(), env.sourceID)
	require.NoError(t, err)
	assert.Equal(t, []string{"v1.11.x", "v1.10.x", "v1.9.x"}, bootstrap.DetailReleaseSeries)
	assert.Contains(t, detailWindowKinds(bootstrap)[campaignMirrorDatasetID("run-v19")], "methodology_snapshot")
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

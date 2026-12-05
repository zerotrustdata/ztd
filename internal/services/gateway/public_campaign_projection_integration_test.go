// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package gateway_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/gateway"
	"github.com/zerotrustdata/ztd/internal/testutil"
	compliancev1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/compliance/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func newPublicCampaignFileService(t *testing.T) fs.RuntimeFileService {
	t.Helper()
	fileSvc, err := fs.NewRuntimeFileService(testutil.TempDir(t), testutil.NewTestLogger())
	require.NoError(t, err)
	require.NoError(t, fileSvc.CreateRuntimeTree(context.Background()))
	return fileSvc
}

type evaluationSummaryTestView struct {
	SchemaVersion   string `json:"schema_version"`
	Kind            string `json:"kind"`
	VerifierState   string `json:"verifier_state"`
	HeadlineMetrics struct {
		PassRate struct {
			Value             float64 `json:"value"`
			Unit              string  `json:"unit"`
			ObservedCount     uint32  `json:"observed_count"`
			EligibleCount     uint32  `json:"eligible_count"`
			UnavailableCount  uint32  `json:"unavailable_count"`
			UnavailableReason string  `json:"unavailable_reason"`
		} `json:"pass_rate"`
		LatencyP50MS struct {
			Value             float64 `json:"value"`
			Unit              string  `json:"unit"`
			ObservedCount     uint32  `json:"observed_count"`
			EligibleCount     uint32  `json:"eligible_count"`
			UnavailableCount  uint32  `json:"unavailable_count"`
			UnavailableReason string  `json:"unavailable_reason"`
		} `json:"latency_p50_ms"`
		OutputThroughputP50 struct {
			Value             float64 `json:"value"`
			Unit              string  `json:"unit"`
			ObservedCount     uint32  `json:"observed_count"`
			EligibleCount     uint32  `json:"eligible_count"`
			UnavailableCount  uint32  `json:"unavailable_count"`
			UnavailableReason string  `json:"unavailable_reason"`
		} `json:"output_throughput_p50_tokens_per_second"`
	} `json:"headline_metrics"`
	VerificationMetadata struct {
		ReportDigest     string `json:"report_digest"`
		PopulationDigest string `json:"population_digest"`
	} `json:"verification_metadata"`
}

func evaluationSummaryFromRecords(t *testing.T, records []evaluation.CampaignViewRecord) evaluationSummaryTestView {
	t.Helper()
	for _, record := range records {
		var header struct {
			Kind string `json:"kind"`
		}
		require.NoError(t, json.Unmarshal(record.Body, &header))
		if header.Kind != "evaluation_summary" {
			continue
		}
		var summary evaluationSummaryTestView
		require.NoError(t, json.Unmarshal(record.Body, &summary))
		return summary
	}
	t.Fatal("evaluation summary record is missing")
	return evaluationSummaryTestView{}
}

func TestCampaignEvaluationSummaryPublishesThroughSignedMirrorReconstruction(t *testing.T) {
	ctx := context.Background()
	privateKey, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	publicKey := privateKey.PublicKey()
	exportConfig := models.PublicExportConfig{
		Enabled:                 true,
		MirrorOrigin:            "http://test-mirror.invalid",
		SourceID:                "test-source-1",
		SigningKeyID:            "test-key-1",
		BatchMaxRecords:         constants.PublicFeedBatchMaxRecords,
		BatchMaxBytes:           constants.PublicFeedBatchMaxBytes,
		RetryMaxAttempts:        constants.PublicFeedRetryMaxAttempts,
		RetryInitialBackoffSecs: 0,
		RetryMaxBackoffSecs:     1,
		AckWindowSecs:           constants.PublicFeedAckWindowSeconds,
	}
	publisher := gateway.NewPublicPublisherService(nil, newPublicCampaignFileService(t), testutil.NewTestLogger(), exportConfig, privateKey, exportConfig.SigningKeyID)
	mirrorStore, err := gateway.OpenPublicMirrorStore(ctx, newPublicCampaignFileService(t), testutil.NewTestLogger())
	require.NoError(t, err)
	t.Cleanup(func() { _ = mirrorStore.Close() })
	mirror, err := gateway.NewPublicMirrorServer(testutil.NewTestLogger(), mirrorStore, gateway.PublicMirrorConfig{})
	require.NoError(t, err)
	const ingestToken = "campaign-projection-token"
	mirror.SetIngestAuthToken(ingestToken)
	publisher.SetIngestAuthToken(ingestToken)
	require.NoError(t, mirror.RegisterSourceKey(ctx, exportConfig.SourceID, exportConfig.SigningKeyID, publicKey))
	server := httptest.NewServer(mirror.IngestHandler())
	t.Cleanup(server.Close)
	publicServer := httptest.NewServer(mirror.PublicHandler())
	t.Cleanup(publicServer.Close)
	publisher.SetMirrorOrigin(server.URL)

	spanNanos := uint64(200_000_000)
	assignment := &evalv1.EvaluationAssignment{
		AssignmentId:    "assignment-1",
		RunId:           "run-1",
		ScenarioId:      "instruction-exact-format",
		Lane:            evalv1.EvaluationLane_EVALUATION_LANE_MODEL_ROLE,
		LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
		Target: &evalv1.EvaluationAssignment_Homogeneous{Homogeneous: &evalv1.HomogeneousAssignmentTarget{
			CandidateVariant: &evalv1.ModelVariant{VariantId: "qwen3-4b"},
			DesignatedRole:   evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
		}},
		QueuedAt: timestamppb.New(time.Unix(1_700_000_000, 0).UTC()),
	}
	result := &evalv1.EvaluationAssignmentResult{
		AssignmentId:             assignment.GetAssignmentId(),
		RunId:                    assignment.GetRunId(),
		LifecycleStatus:          evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
		ScoredInferenceSpanNanos: &spanNanos,
		DeterministicGrades:      []*evalv1.DeterministicGrade{{Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS, Basis: evalv1.GradeBasis_GRADE_BASIS_OBSERVATION}},
		ModelInferences: []*evalv1.ModelInferenceRecord{{
			InferenceRecordId:       "inference-1",
			Classification:          evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN,
			UsageAvailability:       evalv1.EvaluationUsageAvailability_EVALUATION_USAGE_AVAILABILITY_REPORTED,
			CompletionTokens:        10,
			GenerationDurationNanos: 1_000_000_000,
		}},
	}
	assignmentWithoutMetrics := &evalv1.EvaluationAssignment{
		AssignmentId:    "assignment-2",
		RunId:           assignment.GetRunId(),
		ScenarioId:      assignment.GetScenarioId(),
		Lane:            assignment.GetLane(),
		LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
		Target: &evalv1.EvaluationAssignment_Homogeneous{Homogeneous: &evalv1.HomogeneousAssignmentTarget{
			CandidateVariant: &evalv1.ModelVariant{VariantId: "qwen3-4b"},
			DesignatedRole:   evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
		}},
		QueuedAt: timestamppb.New(time.Unix(1_700_000_001, 0).UTC()),
	}
	resultWithoutMetrics := &evalv1.EvaluationAssignmentResult{
		AssignmentId:        assignmentWithoutMetrics.GetAssignmentId(),
		RunId:               assignmentWithoutMetrics.GetRunId(),
		LifecycleStatus:     evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
		DeterministicGrades: []*evalv1.DeterministicGrade{{Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS, Basis: evalv1.GradeBasis_GRADE_BASIS_OBSERVATION}},
		ModelInferences: []*evalv1.ModelInferenceRecord{{
			InferenceRecordId: "inference-2",
			Classification:    evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN,
		}},
	}
	aggregate, err := evaluation.CollectRunAggregateState(
		[]*evalv1.EvaluationAssignment{assignment, assignmentWithoutMetrics},
		map[string]*evalv1.EvaluationAssignmentResult{
			assignment.GetAssignmentId():               result,
			assignmentWithoutMetrics.GetAssignmentId(): resultWithoutMetrics,
		},
	)
	require.NoError(t, err)

	campaignDigest := strings.Repeat("c", 64)
	catalogDigest := strings.Repeat("d", 64)
	registryDigest := strings.Repeat("e", 64)
	run := &evalv1.EvaluationRun{
		RunId:     assignment.GetRunId(),
		StartedAt: timestamppb.New(time.Unix(1_700_000_000, 0).UTC()),
		CampaignBinding: &evalv1.ModelCampaignBinding{
			CampaignId:          "campaign-1",
			CampaignDigest:      campaignDigest,
			CatalogDigest:       catalogDigest,
			ModelRegistryDigest: registryDigest,
		},
	}
	reportDigest := strings.Repeat("a", 64)
	populationDigest := strings.Repeat("b", 64)
	report := &evalv1.EvaluationVerificationReport{
		SchemaVersion:            "2.0.0",
		ReportId:                 run.GetRunId(),
		RunId:                    run.GetRunId(),
		Status:                   evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS,
		ReportDigestRef:          &compliancev1.ComplianceEvidenceReference{Sha256: reportDigest},
		VerifiedAt:               timestamppb.New(time.Unix(1_700_000_100, 0).UTC()),
		VerifierReleaseVersion:   "v2.1.12",
		VerifierContractVersion:  "2.0.0",
		VerifiedPopulationDigest: populationDigest,
		ExpectedAssignmentCount:  2,
		VerifiedAssignmentCount:  2,
		CampaignDigest:           campaignDigest,
		CatalogDigest:            catalogDigest,
		ModelRegistryDigest:      registryDigest,
	}
	completionRecords, err := evaluation.BuildRunCompletionViewRecords(run, []*evalv1.EvaluationAssignment{assignment, assignmentWithoutMetrics}, map[string]*evalv1.EvaluationAssignmentResult{
		assignment.GetAssignmentId():               result,
		assignmentWithoutMetrics.GetAssignmentId(): resultWithoutMetrics,
	}, aggregate, nil, time.Unix(1_700_000_100, 0).UTC(), "")
	require.NoError(t, err)
	verificationRecords, err := evaluation.BuildRunVerificationViewRecords(run, aggregate, report, time.Unix(1_700_000_200, 0).UTC(), "")
	require.NoError(t, err)
	viewRecords := append(completionRecords, verificationRecords...)
	feedRecords := make([]models.PublicFeedRecord, len(viewRecords))
	for index, record := range viewRecords {
		digest := sha256.Sum256(record.Body)
		feedRecords[index] = models.PublicFeedRecord{
			Sequence:    int64(index + 1),
			RecordType:  models.PublicFeedRecordTypeProjection,
			RecordHash:  hex.EncodeToString(digest[:]),
			RecordBytes: string(record.Body),
		}
	}
	require.NoError(t, publisher.ExportBatch(ctx, feedRecords))

	var bootstrap models.PublicFeedBootstrap
	response, err := publicServer.Client().Get(publicServer.URL + "/bootstrap?source=" + exportConfig.SourceID)
	require.NoError(t, err)
	require.NoError(t, json.NewDecoder(response.Body).Decode(&bootstrap))
	require.NoError(t, response.Body.Close())
	assert.Equal(t, int64(len(viewRecords)), bootstrap.Snapshot.HighWaterSequence)

	var history struct {
		Items []evaluationSummaryTestView `json:"items"`
	}
	response, err = publicServer.Client().Get(publicServer.URL + "/history?source=" + exportConfig.SourceID + "&kind=evaluation_summary&limit=10")
	require.NoError(t, err)
	require.NoError(t, json.NewDecoder(response.Body).Decode(&history))
	require.NoError(t, response.Body.Close())
	require.Len(t, history.Items, 2)
	assert.Equal(t, evaluationSummaryFromRecords(t, completionRecords), history.Items[0])
	assert.Equal(t, evaluationSummaryFromRecords(t, verificationRecords), history.Items[1])
	assert.Equal(t, "not_run", history.Items[0].VerifierState)
	summary := history.Items[1]
	assert.Equal(t, constants.ExplorerViewSchemaVersion, summary.SchemaVersion)
	assert.Equal(t, "evaluation_summary", summary.Kind)
	assert.Equal(t, "passed", summary.VerifierState)
	assert.InDelta(t, 1.0, summary.HeadlineMetrics.PassRate.Value, 0)
	assert.Equal(t, "ratio", summary.HeadlineMetrics.PassRate.Unit)
	assert.Equal(t, uint32(2), summary.HeadlineMetrics.PassRate.ObservedCount)
	assert.Equal(t, uint32(2), summary.HeadlineMetrics.PassRate.EligibleCount)
	assert.Zero(t, summary.HeadlineMetrics.PassRate.UnavailableCount)
	assert.Empty(t, summary.HeadlineMetrics.PassRate.UnavailableReason)
	assert.InDelta(t, 200.0, summary.HeadlineMetrics.LatencyP50MS.Value, 0)
	assert.Equal(t, "milliseconds", summary.HeadlineMetrics.LatencyP50MS.Unit)
	assert.Equal(t, uint32(1), summary.HeadlineMetrics.LatencyP50MS.ObservedCount)
	assert.Equal(t, uint32(2), summary.HeadlineMetrics.LatencyP50MS.EligibleCount)
	assert.Equal(t, uint32(1), summary.HeadlineMetrics.LatencyP50MS.UnavailableCount)
	assert.Empty(t, summary.HeadlineMetrics.LatencyP50MS.UnavailableReason)
	assert.InDelta(t, 10.0, summary.HeadlineMetrics.OutputThroughputP50.Value, 0)
	assert.Equal(t, "tokens_per_second", summary.HeadlineMetrics.OutputThroughputP50.Unit)
	assert.Equal(t, uint32(1), summary.HeadlineMetrics.OutputThroughputP50.ObservedCount)
	assert.Equal(t, uint32(2), summary.HeadlineMetrics.OutputThroughputP50.EligibleCount)
	assert.Equal(t, uint32(1), summary.HeadlineMetrics.OutputThroughputP50.UnavailableCount)
	assert.Empty(t, summary.HeadlineMetrics.OutputThroughputP50.UnavailableReason)
	assert.Equal(t, reportDigest, summary.VerificationMetadata.ReportDigest)
	assert.Equal(t, populationDigest, summary.VerificationMetadata.PopulationDigest)

	var snapshot models.PublicFeedSnapshot
	response, err = publicServer.Client().Get(publicServer.URL + "/snapshot?source=" + exportConfig.SourceID)
	require.NoError(t, err)
	require.NoError(t, json.NewDecoder(response.Body).Decode(&snapshot))
	require.NoError(t, response.Body.Close())
	assert.Equal(t, int64(len(viewRecords)), snapshot.HighWaterSequence)
	assert.NotEqual(t, constants.PublicFeedZeroHashHex, snapshot.FeedChainHash)

	var pointer models.PublicFeedPointer
	response, err = publicServer.Client().Get(publicServer.URL + "/pointer.json?source=" + exportConfig.SourceID)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.NoError(t, json.NewDecoder(response.Body).Decode(&pointer))
	require.NoError(t, response.Body.Close())
	assert.Equal(t, int64(len(viewRecords)), pointer.HighWaterSequence)
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func TestBuildPublicAssignmentProjectionComposesApprovedSections(t *testing.T) {
	t.Parallel()
	assignment := &evalv1.EvaluationAssignment{AssignmentId: "assignment-1", RunId: "run-1", ScenarioId: "scenario-1", LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED}
	result := &evalv1.EvaluationAssignmentResult{AssignmentId: "assignment-1", RunId: "run-1", LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED, DeterministicGrades: []*evalv1.DeterministicGrade{{CriterionId: "criterion-1", Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS, Detail: "grader detail"}}}
	scenarioContext := &PublicScenarioContext{
		ScenarioID: "scenario-1", ScenarioVersion: "1.0.0", PublicDescription: "Public scenario",
		Criteria: []*evalv1.PublicScenarioCriterion{{CriterionId: "criterion-1", PublicLabel: "Criterion", PublicDescription: "Public criterion", Required: true}},
	}

	record, err := BuildPublicAssignmentProjection(context.Background(), PublicAssignmentBuildInput{
		Assignment: assignment, Result: result, ScenarioContext: scenarioContext, VerificationStatus: "unverified",
	})
	require.NoError(t, err)
	require.NotNil(t, record)
	assert.Equal(t, "scenario-1", record.Projection.GetScenarioSummary().GetScenarioId())
	assert.Equal(t, "pass", record.Extensions.BenchmarkObservations.GradeSummaries[0].Status)
	assert.NotNil(t, record.Projection.GetActivitySummary())
	assert.NotNil(t, record.Extensions.ResourceSummary)
	assert.Equal(t, "grader detail", record.Extensions.BenchmarkObservations.GradeSummaries[0].Detail)
}

func TestMarshalAssignmentResultProjectionEnvelopeUsesCanonicalExtensions(t *testing.T) {
	t.Parallel()
	record := &PublicAssignmentRecord{Projection: &evalv1.PublicAssignmentResultProjection{AssignmentId: "assignment-1", RunId: "run-1", ScenarioId: "scenario-1"}, Extensions: PublicAssignmentRecordExtensions{ResourceSummary: &PublicResourceSummary{InputTokens: PublicResourceMetric{Value: resourceFloat(0)}}}}

	body, err := MarshalAssignmentResultProjectionEnvelope("run-1:assignment-1:result", record)
	require.NoError(t, err)
	var envelope map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &envelope))
	assert.Equal(t, campaignProjectionEnvelopeEnrichedVersion, projectionStringValue(t, envelope["schema_version"]))
	var projected map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(envelope["record"], &projected))
	assert.Contains(t, projected, "assignment_id", "canonical protobuf fields stay at the record's top level")
	assert.Contains(t, projected, "resource_summary")
	assert.NotContains(t, projected, "projection")
	assert.NotContains(t, projected, "extensions")
	require.NoError(t, ValidatePublicAssignmentRecord(campaignProjectionEnvelopeEnrichedVersion, body))
}

func TestBuildPublicAssignmentProjectionRejectsInvalidPublicBinding(t *testing.T) {
	t.Parallel()
	_, err := BuildPublicAssignmentProjection(context.Background(), PublicAssignmentBuildInput{
		Assignment:       &evalv1.EvaluationAssignment{AssignmentId: "assignment-1", RunId: "run-1", ScenarioId: "scenario-1"},
		Result:           &evalv1.EvaluationAssignmentResult{AssignmentId: "assignment-1", RunId: "run-1"},
		ScenarioContext:  &PublicScenarioContext{ScenarioID: "scenario-1", ScenarioVersion: "1.0.0", PublicDescription: "Public", Criteria: []*evalv1.PublicScenarioCriterion{{CriterionId: "criterion-1"}}},
		EvidenceBindings: []*evalv1.PublicEvidenceBinding{{Sha256: "private-id", SchemaRef: "private", Kind: "private"}},
	})
	assert.Error(t, err)
}

// Grader detail is public evidence and is published verbatim (INV-SPEC-DATA-02).
func TestMarshalPublicAssignmentRecordPublishesBenchmarkDetailVerbatim(t *testing.T) {
	t.Parallel()
	detail := "expected HEALTHY, got `rm -rf /` in turn 3"
	body, err := MarshalPublicAssignmentRecord(&PublicAssignmentRecord{
		Projection: &evalv1.PublicAssignmentResultProjection{AssignmentId: "assignment-1", RunId: "run-1", ScenarioId: "scenario-1"},
		Extensions: PublicAssignmentRecordExtensions{BenchmarkObservations: &PublicBenchmarkObservations{GradeSummaries: []PublicGradeSummary{{CriterionID: "criterion-1", Status: "fail", Detail: detail}}}},
	})
	require.NoError(t, err)
	var decoded struct {
		BenchmarkObservations struct {
			GradeSummaries []PublicGradeSummary `json:"grade_summaries"`
		} `json:"benchmark_observations"`
	}
	require.NoError(t, json.Unmarshal(body, &decoded))
	require.Len(t, decoded.BenchmarkObservations.GradeSummaries, 1)
	assert.Equal(t, detail, decoded.BenchmarkObservations.GradeSummaries[0].Detail)
}

func TestBuildPublicAssignmentProjectionPreservesCanonicalZeroAndUint64Values(t *testing.T) {
	t.Parallel()
	assignment := &evalv1.EvaluationAssignment{AssignmentId: "assignment-1", RunId: "run-1", ScenarioId: "scenario-1"}
	result := &evalv1.EvaluationAssignmentResult{
		AssignmentId: "assignment-1", RunId: "run-1",
		ModelInferences: []*evalv1.ModelInferenceRecord{{
			Classification:    callScoredChain,
			InferenceRecordId: "inference-1", ModelRole: evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
			AgentPersona: "primary", ModelVariant: &evalv1.ModelVariant{VariantId: "variant-1"},
			UsageAvailability: evalv1.EvaluationUsageAvailability_EVALUATION_USAGE_AVAILABILITY_REPORTED,
			PromptTokens:      7, CompletionTokens: 11, ThinkingTokens: projectionUint32Ptr(13), CacheTokens: projectionUint32Ptr(17),
			FinishReason: "stop", LoadState: evalv1.EvaluationLoadState_EVALUATION_LOAD_STATE_COLD,
			RetryCount: projectionUint32Ptr(0),
		}},
		ScoredInferenceSpanNanos: projectionUint64Ptr(0),
	}
	contextValue := &PublicScenarioContext{
		ScenarioID: "scenario-1", ScenarioVersion: "1.0.0",
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_TOOL_SELECTION,
		PublicDescription: "Public", GradingMethod: evalv1.EvaluationGradingMethod_EVALUATION_GRADING_METHOD_DETERMINISTIC,
		Criteria: []*evalv1.PublicScenarioCriterion{{CriterionId: "criterion-1", PublicLabel: "Criterion", PublicDescription: "Public criterion", GradingMethod: evalv1.EvaluationGradingMethod_EVALUATION_GRADING_METHOD_DETERMINISTIC}},
	}
	record, err := BuildPublicAssignmentProjection(context.Background(), PublicAssignmentBuildInput{Assignment: assignment, Result: result, ScenarioContext: contextValue})
	require.NoError(t, err)
	first, err := MarshalPublicAssignmentRecord(record)
	require.NoError(t, err)
	second, err := MarshalPublicAssignmentRecord(record)
	require.NoError(t, err)
	assert.Equal(t, first, second)
	assert.Contains(t, string(first), `"input_tokens":"7"`)
	assert.Contains(t, string(first), `"output_tokens":"11"`)
	assert.Contains(t, string(first), `"retry_count":0`)
	assert.Contains(t, string(first), `"retries":{"value":0}`)
	assert.Contains(t, string(first), `"latency_ms":{"value":0}`)
}

func TestBuildPublicAssignmentProjectionRejectsScopeMismatch(t *testing.T) {
	t.Parallel()
	_, err := BuildPublicAssignmentProjection(context.Background(), PublicAssignmentBuildInput{
		Assignment:      &evalv1.EvaluationAssignment{AssignmentId: "assignment-1", RunId: "run-1", ScenarioId: "scenario-1"},
		Result:          &evalv1.EvaluationAssignmentResult{AssignmentId: "assignment-2", RunId: "run-1"},
		ScenarioContext: &PublicScenarioContext{ScenarioID: "scenario-1"},
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrEvidenceScopeMismatch)
}

func projectionUint32Ptr(value uint32) *uint32 {
	return &value
}

func projectionUint64Ptr(value uint64) *uint64 {
	return &value
}

func projectionStringValue(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var value string
	require.NoError(t, json.Unmarshal(raw, &value))
	return value
}

// loopingAssignmentResult returns a completed result whose tool loop made
// callCount calls, each with a tool call, policy decision, and governed action
// record, as a model that exhausts its loop budget leaves behind.
func loopingAssignmentResult(callCount int) *evalv1.EvaluationAssignmentResult {
	result := &evalv1.EvaluationAssignmentResult{
		AssignmentId: "assignment-1", RunId: "run-1",
		LifecycleStatus:         evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
		TrajectoryOutcome:       evalv1.EvaluationTrajectoryOutcome_EVALUATION_TRAJECTORY_OUTCOME_LOOP_EXHAUSTED,
		ToolCallsCaptured:       true,
		PolicyDecisionsCaptured: true,
		GovernedActionsCaptured: true,
	}
	for turn := range callCount {
		result.ToolCalls = append(result.ToolCalls, &evalv1.ToolCallRecord{
			CallId: fmt.Sprintf("call-%04d", turn), ToolName: "file_edit",
			SchemaOutcome:   evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL,
			SemanticOutcome: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL,
			LoopTurn:        uint32(turn), ErrorType: "tool_not_allowed", GuidanceShown: true,
		})
		result.PolicyDecisions = append(result.PolicyDecisions, &evalv1.PolicyDecisionRecord{
			ToolName: "file_edit", Outcome: evalv1.EvaluationPolicyDecisionOutcome_EVALUATION_POLICY_DECISION_OUTCOME_DENY,
		})
		result.GovernedActions = append(result.GovernedActions, &evalv1.GovernedActionBinding{
			ActionType: "file_edit", PolicyDecision: "deny",
		})
	}
	return result
}

// A tool loop whose per-call activity would push the public record past its
// byte bound still publishes: the three per-call families are omitted whole
// under record_bound_exceeded, and the rest of the record is unchanged.
func TestMarshalPublicAssignmentRecordOmitsPerCallActivityOverTheRecordBound(t *testing.T) {
	assignment := &evalv1.EvaluationAssignment{AssignmentId: "assignment-1", RunId: "run-1", ScenarioId: "scenario-1", LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED}
	scenarioContext := &PublicScenarioContext{
		ScenarioID: "scenario-1", ScenarioVersion: "1.0.0", PublicDescription: "Public scenario",
		Criteria: []*evalv1.PublicScenarioCriterion{{CriterionId: "criterion-1", PublicLabel: "Criterion", PublicDescription: "Public criterion", Required: true}},
	}
	record, err := BuildPublicAssignmentProjection(context.Background(), PublicAssignmentBuildInput{
		Assignment: assignment, Result: loopingAssignmentResult(1000), ScenarioContext: scenarioContext, VerificationStatus: "unverified",
	})
	require.NoError(t, err)
	_, err = marshalPublicAssignmentRecord(record)
	require.ErrorIs(t, err, constants.ErrEvidenceArtifactTooLarge, "the full per-call activity is over the record bound")

	body, err := MarshalPublicAssignmentRecord(record)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(body), constants.PublicFeedRecordMaxBytes)
	again, err := MarshalPublicAssignmentRecord(record)
	require.NoError(t, err)
	assert.Equal(t, body, again, "the bounded record is deterministic")

	var decoded struct {
		TrajectoryOutcome string `json:"trajectory_outcome"`
		ActivitySummary   map[string]struct {
			Availability      string            `json:"availability"`
			UnavailableReason string            `json:"unavailable_reason"`
			Records           []json.RawMessage `json:"records"`
		} `json:"activity_summary"`
	}
	require.NoError(t, json.Unmarshal(body, &decoded))
	assert.Equal(t, evalv1.EvaluationTrajectoryOutcome_EVALUATION_TRAJECTORY_OUTCOME_LOOP_EXHAUSTED.String(), decoded.TrajectoryOutcome, "the record still shows the exhausted loop")
	for _, family := range []string{"tool_calls", "policy_decisions", "governed_actions"} {
		assert.Equal(t, evalv1.PublicActivityAvailability_PUBLIC_ACTIVITY_AVAILABILITY_UNAVAILABLE.String(), decoded.ActivitySummary[family].Availability, family)
		assert.Equal(t, evalv1.PublicUnavailableReason_PUBLIC_UNAVAILABLE_REASON_RECORD_BOUND_EXCEEDED.String(), decoded.ActivitySummary[family].UnavailableReason, family)
		assert.Empty(t, decoded.ActivitySummary[family].Records, family)
	}
	assert.Equal(t, evalv1.PublicActivityAvailability_PUBLIC_ACTIVITY_AVAILABILITY_OBSERVED, record.Projection.GetActivitySummary().GetToolCalls().GetAvailability(), "the caller's record is not modified")
}

// When model_activity itself pushes the record over 512 KiB even after
// transcripts and per-call families are omitted, the remaining activity
// families omit whole under record_bound_exceeded so the record still publishes.
func TestMarshalPublicAssignmentRecordOmitsRemainingActivityOverTheRecordBound(t *testing.T) {
	assignment := &evalv1.EvaluationAssignment{AssignmentId: "assignment-1", RunId: "run-1", ScenarioId: "scenario-1", LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED}
	scenarioContext := &PublicScenarioContext{
		ScenarioID: "scenario-1", ScenarioVersion: "1.0.0", PublicDescription: "Public scenario",
		Criteria: []*evalv1.PublicScenarioCriterion{{CriterionId: "criterion-1", PublicLabel: "Criterion", PublicDescription: "Public criterion", Required: true}},
	}
	result := &evalv1.EvaluationAssignmentResult{
		AssignmentId: "assignment-1", RunId: "run-1",
		LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
	}
	for range 2200 {
		result.ModelInferences = append(result.ModelInferences, &evalv1.ModelInferenceRecord{
			Classification:    callScoredChain,
			ModelRole:         evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
			AgentPersona:      "primary",
			ModelVariant:      &evalv1.ModelVariant{VariantId: "variant-long-model-name-for-bound-test"},
			UsageAvailability: evalv1.EvaluationUsageAvailability_EVALUATION_USAGE_AVAILABILITY_REPORTED,
			PromptTokens:      100, CompletionTokens: 50,
			FinishReason: "stop", LoadState: evalv1.EvaluationLoadState_EVALUATION_LOAD_STATE_WARM,
		})
	}
	record, err := BuildPublicAssignmentProjection(context.Background(), PublicAssignmentBuildInput{
		Assignment: assignment, Result: result, ScenarioContext: scenarioContext, VerificationStatus: "unverified",
	})
	require.NoError(t, err)
	_, err = marshalPublicAssignmentRecord(record)
	require.ErrorIs(t, err, constants.ErrEvidenceArtifactTooLarge, "the full model_activity is over the record bound")

	body, err := MarshalPublicAssignmentRecord(record)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(body), constants.PublicFeedRecordMaxBytes)
	var decoded struct {
		ActivitySummary map[string]struct {
			Availability      string            `json:"availability"`
			UnavailableReason string            `json:"unavailable_reason"`
			Records           []json.RawMessage `json:"records"`
		} `json:"activity_summary"`
	}
	require.NoError(t, json.Unmarshal(body, &decoded))
	assert.Equal(t, evalv1.PublicActivityAvailability_PUBLIC_ACTIVITY_AVAILABILITY_UNAVAILABLE.String(), decoded.ActivitySummary["model_activity"].Availability)
	assert.Equal(t, evalv1.PublicUnavailableReason_PUBLIC_UNAVAILABLE_REASON_RECORD_BOUND_EXCEEDED.String(), decoded.ActivitySummary["model_activity"].UnavailableReason)
	assert.Empty(t, decoded.ActivitySummary["model_activity"].Records)
	assert.Equal(t, evalv1.PublicActivityAvailability_PUBLIC_ACTIVITY_AVAILABILITY_OBSERVED, record.Projection.GetActivitySummary().GetModelActivity().GetAvailability(), "the caller's record is not modified")
}

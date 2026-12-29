// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/constants"
	compliancev1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/compliance/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestCollectRunAggregateState(t *testing.T) {
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
		homogeneousAssignment("assign-2", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT),
	}
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": {
			AssignmentId:    "assign-1",
			LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
			DeterministicGrades: []*evalv1.DeterministicGrade{{
				Basis:  evalv1.GradeBasis_GRADE_BASIS_OBSERVATION,
				Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS,
			}},
		},
		"assign-2": {
			AssignmentId:    "assign-2",
			LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PARTIAL,
		},
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	assert.Equal(t, uint32(2), state.Scheduled)
	assert.Equal(t, uint32(2), state.Terminal)
	assert.Equal(t, uint32(1), state.Passed)
	assert.Equal(t, uint32(1), state.Failed)
	assert.Equal(t, uint32(1), state.ModelCount)
	assert.Equal(t, uint32(1), state.EvaluatedCount)
	assert.Equal(t, uint32(1), state.VariantRoles["qwen3-4b:primary"].Passed)
	assert.Equal(t, uint32(1), state.VariantRoles["qwen3-4b:assistant"].Failed)
}

func TestCollectRunAggregateState_HeterogeneousRolesHaveUniqueOutcomes(t *testing.T) {
	stack := mustHeterogeneousStack(t)
	primaryVariant := stack.GetPrimarySlot().GetVariantId()
	assistantVariant := stack.GetAssistantSlot().GetVariantId()
	liteVariant := stack.GetLiteSlot().GetVariantId()

	assignments := []*evalv1.EvaluationAssignment{
		{
			AssignmentId: "assign-p",
			Target: &evalv1.EvaluationAssignment_Heterogeneous{
				Heterogeneous: &evalv1.HeterogeneousAssignmentTarget{Stack: stack, DesignatedRole: evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY},
			},
		},
		{
			AssignmentId: "assign-a",
			Target: &evalv1.EvaluationAssignment_Heterogeneous{
				Heterogeneous: &evalv1.HeterogeneousAssignmentTarget{Stack: stack, DesignatedRole: evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT},
			},
		},
		{
			AssignmentId: "assign-l",
			Target: &evalv1.EvaluationAssignment_Heterogeneous{
				Heterogeneous: &evalv1.HeterogeneousAssignmentTarget{Stack: stack, DesignatedRole: evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE},
			},
		},
	}
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-p": {
			AssignmentId:    "assign-p",
			LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
			DeterministicGrades: []*evalv1.DeterministicGrade{{
				Basis:  evalv1.GradeBasis_GRADE_BASIS_OBSERVATION,
				Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS,
			}},
		},
		"assign-a": {
			AssignmentId:    "assign-a",
			LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
			DeterministicGrades: []*evalv1.DeterministicGrade{{
				Basis:  evalv1.GradeBasis_GRADE_BASIS_OBSERVATION,
				Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL,
			}},
		},
		// assign-l is still running / not terminal
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	assert.Equal(t, uint32(3), state.Scheduled)
	assert.Equal(t, uint32(2), state.Terminal)
	assert.Equal(t, uint32(1), state.Passed)
	assert.Equal(t, uint32(1), state.Failed)

	primaryBucket := state.VariantRoles[primaryVariant+":primary"]
	require.NotNil(t, primaryBucket)
	assert.Equal(t, uint32(1), primaryBucket.Scheduled)
	assert.Equal(t, uint32(1), primaryBucket.Terminal)
	assert.Equal(t, uint32(1), primaryBucket.Passed)
	assert.Equal(t, uint32(0), primaryBucket.Failed)

	assistantBucket := state.VariantRoles[assistantVariant+":assistant"]
	require.NotNil(t, assistantBucket)
	assert.Equal(t, uint32(1), assistantBucket.Scheduled)
	assert.Equal(t, uint32(1), assistantBucket.Terminal)
	assert.Equal(t, uint32(0), assistantBucket.Passed)
	assert.Equal(t, uint32(1), assistantBucket.Failed)

	liteBucket := state.VariantRoles[liteVariant+":lite"]
	require.NotNil(t, liteBucket)
	assert.Equal(t, uint32(1), liteBucket.Scheduled)
	assert.Equal(t, uint32(0), liteBucket.Terminal)
	assert.Equal(t, uint32(0), liteBucket.Passed)
	assert.Equal(t, uint32(0), liteBucket.Failed)
}

func TestCollectRunAggregateState_FormationChatCreditsParticipatingRolesWithoutDoubleCountingRunOutcomes(t *testing.T) {
	stack := mustHeterogeneousStack(t)
	primaryVariant := stack.GetPrimarySlot().GetVariantId()
	assistantVariant := stack.GetAssistantSlot().GetVariantId()
	liteVariant := stack.GetLiteSlot().GetVariantId()

	chatAssignment := func(id string, status evalv1.EvaluationAssignmentLifecycleStatus) *evalv1.EvaluationAssignment {
		return &evalv1.EvaluationAssignment{
			AssignmentId:    id,
			ScenarioId:      "scenario-" + id,
			Lane:            evalv1.EvaluationLane_EVALUATION_LANE_SYSTEM,
			LifecycleStatus: status,
			Target: &evalv1.EvaluationAssignment_Heterogeneous{
				Heterogeneous: &evalv1.HeterogeneousAssignmentTarget{
					Stack:          stack,
					DesignatedRole: evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
					ExecutionMode:  evalv1.FormationExecutionMode_FORMATION_EXECUTION_MODE_CHAT,
				},
			},
		}
	}
	roleCall := func(role evalv1.ModelCampaignRole, variantID string, tokens uint32, durNs uint64) *evalv1.ModelInferenceRecord {
		return &evalv1.ModelInferenceRecord{
			ModelRole:               role,
			ModelVariant:            &evalv1.ModelVariant{VariantId: variantID},
			Classification:          evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN,
			UsageAvailability:       evalv1.EvaluationUsageAvailability_EVALUATION_USAGE_AVAILABILITY_REPORTED,
			CompletionTokens:        tokens,
			GenerationDurationNanos: durNs,
			TotalDurationNanos:      durNs,
		}
	}

	passGrade := []*evalv1.DeterministicGrade{{Basis: evalv1.GradeBasis_GRADE_BASIS_OBSERVATION, Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS}}
	failGrade := []*evalv1.DeterministicGrade{{Basis: evalv1.GradeBasis_GRADE_BASIS_OBSERVATION, Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL}}

	// Mid-run: 2 of 4 chat assignments completed, 2 still queued/running.
	assignments := []*evalv1.EvaluationAssignment{
		chatAssignment("a1", evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED),
		chatAssignment("a2", evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED),
		chatAssignment("a3", evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_RUNNING),
		chatAssignment("a4", evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_QUEUED),
	}
	span1 := uint64(1_500_000_000)
	span2 := uint64(3_000_000_000)
	results := map[string]*evalv1.EvaluationAssignmentResult{
		// a1: Lite triaged -> Assistant (Dash) solved and passed (Primary never ran).
		"a1": {
			AssignmentId:             "a1",
			LifecycleStatus:          evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
			DeterministicGrades:      passGrade,
			ScoredInferenceSpanNanos: &span1,
			ModelInferences: []*evalv1.ModelInferenceRecord{
				roleCall(evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE, liteVariant, 10, 200_000_000),
				roleCall(evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT, assistantVariant, 40, 800_000_000),
			},
		},
		// a2: Lite triaged -> Assistant -> Lite escalated -> Primary failed.
		"a2": {
			AssignmentId:             "a2",
			LifecycleStatus:          evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
			DeterministicGrades:      failGrade,
			ScoredInferenceSpanNanos: &span2,
			ModelInferences: []*evalv1.ModelInferenceRecord{
				roleCall(evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE, liteVariant, 12, 250_000_000),
				roleCall(evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT, assistantVariant, 30, 600_000_000),
				roleCall(evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE, liteVariant, 8, 150_000_000),
				roleCall(evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, primaryVariant, 100, 2_000_000_000),
			},
		},
	}

	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	assert.Equal(t, uint32(4), state.Scheduled)
	assert.Equal(t, uint32(2), state.Terminal)
	assert.Equal(t, uint32(1), state.Passed)
	assert.Equal(t, uint32(1), state.Failed)
	assert.Equal(t, uint32(3), state.EvaluatedCount)

	// Run-level and formation-level terminal_outcomes count each assignment once.
	runOutcomes := aggregateTerminalOutcomes(state)
	assert.Equal(t, uint32(1), runOutcomes[TerminalOutcomeCompleted])
	assert.Equal(t, uint32(1), runOutcomes[TerminalOutcomeModelFailed])
	require.Len(t, state.Formations, 1)
	formationOutcomes := aggregateTerminalOutcomes(state.Formations[0].State)
	assert.Equal(t, uint32(1), formationOutcomes[TerminalOutcomeCompleted])
	assert.Equal(t, uint32(1), formationOutcomes[TerminalOutcomeModelFailed])

	// All three participating role buckets advance mid-run with honest coverage in (0, 1).
	primaryBucket := state.VariantRoles[primaryVariant+":primary"]
	assistantBucket := state.VariantRoles[assistantVariant+":assistant"]
	liteBucket := state.VariantRoles[liteVariant+":lite"]
	require.NotNil(t, primaryBucket)
	require.NotNil(t, assistantBucket)
	require.NotNil(t, liteBucket)

	assert.Equal(t, uint32(3), primaryBucket.Scheduled) // 1 participated + 2 unsettled
	assert.Equal(t, uint32(1), primaryBucket.Terminal)
	assert.Equal(t, uint32(0), primaryBucket.Passed)
	assert.Equal(t, uint32(1), primaryBucket.Failed)
	require.NotNil(t, primaryBucket.OutputTokensP50.Value)
	assert.InDelta(t, 100.0, *primaryBucket.OutputTokensP50.Value, 0)

	assert.Equal(t, uint32(4), assistantBucket.Scheduled) // 2 participated + 2 unsettled
	assert.Equal(t, uint32(2), assistantBucket.Terminal)
	assert.Equal(t, uint32(1), assistantBucket.Passed)
	assert.Equal(t, uint32(1), assistantBucket.Failed)
	require.NotNil(t, assistantBucket.OutputTokensP50.Value)
	assert.InDelta(t, 35.0, *assistantBucket.OutputTokensP50.Value, 0)

	assert.Equal(t, uint32(4), liteBucket.Scheduled) // 2 participated + 2 unsettled
	assert.Equal(t, uint32(2), liteBucket.Terminal)
	assert.Equal(t, uint32(1), liteBucket.Passed)
	assert.Equal(t, uint32(1), liteBucket.Failed)
	require.NotNil(t, liteBucket.OutputTokensP50.Value)
	assert.InDelta(t, 15.0, *liteBucket.OutputTokensP50.Value, 0)

	// Once all assignments settle, every participating role reaches coverage == 1.0.
	assignments[2].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	assignments[3].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	results["a3"] = &evalv1.EvaluationAssignmentResult{
		AssignmentId:        "a3",
		LifecycleStatus:     evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
		DeterministicGrades: passGrade,
		ModelInferences: []*evalv1.ModelInferenceRecord{
			roleCall(evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE, liteVariant, 10, 200_000_000),
			roleCall(evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT, assistantVariant, 50, 900_000_000),
		},
	}
	results["a4"] = &evalv1.EvaluationAssignmentResult{
		AssignmentId:        "a4",
		LifecycleStatus:     evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
		DeterministicGrades: passGrade,
		ModelInferences: []*evalv1.ModelInferenceRecord{
			roleCall(evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE, liteVariant, 10, 200_000_000),
			roleCall(evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, primaryVariant, 80, 1_200_000_000),
		},
	}

	settled, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	assert.True(t, runAggregateSettled(settled))
	assert.Equal(t, uint32(3), aggregateTerminalOutcomes(settled)[TerminalOutcomeCompleted])
	assert.Equal(t, uint32(1), aggregateTerminalOutcomes(settled)[TerminalOutcomeModelFailed])

	for _, key := range []string{primaryVariant + ":primary", assistantVariant + ":assistant", liteVariant + ":lite"} {
		bucket := settled.VariantRoles[key]
		require.NotNil(t, bucket)
		assert.Equal(t, bucket.Scheduled, bucket.Terminal, "settled formation chat role %s must reach 100%% coverage", key)
		rec := buildCompletedModelSummaryRecord("ds-live-chat", "2026-12-28T00:00:00Z", bucket, CampaignRelease{})
		assert.InDelta(t, 1.0, rec.EvaluationCoverage, 0)
		assert.Equal(t, "exploratory_partial", rec.QualityState)
	}
}

// Run pass rates include all terminal outcomes. Model accuracy keeps its
// separate denominator of assignments judged on the model.
func TestRunPassRateIncludesProviderFailures(t *testing.T) {
	passGrade := []*evalv1.DeterministicGrade{{Basis: evalv1.GradeBasis_GRADE_BASIS_OBSERVATION, Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS}}
	failGrade := []*evalv1.DeterministicGrade{{Basis: evalv1.GradeBasis_GRADE_BASIS_OBSERVATION, Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL}}
	const completed = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
		homogeneousAssignment("assign-2", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
		homogeneousAssignment("assign-3", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": {AssignmentId: "assign-1", LifecycleStatus: completed, DeterministicGrades: passGrade},
		"assign-2": {AssignmentId: "assign-2", LifecycleStatus: completed, DeterministicGrades: failGrade},
		"assign-3": {AssignmentId: "assign-3", LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PROVIDER_FAILED},
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	assert.Equal(t, uint32(3), state.Terminal)
	assert.Equal(t, uint32(2), state.Judged)
	assert.Equal(t, uint32(2), state.VariantRoles["qwen3-4b:primary"].Judged)

	require.NotNil(t, state.Headline)
	require.NotNil(t, state.Headline.PassRate.Value)
	assert.InDelta(t, 1.0/3, *state.Headline.PassRate.Value, 1e-9)
	assert.Equal(t, uint32(3), state.Headline.PassRate.Eligible)
	assert.Equal(t, uint32(3), state.Headline.PassRate.Observed)
	assert.Zero(t, state.Headline.PassRate.Unavailable)

	state.Headline = nil
	projected := headlineMetricsForState(state).PassRate
	require.NotNil(t, projected.Value)
	assert.InDelta(t, 1.0/3, *projected.Value, 1e-9)
	assert.Equal(t, uint32(3), projected.EligibleCount)

	model := buildModelSummaryRecord("ds", "2026-01-01T00:00:00Z", state.VariantRoles["qwen3-4b:primary"], CampaignRelease{})
	require.NotNil(t, model.PassRate)
	assert.InDelta(t, 0.5, model.PassRate.Estimate, 1e-9)
	assert.Equal(t, uint32(2), model.PassRate.Denominator)
	assert.Equal(t, uint32(1), model.TerminalOutcomes[TerminalOutcomeProviderFailed])
}

// The leaderboard scores size, so the model summary publishes the frozen
// provider identity rather than a tag guessed from the variant ID, which
// cannot recover decimal sizes such as qwen3:0.6b.
func TestModelSummaryPublishesFrozenVariantIdentity(t *testing.T) {
	assignment := homogeneousAssignment("assign-1", "qwen3-0-6b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE)
	assignment.GetHomogeneous().CandidateVariant.ServedModelTag = "qwen3:0.6b"
	assignment.GetHomogeneous().CandidateVariant.ParameterCount = 751_632_384
	assignment.GetHomogeneous().CandidateVariant.ParameterCountSource = operatorv1.ParameterCountSource_PARAMETER_COUNT_SOURCE_MODEL_METADATA
	assignment.GetHomogeneous().CandidateVariant.Quantization = "Q8_0"
	assignment.GetHomogeneous().CandidateVariant.ModelFormat = "gguf"
	assignment.GetHomogeneous().CandidateVariant.ArtifactSizeBytes = 812_000_000
	assignment.GetHomogeneous().CandidateVariant.ContextLimit = 32768
	assignment.GetHomogeneous().CandidateVariant.ProviderClass = "test-provider"
	state, err := CollectRunAggregateState([]*evalv1.EvaluationAssignment{assignment}, nil)
	require.NoError(t, err)

	model := buildModelSummaryRecord("ds", "2026-01-01T00:00:00Z", state.VariantRoles["qwen3-0-6b:lite"], CampaignRelease{})
	assert.Equal(t, "qwen3:0.6b", model.ServedModelTag)
	assert.Equal(t, uint64(751_632_384), model.ParameterCount)
	body, err := marshalCanonicalViewRecord(model)
	require.NoError(t, err)
	assert.Contains(t, string(body), `"parameter_count":751632384`)
	assert.Contains(t, string(body), `"parameter_count_source":"model_metadata"`)
	assert.Contains(t, string(body), `"quantization_weight_class":"Q8_0"`)
	assert.Contains(t, string(body), `"model_format":"gguf"`)
	assert.Contains(t, string(body), `"artifact_size_bytes":812000000`)
	assert.Contains(t, string(body), `"context_limit":32768`)
	assert.Contains(t, string(body), `"backend_provider_class":"test-provider"`)
	assert.Equal(t, assignment.GetHomogeneous().CandidateVariant.GetModelDigest(), model.ModelDigest)

	unsized := buildModelSummaryRecord("ds", "2026-01-01T00:00:00Z", &variantRoleAggregate{VariantID: "qwen3-4b", Role: "primary"}, CampaignRelease{})
	assert.Empty(t, unsized.ServedModelTag)
	body, err = marshalCanonicalViewRecord(unsized)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "parameter_count")
	assert.NotContains(t, string(body), "quantization_weight_class")
	assert.NotContains(t, string(body), "artifact_size_bytes")
}

// A provider-only failed run has a zero run pass rate and no model accuracy.
func TestRunPassRateIsZeroWhenEveryProviderCallFails(t *testing.T) {
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": {AssignmentId: "assign-1", LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PROVIDER_FAILED},
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	require.NotNil(t, state.Headline)
	require.NotNil(t, state.Headline.PassRate.Value)
	assert.Zero(t, *state.Headline.PassRate.Value)
	assert.Equal(t, uint32(1), state.Headline.PassRate.Eligible)
	assert.Equal(t, uint32(1), state.Headline.PassRate.Observed)

	model := buildModelSummaryRecord("ds", "2026-01-01T00:00:00Z", state.VariantRoles["qwen3-4b:primary"], CampaignRelease{})
	assert.Nil(t, model.PassRate)
}

func TestAssignmentRunSeconds_ExcludesIdleGapsAndCountsOverlapOnce(t *testing.T) {
	at := func(seconds int64) *timestamppb.Timestamp {
		return timestamppb.New(time.Unix(1_700_000_000+seconds, 0).UTC())
	}
	executed := func(id string, start, end int64) (*evalv1.EvaluationAssignment, *evalv1.EvaluationAssignmentResult) {
		assignment := homogeneousAssignment(id, "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY)
		assignment.StartedAt = at(start)
		return assignment, &evalv1.EvaluationAssignmentResult{AssignmentId: id, CompletedAt: at(end)}
	}
	first, firstResult := executed("assign-1", 0, 60)
	overlapping, overlappingResult := executed("assign-2", 30, 90)
	// Resumed the next day: the overnight stop is not run time.
	resumed, resumedResult := executed("assign-3", 86_400, 86_430)
	// Interrupted by the stop and never resulted: no closed interval.
	interrupted := homogeneousAssignment("assign-4", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY)
	interrupted.StartedAt = at(90)
	interrupted.CompletedAt = at(80_000)
	queued := homogeneousAssignment("assign-5", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY)

	assignments := []*evalv1.EvaluationAssignment{resumed, overlapping, first, interrupted, queued}
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": firstResult, "assign-2": overlappingResult, "assign-3": resumedResult,
	}
	seconds := assignmentRunSeconds(assignments, results)
	require.NotNil(t, seconds)
	assert.InDelta(t, 120.0, *seconds, 0)

	assert.Nil(t, assignmentRunSeconds([]*evalv1.EvaluationAssignment{interrupted, queued}, nil))
}

func TestBuildRunAggregateViewRecords(t *testing.T) {
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	assignments[0].StartedAt = timestamppb.New(time.Unix(1_700_000_005, 0).UTC())
	assignments[0].GetHomogeneous().CandidateVariant.ServedModelTag = "qwen3:4b"
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": {
			AssignmentId:    "assign-1",
			CompletedAt:     timestamppb.New(time.Unix(1_700_000_035, 0).UTC()),
			LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
			DeterministicGrades: []*evalv1.DeterministicGrade{{
				Basis:  evalv1.GradeBasis_GRADE_BASIS_OBSERVATION,
				Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS,
			}},
		},
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	run := &evalv1.EvaluationRun{
		RunId:     "run-1",
		StartedAt: timestamppb.New(time.Unix(1_700_000_000, 0).UTC()),
		CampaignBinding: &evalv1.ModelCampaignBinding{
			CampaignId: "eval-smoke-mini",
		},
	}
	records, err := BuildRunAggregateViewRecords(run, state, nil, time.Unix(1_700_000_050, 0).UTC(), "")
	require.NoError(t, err)
	require.Len(t, records, 4)

	var summary evaluationSummaryRecord
	require.NoError(t, json.Unmarshal(records[0].Body, &summary))
	assert.Equal(t, constants.ExplorerViewSchemaVersion, summary.SchemaVersion)
	assert.Equal(t, "evaluation_summary", summary.Kind)
	assert.Equal(t, "model", summary.EvaluationUnit)
	assert.Equal(t, "completed", summary.LifecycleState)
	var publicSummary struct {
		RunStatus string `json:"run_status"`
	}
	require.NoError(t, json.Unmarshal(records[0].Body, &publicSummary))
	assert.Equal(t, "completed", publicSummary.RunStatus)
	assert.Equal(t, "exploratory_partial", summary.QualityState)
	require.NotNil(t, summary.RunSeconds)
	assert.InDelta(t, 30.0, *summary.RunSeconds, 0)

	var catalog catalogSnapshotRecord
	require.NoError(t, json.Unmarshal(records[1].Body, &catalog))
	assert.Equal(t, constants.ExplorerViewSchemaVersion, catalog.SchemaVersion)
	assert.Equal(t, "catalog_snapshot", catalog.Kind)
	assert.Equal(t, "ds-live-run-1", catalog.DatasetID)
	assert.Equal(t, uint32(1), catalog.AssignmentCount)
	assert.Equal(t, uint32(1), catalog.ProviderRequestCount)

	var model modelSummaryRecord
	require.NoError(t, json.Unmarshal(records[2].Body, &model))
	assert.Equal(t, constants.ExplorerViewSchemaVersion, model.SchemaVersion)
	assert.Equal(t, "model_summary", model.Kind)
	assert.Equal(t, "qwen3-4b", model.VariantID)
	assert.Equal(t, "primary", model.Role)
	assert.Equal(t, "qwen3:4b", model.DisplayName)
	assert.Equal(t, "qwen3:4b", model.ServedModelTag)
	require.NotNil(t, model.AgreementPairwise)
	assert.Equal(t, "source_unavailable", model.AgreementPairwise.UnavailableReason)
	require.NotNil(t, model.LatencyP50MS)
	assert.Equal(t, "no_scored_calls", model.LatencyP50MS.UnavailableReason)
	require.NotNil(t, model.OutputThroughputP50)
	assert.Equal(t, "no_scored_calls", model.OutputThroughputP50.UnavailableReason)

	var methodology methodologySnapshotRecord
	require.NoError(t, json.Unmarshal(records[3].Body, &methodology))
	assert.Equal(t, constants.ExplorerViewSchemaVersion, methodology.SchemaVersion)
	assert.Equal(t, "methodology_snapshot", methodology.Kind)
}

func TestBuildRunAggregateViewRecordsEmitsJudgeMetadata(t *testing.T) {
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	state, err := CollectRunAggregateState(assignments, nil)
	require.NoError(t, err)
	state.attachJudgeVariant(&evalv1.ModelVariant{
		VariantId:      "deepseek-ai-deepseek-v4-1-flash",
		ServedModelTag: "deepseek-ai/DeepSeek-V4.1-Flash",
	})
	run := &evalv1.EvaluationRun{
		RunId:     "run-judge-1",
		StartedAt: timestamppb.New(time.Unix(1_700_000_000, 0).UTC()),
		CampaignBinding: &evalv1.ModelCampaignBinding{
			CampaignId: "eval-smoke-mini",
		},
	}
	records, err := BuildRunAggregateViewRecords(run, state, nil, time.Unix(1_700_000_050, 0).UTC(), "")
	require.NoError(t, err)
	require.NotEmpty(t, records)

	var summary evaluationSummaryRecord
	require.NoError(t, json.Unmarshal(records[0].Body, &summary))
	assert.Equal(t, "deepseek-ai-deepseek-v4-1-flash", summary.JudgeVariantID)
	assert.Equal(t, "deepseek-ai/DeepSeek-V4.1-Flash", summary.JudgeServedModelTag)
}

func TestBuildRunAggregateViewRecordsEmitsGovernancePosture(t *testing.T) {
	cases := []struct {
		name    string
		posture evalv1.EvaluationGovernancePosture
		want    string
	}{
		{name: "doctrine", posture: evalv1.EvaluationGovernancePosture_EVALUATION_GOVERNANCE_POSTURE_DOCTRINE, want: "doctrine"},
		{name: "consensus", posture: evalv1.EvaluationGovernancePosture_EVALUATION_GOVERNANCE_POSTURE_CONSENSUS, want: "consensus"},
		{name: "ratify", posture: evalv1.EvaluationGovernancePosture_EVALUATION_GOVERNANCE_POSTURE_RATIFY, want: "ratify"},
		{name: "notary", posture: evalv1.EvaluationGovernancePosture_EVALUATION_GOVERNANCE_POSTURE_NOTARY, want: "notary"},
		{name: "unspecified omitted", posture: evalv1.EvaluationGovernancePosture_EVALUATION_GOVERNANCE_POSTURE_UNSPECIFIED, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assignments := []*evalv1.EvaluationAssignment{
				homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
			}
			state, err := CollectRunAggregateState(assignments, nil)
			require.NoError(t, err)
			run := &evalv1.EvaluationRun{
				RunId:         "run-posture-" + tc.name,
				ActivePosture: tc.posture,
				StartedAt:     timestamppb.New(time.Unix(1_700_000_000, 0).UTC()),
				CampaignBinding: &evalv1.ModelCampaignBinding{
					CampaignId: "eval-smoke-mini",
				},
			}
			records, err := BuildRunAggregateViewRecords(run, state, nil, time.Unix(1_700_000_050, 0).UTC(), "")
			require.NoError(t, err)
			require.NotEmpty(t, records)

			var summary evaluationSummaryRecord
			require.NoError(t, json.Unmarshal(records[0].Body, &summary))
			assert.Equal(t, constants.ExplorerViewSchemaVersion, summary.SchemaVersion)
			assert.Equal(t, tc.want, summary.GovernancePosture)

			var raw map[string]any
			require.NoError(t, json.Unmarshal(records[0].Body, &raw))
			if tc.want == "" {
				assert.NotContains(t, raw, "governance_posture")
			} else {
				assert.Equal(t, tc.want, raw["governance_posture"])
			}
		})
	}
}

func TestBuildRunAggregateViewRecordsScheduledNoProgress(t *testing.T) {
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
		homogeneousAssignment("assign-2", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT),
	}
	state, err := CollectRunAggregateState(assignments, nil)
	require.NoError(t, err)
	run := &evalv1.EvaluationRun{
		RunId:     "run-1",
		StartedAt: timestamppb.New(time.Unix(1_700_000_000, 0).UTC()),
		CampaignBinding: &evalv1.ModelCampaignBinding{
			CampaignId: "eval-smoke-mini",
		},
	}
	records, err := BuildRunAggregateViewRecords(run, state, nil, time.Unix(1_700_000_050, 0).UTC(), "")
	require.NoError(t, err)

	var summary evaluationSummaryRecord
	require.NoError(t, json.Unmarshal(records[0].Body, &summary))
	assert.Equal(t, "queued", summary.LifecycleState)
	assert.Equal(t, "not_evaluated", summary.QualityState)
}

func TestBuildRunAggregateViewRecordsCancelledRunReportsStopped(t *testing.T) {
	stopped := homogeneousAssignment("assign-2", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT)
	stopped.LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_STOPPED
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
		stopped,
	}
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": {
			AssignmentId:    "assign-1",
			LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
			DeterministicGrades: []*evalv1.DeterministicGrade{{
				Basis:  evalv1.GradeBasis_GRADE_BASIS_OBSERVATION,
				Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS,
			}},
		},
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	run := &evalv1.EvaluationRun{
		RunId:     "run-1",
		StartedAt: timestamppb.New(time.Unix(1_700_000_000, 0).UTC()),
		CampaignBinding: &evalv1.ModelCampaignBinding{
			CampaignId: "eval-smoke-mini",
		},
	}
	records, err := BuildRunAggregateViewRecords(run, state, nil, time.Unix(1_700_000_050, 0).UTC(), "")
	require.NoError(t, err)

	var summary evaluationSummaryRecord
	require.NoError(t, json.Unmarshal(records[0].Body, &summary))
	assert.Equal(t, "stopped", summary.LifecycleState)
	assert.Equal(t, uint32(1), summary.AssignmentCompleted)
	assert.Zero(t, summary.AssignmentFailed)
}

func TestBuildRunAggregateViewRecordsPartialProgress(t *testing.T) {
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
		homogeneousAssignment("assign-2", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT),
	}
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": {
			AssignmentId:    "assign-1",
			LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
			DeterministicGrades: []*evalv1.DeterministicGrade{{
				Basis:  evalv1.GradeBasis_GRADE_BASIS_OBSERVATION,
				Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS,
			}},
		},
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	run := &evalv1.EvaluationRun{
		RunId:     "run-1",
		StartedAt: timestamppb.New(time.Unix(1_700_000_000, 0).UTC()),
		CampaignBinding: &evalv1.ModelCampaignBinding{
			CampaignId: "eval-smoke-mini",
		},
	}
	records, err := BuildRunAggregateViewRecords(run, state, nil, time.Unix(1_700_000_050, 0).UTC(), "")
	require.NoError(t, err)

	var summary evaluationSummaryRecord
	require.NoError(t, json.Unmarshal(records[0].Body, &summary))
	assert.Equal(t, "running", summary.LifecycleState)
	assert.Equal(t, "live_in_progress", summary.QualityState)
}

func TestBuildRunCompletionViewRecords(t *testing.T) {
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
		homogeneousAssignment("assign-2", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT),
	}
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": {
			AssignmentId:    "assign-1",
			LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
			DeterministicGrades: []*evalv1.DeterministicGrade{{
				Basis:  evalv1.GradeBasis_GRADE_BASIS_OBSERVATION,
				Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS,
			}},
		},
		"assign-2": {
			AssignmentId:    "assign-2",
			LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PARTIAL,
		},
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	require.True(t, RunAggregateComplete(assignments, results, state))
	run := &evalv1.EvaluationRun{
		RunId:     "run-1",
		StartedAt: timestamppb.New(time.Unix(1_700_000_000, 0).UTC()),
		CampaignBinding: &evalv1.ModelCampaignBinding{
			CampaignId: "eval-smoke-mini",
		},
	}
	records, err := BuildRunCompletionViewRecords(run, assignments, results, state, nil, time.Unix(1_700_000_100, 0).UTC(), "")
	require.NoError(t, err)
	require.Len(t, records, 5)

	var summary evaluationSummaryRecord
	require.NoError(t, json.Unmarshal(records[0].Body, &summary))
	assert.Equal(t, "evaluation_summary", summary.Kind)
	assert.NotNil(t, summary.ModelRoleMapping)
	assert.Equal(t, "completed", summary.LifecycleState)
	assert.Nil(t, summary.RunSeconds, "assignments without started_at have no execution interval")
	assert.Equal(t, uint32(2), summary.AssignmentTotal)
	assert.Equal(t, uint32(1), summary.AssignmentCompleted)
	assert.Equal(t, uint32(1), summary.AssignmentFailed)
	assert.Equal(t, "exploratory_partial", summary.QualityState)

	var catalog catalogSnapshotRecord
	require.NoError(t, json.Unmarshal(records[1].Body, &catalog))
	assert.Equal(t, "catalog_snapshot", catalog.Kind)
	assert.Equal(t, "exploratory_partial", catalog.QualityState)
}

func TestBuildRunVerificationViewRecords(t *testing.T) {
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": {
			AssignmentId:    "assign-1",
			LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
			DeterministicGrades: []*evalv1.DeterministicGrade{{
				Basis:  evalv1.GradeBasis_GRADE_BASIS_OBSERVATION,
				Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS,
			}},
		},
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	run := &evalv1.EvaluationRun{
		RunId:     "run-1",
		StartedAt: timestamppb.New(time.Unix(1_700_000_000, 0).UTC()),
		CampaignBinding: &evalv1.ModelCampaignBinding{
			CampaignId:          "eval-smoke-mini",
			CampaignDigest:      "campaign-digest",
			CatalogDigest:       "catalog-digest",
			ModelRegistryDigest: "model-registry-digest",
		},
	}
	report := &evalv1.EvaluationVerificationReport{
		SchemaVersion:            "2.0.0",
		ReportId:                 "run-1",
		RunId:                    "run-1",
		Status:                   evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS,
		ReportDigestRef:          &compliancev1.ComplianceEvidenceReference{Sha256: strings.Repeat("a", 64)},
		VerifiedAt:               timestamppb.New(time.Unix(1_700_000_200, 0).UTC()),
		VerifierReleaseVersion:   "v2.1.10",
		VerifierContractVersion:  "2.0.0",
		VerifiedPopulationDigest: strings.Repeat("b", 64),
		CampaignDigest:           "campaign-digest",
		CatalogDigest:            "catalog-digest",
		ModelRegistryDigest:      "model-registry-digest",
		VerifiedAssignmentCount:  1,
		ExpectedAssignmentCount:  1,
	}
	records, err := BuildRunVerificationViewRecords(run, state, report, time.Unix(1_700_000_200, 0).UTC(), "")
	require.NoError(t, err)
	require.Len(t, records, 2)

	var summary evaluationSummaryRecord
	require.NoError(t, json.Unmarshal(records[0].Body, &summary))
	assert.Equal(t, "passed", summary.VerifierState)
	assert.Equal(t, "exploratory_verified", summary.QualityState)

	var model modelSummaryRecord
	require.NoError(t, json.Unmarshal(records[1].Body, &model))
	assert.Equal(t, "model_summary", model.Kind)
	assert.Equal(t, "exploratory_verified", model.QualityState)
	assert.Equal(t, "qwen3-4b", model.VariantID)
	assert.Equal(t, "primary", model.Role)
	assert.InDelta(t, 1.0, model.EvaluationCoverage, 0)
	require.NotNil(t, model.PassRate)
	assert.Equal(t, uint32(1), model.PassRate.Denominator)
}

func TestBuildRunVerificationViewRecordsEligibility(t *testing.T) {
	tests := []struct {
		name          string
		reportStatus  evalv1.EvaluationVerdictStatus
		expected      uint32
		verified      uint32
		terminal      uint32
		wantModelRows int
	}{
		{name: "failed report", reportStatus: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL, expected: 1, verified: 1, terminal: 1},
		{name: "mismatched population", reportStatus: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS, expected: 2, verified: 1, terminal: 1},
		{name: "incomplete aggregate", reportStatus: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS, expected: 2, verified: 1, terminal: 1},
		{name: "uncovered report", reportStatus: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS, expected: 2, verified: 1, terminal: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := &runAggregateState{
				Scheduled: tt.expected,
				Terminal:  tt.terminal,
				VariantRoles: map[string]*variantRoleAggregate{
					"qwen3-4b:primary": {VariantID: "qwen3-4b", Role: "primary", Scheduled: 1, Terminal: 1, Passed: 1, Outcomes: map[string]uint32{"completed": 1}},
				},
			}
			run := &evalv1.EvaluationRun{RunId: "run-eligibility"}
			report := &evalv1.EvaluationVerificationReport{
				SchemaVersion:            "2.0.0",
				RunId:                    run.GetRunId(),
				Status:                   tt.reportStatus,
				ReportDigestRef:          &compliancev1.ComplianceEvidenceReference{Sha256: strings.Repeat("a", 64)},
				VerifiedAt:               timestamppb.New(time.Unix(1_700_000_200, 0).UTC()),
				VerifierReleaseVersion:   "v2.1.10",
				VerifierContractVersion:  "2.0.0",
				VerifiedPopulationDigest: strings.Repeat("b", 64),
				ExpectedAssignmentCount:  tt.expected,
				VerifiedAssignmentCount:  tt.verified,
			}
			records, err := BuildRunVerificationViewRecords(run, state, report, time.Unix(1_700_000_200, 0).UTC(), "")
			require.NoError(t, err)
			assert.Len(t, records, 1+tt.wantModelRows)
		})
	}
}

func TestBuildRunVerificationViewRecordsEmitsEveryEligibleVariantRole(t *testing.T) {
	run := &evalv1.EvaluationRun{
		RunId: "run-multi-model",
		CampaignBinding: &evalv1.ModelCampaignBinding{
			CampaignDigest:      "campaign-digest",
			CatalogDigest:       "catalog-digest",
			ModelRegistryDigest: "model-registry-digest",
		},
	}
	state := &runAggregateState{
		Scheduled: 2,
		Terminal:  2,
		VariantRoles: map[string]*variantRoleAggregate{
			"model-a:primary":   {VariantID: "model-a", Role: "primary", Scheduled: 1, Terminal: 1, Judged: 1, Passed: 1, Outcomes: map[string]uint32{"completed": 1}},
			"model-b:assistant": {VariantID: "model-b", Role: "assistant", Scheduled: 1, Terminal: 1, Judged: 1, Failed: 1, Outcomes: map[string]uint32{"model_failed": 1}},
		},
	}
	report := &evalv1.EvaluationVerificationReport{
		SchemaVersion:            "2.0.0",
		RunId:                    run.GetRunId(),
		Status:                   evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS,
		ReportDigestRef:          &compliancev1.ComplianceEvidenceReference{Sha256: strings.Repeat("a", 64)},
		VerifiedAt:               timestamppb.New(time.Unix(1_700_000_200, 0).UTC()),
		VerifierReleaseVersion:   "v2.1.10",
		VerifierContractVersion:  "2.0.0",
		VerifiedPopulationDigest: strings.Repeat("b", 64),
		CampaignDigest:           "campaign-digest",
		CatalogDigest:            "catalog-digest",
		ModelRegistryDigest:      "model-registry-digest",
		ExpectedAssignmentCount:  2,
		VerifiedAssignmentCount:  2,
	}
	records, err := BuildRunVerificationViewRecords(run, state, report, time.Unix(1_700_000_200, 0).UTC(), "")
	require.NoError(t, err)
	require.Len(t, records, 3)
	var firstModel, secondModel modelSummaryRecord
	require.NoError(t, json.Unmarshal(records[1].Body, &firstModel))
	require.NoError(t, json.Unmarshal(records[2].Body, &secondModel))
	assert.Equal(t, "exploratory_verified", firstModel.QualityState)
	assert.Equal(t, "exploratory_verified", secondModel.QualityState)
	require.NotNil(t, secondModel.PassRate)
	assert.InDelta(t, 0.0, secondModel.PassRate.Estimate, 0)
	assert.NotEqual(t, firstModel.VariantID, secondModel.VariantID)
}

func TestBuildRunVerificationViewRecordsBoundFailurePublishesPartialModelRevisions(t *testing.T) {
	run := &evalv1.EvaluationRun{RunId: "run-failed", CampaignBinding: &evalv1.ModelCampaignBinding{CampaignDigest: "campaign", CatalogDigest: "catalog", ModelRegistryDigest: "registry"}}
	state := &runAggregateState{Scheduled: 1, Terminal: 1, VariantRoles: map[string]*variantRoleAggregate{"model-a:primary": {VariantID: "model-a", Role: "primary", Scheduled: 1, Terminal: 1, Failed: 1, Outcomes: map[string]uint32{"model_failed": 1}}}}
	report := &evalv1.EvaluationVerificationReport{SchemaVersion: "2.0.0", RunId: run.GetRunId(), Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL, ReportDigestRef: &compliancev1.ComplianceEvidenceReference{Sha256: strings.Repeat("c", 64)}, VerifiedAt: timestamppb.New(time.Unix(1_700_000_200, 0).UTC()), VerifierReleaseVersion: "v2.1.10", VerifierContractVersion: "2.0.0", VerifiedPopulationDigest: strings.Repeat("d", 64), CampaignDigest: "campaign", CatalogDigest: "catalog", ModelRegistryDigest: "registry", ExpectedAssignmentCount: 1, VerifiedAssignmentCount: 1}
	records, err := BuildRunVerificationViewRecords(run, state, report, time.Unix(1_700_000_200, 0).UTC(), "")
	require.NoError(t, err)
	require.Len(t, records, 2)
	var model modelSummaryRecord
	require.NoError(t, json.Unmarshal(records[1].Body, &model))
	assert.Equal(t, "exploratory_partial", model.QualityState)
}

func TestBoundVerificationRevisionKeysAreReportScoped(t *testing.T) {
	assert.NotEqual(t, BoundVerificationSummaryIdempotencyKey("run-1", "a"), BoundVerificationSummaryIdempotencyKey("run-1", "b"))
	assert.NotEqual(t, VerifiedModelSummaryIdempotencyKey("run-1", "model-1", "primary", "a"), VerifiedModelSummaryIdempotencyKey("run-1", "model-1", "primary", "b"))
}

func TestVerifiedModelSummaryIdempotencyKeyIsDistinctAndScoped(t *testing.T) {
	assert.NotEqual(t, RunVerificationIdempotencyKey("run-1"), VerifiedModelSummaryIdempotencyKey("run-1", "model-1", "primary", "a"))
	assert.NotEqual(t, VerifiedModelSummaryIdempotencyKey("run-1", "model-1", "primary", "a"), VerifiedModelSummaryIdempotencyKey("run-1", "model-1", "assistant", "a"))
	assert.NotEqual(t, VerifiedModelSummaryIdempotencyKey("run-1", "model-1", "primary", "a"), VerifiedModelSummaryIdempotencyKey("run-2", "model-1", "primary", "a"))
	assert.NotEqual(t, VerifiedModelSummaryIdempotencyKey("run-1", "model-1", "primary", "a"), VerifiedModelSummaryIdempotencyKey("run-1", "model-1", "primary", "b"))
}

func TestFormatCampaignVerifierFailureSummary(t *testing.T) {
	assert.Empty(t, formatCampaignVerifierFailureSummary(nil))
	assert.Equal(t, "assignment a: missing window", formatCampaignVerifierFailureSummary(&evalv1.EvaluationVerificationReport{
		FailureReasons: []string{"assignment a: missing window"},
	}))
	summary := formatCampaignVerifierFailureSummary(&evalv1.EvaluationVerificationReport{
		FailureReasons: []string{"one", "two", "three", "four"},
	})
	assert.Contains(t, summary, "4 verification failure(s)")
	assert.Contains(t, summary, "one")
	assert.Contains(t, summary, "... and 1 more")
	assert.IsType(t, "", summary)
}

func TestRunAggregateCompleteLifecycleWithoutPersistedResult(t *testing.T) {
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	assignments[0].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	results := map[string]*evalv1.EvaluationAssignmentResult{}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	require.True(t, RunAggregateComplete(assignments, results, state))
	assert.Equal(t, uint32(1), state.Terminal)
}

func TestCampaignPublicationCoordinatorPublishRunAggregates(t *testing.T) {
	files := newCampaignRuntimeFileService(t)
	store := NewStore(files)
	exporter := &recordingCampaignFeedExporter{}
	coordinator := NewCampaignPublicationCoordinator(store, files, NewMemoryCampaignPublicationStateStore(), exporter)
	controller := NewCampaignController(store, &stubCampaignExecutor{}, func() time.Time { return time.Unix(1_700_000_000, 0).UTC() }, func(prefix string) string { return prefix + "-1" }).WithPublication(coordinator)
	req := testCampaignInitRequest(t)
	catalog := req.Catalog
	truncated := &evalv1.EvaluationScenarioCatalog{
		SchemaVersion: catalog.GetSchemaVersion(),
		CatalogRef:    catalog.GetCatalogRef(),
		Personas:      catalog.GetPersonas(),
		Scenarios:     catalog.GetScenarios()[:3],
	}
	truncatedDigest, err := ComputeScenarioCatalogDigest(truncated)
	require.NoError(t, err)
	truncated.CatalogDigest = truncatedDigest
	req.Catalog = truncated
	run, err := controller.InitializeCampaign(context.Background(), req)
	require.NoError(t, err)
	_, err = controller.ScheduleRun(context.Background(), run.GetRunId())
	require.NoError(t, err)
	executeTestAssignments(t, controller, req, run.GetRunId(), 1)

	var aggregateKinds []string
	for _, record := range exporter.records {
		var payload struct {
			Kind string `json:"kind"`
		}
		require.NoError(t, json.Unmarshal([]byte(record.RecordBytes), &payload))
		if payload.Kind != "" {
			aggregateKinds = append(aggregateKinds, payload.Kind)
		}
	}
	assert.Contains(t, aggregateKinds, "evaluation_summary")
	assert.Contains(t, aggregateKinds, "catalog_snapshot")
	assert.Contains(t, aggregateKinds, "model_summary")
	assert.Contains(t, aggregateKinds, "methodology_snapshot")
}

func scoredInferenceCall(tokens uint32, durationNanos uint64) *evalv1.ModelInferenceRecord {
	return &evalv1.ModelInferenceRecord{
		InferenceRecordId:       "inference-1",
		Classification:          evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN,
		UsageAvailability:       evalv1.EvaluationUsageAvailability_EVALUATION_USAGE_AVAILABILITY_REPORTED,
		CompletionTokens:        tokens,
		GenerationDurationNanos: durationNanos,
	}
}

func terminalResultWithEvidence(assignmentID string, spanNanos *uint64, calls ...*evalv1.ModelInferenceRecord) *evalv1.EvaluationAssignmentResult {
	result := &evalv1.EvaluationAssignmentResult{
		AssignmentId:    assignmentID,
		LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
		DeterministicGrades: []*evalv1.DeterministicGrade{{
			Basis:  evalv1.GradeBasis_GRADE_BASIS_OBSERVATION,
			Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS,
		}},
		ModelInferences: calls,
	}
	if spanNanos != nil {
		span := *spanNanos
		result.ScoredInferenceSpanNanos = &span
	}
	return result
}

func TestCollectRunHeadlineMetricsPassRate(t *testing.T) {
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
		homogeneousAssignment("assign-2", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	assignments[0].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	assignments[1].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": terminalResultWithEvidence("assign-1", nil),
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	require.NotNil(t, state.Headline)
	passRate := state.Headline.PassRate
	require.NotNil(t, passRate.Value)
	assert.InDelta(t, 1.0, *passRate.Value, 0)
	assert.Equal(t, uint32(2), passRate.Eligible)
	assert.Equal(t, uint32(2), passRate.Observed)
	assert.Equal(t, uint32(0), passRate.Unavailable)
}

func TestCollectRunHeadlineMetricsPassRateUnavailableBeforeTerminal(t *testing.T) {
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	state, err := CollectRunAggregateState(assignments, map[string]*evalv1.EvaluationAssignmentResult{})
	require.NoError(t, err)
	passRate := state.Headline.PassRate
	assert.Nil(t, passRate.Value)
	assert.Equal(t, evalv1.PublicUnavailableReason_PUBLIC_UNAVAILABLE_REASON_SOURCE_UNAVAILABLE, passRate.UnavailableReason)
	assert.Equal(t, uint32(0), passRate.Eligible)
}

func TestCollectRunHeadlineMetricsLatencyMedian(t *testing.T) {
	tests := []struct {
		name      string
		spansMS   []uint64
		wantValue float64
	}{
		{name: "odd count picks center", spansMS: []uint64{300_000_000, 100_000_000, 200_000_000}, wantValue: 200},
		{name: "even count averages centers", spansMS: []uint64{100_000_000, 300_000_000}, wantValue: 200},
		{name: "observed zero contributes", spansMS: []uint64{0, 400_000_000}, wantValue: 200},
		{name: "single observed zero", spansMS: []uint64{0}, wantValue: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assignments := make([]*evalv1.EvaluationAssignment, 0, len(tt.spansMS))
			results := make(map[string]*evalv1.EvaluationAssignmentResult, len(tt.spansMS))
			for index, span := range tt.spansMS {
				id := fmt.Sprintf("assign-%d", index)
				assignment := homogeneousAssignment(id, "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY)
				assignment.LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
				assignments = append(assignments, assignment)
				results[id] = terminalResultWithEvidence(id, &span, scoredInferenceCall(10, 1_000_000))
			}
			state, err := CollectRunAggregateState(assignments, results)
			require.NoError(t, err)
			latency := state.Headline.LatencyP50MS
			require.NotNil(t, latency.Value)
			assert.InDelta(t, tt.wantValue, *latency.Value, 0)
			assert.Equal(t, uint32(len(tt.spansMS)), latency.Observed)
			assert.Equal(t, uint32(len(tt.spansMS)), latency.Eligible)
			assert.Equal(t, uint32(0), latency.Unavailable)
		})
	}
}

func TestCollectRunHeadlineMetricsLatencyPartialCoverage(t *testing.T) {
	span := uint64(150_000_000)
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
		homogeneousAssignment("assign-2", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	assignments[0].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	assignments[1].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": terminalResultWithEvidence("assign-1", &span, scoredInferenceCall(10, 1_000_000)),
		"assign-2": terminalResultWithEvidence("assign-2", nil, scoredInferenceCall(10, 1_000_000)),
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	latency := state.Headline.LatencyP50MS
	require.NotNil(t, latency.Value)
	assert.InDelta(t, 150.0, *latency.Value, 0)
	assert.Equal(t, uint32(1), latency.Observed)
	assert.Equal(t, uint32(2), latency.Eligible)
	assert.Equal(t, uint32(1), latency.Unavailable)
}

func TestCollectRunHeadlineMetricsLatencyUnavailableWithoutSpans(t *testing.T) {
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	assignments[0].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": terminalResultWithEvidence("assign-1", nil, scoredInferenceCall(10, 1_000_000)),
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	latency := state.Headline.LatencyP50MS
	assert.Nil(t, latency.Value)
	assert.Equal(t, evalv1.PublicUnavailableReason_PUBLIC_UNAVAILABLE_REASON_SOURCE_UNAVAILABLE, latency.UnavailableReason)
	assert.Equal(t, uint32(0), latency.Observed)
	assert.Equal(t, uint32(1), latency.Eligible)
	assert.Equal(t, uint32(1), latency.Unavailable)
}

func TestCollectRunHeadlineMetricsNoScoredCalls(t *testing.T) {
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	assignments[0].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": terminalResultWithEvidence("assign-1", nil),
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	assert.Nil(t, state.Headline.LatencyP50MS.Value)
	assert.Equal(t, evalv1.PublicUnavailableReason_PUBLIC_UNAVAILABLE_REASON_NO_SCORED_CALLS, state.Headline.LatencyP50MS.UnavailableReason)
	assert.Equal(t, uint32(0), state.Headline.LatencyP50MS.Eligible)
	assert.Nil(t, state.Headline.OutputThroughputP50.Value)
	assert.Equal(t, evalv1.PublicUnavailableReason_PUBLIC_UNAVAILABLE_REASON_NO_SCORED_CALLS, state.Headline.OutputThroughputP50.UnavailableReason)
}

func TestCollectRunHeadlineMetricsLatencyRejectsOutOfBoundSpan(t *testing.T) {
	span := (maxPublicDurationMS + 1) * 1_000_000
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	assignments[0].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": terminalResultWithEvidence("assign-1", &span, scoredInferenceCall(10, 1_000_000)),
	}
	_, err := CollectRunAggregateState(assignments, results)
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrEvidenceArtifactMalformed)
}

func TestCollectVariantRoleMetricsPerformance(t *testing.T) {
	span := uint64(200_000_000)
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
		homogeneousAssignment("assign-2", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT),
	}
	assignments[0].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	assignments[1].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": terminalResultWithEvidence("assign-1", &span, scoredInferenceCall(20, 1_000_000_000)),
		"assign-2": terminalResultWithEvidence("assign-2", nil, scoredInferenceCall(10, 1_000_000_000)),
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)

	primary := state.VariantRoles["qwen3-4b:primary"]
	require.NotNil(t, primary)
	require.NotNil(t, primary.LatencyP50MS.Value)
	assert.InDelta(t, 200.0, *primary.LatencyP50MS.Value, 0)
	require.NotNil(t, primary.OutputThroughputP50.Value)
	assert.InDelta(t, 20.0, *primary.OutputThroughputP50.Value, 0)

	assistant := state.VariantRoles["qwen3-4b:assistant"]
	require.NotNil(t, assistant)
	assert.Nil(t, assistant.LatencyP50MS.Value)
	assert.Equal(t, "source_unavailable", assistant.LatencyP50MS.UnavailableReason)
	require.NotNil(t, assistant.OutputThroughputP50.Value)
	assert.InDelta(t, 10.0, *assistant.OutputThroughputP50.Value, 0)
}

func TestCollectVariantRoleMetricsPairwiseAgreement(t *testing.T) {
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
		homogeneousAssignment("assign-2", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
		homogeneousAssignment("assign-3", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	assignments[0].ScenarioId = "scenario-a"
	assignments[0].Repetition = 1
	assignments[1].ScenarioId = "scenario-a"
	assignments[1].Repetition = 2
	assignments = append(assignments, homogeneousAssignment("assign-4", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY))
	assignments[2].ScenarioId = "scenario-b"
	assignments[2].Repetition = 1
	assignments[3].ScenarioId = "scenario-b"
	assignments[3].Repetition = 2
	for _, assignment := range assignments {
		assignment.LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	}
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": terminalResultWithEvidence("assign-1", nil),
		"assign-2": {
			AssignmentId:    "assign-2",
			LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
			DeterministicGrades: []*evalv1.DeterministicGrade{{
				Basis:  evalv1.GradeBasis_GRADE_BASIS_OBSERVATION,
				Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL,
			}},
		},
		"assign-3": terminalResultWithEvidence("assign-3", nil),
		"assign-4": terminalResultWithEvidence("assign-4", nil),
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)

	primary := state.VariantRoles["qwen3-4b:primary"]
	require.NotNil(t, primary)
	require.NotNil(t, primary.AgreementPairwise.Value)
	assert.InDelta(t, 0.5, *primary.AgreementPairwise.Value, 0)
}

func TestBuildRunAggregateViewRecordsModelPerformanceMetrics(t *testing.T) {
	span := uint64(300_000_000)
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
		homogeneousAssignment("assign-2", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	assignments[0].ScenarioId = "scenario-a"
	assignments[0].Repetition = 1
	assignments[1].ScenarioId = "scenario-a"
	assignments[1].Repetition = 2
	assignments[0].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	assignments[1].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": terminalResultWithEvidence("assign-1", &span, scoredInferenceCall(20, 1_000_000_000)),
		"assign-2": terminalResultWithEvidence("assign-2", &span, scoredInferenceCall(20, 1_000_000_000)),
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	run := &evalv1.EvaluationRun{
		RunId:     "run-1",
		StartedAt: timestamppb.New(time.Unix(1_700_000_000, 0).UTC()),
		CampaignBinding: &evalv1.ModelCampaignBinding{
			CampaignId: "eval-smoke-mini",
		},
	}
	records, err := BuildRunAggregateViewRecords(run, state, nil, time.Unix(1_700_000_050, 0).UTC(), "")
	require.NoError(t, err)

	var model modelSummaryRecord
	require.NoError(t, json.Unmarshal(records[2].Body, &model))
	require.NotNil(t, model.LatencyP50MS)
	require.NotNil(t, model.LatencyP50MS.Value)
	assert.InDelta(t, 300.0, *model.LatencyP50MS.Value, 0)
	require.NotNil(t, model.OutputThroughputP50)
	require.NotNil(t, model.OutputThroughputP50.Value)
	assert.InDelta(t, 20.0, *model.OutputThroughputP50.Value, 0)
	require.NotNil(t, model.AgreementPairwise)
	require.NotNil(t, model.AgreementPairwise.Value)
	assert.InDelta(t, 1.0, *model.AgreementPairwise.Value, 0)
}

func TestCollectRunHeadlineMetricsOutputThroughput(t *testing.T) {
	// Two scored calls totaling 40 tokens over 2s of generation: 20 tok/s.
	call := scoredInferenceCall(20, 1_000_000_000)
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
		homogeneousAssignment("assign-2", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	assignments[0].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	assignments[1].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	secondCall := scoredInferenceCall(30, 1_000_000_000)
	secondCall.InferenceRecordId = "inference-2"
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": terminalResultWithEvidence("assign-1", nil, call, scoredInferenceCall(20, 1_000_000_000)),
		"assign-2": terminalResultWithEvidence("assign-2", nil, secondCall),
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	throughput := state.Headline.OutputThroughputP50
	require.NotNil(t, throughput.Value)
	// assign-1: 40 tokens / 2s = 20 tok/s; assign-2: 30 tok/s. Median = 25.
	assert.InDelta(t, 25.0, *throughput.Value, 0)
	assert.Equal(t, uint32(2), throughput.Observed)
	assert.Equal(t, uint32(2), throughput.Eligible)
}

func TestCollectRunHeadlineMetricsOutputThroughputIncompleteContributors(t *testing.T) {
	tests := []struct {
		name  string
		calls []*evalv1.ModelInferenceRecord
	}{
		{
			name: "usage not reported",
			calls: []*evalv1.ModelInferenceRecord{{
				InferenceRecordId:       "inference-1",
				Classification:          evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN,
				UsageAvailability:       evalv1.EvaluationUsageAvailability_EVALUATION_USAGE_AVAILABILITY_UNAVAILABLE,
				CompletionTokens:        20,
				GenerationDurationNanos: 1_000_000_000,
			}},
		},
		{
			name: "zero generation duration",
			calls: []*evalv1.ModelInferenceRecord{{
				InferenceRecordId:       "inference-1",
				Classification:          evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN,
				UsageAvailability:       evalv1.EvaluationUsageAvailability_EVALUATION_USAGE_AVAILABILITY_REPORTED,
				CompletionTokens:        20,
				GenerationDurationNanos: 0,
			}},
		},
		{
			name: "one incomplete call disqualifies the assignment",
			calls: []*evalv1.ModelInferenceRecord{
				scoredInferenceCall(20, 1_000_000_000),
				{
					InferenceRecordId:       "inference-2",
					Classification:          evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN,
					UsageAvailability:       evalv1.EvaluationUsageAvailability_EVALUATION_USAGE_AVAILABILITY_UNAVAILABLE,
					CompletionTokens:        20,
					GenerationDurationNanos: 1_000_000_000,
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assignments := []*evalv1.EvaluationAssignment{
				homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
			}
			assignments[0].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
			results := map[string]*evalv1.EvaluationAssignmentResult{
				"assign-1": terminalResultWithEvidence("assign-1", nil, tt.calls...),
			}
			state, err := CollectRunAggregateState(assignments, results)
			require.NoError(t, err)
			throughput := state.Headline.OutputThroughputP50
			assert.Nil(t, throughput.Value)
			assert.Equal(t, evalv1.PublicUnavailableReason_PUBLIC_UNAVAILABLE_REASON_INCOMPLETE_CONTRIBUTOR_EVIDENCE, throughput.UnavailableReason)
			assert.Equal(t, uint32(0), throughput.Observed)
			assert.Equal(t, uint32(1), throughput.Eligible)
			assert.Equal(t, uint32(1), throughput.Unavailable)
		})
	}
}

func TestCollectRunHeadlineMetricsFailedAssignmentContributesMeasurements(t *testing.T) {
	span := uint64(500_000_000)
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	assignments[0].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	failed := terminalResultWithEvidence("assign-1", &span, scoredInferenceCall(15, 1_000_000_000))
	failed.DeterministicGrades[0].Status = evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL
	results := map[string]*evalv1.EvaluationAssignmentResult{"assign-1": failed}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	require.NotNil(t, state.Headline.LatencyP50MS.Value)
	assert.InDelta(t, 500.0, *state.Headline.LatencyP50MS.Value, 0)
	require.NotNil(t, state.Headline.OutputThroughputP50.Value)
	assert.InDelta(t, 15.0, *state.Headline.OutputThroughputP50.Value, 0)
}

func boundTestReport(runID string, status evalv1.EvaluationVerdictStatus) *evalv1.EvaluationVerificationReport {
	return &evalv1.EvaluationVerificationReport{
		SchemaVersion:            "2.0.0",
		ReportId:                 runID,
		RunId:                    runID,
		Status:                   status,
		ReportDigestRef:          &compliancev1.ComplianceEvidenceReference{Sha256: strings.Repeat("a", 64)},
		VerifiedAt:               timestamppb.New(time.Unix(1_700_000_200, 0).UTC()),
		VerifierReleaseVersion:   "v2.1.10",
		VerifierContractVersion:  "2.0.0",
		VerifiedPopulationDigest: strings.Repeat("b", 64),
		ExpectedAssignmentCount:  1,
		VerifiedAssignmentCount:  1,
	}
}

func TestBuildRunAggregateViewRecordsVerifierStates(t *testing.T) {
	span := uint64(200_000_000)
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	assignments[0].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": terminalResultWithEvidence("assign-1", &span, scoredInferenceCall(10, 1_000_000_000)),
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	run := &evalv1.EvaluationRun{
		RunId:           "run-1",
		StartedAt:       timestamppb.New(time.Unix(1_700_000_000, 0).UTC()),
		CampaignBinding: &evalv1.ModelCampaignBinding{CampaignId: "eval-smoke-mini"},
	}
	decodeSummary := func(t *testing.T, records []CampaignViewRecord) *evaluationSummaryRecord {
		t.Helper()
		for _, record := range records {
			var payload evaluationSummaryRecord
			require.NoError(t, json.Unmarshal(record.Body, &payload))
			if payload.Kind == "evaluation_summary" {
				return &payload
			}
		}
		return nil
	}

	t.Run("unbound run reports not_run", func(t *testing.T) {
		records, err := BuildRunAggregateViewRecords(run, state, nil, time.Unix(1_700_000_050, 0).UTC(), "")
		require.NoError(t, err)
		summary := decodeSummary(t, records)
		assert.Equal(t, "not_run", summary.VerifierState)
		assert.Equal(t, "completed", summary.RunStatus)
		assert.Nil(t, summary.VerificationMetadata)
	})

	t.Run("bound pass reports verified state and metadata", func(t *testing.T) {
		report := boundTestReport(run.GetRunId(), evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS)
		records, err := BuildRunAggregateViewRecords(run, state, report, time.Unix(1_700_000_050, 0).UTC(), "")
		require.NoError(t, err)
		summary := decodeSummary(t, records)
		assert.Equal(t, "passed", summary.VerifierState)
		assert.Equal(t, "verified", summary.RunStatus)
		assert.Equal(t, "exploratory_verified", summary.QualityState)
		require.NotNil(t, summary.VerificationMetadata)
		assert.Equal(t, "bound", summary.VerificationMetadata.Provenance)
		assert.Equal(t, "passed", summary.VerificationMetadata.VerifierState)
		assert.Equal(t, "v2.1.10", summary.VerificationMetadata.VerifierReleaseVersion)
		assert.Equal(t, "2.0.0", summary.VerificationMetadata.VerifierContractVersion)
		assert.Equal(t, strings.Repeat("a", 64), summary.VerificationMetadata.ReportDigest)
		assert.Equal(t, strings.Repeat("b", 64), summary.VerificationMetadata.PopulationDigest)
		assert.Equal(t, "2023-11-14T22:16:40Z", summary.VerificationMetadata.VerifiedAt)
	})

	t.Run("bound failure reports failed state", func(t *testing.T) {
		report := boundTestReport(run.GetRunId(), evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL)
		report.FailureReasons = []string{"assignment assign-1: missing window"}
		records, err := BuildRunAggregateViewRecords(run, state, report, time.Unix(1_700_000_050, 0).UTC(), "")
		require.NoError(t, err)
		summary := decodeSummary(t, records)
		assert.Equal(t, "failed", summary.VerifierState)
		assert.Equal(t, "verify_failed", summary.RunStatus)
		assert.Equal(t, "assignment assign-1: missing window", summary.VerifierFailureSummary)
		require.NotNil(t, summary.VerificationMetadata)
		assert.Equal(t, "failed", summary.VerificationMetadata.VerifierState)
	})

	t.Run("malformed bound report fails closed", func(t *testing.T) {
		report := boundTestReport(run.GetRunId(), evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS)
		report.VerifiedAt = nil
		_, err := BuildRunAggregateViewRecords(run, state, report, time.Unix(1_700_000_050, 0).UTC(), "")
		require.Error(t, err)
		assert.ErrorIs(t, err, constants.ErrEvidenceArtifactMalformed)
	})
}

func TestBuildRunAggregateViewRecordsHeadlineMetricsShape(t *testing.T) {
	span := uint64(200_000_000)
	assignments := []*evalv1.EvaluationAssignment{
		homogeneousAssignment("assign-1", "qwen3-4b", evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY),
	}
	assignments[0].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"assign-1": terminalResultWithEvidence("assign-1", &span, scoredInferenceCall(10, 1_000_000_000)),
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	run := &evalv1.EvaluationRun{
		RunId:           "run-1",
		StartedAt:       timestamppb.New(time.Unix(1_700_000_000, 0).UTC()),
		CampaignBinding: &evalv1.ModelCampaignBinding{CampaignId: "eval-smoke-mini"},
	}
	records, err := BuildRunAggregateViewRecords(run, state, nil, time.Unix(1_700_000_050, 0).UTC(), "")
	require.NoError(t, err)
	var summary evaluationSummaryRecord
	require.NoError(t, json.Unmarshal(records[0].Body, &summary))

	passRate := summary.HeadlineMetrics.PassRate
	assert.Equal(t, "ratio", passRate.Unit)
	require.NotNil(t, passRate.Value)
	assert.InDelta(t, 1.0, *passRate.Value, 0)
	assert.Equal(t, uint32(1), passRate.ObservedCount)
	assert.Equal(t, uint32(1), passRate.EligibleCount)
	assert.Equal(t, uint32(0), passRate.UnavailableCount)

	latency := summary.HeadlineMetrics.LatencyP50MS
	assert.Equal(t, "milliseconds", latency.Unit)
	require.NotNil(t, latency.Value)
	assert.InDelta(t, 200.0, *latency.Value, 0)
	assert.Equal(t, uint32(1), latency.ObservedCount)
	assert.Equal(t, uint32(1), latency.EligibleCount)

	throughput := summary.HeadlineMetrics.OutputThroughputP50
	assert.Equal(t, "tokens_per_second", throughput.Unit)
	require.NotNil(t, throughput.Value)
	assert.InDelta(t, 10.0, *throughput.Value, 0)
	assert.Equal(t, uint32(1), throughput.ObservedCount)
	assert.Equal(t, uint32(1), throughput.EligibleCount)
}

func homogeneousAssignment(assignmentID, variantID string, role evalv1.ModelCampaignRole) *evalv1.EvaluationAssignment {
	return &evalv1.EvaluationAssignment{
		AssignmentId: assignmentID,
		RunId:        "run-1",
		ScenarioId:   "instruction-exact-format",
		Lane:         evalv1.EvaluationLane_EVALUATION_LANE_MODEL_ROLE,
		Target: &evalv1.EvaluationAssignment_Homogeneous{
			Homogeneous: &evalv1.HomogeneousAssignmentTarget{
				CandidateVariant: &evalv1.ModelVariant{VariantId: variantID},
				DesignatedRole:   role,
			},
		},
		QueuedAt: timestamppb.New(time.Unix(1_700_000_000, 0).UTC()),
	}
}

func TestBuildPlannedModelRoleInvocationSignals_EmitsHeterogeneousRoles(t *testing.T) {
	stack := mustHeterogeneousStack(t)
	assignment := &evalv1.EvaluationAssignment{
		AssignmentId: "assignment-hetero",
		RunId:        "run-hetero",
		ScenarioId:   "scenario-1",
		Target: &evalv1.EvaluationAssignment_Heterogeneous{
			Heterogeneous: &evalv1.HeterogeneousAssignmentTarget{Stack: stack, DesignatedRole: evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY},
		},
	}
	signals := buildPlannedModelRoleInvocationSignals(assignment, "2026-09-25T00:00:00Z", 1, 5)
	require.Len(t, signals, 3)
	roles := make([]string, 0, len(signals))
	for _, signal := range signals {
		assert.NotEmpty(t, signal.VariantID)
		roles = append(roles, string(signal.Role))
	}
	assert.ElementsMatch(t, []string{"primary", "assistant", "lite"}, roles)
}

func TestBuildRunVerificationApplicability_BindsHeterogeneousStackPopulation(t *testing.T) {
	stack := mustHeterogeneousStack(t)
	assignment := &evalv1.EvaluationAssignment{
		AssignmentId:          "assignment-hetero",
		DeterministicIdentity: "assignment-hetero",
		RunId:                 "run-hetero",
		ScenarioId:            "scenario-1",
		LifecycleStatus:       evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
		Target: &evalv1.EvaluationAssignment_Heterogeneous{
			Heterogeneous: &evalv1.HeterogeneousAssignmentTarget{Stack: stack, DesignatedRole: evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY},
		},
	}
	result := &evalv1.EvaluationAssignmentResult{
		AssignmentId:    assignment.GetAssignmentId(),
		ResultDigest:    "result-digest",
		LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
	}
	run := &evalv1.EvaluationRun{
		RunId: "run-hetero",
		Lane:  evalv1.EvaluationLane_EVALUATION_LANE_SYSTEM,
		CampaignBinding: &evalv1.ModelCampaignBinding{
			CampaignId: "eval-formations-smoke",
		},
	}
	spec := &evalv1.EvaluationCampaignSpec{CampaignId: "eval-formations-smoke"}
	catalog := &evalv1.EvaluationScenarioCatalog{CatalogDigest: "catalog-digest"}
	report := &evalv1.EvaluationVerificationReport{
		RunId:  run.GetRunId(),
		Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS,
	}

	applicability, err := BuildRunVerificationApplicability(
		run,
		spec,
		catalog,
		[]*evalv1.EvaluationAssignment{assignment},
		map[string]*evalv1.EvaluationAssignmentResult{assignment.GetAssignmentId(): result},
		1,
		report,
	)
	require.NoError(t, err)
	require.Len(t, applicability.Population.GetEntries(), 1)
	entry := applicability.Population.GetEntries()[0]
	assert.Equal(t, stack.GetStackId(), entry.GetStackId())
	assert.Empty(t, entry.GetVariantId())
	require.Len(t, applicability.EligibleModelBuckets, 3)
}

func TestDisplayNameForModel_IsTheServedTag(t *testing.T) {
	cases := []struct {
		name, servedTag, variantID, want string
	}{
		{name: "hosted version dot", servedTag: "gemini-3.6-flash", variantID: "gemini-3-6-flash", want: "gemini-3.6-flash"},
		{name: "local size tag", servedTag: "qwen3:4b", variantID: "qwen3-4b", want: "qwen3:4b"},
		{name: "no served tag", servedTag: "", variantID: "smollm2-135m", want: "smollm2-135m"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, displayNameForModel(tc.servedTag, tc.variantID))
		})
	}
}

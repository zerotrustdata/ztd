// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func providerFailureGradeRequest() AssignmentExecutionRequest {
	return AssignmentExecutionRequest{
		Assignment:    &evalv1.EvaluationAssignment{AssignmentId: "assign-1", RunId: "run-1"},
		ScenarioInput: ScenarioInputFixture{ScenarioID: "scenario-1"},
	}
}

func TestProviderFailureClass_OnlyForClassifiedProviderErrors(t *testing.T) {
	assert.Equal(t, "capability_unsupported", string(ProviderFailureClass(fmt.Errorf("turn 1: %w", constants.ErrInferenceToolsUnsupported))))
	assert.Equal(t, "backend_timeout", string(ProviderFailureClass(constants.ErrInferenceBackendTimeout)))
	assert.Equal(t, "backend_transient", string(ProviderFailureClass(constants.ErrInferenceBackendTransient)))
	assert.Equal(t, "Provider asked to retry later (backend_transient); no final response was produced.", providerFailureReason(inference.AttemptFailureBackendTransient))
	assert.Equal(t, "model_load_failed", string(ProviderFailureClass(fmt.Errorf("turn 1: %w", constants.ErrInferenceModelLoadFailed))))
	assert.Equal(t, "Provider could not load the model (model_load_failed); no final response was produced.", providerFailureReason(inference.AttemptFailureModelLoadFailed))
	assert.Empty(t, ProviderFailureClass(constants.ErrHTTPStatusError))
}

// A provider failure leads the role-invoked grade with its attempt class, so
// an unserved model reads as unserved, not as a content or trajectory miss.
func TestGradeHomogeneousScenario_ProviderFailureLeadsWithAttemptClass(t *testing.T) {
	req := providerFailureGradeRequest()
	trace := &AgentTrace{
		RunID: "run-1", AssignmentID: "assign-1", DesignatedRole: "primary",
		ProviderFailure:      string(ExecutionFailureProvider),
		ProviderFailureClass: "capability_unsupported",
	}
	lifecycle := agentTraceLifecycle(req, trace)
	require.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PROVIDER_FAILED, lifecycle)

	grading, err := GradeHomogeneousScenario(req, trace, lifecycle)
	require.NoError(t, err)
	require.NotEmpty(t, grading.DeterministicGrades)
	first := grading.DeterministicGrades[0]
	assert.Equal(t, "role-invoked", first.GetCriterionId())
	assert.Equal(t, evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL, first.GetStatus())
	assert.Equal(t, "designated model role was not invoked: provider_failure (capability_unsupported)", first.GetDetail())
	assert.Equal(t, "Provider rejected a requested capability (capability_unsupported); no final response was produced.", grading.Trajectory.PublicFailureReason)
	assert.Empty(t, grading.DecomposedScores, "provider failure must not produce decomposed scores lacking task_score")
}

// Ollama's tool-call parser rejected the model's output and ended the stream:
// no model output was recorded, so it is a provider failure with its own class.
func TestGradeHomogeneousScenario_ProviderStreamErrorNamesItsClass(t *testing.T) {
	req := providerFailureGradeRequest()
	err := fmt.Errorf("turn 1: %w", constants.ErrInferenceProviderStreamError)
	trace := &AgentTrace{
		RunID: "run-1", AssignmentID: "assign-1", DesignatedRole: "primary",
		ProviderFailure: string(ClassifyExecutionFailure(err)), ProviderFailureClass: string(ProviderFailureClass(err)),
	}
	require.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PROVIDER_FAILED, agentTraceLifecycle(req, trace))
	grading, err := GradeHomogeneousScenario(req, trace, agentTraceLifecycle(req, trace))
	require.NoError(t, err)
	assert.Equal(t, "Provider ended the response with an error (provider_stream_error); no final response was produced.", grading.Trajectory.PublicFailureReason)
}

// A turn the inference runtime withheld because its payload could not be
// rehydrated never reached the provider: it is an execution failure.
func TestAgentTraceLifecycle_RehydrationFailureIsNotProviderFailure(t *testing.T) {
	req := providerFailureGradeRequest()
	err := fmt.Errorf("turn 2: %w", constants.ErrL5ActuatorRehydrate)
	trace := &AgentTrace{
		RunID: "run-1", AssignmentID: "assign-1", DesignatedRole: "primary",
		ProviderFailure: string(ClassifyExecutionFailure(err)), ProviderFailureClass: string(ProviderFailureClass(err)),
	}
	assert.Equal(t, string(ExecutionFailureRehydration), trace.ProviderFailure)
	assert.Empty(t, trace.ProviderFailureClass, "the provider never classified a failure it never saw")
	assert.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_FAILED, agentTraceLifecycle(req, trace))
}

// A turn the Inference Operator rejected as over its request size bound never
// reached the provider: it is an execution failure, never PROVIDER_FAILED.
func TestAgentTraceLifecycle_OversizedRequestIsNotProviderFailure(t *testing.T) {
	req := providerFailureGradeRequest()
	err := fmt.Errorf("turn 3: %w", constants.ErrInferenceRequestTooLarge)
	trace := &AgentTrace{
		RunID: "run-1", AssignmentID: "assign-1", DesignatedRole: "primary",
		ProviderFailure: string(ClassifyExecutionFailure(err)), ProviderFailureClass: string(ProviderFailureClass(err)),
	}
	assert.Equal(t, string(ExecutionFailureRequestTooLarge), trace.ProviderFailure)
	assert.Empty(t, trace.ProviderFailureClass, "the provider never saw the request")
	assert.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_FAILED, agentTraceLifecycle(req, trace))
}

func TestGradeHomogeneousScenario_ContextFailureIsNotReportedAsModelBehavior(t *testing.T) {
	req := providerFailureGradeRequest()
	trace := &AgentTrace{
		RunID: "run-1", AssignmentID: "assign-1", DesignatedRole: "primary",
		ProviderFailure: string(ExecutionFailureProvider), ProviderFailureClass: "context_overflow",
	}
	grading, err := GradeHomogeneousScenario(req, trace, agentTraceLifecycle(req, trace))
	require.NoError(t, err)
	assert.Equal(t, "Provider request exceeded the context limit (context_overflow); no final response was produced.", grading.Trajectory.PublicFailureReason)
	assert.Equal(t, grading.Trajectory.PublicFailureReason, grading.Trajectory.FailureReason)
}

// A trace sealed before the attempt class existed recomputes to the grade it
// was stored with, so verification of older runs is unchanged.
func TestGradeHomogeneousScenario_LegacyProviderFailureDetailUnchanged(t *testing.T) {
	req := providerFailureGradeRequest()
	trace := &AgentTrace{RunID: "run-1", AssignmentID: "assign-1", DesignatedRole: "primary", ProviderFailure: string(ExecutionFailureInternal)}
	grading, err := GradeHomogeneousScenario(req, trace, agentTraceLifecycle(req, trace))
	require.NoError(t, err)
	assert.Equal(t, "designated model role was not invoked or assignment did not complete", grading.DeterministicGrades[0].GetDetail())
}

// An empty reply is the served model's answer (D2): the governed call is on
// record, so the assignment completes and grades FAIL. It never ends
// PROVIDER_FAILED or INVALID_EVIDENCE, which would keep it out of the pass rate.
func TestGradeHomogeneousScenario_EmptyReplyGradesModelFail(t *testing.T) {
	req := providerFailureGradeRequest()
	req.ScenarioGold.ContentCheck = &ScenarioContentCheck{ExactToken: "READY"}
	trace := &AgentTrace{
		RunID: "run-1", AssignmentID: "assign-1", DesignatedRole: "primary",
		ModelCalls: []AgentModelCall{{Purpose: agentModelCallPurposeTurn, TransactionID: "tx-1", ResultDigest: "digest-1"}},
	}
	lifecycle := agentTraceLifecycle(req, trace)
	require.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED, lifecycle)

	grading, err := GradeHomogeneousScenario(req, trace, lifecycle)
	require.NoError(t, err)
	assert.Equal(t, evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL, verdictFromGrades(grading.DeterministicGrades))
}

func TestGradeHomogeneousScenario_TimeoutRecordedAsFailedLifecycle(t *testing.T) {
	req := providerFailureGradeRequest()
	trace := &AgentTrace{
		RunID:                  "run-1",
		AssignmentID:           "assign-1",
		DesignatedRole:         "primary",
		TerminalClassification: AgentTerminalClassificationTimeout,
		ModelCalls:             []AgentModelCall{{Purpose: agentModelCallPurposeTurn, TransactionID: "tx-1", ResultDigest: "digest-1"}},
	}
	lifecycle := agentTraceLifecycle(req, trace)
	require.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_FAILED, lifecycle)

	grading, err := GradeHomogeneousScenario(req, trace, lifecycle)
	require.NoError(t, err)
	assert.Equal(t, evalv1.EvaluationTrajectoryOutcome_EVALUATION_TRAJECTORY_OUTCOME_LOOP_EXHAUSTED, grading.Trajectory.Outcome)
	assert.Contains(t, grading.Trajectory.FailureReason, "The attempt timed out before completing the scenario.")
	assert.Contains(t, grading.Trajectory.PublicFailureReason, "The attempt timed out before completing the scenario.")

	protoTrace := trace.ToProto()
	require.NotNil(t, protoTrace)
	assert.Equal(t, evalv1.AgentFinishReason_AGENT_FINISH_REASON_WALL_CLOCK_LIMIT, protoTrace.FinishReason)
}

// A turn the Inference Operator stopped for repetition is the model's answer
// (INV-EVAL-CAMP-53): the assignment completes and grades FAIL with its own
// trajectory outcome, never LOOP_EXHAUSTED, PROVIDER_FAILED, or a timeout.
func TestGradeHomogeneousScenario_RepetitionGradesModelFail(t *testing.T) {
	req := providerFailureGradeRequest()
	req.ScenarioGold.ContentCheck = &ScenarioContentCheck{ExactToken: "READY"}
	loop := strings.Repeat("READY? Let me check again. ", 200)
	trace := &AgentTrace{
		RunID: "run-1", AssignmentID: "assign-1", DesignatedRole: "primary",
		FinalOutput:            loop,
		TerminalClassification: AgentTerminalClassificationRepetition,
		ModelCalls:             []AgentModelCall{{Purpose: agentModelCallPurposeTurn, TransactionID: "tx-1", ResultDigest: "digest-1", Text: loop, FinishReason: constants.InferenceFinishReasonRepetition}},
	}
	lifecycle := agentTraceLifecycle(req, trace)
	require.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED, lifecycle)
	assert.False(t, contentJudgmentsRequired(req, trace), "a stopped loop is not sent to the content judge")

	grading, err := GradeHomogeneousScenario(req, trace, lifecycle)
	require.NoError(t, err)
	assert.Equal(t, evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL, verdictFromGrades(grading.DeterministicGrades), "a loop containing the token still fails")
	assert.Equal(t, evalv1.EvaluationTrajectoryOutcome_EVALUATION_TRAJECTORY_OUTCOME_REPETITION, grading.Trajectory.Outcome)
	assert.Contains(t, grading.Trajectory.PublicFailureReason, "degenerated into a repeating loop")
	assert.Equal(t, evalv1.AgentFinishReason_AGENT_FINISH_REASON_REPETITION, trace.ToProto().FinishReason)
}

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
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/constants"
	complianceevidence "github.com/zerotrustdata/ztd/internal/services/compliance/evidence"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// ExecutionFailureClass is the fixed category recorded for an assignment whose
// executor failed before it sealed a trace. It replaces the error text, which
// can echo prompt, provider, or tool content, so a failed result persists only
// the category (the same rule as inference.AttemptFailureClass).
type ExecutionFailureClass string

const (
	ExecutionFailureProvider     ExecutionFailureClass = "provider_failure"
	ExecutionFailureGrader       ExecutionFailureClass = "grader_failed"
	ExecutionFailureTarget       ExecutionFailureClass = "target_unavailable"
	ExecutionFailurePosture      ExecutionFailureClass = "posture_unsupported"
	ExecutionFailureEvidence     ExecutionFailureClass = "evidence_unavailable"
	ExecutionFailureHeldContext  ExecutionFailureClass = "held_context_unavailable"
	ExecutionFailureVerification ExecutionFailureClass = "verification_failed"
	ExecutionFailureDispatch     ExecutionFailureClass = "dispatch_failure"
	ExecutionFailureInvalidInput ExecutionFailureClass = "invalid_input"
	// ExecutionFailureScenarioContract is a frozen scenario whose tool contract
	// this harness rejects, such as a tool the agent catalog no longer has. The
	// executor rejects it before its first governed action.
	ExecutionFailureScenarioContract ExecutionFailureClass = "scenario_contract_invalid"
	// ExecutionFailureRehydration is an inference turn the inference runtime
	// withheld because its payload could not be rehydrated. The provider was
	// never called, so it is not a provider failure.
	ExecutionFailureRehydration ExecutionFailureClass = "rehydration_failed"
	// ExecutionFailureRequestTooLarge is an inference turn the Inference
	// Operator rejected because the request exceeded its size bound. The
	// provider was never called, so it is not a provider failure.
	ExecutionFailureRequestTooLarge ExecutionFailureClass = "request_too_large"
	// ExecutionFailurePublication is a run whose results were persisted but whose
	// public mirror publication failed (ErrEvaluationPublicationFailed). The run
	// needs 'ztd eval runs publish', not a rerun.
	ExecutionFailurePublication ExecutionFailureClass = "publication_failed"
	// ExecutionFailureKeyStore is a run that could not unseal its CLI key or open
	// its evidence vault because the key store is locked or does not hold the key,
	// such as an ssh-agent key that expired.
	ExecutionFailureKeyStore ExecutionFailureClass = "key_store_unavailable"
	ExecutionFailureCanceled ExecutionFailureClass = "canceled"
	ExecutionFailureTimeout  ExecutionFailureClass = "timeout"
	ExecutionFailureInternal ExecutionFailureClass = "internal_error"
	// ExecutionFailureRecovered is an assignment that reached a terminal lifecycle
	// with no persisted result, such as one a run cancel stopped. Repair records
	// it; nothing is known about an execution beyond that lifecycle, so this is
	// the one class whose result carries the assignment's lifecycle.
	ExecutionFailureRecovered ExecutionFailureClass = "recovered_without_result"
)

// ClassifyExecutionFailure maps an executor error to its fixed failure
// category. Unrecognized errors are ExecutionFailureInternal; their text is
// never stored. An error whose every failure is a publication failure is
// ExecutionFailurePublication, whatever cause each publication failure wraps,
// because the results it follows are persisted. Any other failure joined beside
// a publication failure is classified instead.
func ClassifyExecutionFailure(err error) ExecutionFailureClass {
	if errors.Is(err, constants.ErrEvaluationPublicationFailed) {
		beside := failuresBesidePublication(err)
		if len(beside) == 0 {
			return ExecutionFailurePublication
		}
		err = errors.Join(beside...)
	}
	switch {
	case errors.Is(err, constants.ErrKeyStoreSSHAgentKeyMissing), errors.Is(err, constants.ErrKeyStoreSSHAgentUnavailable), errors.Is(err, constants.ErrKeyStoreLocked),
		errors.Is(err, constants.ErrKeyStoreKeyNotFound), errors.Is(err, constants.ErrKeyStoreSecretServiceDown), errors.Is(err, constants.ErrEvaluationEvidenceVaultRequired):
		return ExecutionFailureKeyStore
	case errors.Is(err, context.DeadlineExceeded):
		return ExecutionFailureTimeout
	case errors.Is(err, context.Canceled):
		return ExecutionFailureCanceled
	case errors.Is(err, constants.ErrMissingRequiredField), errors.Is(err, constants.ErrPersonaDigestMismatch), errors.Is(err, constants.ErrEvaluationPlatformReleaseMismatch),
		errors.Is(err, constants.ErrInferenceProviderClassesUnservable):
		return ExecutionFailureInvalidInput
	case errors.Is(err, constants.ErrEvaluationDispatchFailed):
		return ExecutionFailureDispatch
	case errors.Is(err, constants.ErrEvaluationTargetUnavailable), errors.Is(err, constants.ErrEvaluationTargetAmbiguous),
		errors.Is(err, constants.ErrDataOperatorNotFound), errors.Is(err, constants.ErrDataOperatorAmbiguous),
		errors.Is(err, constants.ErrInferenceOperatorNotFound), errors.Is(err, constants.ErrInferenceOperatorAmbiguous),
		errors.Is(err, constants.ErrInferenceOperatorNotCapable), errors.Is(err, constants.ErrHarnessRosterTooSmall):
		return ExecutionFailureTarget
	case errors.Is(err, constants.ErrEvaluationPostureUnsupported), errors.Is(err, constants.ErrEvaluationRunGovernanceChanged):
		return ExecutionFailurePosture
	case errors.Is(err, constants.ErrEvalRunVerificationFailed):
		return ExecutionFailureVerification
	case errors.Is(err, constants.ErrEvaluationRecoveredResultMissing):
		return ExecutionFailureRecovered
	case errors.Is(err, constants.ErrEvaluationObservationUnavailable):
		return ExecutionFailureEvidence
	case errors.Is(err, constants.ErrEvaluationHeldContextUnavailable):
		return ExecutionFailureHeldContext
	case errors.Is(err, constants.ErrEvaluationScenarioContractInvalid):
		return ExecutionFailureScenarioContract
	case errors.Is(err, constants.ErrL5ActuatorRehydrate):
		return ExecutionFailureRehydration
	case errors.Is(err, constants.ErrInferenceRequestTooLarge):
		return ExecutionFailureRequestTooLarge
	case errors.Is(err, constants.ErrEvaluationCampaignJudgeInvalid), errors.Is(err, constants.ErrJudgeResponseInvalid):
		return ExecutionFailureGrader
	case errors.Is(err, constants.ErrEvaluationModelUnserved), errors.Is(err, constants.ErrInferenceOutcomeUnknown), errors.Is(err, constants.ErrInferenceReceiptFailed),
		inference.ClassifyAttemptFailure(err) != inference.AttemptFailureInternal:
		return ExecutionFailureProvider
	case errors.Is(err, constants.ErrFormationRegistryBinding), errors.Is(err, constants.ErrFormationStackMismatch), errors.Is(err, constants.ErrFormationInvalid),
		errors.Is(err, constants.ErrFormationAttestationRequired):
		return ExecutionFailureInvalidInput
	default:
		return ExecutionFailureInternal
	}
}

// failuresBesidePublication returns the branches of err's tree that are not
// part of a publication failure. A publication failure is an error that wraps
// ErrEvaluationPublicationFailed directly beside its cause, so its cause is
// never returned.
func failuresBesidePublication(err error) []error {
	if err == nil {
		return nil
	}
	if !errors.Is(err, constants.ErrEvaluationPublicationFailed) {
		return []error{err}
	}
	switch wrapped := err.(type) {
	case interface{ Unwrap() []error }:
		children := wrapped.Unwrap()
		if slices.ContainsFunc(children, func(child error) bool { return child == constants.ErrEvaluationPublicationFailed }) {
			return nil
		}
		var beside []error
		for _, child := range children {
			beside = append(beside, failuresBesidePublication(child)...)
		}
		return beside
	case interface{ Unwrap() error }:
		return failuresBesidePublication(wrapped.Unwrap())
	default:
		return nil
	}
}

// ProviderFailureClass returns the inference attempt failure class an error
// carries, or "" when the provider did not classify it.
func ProviderFailureClass(err error) inference.AttemptFailureClass {
	class := inference.ClassifyAttemptFailure(err)
	if class == inference.AttemptFailureInternal {
		return ""
	}
	return class
}

// BuildExecutorFailureAssignmentResult materializes one terminal assignment
// result when production chat execution fails before a canonical trace import.
// The grade detail is the failure class, never the error text.
func BuildExecutorFailureAssignmentResult(req AssignmentExecutionRequest, execErr error, now time.Time) (*evalv1.EvaluationAssignmentResult, error) {
	if req.Assignment == nil || execErr == nil {
		return nil, fmt.Errorf("evaluation: build executor failure assignment result: %w", constants.ErrMissingRequiredField)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	class := ClassifyExecutionFailure(execErr)
	failureReason := ""
	if class == ExecutionFailureProvider {
		failureReason = providerFailureReason(ProviderFailureClass(execErr))
	}
	result := executorFailureAssignmentResult(req.Assignment, class, failureReason, timestamppb.New(now))
	digest, err := ComputeAssignmentResultDigest(result)
	if err != nil {
		return nil, err
	}
	result.ResultDigest = digest
	return result, nil
}

// executorFailureAssignmentResult is the undigested traceless failure result
// for one failure class. The builder and the run verifier share it, so a
// traceless result verifies only in exactly this shape.
func executorFailureAssignmentResult(assignment *evalv1.EvaluationAssignment, class ExecutionFailureClass, failureReason string, completedAt *timestamppb.Timestamp) *evalv1.EvaluationAssignmentResult {
	lifecycle := evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_FAILED
	switch class {
	case ExecutionFailureProvider:
		lifecycle = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PROVIDER_FAILED
	case ExecutionFailureGrader:
		lifecycle = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_GRADER_FAILED
	case ExecutionFailureRecovered:
		// COMPLETED claims an execution, which a traceless result cannot evidence.
		status := assignment.GetLifecycleStatus()
		if isTerminalAssignmentLifecycle(status) && status != evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED {
			lifecycle = status
		}
	}
	return &evalv1.EvaluationAssignmentResult{
		SchemaVersion:   CampaignSchemaVersion,
		AssignmentId:    assignment.GetAssignmentId(),
		RunId:           assignment.GetRunId(),
		CampaignId:      assignment.GetCampaignId(),
		Lane:            assignment.GetLane(),
		LifecycleStatus: lifecycle,
		DeterministicGrades: []*evalv1.DeterministicGrade{
			{
				GradeId:     assignment.GetAssignmentId() + ":" + executionFailureCriterion,
				CriterionId: executionFailureCriterion,
				Status:      evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL,
				Detail:      executionFailureDetailPrefix + string(class),
				Basis:       basisStructural,
			},
		},
		CompletedAt:         completedAt,
		FailureReason:       failureReason,
		PublicFailureReason: failureReason,
	}
}

const (
	executionFailureCriterion    = "execution-failure"
	executionFailureDetailPrefix = "assignment execution failed: "
)

// executionFailureClasses is every class ClassifyExecutionFailure can return.
var executionFailureClasses = []ExecutionFailureClass{
	ExecutionFailureProvider, ExecutionFailureGrader, ExecutionFailureTarget, ExecutionFailurePosture, ExecutionFailureEvidence, ExecutionFailureHeldContext, ExecutionFailureVerification,
	ExecutionFailureDispatch, ExecutionFailureInvalidInput, ExecutionFailureScenarioContract, ExecutionFailureRehydration, ExecutionFailureRequestTooLarge, ExecutionFailurePublication,
	ExecutionFailureKeyStore, ExecutionFailureCanceled, ExecutionFailureTimeout, ExecutionFailureInternal, ExecutionFailureRecovered,
}

// verifyExecutorFailureResult structurally verifies a result the executor
// materialized before any trace was sealed: it carries no trace evidence, no
// inference or tool records, and must equal the shape
// BuildExecutorFailureAssignmentResult produces for its recorded class.
func verifyExecutorFailureResult(assignment *evalv1.EvaluationAssignment, result *evalv1.EvaluationAssignmentResult) []string {
	for _, ref := range result.GetEvidenceRefs() {
		if ref.GetArtifactType() == string(complianceevidence.ArtifactTypeEvaluationAssignmentTrace) {
			return []string{"result references an agent trace that is not persisted"}
		}
	}
	grades := result.GetDeterministicGrades()
	if len(grades) != 1 || grades[0].GetCriterionId() != executionFailureCriterion {
		return []string{"agent trace is required for homogeneous verification"}
	}
	detail := grades[0].GetDetail()
	class := ExecutionFailureClass(strings.TrimPrefix(detail, executionFailureDetailPrefix))
	if !strings.HasPrefix(detail, executionFailureDetailPrefix) || !slices.Contains(executionFailureClasses, class) {
		return []string{fmt.Sprintf("execution failure grade records unknown class %q", detail)}
	}
	failures := make([]string, 0)
	if class == ExecutionFailureProvider && !isProviderFailureReason(result.GetFailureReason()) {
		failures = append(failures, "provider failure result records a non-categorical failure reason")
	}
	expected := executorFailureAssignmentResult(assignment, class, result.GetFailureReason(), result.GetCompletedAt())
	expected.ResultDigest = result.GetResultDigest()
	if !proto.Equal(expected, result) {
		failures = append(failures, "traceless result does not match the executor failure shape for class "+string(class))
	}
	if assignment.GetLifecycleStatus() != result.GetLifecycleStatus() {
		failures = append(failures, fmt.Sprintf("assignment lifecycle %s does not match result lifecycle %s", assignment.GetLifecycleStatus(), result.GetLifecycleStatus()))
	}
	return failures
}

// isExecutorFailureResult reports whether result is a traceless executor
// failure, which records no execution. It only selects the check that applies:
// verifyExecutorFailureResult still requires the exact shape.
func isExecutorFailureResult(result *evalv1.EvaluationAssignmentResult) bool {
	grades := result.GetDeterministicGrades()
	return len(grades) == 1 && grades[0].GetCriterionId() == executionFailureCriterion
}

// AssignmentProviderFailureClass returns the inference attempt failure class a
// PROVIDER_FAILED result records, or "" for any other result. A traced failure
// carries its class in the sealed trace; a traceless executor failure carries
// it only as its fixed categorical reason (providerFailureReason), which maps
// back to exactly one class.
func AssignmentProviderFailureClass(result *evalv1.EvaluationAssignmentResult, trace *AgentTrace) inference.AttemptFailureClass {
	if result.GetLifecycleStatus() != evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_PROVIDER_FAILED {
		return ""
	}
	if trace != nil {
		return inference.AttemptFailureClass(trace.ProviderFailureClass)
	}
	for _, class := range inference.AttemptFailureClasses() {
		if result.GetFailureReason() == providerFailureReason(class) {
			return class
		}
	}
	return ""
}

// AssignmentFailedModelNotFound reports a result whose provider did not have the
// requested model, including one with no trace because nothing was dispatched.
func AssignmentFailedModelNotFound(result *evalv1.EvaluationAssignmentResult) bool {
	return AssignmentProviderFailureClass(result, nil) == inference.AttemptFailureModelNotFound
}

// isProviderFailureReason reports whether reason is one of the fixed
// providerFailureReason sentences.
func isProviderFailureReason(reason string) bool {
	return slices.ContainsFunc(inference.AttemptFailureClasses(), func(class inference.AttemptFailureClass) bool {
		return reason == providerFailureReason(class)
	})
}

func assignmentExecutionError(scope string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %s: %w", constants.ErrEvaluationAssignmentExecutionFailed, scope, err)
}

func isRecoverableAssignmentExecutionError(err error) bool {
	return errors.Is(err, constants.ErrEvaluationAssignmentExecutionFailed)
}

func (c *CampaignController) buildFailureAssignmentResult(ctx context.Context, req AssignmentExecutionRequest, execErr error) (*evalv1.EvaluationAssignmentResult, error) {
	if c == nil || c.store == nil || req.Assignment == nil {
		return nil, fmt.Errorf("evaluation: build failure assignment result: %w", constants.ErrMissingRequiredField)
	}
	if !IsHeterogeneousAssignment(req.Assignment) {
		if result, ok := c.importPersistedAgentTrace(ctx, req); ok {
			return result, nil
		}
	}
	return BuildExecutorFailureAssignmentResult(req, execErr, c.now().UTC())
}

func (c *CampaignController) persistTerminalAssignment(ctx context.Context, assignment *evalv1.EvaluationAssignment, result *evalv1.EvaluationAssignmentResult) error {
	persistCtx := assignmentPersistContext(ctx)
	if err := c.store.SaveAssignmentResult(persistCtx, result); err != nil {
		return err
	}
	assignment.LifecycleStatus = result.GetLifecycleStatus()
	if result.GetCompletedAt() != nil {
		assignment.CompletedAt = result.GetCompletedAt()
	} else {
		assignment.CompletedAt = timestamppb.New(c.now().UTC())
	}
	if err := c.store.SaveAssignment(persistCtx, assignment); err != nil {
		return err
	}
	c.live.assignmentCompleted(persistCtx, assignment, result)
	// The result is durable here; a publication failure is reported but never
	// undoes or blocks the persisted terminal state.
	if err := c.publishAssignmentTerminal(persistCtx, assignment, result); err != nil {
		return fmt.Errorf("%w: assignment %s: %w", constants.ErrEvaluationPublicationFailed, assignment.GetAssignmentId(), err)
	}
	return nil
}

// assignmentPersistContext keeps terminal writes alive when the assignment
// execution context expired while waiting for a trace or provider response.
func assignmentPersistContext(ctx context.Context) context.Context {
	if ctx == nil || ctx.Err() == nil {
		return ctx
	}
	return context.WithoutCancel(ctx)
}

// RepairAssignmentsWithoutResults backfills persisted terminal results for
// assignments that already reached a terminal lifecycle, replaces a recovered
// result repair misclassified as internal_error, and resolves a running
// assignment whose frozen scenario contract the executor rejects before it acts.
// The caller must hold the run lease, so no live process is executing the running
// assignment.
func (c *CampaignController) RepairAssignmentsWithoutResults(ctx context.Context, runID string) (int, error) {
	if c == nil || c.store == nil || runID == "" {
		return 0, fmt.Errorf("evaluation: repair assignments without results: %w", constants.ErrMissingRequiredField)
	}
	assignments, err := c.store.ListAssignments(ctx, runID)
	if err != nil {
		return 0, err
	}
	repaired := 0
	for _, assignment := range assignments {
		if assignment == nil {
			continue
		}
		running := assignment.GetLifecycleStatus() == evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_RUNNING
		if !running && !isTerminalAssignmentLifecycle(assignment.GetLifecycleStatus()) {
			continue
		}
		exists, err := c.store.AssignmentResultExists(ctx, runID, assignment.GetAssignmentId())
		if err != nil {
			return repaired, err
		}
		var result *evalv1.EvaluationAssignmentResult
		switch {
		case exists:
			result, err = c.replacementForMisclassifiedResult(ctx, assignment)
		case running:
			result, err = c.rejectedScenarioContractResult(ctx, assignment)
		default:
			result, err = c.recoverTerminalAssignmentResult(assignment)
		}
		if err != nil {
			return repaired, err
		}
		if result == nil {
			continue
		}
		if err := c.persistTerminalAssignment(ctx, assignment, result); err != nil {
			return repaired, err
		}
		repaired++
	}
	return repaired, nil
}

// rejectedScenarioContractResult is the scenario_contract_invalid failure
// result for a running homogeneous assignment that left no agent trace and
// whose frozen scenario tools the agent catalog rejects: the executor scopes
// those tools before its first governed action, so such an attempt never acted
// and never will. It returns nil for any other running assignment, which stays
// unresolved.
func (c *CampaignController) rejectedScenarioContractResult(ctx context.Context, assignment *evalv1.EvaluationAssignment) (*evalv1.EvaluationAssignmentResult, error) {
	if IsHeterogeneousAssignment(assignment) {
		return nil, nil
	}
	traced, err := c.store.AssignmentAgentTraceExists(ctx, assignment.GetRunId(), assignment.GetAssignmentId())
	if err != nil || traced {
		return nil, err
	}
	catalog, err := c.store.LoadScenarioCatalog(ctx, assignment.GetCampaignId())
	if err != nil {
		return nil, err
	}
	tools, err := scenarioToolsForAssignment(catalog, assignment)
	if err != nil {
		return nil, err
	}
	agentTools, err := newAgentToolCatalog()
	if err != nil {
		return nil, err
	}
	var simulated []ScenarioSimulatedTool
	if artifacts, artErr := c.store.LoadScenarioArtifacts(ctx, assignment.GetCampaignId(), catalog); artErr == nil {
		if art, ok := artifacts[assignment.GetScenarioId()]; ok {
			var input ScenarioInputFixture
			if json.Unmarshal(art.Input.Body, &input) == nil {
				simulated = input.SimulatedTools
			}
		}
	}
	_, scopeErr := agentTools.ScopeWithSimulated(tools, simulated)
	if !errors.Is(scopeErr, constants.ErrEvaluationScenarioContractInvalid) {
		return nil, nil
	}
	req := AssignmentExecutionRequest{Assignment: assignment, AttemptID: "recovered"}
	return BuildExecutorFailureAssignmentResult(req, scopeErr, c.now().UTC())
}

// replacementForMisclassifiedResult is the recovered failure result for a
// terminal assignment whose stored result isMisclassifiedRecoveredResult and
// which has no agent trace. It returns nil for any other assignment.
func (c *CampaignController) replacementForMisclassifiedResult(ctx context.Context, assignment *evalv1.EvaluationAssignment) (*evalv1.EvaluationAssignmentResult, error) {
	if !isTerminalAssignmentLifecycle(assignment.GetLifecycleStatus()) {
		return nil, nil
	}
	traced, err := c.store.AssignmentAgentTraceExists(ctx, assignment.GetRunId(), assignment.GetAssignmentId())
	if err != nil || traced {
		return nil, err
	}
	stored, err := c.store.LoadAssignmentResult(ctx, assignment.GetRunId(), assignment.GetAssignmentId())
	if err != nil {
		return nil, err
	}
	if !isMisclassifiedRecoveredResult(assignment, stored) {
		return nil, nil
	}
	return c.recoverTerminalAssignmentResult(assignment)
}

// isMisclassifiedRecoveredResult reports whether result is exactly the record
// repair wrote before ExecutionFailureRecovered existed: internal_error carrying
// the assignment's lifecycle. The executor records internal_error only as FAILED,
// so a different lifecycle came from repair, and such a result holds nothing the
// assignment does not. Anything else is left for the verifier to judge.
func isMisclassifiedRecoveredResult(assignment *evalv1.EvaluationAssignment, result *evalv1.EvaluationAssignmentResult) bool {
	lifecycle := assignment.GetLifecycleStatus()
	if lifecycle == evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_FAILED {
		return false
	}
	expected := executorFailureAssignmentResult(assignment, ExecutionFailureInternal, "", result.GetCompletedAt())
	expected.LifecycleStatus = lifecycle
	expected.ResultDigest = result.GetResultDigest()
	return proto.Equal(expected, result) && ValidateAssignmentResultDigest(result) == nil
}

// recoverTerminalAssignmentResult is the recovered failure result for a terminal
// assignment with no persisted result. It keeps the completion time the
// assignment recorded, such as the time a cancel stopped it, not the repair time.
func (c *CampaignController) recoverTerminalAssignmentResult(assignment *evalv1.EvaluationAssignment) (*evalv1.EvaluationAssignmentResult, error) {
	completedAt := c.now().UTC()
	if recorded := assignment.GetCompletedAt(); recorded != nil {
		completedAt = recorded.AsTime()
	}
	req := AssignmentExecutionRequest{Assignment: assignment, AttemptID: "recovered"}
	return BuildExecutorFailureAssignmentResult(req, constants.ErrEvaluationRecoveredResultMissing, completedAt)
}

// importPersistedAgentTrace rebuilds a homogeneous assignment result from the
// agent trace the executor sealed before it failed, so a persisted run is
// graded rather than reported as an executor failure. req must carry the
// frozen scenario fixture the trace is graded against.
func (c *CampaignController) importPersistedAgentTrace(ctx context.Context, req AssignmentExecutionRequest) (*evalv1.EvaluationAssignmentResult, bool) {
	if _, ok := req.Assignment.GetTarget().(*evalv1.EvaluationAssignment_Homogeneous); !ok {
		return nil, false
	}
	trace, err := c.store.LoadAssignmentAgentTrace(ctx, req.Assignment.GetRunId(), req.Assignment.GetAssignmentId())
	if err != nil || trace == nil {
		return nil, false
	}
	result, err := importSealedAgentTrace(req, trace, c.now().UTC(), c.newID)
	if err != nil {
		return nil, false
	}
	return result, true
}

// importSealedAgentTrace imports the result a persisted agent trace grades to.
// The loaded trace is digest-checked sealed evidence; its canonical body is the
// persisted one, whatever schema version sealed it. The import is pinned to the
// current sealed version like the live path, so an earlier-version persisted
// trace is INVALID_EVIDENCE. A conversation mission attempt's trace imports
// through its session, as the live path does.
func importSealedAgentTrace(req AssignmentExecutionRequest, trace *AgentTrace, now time.Time, newID func(string) string) (*evalv1.EvaluationAssignmentResult, error) {
	body, err := MarshalCanonicalJSONObject(trace)
	if err != nil {
		return nil, err
	}
	ref, err := BuildAssignmentAgentTraceEvidenceReference(req.Assignment.GetRunId(), trace.EvaluationAttemptID, body, now)
	if err != nil {
		return nil, err
	}
	if trace.Session != nil {
		return ImportAssignmentResultFromAgentSession(req, trace, ref, now, newID)
	}
	return ImportAssignmentResultFromAgentTrace(req, trace, ref, now, newID)
}

// RegradeAssignmentsFromAgentTraces re-imports each terminal assignment result
// from its sealed agent trace when the trace imports to a different lifecycle than
// the stored result, such as an INVALID_EVIDENCE that a since-fixed import check
// recorded for valid evidence, or to a different INVALID_EVIDENCE reason. The
// sealed trace is the evidence and is never changed; the regraded result keeps the
// stored completion time. The caller must hold the run lease.
func (c *CampaignController) RegradeAssignmentsFromAgentTraces(ctx context.Context, runID string) (int, error) {
	if c == nil || c.store == nil || runID == "" {
		return 0, fmt.Errorf("evaluation: regrade assignments: %w", constants.ErrMissingRequiredField)
	}
	run, err := c.store.LoadRun(ctx, runID)
	if err != nil {
		return 0, err
	}
	spec, err := c.store.LoadCampaignSpec(ctx, run.GetCampaignBinding().GetCampaignId())
	if err != nil {
		return 0, err
	}
	if err := ValidateCampaignSpecDigest(spec); err != nil {
		return 0, fmt.Errorf("evaluation: regrade assignments: campaign spec: %w", err)
	}
	if spec.GetCampaignDigest() != run.GetCampaignBinding().GetCampaignDigest() ||
		spec.GetModelRegistryDigest() != run.GetCampaignBinding().GetModelRegistryDigest() ||
		spec.GetCatalogDigest() != run.GetCampaignBinding().GetCatalogDigest() {
		return 0, fmt.Errorf("evaluation: regrade assignments: campaign spec does not match run binding: %w", constants.ErrChecksumMismatch)
	}
	catalog, err := c.store.LoadScenarioCatalog(ctx, spec.GetCampaignId())
	if err != nil {
		return 0, err
	}
	artifacts, err := c.store.LoadScenarioArtifacts(ctx, spec.GetCampaignId(), catalog)
	if err != nil {
		return 0, err
	}
	var formationStackSet *HeterogeneousStackSet
	if run.GetLane() == evalv1.EvaluationLane_EVALUATION_LANE_SYSTEM {
		formationStackSet, err = c.store.LoadHeterogeneousStackSet(ctx, spec.GetCampaignId())
		if err != nil {
			return 0, fmt.Errorf("evaluation: regrade assignments: frozen formations: %w", err)
		}
		if err := validateCampaignFormationDigest(spec, formationStackSet); err != nil {
			return 0, fmt.Errorf("evaluation: regrade assignments: frozen formations: %w", err)
		}
	}
	assignments, err := c.store.ListAssignments(ctx, runID)
	if err != nil {
		return 0, err
	}
	regraded := 0
	for _, assignment := range assignments {
		if assignment == nil || !isTerminalAssignmentLifecycle(assignment.GetLifecycleStatus()) {
			continue
		}
		result, err := c.regradeAssignment(ctx, spec, formationStackSet, artifacts, assignment)
		if err != nil {
			return regraded, fmt.Errorf("evaluation: regrade assignment %s: %w", assignment.GetAssignmentId(), err)
		}
		if result == nil {
			continue
		}
		if err := c.persistTerminalAssignment(ctx, assignment, result); err != nil {
			return regraded, err
		}
		regraded++
	}
	return regraded, nil
}

// regradeAssignment returns the result one assignment's sealed agent trace
// imports to, or nil when the assignment has no persisted result and trace or
// the trace imports to the stored lifecycle and reason.
func (c *CampaignController) regradeAssignment(ctx context.Context, spec *evalv1.EvaluationCampaignSpec, formationStackSet *HeterogeneousStackSet, artifacts map[string]ScenarioArtifacts, assignment *evalv1.EvaluationAssignment) (*evalv1.EvaluationAssignmentResult, error) {
	runID, assignmentID := assignment.GetRunId(), assignment.GetAssignmentId()
	if exists, err := c.store.AssignmentResultExists(ctx, runID, assignmentID); err != nil || !exists {
		return nil, err
	}
	if traced, err := c.store.AssignmentAgentTraceExists(ctx, runID, assignmentID); err != nil || !traced {
		return nil, err
	}
	stored, err := c.store.LoadAssignmentResult(ctx, runID, assignmentID)
	if err != nil {
		return nil, err
	}
	trace, err := c.store.LoadAssignmentAgentTrace(ctx, runID, assignmentID)
	if err != nil {
		return nil, err
	}
	req, err := c.frozenAssignmentRequest(ctx, spec, CampaignExecutionBinding{}, formationStackSet, artifacts, assignment, trace.EvaluationAttemptID)
	if err != nil {
		return nil, err
	}
	result, err := importSealedAgentTrace(req, trace, stored.GetCompletedAt().AsTime().UTC(), c.newID)
	if err != nil {
		return nil, err
	}
	sameReason := result.GetLifecycleStatus() != evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_INVALID_EVIDENCE ||
		result.GetPublicFailureReason() == stored.GetPublicFailureReason()
	if result.GetLifecycleStatus() == stored.GetLifecycleStatus() && sameReason {
		return nil, nil
	}
	return result, nil
}

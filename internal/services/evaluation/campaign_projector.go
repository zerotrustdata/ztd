// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/agentpersona"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const (
	campaignProjectionEnvelopeSchemaVersion = "1.0.0"
	publicMessageTypeAssignmentLifecycle    = "PublicAssignmentLifecycleRecord"
	publicMessageTypeAssignmentResult       = "PublicAssignmentResultProjection"
)

// CampaignProjectionEnvelope wraps one typed public eval projection with a
// deterministic idempotency key for append-only publication.
type CampaignProjectionEnvelope struct {
	SchemaVersion  string          `json:"schema_version"`
	MessageType    string          `json:"message_type"`
	IdempotencyKey string          `json:"idempotency_key"`
	Record         json.RawMessage `json:"record"`
}

// BuildAssignmentLifecycleProjection materializes one public lifecycle record
// from canonical assignment state.
func BuildAssignmentLifecycleProjection(assignment *evalv1.EvaluationAssignment, scenarioCategory evalv1.EvaluationScenarioCategory, observedAt time.Time, release CampaignRelease) (*evalv1.PublicAssignmentLifecycleRecord, error) {
	if assignment == nil || assignment.GetAssignmentId() == "" || assignment.GetRunId() == "" {
		return nil, fmt.Errorf("evaluation: build assignment lifecycle projection: %w", constants.ErrMissingRequiredField)
	}
	if observedAt.IsZero() {
		observedAt = assignmentLifecycleObservedAt(assignment)
	}
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	record := &evalv1.PublicAssignmentLifecycleRecord{
		AssignmentId:     assignment.GetAssignmentId(),
		RunId:            assignment.GetRunId(),
		ScenarioId:       assignment.GetScenarioId(),
		ScenarioCategory: scenarioCategory,
		Lane:             assignment.GetLane(),
		LifecycleStatus:  assignment.GetLifecycleStatus(),
		Repetition:       assignment.GetRepetition(),
		ObservedAt:       timestamppb.New(observedAt.UTC()),
		Release:          release.Release,
		ReleaseBasis:     release.publicBasis(),
		SourceRevision:   release.SourceRevision,
	}
	if homogeneous, ok := assignment.GetTarget().(*evalv1.EvaluationAssignment_Homogeneous); ok && homogeneous.Homogeneous != nil {
		record.DesignatedRole = homogeneous.Homogeneous.GetDesignatedRole()
		if variant := homogeneous.Homogeneous.GetCandidateVariant(); variant != nil {
			record.VariantId = variant.GetVariantId()
		}
	}
	if heterogeneous, ok := assignment.GetTarget().(*evalv1.EvaluationAssignment_Heterogeneous); ok && heterogeneous.Heterogeneous != nil {
		if stack := heterogeneous.Heterogeneous.GetStack(); stack != nil {
			record.StackId = stack.GetStackId()
		}
		variantID, err := designatedVariantIDForAssignment(assignment)
		if err != nil {
			return nil, fmt.Errorf("evaluation: build assignment lifecycle projection: %w", err)
		}
		role, err := AssignmentDesignatedRole(assignment)
		if err != nil {
			return nil, fmt.Errorf("evaluation: build assignment lifecycle projection: %w", err)
		}
		record.VariantId = variantID
		record.DesignatedRole = role
	}
	return record, nil
}

// BuildAssignmentResultProjection materializes one public terminal assignment
// projection from canonical assignment and result records.
func BuildAssignmentResultProjection(assignment *evalv1.EvaluationAssignment, result *evalv1.EvaluationAssignmentResult, scenarioCategory evalv1.EvaluationScenarioCategory, summaryStatus evalv1.EvaluationVerdictStatus, verificationStatus string, release CampaignRelease) (*evalv1.PublicAssignmentResultProjection, error) {
	if assignment == nil || result == nil {
		return nil, fmt.Errorf("evaluation: build assignment result projection: %w", constants.ErrMissingRequiredField)
	}
	if assignment.GetAssignmentId() != result.GetAssignmentId() || assignment.GetRunId() != result.GetRunId() {
		return nil, fmt.Errorf("evaluation: build assignment result projection: %w", constants.ErrEvidenceScopeMismatch)
	}
	if verificationStatus == "" {
		verificationStatus = "unverified"
	}
	projection := &evalv1.PublicAssignmentResultProjection{
		AssignmentId:       result.GetAssignmentId(),
		RunId:              result.GetRunId(),
		ScenarioId:         assignment.GetScenarioId(),
		ScenarioCategory:   scenarioCategory,
		Lane:               result.GetLane(),
		LifecycleStatus:    result.GetLifecycleStatus(),
		SummaryStatus:      summaryStatus,
		ResultDigest:       result.GetResultDigest(),
		VerificationStatus: verificationStatus,
		CompletedAt:        result.GetCompletedAt(),
		DecomposedScores:   projectedDecomposedScores(result.GetDecomposedScores()),
		// The private failure_reason quotes hint values and the start of the
		// model output; only the bounded public sentence is projected (R7).
		TrajectoryOutcome: result.GetTrajectoryOutcome(),
		GuidedRetryCount:  result.GetGuidedRetryCount(),
		FailureReason:     result.GetPublicFailureReason(),
		Release:           release.Release,
		ReleaseBasis:      release.publicBasis(),
		SourceRevision:    release.SourceRevision,
		Escalations:       projectedEscalations(result.GetEscalations()),
	}
	if scored := scoredAgentInference(scoredInferenceRecords(result.GetModelInferences())); scored != nil && scored.GetToolsDeclaredReported() {
		projection.ToolsDeclared = append([]string(nil), scored.GetToolsDeclared()...)
	}
	if homogeneous, ok := assignment.GetTarget().(*evalv1.EvaluationAssignment_Homogeneous); ok && homogeneous.Homogeneous != nil {
		projection.DesignatedRole = homogeneous.Homogeneous.GetDesignatedRole()
		if variant := homogeneous.Homogeneous.GetCandidateVariant(); variant != nil {
			projection.VariantId = variant.GetVariantId()
		}
	}
	if heterogeneous, ok := assignment.GetTarget().(*evalv1.EvaluationAssignment_Heterogeneous); ok && heterogeneous.Heterogeneous != nil {
		variantID, err := designatedVariantIDForAssignment(assignment)
		if err != nil {
			return nil, fmt.Errorf("evaluation: build assignment result projection: %w", err)
		}
		role, err := AssignmentDesignatedRole(assignment)
		if err != nil {
			return nil, fmt.Errorf("evaluation: build assignment result projection: %w", err)
		}
		projection.VariantId = variantID
		projection.DesignatedRole = role
	}
	projection.UnavailableMetricReasons = collectUnavailableMetricReasons(result)
	return projection, nil
}

func projectedEscalations(records []*evalv1.EscalationRecord) []*evalv1.PublicEscalationRecord {
	if len(records) == 0 {
		return nil
	}
	out := make([]*evalv1.PublicEscalationRecord, 0, len(records))
	for _, rec := range records {
		if rec == nil {
			continue
		}
		reason := rec.GetReason()
		if reason == operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_UNSPECIFIED {
			reason = agentpersona.FormationEscalationReasonToProto(rec.GetReasonCode())
		}
		if reason == operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_UNSPECIFIED ||
			rec.GetFromRole() == evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_UNSPECIFIED ||
			rec.GetToRole() == evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_UNSPECIFIED ||
			rec.GetFromRole() == rec.GetToRole() {
			continue
		}
		turn := rec.GetTurn()
		if turn == 0 {
			turn = 1
		}
		pub := &evalv1.PublicEscalationRecord{
			FromRole: rec.GetFromRole(),
			ToRole:   rec.GetToRole(),
			Reason:   reason,
			Turn:     turn,
		}
		if rec.Probability != nil {
			p := rec.GetProbability()
			if !math.IsNaN(p) && !math.IsInf(p, 0) && p >= 0 && p <= 1 {
				pub.Probability = &p
			}
		}
		out = append(out, pub)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// AssignmentLifecycleIdempotencyKey returns the deterministic publication key
// for one assignment lifecycle transition.
func AssignmentLifecycleIdempotencyKey(runID, assignmentID string, status evalv1.EvaluationAssignmentLifecycleStatus) string {
	return runID + ":" + assignmentID + ":lifecycle:" + status.String()
}

// AssignmentResultIdempotencyKey returns the deterministic publication key for
// one terminal assignment result projection.
func AssignmentResultIdempotencyKey(runID, assignmentID string) string {
	return runID + ":" + assignmentID + ":result"
}

// AssignmentVerifiedResultIdempotencyKey returns the publication key for one
// post-verify assignment result republication.
func AssignmentVerifiedResultIdempotencyKey(runID, assignmentID string) string {
	return runID + ":" + assignmentID + ":result:verified"
}

// AssignmentFailedVerificationResultIdempotencyKey returns the publication key
// for one assignment result republished under a failing verification report.
func AssignmentFailedVerificationResultIdempotencyKey(runID, assignmentID string) string {
	return runID + ":" + assignmentID + ":result:verification-failed"
}

// MarshalCampaignProjectionEnvelope canonicalizes one typed projection record
// into a public-feed payload envelope.
func MarshalCampaignProjectionEnvelope(messageType, idempotencyKey string, record proto.Message) ([]byte, error) {
	return marshalCampaignProjectionEnvelope(messageType, idempotencyKey, record)
}

// MarshalAssignmentResultProjectionEnvelope canonicalizes one terminal assignment
// record and validates its typed disclosure-safe extensions.
func MarshalAssignmentResultProjectionEnvelope(idempotencyKey string, record *PublicAssignmentRecord) ([]byte, error) {
	return marshalPublicAssignmentEnvelope(idempotencyKey, record)
}

func marshalCampaignProjectionEnvelope(messageType, idempotencyKey string, record proto.Message) ([]byte, error) {
	if messageType == "" || idempotencyKey == "" || record == nil {
		return nil, fmt.Errorf("evaluation: marshal campaign projection envelope: %w", constants.ErrMissingRequiredField)
	}
	canonical, err := evalv1.MarshalCanonical(record)
	if err != nil {
		return nil, err
	}
	recordBody := json.RawMessage(canonical)
	envelope := CampaignProjectionEnvelope{
		SchemaVersion:  campaignProjectionEnvelopeSchemaVersion,
		MessageType:    messageType,
		IdempotencyKey: idempotencyKey,
		Record:         recordBody,
	}
	body, err := json.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("evaluation: marshal campaign projection envelope: %w", err)
	}
	return body, nil
}

// DerivePublicSummaryStatus maps one terminal assignment result to a public
// summary verdict. Only a COMPLETED lifecycle reaches a model verdict, read
// from the deterministic grades. Every other terminal lifecycle ended before
// the model could be judged, so it is INVALID_EVIDENCE: shown, never counted
// for or against the model. The lifecycle (and AssignmentTerminalOutcome)
// names which kind of ending it was.
func DerivePublicSummaryStatus(result *evalv1.EvaluationAssignmentResult) evalv1.EvaluationVerdictStatus {
	if result == nil {
		return evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_UNSPECIFIED
	}
	if result.GetLifecycleStatus() == evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED {
		return verdictFromGrades(result.GetDeterministicGrades())
	}
	return evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_INVALID_EVIDENCE
}

// ScenarioCategoryForAssignment resolves one scenario category from a frozen
// catalog using the assignment scenario ID.
func ScenarioCategoryForAssignment(catalog *evalv1.EvaluationScenarioCatalog, assignment *evalv1.EvaluationAssignment) (evalv1.EvaluationScenarioCategory, error) {
	if catalog == nil || assignment == nil || assignment.GetScenarioId() == "" {
		return evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_UNSPECIFIED, fmt.Errorf("evaluation: scenario category lookup: %w", constants.ErrMissingRequiredField)
	}
	for _, scenario := range catalog.GetScenarios() {
		if scenario.GetScenarioId() == assignment.GetScenarioId() {
			return scenario.GetCategory(), nil
		}
	}
	return evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_UNSPECIFIED, fmt.Errorf("evaluation: scenario category lookup: unknown scenario %s", assignment.GetScenarioId())
}

func assignmentLifecycleObservedAt(assignment *evalv1.EvaluationAssignment) time.Time {
	switch assignment.GetLifecycleStatus() {
	case evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_RUNNING:
		if ts := assignment.GetStartedAt(); ts != nil {
			return ts.AsTime().UTC()
		}
	case evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_QUEUED:
		if ts := assignment.GetQueuedAt(); ts != nil {
			return ts.AsTime().UTC()
		}
	default:
		if ts := assignment.GetCompletedAt(); ts != nil {
			return ts.AsTime().UTC()
		}
		if ts := assignment.GetStartedAt(); ts != nil {
			return ts.AsTime().UTC()
		}
		if ts := assignment.GetQueuedAt(); ts != nil {
			return ts.AsTime().UTC()
		}
	}
	return time.Time{}
}

func collectUnavailableMetricReasons(result *evalv1.EvaluationAssignmentResult) []string {
	reasons := make([]string, 0)
	for _, inference := range scoredInferenceRecords(result.GetModelInferences()) {
		if inference.GetUsageAvailability() == evalv1.EvaluationUsageAvailability_EVALUATION_USAGE_AVAILABILITY_UNAVAILABLE {
			reasons = append(reasons, "model_usage_unavailable")
			break
		}
	}
	return reasons
}

func projectedDecomposedScores(scores []*evalv1.DecomposedScoreRecord) []*evalv1.DecomposedScoreRecord {
	hasTaskScore := false
	for _, s := range scores {
		if s != nil && (s.GetDimension() == "task_score" || strings.HasSuffix(s.GetScoreId(), ":task-score")) {
			hasTaskScore = true
			break
		}
	}
	if !hasTaskScore {
		return nil
	}
	return append([]*evalv1.DecomposedScoreRecord(nil), scores...)
}

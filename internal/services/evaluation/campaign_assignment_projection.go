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

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// BuildPublicAssignmentProjection composes the approved public builders for a
// terminal assignment. Context and observation dependencies are resolved by
// callers; this function only composes their typed results.
func BuildPublicAssignmentProjection(ctx context.Context, input PublicAssignmentBuildInput) (*PublicAssignmentRecord, error) {
	if ctx == nil || input.Assignment == nil || input.Result == nil || input.ScenarioContext == nil {
		return nil, fmt.Errorf("evaluation: build public assignment projection: %w", constants.ErrMissingRequiredField)
	}
	if input.Assignment.GetAssignmentId() != input.Result.GetAssignmentId() || input.Assignment.GetRunId() != input.Result.GetRunId() || input.Assignment.GetScenarioId() != input.ScenarioContext.ScenarioID {
		return nil, fmt.Errorf("evaluation: build public assignment projection: %w", constants.ErrEvidenceScopeMismatch)
	}
	verificationStatus := input.VerificationStatus
	if verificationStatus == "" {
		verificationStatus = "unverified"
	}
	projection, err := BuildAssignmentResultProjection(input.Assignment, input.Result, input.ScenarioContext.Category, DerivePublicSummaryStatus(input.Result), verificationStatus, input.Release)
	if err != nil {
		return nil, err
	}
	projection.ScenarioSummary, err = BuildPublicScenarioSummary(input.ScenarioContext)
	if err != nil {
		return nil, err
	}
	grades := input.GradeSummaries
	if grades == nil {
		grades, err = BuildPublicGradeSummarySet(input.Result, input.ScenarioContext)
		if err != nil {
			return nil, err
		}
	}
	projection.SemanticGradeSummaries = append([]*evalv1.PublicSemanticGradeSummary(nil), grades.Semantic...)
	activity := input.Activity
	bindings := input.EvidenceBindings
	if activity == nil {
		activity, bindings, err = BuildPublicAssignmentEvidence(PublicAssignmentEvidenceInput{Result: input.Result, PublicProofs: bindings})
		if err != nil {
			return nil, err
		}
	}
	projection.ActivitySummary = activity.Summary
	projection.EvidenceBindings = append([]*evalv1.PublicEvidenceBinding(nil), bindings...)
	projection.VerificationMetadata = input.VerificationMetadata

	extensions := input.Extensions
	if extensions.BenchmarkObservations == nil {
		extensions.BenchmarkObservations, err = input.ObservationReader.BuildPublicBenchmarkObservationsForScenario(ctx, input.Result, input.ScenarioContext)
		if err != nil {
			return nil, err
		}
	}
	if extensions.ResourceSummary == nil {
		extensions.ResourceSummary, err = BuildPublicResourceSummary(input.Result)
		if err != nil {
			return nil, err
		}
	}
	return &PublicAssignmentRecord{Projection: projection, Extensions: extensions}, nil
}

// MarshalPublicAssignmentRecord returns the canonical public assignment record
// body, combining canonical protobuf JSON with its named public extensions.
// A record over its byte bound omits carriers whole, in a fixed order, until it
// fits: first the embedded role transcripts, then the per-tool-call activity
// families (tool_calls, policy_decisions, governed_actions), then the remaining
// activity families (model_activity, tool_decisions) — each omitted family
// becomes unavailable under record_bound_exceeded. The sealed agent trace,
// bound by digest in the result's assignment_agent_trace evidence binding,
// holds everything in full. The caller's record is not modified.
func MarshalPublicAssignmentRecord(record *PublicAssignmentRecord) ([]byte, error) {
	return marshalBoundedPublicAssignmentRecord(record, "canonical-record-validation")
}

func marshalBoundedPublicAssignmentRecord(record *PublicAssignmentRecord, idempotencyKey string) ([]byte, error) {
	body, err := marshalPublicAssignmentRecordWithKey(record, idempotencyKey)
	if !errors.Is(err, constants.ErrEvidenceArtifactTooLarge) {
		return body, err
	}
	bounded := *record
	if len(bounded.Extensions.RoleTranscripts) > 0 {
		bounded.Extensions.RoleTranscripts = nil
		body, err = marshalPublicAssignmentRecordWithKey(&bounded, idempotencyKey)
		if !errors.Is(err, constants.ErrEvidenceArtifactTooLarge) {
			return body, err
		}
	}
	if projection, omitted := withPerCallActivityOverRecordBound(bounded.Projection); omitted {
		bounded.Projection = projection
		body, err = marshalPublicAssignmentRecordWithKey(&bounded, idempotencyKey)
		if !errors.Is(err, constants.ErrEvidenceArtifactTooLarge) {
			return body, err
		}
	}
	if projection, omitted := withRemainingActivityOverRecordBound(bounded.Projection); omitted {
		bounded.Projection = projection
		return marshalPublicAssignmentRecordWithKey(&bounded, idempotencyKey)
	}
	return body, err
}

func marshalPublicAssignmentRecord(record *PublicAssignmentRecord) ([]byte, error) {
	return marshalPublicAssignmentRecordWithKey(record, "canonical-record-validation")
}

func marshalPublicAssignmentRecordWithKey(record *PublicAssignmentRecord, idempotencyKey string) ([]byte, error) {
	if record == nil || record.Projection == nil {
		return nil, fmt.Errorf("evaluation: marshal public assignment record: %w", constants.ErrMissingRequiredField)
	}
	canonical, err := evalv1.MarshalCanonical(record.Projection)
	if err != nil {
		return nil, fmt.Errorf("evaluation: marshal public assignment record: %w", err)
	}
	// This public wire shape intentionally flattens canonical protojson fields
	// and the named extension struct. RawMessage keeps protojson's field values
	// intact while the key check prevents extensions from shadowing the proto
	// contract; a nested struct or encoding/json conversion would change it.
	fields := make(map[string]json.RawMessage)
	if err := json.Unmarshal(canonical, &fields); err != nil {
		return nil, fmt.Errorf("evaluation: marshal public assignment record: %w", err)
	}
	extensions, err := json.Marshal(record.Extensions)
	if err != nil {
		return nil, fmt.Errorf("evaluation: marshal public assignment record extensions: %w", err)
	}
	var extensionFields map[string]json.RawMessage
	if err := json.Unmarshal(extensions, &extensionFields); err != nil {
		return nil, fmt.Errorf("evaluation: marshal public assignment record extensions: %w", err)
	}
	for key, value := range extensionFields {
		if _, exists := fields[key]; exists {
			return nil, fmt.Errorf("evaluation: marshal public assignment record: extension key %q collides with protobuf field: %w", key, constants.ErrEvidenceSchemaMismatch)
		}
		fields[key] = value
	}
	if record.Projection.ActivitySummary != nil {
		summaryWire, err := marshalPublicActivitySummaryWire(record.Projection.ActivitySummary)
		if err != nil {
			return nil, fmt.Errorf("evaluation: marshal public assignment record activity summary: %w", err)
		}
		fields["activity_summary"] = summaryWire
	}
	body, err := json.Marshal(fields)
	if err != nil {
		return nil, fmt.Errorf("evaluation: marshal public assignment record: %w", err)
	}
	validationEnvelope, err := json.Marshal(CampaignProjectionEnvelope{
		SchemaVersion:  campaignProjectionEnvelopeEnrichedVersion,
		MessageType:    publicMessageTypeAssignmentResult,
		IdempotencyKey: idempotencyKey,
		Record:         body,
	})
	if err != nil {
		return nil, fmt.Errorf("evaluation: marshal public assignment record validation envelope: %w", err)
	}
	if err := ValidatePublicAssignmentRecord(campaignProjectionEnvelopeEnrichedVersion, validationEnvelope); err != nil {
		return nil, fmt.Errorf("evaluation: validate public assignment record %s: %w", record.Projection.GetAssignmentId(), err)
	}
	return body, nil
}

func marshalPublicAssignmentEnvelope(idempotencyKey string, record *PublicAssignmentRecord) ([]byte, error) {
	if idempotencyKey == "" {
		return nil, fmt.Errorf("evaluation: marshal public assignment envelope: %w", constants.ErrMissingRequiredField)
	}
	recordBody, err := marshalBoundedPublicAssignmentRecord(record, idempotencyKey)
	if err != nil {
		return nil, err
	}
	envelope := CampaignProjectionEnvelope{SchemaVersion: campaignProjectionEnvelopeEnrichedVersion, MessageType: publicMessageTypeAssignmentResult, IdempotencyKey: idempotencyKey, Record: recordBody}
	body, err := json.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("evaluation: marshal public assignment envelope: %w", err)
	}
	if err := ValidatePublicAssignmentRecord(campaignProjectionEnvelopeEnrichedVersion, body); err != nil {
		return nil, fmt.Errorf("evaluation: validate public assignment envelope: %w", err)
	}
	return body, nil
}

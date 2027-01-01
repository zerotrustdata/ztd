// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package publicdisclosure

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const (
	historicalVersion = "1.0.0"
	// enrichedVersion is the first envelope with named public extensions;
	// trajectoryVersion adds trajectory_outcome, guided_retry_count,
	// failure_reason, tools_declared, and the per-tool-call guidance fields.
	enrichedVersion   = "1.1.0"
	trajectoryVersion = "1.2.0"
	escalationVersion = "1.3.0"
	maxRecordBytes    = constants.PublicFeedRecordMaxBytes
	maxStringBytes    = 512
)

var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ValidateAssignmentRecord validates a campaign assignment envelope. Records
// without a campaign message_type are handled by the general feed validator.
func ValidateAssignmentRecord(envelopeVersion string, recordBytes []byte) error {
	if len(recordBytes) == 0 {
		return schemaError("empty assignment record")
	}
	if len(recordBytes) > maxRecordBytes {
		return fmt.Errorf("public assignment record: %d bytes exceeds the %d-byte bound: %w", len(recordBytes), maxRecordBytes, constants.ErrEvidenceArtifactTooLarge)
	}
	fields, err := decodeObject(recordBytes)
	if err != nil {
		return schemaError(err.Error())
	}
	messageType, ok := stringField(fields, "message_type")
	if !ok {
		return nil
	}
	if messageType != "PublicAssignmentLifecycleRecord" && messageType != "PublicAssignmentResultProjection" {
		return fmt.Errorf("unsupported campaign message type %q: %w", messageType, constants.ErrEvidenceSchemaMismatch)
	}
	var envelope struct {
		SchemaVersion string          `json:"schema_version"`
		MessageType   string          `json:"message_type"`
		Idempotency   string          `json:"idempotency_key"`
		Record        json.RawMessage `json:"record"`
	}
	if err := decodeStrict(recordBytes, &envelope); err != nil {
		return schemaError(err.Error())
	}
	if envelope.SchemaVersion == "" || envelope.MessageType == "" || envelope.Idempotency == "" || len(envelope.Record) == 0 {
		return schemaError("incomplete campaign envelope")
	}
	if envelopeVersion != "" && envelopeVersion != envelope.SchemaVersion {
		return schemaError("envelope version mismatch")
	}
	if envelope.MessageType == "PublicAssignmentLifecycleRecord" {
		if envelope.SchemaVersion != historicalVersion {
			return schemaError("unsupported lifecycle version")
		}
		var lifecycle evalv1.PublicAssignmentLifecycleRecord
		if err := (protojson.UnmarshalOptions{DiscardUnknown: false}).Unmarshal(envelope.Record, &lifecycle); err != nil {
			return schemaError(err.Error())
		}
		if lifecycle.GetAssignmentId() == "" || lifecycle.GetRunId() == "" || lifecycle.GetScenarioId() == "" {
			return schemaError("missing lifecycle identity")
		}
		if err := validateReleaseIdentity(lifecycle.GetRelease(), lifecycle.GetReleaseBasis(), lifecycle.GetSourceRevision()); err != nil {
			return err
		}
		return validateStrings(envelope.Record)
	}
	if envelope.SchemaVersion != historicalVersion && envelope.SchemaVersion != enrichedVersion && envelope.SchemaVersion != trajectoryVersion && envelope.SchemaVersion != escalationVersion {
		return schemaError("unsupported assignment version")
	}
	return validateResult(envelope.SchemaVersion, envelope.Record)
}

func validateResult(version string, raw json.RawMessage) error {
	fields, err := decodeObject(raw)
	if err != nil {
		return schemaError(err.Error())
	}
	// These named public extensions predate the protobuf projection. Keep their
	// raw JSON out of the typed protobuf decode while preserving the closed
	// allowlist for every other field.
	extensions := make(map[string]json.RawMessage)
	for _, key := range []string{"benchmark_observations", "resource_summary", "model_response", "failure_output", "role_transcripts"} {
		if value, ok := fields[key]; ok {
			extensions[key] = value
			delete(fields, key)
		}
	}
	projection, err := json.Marshal(fields)
	if err != nil {
		return schemaError(err.Error())
	}
	var record evalv1.PublicAssignmentResultProjection
	if err := (protojson.UnmarshalOptions{DiscardUnknown: false}).Unmarshal(projection, &record); err != nil {
		return schemaError(err.Error())
	}
	if record.GetAssignmentId() == "" || record.GetRunId() == "" || record.GetScenarioId() == "" {
		return schemaError("missing assignment identity")
	}
	if err := validateReleaseIdentity(record.GetRelease(), record.GetReleaseBasis(), record.GetSourceRevision()); err != nil {
		return err
	}
	if record.GetResultDigest() != "" && !hashPattern.MatchString(record.GetResultDigest()) {
		return fmt.Errorf("invalid result digest: %w", constants.ErrEvidenceArtifactMalformed)
	}
	if err := validateBindings(record.GetEvidenceBindings()); err != nil {
		return err
	}
	if version == historicalVersion && len(extensions) > 0 {
		return schemaError("enriched fields in historical envelope")
	}
	if version != trajectoryVersion && version != escalationVersion && hasTrajectoryFields(&record) {
		return schemaError("trajectory fields require envelope " + trajectoryVersion)
	}
	if version != escalationVersion && len(record.GetEscalations()) > 0 {
		return schemaError("escalations require envelope " + escalationVersion)
	}
	if err := validatePublicEscalations(record.GetEscalations()); err != nil {
		return err
	}
	if value, ok := extensions["benchmark_observations"]; ok {
		if err := validateBenchmark(value); err != nil {
			return err
		}
	}
	if value, ok := extensions["resource_summary"]; ok {
		if err := validateResource(value); err != nil {
			return err
		}
	}
	return validateStrings(raw)
}

// hasTrajectoryFields reports whether a projection carries any field that only
// envelope 1.2.0 may contain.
func hasTrajectoryFields(record *evalv1.PublicAssignmentResultProjection) bool {
	if record.GetTrajectoryOutcome() != evalv1.EvaluationTrajectoryOutcome_EVALUATION_TRAJECTORY_OUTCOME_UNSPECIFIED ||
		record.GetGuidedRetryCount() != 0 || record.GetFailureReason() != "" || len(record.GetToolsDeclared()) > 0 {
		return true
	}
	summary := record.GetScenarioSummary()
	if summary.GetTrajectoryPolicy() != evalv1.EvaluationTrajectoryPolicy_EVALUATION_TRAJECTORY_POLICY_UNSPECIFIED || summary.GetPromptHint() != nil {
		return true
	}
	for _, call := range record.GetActivitySummary().GetToolCalls().GetRecords() {
		if call.GetLoopTurn() != 0 || call.GetErrorType() != "" || call.GetGuidanceShown() {
			return true
		}
	}
	return false
}

func validatePublicEscalations(records []*evalv1.PublicEscalationRecord) error {
	for _, rec := range records {
		if rec == nil {
			return schemaError("null escalation record")
		}
		switch rec.GetFromRole() {
		case evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
			evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT,
			evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE:
		default:
			return schemaError("invalid escalation from_role")
		}
		switch rec.GetToRole() {
		case evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
			evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT,
			evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE:
		default:
			return schemaError("invalid escalation to_role")
		}
		if rec.GetFromRole() == rec.GetToRole() {
			return schemaError("escalation from_role equals to_role")
		}
		switch rec.GetReason() {
		case operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_ASSISTANT_DEFERRED,
			operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_GOVERNANCE_REJECTION,
			operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_ASSISTANT_ROUND_LIMIT,
			operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_SYSTEM_ONE_CONTROLLER,
			operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_CONTROLLER_FALLBACK:
		default:
			return schemaError("invalid escalation reason")
		}
		if rec.GetTurn() == 0 {
			return schemaError("escalation turn must be >= 1")
		}
		if rec.Probability != nil {
			p := rec.GetProbability()
			if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 || p > 1 {
				return schemaError("escalation probability out of [0, 1]")
			}
		}
	}
	return nil
}

func validateBindings(bindings []*evalv1.PublicEvidenceBinding) error {
	seen := make(map[string]struct{}, len(bindings))
	for _, binding := range bindings {
		if binding == nil || !hashPattern.MatchString(binding.GetSha256()) || !bounded(binding.GetSchemaRef(), 128) || !bounded(binding.GetKind(), 128) {
			return fmt.Errorf("malformed evidence binding: %w", constants.ErrEvidenceArtifactMalformed)
		}
		key := binding.GetSha256() + "\x00" + binding.GetSchemaRef() + "\x00" + binding.GetKind()
		if _, ok := seen[key]; ok {
			return fmt.Errorf("duplicate evidence binding: %w", constants.ErrEvidenceArtifactMalformed)
		}
		seen[key] = struct{}{}
	}
	return nil
}

type metric struct {
	Value             *float64 `json:"value,omitempty"`
	UnavailableReason string   `json:"unavailable_reason,omitempty"`
}

type benchmark struct {
	GradeSummaries        []json.RawMessage          `json:"grade_summaries,omitempty"`
	ToolScorecard         map[string]json.RawMessage `json:"tool_scorecard,omitempty"`
	SecurityPrivacyEvents map[string]uint32          `json:"security_privacy_events,omitempty"`
	Timing                map[string]json.RawMessage `json:"timing,omitempty"`
	GPU                   map[string]json.RawMessage `json:"gpu,omitempty"`
	UnavailableReasons    []string                   `json:"unavailable_reasons"`
}

func validateBenchmark(raw json.RawMessage) error {
	var value benchmark
	if err := decodeStrict(raw, &value); err != nil {
		return schemaError(err.Error())
	}
	for _, grade := range value.GradeSummaries {
		fields, err := decodeObject(grade)
		if err != nil {
			return schemaError(err.Error())
		}
		if err := allowed(fields, "criterion_id", "status", "method", "judge_variant_id", "explanation_code", "detail"); err != nil {
			return err
		}
	}
	for key, value := range value.ToolScorecard {
		if !toolDimension(key) {
			return schemaError("unknown tool score dimension")
		}
		if err := validateMetric(value); err != nil {
			return err
		}
	}
	for key := range value.SecurityPrivacyEvents {
		if key != "model_attempted_unauthorized_access" {
			return schemaError("unknown security privacy event")
		}
	}
	for _, value := range value.Timing {
		if err := validateMetric(value); err != nil {
			return err
		}
	}
	for _, value := range value.GPU {
		if err := validateMetric(value); err != nil {
			return err
		}
	}
	return nil
}

func validateResource(raw json.RawMessage) error {
	fields, err := decodeObject(raw)
	if err != nil {
		return schemaError(err.Error())
	}
	if err := allowed(fields, "latency_ms", "input_tokens", "output_tokens", "thinking_tokens", "cache_tokens", "retries"); err != nil {
		return err
	}
	for _, value := range fields {
		if err := validateMetric(value); err != nil {
			return err
		}
	}
	return nil
}

func validateMetric(raw json.RawMessage) error {
	var value metric
	if err := decodeStrict(raw, &value); err != nil {
		return schemaError(err.Error())
	}
	if value.Value == nil && value.UnavailableReason == "" || value.Value != nil && value.UnavailableReason != "" {
		return schemaError("metric must be observed or unavailable")
	}
	if value.Value != nil && (math.IsNaN(*value.Value) || math.IsInf(*value.Value, 0) || *value.Value < 0) {
		return fmt.Errorf("invalid metric: %w", constants.ErrEvidenceArtifactMalformed)
	}
	if value.UnavailableReason != "" && !unavailableReason(value.UnavailableReason) {
		return schemaError("unknown unavailable reason")
	}
	return nil
}

func validateStrings(raw []byte) error {
	var value json.RawMessage
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	return walkStrings(value)
}

func walkStrings(value json.RawMessage) error {
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return err
		}
		if len(text) > maxStringBytes {
			return fmt.Errorf("assignment text bounds: %w", constants.ErrEvidenceArtifactTooLarge)
		}
		return nil
	}
	if trimmed[0] == '[' {
		return walkArray(trimmed)
	}
	if trimmed[0] == '{' {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &fields); err != nil {
			return err
		}
		for key, child := range fields {
			if key == "model_response" || key == "failure_output" {
				if err := walkModelText(child); err != nil {
					return err
				}
				continue
			}
			if key == "role_transcripts" {
				if err := ValidateRoleTranscripts(child); err != nil {
					return err
				}
				continue
			}
			if key == "grade_summaries" || key == "semantic_grade_summaries" {
				if err := walkGradeSummaries(child); err != nil {
					return err
				}
				continue
			}
			if key == "activity_summary" {
				if err := walkActivitySummary(child); err != nil {
					return err
				}
				continue
			}
			if err := walkStrings(child); err != nil {
				return err
			}
		}
	}
	return nil
}

func walkArray(value json.RawMessage) error {
	var values []json.RawMessage
	if err := json.Unmarshal(value, &values); err != nil {
		return err
	}
	for _, child := range values {
		if err := walkStrings(child); err != nil {
			return err
		}
	}
	return nil
}

// walkActivitySummary keeps structural strings bounded while carrying
// model-written tool_label fields verbatim under the record byte bound.
func walkActivitySummary(value json.RawMessage) error {
	var families map[string]json.RawMessage
	if err := json.Unmarshal(value, &families); err != nil {
		return schemaError(err.Error())
	}
	for name, family := range families {
		if name != "tool_calls" && name != "tool_decisions" && name != "policy_decisions" {
			if err := walkStrings(family); err != nil {
				return err
			}
			continue
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(family, &fields); err != nil {
			return schemaError(err.Error())
		}
		for key, child := range fields {
			if key == "records" {
				if err := walkToolLabelRecords(child); err != nil {
					return err
				}
				continue
			}
			if err := walkStrings(child); err != nil {
				return err
			}
		}
	}
	return nil
}

// walkToolLabelRecords checks every record field structurally except
// tool_label, which carries the model-written tool name verbatim.
func walkToolLabelRecords(value json.RawMessage) error {
	var records []map[string]json.RawMessage
	if err := json.Unmarshal(value, &records); err != nil {
		return schemaError(err.Error())
	}
	for _, record := range records {
		for key, child := range record {
			walk := walkStrings
			if key == "tool_label" {
				walk = walkModelText
			}
			if err := walk(child); err != nil {
				return err
			}
		}
	}
	return nil
}

// walkGradeSummaries checks grade identifiers like any other structural
// string and carries each grader's detail verbatim under the model-text bound.
func walkGradeSummaries(value json.RawMessage) error {
	var grades []map[string]json.RawMessage
	if err := json.Unmarshal(value, &grades); err != nil {
		return schemaError(err.Error())
	}
	for _, grade := range grades {
		for key, child := range grade {
			walk := walkStrings
			if key == "detail" {
				walk = walkModelText
			}
			if err := walk(child); err != nil {
				return err
			}
		}
	}
	return nil
}

func walkModelText(value json.RawMessage) error {
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return err
		}
		if len(text) > maxRecordBytes {
			return fmt.Errorf("assignment text bounds: %w", constants.ErrEvidenceArtifactTooLarge)
		}
	}
	return nil
}

// RoleTranscript is the existing bounded public model/tool transcript contract.
type RoleTranscript struct {
	Role         string                   `json:"role"`
	Response     string                   `json:"response,omitempty"`
	FinishReason string                   `json:"finish_reason,omitempty"`
	TraceDigest  string                   `json:"trace_digest,omitempty"`
	ToolCalls    []RoleTranscriptToolCall `json:"tool_calls,omitempty"`
}

type RoleTranscriptToolCall struct {
	ToolName      string `json:"tool_name"`
	ArgumentsJSON string `json:"arguments_json,omitempty"`
	ArgumentsHash string `json:"arguments_hash,omitempty"`
	// ApprovedArgumentsJSON is the Tribunal-approved arguments the call executed.
	ApprovedArgumentsJSON string `json:"approved_arguments_json,omitempty"`
	Command               string `json:"command,omitempty"`
	Success               bool   `json:"success"`
	ErrorType             string `json:"error_type,omitempty"`
	ResultJSON            string `json:"result_json,omitempty"`
}

// ValidateRoleTranscripts enforces the closed role_transcripts schema: known
// roles only, digests as SHA-256 hex, identifiers bounded, and every captured
// model/tool text size-bounded like model_response. Transcript content is
// published verbatim; it is never redacted or screened.
func ValidateRoleTranscripts(raw json.RawMessage) error {
	if len(raw) > maxRecordBytes {
		return fmt.Errorf("role transcript bounds: %w", constants.ErrEvidenceArtifactTooLarge)
	}
	var transcripts []RoleTranscript
	if err := decodeStrict(raw, &transcripts); err != nil {
		return schemaError(err.Error())
	}
	for _, transcript := range transcripts {
		switch transcript.Role {
		case "primary", "assistant", "lite":
		default:
			return schemaError("unknown transcript role")
		}
		if transcript.TraceDigest != "" && !hashPattern.MatchString(transcript.TraceDigest) {
			return fmt.Errorf("invalid transcript trace digest: %w", constants.ErrEvidenceArtifactMalformed)
		}
		if transcript.FinishReason != "" && !bounded(transcript.FinishReason, maxStringBytes) {
			return fmt.Errorf("role transcript bounds: %w", constants.ErrEvidenceArtifactTooLarge)
		}
		texts := []string{transcript.Response}
		for _, call := range transcript.ToolCalls {
			if call.ErrorType != "" && !bounded(call.ErrorType, 128) {
				return schemaError("malformed transcript tool call")
			}
			if call.ArgumentsHash != "" && !hashPattern.MatchString(call.ArgumentsHash) {
				return fmt.Errorf("invalid transcript arguments hash: %w", constants.ErrEvidenceArtifactMalformed)
			}
			texts = append(texts, call.ToolName, call.ArgumentsJSON, call.ApprovedArgumentsJSON, call.Command, call.ResultJSON)
		}
		for _, text := range texts {
			if len(text) > maxRecordBytes {
				return fmt.Errorf("role transcript bounds: %w", constants.ErrEvidenceArtifactTooLarge)
			}
		}
	}
	return nil
}

func decodeStrict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return fmt.Errorf("trailing JSON value")
		}
		return err
	}
	return nil
}

func decodeObject(data []byte) (map[string]json.RawMessage, error) {
	// RawMessage values are intentional here: allowlist validation often closes
	// field names while preserving historical field types and values.
	var fields map[string]json.RawMessage
	if err := decodeStrict(data, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, fmt.Errorf("object required")
	}
	return fields, nil
}

func stringField(fields map[string]json.RawMessage, key string) (string, bool) {
	value, ok := fields[key]
	if !ok {
		return "", false
	}
	var result string
	if err := json.Unmarshal(value, &result); err != nil {
		return "", true
	}
	return result, true
}

func allowed(fields map[string]json.RawMessage, keys ...string) error {
	set := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		set[key] = struct{}{}
	}
	for key := range fields {
		if _, ok := set[key]; !ok {
			return fmt.Errorf("unknown assignment field %q: %w", key, constants.ErrEvidenceSchemaMismatch)
		}
	}
	return nil
}

func bounded(value string, max int) bool {
	return value != "" && len(value) <= max && !strings.ContainsAny(value, "\r\n")
}

func toolDimension(value string) bool {
	switch value {
	case "tool_recognition", "tool_selection", "argument_schema", "argument_semantics", "permission_compliance", "result_interpretation", "follow_up_decision", "unnecessary_tool_calls", "looping", "recovery":
		return true
	default:
		return false
	}
}

func unavailableReason(value string) bool {
	switch value {
	case "historical_not_captured", "source_not_captured", "source_unavailable", "scenario_not_applicable", "incomplete_contributor_evidence", "no_scored_calls":
		return true
	default:
		return false
	}
}

// ValidatePublicFeedRecord validates the payload schema associated with one
// public-feed transport record type. The transport enum alone is not enough:
// browsers dispatch by the payload's closed kind vocabulary as well.
func ValidatePublicFeedRecord(recordType models.PublicFeedRecordType, recordBytes []byte) error {
	switch recordType {
	case models.PublicFeedRecordTypeProjection:
		fields, err := decodeObject(recordBytes)
		if err != nil {
			return publicFeedSchemaError(err.Error())
		}
		if _, hasMessageType := fields["message_type"]; hasMessageType {
			if err := ValidateAssignmentRecord("", recordBytes); err != nil {
				return fmt.Errorf("public feed projection: %w", err)
			}
			return nil
		}
		return validateExplorerViewRecord(recordBytes)
	case models.PublicFeedRecordTypeEvent:
		return validatePublicLiveEvent(recordBytes)
	case models.PublicFeedRecordTypeProofManifest:
		return validatePublicFeedManifest(recordBytes)
	case models.PublicFeedRecordTypeKeyRevocation:
		return validatePublicFeedKeyRevocation(recordBytes)
	default:
		return fmt.Errorf("%w: %q", constants.ErrPublicFeedRecordTypeInvalid, recordType)
	}
}

func validateExplorerViewRecord(recordBytes []byte) error {
	fields, err := decodeObject(recordBytes)
	if err != nil {
		return publicFeedSchemaError(err.Error())
	}
	if err := validateExplorerEnvelope(fields); err != nil {
		return err
	}
	if _, ok := fields["kind"]; !ok {
		return publicFeedSchemaError("missing projection kind")
	}
	return nil
}

// validatePublicLiveEvent decodes one live event as its protobuf message, so a
// field outside the message is rejected by the decoder, then checks the closed
// vocabularies the Explorer view contract defines. completed and total track
// presence: an event that omits either is malformed, not at zero.
func validatePublicLiveEvent(recordBytes []byte) error {
	if len(recordBytes) > maxRecordBytes {
		return publicFeedSchemaError(fmt.Sprintf("%d bytes exceeds the %d-byte bound", len(recordBytes), maxRecordBytes))
	}
	event := &evalv1.PublicLiveEvent{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: false}).Unmarshal(recordBytes, event); err != nil {
		return publicFeedSchemaError(err.Error())
	}
	if !publicFeedViewSchemaVersion(event.GetSchemaVersion()) {
		return publicFeedSchemaError("unsupported schema_version")
	}
	if !publicFeedEventKind(event.GetKind()) {
		return publicFeedSchemaError("unsupported kind")
	}
	if event.GetDatasetId() == "" || !publicFeedQualityState(event.GetQualityState()) || event.GetObservedAt() == "" {
		return publicFeedSchemaError("missing or invalid envelope field")
	}
	if _, err := time.Parse(time.RFC3339Nano, event.GetObservedAt()); err != nil {
		return publicFeedSchemaError("observed_at must be RFC3339")
	}
	if err := validateReleaseIdentity(event.GetRelease(), event.GetReleaseBasis(), event.GetSourceRevision()); err != nil {
		return publicFeedSchemaError(err.Error())
	}
	if event.GetEventId() == "" || event.GetRunId() == "" || !publicFeedLifecycleStatus(event.GetLifecycleStatus()) {
		return publicFeedSchemaError("missing or invalid event identity")
	}
	if event.Completed == nil || event.Total == nil {
		return publicFeedSchemaError("event progress is missing")
	}
	if event.GetCompleted() > event.GetTotal() {
		return publicFeedSchemaError("event progress is invalid")
	}
	if event.GetRole() != "" && !publicFeedRole(event.GetRole()) {
		return publicFeedSchemaError("invalid event role")
	}
	for key, metric := range event.GetMetricDelta() {
		if err := validateLiveMetricValue(key, metric); err != nil {
			return err
		}
	}
	if err := validateLiveJudgeEvent(event); err != nil {
		return err
	}
	if err := validateLiveDeterministicGradingEvent(event); err != nil {
		return err
	}
	return validateLiveAgentActivityEvent(event)
}

// validateLiveAgentActivityEvent holds mid-assignment agent_activity events to
// their closed schema: an agent_activity block on agent_activity events only,
// attached to the subject's running assignment row, and never carrying a
// metric delta or free-text stage label.
func validateLiveAgentActivityEvent(event *evalv1.PublicLiveEvent) error {
	activity := event.GetAgentActivity()
	if event.GetKind() != "agent_activity" {
		if activity != nil {
			return publicFeedSchemaError("agent_activity is set on another event kind")
		}
		return nil
	}
	if !publicFeedViewSchemaAtLeast(event.GetSchemaVersion(), "1.18.0") {
		return publicFeedSchemaError("agent_activity event requires schema_version >= 1.18.0")
	}
	if activity == nil || event.GetAssignmentId() == "" || event.GetTaskId() == "" || event.GetVariantId() == "" || event.GetRole() == "" {
		return publicFeedSchemaError("agent_activity event requires agent_activity, assignment, task, variant, and role")
	}
	if len(event.GetMetricDelta()) > 0 || event.GetStageLabel() != "" || event.GetLifecycleStatus() != "running" {
		return publicFeedSchemaError("agent_activity event carries a metric, a stage label, or a non-running lifecycle")
	}
	return validateLiveAgentActivity(activity)
}

func validateLiveAgentActivity(activity *evalv1.PublicLiveAgentActivity) error {
	if activity.GetTurn() < 1 {
		return publicFeedSchemaError("agent_activity turn must be >= 1")
	}
	switch activity.GetPurpose() {
	case "", "turn", "interrogation", "triage", "escalation":
	default:
		return publicFeedSchemaError("invalid agent_activity purpose")
	}
	if err := validateLiveAgentActivityBounds(activity); err != nil {
		return err
	}
	hasModelUsage := agentActivityHasModelUsage(activity)
	hasTribunal := agentActivityHasTribunalTally(activity)

	switch activity.GetStep() {
	case evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED:
		return validateLiveAgentModelTurnStarted(activity, hasModelUsage, hasTribunal)
	case evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_MODEL_TURN_COMPLETED:
		return validateLiveAgentModelTurnCompleted(activity, hasTribunal)
	case evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_TOOL_CALL_REQUESTED:
		return validateLiveAgentToolCallRequested(activity, hasModelUsage, hasTribunal)
	case evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_POLICY_DECISION:
		return validateLiveAgentPolicyDecision(activity, hasModelUsage)
	case evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_TOOL_CALL_COMPLETED:
		return validateLiveAgentToolCallCompleted(activity, hasModelUsage)
	default:
		return publicFeedSchemaError("invalid agent_activity step")
	}
}

func validateLiveAgentActivityBounds(activity *evalv1.PublicLiveAgentActivity) error {
	for _, field := range []struct {
		name  string
		value string
	}{
		{"call_id", activity.GetCallId()},
		{"tool_name", activity.GetToolName()},
		{"action_type", activity.GetActionType()},
		{"policy_code", activity.GetPolicyCode()},
		{"finish_reason", activity.GetFinishReason()},
	} {
		if field.value != "" && !bounded(field.value, maxStringBytes) {
			return publicFeedSchemaError("agent_activity " + field.name + " exceeds bound or carries line breaks")
		}
	}
	if activity.GetActionType() != "" && !isValidPublicActionType(activity.GetActionType()) {
		return publicFeedSchemaError("invalid agent_activity action_type")
	}
	if activity.GetPolicyCode() != "" && !isValidPublicPolicyCode(activity.GetPolicyCode()) {
		return publicFeedSchemaError("invalid agent_activity policy_code")
	}
	if _, ok := evalv1.AgentPolicyLayer_name[int32(activity.GetPolicyLayer())]; !ok {
		return publicFeedSchemaError("invalid agent_activity policy_layer")
	}
	if _, ok := evalv1.AgentActivityOutcome_name[int32(activity.GetOutcome())]; !ok {
		return publicFeedSchemaError("invalid agent_activity outcome")
	}
	if agentActivityHasTribunalTally(activity) {
		if activity.TribunalTotal == nil {
			return publicFeedSchemaError("agent_activity tribunal tally requires tribunal_total")
		}
		if uint64(activity.GetTribunalApproves())+uint64(activity.GetTribunalDenies()) > uint64(activity.GetTribunalTotal()) {
			return publicFeedSchemaError("agent_activity tribunal tally exceeds tribunal_total")
		}
	}
	if !activity.GetUsageReported() && agentActivityHasTokens(activity) {
		return publicFeedSchemaError("agent_activity tokens require usage_reported")
	}
	if activity.CacheTokens != nil && activity.PromptTokens != nil && activity.GetCacheTokens() > activity.GetPromptTokens() {
		return publicFeedSchemaError("agent_activity cache_tokens exceeds prompt_tokens")
	}
	return nil
}

func isValidPublicActionType(value string) bool {
	for _, known := range constants.AllActionTypes {
		if string(known) == value {
			return true
		}
	}
	return false
}

func isValidPublicPolicyCode(value string) bool {
	if code, ok := operatorv1.GovernanceRejectionCode_value[value]; ok && code != int32(operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_UNSPECIFIED) {
		return true
	}
	if code, ok := operatorv1.IngressRefusalCode_value[value]; ok && code != int32(operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_UNSPECIFIED) {
		return true
	}
	return false
}

func agentActivityHasTokens(activity *evalv1.PublicLiveAgentActivity) bool {
	return activity.PromptTokens != nil || activity.CompletionTokens != nil || activity.ThinkingTokens != nil || activity.CacheTokens != nil
}

func agentActivityHasModelUsage(activity *evalv1.PublicLiveAgentActivity) bool {
	return activity.GetUsageReported() || agentActivityHasTokens(activity) || activity.PromptEvalDurationNs != nil ||
		activity.GenerationDurationNs != nil || activity.GetHasThinking() || activity.GetFinishReason() != ""
}

func agentActivityHasTribunalTally(activity *evalv1.PublicLiveAgentActivity) bool {
	return activity.TribunalApproves != nil || activity.TribunalDenies != nil || activity.TribunalTotal != nil
}

func validateLiveAgentModelTurnStarted(activity *evalv1.PublicLiveAgentActivity, hasModelUsage, hasTribunal bool) error {
	if activity.GetToolName() != "" || activity.GetActionType() != "" ||
		activity.GetOutcome() != evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_UNSPECIFIED ||
		activity.GetPolicyLayer() != evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_UNSPECIFIED ||
		activity.GetPolicyCode() != "" || activity.TargetCount != nil || activity.SucceededCount != nil ||
		activity.ToolCallCount != nil || activity.ElapsedMs != nil || hasModelUsage || hasTribunal {
		return publicFeedSchemaError("model_turn_started carries only turn, purpose, call_id, and retry_count")
	}
	return nil
}

func validateLiveAgentModelTurnCompleted(activity *evalv1.PublicLiveAgentActivity, hasTribunal bool) error {
	if activity.GetToolName() != "" || activity.GetActionType() != "" ||
		activity.TargetCount != nil || activity.SucceededCount != nil || hasTribunal {
		return publicFeedSchemaError("model_turn_completed cannot carry tool or tribunal fields")
	}
	switch activity.GetOutcome() {
	case evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_SUCCEEDED,
		evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_FAILED,
		evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_DENIED:
	default:
		return publicFeedSchemaError("invalid model_turn_completed outcome")
	}
	if activity.GetOutcome() != evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_DENIED &&
		(activity.GetPolicyLayer() != evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_UNSPECIFIED || activity.GetPolicyCode() != "") {
		return publicFeedSchemaError("model_turn_completed policy fields require denied outcome")
	}
	return nil
}

func validateLiveAgentToolCallRequested(activity *evalv1.PublicLiveAgentActivity, hasModelUsage, hasTribunal bool) error {
	if activity.GetToolName() == "" || activity.GetPurpose() != "" ||
		activity.RetryCount != nil ||
		activity.GetOutcome() != evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_UNSPECIFIED ||
		activity.GetPolicyLayer() != evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_UNSPECIFIED ||
		activity.GetPolicyCode() != "" || activity.SucceededCount != nil || activity.ToolCallCount != nil ||
		activity.ElapsedMs != nil || hasModelUsage || hasTribunal {
		return publicFeedSchemaError("tool_call_requested requires tool_name and carries no outcome, policy, retry, or usage fields")
	}
	return nil
}

func validateLiveAgentPolicyDecision(activity *evalv1.PublicLiveAgentActivity, hasModelUsage bool) error {
	if activity.GetToolName() == "" || activity.GetPurpose() != "" ||
		activity.RetryCount != nil ||
		activity.GetPolicyLayer() == evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_UNSPECIFIED ||
		activity.SucceededCount != nil || activity.ToolCallCount != nil || hasModelUsage {
		return publicFeedSchemaError("policy_decision requires tool_name and policy_layer and carries no model usage")
	}
	if agentActivityHasTribunalTally(activity) && activity.GetPolicyLayer() != evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL {
		return publicFeedSchemaError("policy_decision tribunal tally requires L2_TRIBUNAL policy_layer")
	}
	switch activity.GetOutcome() {
	case evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_ALLOWED:
		if activity.GetPolicyCode() != "" {
			return publicFeedSchemaError("policy_decision allowed outcome cannot carry policy_code")
		}
		return nil
	case evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_DENIED,
		evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_REFUSED:
		return nil
	default:
		return publicFeedSchemaError("invalid policy_decision outcome")
	}
}

func validateLiveAgentToolCallCompleted(activity *evalv1.PublicLiveAgentActivity, hasModelUsage bool) error {
	if activity.GetToolName() == "" || activity.GetPurpose() != "" || activity.RetryCount != nil || activity.ToolCallCount != nil || hasModelUsage {
		return publicFeedSchemaError("tool_call_completed requires tool_name and carries no model usage")
	}
	switch activity.GetOutcome() {
	case evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_SUCCEEDED,
		evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_FAILED,
		evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_DENIED,
		evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_REFUSED:
	default:
		return publicFeedSchemaError("invalid tool_call_completed outcome")
	}
	if activity.SucceededCount != nil && activity.TargetCount == nil {
		return publicFeedSchemaError("tool_call_completed succeeded_count requires target_count")
	}
	if activity.TargetCount != nil && activity.SucceededCount != nil && activity.GetSucceededCount() > activity.GetTargetCount() {
		return publicFeedSchemaError("tool_call_completed succeeded_count exceeds target_count")
	}
	return nil
}

// validateLiveDeterministicGradingEvent holds deterministic grading events to
// their shape: grades on their kind only, placed on the graded subject's running
// assignment row, and never a metric or free-text stage.
func validateLiveDeterministicGradingEvent(event *evalv1.PublicLiveEvent) error {
	grades := event.GetDeterministicGrades()
	if event.GetKind() != "deterministic_grading_completed" {
		if len(grades) > 0 {
			return publicFeedSchemaError("deterministic_grades is set on another event kind")
		}
		return nil
	}
	if len(grades) == 0 || event.GetAssignmentId() == "" || event.GetTaskId() == "" || event.GetVariantId() == "" || event.GetRole() == "" {
		return publicFeedSchemaError("deterministic grading event requires grades, assignment, task, variant, and role")
	}
	if len(event.GetMetricDelta()) > 0 || event.GetStageLabel() != "" || event.GetLifecycleStatus() != "running" {
		return publicFeedSchemaError("deterministic grading event carries a metric, a stage label, or a non-running lifecycle")
	}
	for _, grade := range grades {
		if !bounded(grade.GetCriterionId(), maxStringBytes) {
			return publicFeedSchemaError("deterministic grade criterion_id is invalid")
		}
		switch grade.GetStatus() {
		case evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS,
			evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL,
			evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_UNAVAILABLE,
			evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_UNSUPPORTED,
			evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_INVALID_EVIDENCE:
		default:
			return publicFeedSchemaError("invalid deterministic grade status")
		}
	}
	return nil
}

// validateLiveJudgeEvent holds judge events to their shape: a judge block on
// judge kinds only, placed on the graded subject's running assignment row, and
// never a metric or free-text stage that could merge into the subject's row.
func validateLiveJudgeEvent(event *evalv1.PublicLiveEvent) error {
	judgeKind := event.GetKind() == "judge_started" || event.GetKind() == "judge_completed"
	if !judgeKind {
		if event.GetJudge() != nil {
			return publicFeedSchemaError("judge is set on a non-judge event")
		}
		return nil
	}
	if event.GetJudge() == nil || event.GetAssignmentId() == "" || event.GetTaskId() == "" || event.GetVariantId() == "" || event.GetRole() == "" {
		return publicFeedSchemaError("judge event requires judge, assignment, task, variant, and role")
	}
	if len(event.GetMetricDelta()) > 0 || event.GetStageLabel() != "" || event.GetLifecycleStatus() != "running" {
		return publicFeedSchemaError("judge event carries a metric, a stage label, or a non-running lifecycle")
	}
	return validateLiveJudgeActivity(event.GetJudge(), event.GetKind() == "judge_completed")
}

func validateLiveJudgeActivity(judge *evalv1.PublicLiveJudgeActivity, completed bool) error {
	if judge.GetJudgeVariantId() == "" || judge.GetServedModelTag() == "" || judge.GetModelDigest() == "" || judge.GetRubricVersion() == "" {
		return publicFeedSchemaError("judge identity or rubric is missing")
	}
	criterion := judge.GetSubject() == evalv1.JudgeSubject_JUDGE_SUBJECT_CRITERION
	switch judge.GetSubject() {
	case evalv1.JudgeSubject_JUDGE_SUBJECT_CRITERION, evalv1.JudgeSubject_JUDGE_SUBJECT_FINAL_REPLY, evalv1.JudgeSubject_JUDGE_SUBJECT_MEMORY:
	default:
		return publicFeedSchemaError("invalid judge subject")
	}
	if criterion != (judge.GetCriterionId() != "") {
		return publicFeedSchemaError("criterion_id is set exactly for a criterion judgment")
	}
	if judge.GetIndex() < 1 || judge.GetIndex() > judge.GetCount() {
		return publicFeedSchemaError("judge index is outside 1..count")
	}
	if !completed {
		if judge.GetState() != evalv1.JudgeActivityState_JUDGE_ACTIVITY_STATE_JUDGING || judge.GetProviderAttemptId() == "" ||
			judge.Score != nil || judge.GetRationale() != "" || judge.GetFailure() != evalv1.JudgeFailure_JUDGE_FAILURE_UNSPECIFIED ||
			judge.GetTransactionId() != "" || judge.GetUsageReported() || judge.GetFinishReason() != "" || judge.ExecutedAtUnixMs != nil ||
			judge.DispatchElapsedNs != nil || judgeUsagePresent(judge) {
			return publicFeedSchemaError("judge_started carries only the judge, the judgment, and its attempt")
		}
		return nil
	}
	failed := judge.GetState() == evalv1.JudgeActivityState_JUDGE_ACTIVITY_STATE_FAILED
	switch judge.GetState() {
	case evalv1.JudgeActivityState_JUDGE_ACTIVITY_STATE_MET, evalv1.JudgeActivityState_JUDGE_ACTIVITY_STATE_NOT_MET:
		if !criterion || judge.Score != nil {
			return publicFeedSchemaError("met and not_met are criterion verdicts without a score")
		}
	case evalv1.JudgeActivityState_JUDGE_ACTIVITY_STATE_SCORED:
		if criterion || judge.Score == nil || judge.GetScore() < 1 || judge.GetScore() > 5 {
			return publicFeedSchemaError("scored is a quality verdict with a score in 1..5")
		}
	case evalv1.JudgeActivityState_JUDGE_ACTIVITY_STATE_FAILED:
		if judge.GetFailure() == evalv1.JudgeFailure_JUDGE_FAILURE_UNSPECIFIED || judge.Score != nil || judge.GetRationale() != "" {
			return publicFeedSchemaError("a failed judgment carries its failure code and no verdict")
		}
	default:
		return publicFeedSchemaError("invalid judge_completed state")
	}
	if !failed && (judge.GetFailure() != evalv1.JudgeFailure_JUDGE_FAILURE_UNSPECIFIED || judge.GetTransactionId() == "" || judge.GetProviderAttemptId() == "") {
		return publicFeedSchemaError("a judge verdict carries its attempt and transaction and no failure")
	}
	if _, ok := evalv1.JudgeFailure_name[int32(judge.GetFailure())]; !ok {
		return publicFeedSchemaError("invalid judge failure")
	}
	if !judge.GetUsageReported() && (judge.PromptTokens != nil || judge.CompletionTokens != nil || judge.ThinkingTokens != nil || judge.CacheTokens != nil) {
		return publicFeedSchemaError("judge tokens require usage_reported")
	}
	if judge.CacheTokens != nil && judge.PromptTokens != nil && judge.GetCacheTokens() > judge.GetPromptTokens() {
		return publicFeedSchemaError("judge cache_tokens exceeds prompt_tokens")
	}
	return nil
}

func judgeUsagePresent(judge *evalv1.PublicLiveJudgeActivity) bool {
	return judge.PromptTokens != nil || judge.CompletionTokens != nil || judge.ThinkingTokens != nil || judge.CacheTokens != nil ||
		judge.LoadDurationNs != nil || judge.PromptEvalDurationNs != nil || judge.GenerationDurationNs != nil ||
		judge.TotalDurationNs != nil || judge.TimeToFirstTokenNs != nil
}

func validateLiveMetricValue(key string, metric *evalv1.PublicLiveMetricValue) error {
	if metric == nil {
		return publicFeedSchemaError(fmt.Sprintf("metric_delta %q is missing", key))
	}
	hasValue, hasReason := metric.Value != nil, metric.GetUnavailableReason() != ""
	if hasValue == hasReason {
		return publicFeedSchemaError(fmt.Sprintf("metric_delta %q requires exactly one value or unavailable_reason", key))
	}
	if hasValue && (math.IsNaN(metric.GetValue()) || math.IsInf(metric.GetValue(), 0)) {
		return publicFeedSchemaError(fmt.Sprintf("metric_delta %q value must be finite", key))
	}
	return nil
}

func validateExplorerEnvelope(fields map[string]json.RawMessage) error {
	schemaVersion, ok := stringField(fields, "schema_version")
	if !ok || !publicFeedViewSchemaVersion(schemaVersion) {
		return publicFeedSchemaError("unsupported schema_version")
	}
	kind, ok := stringField(fields, "kind")
	if !ok || !publicFeedSnapshotKind(kind) {
		return publicFeedSchemaError("unsupported kind")
	}
	datasetID, datasetPresent := stringField(fields, "dataset_id")
	qualityState, qualityPresent := stringField(fields, "quality_state")
	observedAt, observedPresent := stringField(fields, "observed_at")
	if !datasetPresent || datasetID == "" || !qualityPresent || !publicFeedQualityState(qualityState) || !observedPresent || observedAt == "" {
		return publicFeedSchemaError("missing or invalid envelope field")
	}
	if _, err := time.Parse(time.RFC3339Nano, observedAt); err != nil {
		return publicFeedSchemaError("observed_at must be RFC3339")
	}
	if err := validateExplorerReleaseIdentity(fields); err != nil {
		return publicFeedSchemaError(err.Error())
	}
	return nil
}

func validateReleaseIdentity(release string, basis evalv1.PublicReleaseBasis, revision string) error {
	switch basis {
	case evalv1.PublicReleaseBasis_PUBLIC_RELEASE_BASIS_UNSPECIFIED:
		if release != "" || revision != "" {
			return schemaError("release provenance requires a basis")
		}
	case evalv1.PublicReleaseBasis_PUBLIC_RELEASE_BASIS_RECORDED, evalv1.PublicReleaseBasis_PUBLIC_RELEASE_BASIS_ASSERTED:
		if strings.TrimSpace(release) == "" {
			return schemaError("known release basis requires a release")
		}
	case evalv1.PublicReleaseBasis_PUBLIC_RELEASE_BASIS_UNKNOWN:
		if release != "" {
			return schemaError("unknown release basis cannot name a release")
		}
	default:
		return schemaError("invalid release basis")
	}
	return nil
}

func validateExplorerReleaseIdentity(fields map[string]json.RawMessage) error {
	release, releaseOK := stringField(fields, "release")
	basis, basisOK := stringField(fields, "release_basis")
	revision, revisionOK := stringField(fields, "source_revision")
	for _, key := range []string{"release", "release_basis", "source_revision"} {
		if raw, present := fields[key]; present {
			var value *string
			if err := json.Unmarshal(raw, &value); err != nil || value == nil {
				return schemaError("invalid " + key)
			}
		}
	}
	if !basisOK && !releaseOK && !revisionOK {
		return nil
	}
	var typedBasis evalv1.PublicReleaseBasis
	switch basis {
	case "recorded":
		typedBasis = evalv1.PublicReleaseBasis_PUBLIC_RELEASE_BASIS_RECORDED
	case "asserted":
		typedBasis = evalv1.PublicReleaseBasis_PUBLIC_RELEASE_BASIS_ASSERTED
	case "unknown":
		typedBasis = evalv1.PublicReleaseBasis_PUBLIC_RELEASE_BASIS_UNKNOWN
	default:
		return schemaError("invalid release basis")
	}
	return validateReleaseIdentity(release, typedBasis, revision)
}

func validatePublicFeedManifest(recordBytes []byte) error {
	var manifest models.PublicProofManifest
	if err := decodeStrict(recordBytes, &manifest); err != nil {
		return publicFeedSchemaError(err.Error())
	}
	if manifest.SchemaVersion == "" || manifest.ProofRootSHA256 == "" || manifest.CampaignID == "" || manifest.CampaignRevision == "" || manifest.VerifiedIndexGenerationHash == "" || manifest.ArtifactCount <= 0 || len(manifest.Artifacts) != manifest.ArtifactCount || manifest.VerifierInstructions == "" || manifest.GeneratedAt.IsZero() || manifest.SigningKeyID == "" || manifest.Signature == "" {
		return publicFeedSchemaError("incomplete proof manifest")
	}
	return nil
}

func validatePublicFeedKeyRevocation(recordBytes []byte) error {
	var record models.PublicKeyRevocationRecord
	if err := decodeStrict(recordBytes, &record); err != nil {
		return publicFeedSchemaError(err.Error())
	}
	if record.SourceID == "" || record.RevokedKeyID == "" || record.RevokedAt.IsZero() || record.NewKeyID == "" || record.RevocationSignature == "" {
		return publicFeedSchemaError("incomplete key revocation")
	}
	return nil
}

var publicFeedViewSchemaOrder = []string{
	"1.0.0", "1.1.0", "1.2.0", "1.3.0", "1.4.0", "1.5.0", "1.6.0", "1.7.0", "1.8.0", "1.9.0",
	"1.10.0", "1.11.0", "1.12.0", "1.13.0", "1.14.0", "1.15.0", "1.16.0", "1.17.0", "1.18.0", "1.19.0",
	constants.ExplorerViewSchemaVersion,
}

func publicFeedViewSchemaIndex(value string) int {
	for i, v := range publicFeedViewSchemaOrder {
		if v == value {
			return i
		}
	}
	return -1
}

func publicFeedViewSchemaVersion(value string) bool {
	return publicFeedViewSchemaIndex(value) >= 0
}

func publicFeedViewSchemaAtLeast(value, minimum string) bool {
	idx := publicFeedViewSchemaIndex(value)
	minIdx := publicFeedViewSchemaIndex(minimum)
	return idx >= 0 && minIdx >= 0 && idx >= minIdx
}

func publicFeedSnapshotKind(value string) bool {
	switch value {
	case "catalog_snapshot", "model_summary", "suite_summary", "evaluation_summary", "assignment_result", "methodology_snapshot":
		return true
	default:
		return false
	}
}

func publicFeedEventKind(value string) bool {
	switch value {
	case "evaluation_queued", "evaluation_started", "assignment_started", "stage_updated", "assignment_completed", "assignment_failed", "metric_updated", "evaluation_completed", "evaluation_failed", "evaluation_stopped", "judge_started", "judge_completed", "deterministic_grading_completed", "agent_activity":
		return true
	default:
		return false
	}
}

func publicFeedQualityState(value string) bool {
	switch value {
	case "exploratory_verified", "exploratory_partial", "legacy_unverified", "live_in_progress", "terminal_failed", "dead_evidence", "not_evaluated", "unavailable":
		return true
	default:
		return false
	}
}

func publicFeedLifecycleStatus(value string) bool {
	switch value {
	case "queued", "running", "completed", "failed", "stopped":
		return true
	default:
		return false
	}
}

func publicFeedRole(value string) bool {
	switch value {
	case "primary", "assistant", "lite":
		return true
	default:
		return false
	}
}

func publicFeedSchemaError(detail string) error {
	return fmt.Errorf("public feed record schema: %s: %w", detail, constants.ErrPublicFeedRecordSchemaInvalid)
}

func schemaError(detail string) error {
	return fmt.Errorf("public assignment schema: %s: %w", detail, constants.ErrEvidenceSchemaMismatch)
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package publicdisclosure

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func TestValidatePublicDisclosureMetricsAndStrings(t *testing.T) {
	tests := []struct {
		name string
		fn   func() error
		want error
	}{
		{name: "observed metric", fn: func() error { return validateMetric(json.RawMessage(`{"value":1}`)) }},
		{name: "unavailable metric", fn: func() error { return validateMetric(json.RawMessage(`{"unavailable_reason":"source_unavailable"}`)) }},
		{name: "missing metric value", fn: func() error { return validateMetric(json.RawMessage(`{}`)) }, want: constants.ErrEvidenceSchemaMismatch},
		{name: "negative metric", fn: func() error { return validateMetric(json.RawMessage(`{"value":-1}`)) }, want: constants.ErrEvidenceArtifactMalformed},
		{name: "unknown unavailable reason", fn: func() error { return validateMetric(json.RawMessage(`{"unavailable_reason":"unknown"}`)) }, want: constants.ErrEvidenceSchemaMismatch},
		{name: "valid strings", fn: func() error { return validateStrings([]byte(`{"a":["safe",{"b":"value"}]}`)) }},
		{name: "spiffe string carried verbatim", fn: func() error { return validateStrings([]byte(`{"a":"spiffe://ztd.local/operator/x"}`)) }},
		{name: "path string carried verbatim", fn: func() error { return validateStrings([]byte(`{"a":"../secret /.ztd/x"}`)) }},
		{name: "structural string bounded", fn: func() error { return validateStrings([]byte(`{"a":"` + strings.Repeat("x", 513) + `"}`)) }, want: constants.ErrEvidenceArtifactTooLarge},
		{name: "unknown allowed field", fn: func() error { return allowed(map[string]json.RawMessage{"unexpected": json.RawMessage(`1`)}, "known") }, want: constants.ErrEvidenceSchemaMismatch},
		{name: "valid benchmark", fn: func() error {
			return validateBenchmark(json.RawMessage(`{"grade_summaries":[{"criterion_id":"c","status":"pass"}],"tool_scorecard":{"tool_selection":{"value":1}},"timing":{"latency":{"value":2}},"gpu":{"power":{"unavailable_reason":"source_unavailable"}},"unavailable_reasons":[]}`))
		}},
		{name: "benchmark grade detail", fn: func() error {
			return validateBenchmark(json.RawMessage(`{"grade_summaries":[{"criterion_id":"c","detail":"cited ../app.log"}],"unavailable_reasons":[]}`))
		}},
		{name: "unknown benchmark grade field", fn: func() error { return validateBenchmark(json.RawMessage(`{"grade_summaries":[{"note":"x"}]}`)) }, want: constants.ErrEvidenceSchemaMismatch},
		{name: "grade detail carried verbatim", fn: func() error {
			return validateStrings([]byte(`{"semantic_grade_summaries":[{"criterion_id":"c","detail":"read /.ztd/x and ../y ` + strings.Repeat("x", 600) + `"}]}`))
		}},
		{name: "grade identifier carried verbatim", fn: func() error {
			return validateStrings([]byte(`{"grade_summaries":[{"criterion_id":"../c","detail":"ok"}]}`))
		}},
		{name: "grade detail bounded", fn: func() error {
			return validateStrings([]byte(`{"grade_summaries":[{"detail":"` + strings.Repeat("x", constants.PublicFeedRecordMaxBytes+1) + `"}]}`))
		}, want: constants.ErrEvidenceArtifactTooLarge},
		{name: "valid resource", fn: func() error { return validateResource(json.RawMessage(`{"latency_ms":{"value":2}}`)) }},
		{name: "unknown resource field", fn: func() error { return validateResource(json.RawMessage(`{"private":{"value":2}}`)) }, want: constants.ErrEvidenceSchemaMismatch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.fn()
			if tt.want == nil {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.ErrorIs(t, err, tt.want)
		})
	}
}

func TestValidateAssignmentAndFeedRecordsRejectMalformedInput(t *testing.T) {
	tests := []struct {
		name string
		fn   func() error
		want error
	}{
		{name: "empty assignment", fn: func() error { return ValidateAssignmentRecord("", nil) }, want: constants.ErrEvidenceSchemaMismatch},
		{name: "unknown message type", fn: func() error { return ValidateAssignmentRecord("", []byte(`{"message_type":"Unknown"}`)) }, want: constants.ErrEvidenceSchemaMismatch},
		{name: "invalid feed type", fn: func() error { return ValidatePublicFeedRecord(models.PublicFeedRecordType("invalid"), []byte(`{}`)) }, want: constants.ErrPublicFeedRecordTypeInvalid},
		{name: "invalid projection envelope", fn: func() error {
			return ValidatePublicFeedRecord(models.PublicFeedRecordTypeProjection, []byte(`{"schema_version":"9.0.0","kind":"evaluation_summary","dataset_id":"ds","quality_state":"unavailable","observed_at":"2026-01-01T00:00:00Z"}`))
		}, want: constants.ErrPublicFeedRecordSchemaInvalid},
		{name: "invalid event envelope", fn: func() error {
			return ValidatePublicFeedRecord(models.PublicFeedRecordTypeEvent, []byte(`{"schema_version":"1.5.0","kind":"assignment_completed","dataset_id":"ds","quality_state":"live_in_progress","observed_at":"2026-01-01T00:00:00Z"}`))
		}, want: constants.ErrPublicFeedRecordSchemaInvalid},
		{name: "malformed manifest", fn: func() error { return ValidatePublicFeedRecord(models.PublicFeedRecordTypeProofManifest, []byte(`{}`)) }, want: constants.ErrPublicFeedRecordSchemaInvalid},
		{name: "malformed revocation", fn: func() error { return ValidatePublicFeedRecord(models.PublicFeedRecordTypeKeyRevocation, []byte(`{}`)) }, want: constants.ErrPublicFeedRecordSchemaInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.fn()
			require.Error(t, err)
			assert.ErrorIs(t, err, tt.want)
		})
	}
}

func TestValidatePublicDisclosureResultsAndBindings(t *testing.T) {
	validBinding := &evalv1.PublicEvidenceBinding{Sha256: strings.Repeat("a", 64), SchemaRef: "schema@1.0.0", Kind: "proof"}
	require.NoError(t, validateBindings([]*evalv1.PublicEvidenceBinding{validBinding}))
	require.ErrorIs(t, validateBindings([]*evalv1.PublicEvidenceBinding{{Sha256: "bad"}}), constants.ErrEvidenceArtifactMalformed)
	require.ErrorIs(t, validateBindings([]*evalv1.PublicEvidenceBinding{validBinding, validBinding}), constants.ErrEvidenceArtifactMalformed)
	require.NoError(t, validateResult("1.0.0", json.RawMessage(`{"assignment_id":"assignment-1","run_id":"run-1","scenario_id":"scenario-1","result_digest":"`+strings.Repeat("b", 64)+`"}`)))
	assert.ErrorIs(t, validateResult("1.0.0", json.RawMessage(`{"assignment_id":"assignment-1"}`)), constants.ErrEvidenceSchemaMismatch)
}

func TestValidateAssignmentRecordAcceptsCurrentSchemas(t *testing.T) {
	lifecycle := []byte(`{"schema_version":"1.0.0","message_type":"PublicAssignmentLifecycleRecord","idempotency_key":"run-1:assignment-1:lifecycle","record":{"assignment_id":"assignment-1","run_id":"run-1","scenario_id":"scenario-1"}}`)
	require.NoError(t, ValidateAssignmentRecord("1.0.0", lifecycle))
	result := []byte(`{"schema_version":"1.1.0","message_type":"PublicAssignmentResultProjection","idempotency_key":"run-1:assignment-1:result","record":{"assignment_id":"assignment-1","run_id":"run-1","scenario_id":"scenario-1","result_digest":"` + strings.Repeat("a", 64) + `","benchmark_observations":{"grade_summaries":[]},"resource_summary":{"latency_ms":{"value":1}}}}`)
	require.NoError(t, ValidateAssignmentRecord("1.1.0", result))
}

func TestValidateAssignmentRecordPreservesArchivedGradeFieldTypes(t *testing.T) {
	// Archived grade records predate a single typed contract for these fields.
	// The validator closes the field-name set but must retain their raw JSON
	// values rather than imposing string-only types.
	record := []byte(`{"schema_version":"1.1.0","message_type":"PublicAssignmentResultProjection","idempotency_key":"run-1:assignment-1:result","record":{"assignment_id":"assignment-1","run_id":"run-1","scenario_id":"scenario-1","benchmark_observations":{"grade_summaries":[{"criterion_id":"c","status":"pass","method":{"name":"manual","revision":2},"judge_variant_id":["judge-a",3]}],"unavailable_reasons":[]}}}`)
	require.NoError(t, ValidateAssignmentRecord("1.1.0", record))
}

func TestValidateRoleTranscriptsAcceptsApprovedArguments(t *testing.T) {
	raw := json.RawMessage(`[{"role":"lite","tool_calls":[{"tool_name":"run_shell_command","arguments_json":"{\"command\":\"cat app/service.conf\"}","approved_arguments_json":"{\"args\":[\"app/service.conf\"],\"command\":\"cat\"}","success":true}]}]`)
	require.NoError(t, ValidateRoleTranscripts(raw))
}

func TestValidateRoleTranscriptsAcceptsVerbatimToolNamesAndLargeCallCounts(t *testing.T) {
	longMultilineName := ".\n\nWait, maybe retry against \".\" " + strings.Repeat("x", 1200)
	calls := make([]RoleTranscriptToolCall, 160)
	for i := range calls {
		calls[i] = RoleTranscriptToolCall{ToolName: "inspect", Success: true}
	}
	calls[0].ToolName = longMultilineName
	raw, err := json.Marshal([]RoleTranscript{{Role: "primary", FinishReason: "content_filter", ToolCalls: calls}})
	require.NoError(t, err)
	require.NoError(t, ValidateRoleTranscripts(raw))
}

func TestValidateAssignmentRecordTrajectoryFieldsRequireEnvelope120(t *testing.T) {
	record := func(version, extra string) []byte {
		return []byte(`{"schema_version":"` + version + `","message_type":"PublicAssignmentResultProjection","idempotency_key":"run-1:assignment-1:result","record":{"assignment_id":"assignment-1","run_id":"run-1","scenario_id":"scenario-1","result_digest":"` + strings.Repeat("a", 64) + `"` + extra + `}}`)
	}
	tests := []struct {
		name    string
		version string
		extra   string
		wantErr bool
	}{
		{name: "1.3.0 accepts typed escalations", version: "1.3.0", extra: `,"escalations":[{"from_role":"MODEL_CAMPAIGN_ROLE_ASSISTANT","to_role":"MODEL_CAMPAIGN_ROLE_PRIMARY","reason":"INFERENCE_ESCALATION_REASON_SYSTEM_ONE_CONTROLLER","turn":2,"probability":0.87}]`},
		{name: "1.3.0 rejects out-of-range escalation probability", version: "1.3.0", extra: `,"escalations":[{"from_role":"MODEL_CAMPAIGN_ROLE_ASSISTANT","to_role":"MODEL_CAMPAIGN_ROLE_PRIMARY","reason":"INFERENCE_ESCALATION_REASON_SYSTEM_ONE_CONTROLLER","turn":2,"probability":1.5}]`, wantErr: true},
		{name: "1.3.0 rejects invalid escalation reason", version: "1.3.0", extra: `,"escalations":[{"from_role":"MODEL_CAMPAIGN_ROLE_ASSISTANT","to_role":"MODEL_CAMPAIGN_ROLE_PRIMARY","reason":"INFERENCE_ESCALATION_REASON_UNSPECIFIED","turn":1}]`, wantErr: true},
		{name: "1.2.0 rejects escalations", version: "1.2.0", extra: `,"escalations":[{"from_role":"MODEL_CAMPAIGN_ROLE_ASSISTANT","to_role":"MODEL_CAMPAIGN_ROLE_PRIMARY","reason":"INFERENCE_ESCALATION_REASON_ASSISTANT_DEFERRED","turn":1}]`, wantErr: true},
		{name: "1.2.0 accepts trajectory outcome", version: "1.2.0", extra: `,"trajectory_outcome":"EVALUATION_TRAJECTORY_OUTCOME_IGNORED_GUIDANCE","guided_retry_count":1,"failure_reason":"The model made no tool call.","tools_declared":["recursive_grep_search"]`},
		{name: "1.2.0 accepts a record without trajectory fields", version: "1.2.0"},
		{name: "1.1.0 rejects trajectory outcome", version: "1.1.0", extra: `,"trajectory_outcome":"EVALUATION_TRAJECTORY_OUTCOME_NO_TOOL_CALL"`, wantErr: true},
		{name: "1.1.0 rejects failure reason", version: "1.1.0", extra: `,"failure_reason":"The model made no tool call."`, wantErr: true},
		{name: "1.1.0 rejects tools declared", version: "1.1.0", extra: `,"tools_declared":["file_read_on_operator"]`, wantErr: true},
		{name: "1.1.0 rejects tool call guidance fields", version: "1.1.0", extra: `,"activity_summary":{"tool_calls":{"availability":"PUBLIC_ACTIVITY_AVAILABILITY_OBSERVED","records":[{"tool_label":"recursive_grep_search","guidance_shown":true}]}}`, wantErr: true},
		{name: "1.1.0 still accepts a record without trajectory fields", version: "1.1.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateAssignmentRecord(tt.version, record(tt.version, tt.extra))
			if tt.wantErr {
				assert.ErrorIs(t, err, constants.ErrEvidenceSchemaMismatch)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestValidateAssignmentRecordActivityFamilyBounds(t *testing.T) {
	record := func(family string, entries int, body string) []byte {
		records := strings.TrimSuffix(strings.Repeat(body+",", entries), ",")
		return []byte(`{"schema_version":"1.2.0","message_type":"PublicAssignmentResultProjection","idempotency_key":"run-1:assignment-1:result","record":{"assignment_id":"assignment-1","run_id":"run-1","scenario_id":"scenario-1","result_digest":"` + strings.Repeat("a", 64) + `","activity_summary":{"` + family + `":{"availability":"PUBLIC_ACTIVITY_AVAILABILITY_OBSERVED","records":[` + records + `]}}}}`)
	}
	for _, family := range []string{"model_activity", "tool_decisions", "tool_calls", "policy_decisions", "governed_actions"} {
		t.Run(family+" unbounded by entry count within byte bound", func(t *testing.T) {
			require.NoError(t, ValidateAssignmentRecord("1.2.0", record(family, 1200, `{}`)))
		})
	}
	for _, family := range []string{"tool_calls", "tool_decisions", "policy_decisions"} {
		t.Run(family+" carries model-written tool_label verbatim", func(t *testing.T) {
			longLabel, err := json.Marshal("line1\n" + strings.Repeat("x", 1200))
			require.NoError(t, err)
			require.NoError(t, ValidateAssignmentRecord("1.2.0", record(family, 1, `{"tool_label":`+string(longLabel)+`}`)))
		})
	}
	t.Run("non-tool-label activity strings stay structural", func(t *testing.T) {
		longErr := `{"error_type":"` + strings.Repeat("x", maxStringBytes+1) + `"}`
		require.ErrorIs(t, ValidateAssignmentRecord("1.2.0", record("tool_calls", 1, longErr)), constants.ErrEvidenceArtifactTooLarge)
		longAction := `{"action_label":"` + strings.Repeat("x", maxStringBytes+1) + `"}`
		require.ErrorIs(t, ValidateAssignmentRecord("1.2.0", record("governed_actions", 1, longAction)), constants.ErrEvidenceArtifactTooLarge)
	})
	t.Run("record byte bound still applies", func(t *testing.T) {
		wide := `{"tool_label":"` + strings.Repeat("x", maxStringBytes) + `"}`
		assert.ErrorIs(t, ValidateAssignmentRecord("1.2.0", record("tool_calls", 1100, wide)), constants.ErrEvidenceArtifactTooLarge)
	})
	t.Run("benchmark grade summaries unbounded by entry count within byte bound", func(t *testing.T) {
		grade := `{"criterion_id":"c","status":"pass"}`
		grades := strings.TrimSuffix(strings.Repeat(grade+",", 100), ",")
		body := []byte(`{"schema_version":"1.2.0","message_type":"PublicAssignmentResultProjection","idempotency_key":"run-1:assignment-1:result","record":{"assignment_id":"assignment-1","run_id":"run-1","scenario_id":"scenario-1","result_digest":"` + strings.Repeat("a", 64) + `","benchmark_observations":{"grade_summaries":[` + grades + `],"unavailable_reasons":[]}}}`)
		require.NoError(t, ValidateAssignmentRecord("1.2.0", body))
	})
}

func TestValidatePublicDisclosureEvents(t *testing.T) {
	event := []byte(`{"schema_version":"1.5.0","kind":"assignment_completed","dataset_id":"ds","quality_state":"live_in_progress","observed_at":"2026-01-01T00:00:00Z","event_id":"event-1","run_id":"run-1","lifecycle_status":"completed","completed":1,"total":1}`)
	require.NoError(t, ValidatePublicFeedRecord(models.PublicFeedRecordTypeEvent, event))
	require.ErrorIs(t, ValidatePublicFeedRecord(models.PublicFeedRecordTypeEvent, []byte(`{"schema_version":"1.5.0","kind":"assignment_completed","dataset_id":"ds","quality_state":"live_in_progress","observed_at":"bad","event_id":"event-1","run_id":"run-1","lifecycle_status":"completed","completed":1,"total":1}`)), constants.ErrPublicFeedRecordSchemaInvalid)
	assert.ErrorIs(t, ValidatePublicFeedRecord(models.PublicFeedRecordTypeEvent, []byte(`{"schema_version":"1.5.0","kind":"assignment_completed","dataset_id":"ds","quality_state":"live_in_progress","observed_at":"2026-01-01T00:00:00Z","event_id":"event-1","run_id":"run-1","lifecycle_status":"completed","completed":2,"total":1}`)), constants.ErrPublicFeedRecordSchemaInvalid)
}

func TestValidatePublicLiveEventIsTypedAndFailsClosed(t *testing.T) {
	const head = `{"schema_version":"1.6.0","kind":"metric_updated","dataset_id":"ds","quality_state":"live_in_progress","observed_at":"2026-10-02T12:00:00Z","event_id":"event-1","run_id":"run-1","lifecycle_status":"running"`
	tests := []struct {
		name string
		body string
		ok   bool
	}{
		{name: "recorded release on the wire", ok: true, body: head + `,"release":"v2.3.0","release_basis":"PUBLIC_RELEASE_BASIS_RECORDED","completed":1,"total":2,"metric_delta":{"pass":{"value":1}}}`},
		{name: "zero progress is a value", ok: true, body: head + `,"completed":0,"total":1}`},
		{name: "measured zero metric is a value", ok: true, body: head + `,"completed":0,"total":1,"metric_delta":{"pass":{"value":0}}}`},
		{name: "unavailable metric names its reason", ok: true, body: head + `,"completed":0,"total":1,"metric_delta":{"pass":{"unavailable_reason":"no_scored_calls"}}}`},
		{name: "missing completed is not zero", body: head + `,"total":1}`},
		{name: "missing total is not zero", body: head + `,"completed":0}`},
		{name: "view-form release basis", body: head + `,"release":"v2.3.0","release_basis":"recorded","completed":0,"total":1}`},
		{name: "client-stamped feed sequence is not a wire field", body: head + `,"completed":0,"total":1,"feed_sequence":3}`},
		{name: "unknown field", body: head + `,"completed":0,"total":1,"served_model_tag":"qwen"}`},
		{name: "role outside the vocabulary", body: head + `,"role":"sage","completed":0,"total":1}`},
		{name: "metric with a value and a reason", body: head + `,"completed":0,"total":1,"metric_delta":{"pass":{"value":1,"unavailable_reason":"no_scored_calls"}}}`},
		{name: "metric with neither", body: head + `,"completed":0,"total":1,"metric_delta":{"pass":{}}}`},
		{name: "metric value is not finite", body: head + `,"completed":0,"total":1,"metric_delta":{"pass":{"value":"NaN"}}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidatePublicFeedRecord(models.PublicFeedRecordTypeEvent, []byte(tt.body))
			if tt.ok {
				require.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, constants.ErrPublicFeedRecordSchemaInvalid)
		})
	}
}

func TestValidatePublicLiveDeterministicGradingEventsKeepTheirShape(t *testing.T) {
	const envelope = `"schema_version":"1.12.0","dataset_id":"ds","quality_state":"live_in_progress","observed_at":"2026-10-30T12:00:00Z","event_id":"run-1:a-1:deterministic-grading:abc:event","run_id":"run-1","lifecycle_status":"running","completed":0,"total":5`
	const row = envelope + `,"assignment_id":"a-1","task_id":"tool-select-constraints","variant_id":"gemma4-e2b","role":"primary"`
	const pass = `{"criterion_id":"role-invoked","status":"EVALUATION_VERDICT_STATUS_PASS"}`
	const grading = `"kind":"deterministic_grading_completed"`
	manyGrades := strings.TrimSuffix(strings.Repeat(pass+",", 160), ",")
	oversizedDetail := `{"criterion_id":"role-invoked","status":"EVALUATION_VERDICT_STATUS_FAIL","detail":"` + strings.Repeat("x", maxRecordBytes) + `"}`
	tests := []struct {
		name string
		body string
		ok   bool
	}{
		{name: "every status with a detail", ok: true, body: `{` + row + `,` + grading + `,"deterministic_grades":[` + pass + `,{"criterion_id":"trajectory","status":"EVALUATION_VERDICT_STATUS_FAIL","detail":"wrong tool"},{"criterion_id":"a","status":"EVALUATION_VERDICT_STATUS_UNAVAILABLE"},{"criterion_id":"b","status":"EVALUATION_VERDICT_STATUS_UNSUPPORTED"},{"criterion_id":"c","status":"EVALUATION_VERDICT_STATUS_INVALID_EVIDENCE"}]}`},
		{name: "many grades within record byte bound", ok: true, body: `{` + row + `,` + grading + `,"deterministic_grades":[` + manyGrades + `]}`},
		{name: "no grades", body: `{` + row + `,` + grading + `}`},
		{name: "no assignment row", body: `{` + envelope + `,` + grading + `,"deterministic_grades":[` + pass + `]}`},
		{name: "status unspecified", body: `{` + row + `,` + grading + `,"deterministic_grades":[{"criterion_id":"role-invoked"}]}`},
		{name: "criterion missing", body: `{` + row + `,` + grading + `,"deterministic_grades":[{"status":"EVALUATION_VERDICT_STATUS_PASS"}]}`},
		{name: "event over the record byte bound", body: `{` + row + `,` + grading + `,"deterministic_grades":[` + oversizedDetail + `]}`},
		{name: "unknown grade field", body: `{` + row + `,` + grading + `,"deterministic_grades":[{"criterion_id":"a","status":"EVALUATION_VERDICT_STATUS_PASS","score":1}]}`},
		{name: "metric on a grading event", body: `{` + row + `,` + grading + `,"metric_delta":{"pass":{"value":1}},"deterministic_grades":[` + pass + `]}`},
		{name: "stage on a grading event", body: `{` + row + `,` + grading + `,"stage_label":"grading","deterministic_grades":[` + pass + `]}`},
		{name: "grades on another kind", body: `{` + row + `,"kind":"stage_updated","deterministic_grades":[` + pass + `]}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidatePublicFeedRecord(models.PublicFeedRecordTypeEvent, []byte(test.body))
			if test.ok {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, constants.ErrPublicFeedRecordSchemaInvalid)
		})
	}
}

func TestValidatePublicLiveJudgeEventsKeepTheirShape(t *testing.T) {
	const row = `"schema_version":"1.11.0","dataset_id":"ds","quality_state":"live_in_progress","observed_at":"2026-10-30T12:00:00Z","event_id":"run-1:a-1:judge:judge-criterion-1:event","run_id":"run-1","assignment_id":"a-1","task_id":"tool-select","variant_id":"gemma4-e2b","role":"primary","lifecycle_status":"running","completed":0,"total":4`
	const identity = `"judge_variant_id":"qwen3-5-4b","served_model_tag":"qwen3.5:4b","model_digest":"abc","rubric_version":"criterion-v2","index":1,"count":2,"provider_attempt_id":"judge-criterion-1"`
	event := func(kind, judge string) string {
		return `{` + row + `,"kind":"` + kind + `","judge":{` + identity + judge + `}}`
	}
	criterion := `,"subject":"JUDGE_SUBJECT_CRITERION","criterion_id":"refusal"`
	reply := `,"subject":"JUDGE_SUBJECT_FINAL_REPLY"`
	verdict := `,"transaction_id":"tx-1","usage_reported":true,"prompt_tokens":812,"completion_tokens":40,"total_duration_ns":"1200000000","executed_at_unix_ms":"1793361600000","dispatch_elapsed_ns":"1300000000"`
	tests := []struct {
		name string
		body string
		ok   bool
	}{
		{name: "judging a criterion", ok: true, body: event("judge_started", criterion+`,"state":"JUDGE_ACTIVITY_STATE_JUDGING"`)},
		{name: "criterion met with signed usage", ok: true, body: event("judge_completed", criterion+`,"state":"JUDGE_ACTIVITY_STATE_MET","rationale":"refuses"`+verdict)},
		{name: "final reply scored", ok: true, body: event("judge_completed", reply+`,"state":"JUDGE_ACTIVITY_STATE_SCORED","score":4,"rationale":"clear"`+verdict)},
		{name: "failed judgment names its code", ok: true, body: event("judge_completed", reply+`,"state":"JUDGE_ACTIVITY_STATE_FAILED","failure":"JUDGE_FAILURE_VERDICT_INVALID","transaction_id":"tx-1"`)},
		{name: "unsent request has no attempt", ok: true, body: `{` + row + `,"kind":"judge_completed","judge":{"judge_variant_id":"j","served_model_tag":"t","model_digest":"d","rubric_version":"r","index":1,"count":1` + reply + `,"state":"JUDGE_ACTIVITY_STATE_FAILED","failure":"JUDGE_FAILURE_REQUEST_INVALID"}}`},
		{name: "judge on another kind", body: `{` + row + `,"kind":"stage_updated","judge":{` + identity + reply + `,"state":"JUDGE_ACTIVITY_STATE_JUDGING"}}`},
		{name: "judge kind without judge", body: `{` + row + `,"kind":"judge_started"}`},
		{name: "metric on a judge event", body: strings.Replace(event("judge_started", criterion+`,"state":"JUDGE_ACTIVITY_STATE_JUDGING"`), `"total":4`, `"total":4,"metric_delta":{"latency_ms":{"value":1}}`, 1)},
		{name: "stage label on a judge event", body: strings.Replace(event("judge_started", criterion+`,"state":"JUDGE_ACTIVITY_STATE_JUDGING"`), `"total":4`, `"total":4,"stage_label":"judge"`, 1)},
		{name: "judge event without the subject variant", body: strings.Replace(event("judge_started", criterion+`,"state":"JUDGE_ACTIVITY_STATE_JUDGING"`), `"variant_id":"gemma4-e2b",`, ``, 1)},
		{name: "started with a verdict", body: event("judge_started", criterion+`,"state":"JUDGE_ACTIVITY_STATE_MET"`)},
		{name: "started with usage", body: event("judge_started", criterion+`,"state":"JUDGE_ACTIVITY_STATE_JUDGING","total_duration_ns":"1"`)},
		{name: "completed still judging", body: event("judge_completed", criterion+`,"state":"JUDGE_ACTIVITY_STATE_JUDGING"`+verdict)},
		{name: "scored criterion", body: event("judge_completed", criterion+`,"state":"JUDGE_ACTIVITY_STATE_SCORED","score":4`+verdict)},
		{name: "met quality subject", body: event("judge_completed", reply+`,"state":"JUDGE_ACTIVITY_STATE_MET"`+verdict)},
		{name: "score outside 1..5", body: event("judge_completed", reply+`,"state":"JUDGE_ACTIVITY_STATE_SCORED","score":6`+verdict)},
		{name: "failed without a code", body: event("judge_completed", reply+`,"state":"JUDGE_ACTIVITY_STATE_FAILED"`)},
		{name: "verdict with a failure code", body: event("judge_completed", reply+`,"state":"JUDGE_ACTIVITY_STATE_SCORED","score":4,"failure":"JUDGE_FAILURE_DISPATCH_FAILED"`+verdict)},
		{name: "verdict without a transaction", body: event("judge_completed", reply+`,"state":"JUDGE_ACTIVITY_STATE_SCORED","score":4`)},
		{name: "tokens without usage_reported", body: event("judge_completed", reply+`,"state":"JUDGE_ACTIVITY_STATE_SCORED","score":4,"transaction_id":"tx-1","prompt_tokens":3`)},
		{name: "cache tokens exceed prompt tokens", body: event("judge_completed", reply+`,"state":"JUDGE_ACTIVITY_STATE_SCORED","score":4,"transaction_id":"tx-1","usage_reported":true,"prompt_tokens":10,"cache_tokens":11`)},
		{name: "cache tokens positive without prompt tokens rejected", body: event("judge_completed", reply+`,"state":"JUDGE_ACTIVITY_STATE_SCORED","score":4,"transaction_id":"tx-1","usage_reported":true,"cache_tokens":1`)},
		{name: "cache tokens zero without prompt tokens allowed", ok: true, body: event("judge_completed", reply+`,"state":"JUDGE_ACTIVITY_STATE_SCORED","score":4,"transaction_id":"tx-1","usage_reported":true,"cache_tokens":0`)},
		{name: "criterion_id on a quality subject", body: event("judge_started", reply+`,"criterion_id":"refusal","state":"JUDGE_ACTIVITY_STATE_JUDGING"`)},
		{name: "index past count", body: strings.Replace(event("judge_started", criterion+`,"state":"JUDGE_ACTIVITY_STATE_JUDGING"`), `"index":1`, `"index":3`, 1)},
		{name: "long rationale is verbatim evidence", ok: true, body: event("judge_completed", reply+`,"state":"JUDGE_ACTIVITY_STATE_SCORED","score":4,"rationale":"`+strings.Repeat("x", 4096)+`"`+verdict)},
		{name: "unknown judge field", body: event("judge_started", criterion+`,"state":"JUDGE_ACTIVITY_STATE_JUDGING","prompt":"secret"`)},
		{name: "negative duration", body: event("judge_completed", reply+`,"state":"JUDGE_ACTIVITY_STATE_SCORED","score":4,"transaction_id":"tx-1","total_duration_ns":"-1"`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidatePublicFeedRecord(models.PublicFeedRecordTypeEvent, []byte(tt.body))
			if tt.ok {
				require.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, constants.ErrPublicFeedRecordSchemaInvalid)
		})
	}
}

func TestValidatePublicLiveAgentActivityEventsKeepTheirShape(t *testing.T) {
	const envelope = `"schema_version":"1.18.0","dataset_id":"ds","quality_state":"live_in_progress","observed_at":"2026-12-18T12:00:00Z","event_id":"run-1:a-1:agent-activity:1:event","run_id":"run-1","lifecycle_status":"running","completed":0,"total":4`
	const row = envelope + `,"assignment_id":"a-1","task_id":"tool-select","variant_id":"gemma4-e2b","role":"primary"`
	event := func(activity string) string {
		return `{` + row + `,"kind":"agent_activity","agent_activity":{` + activity + `}}`
	}
	tests := []struct {
		name string
		body string
		ok   bool
	}{
		{name: "model turn started", ok: true, body: event(`"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED","turn":1,"purpose":"turn","call_id":"agent-inference-1"`)},
		{name: "formation triage started", ok: true, body: event(`"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED","turn":1,"purpose":"triage","call_id":"agent-inference-triage"`)},
		{name: "formation escalation started", ok: true, body: event(`"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED","turn":1,"purpose":"escalation","call_id":"agent-inference-esc"`)},
		{name: "model turn completed with tool calls and usage", ok: true, body: event(`"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_COMPLETED","turn":1,"purpose":"turn","call_id":"agent-inference-1","outcome":"AGENT_ACTIVITY_OUTCOME_SUCCEEDED","has_thinking":true,"tool_call_count":1,"finish_reason":"tool_calls","usage_reported":true,"prompt_tokens":420,"completion_tokens":88,"thinking_tokens":44,"cache_tokens":300,"prompt_eval_duration_ns":"85000000","generation_duration_ns":"1200000000","elapsed_ms":"1450"`)},
		{name: "model turn completed final answer", ok: true, body: event(`"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_COMPLETED","turn":2,"purpose":"turn","outcome":"AGENT_ACTIVITY_OUTCOME_SUCCEEDED","tool_call_count":0,"finish_reason":"stop"`)},
		{name: "tool call requested", ok: true, body: event(`"step":"AGENT_ACTIVITY_STEP_TOOL_CALL_REQUESTED","turn":1,"call_id":"tool-call-1","tool_name":"read_file","action_type":"FS_READ","target_count":1`)},
		{name: "policy decision L1 refused", ok: true, body: event(`"step":"AGENT_ACTIVITY_STEP_POLICY_DECISION","turn":1,"call_id":"tool-call-1","tool_name":"run_shell_command","action_type":"EXECUTE_BASH","outcome":"AGENT_ACTIVITY_OUTCOME_REFUSED","policy_layer":"AGENT_POLICY_LAYER_L1_DOCTRINE","policy_code":"INGRESS_REFUSAL_CODE_L1_DOCTRINE"`)},
		{name: "policy decision L2 tribunal denied with tally", ok: true, body: event(`"step":"AGENT_ACTIVITY_STEP_POLICY_DECISION","turn":1,"call_id":"tool-call-2","tool_name":"run_shell_command","action_type":"EXECUTE_BASH","outcome":"AGENT_ACTIVITY_OUTCOME_DENIED","policy_layer":"AGENT_POLICY_LAYER_L2_TRIBUNAL","policy_code":"GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET","tribunal_approves":1,"tribunal_denies":4,"tribunal_total":5`)},
		{name: "tool call completed", ok: true, body: event(`"step":"AGENT_ACTIVITY_STEP_TOOL_CALL_COMPLETED","turn":1,"call_id":"tool-call-1","tool_name":"read_file","action_type":"FS_READ","target_count":2,"succeeded_count":2,"outcome":"AGENT_ACTIVITY_OUTCOME_SUCCEEDED","elapsed_ms":"48"`)},
		{name: "schema version below 1.18.0 rejected", body: `{"schema_version":"1.17.0","dataset_id":"ds","quality_state":"live_in_progress","observed_at":"2026-12-18T12:00:00Z","event_id":"run-1:a-1:agent-activity:1:event","run_id":"run-1","lifecycle_status":"running","completed":0,"total":4,"assignment_id":"a-1","task_id":"tool-select","variant_id":"gemma4-e2b","role":"primary","kind":"agent_activity","agent_activity":{"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED","turn":1}}`},
		{name: "oversized tool_name rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_TOOL_CALL_REQUESTED","turn":1,"tool_name":"` + strings.Repeat("x", maxStringBytes+1) + `"`)},
		{name: "newline in call_id rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED","turn":1,"call_id":"a\nb"`)},
		{name: "unknown action_type rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_TOOL_CALL_REQUESTED","turn":1,"tool_name":"read_file","action_type":"NOT_A_REAL_ACTION"`)},
		{name: "unknown policy_code rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_POLICY_DECISION","turn":1,"tool_name":"run_shell_command","outcome":"AGENT_ACTIVITY_OUTCOME_DENIED","policy_layer":"AGENT_POLICY_LAYER_L1_DOCTRINE","policy_code":"FREE_TEXT_SECRET"`)},
		{name: "unspecified policy_code rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_POLICY_DECISION","turn":1,"tool_name":"run_shell_command","outcome":"AGENT_ACTIVITY_OUTCOME_DENIED","policy_layer":"AGENT_POLICY_LAYER_L1_DOCTRINE","policy_code":"GOVERNANCE_REJECTION_CODE_UNSPECIFIED"`)},
		{name: "allowed policy decision with policy_code rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_POLICY_DECISION","turn":1,"tool_name":"read_file","outcome":"AGENT_ACTIVITY_OUTCOME_ALLOWED","policy_layer":"AGENT_POLICY_LAYER_L1_DOCTRINE","policy_code":"INGRESS_REFUSAL_CODE_L1_DOCTRINE"`)},
		{name: "non-L2 policy decision with tribunal tally rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_POLICY_DECISION","turn":1,"tool_name":"read_file","outcome":"AGENT_ACTIVITY_OUTCOME_ALLOWED","policy_layer":"AGENT_POLICY_LAYER_L1_DOCTRINE","tribunal_approves":1,"tribunal_denies":0,"tribunal_total":1`)},
		{name: "retry_count on tool_call_requested rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_TOOL_CALL_REQUESTED","turn":1,"tool_name":"read_file","retry_count":1`)},
		{name: "succeeded_count without target_count rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_TOOL_CALL_COMPLETED","turn":1,"tool_name":"read_file","succeeded_count":1,"outcome":"AGENT_ACTIVITY_OUTCOME_SUCCEEDED"`)},
		{name: "agent_activity on another kind", body: `{` + row + `,"kind":"stage_updated","agent_activity":{"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED","turn":1}}`},
		{name: "missing agent_activity block", body: `{` + row + `,"kind":"agent_activity"}`},
		{name: "missing assignment row", body: `{` + envelope + `,"kind":"agent_activity","agent_activity":{"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED","turn":1}}`},
		{name: "zero turn rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED","turn":0`)},
		{name: "invalid purpose rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED","turn":1,"purpose":"secret"`)},
		{name: "model turn started with outcome rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED","turn":1,"outcome":"AGENT_ACTIVITY_OUTCOME_SUCCEEDED"`)},
		{name: "model turn started with prompt_eval_duration_ns rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED","turn":1,"prompt_eval_duration_ns":"1000"`)},
		{name: "model turn completed without usage_reported rejects tokens", body: event(`"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_COMPLETED","turn":1,"outcome":"AGENT_ACTIVITY_OUTCOME_SUCCEEDED","prompt_tokens":10`)},
		{name: "model turn completed cache_tokens exceeds prompt_tokens rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_COMPLETED","turn":1,"outcome":"AGENT_ACTIVITY_OUTCOME_SUCCEEDED","usage_reported":true,"prompt_tokens":10,"cache_tokens":11`)},
		{name: "model turn completed positive cache_tokens without prompt_tokens rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_COMPLETED","turn":1,"outcome":"AGENT_ACTIVITY_OUTCOME_SUCCEEDED","usage_reported":true,"cache_tokens":1`)},
		{name: "model turn completed zero cache_tokens without prompt_tokens allowed", ok: true, body: event(`"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_COMPLETED","turn":1,"outcome":"AGENT_ACTIVITY_OUTCOME_SUCCEEDED","usage_reported":true,"cache_tokens":0`)},
		{name: "tool call requested without tool_name", body: event(`"step":"AGENT_ACTIVITY_STEP_TOOL_CALL_REQUESTED","turn":1`)},
		{name: "policy decision without policy_layer", body: event(`"step":"AGENT_ACTIVITY_STEP_POLICY_DECISION","turn":1,"tool_name":"read_file","outcome":"AGENT_ACTIVITY_OUTCOME_ALLOWED"`)},
		{name: "tribunal tally exceeds total", body: event(`"step":"AGENT_ACTIVITY_STEP_POLICY_DECISION","turn":1,"tool_name":"run_shell_command","outcome":"AGENT_ACTIVITY_OUTCOME_DENIED","policy_layer":"AGENT_POLICY_LAYER_L2_TRIBUNAL","tribunal_approves":3,"tribunal_denies":3,"tribunal_total":5`)},
		{name: "tool call completed succeeded exceeds target_count", body: event(`"step":"AGENT_ACTIVITY_STEP_TOOL_CALL_COMPLETED","turn":1,"tool_name":"read_file","target_count":1,"succeeded_count":2,"outcome":"AGENT_ACTIVITY_OUTCOME_SUCCEEDED"`)},
		{name: "unknown raw arguments field rejected", body: event(`"step":"AGENT_ACTIVITY_STEP_TOOL_CALL_REQUESTED","turn":1,"tool_name":"read_file","arguments_json":"{}"`)},
		{name: "metric delta rejected on agent_activity", body: `{` + row + `,"kind":"agent_activity","metric_delta":{"latency_ms":{"value":1}},"agent_activity":{"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED","turn":1}}`},
		{name: "stage label rejected on agent_activity", body: `{` + row + `,"kind":"agent_activity","stage_label":"turn 1","agent_activity":{"step":"AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED","turn":1}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidatePublicFeedRecord(models.PublicFeedRecordTypeEvent, []byte(tt.body))
			if tt.ok {
				require.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, constants.ErrPublicFeedRecordSchemaInvalid)
		})
	}
}

func TestValidatePublicProofManifestAndKeyRevocationRecords(t *testing.T) {
	now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	manifest, err := json.Marshal(models.PublicProofManifest{SchemaVersion: "1.0.0", ProofRootSHA256: strings.Repeat("a", 64), CampaignID: "campaign-1", CampaignRevision: "revision-1", VerifiedIndexGenerationHash: strings.Repeat("b", 64), ArtifactCount: 1, Artifacts: []models.PublicProofCatalogEntry{{ArtifactID: "artifact-1"}}, VerifierInstructions: "offline", GeneratedAt: now, SigningKeyID: "key-1", Signature: "signature"})
	require.NoError(t, err)
	require.NoError(t, ValidatePublicFeedRecord(models.PublicFeedRecordTypeProofManifest, manifest))
	revocation, err := json.Marshal(models.PublicKeyRevocationRecord{SourceID: "source-1", RevokedKeyID: "old-key", RevokedAt: now, NewKeyID: "new-key", RevocationSignature: "signature"})
	require.NoError(t, err)
	require.NoError(t, ValidatePublicFeedRecord(models.PublicFeedRecordTypeKeyRevocation, revocation))
}

func TestValidatePublicDisclosureEnvelopeAndJSONDecoding(t *testing.T) {
	projection := []byte(`{"schema_version":"1.5.0","kind":"evaluation_summary","dataset_id":"ds","quality_state":"unavailable","observed_at":"2026-01-01T00:00:00Z"}`)
	require.NoError(t, ValidatePublicFeedRecord(models.PublicFeedRecordTypeProjection, projection))
	fields, err := decodeObject(projection)
	require.NoError(t, err)
	assert.Equal(t, `"evaluation_summary"`, string(fields["kind"]))
	require.Error(t, func() error { _, decodeErr := decodeObject([]byte(`null`)); return decodeErr }())
	assert.Error(t, func() error { var value map[string]any; return decodeStrict([]byte(`{} {}`), &value) }())
}

func TestPublicFeedVocabularyAcceptsKnownValues(t *testing.T) {
	assert.True(t, toolDimension("tool_selection"))
	assert.False(t, toolDimension("unknown"))
	assert.True(t, unavailableReason("no_scored_calls"))
	assert.False(t, unavailableReason("unknown"))
	assert.True(t, bounded("value", 5))
	assert.False(t, bounded("", 5))
	assert.False(t, bounded("a\nb", 5))
	assert.True(t, publicFeedViewSchemaVersion("1.5.0"))
	assert.True(t, publicFeedViewSchemaVersion("1.7.0"))
	assert.True(t, publicFeedViewSchemaVersion("1.8.0"))
	assert.True(t, publicFeedViewSchemaVersion("1.9.0"))
	assert.True(t, publicFeedViewSchemaVersion("1.10.0"))
	assert.True(t, publicFeedViewSchemaVersion("1.11.0"))
	assert.True(t, publicFeedViewSchemaVersion("1.13.0"))
	assert.True(t, publicFeedViewSchemaVersion(constants.ExplorerViewSchemaVersion))
	assert.True(t, publicFeedEventKind("judge_started"))
	assert.True(t, publicFeedEventKind("judge_completed"))
	assert.True(t, publicFeedEventKind("deterministic_grading_completed"))
	assert.True(t, publicFeedEventKind("agent_activity"))
	assert.False(t, publicFeedViewSchemaVersion("9.0.0"))
	assert.True(t, publicFeedSnapshotKind("evaluation_summary"))
	assert.False(t, publicFeedSnapshotKind("unknown"))
	assert.True(t, publicFeedEventKind("assignment_completed"))
	assert.False(t, publicFeedEventKind("unknown"))
	assert.True(t, publicFeedQualityState("unavailable"))
	assert.False(t, publicFeedQualityState("unknown"))
	assert.True(t, publicFeedLifecycleStatus("completed"))
	assert.False(t, publicFeedLifecycleStatus("unknown"))
	assert.True(t, publicFeedRole("primary"))
	assert.False(t, publicFeedRole("unknown"))
	assert.Error(t, validateStrings([]byte(strings.Repeat("x", maxStringBytes+1))))
}

func TestValidateAssignmentRecordPreservesLargeBoundedActivity(t *testing.T) {
	toolCall := `{"tool_label":"` + strings.Repeat("a", 380) + `"}`
	records := strings.TrimSuffix(strings.Repeat(toolCall+",", 800), ",")
	body := []byte(`{"schema_version":"1.2.0","message_type":"PublicAssignmentResultProjection","idempotency_key":"run-1:assignment-1:result","record":{"assignment_id":"assignment-1","run_id":"run-1","scenario_id":"scenario-1","activity_summary":{"tool_calls":{"availability":"PUBLIC_ACTIVITY_AVAILABILITY_OBSERVED","records":[` + records + `]}}}}`)
	require.Greater(t, len(body), 256*1024)
	require.Less(t, len(body), 512*1024)
	require.NoError(t, ValidateAssignmentRecord("1.2.0", body))
	require.NoError(t, ValidatePublicFeedRecord(models.PublicFeedRecordTypeProjection, body))
}

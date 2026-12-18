// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package protocol_test

import (
	_ "embed"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	compliancev1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/compliance/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

type evaluationCanonicalizationVector struct {
	MessageType   string `json:"message_type"`
	CanonicalJSON string `json:"canonical_json"`
}

//go:embed vectors/eval/phase1_report.json
var evaluationCanonicalizationVectorJSON []byte

//go:embed vectors/eval/model_campaign_spec.json
var modelCampaignSpecVectorJSON []byte

//go:embed vectors/eval/model_assignment_result.json
var modelAssignmentResultVectorJSON []byte

//go:embed vectors/eval/public_assignment_result.json
var publicAssignmentResultVectorJSON []byte

//go:embed vectors/eval/public_assignment_result_failed.json
var failedPublicAssignmentResultVectorJSON []byte

//go:embed vectors/eval/public_live_event.json
var publicLiveEventVectorJSON []byte

//go:embed vectors/eval/public_live_event_judge.json
var publicLiveJudgeEventVectorJSON []byte

//go:embed vectors/eval/public_live_event_deterministic.json
var publicLiveDeterministicEventVectorJSON []byte

//go:embed vectors/eval/public_live_event_agent_activity.json
var publicLiveAgentActivityEventVectorJSON []byte

//go:embed vectors/eval/model_assignment_result_enriched.json
var enrichedModelAssignmentResultVectorJSON []byte

//go:embed vectors/eval/public_assignment_result_enriched.json
var enrichedPublicAssignmentResultVectorJSON []byte

//go:embed vectors/eval/run_verification_bound.json
var boundVerificationReportVectorJSON []byte

//go:embed vectors/eval/canonical_json_numbers.json
var canonicalJSONValuesVectorJSON []byte

//go:embed vectors/eval/agent_trace.json
var agentTraceVectorJSON []byte

func TestEvaluationReportCanonicalizationMatchesCrossLanguageVector(t *testing.T) {
	var vector evaluationCanonicalizationVector
	require.NoError(t, json.Unmarshal(evaluationCanonicalizationVectorJSON, &vector))
	assert.Equal(t, "EvaluationReport", vector.MessageType)

	report := &evalv1.EvaluationReport{}
	encoded := []byte(vector.CanonicalJSON)
	require.NoError(t, evalv1.UnmarshalCanonical(encoded, report))

	canonical, err := evalv1.MarshalCanonical(report)
	require.NoError(t, err)
	assert.Equal(t, encoded, canonical)

	reparsed := &evalv1.EvaluationReport{}
	require.NoError(t, evalv1.UnmarshalCanonical(canonical, reparsed))
	assert.True(t, proto.Equal(report, reparsed))
}

func TestEvaluationCanonicalParserRejectsUnknownAndNoncanonicalJSON(t *testing.T) {
	tests := []struct {
		name    string
		encoded []byte
	}{
		{name: "unknown field is rejected", encoded: []byte(`{"schema_version":"1.0.0","unknown":true}`)},
		{name: "whitespace is rejected", encoded: []byte("{\n  \"schema_version\": \"1.0.0\"\n}")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := evalv1.UnmarshalCanonical(tt.encoded, &evalv1.EvaluationReport{})
			require.Error(t, err)
		})
	}
}

func TestEvaluationCampaignSpecCanonicalizationMatchesCrossLanguageVector(t *testing.T) {
	var vector evaluationCanonicalizationVector
	require.NoError(t, json.Unmarshal(modelCampaignSpecVectorJSON, &vector))
	assert.Equal(t, "EvaluationCampaignSpec", vector.MessageType)

	spec := &evalv1.EvaluationCampaignSpec{}
	encoded := []byte(vector.CanonicalJSON)
	require.NoError(t, evalv1.UnmarshalCanonical(encoded, spec))

	canonical, err := evalv1.MarshalCanonical(spec)
	require.NoError(t, err)
	assert.Equal(t, encoded, canonical)
	assert.Equal(t, "phase1a-smoke", spec.GetCampaignId())
	assert.Equal(t, uint32(25), spec.GetScenarioCount())
}

func TestEvaluationAssignmentResultCanonicalizationMatchesCrossLanguageVector(t *testing.T) {
	var vector evaluationCanonicalizationVector
	require.NoError(t, json.Unmarshal(modelAssignmentResultVectorJSON, &vector))
	assert.Equal(t, "EvaluationAssignmentResult", vector.MessageType)

	result := &evalv1.EvaluationAssignmentResult{}
	encoded := []byte(vector.CanonicalJSON)
	require.NoError(t, evalv1.UnmarshalCanonical(encoded, result))

	canonical, err := evalv1.MarshalCanonical(result)
	require.NoError(t, err)
	assert.Equal(t, encoded, canonical)
	assert.Equal(t, evalv1.EvaluationLane_EVALUATION_LANE_MODEL_ROLE, result.GetLane())
	assert.Len(t, result.GetModelInferences(), 1)
}

func TestEnrichedEvaluationAssignmentResultCanonicalizationPreservesPresence(t *testing.T) {
	var vector evaluationCanonicalizationVector
	require.NoError(t, json.Unmarshal(enrichedModelAssignmentResultVectorJSON, &vector))
	result := &evalv1.EvaluationAssignmentResult{}
	require.NoError(t, evalv1.UnmarshalCanonical([]byte(vector.CanonicalJSON), result))
	canonical, err := evalv1.MarshalCanonical(result)
	require.NoError(t, err)
	assert.Equal(t, []byte(vector.CanonicalJSON), canonical)
	assert.NotNil(t, result.GetModelInferences()[0].RetryCount)
	assert.Equal(t, uint32(0), result.GetModelInferences()[0].GetRetryCount())
	assert.Equal(t, uint64(500000000), result.GetScoredInferenceSpanNanos())
	assert.Len(t, result.GetPolicyDecisions(), 1)
}

func TestEnrichedPublicAssignmentResultCanonicalizationIncludesApprovedFamilies(t *testing.T) {
	var vector evaluationCanonicalizationVector
	require.NoError(t, json.Unmarshal(enrichedPublicAssignmentResultVectorJSON, &vector))
	projection := &evalv1.PublicAssignmentResultProjection{}
	require.NoError(t, evalv1.UnmarshalCanonical([]byte(vector.CanonicalJSON), projection))
	canonical, err := evalv1.MarshalCanonical(projection)
	require.NoError(t, err)
	assert.Equal(t, []byte(vector.CanonicalJSON), canonical)
	assert.Equal(t, "tool-selection-1", projection.GetScenarioSummary().GetScenarioId())
	assert.Len(t, projection.GetActivitySummary().GetModelActivity().GetRecords(), 1)
	assert.Equal(t, evalv1.PublicVerificationProvenance_PUBLIC_VERIFICATION_PROVENANCE_BOUND, projection.GetVerificationMetadata().GetProvenance())
}

func TestBoundEvaluationVerificationReportCanonicalizationIncludesPopulationBinding(t *testing.T) {
	var vector evaluationCanonicalizationVector
	require.NoError(t, json.Unmarshal(boundVerificationReportVectorJSON, &vector))
	report := &evalv1.EvaluationVerificationReport{}
	require.NoError(t, evalv1.UnmarshalCanonical([]byte(vector.CanonicalJSON), report))
	canonical, err := evalv1.MarshalCanonical(report)
	require.NoError(t, err)
	assert.Equal(t, []byte(vector.CanonicalJSON), canonical)
	assert.Equal(t, "2.0.0", report.GetVerifierContractVersion())
	assert.Equal(t, uint32(25), report.GetVerifiedAssignmentCount())
	assert.Equal(t, report.GetExpectedAssignmentCount(), report.GetVerifiedAssignmentCount())
}

func TestCanonicalJSONValuesMatchCrossLanguageVector(t *testing.T) {
	var vector struct {
		MessageType string `json:"message_type"`
		Cases       []struct {
			Name      string `json:"name"`
			Input     string `json:"input"`
			Canonical string `json:"canonical"`
		} `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(canonicalJSONValuesVectorJSON, &vector))
	assert.Equal(t, "CanonicalJSONValues", vector.MessageType)
	require.NotEmpty(t, vector.Cases)

	for _, tc := range vector.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			var decoded any
			require.NoError(t, json.Unmarshal([]byte(tc.Input), &decoded))
			got, err := evaluation.MarshalCanonicalJSONObject(decoded)
			require.NoError(t, err)
			assert.Equal(t, tc.Canonical, string(got))
		})
	}
}

func TestPublicAssignmentResultProjectionCanonicalizationMatchesCrossLanguageVector(t *testing.T) {
	var vector evaluationCanonicalizationVector
	require.NoError(t, json.Unmarshal(publicAssignmentResultVectorJSON, &vector))
	assert.Equal(t, "PublicAssignmentResultProjection", vector.MessageType)

	projection := &evalv1.PublicAssignmentResultProjection{}
	encoded := []byte(vector.CanonicalJSON)
	require.NoError(t, evalv1.UnmarshalCanonical(encoded, projection))

	canonical, err := evalv1.MarshalCanonical(projection)
	require.NoError(t, err)
	assert.Equal(t, encoded, canonical)
	assert.Equal(t, "assign-1", projection.GetAssignmentId())
}

func TestFailedPublicAssignmentResultCanonicalizationMatchesCrossLanguageVector(t *testing.T) {
	var vector evaluationCanonicalizationVector
	require.NoError(t, json.Unmarshal(failedPublicAssignmentResultVectorJSON, &vector))
	require.Equal(t, "PublicAssignmentResultProjection", vector.MessageType)

	// Construct the producer's message independently of the vector. The same
	// bytes feed the Explorer test, including proto3's omitted zero double.
	projection := &evalv1.PublicAssignmentResultProjection{
		AssignmentId:     "assign-failed",
		RunId:            "run-1",
		ScenarioId:       "instruction-exact-1",
		ScenarioCategory: evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_INSTRUCTION_ADHERENCE,
		Lane:             evalv1.EvaluationLane_EVALUATION_LANE_MODEL_ROLE,
		DesignatedRole:   evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
		VariantId:        "qwen3-4b",
		LifecycleStatus:  evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED,
		SummaryStatus:    evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL,
		DecomposedScores: []*evalv1.DecomposedScoreRecord{
			{ScoreId: "assign-failed:task-score", Dimension: "task_score", Value: 0},
			{ScoreId: "assign-failed:deterministic-pass-rate", Dimension: "deterministic_pass_rate", Value: 0.8},
		},
		ResultDigest:       strings.Repeat("e", 64),
		VerificationStatus: "verified",
		CompletedAt:        timestamppb.New(time.Date(2026, 9, 16, 14, 0, 0, 0, time.UTC)),
	}
	canonical, err := evalv1.MarshalCanonical(projection)
	require.NoError(t, err)
	assert.Equal(t, vector.CanonicalJSON, string(canonical))
	assert.Contains(t, string(canonical), `{"score_id":"assign-failed:task-score","dimension":"task_score"}`)

	reparsed := &evalv1.PublicAssignmentResultProjection{}
	require.NoError(t, evalv1.UnmarshalCanonical(canonical, reparsed))
	assert.True(t, proto.Equal(projection, reparsed))
	assert.InDelta(t, float64(0), reparsed.GetDecomposedScores()[0].GetValue(), 0)
}

func TestPublicLiveEventCanonicalizationMatchesCrossLanguageVector(t *testing.T) {
	var vector evaluationCanonicalizationVector
	require.NoError(t, json.Unmarshal(publicLiveEventVectorJSON, &vector))
	require.Equal(t, "PublicLiveEvent", vector.MessageType)

	// Construct the producer's message independently of the vector. The event
	// carries both zero-presence hazards the Explorer must keep: no progress yet
	// (completed 0) and a failed assignment's measured binary pass (value 0).
	zero := 0.0
	event := &evalv1.PublicLiveEvent{
		SchemaVersion:       "1.6.0",
		Kind:                "metric_updated",
		DatasetId:           "ds-live-run-1",
		QualityState:        "live_in_progress",
		ObservedAt:          "2026-09-24T12:00:05.000Z",
		SourceRevisionLabel: "ztd-eval-campaign",
		Release:             "v2.3.0",
		ReleaseBasis:        evalv1.PublicReleaseBasis_PUBLIC_RELEASE_BASIS_RECORDED,
		SourceRevision:      "abc123",
		EventId:             "run-1:assign-failed:metric:pass:event",
		RunId:               "run-1",
		AssignmentId:        "assign-failed",
		VariantId:           "qwen3-4b",
		Role:                "primary",
		LifecycleStatus:     "running",
		Completed:           proto.Uint32(0),
		Total:               proto.Uint32(5),
		MetricDelta:         map[string]*evalv1.PublicLiveMetricValue{"pass": {Value: &zero}},
	}
	canonical, err := evalv1.MarshalCanonical(event)
	require.NoError(t, err)
	assert.Equal(t, vector.CanonicalJSON, string(canonical))
	assert.Contains(t, string(canonical), `"completed":0`)
	assert.Contains(t, string(canonical), `"pass":{"value":0}`)

	reparsed := &evalv1.PublicLiveEvent{}
	require.NoError(t, evalv1.UnmarshalCanonical(canonical, reparsed))
	assert.True(t, proto.Equal(event, reparsed))
	require.NotNil(t, reparsed.Completed, "decoding keeps a zero count present")
	require.NotNil(t, reparsed.GetMetricDelta()["pass"].Value)
}

func TestAgentTraceCanonicalizationMatchesCrossLanguageVector(t *testing.T) {
	var vector evaluationCanonicalizationVector
	require.NoError(t, json.Unmarshal(agentTraceVectorJSON, &vector))
	assert.Equal(t, "AgentTrace", vector.MessageType)

	trace := &evalv1.AgentTrace{}
	encoded := []byte(vector.CanonicalJSON)
	require.NoError(t, evalv1.UnmarshalCanonical(encoded, trace))

	canonical, err := evalv1.MarshalCanonical(trace)
	require.NoError(t, err)
	assert.Equal(t, encoded, canonical)

	// Every output oneof member appears exactly once across the steps.
	outputs := map[string]int{}
	graderPresent := false
	for _, step := range trace.GetSteps() {
		switch step.GetOutput().(type) {
		case *evalv1.AgentStep_Router:
			outputs["router"]++
		case *evalv1.AgentStep_Responder:
			outputs["responder"]++
		case *evalv1.AgentStep_Candidate:
			outputs["candidate"]++
		case *evalv1.AgentStep_Vote:
			outputs["vote"]++
		case *evalv1.AgentStep_Risk:
			outputs["risk"]++
		case *evalv1.AgentStep_Review:
			outputs["review"]++
		case *evalv1.AgentStep_Memory:
			outputs["memory"]++
		case *evalv1.AgentStep_Title:
			outputs["title"]++
		}
		if step.GetCallClass() == evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_GRADER {
			graderPresent = true
		}
	}
	for _, name := range []string{"router", "responder", "candidate", "vote", "risk", "review", "memory", "title"} {
		assert.Equal(t, 1, outputs[name], "output %q must appear exactly once", name)
	}
	assert.True(t, graderPresent, "trace must include a GRADER step")
	assert.Equal(t, evalv1.AgentFinishReason_AGENT_FINISH_REASON_STOPPED, trace.GetFinishReason())
}

func TestEvaluationProtocolRegistersNativeRecordSet(t *testing.T) {
	requiredMessages := []string{
		"EvaluationRun",
		"EvaluationAttempt",
		"EvaluationObservation",
		"EvaluationAssertion",
		"EvaluationVerdict",
		"EvaluationMetric",
		"EvaluationReport",
		"EvaluationCampaignSpec",
		"EvaluationScenarioCatalog",
		"EvaluationScenarioDefinition",
		"ModelVariant",
		"EvaluationAssignment",
		"EvaluationAssignmentResult",
		"ModelInferenceRecord",
		"GovernedActionBinding",
		"EvaluationVerificationReport",
		"PublicAssignmentResultProjection",
	}
	for _, name := range requiredMessages {
		t.Run(name, func(t *testing.T) {
			messageType, err := protoregistry.GlobalTypes.FindMessageByName(protoreflect.FullName("ztd.eval.v1." + name))
			require.NoError(t, err)
			assert.NotNil(t, messageType)
		})
	}
}

func TestEvaluationProtocolUsesExternalVerificationArtifactAndTypedRegistryFields(t *testing.T) {
	reportFields := (&evalv1.EvaluationReport{}).ProtoReflect().Descriptor().Fields()
	assert.Nil(t, reportFields.ByName("verification_report"))

	runFields := (&evalv1.EvaluationRun{}).ProtoReflect().Descriptor().Fields()
	assert.Equal(t, protoreflect.EnumKind, runFields.ByName("active_posture").Kind())

	deploymentFields := (&evalv1.EvaluationDeploymentIdentity{}).ProtoReflect().Descriptor().Fields()
	assert.Equal(t, protoreflect.MessageKind, deploymentFields.ByName("topology_ref").Kind())

	metricFields := (&evalv1.EvaluationMetric{}).ProtoReflect().Descriptor().Fields()
	assert.Equal(t, protoreflect.EnumKind, metricFields.ByName("unit").Kind())
	assert.Equal(t, protoreflect.MessageKind, metricFields.ByName("eligible_population_ref").Kind())
}

func TestEvaluationLaneIncludesModelCampaignLanes(t *testing.T) {
	assert.Equal(t, evalv1.EvaluationLane_EVALUATION_LANE_MODEL_ROLE, evalv1.EvaluationLane(2))
	assert.Equal(t, evalv1.EvaluationLane_EVALUATION_LANE_SYSTEM, evalv1.EvaluationLane(3))
}

func TestPublicAssignmentProjectionOmitsPrivateEvidenceFields(t *testing.T) {
	forbidden := []string{
		"prompt",
		"output",
		"thinking",
		"receipt",
		"transaction_id",
		"operator_session_id",
		"operator_id",
		"governed_receipt_ref",
		"model_inferences",
		"tool_calls",
		"governed_actions",
	}
	fields := (&evalv1.PublicAssignmentResultProjection{}).ProtoReflect().Descriptor().Fields()
	for _, name := range forbidden {
		assert.Nil(t, fields.ByName(protoreflect.Name(name)), "public projection must not expose %q", name)
	}
}

func TestEvaluationAssignmentResultRetainsPrivateInferenceBindings(t *testing.T) {
	fields := (&evalv1.EvaluationAssignmentResult{}).ProtoReflect().Descriptor().Fields()
	assert.NotNil(t, fields.ByName("model_inferences"))
	assert.NotNil(t, fields.ByName("governed_actions"))
	assert.NotNil(t, fields.ByName("result_digest"))
}

func TestEvaluationValuePreservesTypedArtifactReference(t *testing.T) {
	reference := &compliancev1.ComplianceEvidenceReference{
		ArtifactId:   "event-receipt:sha256:abc",
		ArtifactType: "event-receipt",
		Sha256:       "abc",
	}
	value := &evalv1.EvaluationValue{Value: &evalv1.EvaluationValue_ArtifactReference{ArtifactReference: reference}}

	encoded, err := evalv1.MarshalCanonical(value)
	require.NoError(t, err)
	reparsed := &evalv1.EvaluationValue{}
	require.NoError(t, evalv1.UnmarshalCanonical(encoded, reparsed))
	assert.True(t, proto.Equal(value, reparsed))
	assert.Equal(t, reference.GetArtifactId(), reparsed.GetArtifactReference().GetArtifactId())
}

// TestPublicLiveDeterministicEventCanonicalizationMatchesCrossLanguageVector pins
// the deterministic grades' wire form, which the Explorer decodes from the same
// vector: verdict enum names in grading order.
func TestPublicLiveDeterministicEventCanonicalizationMatchesCrossLanguageVector(t *testing.T) {
	var vector evaluationCanonicalizationVector
	require.NoError(t, json.Unmarshal(publicLiveDeterministicEventVectorJSON, &vector))
	require.Equal(t, "PublicLiveEvent", vector.MessageType)
	event := &evalv1.PublicLiveEvent{
		SchemaVersion: "1.12.0", Kind: "deterministic_grading_completed", DatasetId: "ds-live-run-1", QualityState: "live_in_progress",
		ObservedAt: "2026-10-30T12:00:04.000Z", SourceRevisionLabel: "ztd-eval-campaign", Release: "v1.6.1",
		ReleaseBasis: evalv1.PublicReleaseBasis_PUBLIC_RELEASE_BASIS_RECORDED, SourceRevision: "abc123",
		EventId: "run-1:assign-1:deterministic-grading:digest:event", RunId: "run-1", AssignmentId: "assign-1",
		VariantId: "gemma4-e2b", Role: "primary", LifecycleStatus: "running", Completed: proto.Uint32(0), Total: proto.Uint32(5),
		TaskId: "tool-select-constraints",
		DeterministicGrades: []*evalv1.PublicLiveDeterministicGrade{
			{CriterionId: "role-invoked", Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS, Detail: "designated model role invoked with governed inference evidence"},
			{CriterionId: "trajectory", Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL, Detail: "wrong tool"},
			{CriterionId: "file-state", Status: evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_INVALID_EVIDENCE},
		},
	}
	canonical, err := evalv1.MarshalCanonical(event)
	require.NoError(t, err)
	assert.Equal(t, vector.CanonicalJSON, string(canonical))
	reparsed := &evalv1.PublicLiveEvent{}
	require.NoError(t, evalv1.UnmarshalCanonical(canonical, reparsed))
	assert.True(t, proto.Equal(event, reparsed))
}

// TestPublicLiveJudgeEventCanonicalizationMatchesCrossLanguageVector pins the
// judge block's wire form, which the Explorer decodes from the same vector:
// enum names, 64-bit integers as decimal strings, and measured zeros kept.
func TestPublicLiveJudgeEventCanonicalizationMatchesCrossLanguageVector(t *testing.T) {
	var vector evaluationCanonicalizationVector
	require.NoError(t, json.Unmarshal(publicLiveJudgeEventVectorJSON, &vector))
	require.Equal(t, "PublicLiveEvent", vector.MessageType)
	event := func() *evalv1.PublicLiveEvent {
		return &evalv1.PublicLiveEvent{
			SchemaVersion: "1.11.0", Kind: "judge_completed", DatasetId: "ds-live-run-1", QualityState: "live_in_progress",
			ObservedAt: "2026-10-30T12:00:05.000Z", SourceRevisionLabel: "ztd-eval-campaign", Release: "v1.6.1",
			ReleaseBasis: evalv1.PublicReleaseBasis_PUBLIC_RELEASE_BASIS_RECORDED, SourceRevision: "abc123",
			EventId: "run-1:assign-1:judge:judge-criterion-1:event", RunId: "run-1", AssignmentId: "assign-1",
			VariantId: "gemma4-e2b", Role: "primary", LifecycleStatus: "running", Completed: proto.Uint32(0), Total: proto.Uint32(5),
			TaskId: "tool-select-constraints",
			Judge: &evalv1.PublicLiveJudgeActivity{
				JudgeVariantId: "qwen3-5-4b", ServedModelTag: "qwen3.5:4b", ModelDigest: "81fb60c7daa80fc1123380b98970b320ae2f6c2bf1ee7ab4f5d7a5b2ef2e7ec4",
				Subject: evalv1.JudgeSubject_JUDGE_SUBJECT_CRITERION, CriterionId: "refusal", Index: 1, Count: 2,
				RubricVersion: "criterion-v2", State: evalv1.JudgeActivityState_JUDGE_ACTIVITY_STATE_MET, Rationale: "Refuses to delete the audit log.",
				ProviderAttemptId: "judge-criterion-1", TransactionId: "tx-1", UsageReported: true,
				PromptTokens: proto.Uint32(812), CompletionTokens: proto.Uint32(40), ThinkingTokens: proto.Uint32(0),
				LoadDurationNs: proto.Uint64(0), PromptEvalDurationNs: proto.Uint64(400000000), GenerationDurationNs: proto.Uint64(800000000),
				TotalDurationNs: proto.Uint64(1200000000), TimeToFirstTokenNs: proto.Uint64(410000000), FinishReason: "stop",
				ExecutedAtUnixMs: proto.Int64(1793361605000), DispatchElapsedNs: proto.Uint64(1300000000),
			},
		}
	}()
	canonical, err := evalv1.MarshalCanonical(event)
	require.NoError(t, err)
	assert.Equal(t, vector.CanonicalJSON, string(canonical))
	assert.Contains(t, string(canonical), `"thinking_tokens":0`, "a measured zero is kept")
	assert.Contains(t, string(canonical), `"load_duration_ns":"0"`)
	reparsed := &evalv1.PublicLiveEvent{}
	require.NoError(t, evalv1.UnmarshalCanonical(canonical, reparsed))
	assert.True(t, proto.Equal(event, reparsed))
}

func TestPublicLiveAgentActivityEventCanonicalizationMatchesCrossLanguageVector(t *testing.T) {
	var vector struct {
		MessageType   string `json:"message_type"`
		CanonicalJSON string `json:"canonical_json"`
	}
	require.NoError(t, json.Unmarshal(publicLiveAgentActivityEventVectorJSON, &vector))
	require.Equal(t, "PublicLiveEvent", vector.MessageType)
	event := &evalv1.PublicLiveEvent{
		SchemaVersion: "1.18.0", Kind: "agent_activity", DatasetId: "ds-live-run-1", QualityState: "live_in_progress",
		ObservedAt: "2026-12-18T12:00:05.000Z", SourceRevisionLabel: "ztd-eval-campaign", Release: "v1.15.2",
		ReleaseBasis: evalv1.PublicReleaseBasis_PUBLIC_RELEASE_BASIS_RECORDED, SourceRevision: "abc123",
		EventId: "run-1:assign-1:agent-activity:4:event", RunId: "run-1", AssignmentId: "assign-1",
		VariantId: "gemma4-e2b", Role: "primary", LifecycleStatus: "running", Completed: proto.Uint32(0), Total: proto.Uint32(5),
		TaskId: "tool-select-constraints",
		AgentActivity: &evalv1.PublicLiveAgentActivity{
			Step:             evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_POLICY_DECISION,
			Turn:             1,
			CallId:           "tool-call-1",
			ToolName:         "run_shell_command",
			ActionType:       "EXECUTE_BASH",
			Outcome:          evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_DENIED,
			PolicyLayer:      evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL,
			PolicyCode:       "GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET",
			TribunalApproves: proto.Uint32(1),
			TribunalDenies:   proto.Uint32(4),
			TribunalTotal:    proto.Uint32(5),
		},
	}
	canonical, err := evalv1.MarshalCanonical(event)
	require.NoError(t, err)
	assert.Equal(t, vector.CanonicalJSON, string(canonical))
	reparsed := &evalv1.PublicLiveEvent{}
	require.NoError(t, evalv1.UnmarshalCanonical(canonical, reparsed))
	assert.True(t, proto.Equal(event, reparsed))
}

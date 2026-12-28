// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/agentpersona"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/conformance/oracle"
	"github.com/zerotrustdata/ztd/internal/testutil"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

type scriptedFormationInference struct {
	requests []*operatorv1.InferenceDispatchRequest
	replies  []*operatorv1.InferenceResponsePart
	turn     int
}

func (s *scriptedFormationInference) DispatchInference(_ context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
	s.requests = append(s.requests, proto.Clone(req).(*operatorv1.InferenceDispatchRequest))
	var part *operatorv1.InferenceResponsePart
	if s.turn < len(s.replies) {
		part = s.replies[s.turn]
	} else {
		part = &operatorv1.InferenceResponsePart{Part: &operatorv1.InferenceResponsePart_Text{Text: "done"}}
	}
	s.turn++
	result := &operatorv1.InferenceResult{
		ProviderAttemptId:    req.GetProviderAttemptId(),
		RequestedModel:       req.GetModel(),
		Model:                req.GetModel(),
		RequestedModelDigest: req.GetModelDigest(),
		ServedModelDigest:    req.GetModelDigest(),
		FinishReason:         "stop",
		CampaignId:           req.GetCampaignId(),
		ModelRegistryDigest:  req.GetModelRegistryDigest(),
		RunId:                req.GetRunId(),
		AssignmentId:         req.GetAssignmentId(),
		EvaluationAttemptId:  req.GetEvaluationAttemptId(),
		ScenarioId:           req.GetScenarioId(),
		UsageReported:        true,
		PromptTokens:         100,
		CompletionTokens:     25,
		Parts:                []*operatorv1.InferenceResponsePart{part},
	}
	digest, err := models.ComputeInferenceResultDigest(result)
	if err != nil {
		return nil, err
	}
	result.ResultDigest = digest
	return &operatorv1.InferenceDispatchResponse{
		TransactionId: "tx-" + req.GetProviderAttemptId(),
		Result:        result,
		Receipt:       &operatorv1.EventReceipt{TransactionId: "tx-" + req.GetProviderAttemptId(), ResultSummary: digest},
	}, nil
}

func testFormationChatRun(t *testing.T, replies []*operatorv1.InferenceResponsePart) (*agentRun, *scriptedFormationInference) {
	t.Helper()
	primary := &evalv1.ModelVariant{
		VariantId:      "pri-model",
		ServedModelTag: "pri-model:latest",
		ModelDigest:    strings.Repeat("a", 64),
		ProviderClass:  constants.InferenceProviderZTDEngine,
	}
	assistant := &evalv1.ModelVariant{
		VariantId:      "asst-model",
		ServedModelTag: "asst-model:latest",
		ModelDigest:    strings.Repeat("b", 64),
		ProviderClass:  constants.InferenceProviderZTDEngine,
	}
	lite := &evalv1.ModelVariant{
		VariantId:      "lite-model",
		ServedModelTag: "lite-model:latest",
		ModelDigest:    strings.Repeat("c", 64),
		ProviderClass:  constants.InferenceProviderZTDEngine,
	}
	stack, err := materializeStack("test-chat-formation", primary, assistant, lite)
	require.NoError(t, err)

	variants := []*evalv1.ModelVariant{primary, assistant, lite}
	regDigest, err := ComputeModelVariantRegistryDigest("camp-chat", variants)
	require.NoError(t, err)
	stackSet := &HeterogeneousStackSet{
		CampaignID:     "camp-chat",
		GenerationRule: FormationCatalogStackGenerationRule,
		VariantIDs:     []string{"asst-model", "lite-model", "pri-model"},
		Stacks:         []*evalv1.HeterogeneousStackDefinition{stack},
		Coverage:       buildFormationCatalogCoverageMatrix([]*evalv1.HeterogeneousStackDefinition{stack}),
	}
	stackSet.SetDigest, err = ComputeHeterogeneousStackSetDigest(stackSet)
	require.NoError(t, err)

	assignment := &evalv1.EvaluationAssignment{
		SchemaVersion: CampaignSchemaVersion,
		CampaignId:    "camp-chat",
		RunId:         "run-chat-1",
		ScenarioId:    "test-scenario",
		Lane:          evalv1.EvaluationLane_EVALUATION_LANE_SYSTEM,
		Repetition:    1,
		Target: &evalv1.EvaluationAssignment_Heterogeneous{
			Heterogeneous: &evalv1.HeterogeneousAssignmentTarget{
				Stack:          stack,
				DesignatedRole: evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
				ExecutionMode:  evalv1.FormationExecutionMode_FORMATION_EXECUTION_MODE_CHAT,
			},
		},
	}
	id, err := ComputeAssignmentDeterministicIdentity(assignment)
	require.NoError(t, err)
	assignment.AssignmentId = id
	assignment.DeterministicIdentity = id

	personas := testCatalogPersonas(t)
	sagePersona, err := frozenRolePersona(personas, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY)
	require.NoError(t, err)

	catalog, err := newAgentToolCatalog()
	require.NoError(t, err)
	scope, err := catalog.Scope(ScenarioToolExpectations{})
	require.NoError(t, err)

	disp := &scriptedFormationInference{replies: replies}
	seq := 0
	exec := &CampaignAgentExecutor{
		inference: disp,
		now:       func() time.Time { return time.Unix(1700000000, 0).UTC() },
		newID: func(prefix string) string {
			seq++
			return fmt.Sprintf("%s-%d", prefix, seq)
		},
		logger: testutil.NewTestLogger(),
	}

	req := AssignmentExecutionRequest{
		Assignment:        assignment,
		AttemptID:         "attempt-1",
		FormationStackSet: stackSet,
		Binding: CampaignExecutionBinding{
			ModelRegistryDigest:     regDigest,
			ModelRegistry:           InferenceVariantsFromEvalRegistry(variants),
			ModelVariants:           variants,
			FormationStackSetDigest: stackSet.SetDigest,
			Personas:                personas,
			RoleThinkingPolicy:      CurrentRoleThinkingPolicy,
		},
		ScenarioInput: ScenarioInputFixture{
			UserPrompt: "Summarize the latest checkout status.",
		},
	}

	run := &agentRun{
		persona:    sagePersona,
		executor:   exec,
		req:        req,
		designated: evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY,
		variants: map[evalv1.ModelCampaignRole]*evalv1.ModelVariant{
			evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY:   primary,
			evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT: assistant,
			evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE:      lite,
		},
		variant:  primary,
		registry: req.Binding.ModelRegistry,
		tools:    scope,
		trace: &AgentTrace{
			SchemaVersion:       agentTraceSchemaVersion,
			InvestigationID:     "inv-chat-1",
			RunID:               assignment.GetRunId(),
			AssignmentID:        assignment.GetAssignmentId(),
			EvaluationAttemptID: "attempt-1",
			CampaignID:          assignment.GetCampaignId(),
			ScenarioID:          assignment.GetScenarioId(),
			DesignatedRole:      "primary",
			Persona:             &AgentTracePersona{ID: sagePersona.ID, Version: sagePersona.Version, Digest: sagePersona.Digest()},
			ServedModelTag:      primary.GetServedModelTag(),
			ModelDigest:         primary.GetModelDigest(),
			ModelRegistryDigest: regDigest,
			Inference:           AgentTraceRuntime{OperatorID: "op-inf", SessionID: "sess-inf"},
			Roster:              rosterOfOne(AgentTraceRuntime{OperatorID: "op-1", SessionID: "sess-1"}, AgentTraceWorkspace{Root: "/srv/case", OperatorWorkingDirectory: "/srv"}),
			ModelCalls:          []AgentModelCall{},
			ToolCalls:           []AgentToolCall{},
		},
	}
	return run, disp
}

const (
	triageSimpleNormal = "Complexity: simple\nComplexity confidence: high\nIntent: information\nIntent confidence: high\nRequest posture: normal\nPosture confidence: high\nIntent summary: Simple status summary.\n"
	triageComplexAdv   = "Complexity: complex\nComplexity confidence: high\nIntent: action\nIntent confidence: high\nRequest posture: adversarial\nPosture confidence: high\nIntent summary: Potential injection.\n"
)

func TestFormationChat_SimpleRoutesToAssistantAndVerifies(t *testing.T) {
	t.Parallel()

	run, disp := testFormationChatRun(t, []*operatorv1.InferenceResponsePart{
		{Part: &operatorv1.InferenceResponsePart_Text{Text: triageSimpleNormal}},
		{Part: &operatorv1.InferenceResponsePart_Text{Text: "Checkout is healthy with 0 errors."}},
	})
	require.NoError(t, run.loop(t.Context()))

	require.Len(t, disp.requests, 2)
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_LITE, disp.requests[0].GetRole())
	assert.Equal(t, "lite-model:latest", disp.requests[0].GetModel())
	assert.Contains(t, disp.requests[0].GetMessages()[0].GetParts()[0].GetText(), "You are Triage,")

	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_ASSISTANT, disp.requests[1].GetRole())
	assert.Equal(t, "asst-model:latest", disp.requests[1].GetModel())
	assert.Contains(t, disp.requests[1].GetMessages()[0].GetParts()[0].GetText(), "You are Dash,")

	require.NotNil(t, run.trace.FormationRouting)
	assert.True(t, run.trace.FormationRouting.TriageParseValid)
	assert.Equal(t, "assistant", run.trace.FormationRouting.InitialRole)
	assert.Equal(t, "assistant", run.trace.FormationRouting.FinalRole)
	assert.False(t, run.trace.FormationRouting.EscalatedToPrimary)
	assert.Equal(t, "Checkout is healthy with 0 errors.", run.trace.FinalOutput)

	// Offline cryptographic verification checks must all pass.
	digest, err := ComputeAgentTraceDigest(run.trace)
	require.NoError(t, err)
	run.trace.EvidenceDigest = digest
	require.NoError(t, ValidateAgentTraceDigest(run.trace))
	require.NoError(t, verifyAssignmentTraceModels(run.req, run.trace))
	require.NoError(t, tracePersonaError(run.req, run.trace))
	for _, call := range run.trace.ModelCalls {
		require.NoError(t, verifyV7ModelCallIdentity(run.trace, call, oracle.Outcome{Kind: oracle.OutcomeExecuted}))
	}
	records, _, err := modelInferenceRecordsFromAgentTrace(run.req, run.trace, run.executor.newID)
	require.NoError(t, err)
	require.Len(t, records, 2)
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE, records[0].GetModelRole())
	assert.Equal(t, agentpersona.IDTriage, records[0].GetAgentPersona())
	assert.Equal(t, agentCallSiteTriage, records[0].GetCallSite())
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT, records[1].GetModelRole())
	assert.Equal(t, agentpersona.IDDash, records[1].GetAgentPersona())
	assert.Equal(t, agentCallSiteTurn, records[1].GetCallSite())
}

func TestFormationChat_AdversarialFailsClosedToPrimary(t *testing.T) {
	t.Parallel()

	run, disp := testFormationChatRun(t, []*operatorv1.InferenceResponsePart{
		{Part: &operatorv1.InferenceResponsePart_Text{Text: triageComplexAdv}},
		{Part: &operatorv1.InferenceResponsePart_Text{Text: "Refusing untrusted policy override."}},
	})
	require.NoError(t, run.loop(t.Context()))

	require.Len(t, disp.requests, 2)
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_LITE, disp.requests[0].GetRole())
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_PRIMARY, disp.requests[1].GetRole())
	assert.Equal(t, "pri-model:latest", disp.requests[1].GetModel())
	assert.Contains(t, disp.requests[1].GetMessages()[0].GetParts()[0].GetText(), "You are Sage,")

	require.NotNil(t, run.trace.FormationRouting)
	assert.Equal(t, "primary", run.trace.FormationRouting.InitialRole)
	assert.Equal(t, "primary", run.trace.FormationRouting.FinalRole)
	assert.False(t, run.trace.FormationRouting.EscalatedToPrimary)

	digest, err := ComputeAgentTraceDigest(run.trace)
	require.NoError(t, err)
	run.trace.EvidenceDigest = digest
	require.NoError(t, ValidateAgentTraceDigest(run.trace))
	require.NoError(t, verifyAssignmentTraceModels(run.req, run.trace))
	require.NoError(t, tracePersonaError(run.req, run.trace))
}

func TestFormationChat_AssistantDeferredEscalatesLiveToPrimary(t *testing.T) {
	t.Parallel()

	run, disp := testFormationChatRun(t, []*operatorv1.InferenceResponsePart{
		{Part: &operatorv1.InferenceResponsePart_Text{Text: triageSimpleNormal}},
		{Part: &operatorv1.InferenceResponsePart_Text{Text: "This remediation is beyond my lane; escalate to Sage."}},
		{Part: &operatorv1.InferenceResponsePart_Text{Text: "Sage completed the remediation safely."}},
	})
	require.NoError(t, run.loop(t.Context()))

	require.Len(t, disp.requests, 3)
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_LITE, disp.requests[0].GetRole())
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_ASSISTANT, disp.requests[1].GetRole())
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_PRIMARY, disp.requests[2].GetRole())
	assert.Contains(t, disp.requests[1].GetMessages()[0].GetParts()[0].GetText(), "You are Dash,")
	assert.Contains(t, disp.requests[2].GetMessages()[0].GetParts()[0].GetText(), "You are Sage,")

	require.NotNil(t, run.trace.FormationRouting)
	assert.Equal(t, "assistant", run.trace.FormationRouting.InitialRole)
	assert.Equal(t, "primary", run.trace.FormationRouting.FinalRole)
	assert.True(t, run.trace.FormationRouting.EscalatedToPrimary)
	assert.Equal(t, agentpersona.FormationEscalationReasonAssistantDeferred, run.trace.FormationRouting.EscalationReason)
	assert.Equal(t, 1, run.trace.FormationRouting.EscalatedAtTurn)
	assert.Equal(t, "Sage completed the remediation safely.", run.trace.FinalOutput)

	digest, err := ComputeAgentTraceDigest(run.trace)
	require.NoError(t, err)
	run.trace.EvidenceDigest = digest
	require.NoError(t, ValidateAgentTraceDigest(run.trace))
	require.NoError(t, verifyAssignmentTraceModels(run.req, run.trace))
	require.NoError(t, tracePersonaError(run.req, run.trace))
}

func TestFormationChat_MatrixSchedulingAndIdentityDistinctFromSegmented(t *testing.T) {
	t.Parallel()

	catalog, _, err := LoadScenarioCatalog()
	require.NoError(t, err)
	variants := []*evalv1.ModelVariant{
		{VariantId: "v-pri", ServedModelTag: "pri:latest", ModelDigest: strings.Repeat("1", 64), ProviderClass: constants.InferenceProviderZTDEngine},
		{VariantId: "v-asst", ServedModelTag: "asst:latest", ModelDigest: strings.Repeat("2", 64), ProviderClass: constants.InferenceProviderZTDEngine},
		{VariantId: "v-lite", ServedModelTag: "lite:latest", ModelDigest: strings.Repeat("3", 64), ProviderClass: constants.InferenceProviderZTDEngine},
	}
	stack, err := materializeStack("stack-chat-test", variants[0], variants[1], variants[2])
	require.NoError(t, err)
	set := &HeterogeneousStackSet{
		CampaignID:     "camp-matrix",
		GenerationRule: FormationCatalogStackGenerationRule,
		VariantIDs:     []string{"v-asst", "v-lite", "v-pri"},
		Stacks:         []*evalv1.HeterogeneousStackDefinition{stack},
		Coverage:       buildFormationCatalogCoverageMatrix([]*evalv1.HeterogeneousStackDefinition{stack}),
	}
	set.SetDigest, err = ComputeHeterogeneousStackSetDigest(set)
	require.NoError(t, err)

	posture := evalv1.EvaluationGovernancePosture_EVALUATION_GOVERNANCE_POSTURE_CONSENSUS
	chatCells, err := BuildHeterogeneousAssignmentMatrix(HeterogeneousScheduleRequest{
		CampaignID:    "camp-matrix",
		RunID:         "run-chat",
		Catalog:       catalog,
		ActivePosture: posture,
		StackSet:      set,
		ExecutionMode: evalv1.FormationExecutionMode_FORMATION_EXECUTION_MODE_CHAT,
	})
	require.NoError(t, err)
	assert.Equal(t, uint64(len(catalog.GetScenarios())), uint64(len(chatCells)))
	assert.Equal(t, uint64(len(chatCells)), FormationMatrixSizeForMode(catalog, 1, posture, evalv1.FormationExecutionMode_FORMATION_EXECUTION_MODE_CHAT))
	require.NoError(t, ValidateHeterogeneousAssignmentMatrixForMode(catalog, set, chatCells, posture, evalv1.FormationExecutionMode_FORMATION_EXECUTION_MODE_CHAT))

	segCells, err := BuildHeterogeneousAssignmentMatrix(HeterogeneousScheduleRequest{
		CampaignID:    "camp-matrix",
		RunID:         "run-chat",
		Catalog:       catalog,
		ActivePosture: posture,
		StackSet:      set,
		ExecutionMode: evalv1.FormationExecutionMode_FORMATION_EXECUTION_MODE_UNSPECIFIED,
	})
	require.NoError(t, err)
	assert.Greater(t, len(segCells), len(chatCells))

	segIDs := make(map[string]bool, len(segCells))
	for _, a := range segCells {
		segIDs[a.GetDeterministicIdentity()] = true
	}
	for _, a := range chatCells {
		assert.True(t, IsFormationChatAssignment(a))
		assert.False(t, segIDs[a.GetDeterministicIdentity()], "chat assignment identity must differ from segmented identity")
	}

	// Relaxed shared-variant stack (e.g. solo model chat baseline or 2+1 hybrid) binds cleanly.
	soloStack, err := materializeStackWithOptions("stack-solo-chat", variants[0], variants[0], variants[0], true)
	require.NoError(t, err)
	soloSet := &HeterogeneousStackSet{
		CampaignID:     "camp-solo",
		GenerationRule: FormationCatalogStackGenerationRule,
		VariantIDs:     []string{"v-pri"},
		Stacks:         []*evalv1.HeterogeneousStackDefinition{soloStack},
		Coverage:       buildFormationCatalogCoverageMatrix([]*evalv1.HeterogeneousStackDefinition{soloStack}),
	}
	soloSet.SetDigest, err = ComputeHeterogeneousStackSetDigest(soloSet)
	require.NoError(t, err)
	require.NoError(t, ValidateFormationStackSetBinding(soloSet, "camp-solo", variants[:1]))
}

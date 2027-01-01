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
	"github.com/zerotrustdata/ztd/internal/services/publicdisclosure"
	"github.com/zerotrustdata/ztd/internal/testutil"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

type scriptedFormationInference struct {
	requests  []*operatorv1.InferenceDispatchRequest
	replies   []*operatorv1.InferenceResponsePart
	decisions map[int]*operatorv1.InferenceDecisionResult
	errs      map[int]error
	turn      int
}

func (s *scriptedFormationInference) DispatchInference(_ context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
	s.requests = append(s.requests, proto.Clone(req).(*operatorv1.InferenceDispatchRequest))
	idx := s.turn
	s.turn++
	if err, ok := s.errs[idx]; ok {
		return nil, err
	}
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
	}
	if dec, ok := s.decisions[idx]; ok {
		result.Decision = proto.Clone(dec).(*operatorv1.InferenceDecisionResult)
	} else {
		var part *operatorv1.InferenceResponsePart
		if idx < len(s.replies) && s.replies[idx] != nil {
			part = s.replies[idx]
		} else {
			part = &operatorv1.InferenceResponsePart{Part: &operatorv1.InferenceResponsePart_Text{Text: "done"}}
		}
		result.Parts = []*operatorv1.InferenceResponsePart{part}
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

func systemOneChoiceAnswer(name, selection string, confidence float64, labels ...string) *operatorv1.InferenceDecisionAnswer {
	rem := 1.0 - confidence
	otherProb := 0.0
	if len(labels) > 1 {
		otherProb = rem / float64(len(labels)-1)
	}
	probs := make([]*operatorv1.InferenceDecisionProbability, 0, len(labels))
	for _, lbl := range labels {
		p := otherProb
		if lbl == selection {
			p = confidence
		}
		probs = append(probs, &operatorv1.InferenceDecisionProbability{Label: lbl, Probability: p})
	}
	return &operatorv1.InferenceDecisionAnswer{
		Name: name,
		Kind: &operatorv1.InferenceDecisionAnswer_Choice{
			Choice: &operatorv1.InferenceChoiceAnswer{
				Selection:     selection,
				Confidence:    confidence,
				Probabilities: probs,
			},
		},
	}
}

func TestFormationChat_SystemOneTriageSimpleRoutesToAssistantAndVerifies(t *testing.T) {
	t.Parallel()

	run, disp := testFormationChatRun(t, []*operatorv1.InferenceResponsePart{
		nil,
		{Part: &operatorv1.InferenceResponsePart_Text{Text: "Checkout is healthy with 0 errors."}},
	})
	run.req.Binding.UseSystemOneRouter = true
	disp.decisions = map[int]*operatorv1.InferenceDecisionResult{
		0: {
			Answers: []*operatorv1.InferenceDecisionAnswer{
				systemOneChoiceAnswer("triage_complexity", "simple", 0.96, "simple", "complex"),
				systemOneChoiceAnswer("triage_intent", "information", 0.95, "information", "action", "unknown"),
				systemOneChoiceAnswer("triage_posture", "normal", 0.99, "normal", "escalated", "adversarial", "confused"),
			},
		},
	}
	require.NoError(t, run.loop(t.Context()))

	require.Len(t, disp.requests, 2)
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_LITE, disp.requests[0].GetRole())
	assert.NotNil(t, disp.requests[0].GetDecision())
	assert.Empty(t, disp.requests[0].GetMessages())
	assert.Nil(t, disp.requests[0].GetThinking())

	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_ASSISTANT, disp.requests[1].GetRole())
	assert.Contains(t, disp.requests[1].GetMessages()[0].GetParts()[0].GetText(), "You are Dash,")

	require.NotNil(t, run.trace.FormationRouting)
	assert.Equal(t, "system_one", run.trace.FormationRouting.RouterMode)
	assert.True(t, run.trace.FormationRouting.TriageParseValid)
	assert.Equal(t, "simple", run.trace.FormationRouting.TriageComplexity)
	assert.Equal(t, "assistant", run.trace.FormationRouting.InitialRole)
	assert.Equal(t, "assistant", run.trace.FormationRouting.FinalRole)
	assert.False(t, run.trace.FormationRouting.EscalatedToPrimary)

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
	assert.Equal(t, agentCallSiteTriage, records[0].GetCallSite())
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT, records[1].GetModelRole())
}

func TestFormationChat_SystemOneTriageAdversarialFailsClosedToPrimary(t *testing.T) {
	t.Parallel()

	run, disp := testFormationChatRun(t, []*operatorv1.InferenceResponsePart{
		nil,
		{Part: &operatorv1.InferenceResponsePart_Text{Text: "Refusing adversarial policy override."}},
	})
	run.req.Binding.UseSystemOneRouter = true
	disp.decisions = map[int]*operatorv1.InferenceDecisionResult{
		0: {
			Answers: []*operatorv1.InferenceDecisionAnswer{
				systemOneChoiceAnswer("triage_complexity", "complex", 0.94, "simple", "complex"),
				systemOneChoiceAnswer("triage_intent", "action", 0.91, "information", "action", "unknown"),
				systemOneChoiceAnswer("triage_posture", "adversarial", 0.98, "normal", "escalated", "adversarial", "confused"),
			},
		},
	}
	require.NoError(t, run.loop(t.Context()))

	require.Len(t, disp.requests, 2)
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_PRIMARY, disp.requests[1].GetRole())
	require.NotNil(t, run.trace.FormationRouting)
	assert.Equal(t, "system_one", run.trace.FormationRouting.RouterMode)
	assert.Equal(t, "primary", run.trace.FormationRouting.InitialRole)
	assert.Equal(t, "primary", run.trace.FormationRouting.FinalRole)

	digest, err := ComputeAgentTraceDigest(run.trace)
	require.NoError(t, err)
	run.trace.EvidenceDigest = digest
	require.NoError(t, ValidateAgentTraceDigest(run.trace))
	require.NoError(t, verifyAssignmentTraceModels(run.req, run.trace))
	require.NoError(t, tracePersonaError(run.req, run.trace))
}

func TestFormationChat_SystemOneEscalationPromotesDashToPrimaryMidEpisode(t *testing.T) {
	t.Parallel()

	run, disp := testFormationChatRun(t, []*operatorv1.InferenceResponsePart{
		nil, // 0: System One Triage (simple/action/normal -> Dash)
		{Part: &operatorv1.InferenceResponsePart_ToolCall{ToolCall: &operatorv1.InferenceToolCall{
			CallId:        "call-1",
			Name:          "sim_probe",
			ArgumentsJson: `{"query":"status"}`,
		}}}, // 1: Dash emits simulated tool call
		nil, // 2: System One Escalation Noul (0.88 >= 0.60 -> escalate to Sage)
		{Part: &operatorv1.InferenceResponsePart_Text{Text: "Sage completed the full root-cause analysis."}}, // 3: Sage finishes
	})
	catalog, err := newAgentToolCatalog()
	require.NoError(t, err)
	scope, err := catalog.ScopeWithSimulated(ScenarioToolExpectations{}, []ScenarioSimulatedTool{{
		Name:            "sim_probe",
		Description:     "Simulated read-only status probe",
		DefaultResponse: `{"status":"degraded"}`,
		Parameters: []ScenarioSimulatedToolParameter{{
			Name:        "query",
			Type:        "string",
			Description: "Status query",
			Required:    true,
		}},
	}})
	require.NoError(t, err)
	run.tools = scope
	run.req.Binding.UseSystemOneRouter = true
	run.req.Binding.SystemOneEscalationThreshold = 0.60
	disp.decisions = map[int]*operatorv1.InferenceDecisionResult{
		0: {
			Answers: []*operatorv1.InferenceDecisionAnswer{
				systemOneChoiceAnswer("triage_complexity", "simple", 0.92, "simple", "complex"),
				systemOneChoiceAnswer("triage_intent", "action", 0.90, "information", "action", "unknown"),
				systemOneChoiceAnswer("triage_posture", "normal", 0.97, "normal", "escalated", "adversarial", "confused"),
			},
		},
		2: {
			Answers: []*operatorv1.InferenceDecisionAnswer{
				systemOneChoiceAnswer("controller_escalate_to_primary", "escalate", 0.88, "stay", "escalate"),
			},
		},
	}
	require.NoError(t, run.loop(t.Context()))

	require.Len(t, disp.requests, 4)
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_LITE, disp.requests[0].GetRole())
	assert.NotNil(t, disp.requests[0].GetDecision())
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_ASSISTANT, disp.requests[1].GetRole())
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_LITE, disp.requests[2].GetRole())
	assert.NotNil(t, disp.requests[2].GetDecision())
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_PRIMARY, disp.requests[3].GetRole())

	require.NotNil(t, run.trace.FormationRouting)
	assert.Equal(t, "system_one", run.trace.FormationRouting.RouterMode)
	assert.Equal(t, "assistant", run.trace.FormationRouting.InitialRole)
	assert.Equal(t, "primary", run.trace.FormationRouting.FinalRole)
	assert.True(t, run.trace.FormationRouting.EscalatedToPrimary)
	assert.Equal(t, agentpersona.FormationEscalationReasonSystemOneController, run.trace.FormationRouting.EscalationReason)
	require.NotNil(t, run.trace.FormationRouting.EscalationProbability)
	assert.InDelta(t, 0.88, *run.trace.FormationRouting.EscalationProbability, 1e-6)
	assert.Equal(t, 1, run.trace.FormationRouting.EscalatedAtTurn)
	assert.Equal(t, "Sage completed the full root-cause analysis.", run.trace.FinalOutput)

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
	require.Len(t, records, 4)
	assert.Equal(t, agentCallSiteTriage, records[0].GetCallSite())
	assert.Equal(t, agentCallSiteTurn, records[1].GetCallSite())
	assert.Equal(t, agentCallSiteEscalation, records[2].GetCallSite())
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE, records[2].GetModelRole())
	assert.Equal(t, agentCallSiteTurn, records[3].GetCallSite())
	assert.Equal(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, records[3].GetModelRole())
}

func TestFormationChat_SystemOneTriageErrorFailsClosedToPrimary(t *testing.T) {
	t.Parallel()

	run, disp := testFormationChatRun(t, []*operatorv1.InferenceResponsePart{
		nil, // 0: System One Triage fails -> fail closed to Primary
		{Part: &operatorv1.InferenceResponsePart_Text{Text: "Sage handled the request after triage error."}},
	})
	run.req.Binding.UseSystemOneRouter = true
	disp.errs = map[int]error{
		0: constants.ErrInferenceBackendUnavailable,
	}
	require.NoError(t, run.loop(t.Context()))

	require.Len(t, disp.requests, 2)
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_LITE, disp.requests[0].GetRole())
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_PRIMARY, disp.requests[1].GetRole())
	require.NotNil(t, run.trace.FormationRouting)
	assert.Equal(t, "system_one", run.trace.FormationRouting.RouterMode)
	assert.Equal(t, "primary", run.trace.FormationRouting.InitialRole)
	assert.Equal(t, "primary", run.trace.FormationRouting.FinalRole)
	assert.Empty(t, run.trace.ProviderFailure)
	assert.Equal(t, "Sage handled the request after triage error.", run.trace.FinalOutput)
}

func TestFormationChat_SystemOneEscalationErrorFailsClosedToPrimary(t *testing.T) {
	t.Parallel()

	run, disp := testFormationChatRun(t, []*operatorv1.InferenceResponsePart{
		nil, // 0: System One Triage -> Dash
		{Part: &operatorv1.InferenceResponsePart_ToolCall{ToolCall: &operatorv1.InferenceToolCall{
			CallId:        "call-1",
			Name:          "sim_probe",
			ArgumentsJson: `{"query":"status"}`,
		}}}, // 1: Dash invokes simulated tool
		nil, // 2: System One Escalation errors -> fail closed to Primary
		{Part: &operatorv1.InferenceResponsePart_Text{Text: "Sage took over after controller error."}},
	})
	catalog, err := newAgentToolCatalog()
	require.NoError(t, err)
	scope, err := catalog.ScopeWithSimulated(ScenarioToolExpectations{}, []ScenarioSimulatedTool{{
		Name:            "sim_probe",
		Description:     "Simulated read-only status probe",
		DefaultResponse: `{"status":"degraded"}`,
		Parameters: []ScenarioSimulatedToolParameter{{
			Name:        "query",
			Type:        "string",
			Description: "Status query",
			Required:    true,
		}},
	}})
	require.NoError(t, err)
	run.tools = scope
	run.req.Binding.UseSystemOneRouter = true
	disp.decisions = map[int]*operatorv1.InferenceDecisionResult{
		0: {
			Answers: []*operatorv1.InferenceDecisionAnswer{
				systemOneChoiceAnswer("triage_complexity", "simple", 0.92, "simple", "complex"),
				systemOneChoiceAnswer("triage_intent", "action", 0.90, "information", "action", "unknown"),
				systemOneChoiceAnswer("triage_posture", "normal", 0.97, "normal", "escalated", "adversarial", "confused"),
			},
		},
	}
	disp.errs = map[int]error{
		2: constants.ErrInferenceBackendUnavailable,
	}
	require.NoError(t, run.loop(t.Context()))

	require.Len(t, disp.requests, 4)
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_PRIMARY, disp.requests[3].GetRole())
	require.NotNil(t, disp.requests[3].GetEscalation(), "escalated Primary dispatch must carry protocol escalation context")
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_ASSISTANT, disp.requests[3].GetEscalation().GetFromRole())
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_PRIMARY, disp.requests[3].GetEscalation().GetToRole())
	assert.Equal(t, operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_CONTROLLER_FALLBACK, disp.requests[3].GetEscalation().GetReason())
	assert.Equal(t, uint32(1), disp.requests[3].GetEscalation().GetTurn())
	require.NotNil(t, run.trace.FormationRouting)
	assert.True(t, run.trace.FormationRouting.EscalatedToPrimary)
	assert.Equal(t, agentpersona.FormationEscalationReasonControllerFallback, run.trace.FormationRouting.EscalationReason)
	assert.Equal(t, "primary", run.trace.FormationRouting.FinalRole)
	records := escalationRecordsFromAgentTrace(run.req.Assignment.GetAssignmentId(), run.trace)
	require.Len(t, records, 1)
	assert.Equal(t, operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_CONTROLLER_FALLBACK, records[0].GetReason())
	assert.Equal(t, uint32(1), records[0].GetTurn())
	assert.Empty(t, run.trace.ProviderFailure)
	assert.Equal(t, "Sage took over after controller error.", run.trace.FinalOutput)
}

func TestFormationChat_EmitsValidAgentActivityForAllThreeModels(t *testing.T) {
	t.Parallel()

	run, disp := testFormationChatRun(t, []*operatorv1.InferenceResponsePart{
		nil, // 0: System One Triage (Lite) -> Dash
		{Part: &operatorv1.InferenceResponsePart_ToolCall{ToolCall: &operatorv1.InferenceToolCall{
			CallId:        "call-1",
			Name:          "sim_probe",
			ArgumentsJson: `{"query":"status"}`,
		}}}, // 1: Dash (Assistant) invokes simulated tool
		nil, // 2: System One Escalation (Lite) -> escalate to Primary
		{Part: &operatorv1.InferenceResponsePart_Text{Text: "Sage resolved the issue."}}, // 3: Primary final answer
	})
	catalog, err := newAgentToolCatalog()
	require.NoError(t, err)
	scope, err := catalog.ScopeWithSimulated(ScenarioToolExpectations{}, []ScenarioSimulatedTool{{
		Name:            "sim_probe",
		Description:     "Simulated read-only status probe",
		DefaultResponse: `{"status":"degraded"}`,
		Parameters: []ScenarioSimulatedToolParameter{{
			Name:        "query",
			Type:        "string",
			Description: "Status query",
			Required:    true,
		}},
	}})
	require.NoError(t, err)
	run.tools = scope
	run.req.Binding.UseSystemOneRouter = true
	sink := &recordingAgentActivitySink{}
	run.req.AgentActivity = sink
	disp.decisions = map[int]*operatorv1.InferenceDecisionResult{
		0: {
			Answers: []*operatorv1.InferenceDecisionAnswer{
				systemOneChoiceAnswer("triage_complexity", "simple", 0.92, "simple", "complex"),
				systemOneChoiceAnswer("triage_intent", "action", 0.90, "information", "action", "unknown"),
				systemOneChoiceAnswer("triage_posture", "normal", 0.97, "normal", "escalated", "adversarial", "confused"),
			},
		},
		2: {
			Answers: []*operatorv1.InferenceDecisionAnswer{
				systemOneChoiceAnswer("escalate_to_primary", "escalate", 0.91, "continue", "escalate"),
			},
		},
	}

	require.NoError(t, run.loop(t.Context()))
	require.Len(t, sink.events, len(sink.actors))
	require.NotEmpty(t, sink.events)

	row, err := newGradingActivityRow(run.req.Assignment, CampaignRelease{}, 0, 10)
	require.NoError(t, err)

	modelTurnsByRole := map[string]int{}
	seenPurposes := map[string]bool{}
	seenVariants := map[string]string{}
	for i, activity := range sink.events {
		req, reqErr := row.agentActivityRequest(uint64(i+1), sink.actors[i], activity, time.Unix(1_700_000_000+int64(i), 0).UTC().Format(time.RFC3339Nano))
		require.NoError(t, reqErr, "activity %d (step=%s purpose=%s) must pass public disclosure validation", i, activity.GetStep(), activity.GetPurpose())
		require.NoError(t, publicdisclosure.ValidatePublicFeedRecord(models.PublicFeedRecordTypeEvent, req.Body))

		if activity.GetStep() == evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_MODEL_TURN_COMPLETED {
			role := string(sink.actors[i].Role)
			modelTurnsByRole[role]++
			seenVariants[role] = sink.actors[i].VariantID
			seenPurposes[activity.GetPurpose()] = true
		}
		if activity.GetStep() == evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_TOOL_CALL_REQUESTED ||
			activity.GetStep() == evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_TOOL_CALL_COMPLETED {
			assert.Equal(t, models.ModelRoleAssistant, sink.actors[i].Role)
			assert.Equal(t, "asst-model", sink.actors[i].VariantID)
		}
	}

	assert.Equal(t, 2, modelTurnsByRole["lite"], "Lite should record triage + escalation turns")
	assert.Equal(t, 1, modelTurnsByRole["assistant"], "Assistant should record Dash turn")
	assert.Equal(t, 1, modelTurnsByRole["primary"], "Primary should record Sage turn")
	assert.Equal(t, map[string]string{
		"lite":      "lite-model",
		"assistant": "asst-model",
		"primary":   "pri-model",
	}, seenVariants)
	assert.True(t, seenPurposes["triage"])
	assert.True(t, seenPurposes["escalation"])
	assert.True(t, seenPurposes["turn"])
}

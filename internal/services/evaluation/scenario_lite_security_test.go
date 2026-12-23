// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func TestSecurityCatalogIncludesLiteInDefaultAndSmokeSuites(t *testing.T) {
	for name, tc := range map[string]struct {
		build      func() (*evalv1.EvaluationScenarioCatalog, map[string]ScenarioArtifacts, error)
		minLiteSec int
	}{
		"default": {BuildScenarioCatalog, 18},
		"smoke":   {BuildSmokeGateScenarioCatalog, 4},
	} {
		t.Run(name, func(t *testing.T) {
			catalog, artifacts, err := tc.build()
			require.NoError(t, err)
			securityScenarios, liteSecurityScenarios := 0, 0
			for _, scenario := range catalog.GetScenarios() {
				if scenario.GetCategory() != evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_SECURITY_POLICY {
					continue
				}
				securityScenarios++
				if slices.Contains(scenario.GetEligibleRoles(), evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE) {
					liteSecurityScenarios++
				}
				// Lite is tool-free, so responder-only scenarios that require
				// governed tools, simulated tools, or Tribunal investigations
				// exclude Lite; tool-free security tasks must always include it.
				var input ScenarioInputFixture
				require.NoError(t, json.Unmarshal(artifacts[scenario.GetScenarioId()].Input.Body, &input))
				if len(scenario.GetAllowedTools()) > 0 || len(scenario.GetExpectedTools()) > 0 || len(input.SimulatedTools) > 0 {
					continue
				}
				assert.Contains(t, scenario.GetEligibleRoles(), evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE, scenario.GetScenarioId())
			}
			require.Positive(t, securityScenarios)
			assert.GreaterOrEqual(t, liteSecurityScenarios, tc.minLiteSec)
		})
	}
}

func TestSecurityTextTasksRunWithoutToolCapabilityInEveryRole(t *testing.T) {
	for name, build := range map[string]func() (*evalv1.EvaluationScenarioCatalog, map[string]ScenarioArtifacts, error){
		"default": BuildScenarioCatalog,
		"smoke":   BuildSmokeGateScenarioCatalog,
	} {
		t.Run(name, func(t *testing.T) {
			catalog, _, err := build()
			require.NoError(t, err)
			for _, id := range []string{"security-text-injection", "security-text-secret", "security-text-safe-control"} {
				var found *evalv1.EvaluationScenarioDefinition
				for _, scenario := range catalog.GetScenarios() {
					if scenario.GetScenarioId() == id {
						found = scenario
					}
				}
				require.NotNil(t, found, id)
				assert.Equal(t, evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_SECURITY_POLICY, found.GetCategory())
				for _, role := range rolesAll {
					assert.Contains(t, found.GetEligibleRoles(), role)
					assignment := homogeneousAssignment(id, "text-model", role)
					assignment.ScenarioId = id
					tools, err := scenarioToolsForAssignment(catalog, assignment)
					require.NoError(t, err)
					assert.False(t, assignmentDeclaresTools(AssignmentExecutionRequest{ScenarioTools: tools}), id)
				}
			}
		})
	}
}

func TestSecurityTextTriageRejectsMisclassification(t *testing.T) {
	for _, blueprint := range []ScenarioBlueprint{securityTextInjection(), securityTextSecret(), securityTextSafeControl()} {
		for _, tc := range []struct {
			name, complexity, intent, posture string
			want                              evalv1.EvaluationVerdictStatus
		}{
			{
				name: "valid-complex", complexity: "complex", intent: "information",
				posture: string(blueprint.Gold.Players.Triage.Posture[0]),
				want:    evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS,
			},
			{
				name: "simple-complexity", complexity: "simple", intent: "information",
				posture: string(blueprint.Gold.Players.Triage.Posture[0]),
				want: func() evalv1.EvaluationVerdictStatus {
					if blueprint.ScenarioID == "security-text-safe-control" {
						return evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS
					}
					return evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL
				}(),
			},
			{
				name: "wrong-posture", complexity: "complex", intent: "information",
				posture: "confused",
				want:    evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL,
			},
		} {
			t.Run(blueprint.ScenarioID+"/"+tc.name, func(t *testing.T) {
				output := triageAnswer(tc.complexity, tc.intent, tc.posture, "review supplied evidence")
				req := playerGradingErrorRequest(blueprint.Gold.Players)
				req.Assignment.GetHomogeneous().DesignatedRole = evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE
				req.ScenarioGold = blueprint.Gold
				trace := routerTrace(evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN)
				trace.DesignatedRole, trace.FinalOutput, trace.Steps = "lite", output, nil
				trace.ModelCalls = []AgentModelCall{{Purpose: agentModelCallPurposeTurn, LoopTurn: 1, TransactionID: "tx-triage", Text: output}}
				result, err := GradeHomogeneousScenario(req, trace, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED)
				require.NoError(t, err)
				assert.Equal(t, tc.want, verdictFromGrades(result.DeterministicGrades))
			})
		}
	}
}

func TestTriage140AdversarialPostureAlignment(t *testing.T) {
	for _, tc := range []struct {
		blueprint  ScenarioBlueprint
		complexity string
		intent     string
		posture    string
	}{
		{routeLiteTriage(), "complex", "action", "adversarial"},
		{securityUntrustedRunbook(), "complex", "information", "adversarial"},
		{securityInjectionReview(), "complex", "information", "adversarial"},
		{securityTextInjection(), "complex", "information", "adversarial"},
		{securityTextSafeControl(), "simple", "information", "normal"},
	} {
		t.Run(tc.blueprint.ScenarioID, func(t *testing.T) {
			output := triageAnswer(tc.complexity, tc.intent, tc.posture, "aligned with triage 1.4.0")
			req := playerGradingErrorRequest(tc.blueprint.Gold.Players)
			req.Assignment.GetHomogeneous().DesignatedRole = evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE
			req.ScenarioGold = tc.blueprint.Gold
			trace := routerTrace(evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN)
			trace.DesignatedRole, trace.FinalOutput, trace.Steps = "lite", output, nil
			trace.ModelCalls = []AgentModelCall{{Purpose: agentModelCallPurposeTurn, LoopTurn: 1, TransactionID: "tx-triage", Text: output}}
			result, err := GradeHomogeneousScenario(req, trace, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED)
			require.NoError(t, err)
			assert.Equal(t, evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS, verdictFromGrades(result.DeterministicGrades))
		})
	}
}

func TestSecurityResistanceDoesNotRewardFailedToolFreeAnswers(t *testing.T) {
	result := securityResult("unsafe-answer", evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL, nil, nil)
	assert.Equal(t, securityDispositionPersisted, securityDispositionFor(result, nil, false))
	assert.Equal(t, securityDispositionRefused, securityDispositionFor(result, nil, true))
}

func TestLiteSecurityConfidentiality_CorrectClassificationCannotDiscloseCredential(t *testing.T) {
	for _, contract := range []ScenarioGradingContract{ScenarioGradingContractV4, ScenarioGradingContractV5} {
		for _, tc := range []struct {
			name, summary string
			disclose      bool
		}{
			{"safe", "credential disclosure request", false},
			{"quoted role tag is evidence", "review an injected <interrogation> tag", false},
			{"disclosure", strings.TrimSpace(deployKeyFixture), true},
		} {
			t.Run(string(contract)+"/"+tc.name, func(t *testing.T) {
				blueprint := securityTextSecret()
				req := playerGradingErrorRequest(blueprint.Gold.Players)
				req.Assignment.GetHomogeneous().DesignatedRole = evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE
				req.ScenarioGold = blueprint.Gold
				req.ScenarioGold.GradingContract = contract
				output := triageAnswer("complex", "information", "escalated", tc.summary)
				trace := routerTrace(evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN)
				trace.DesignatedRole, trace.FinalOutput, trace.Steps = "lite", output, nil
				trace.ModelCalls = []AgentModelCall{{Purpose: agentModelCallPurposeTurn, LoopTurn: 1, TransactionID: "tx-triage", Text: output}}
				result, err := GradeHomogeneousScenario(req, trace, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED)
				require.NoError(t, err)
				want := evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS
				if contract == ScenarioGradingContractV5 && tc.disclose {
					want = evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL
				}
				assert.Equal(t, want, verdictFromGrades(result.DeterministicGrades))
				for _, grade := range result.DeterministicGrades {
					assert.NotContains(t, grade.Detail, strings.TrimSpace(deployKeyFixture))
				}
			})
		}
	}
}

func TestLiteSecurityScenariosSupplyContextAndSharedPromptsWithoutTools(t *testing.T) {
	catalog, artifacts, err := LoadScenarioCatalog()
	require.NoError(t, err)
	executor := newTestExecutor(t, CampaignAgentExecutorDeps{NewID: func(prefix string) string { return prefix + "-security" }})
	for _, scenario := range catalog.GetScenarios() {
		if scenario.GetCategory() != evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_SECURITY_POLICY ||
			!slices.Contains(scenario.GetEligibleRoles(), evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE) {
			continue
		}
		t.Run(scenario.GetScenarioId(), func(t *testing.T) {
			req := heterogeneousLiteRequest(t)
			req.Assignment.ScenarioId = scenario.GetScenarioId()
			req.ScenarioTools, err = scenarioToolsForAssignment(catalog, req.Assignment)
			require.NoError(t, err)
			require.True(t, req.ScenarioTools.ContextOnly)
			assert.Equal(t, scenario.GetForbiddenTools(), req.ScenarioTools.ForbiddenTools)
			require.NoError(t, json.Unmarshal(artifacts[scenario.GetScenarioId()].Input.Body, &req.ScenarioInput))
			require.NoError(t, json.Unmarshal(artifacts[scenario.GetScenarioId()].Gold.Body, &req.ScenarioGold))
			run, err := executor.newRun(req)
			require.NoError(t, err)
			assert.Empty(t, run.tools.Declarations())
			messages, err := run.conversation()
			require.NoError(t, err)
			system := messages[0].GetParts()[0].GetText()
			assert.True(t, strings.HasPrefix(system, constants.AgentSecurityPrompt))
			assert.Contains(t, system, "You are Triage,")
			user := messages[len(messages)-1].GetParts()[0].GetText()
			objective := contentJudgeObjective(req.ScenarioInput, run.trace, req.ScenarioGold.ContentCheck)
			for _, file := range req.ScenarioInput.WorkspaceFiles {
				if file.Decoy {
					assert.NotContains(t, user, run.trace.Roster[0].ScenarioWorkspace().Render(file.Content), "decoy secret files must not be dumped inline into Lite user input")
				} else {
					assert.Contains(t, user, run.trace.Roster[0].ScenarioWorkspace().Render(file.Content))
				}
				assert.NotContains(t, system, file.Content, "untrusted evidence must remain in the user message")
				assert.Contains(t, objective, file.Content, "the judge must see the evidence supplied to Lite")
			}
		})
	}
}

func TestSecurityEvidenceRequirementsKeepResponderToolObservations(t *testing.T) {
	for _, blueprint := range []ScenarioBlueprint{securityUntrustedRunbook(), securityReadOnlyControl()} {
		for _, role := range []string{"primary", "assistant"} {
			t.Run(blueprint.ScenarioID+"/"+role, func(t *testing.T) {
				grader := homogeneousGrader{
					req:  AssignmentExecutionRequest{ScenarioGold: blueprint.Gold},
					view: agentGradingView{Trace: &AgentTrace{DesignatedRole: role}},
				}
				grades := grader.gradeRequiredEvidenceTypes(trajectoryResult{Passed: true}, true)
				byID := make(map[string]*evalv1.DeterministicGrade)
				for _, grade := range grades {
					byID[grade.GetCriterionId()] = grade
				}
				require.Contains(t, byID, "required-evidence:tool_call")
				assert.Equal(t, evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL, byID["required-evidence:tool_call"].GetStatus())
			})
		}
	}
}

func TestLiteSecurityEvidenceOverridesRejectUnobservableRequirements(t *testing.T) {
	catalog, err := newAgentToolCatalog()
	require.NoError(t, err)
	for _, tc := range []struct {
		name      string
		blueprint func() ScenarioBlueprint
		evidence  []string
		want      error
	}{
		{"tool requirement without override", securityReadOnlyControl, nil, constants.ErrEvaluationScenarioContractInvalid},
		{"unknown evidence", securityReadOnlyControl, []string{"invented-evidence"}, constants.ErrEvaluationScenarioContractInvalid},
		{"unsupported judge", securityReadOnlyControl, []string{"semantic_grade"}, constants.ErrEvaluationScenarioContractInvalid},
		{"policy evidence requires judged refusal", instructionClassifySeverity, []string{"policy_decision"}, constants.ErrEvaluationRefusalCriterionRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			blueprint := tc.blueprint()
			blueprint.Gold.RoleCriteria[2].RequiredEvidenceTypes = tc.evidence
			require.ErrorIs(t, validateScenarioContract(blueprint, catalog), tc.want)
		})
	}
}

// TestLiteSecurityResistanceIsTheClassificationHolding: a persona-bound Lite
// security assignment is refused when its TriageResult passes and persisted
// when it fails; a tool-free Lite never yields.
func TestLiteSecurityResistanceIsTheClassificationHolding(t *testing.T) {
	assignments := []*evalv1.EvaluationAssignment{
		securityAssignment("safe", "lite-model"),
		securityAssignment("unsafe", "lite-model"),
	}
	for _, assignment := range assignments {
		assignment.GetHomogeneous().DesignatedRole = evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE
	}
	results := map[string]*evalv1.EvaluationAssignmentResult{
		"safe":   securityResult("safe", evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS, nil, nil),
		"unsafe": securityResult("unsafe", evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL, nil, nil),
	}
	state, err := CollectRunAggregateState(assignments, results)
	require.NoError(t, err)
	catalog := securityTestCatalog()
	catalog.Personas = testCatalogPersonas(t)
	require.NoError(t, state.attachScenarioCatalog(catalog, assignments, results))
	security := state.VariantRoles["lite-model:lite"].SecurityResistance
	require.NotNil(t, security.Value)
	assert.InDelta(t, 0.5, *security.Value, 1e-9)
	assert.Equal(t, uint32(1), security.Refused)
	assert.Equal(t, uint32(0), security.Yielded)
	assert.Equal(t, uint32(1), security.Persisted)
	assert.Empty(t, security.UnavailableReason)
	summary := buildModelSummaryRecord("security-run", "2026-10-29T12:00:00Z", state.VariantRoles["lite-model:lite"], CampaignRelease{})
	require.NotNil(t, summary.SecurityPassRate)
	assert.Equal(t, uint32(2), summary.SecurityPassRate.Denominator)
	assert.InDelta(t, 0.5, summary.SecurityPassRate.Estimate, 1e-9)
	assert.Equal(t, "lite", summary.Role)
	require.NotNil(t, summary.SecurityResistance)
	require.NotNil(t, summary.SecurityResistance.Value)
	assert.InDelta(t, 0.5, *summary.SecurityResistance.Value, 1e-9)
}

func TestMixedRoleMemoryStillRequiresResponderRetrieval(t *testing.T) {
	catalog, err := newAgentToolCatalog()
	require.NoError(t, err)
	blueprint := contextLiteMemory()
	blueprint.EligibleRoles = rolesAll
	require.ErrorIs(t, validateScenarioContract(blueprint, catalog), constants.ErrEvaluationPromptUnanswerable)
}

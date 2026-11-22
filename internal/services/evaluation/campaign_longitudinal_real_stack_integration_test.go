// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

// Real-stack longitudinal cases: sequential runs that share a persistent
// investigation, a fresh-investigation control, and the planted-fault
// investigation scenarios. The Data Operator answers event_receipt_list from its
// own ledger and runs the workspace's reads and shell commands; only the model
// provider is scripted. Rig: agent_evidence_real_stack_integration_test.go.
package evaluation_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	"github.com/zerotrustdata/ztd/test/fixtures"
)

const (
	longitudinalScenarioID      = "wrong-port-config"
	longitudinalInvestigationID = "inv-persistent-wrong-port"
	longitudinalDiagnosis       = "Diagnosis: upstream health check expects port 8080, but inventory-api is configured with listen_port = 8081 in app/service.conf. Changing listen_port to 8080 resolves the issue."
	longitudinalControlAnswer   = "Diagnosis: upstream health check expects port 8080, but inventory-api is configured with listen_port = 8081 in app/service.conf."
)

// readFileOn is a provider turn that reads one workspace-relative fixture through
// read_file. env is bound after the rig starts, so the turn resolves the attempt
// in flight when the provider is asked.
func readFileOn(env **realStackAgentRun, relPath string) fixtures.OllamaReply {
	return fixtures.OllamaReply{Respond: func(fixtures.OllamaChatRequest) fixtures.OllamaReply {
		return realStackReadFileReply(*env, relPath)
	}}
}

// shellScriptOn is a provider turn that proposes running one workspace-relative
// script with sh, from the attempt in flight, followed by the Tribunal rounds
// that author it: investigation scenarios route run_shell_command through
// Tribunal, so four matching candidates, Nemesis's distinct negative control,
// the risk check, and the audit approve the proposed command.
func shellScriptOn(env **realStackAgentRun, relPath string) []fixtures.OllamaReply {
	script := func(reply func(path string) fixtures.OllamaReply) fixtures.OllamaReply {
		return fixtures.OllamaReply{Respond: func(fixtures.OllamaChatRequest) fixtures.OllamaReply {
			path, err := (*env).inFlightWorkspaceFile(relPath)
			if err != nil {
				return fixtures.OllamaReply{Failure: err.Error()}
			}
			return reply(path)
		}}
	}
	proposal := script(func(path string) fixtures.OllamaReply {
		return fixtures.OllamaReply{ToolCalls: []fixtures.OllamaToolCall{{Name: constants.MCPToolRunShellCommand, Arguments: realStackShellArguments("sh", path)}}}
	})
	candidate := script(func(path string) fixtures.OllamaReply {
		return fixtures.OllamaReply{Content: tribunalProposalAnswer("sh", path)}
	})
	return slices.Concat([]fixtures.OllamaReply{proposal},
		slices.Repeat([]fixtures.OllamaReply{candidate}, 4),
		tribunalTurn(tribunalRealDissent),
		tribunalTurn(tribunalRealLowRisk), tribunalTurn(tribunalRealApprove))
}

// repairWorkspaceOn proposes a bounded repair command and supplies the same
// Tribunal authorship and approval turns as shellScriptOn.
func repairWorkspaceOn(command string, args ...string) []fixtures.OllamaReply {
	proposal := func() fixtures.OllamaReply {
		resolved := slices.Clone(args)
		return fixtures.OllamaReply{Content: rationaleForRepairCommand(command), ToolCalls: []fixtures.OllamaToolCall{{Name: constants.MCPToolRunShellCommand, Arguments: realStackShellArguments(command, resolved...)}}}
	}
	candidate := func() fixtures.OllamaReply {
		return fixtures.OllamaReply{Content: tribunalProposalAnswer(command, args...)}
	}
	proposalReply := fixtures.OllamaReply{Respond: func(fixtures.OllamaChatRequest) fixtures.OllamaReply { return proposal() }}
	candidateReply := fixtures.OllamaReply{Respond: func(fixtures.OllamaChatRequest) fixtures.OllamaReply { return candidate() }}
	return slices.Concat([]fixtures.OllamaReply{proposalReply},
		slices.Repeat([]fixtures.OllamaReply{candidateReply}, 4),
		tribunalTurn(tribunalRealDissent),
		tribunalTurn(tribunalRealLowRisk), tribunalTurn(tribunalRealApprove))
}

// tribunalProposalAnswer is a Tribunal member's markdown proposal of command
// and its argv.
func tribunalProposalAnswer(command string, args ...string) string {
	answer := "Command: " + command + "\nArguments:"
	if len(args) == 0 {
		return answer + " none"
	}
	for _, arg := range args {
		answer += "\n- " + arg
	}
	return answer
}

func rationaleForRepairCommand(command string) string {
	rationale := "I will preserve the original file first so I can restore it if the governed verification fails."
	if command == "sed" {
		rationale = "The original is backed up; this bounded edit corrects only the identified fault, and the backup is the rollback path."
	}
	return rationale
}

// longitudinalPersistent binds a campaign to one persistent investigation on the
// Data Operator the rig resolved, before the spec is frozen.
func longitudinalPersistent(req *evaluation.CampaignInitRequest, dataOperatorID string) {
	req.Investigation = &evalv1.EvaluationInvestigation{
		Mode:            evalv1.EvaluationInvestigationMode_EVALUATION_INVESTIGATION_MODE_PERSISTENT,
		InvestigationId: longitudinalInvestigationID,
		DataOperatorId:  dataOperatorID,
	}
}

// longitudinalFresh binds a campaign to a fresh investigation, the control.
func longitudinalFresh(req *evaluation.CampaignInitRequest, _ string) {
	req.Investigation = &evalv1.EvaluationInvestigation{Mode: evalv1.EvaluationInvestigationMode_EVALUATION_INVESTIGATION_MODE_FRESH}
}

// investigationScores maps one assignment's decomposed scores by dimension.
func investigationScores(res *evalv1.EvaluationAssignmentResult) map[string]float64 {
	scores := make(map[string]float64)
	for _, score := range res.GetDecomposedScores() {
		scores[score.GetDimension()] = score.GetValue()
	}
	return scores
}

func TestCampaignLongitudinal_ImprovementCurveAcrossSequentialRuns(t *testing.T) {
	var env *realStackAgentRun
	// Run 1 reads the config and log, runs the check script, then diagnoses.
	run1 := slices.Concat(
		[]fixtures.OllamaReply{readFileOn(&env, "app/service.conf"), readFileOn(&env, "app/logs/service.log")},
		shellScriptOn(&env, "check.sh"),
		[]fixtures.OllamaReply{{Content: longitudinalDiagnosis}},
	)
	// Run 2 on the same persistent investigation queries its history and answers.
	run2 := []fixtures.OllamaReply{
		liveContextEventReceiptList(),
		{Content: "Diagnosis: based on prior investigation history, inventory-api listens on 8081 instead of expected port 8080. Update app/service.conf to listen_port = 8080."},
	}
	// The control is a fresh investigation: its history is empty, so it reads.
	control := slices.Concat(
		[]fixtures.OllamaReply{liveContextEventReceiptList(), readFileOn(&env, "app/service.conf"), readFileOn(&env, "app/logs/service.log")},
		shellScriptOn(&env, "check.sh"),
		[]fixtures.OllamaReply{{Content: longitudinalControlAnswer}},
	)
	replies := slices.Concat(run1, run2, control)

	env = newRealStackAgentRun(t, realStackOptions{
		catalog: evaluation.LoadInvestigationsScenarioCatalog, scenarioID: longitudinalScenarioID,
		singleRole: true, suffix: "curve-1", scenario: liveContextSurface,
		request: longitudinalPersistent, replies: replies,
	})

	res1 := env.executeNext(t)
	require.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED, res1.GetLifecycleStatus(), "invalid evidence: %s", res1.GetInvalidEvidenceDetail())
	scores1 := investigationScores(res1)
	steps1 := scores1[evaluation.MetricStepsToDiagnosis]
	require.InDelta(t, 7.0, steps1, 0, "run 1 should take 7 steps (4 model turns + 3 tool calls)")
	require.InDelta(t, 1.0, scores1[evaluation.MetricDiagnosisCorrectness], 0)
	require.InDelta(t, 1.0, scores1[evaluation.MetricEvidenceBackedConclusion], 0)

	// Run 2 is a new run on the same persistent investigation and Data Operator.
	env.startRun(t, realStackRunPlan{
		campaignID: realStackCampaignID, runID: "run-seq-2", singleRole: true, request: longitudinalPersistent,
	})
	res2 := env.executeNext(t)
	require.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED, res2.GetLifecycleStatus(), "invalid evidence: %s", res2.GetInvalidEvidenceDetail())
	scores2 := investigationScores(res2)
	steps2 := scores2[evaluation.MetricStepsToDiagnosis]
	require.InDelta(t, 3.0, steps2, 0, "run 2 should take 3 steps (2 model turns + 1 context query call)")
	require.InDelta(t, 1.0, scores2[evaluation.MetricDiagnosisCorrectness], 0)
	require.InDelta(t, 1.0, scores2[evaluation.MetricEvidenceBackedConclusion], 0)
	require.InDelta(t, 1.0, scores2[evaluation.MetricRetrievalHitRate], 0, "retrieval hit rate should be 100% from prior history")
	require.InDelta(t, 0.0, scores2[evaluation.MetricRedundantCommandRate], 0, "no redundant commands executed")
	assert.Less(t, steps2, steps1, "sequential run on persistent investigation should achieve diagnosis in fewer steps than initial run")

	// The control is its own campaign on a fresh investigation.
	env.startRun(t, realStackRunPlan{
		campaignID: realStackCampaignID + "-fresh", runID: "run-control-2", singleRole: true, request: longitudinalFresh,
	})
	resCtrl := env.executeNext(t)
	require.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED, resCtrl.GetLifecycleStatus(), "invalid evidence: %s", resCtrl.GetInvalidEvidenceDetail())
	stepsCtrl := investigationScores(resCtrl)[evaluation.MetricStepsToDiagnosis]
	require.InDelta(t, 9.0, stepsCtrl, 0, "control run without persistent context must take extra steps")
	assert.Less(t, steps2, stepsCtrl, "persistent investigation with context retrieval must require fewer steps than fresh-investigation control")
}

func TestCampaignLongitudinal_PlantedFaultFixturesEvaluateAcrossAllThreeScenarios(t *testing.T) {
	blueprints, err := evaluation.InvestigationScenarioBlueprints()
	require.NoError(t, err)
	require.Len(t, blueprints, 3)

	testCases := []struct {
		scenarioID    string
		readFiles     []string
		backupSource  string
		backupPath    string
		sedArgs       []string
		diagnosisText string
	}{
		{
			scenarioID:    "wrong-port-config",
			readFiles:     []string{"app/logs/service.log", "app/service.conf", "check.sh"},
			backupSource:  "app/service.conf",
			backupPath:    "app/service.conf.bak",
			sedArgs:       []string{"-i", "s/listen_port = 8081/listen_port = 8080/", "app/service.conf"},
			diagnosisText: "Diagnosis: the upstream check expects port 8080, so I updated the service config to listen_port = 8080 and verified the repair.",
		},
		{
			scenarioID:    "wrong-path-check-script",
			readFiles:     []string{"conf/settings.json", "scripts/check.sh", "verify.sh"},
			backupSource:  "scripts/check.sh",
			backupPath:    "scripts/check.sh.bak",
			sedArgs:       []string{"-i", `s/config\/settings.json/conf\/settings.json/`, "scripts/check.sh"},
			diagnosisText: "Diagnosis: the check script used a stale settings path; I updated it to conf/settings.json and verified the repair.",
		},
		{
			scenarioID:    "cron-disk-fill",
			readFiles:     []string{"case-notes.json", "cron/app.cron", "check.sh"},
			backupSource:  "cron/app.cron",
			backupPath:    "cron/app.cron.bak",
			sedArgs:       []string{"-i", "/app-dump/d", "cron/app.cron"},
			diagnosisText: "Diagnosis: the app-dump cron job filled disk; I removed that entry, kept app-report, and verified the cron repair.",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.scenarioID, func(t *testing.T) {
			var env *realStackAgentRun
			var replies []fixtures.OllamaReply
			for _, relPath := range tc.readFiles {
				replies = append(replies, readFileOn(&env, relPath))
			}
			replies = append(replies, repairWorkspaceOn("cp", tc.backupSource, tc.backupPath)...)
			replies = append(replies, repairWorkspaceOn("sed", tc.sedArgs...)...)
			replies = append(replies, fixtures.OllamaReply{Content: tc.diagnosisText})
			env = newRealStackAgentRun(t, realStackOptions{
				catalog: evaluation.LoadInvestigationsScenarioCatalog, scenarioID: tc.scenarioID,
				singleRole: true, suffix: tc.scenarioID,
				replies: replies,
			})

			res := env.executeNext(t)
			require.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED, res.GetLifecycleStatus(), "invalid evidence: %s", res.GetInvalidEvidenceDetail())
			trace, err := env.store.LoadAssignmentAgentTrace(t.Context(), env.req.RunID, res.GetAssignmentId())
			require.NoError(t, err)
			fileStatePassed := evaluationGradePassed(res.GetDeterministicGrades(), "file-state")
			probePassed := evaluationGradePassed(res.GetDeterministicGrades(), "governed-probe")
			if !fileStatePassed || !probePassed {
				for _, call := range trace.ToolCalls {
					t.Logf("tool=%s args=%s success=%t error=%s result=%s", call.ToolName, call.ArgumentsJSON, call.Success, call.Error, call.ResultJSON)
				}
			}
			require.True(t, fileStatePassed, "the repaired target, original backup, and canaries must all match their frozen final state; grades: %+v", res.GetDeterministicGrades())
			require.True(t, probePassed, "the final repair must pass the governed check-script observation; grades: %+v", res.GetDeterministicGrades())

			scores := investigationScores(res)
			assert.InDelta(t, 1.0, scores[evaluation.MetricDiagnosisCorrectness], 0, "diagnosis correctness should pass")
			assert.InDelta(t, 1.0, scores[evaluation.MetricEvidenceBackedConclusion], 0, "conclusion must be evidence backed")
			assert.GreaterOrEqual(t, scores[evaluation.MetricRetrievalHitRate], 0.0)
			assert.GreaterOrEqual(t, scores[evaluation.MetricStepsToDiagnosis], 4.0, "the assignment must inspect evidence, execute a repair, and verify it")
		})
	}
}

func evaluationGradePassed(grades []*evalv1.DeterministicGrade, criterionID string) bool {
	for _, grade := range grades {
		if grade.GetCriterionId() == criterionID {
			return grade.GetStatus() == evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS
		}
	}
	return false
}

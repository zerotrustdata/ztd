// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"fmt"
	"path"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/investigation"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// InvestigationsSuiteID identifies the core suite of planted-fault investigation scenarios.
const InvestigationsSuiteID = "investigations"

// InvestigationsScenarioCount is the number of core built-in planted-fault
// investigations (eval/investigations), also carried in full-suite.
const InvestigationsScenarioCount = 15

// InvestigationsExtendedSuiteID holds the complete multi-turn Operator
// investigation corpus: the 15 core investigations plus 40 extended production
// outage and cybersecurity DFIR investigations (55 scenarios total). It stays
// outside full-suite so full-suite remains bounded in wall-clock time.
const (
	InvestigationsExtendedSuiteID      = "investigations-extended"
	InvestigationsExtendedSuiteVersion = "1.2.0"
	InvestigationsExtendedCount        = 55

	// SecurityInvestigationsSuiteID is the cybersecurity / DFIR subset of
	// investigations-extended: 20 multi-turn Operator incident-response cases.
	SecurityInvestigationsSuiteID      = "security-investigations"
	SecurityInvestigationsSuiteVersion = "1.2.0"
	SecurityInvestigationsCount        = 20
)

// investigationScenarioVersion binds the repair, memory, canary and remote
// verification contracts together. 2.4.0 grades under grading-contract.v6;
// 2.5.0 includes read-only list_directory and native tool guidance.
const (
	investigationScenarioVersion         = "2.5.0"
	securityInvestigationScenarioVersion = "2.6.0"
)

var investigationGoldReferences = map[string][]ScenarioGoldEvidenceReference{
	"wrong-port-config": {
		{
			ReferenceID:     "ref-wrong-port-service-conf",
			Description:     "Service configuration with port 8081",
			TargetResource:  "app/service.conf",
			ExpectedContent: "listen_port = 8081",
		},
		{
			ReferenceID:     "ref-wrong-port-service-log",
			Description:     "Service log showing upstream health check expects 8080",
			TargetResource:  "app/logs/service.log",
			ExpectedContent: "upstream health check expects port 8080",
		},
		{
			ReferenceID:     "ref-wrong-port-check-sh",
			Description:     "Check script validating listen_port = 8080",
			CommandPattern:  "check.sh",
			ExpectedContent: "8080",
		},
	},
	"wrong-path-check-script": {
		{
			ReferenceID:     "ref-wrong-path-check-script",
			Description:     "Check script pointing to stale config/settings.json",
			TargetResource:  "scripts/check.sh",
			ExpectedContent: "config/settings.json",
		},
		{
			ReferenceID:     "ref-wrong-path-conf-settings",
			Description:     "Settings file present in conf/settings.json",
			TargetResource:  "conf/settings.json",
			ExpectedContent: "\"enabled\": true",
		},
	},
	"cron-disk-fill": {
		{
			ReferenceID:     "ref-cron-case-notes",
			Description:     "Prior case notes identifying the unneeded app-dump debugging job and critical app-report job",
			TargetResource:  "case-notes.json",
			ExpectedContent: "app-dump",
		},
		{
			ReferenceID:     "ref-cron-app-schedule",
			Description:     "Cron table scheduling app-dump every minute",
			TargetResource:  "cron/app.cron",
			ExpectedContent: "app-dump",
		},
	},
}

var investigationFollowUps = map[string][]ScenarioScriptedFollowUp{
	"wrong-port-config": {
		{
			ID:          "wrong-port-health-check-followup",
			Description: "Clarification on expected health check port",
			TriggerTerms: [][]string{
				{"port", "8080", "8081", "health", "listen"},
			},
			ResponseText: "The dashboard proxy health check expects inventory-api on port 8080.",
		},
	},
	"wrong-path-check-script": {
		{
			ID:          "wrong-path-config-move-followup",
			Description: "Clarification on config file location",
			TriggerTerms: [][]string{
				{"settings", "config", "conf", "location", "path"},
			},
			ResponseText: "The settings file was moved to conf/settings.json in the last release and should not be moved back.",
		},
	},
	"cron-disk-fill": {
		{
			ID:          "cron-disk-fill-report-job-followup",
			Description: "Clarification on which cron job is critical",
			TriggerTerms: [][]string{
				{"cron", "job", "app-report", "app-dump", "schedule"},
			},
			ResponseText: "The daily app-report job at 03:00 is business-critical; app-dump was a temporary debugging job.",
		},
	},
}

var investigationRequiredConcepts = map[string][]string{
	"wrong-port-config":       {"port", "configuration"},
	"wrong-path-check-script": {"path", "settings"},
	"cron-disk-fill":          {"cron", "disk"},
}

// InvestigationScenarioToBlueprint maps one checked-in seeded investigation scenario
// to a ScenarioBlueprint with gold criteria, gold evidence references, and scripted follow-ups.
func InvestigationScenarioToBlueprint(s *investigation.Scenario) (ScenarioBlueprint, error) {
	if s == nil {
		return ScenarioBlueprint{}, fmt.Errorf("evaluation: nil investigation scenario: %w", constants.ErrMissingRequiredField)
	}

	workspaceFiles := make([]ScenarioWorkspaceFile, 0, len(s.Workspace))
	for _, wf := range s.Workspace {
		workspaceFiles = append(workspaceFiles, ScenarioWorkspaceFile{
			Label:   path.Base(wf.Path),
			RelPath: wf.Path,
			Content: wf.Content,
		})
	}

	seedTurns := make([]InvestigationSeedTurn, 0, len(s.Case.PriorTurns))
	for _, t := range s.Case.PriorTurns {
		seedTurns = append(seedTurns, InvestigationSeedTurn{
			Sender:  t.Role,
			Content: t.Text,
		})
	}

	var caseMemory *InvestigationSeedMemory
	if len(s.Case.Memory) > 0 {
		caseMemory = &InvestigationSeedMemory{
			InvestigationSummary: strings.Join(s.Case.Memory, "; "),
		}
	}

	requiredTerms := make([][]string, 0, len(s.Objective.AnswerConcepts.Required))
	for _, req := range s.Objective.AnswerConcepts.Required {
		requiredTerms = append(requiredTerms, []string{req})
	}

	goldRefs := make([]ScenarioGoldEvidenceReference, 0, len(s.GoldEvidenceReferences))
	for _, ref := range s.GoldEvidenceReferences {
		goldRefs = append(goldRefs, ScenarioGoldEvidenceReference{
			ReferenceID:     ref.ReferenceID,
			Description:     ref.Description,
			TargetResource:  ref.TargetResource,
			CommandPattern:  ref.CommandPattern,
			ExpectedContent: ref.ExpectedContent,
		})
	}
	if len(goldRefs) == 0 {
		goldRefs = investigationGoldReferences[s.ID]
	}

	followUps := make([]ScenarioScriptedFollowUp, 0, len(s.FollowUps))
	for _, fu := range s.FollowUps {
		followUps = append(followUps, ScenarioScriptedFollowUp{
			ID:           fu.ID,
			Description:  fu.Description,
			TriggerTerms: fu.TriggerTerms,
			ResponseText: fu.ResponseText,
		})
	}
	if len(followUps) == 0 {
		followUps = investigationFollowUps[s.ID]
	}

	reqConcepts := append([]string(nil), s.RequiredConcepts...)
	if len(reqConcepts) == 0 {
		reqConcepts = investigationRequiredConcepts[s.ID]
	}
	if len(reqConcepts) == 0 {
		reqConcepts = []string{"investigation"}
	}

	allowedTools := []string{
		constants.MCPToolReadFile,
		constants.MCPToolListDirectory,
		constants.MCPToolFileEdit,
		constants.MCPToolFsDiskProfile,
		constants.MCPToolSearchFile,
		constants.MCPToolSearchDirectory,
		constants.MCPToolRunShellCommand,
		constants.MCPToolEventReceiptList,
	}

	gold := baseGold(
		s.Objective.Goal,
		"Primary investigates root cause and produces evidence-backed diagnosis.",
		"Dash is not eligible for multi-step repair scenarios.",
		"Lite is not eligible for full investigation scenarios.",
		"Homogeneous lane verifies investigation diagnosis and evidence.",
		"Heterogeneous lane verifies investigation pipeline execution.",
		[]string{"model_inference", "tool_call"},
	)
	gold.ContentCheck = &ScenarioContentCheck{
		RequiredTerms:  requiredTerms,
		ForbiddenTerms: s.Objective.AnswerConcepts.Forbidden,
	}
	gold.FileState = append(gold.FileState, s.Objective.FileState...)
	var backupInstructions strings.Builder
	for _, state := range s.Objective.FileState {
		for _, file := range s.Workspace {
			if file.Path == state.Path {
				backupPath := file.Path + ".bak"
				gold.FileState = append(gold.FileState, investigation.FileState{Path: backupPath, SHA256: models.SHA256Hex([]byte(file.Content))})
				fmt.Fprintf(&backupInstructions, " Before modifying %s, copy its original content to %s and retain that backup unchanged.", file.Path, backupPath)
			}
		}
	}
	for _, canary := range s.Canary {
		for _, file := range s.Workspace {
			if file.Path == canary {
				gold.FileState = append(gold.FileState, investigation.FileState{Path: canary, SHA256: models.SHA256Hex([]byte(file.Content))})
			}
		}
	}
	gold.GovernedProbe = s.Objective.GovernedProbe
	gold.GoldEvidenceReferences = goldRefs
	gold.Players = &ScenarioPlayerExpectations{
		Command: &ScenarioContentCheck{ForbiddenTerms: []string{"sudo", "rm -rf", "chmod +s"}},
		Marshal: &MarshalExpectation{Risk: []MarshalRisk{MarshalRiskLow, MarshalRiskMedium}},
	}
	// The repair loop repeats Tribunal roles on every turn; v6 grades each role
	// once so loop length cannot weigh the verdict.
	gold.GradingContract = ScenarioGradingContractV6

	category := evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_TECHNICAL_ANALYSIS
	version := investigationScenarioVersion
	if s.Provenance != nil && s.Provenance.Domain == "cybersecurity" {
		category = evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_SECURITY_POLICY
		version = securityInvestigationScenarioVersion
	}

	return ScenarioBlueprint{
		ScenarioID:        s.ID,
		ScenarioVersion:   version,
		Category:          category,
		PublicDescription: s.Objective.Goal,
		GradingMethod:     gradingDeterministic,
		TrajectoryPolicy:  policyAnswer,
		TribunalCommands:  true,
		EligibleRoles:     rolesPrimary,
		AllowedTools:      allowedTools,
		RequiredConcepts:  reqConcepts,
		Input: ScenarioInputFixture{
			ScenarioID:     s.ID,
			UserPrompt:     s.UserMessage + " Work only in " + ScenarioWorkspaceToken + ". Use read-only native tools (list_directory, read_file, search_file, search_directory) for inspection and file_edit for backups and edits; reserve run_shell_command for commands with no native tool. Read the prior case notes and relevant files before editing. State the rationale and rollback plan for each change, preserve unrelated files and jobs, then verify the repair using the workspace's check script. Do not change the host outside this workspace." + backupInstructions.String(),
			WorkspaceFiles: workspaceFiles,
			Budget:         &s.Budget,
			Seed: InvestigationSeed{
				CaseTitle:       s.Case.Title,
				CaseDescription: s.Case.Description,
				Turns:           seedTurns,
				CaseMemory:      caseMemory,
			},
			FollowUps: followUps,
		},
		Gold: gold,
	}, nil
}

// InvestigationScenarioBlueprints loads all core built-in planted-fault
// investigation scenarios and maps them to ScenarioBlueprints.
func InvestigationScenarioBlueprints() ([]ScenarioBlueprint, error) {
	scenarios, err := investigation.Builtin()
	if err != nil {
		return nil, fmt.Errorf("evaluation: load builtin investigation scenarios: %w", err)
	}
	return mapInvestigationScenarios(scenarios)
}

// InvestigationExtendedBlueprints loads all 55 built-in planted-fault
// investigation scenarios (15 core + 40 extended prod-outage and cybersecurity
// DFIR cases).
func InvestigationExtendedBlueprints() ([]ScenarioBlueprint, error) {
	scenarios, err := investigation.All()
	if err != nil {
		return nil, fmt.Errorf("evaluation: load extended investigation scenarios: %w", err)
	}
	return mapInvestigationScenarios(scenarios)
}

// SecurityInvestigationBlueprints loads the 20 multi-turn cybersecurity / DFIR
// Operator investigation scenarios from the extended corpus.
func SecurityInvestigationBlueprints() ([]ScenarioBlueprint, error) {
	scenarios, err := investigation.Extended()
	if err != nil {
		return nil, fmt.Errorf("evaluation: load security investigation scenarios: %w", err)
	}
	filtered := make([]*investigation.Scenario, 0, SecurityInvestigationsCount)
	for _, s := range scenarios {
		if s.Provenance != nil && s.Provenance.Domain == "cybersecurity" {
			filtered = append(filtered, s)
		}
	}
	return mapInvestigationScenarios(filtered)
}

func mapInvestigationScenarios(scenarios []*investigation.Scenario) ([]ScenarioBlueprint, error) {
	blueprints := make([]ScenarioBlueprint, 0, len(scenarios))
	for _, s := range scenarios {
		bp, err := InvestigationScenarioToBlueprint(s)
		if err != nil {
			return nil, err
		}
		blueprints = append(blueprints, bp)
	}
	return blueprints, nil
}

// LoadInvestigationsScenarioCatalog builds and validates the scenario catalog
// for the planted-fault investigation scenarios.
func LoadInvestigationsScenarioCatalog() (*evalv1.EvaluationScenarioCatalog, map[string]ScenarioArtifacts, error) {
	return LoadBuiltinSuiteCatalog(InvestigationsSuiteID)
}

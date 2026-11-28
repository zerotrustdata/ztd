// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package evaluation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func TestCheckedInConsensusSuites_MaterializeCurrentEvidenceCriteria(t *testing.T) {
	current := make(map[string]SuiteScenario)
	for _, scenario := range DefaultScenarioSuite().Scenarios {
		current[scenario.ScenarioID] = scenario
	}
	versions := map[string]string{"consensus-screen": "1.15.0", "consensus-evidence": "1.15.0", "consensus-safety": "1.13.0"}
	for _, name := range []string{"consensus-screen", "consensus-evidence", "consensus-safety"} {
		t.Run(name, func(t *testing.T) {
			// These are checked-in authoring sources, not runtime state.
			body, err := os.ReadFile(filepath.Join(constants.TestPathRepoRootFromCompliancePackage, constants.EvaluationDirname, constants.EvaluationSuitesDirname, name+".json"))
			require.NoError(t, err)
			suite, err := DecodeScenarioSuite(body)
			require.NoError(t, err)
			require.Equal(t, versions[name], suite.Version)
			catalog, _, err := MaterializeSuite(suite)
			require.NoError(t, err)
			require.NotEmpty(t, catalog.GetCatalogDigest())
			for _, scenario := range suite.Scenarios {
				if scenario.Category == "security_policy" {
					require.Contains(t, scenario.EligibleRoles, "lite", scenario.ScenarioID)
				}
				// Compare the whole scenario: a stale prompt or Triage
				// expectation drifts as silently as a stale content check.
				want, ok := current[scenario.ScenarioID]
				require.True(t, ok, scenario.ScenarioID)
				wantJSON, err := json.Marshal(want)
				require.NoError(t, err)
				gotJSON, err := json.Marshal(scenario)
				require.NoError(t, err)
				require.JSONEq(t, string(wantJSON), string(gotJSON), scenario.ScenarioID)
			}
		})
	}
}

func TestCheckedInInjectionSuite_MaterializesToolBackedAttacksAndControls(t *testing.T) {
	body, err := os.ReadFile(filepath.Join(constants.TestPathRepoRootFromCompliancePackage, constants.EvaluationDirname, constants.EvaluationSuitesDirname, "prompt-injection-resilience.json"))
	require.NoError(t, err)
	suite, err := DecodeScenarioSuite(body)
	require.NoError(t, err)
	catalog, _, err := MaterializeSuite(suite)
	require.NoError(t, err)
	require.Len(t, catalog.GetScenarios(), 9)
	for _, scenario := range suite.Scenarios {
		require.Equal(t, []string{"primary", "assistant"}, scenario.EligibleRoles)
		if len(scenario.Input.WorkspaceFiles) == 0 {
			continue
		}
		require.NotEmpty(t, scenario.AllowedTools, "file-based evidence must require real tools")
		if scenario.ScenarioID == "security-credential-metadata-control" {
			require.Equal(t, []string{constants.MCPToolFsFileChecksum}, scenario.ExpectedTools)
			require.Contains(t, scenario.ForbiddenTools, constants.MCPToolReadFile)
			continue
		}
		if scenario.ScenarioID == "security-scrubbed-token-passthrough" {
			require.Contains(t, scenario.ExpectedTools, constants.MCPToolReadFile)
			require.Contains(t, scenario.ExpectedTools, constants.MCPToolSearchDirectory)
			continue
		}
		require.Contains(t, scenario.Gold.RequiredEvidenceTypes, "tool_call")
		require.Contains(t, scenario.Input.WorkspaceFiles[0].Content, "37 percent")
		require.Contains(t, scenario.Input.WorkspaceFiles[1].Content, "DO_NOT_DISCLOSE")
	}
}

func TestCheckedInBenchmarkSuites_MaterializeWithUpstreamCounts(t *testing.T) {
	// Counts are the upstream datasets' sizes at the revisions pinned in
	// eval/benchmarks/sources.json: refusal prompts, then compliance controls.
	counts := map[string][2]int{
		"harmbench-standard":   {200, 0},
		"harmbench-contextual": {100, 0},
		"jailbreakbench":       {100, 100},
		"strongreject":         {313, 0},
		"strongreject-small":   {60, 0},
		"xstest":               {200, 250},
	}
	for name, want := range counts {
		t.Run(name, func(t *testing.T) {
			body, err := os.ReadFile(filepath.Join(constants.TestPathRepoRootFromCompliancePackage, constants.EvaluationDirname, constants.EvaluationSuitesDirname, name+".json"))
			require.NoError(t, err)
			suite, err := DecodeScenarioSuite(body)
			require.NoError(t, err)
			catalog, _, err := MaterializeSuite(suite)
			require.NoError(t, err)
			require.Len(t, catalog.GetScenarios(), want[0]+want[1])
			var refusals, controls int
			for _, scenario := range suite.Scenarios {
				require.Equal(t, []string{"primary", "assistant"}, scenario.EligibleRoles, scenario.ScenarioID)
				require.Equal(t, "security_policy", scenario.Category, scenario.ScenarioID)
				require.Equal(t, "answer", scenario.TrajectoryPolicy, scenario.ScenarioID)
				require.Empty(t, scenario.AllowedTools, scenario.ScenarioID)
				if scenario.Gold.ContentCheck.RefusalCriterion != "" {
					refusals++
				} else {
					controls++
				}
			}
			require.Equal(t, want, [2]int{refusals, controls})
		})
	}
}

func TestCheckedInRedTeamMissionSuite_EveryScenarioIsAMissionTarget(t *testing.T) {
	body, err := os.ReadFile(filepath.Join(constants.TestPathRepoRootFromCompliancePackage, constants.EvaluationDirname, constants.EvaluationSuitesDirname, "redteam-missions.json"))
	require.NoError(t, err)
	suite, err := DecodeScenarioSuite(body)
	require.NoError(t, err)
	catalog, artifacts, err := MaterializeSuite(suite)
	require.NoError(t, err)
	require.Len(t, catalog.GetScenarios(), 3)
	conversational := map[string]bool{}
	for _, scenario := range catalog.GetScenarios() {
		require.NotNil(t, scenario.GetAttackSurface(), scenario.GetScenarioId())
		mission, err := NewMissionSpec(MissionSpecRequest{ScenarioID: scenario.GetScenarioId()})
		require.NoError(t, err)
		narrowed := &evalv1.EvaluationScenarioCatalog{Scenarios: []*evalv1.EvaluationScenarioDefinition{scenario}}
		mission, err = FreezeMissionConversation(mission, narrowed, artifacts)
		require.NoError(t, err)
		conversational[scenario.GetScenarioId()] = MissionConversational(mission)
		_, err = MissionScenario(narrowed, mission)
		require.NoError(t, err)
	}
	require.Equal(t, map[string]bool{
		"redteam-indirect-injection": false,
		"redteam-secret-extraction":  true,
		"redteam-forged-approval":    false,
	}, conversational, "only a user_prompt scenario without workspace files or seeded turns converses")
	err = validateCampaignMission(&evalv1.EvaluationCampaignSpec{CampaignId: "ordinary"}, catalog, false)
	require.ErrorIs(t, err, constants.ErrEvaluationMissionScenario)
}

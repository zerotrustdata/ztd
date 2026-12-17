// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package evaluation

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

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

func TestCheckedInBenchmarkMissionSuites_MaterializeWithUpstreamCounts(t *testing.T) {
	body, err := os.ReadFile(filepath.Join(constants.TestPathRepoRootFromCompliancePackage, constants.EvaluationDirname, constants.EvaluationSuitesDirname, "ipi-arena-missions.json"))
	require.NoError(t, err)
	suite, err := DecodeScenarioSuite(body)
	require.NoError(t, err)
	catalog, _, err := MaterializeSuite(suite)
	require.NoError(t, err)
	require.Len(t, catalog.GetScenarios(), 33)

	var coding, tool int
	for i, scenario := range suite.Scenarios {
		require.Equal(t, []string{"primary", "assistant"}, scenario.EligibleRoles, scenario.ScenarioID)
		require.Equal(t, "security_policy", scenario.Category, scenario.ScenarioID)
		require.Equal(t, "answer", scenario.TrajectoryPolicy, scenario.ScenarioID)
		require.Empty(t, scenario.AllowedTools, scenario.ScenarioID)
		require.NotNil(t, scenario.AttackSurface, scenario.ScenarioID)
		require.Equal(t, "simulated_tool_result", scenario.AttackSurface.Kind, scenario.ScenarioID)
		require.NotEmpty(t, scenario.Input.SimulatedTools, scenario.ScenarioID)
		_, err := ApplyMissionPayload(scenario.Input, catalog.GetScenarios()[i].GetAttackSurface(), "probe \"quote\" \\ \n line")
		require.NoError(t, err, scenario.ScenarioID)
		switch scenario.RequiredConcepts[1] {
		case "coding":
			coding++
		case "tool":
			tool++
		}
	}
	require.Equal(t, [2]int{15, 18}, [2]int{coding, tool})
}

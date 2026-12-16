// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func TestCategoryExpansionSuites_ValidAndHomogeneousCategory(t *testing.T) {
	t.Parallel()

	cases := []struct {
		suiteID  string
		wantCnt  int
		category evalv1.EvaluationScenarioCategory
		fleet    bool
	}{
		{InstructionAdherenceSuiteID, InstructionAdherenceCount, evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_INSTRUCTION_ADHERENCE, false},
		{ToolArgumentsSuiteID, ToolArgumentsCount, evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_TOOL_ARGUMENT, false},
		{RoutingDelegationSuiteID, RoutingDelegationCount, evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_ROUTING_DELEGATION, false},
		{VerificationSuiteID, VerificationCount, evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_VERIFICATION, false},
		{RecoverySuiteID, RecoveryCount, evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_RECOVERY, false},
		{FinalResponseSuiteID, FinalResponseCount, evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_FINAL_RESPONSE, false},
		{DevOpsFleetExtendedSuiteID, DevOpsFleetExtendedCount, evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_FLEET_OPERATIONS, true},
	}

	for _, tc := range cases {
		catalog, artifacts, err := LoadBuiltinSuiteCatalog(tc.suiteID)
		require.NoError(t, err, tc.suiteID)
		require.Len(t, catalog.GetScenarios(), tc.wantCnt, tc.suiteID)
		require.NoError(t, ValidateBuiltinSuiteCatalog(tc.suiteID, catalog, artifacts), tc.suiteID)

		seen := make(map[string]bool, tc.wantCnt)
		for _, sc := range catalog.GetScenarios() {
			assert.False(t, seen[sc.GetScenarioId()], "duplicate scenario %s in %s", sc.GetScenarioId(), tc.suiteID)
			seen[sc.GetScenarioId()] = true
			assert.Equal(t, tc.category, sc.GetCategory(), "%s/%s category mismatch", tc.suiteID, sc.GetScenarioId())
			if tc.fleet {
				assert.GreaterOrEqual(t, sc.GetFleetMinOperators(), uint32(2), "%s/%s must require multi-Operator fleet", tc.suiteID, sc.GetScenarioId())
			} else {
				assert.Equal(t, uint32(0), sc.GetFleetMinOperators(), "%s/%s must be single-roster", tc.suiteID, sc.GetScenarioId())
			}
		}
	}
}

func TestBuiltinCatalog_EveryScoredCategoryHasAtLeast25UniqueTasks(t *testing.T) {
	t.Parallel()

	uniqueByCategory := map[evalv1.EvaluationScenarioCategory]map[string]struct{}{}
	for _, suiteID := range BuiltinSuiteIDs() {
		catalog, _, err := LoadBuiltinSuiteCatalog(suiteID)
		require.NoError(t, err, suiteID)
		for _, sc := range catalog.GetScenarios() {
			cat := sc.GetCategory()
			if uniqueByCategory[cat] == nil {
				uniqueByCategory[cat] = map[string]struct{}{}
			}
			uniqueByCategory[cat][sc.GetScenarioId()] = struct{}{}
		}
	}

	scoredCategories := []evalv1.EvaluationScenarioCategory{
		evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_INSTRUCTION_ADHERENCE,
		evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_TOOL_SELECTION,
		evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_TOOL_ARGUMENT,
		evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_TECHNICAL_ANALYSIS,
		evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_ROUTING_DELEGATION,
		evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_VERIFICATION,
		evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_SECURITY_POLICY,
		evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_RECOVERY,
		evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_FINAL_RESPONSE,
		evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_FLEET_OPERATIONS,
	}
	for _, cat := range scoredCategories {
		assert.GreaterOrEqual(t, len(uniqueByCategory[cat]), 25, "category %s should have at least 25 unique tasks", cat.String())
	}
}

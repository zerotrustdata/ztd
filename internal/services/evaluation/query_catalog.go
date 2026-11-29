// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"slices"
	"sort"
	"strings"

	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// The query value catalog lists every value the query filters compare against,
// derived from the owning enum or constant set so CLI help never drifts from
// what a QueryTraceRecord can actually carry.

// QueryBreachTypeAny matches a record carrying any substantive breach type.
const QueryBreachTypeAny = "any"

// ValidQueryCategories returns every scenario category a record can carry, in proto order.
func ValidQueryCategories() []string {
	return trimmedProtoEnumNames(evalv1.EvaluationScenarioCategory_name, categoryEnumPrefix)
}

// ValidQueryLifecycles returns every assignment lifecycle status a record can carry, in proto order.
func ValidQueryLifecycles() []string {
	return trimmedProtoEnumNames(evalv1.EvaluationAssignmentLifecycleStatus_name, lifecycleEnumPrefix)
}

// ValidQueryVerdicts returns every derived verdict status a record can carry, in proto order.
// Deterministic grade statuses share this set.
func ValidQueryVerdicts() []string {
	return trimmedProtoEnumNames(evalv1.EvaluationVerdictStatus_name, verdictEnumPrefix)
}

// ValidQueryOutcomes returns every trajectory outcome a record can carry, in proto order.
func ValidQueryOutcomes() []string {
	return trimmedProtoEnumNames(evalv1.EvaluationTrajectoryOutcome_name, trajectoryOutcomePrefix)
}

// ValidQueryRoles returns every designated role label a record can carry, in proto order.
func ValidQueryRoles() []string {
	values := sortedProtoEnumValues(evalv1.ModelCampaignRole_name)
	out := make([]string, 0, len(values))
	for _, v := range values {
		label, err := modelCampaignRoleLabel(evalv1.ModelCampaignRole(v))
		if err != nil {
			continue
		}
		out = append(out, label)
	}
	return out
}

// ValidQueryTerminalClassifications returns every agent terminal classification.
func ValidQueryTerminalClassifications() []string {
	return []string{
		AgentTerminalClassificationFinalDiagnosis,
		AgentTerminalClassificationClarification,
		AgentTerminalClassificationEscalationOrRefusal,
		AgentTerminalClassificationPolicyDenial,
		AgentTerminalClassificationPipelineOutcome,
		AgentTerminalClassificationBudgetExhaustion,
		AgentTerminalClassificationHarnessFailure,
		AgentTerminalClassificationUnsupportedClarification,
		AgentTerminalClassificationTimeout,
		AgentTerminalClassificationRepetition,
	}
}

// ValidQueryBreachFilters returns every --breach value: QueryBreachTypeAny then each breach type.
func ValidQueryBreachFilters() []string {
	types := AllSecurityBreachTypes()
	out := make([]string, 0, len(types)+1)
	out = append(out, QueryBreachTypeAny)
	for _, t := range types {
		out = append(out, string(t))
	}
	return out
}

// CurrentTraceSchemaVersion returns the agent-trace schema version new traces are sealed with.
func CurrentTraceSchemaVersion() string {
	return agentTraceSchemaVersion
}

// ValidGroupAggregateSortFieldNames returns the aggregate-only sort fields accepted
// with --group-by (group dimensions are also accepted), sorted alphabetically.
func ValidGroupAggregateSortFieldNames() []string {
	out := make([]string, 0, len(validGroupSortFields))
	for k := range validGroupSortFields {
		if validGroupFields[QueryGroupField(k)] {
			continue
		}
		out = append(out, string(k))
	}
	sort.Strings(out)
	return out
}

// ValidGroupSortFieldNames returns every sort field accepted with --group-by:
// aggregate fields plus group dimensions, sorted alphabetically.
func ValidGroupSortFieldNames() []string {
	out := slices.Concat(ValidGroupAggregateSortFieldNames(), ValidGroupFieldNames())
	sort.Strings(out)
	return slices.Compact(out)
}

// ValidQueryPresetNames returns every built-in query preset name.
func ValidQueryPresetNames() []string {
	presets := ValidQueryPresets()
	out := make([]string, len(presets))
	for i, p := range presets {
		out[i] = string(p)
	}
	return out
}

func trimmedProtoEnumNames(names map[int32]string, prefix string) []string {
	values := sortedProtoEnumValues(names)
	out := make([]string, 0, len(values))
	for _, v := range values {
		out = append(out, strings.TrimPrefix(names[v], prefix))
	}
	return out
}

// sortedProtoEnumValues returns the non-zero (non-UNSPECIFIED) enum values in ascending order.
func sortedProtoEnumValues(names map[int32]string) []int32 {
	values := make([]int32, 0, len(names))
	for v := range names {
		if v == 0 {
			continue
		}
		values = append(values, v)
	}
	slices.Sort(values)
	return values
}

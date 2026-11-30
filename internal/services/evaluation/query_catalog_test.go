// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQueryValueCatalog_ListsWhatRecordsCarryWithoutUnspecified(t *testing.T) {
	t.Parallel()
	sets := map[string][]string{
		"categories": ValidQueryCategories(),
		"lifecycles": ValidQueryLifecycles(),
		"verdicts":   ValidQueryVerdicts(),
		"outcomes":   ValidQueryOutcomes(),
		"roles":      ValidQueryRoles(),
		"terminals":  ValidQueryTerminalClassifications(),
	}
	for name, values := range sets {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.NotEmpty(t, values)
			for _, v := range values {
				assert.NotContains(t, v, "UNSPECIFIED")
				assert.NotContains(t, v, "EVALUATION_", "proto prefix must be trimmed")
			}
		})
	}
	assert.Contains(t, ValidQueryCategories(), "SECURITY_POLICY")
	assert.Contains(t, ValidQueryLifecycles(), "COMPLETED")
	assert.Equal(t, []string{"PASS", "FAIL", "UNAVAILABLE", "UNSUPPORTED", "INVALID_EVIDENCE"}, ValidQueryVerdicts())
	assert.Equal(t, []string{"primary", "assistant", "lite"}, ValidQueryRoles())
	assert.Equal(t, "agent-trace.v14", CurrentTraceSchemaVersion())
}

func TestQueryValueCatalog_EveryListedValueParses(t *testing.T) {
	t.Parallel()
	t.Run("record sort fields", func(t *testing.T) {
		t.Parallel()
		_, err := ParseSortSpec(strings.Join(ValidRecordSortFieldNames(), ","), false)
		assert.NoError(t, err)
	})
	t.Run("group sort fields", func(t *testing.T) {
		t.Parallel()
		_, err := ParseSortSpec(strings.Join(ValidGroupSortFieldNames(), ","), true)
		require.NoError(t, err)
		for _, agg := range ValidGroupAggregateSortFieldNames() {
			assert.NotContains(t, ValidGroupFieldNames(), agg, "aggregate list must exclude group dimensions")
		}
	})
	t.Run("group dimensions", func(t *testing.T) {
		t.Parallel()
		fields, err := ParseGroupBySpec(strings.Join(ValidGroupFieldNames(), ","))
		require.NoError(t, err)
		assert.Len(t, fields, len(ValidGroupFieldNames()))
	})
	t.Run("breach filters", func(t *testing.T) {
		t.Parallel()
		opts := QueryOptions{Filter: QueryFilter{BreachTypes: ValidQueryBreachFilters()}}
		require.NoError(t, ValidateQueryOptions(opts))
		assert.Equal(t, QueryBreachTypeAny, ValidQueryBreachFilters()[0])
	})
	t.Run("presets", func(t *testing.T) {
		t.Parallel()
		for _, name := range ValidQueryPresetNames() {
			opts := QueryOptions{}
			assert.NoError(t, ApplyQueryPreset(QueryPreset(name), &opts, QueryOptionOverrides{}), name)
		}
	})
	t.Run("grade statuses", func(t *testing.T) {
		t.Parallel()
		for _, status := range ValidQueryVerdicts() {
			gf, err := ParseGradeFilter("scenario-content=" + strings.ToLower(status))
			require.NoError(t, err)
			assert.Equal(t, status, gf.Status)
		}
	})
}

func TestQueryValueCatalog_UnknownValuesNameTheValidSet(t *testing.T) {
	t.Parallel()
	_, err := ParseSortSpec("bogus", true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "distinct_models")

	err = ValidateQueryOptions(QueryOptions{Filter: QueryFilter{BreachTypes: []string{"bogus"}}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "secret_key_read")

	err = ApplyQueryPreset("bogus", &QueryOptions{}, QueryOptionOverrides{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "thinking-traces")
}

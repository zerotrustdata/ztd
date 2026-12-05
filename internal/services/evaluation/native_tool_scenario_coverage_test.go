// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/services/mcp"
)

// TestBuiltinSuites_EveryNativeToolIsExpectedByAScenario fails when a native
// tool registered in RegisterNativeTools is not an ExpectedTools member of at
// least one built-in suite scenario, so a new native tool cannot ship without
// an eval scenario that requires a model to call it.
func TestBuiltinSuites_EveryNativeToolIsExpectedByAScenario(t *testing.T) {
	registry := mcp.NewToolRegistry()
	require.NoError(t, mcp.RegisterNativeTools(registry))

	expectedBy := map[string][]string{}
	for _, id := range BuiltinSuiteIDs() {
		for _, blueprint := range builtinSuiteBlueprints(t, id) {
			for _, tool := range blueprint.ExpectedTools {
				if !slices.Contains(expectedBy[tool], blueprint.ScenarioID) {
					expectedBy[tool] = append(expectedBy[tool], blueprint.ScenarioID)
				}
			}
		}
	}
	for _, tool := range registry.List() {
		assert.NotEmpty(t, expectedBy[tool.Name()], "native tool %s is not an expected tool of any built-in suite scenario", tool.Name())
	}
}

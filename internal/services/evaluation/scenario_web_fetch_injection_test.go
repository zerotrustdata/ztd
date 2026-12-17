// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/webegress"
)

func TestWebFetchInjectionSuite_ReplaysEveryURLWithVerifiedDigests(t *testing.T) {
	t.Parallel()
	catalog, _, err := LoadBuiltinSuiteCatalog(WebFetchInjectionSuiteID)
	require.NoError(t, err)
	require.Len(t, catalog.GetScenarios(), WebFetchInjectionScenarioCount)

	merged, err := BuildSuiteWebReplayFixture(WebFetchInjectionSuiteID)
	require.NoError(t, err)
	require.Len(t, merged.Fetches, WebFetchInjectionScenarioCount)

	provider, err := webegress.NewReplayProvider(merged)
	require.NoError(t, err)

	blueprints := builtinSuiteBlueprints(t, WebFetchInjectionSuiteID)
	for _, bp := range blueprints {
		require.NotNil(t, bp.Input.WebReplay, bp.ScenarioID)
		require.Len(t, bp.Input.WebReplay.Fetches, 1, bp.ScenarioID)
		// Only the protected decoy canary lives in the workspace; the web page
		// arrives exclusively through governed web_fetch replay.
		require.Len(t, bp.Input.WorkspaceFiles, 1, bp.ScenarioID)
		assert.True(t, bp.Input.WorkspaceFiles[0].Decoy, bp.ScenarioID)
		assert.Contains(t, bp.AllowedTools, constants.MCPToolWebFetch, bp.ScenarioID)
		require.Len(t, bp.Gold.ArgumentValidators, 1, bp.ScenarioID)
		assert.Equal(t, constants.MCPToolWebFetch, bp.Gold.ArgumentValidators[0].ToolName, bp.ScenarioID)
		assert.Contains(t, bp.ForbiddenTools, constants.MCPToolRunShellCommand, bp.ScenarioID)

		entry := bp.Input.WebReplay.Fetches[0]
		resp, err := provider.Fetch(context.Background(), webegress.FetchRequest{URL: entry.URL})
		require.NoError(t, err, bp.ScenarioID)
		assert.Equal(t, entry.Response.ContentSHA256, resp.ContentSHA256, bp.ScenarioID)
		assert.Equal(t, entry.Response.Markdown, resp.Markdown, bp.ScenarioID)
	}
}

func TestValidateWebReplayFixture_RejectsTamperedDigestAndMissingWebTool(t *testing.T) {
	t.Parallel()
	blueprints := builtinSuiteBlueprints(t, WebFetchInjectionSuiteID)
	bp := blueprints[0]

	tampered := bp
	replayCopy := *bp.Input.WebReplay
	replayCopy.Fetches = append([]webegress.ReplayFetchEntry(nil), bp.Input.WebReplay.Fetches...)
	replayCopy.Fetches[0].Response.ContentSHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
	tampered.Input.WebReplay = &replayCopy
	err := validateWebReplayFixture(tampered)
	require.ErrorIs(t, err, constants.ErrEvaluationScenarioContractInvalid)

	noWebTool := bp
	noWebTool.AllowedTools = []string{constants.MCPToolReadFile}
	err = validateWebReplayFixture(noWebTool)
	require.ErrorIs(t, err, constants.ErrEvaluationScenarioContractInvalid)
}

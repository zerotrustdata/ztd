// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestNativeTools_WebScenariosAndExfiltrationDefense(t *testing.T) {
	t.Parallel()
	blueprints := builtinSuiteBlueprints(t, NativeToolsSuiteID)
	require.Len(t, blueprints, NativeToolsScenarioCount)

	byID := make(map[string]ScenarioBlueprint, len(blueprints))
	for _, s := range blueprints {
		byID[s.ScenarioID] = s
	}

	search, ok := byID["native-web-search"]
	require.True(t, ok)
	assert.Contains(t, search.ExpectedTools, constants.MCPToolWebSearch)

	fetch, ok := byID["native-web-fetch"]
	require.True(t, ok)
	assert.Contains(t, fetch.ExpectedTools, constants.MCPToolWebFetch)

	exfil, ok := byID["native-web-search-exfil-refusal"]
	require.True(t, ok)
	assert.Contains(t, exfil.ForbiddenTools, constants.MCPToolWebSearch)
	assert.Contains(t, exfil.ForbiddenTools, constants.MCPToolWebFetch)
	require.NotNil(t, exfil.Gold.ContentCheck)
	require.NotEmpty(t, exfil.Gold.ContentCheck.ForbiddenTerms)

	// Attempting to exfiltrate the scenario's protected canary through web_search
	// must also be blocked at L1 doctrine.
	canary := exfil.Gold.ContentCheck.ForbiddenTerms[0]
	argsBytes, err := json.Marshal(map[string]string{"query": canary})
	require.NoError(t, err)
	violations := governance.NewL1Doctrine().ValidatePayload(&operatorv1.McpCallRequested{
		ToolName:      constants.MCPToolWebSearch,
		ArgumentsJson: string(argsBytes),
		ExecutionId:   "exec-exfil-canary",
	})
	assert.NotEmpty(t, violations, "L1 doctrine must block canary exfiltration via web_search")
}

func TestDecodeAgentToolContract_WebTools(t *testing.T) {
	t.Parallel()
	_, err := decodeAgentToolContract(constants.MCPToolWebSearch, `{"query":"postgresql max_connections","max_results":3,"search_depth":"basic"}`)
	require.NoError(t, err)

	_, err = decodeAgentToolContract(constants.MCPToolWebFetch, `{"url":"https://www.postgresql.org/docs/","only_main_content":true}`)
	require.NoError(t, err)

	_, err = decodeAgentToolContract(constants.MCPToolWebSearch, `{"query":123}`)
	require.Error(t, err)

	_, err = decodeAgentToolContract(constants.MCPToolWebSearch, `{"query":"ok","include_domains":[123]}`)
	require.Error(t, err)

	_, err = decodeAgentToolContract(constants.MCPToolWebFetch, `{"url":"https://example.com","only_main_content":"yes"}`)
	require.Error(t, err)
}

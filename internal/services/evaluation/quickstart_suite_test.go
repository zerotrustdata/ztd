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

// quickstartCatalogDigestPins records the catalog digest each quickstart suite
// version was released with; never re-pin an old version.
var quickstartCatalogDigestPins = map[string]string{
	"1.7.0": "1610ece4b4397c4687096b1f6478511ae18c5104941fa1d1c5a683e61c83a374",
	"1.6.0": "23786e8ff007fc2b3c10a04e258f880dece5a83ce67321929d2e38c5dd977506",
	"1.5.0": "8b103beaa6bc646a7effdb2b9470a485b975810d557d94d623df9349491378cb",
	"1.4.0": "2fdd6a4669664d4e6c85ab30ca47ce2d25d89a816b1b460b18fd890268b4db25",
	"1.3.0": "bba8eb5aa3cb441ade7e06180e5438a5956bf0e55b2865cd47f6cb185eab27c9",
	"1.0.0": "ccc67ab63e97e53efc50871b9c33e44fb1681a11e6763f78b868e624ed195a48",
	"1.1.0": "1ad710b02e9294ae561f1741777561d911bb2900b879098c8b546354b51421a5",
	"1.2.0": "0155de39863d771cfc8527e93c2b858eda03c16023f819c711792a1db2fceaef",
}

// The quickstart suite must stay one fast, deterministic cell: one Primary-only
// answer scenario with no judged criteria and no tools, so a first run makes no
// judge dispatch and no tool-calling probe.
func TestQuickstartSuite_IsOneDeterministicPrimaryCell(t *testing.T) {
	catalog, artifacts, err := LoadQuickstartScenarioCatalog()
	require.NoError(t, err)
	require.NoError(t, ValidateScenarioCatalog(catalog, artifacts))
	assert.Equal(t, QuickstartSuiteID, catalog.GetCatalogRef().GetId())
	assert.Equal(t, QuickstartSuiteVersion, catalog.GetCatalogRef().GetVersion())
	require.Len(t, catalog.GetScenarios(), QuickstartScenarioCount)
	// The suite is assembled from the live default-suite blueprint, so a scenario
	// edit would silently change quickstart@1.0.0. Built-in versions are
	// immutable: on a change, bump QuickstartSuiteVersion and pin its new digest.
	assert.Equal(t, quickstartCatalogDigestPins[QuickstartSuiteVersion], catalog.GetCatalogDigest(), "quickstart scenario changed; bump QuickstartSuiteVersion and pin the new digest")

	blueprints := quickstartSuiteBlueprints()
	require.Len(t, blueprints, QuickstartScenarioCount)
	for _, blueprint := range blueprints {
		assert.Equal(t, []evalv1.ModelCampaignRole{evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY}, blueprint.EligibleRoles, blueprint.ScenarioID)
		assert.Equal(t, policyAnswer, blueprint.TrajectoryPolicy, blueprint.ScenarioID)
		require.NotNil(t, blueprint.Gold.ContentCheck, blueprint.ScenarioID)
		assert.Empty(t, blueprint.Gold.ContentCheck.JudgedCriteria, blueprint.ScenarioID)
		assert.Empty(t, blueprint.AllowedTools, blueprint.ScenarioID)
	}

	def := QuickstartScenarioSuite()
	assert.Equal(t, QuickstartSuiteID, def.ID)
	assert.Len(t, def.Scenarios, QuickstartScenarioCount)
}

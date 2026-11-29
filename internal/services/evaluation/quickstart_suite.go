// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// QuickstartSuiteID identifies the built-in quickstart suite: one
// Primary-only, answer-only, deterministically graded scenario, so a
// model-role campaign or a one-formation campaign is exactly one cell. It
// dispatches no tools, no tool-calling probe, and no judge, so a first run
// against a light model finishes in seconds while still passing through the
// governed Inference Operator, signed receipts, and offline verification.
const QuickstartSuiteID = "quickstart"

// QuickstartScenarioCount is the number of scenarios in the quickstart suite.
const QuickstartScenarioCount = 1

// QuickstartScenarioIDs returns the quickstart scenario IDs. It returns a
// fresh slice on every call.
func QuickstartScenarioIDs() []string {
	return []string{"route-primary-ownership"}
}

// LoadQuickstartScenarioCatalog returns the validated built-in quickstart suite catalog.
func LoadQuickstartScenarioCatalog() (*evalv1.EvaluationScenarioCatalog, map[string]ScenarioArtifacts, error) {
	return LoadBuiltinSuiteCatalog(QuickstartSuiteID)
}

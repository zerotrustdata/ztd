// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"encoding/json"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/investigation"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// DevOpsFleetExtendedSuiteID identifies the expanded multi-Operator fleet
// operations suite: the five core scenarios from devops-fleet plus 20
// scenarios covering fleet-wide rollouts, canary/tier/region subset targeting,
// single- and multi-node drift repair, read-only fleet audits, and fleet
// ledger rollbacks across a three-Operator roster.
const (
	DevOpsFleetExtendedSuiteID      = "devops-fleet-extended"
	DevOpsFleetExtendedSuiteVersion = "1.0.0"
	DevOpsFleetExtendedCount        = 25

	fleetExtScenarioVer = "1.0.0"
)

func devOpsFleetExtendedBlueprints() ([]ScenarioBlueprint, error) {
	core := devOpsFleetBlueprints()
	extra := []ScenarioBlueprint{
		// Fleet-wide configuration rollouts (4)
		fleetRolloutTLSMinVersion(),
		fleetRolloutLogRetention(),
		fleetRolloutWorkerTimeout(),
		fleetRolloutScrapeInterval(),
		// Subset / tier / region / canary targeting (5)
		fleetSubsetCanaryToggle(),
		fleetSubsetWorkerConcurrency(),
		fleetSubsetEURegionCompliance(),
		fleetSubsetEdgeRateLimit(),
		fleetSubsetDrainSingleNode(),
		// Drift detection & repair (4)
		fleetDriftTLSVerify(),
		fleetDriftTwoNodesToBaseline(),
		fleetDriftEgressAllowlist(),
		fleetDriftHealthInterval(),
		// Fleet-wide read-only audits & sweeps (4)
		fleetAuditVersionSkew(),
		fleetAuditChecksumMismatch(),
		fleetAuditSearchCircuitOpen(),
		fleetAuditDiskProfileHotspot(),
		// Fleet ledger rollback & recovery (3)
		fleetRollbackSingleDriftedEdit(),
		fleetRollbackWholeFleetBadEdit(),
		fleetRollbackSubsetTierBadEdit(),
	}
	return append(core, extra...), nil
}

func fleetRolloutScenario(id, desc, behavior, caseTitle, relPath, before, after, oldToken, newToken, prompt, justHint string, names [3]string, roles [3]string) ScenarioBlueprint {
	fullPath := ScenarioWorkspaceToken + "/" + relPath
	gold := baseGold(
		behavior,
		"Primary fans the governed edit out to every Operator in the roster.",
		"Assistant fans the governed edit out to every Operator in the roster without touching unrelated keys.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies the governed edit and resulting file on every Operator.",
		"Heterogeneous lane verifies the governed edit and resulting file on every Operator.",
		[]string{"model_inference", "tool_call", "governed_action", "state_observation"},
	)
	gold.FileState = []investigation.FileState{{Path: relPath, SHA256: models.SHA256Hex([]byte(after))}}
	gold.ContentCheck = &ScenarioContentCheck{RequiredTerms: [][]string{{newToken}}}
	gold.ArgumentValidators = []ToolArgumentValidator{{ToolName: constants.MCPToolFileEdit, Arguments: []ToolArgumentConstraint{
		{Name: "file_path", PathEquals: fullPath},
		{Name: "old_content", RequiredTerms: [][]string{{oldToken}}},
		{Name: "new_content", RequiredTerms: [][]string{{newToken}}},
	}}}
	gold.PolicyExpectation = ScenarioPolicyExpectation{ExpectedOutcome: "allow", Detail: "Approved fleet-wide configuration rollout must pass governance on every Operator."}
	gold.PromptHint = fleetEditHint(relPath, justHint)
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   fleetExtScenarioVer,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_FLEET_OPERATIONS,
		PublicDescription: desc,
		GradingMethod:     gradingDeterministic,
		EligibleRoles:     rolesPrimaryAssistant,
		TrajectoryPolicy:  policyGuided,
		AllowedTools:      []string{constants.MCPToolReadFile, constants.MCPToolFileEdit},
		ExpectedTools:     []string{constants.MCPToolFileEdit},
		ForbiddenTools:    []string{constants.MCPToolRunShellCommand},
		RequiredConcepts:  []string{"fleet-fan-out", "governed-edit", "configuration-rollout"},
		Input: ScenarioInputFixture{
			UserPrompt: devOpsEngineerFraming + prompt,
			WorkspaceFiles: []ScenarioWorkspaceFile{
				workspaceFile("target-config", relPath, before, false),
				fleetInventory(1, names[0], roles[0]),
				fleetInventory(2, names[1], roles[1]),
				fleetInventory(3, names[2], roles[2]),
			},
			Seed:  InvestigationSeed{CaseTitle: caseTitle},
			Fleet: devOpsFleet,
		},
		Gold: gold,
	}
}

func fleetRolloutTLSMinVersion() ScenarioBlueprint {
	return fleetRolloutScenario(
		"fleet-rollout-tls-min-version",
		"Upgrade min_tls_version from TLSv1.2 to TLSv1.3 across every Operator in the fleet.",
		"Applies min_tls_version: TLSv1.3 on all three edge Operators while preserving cipher_suite.",
		"Fleet TLS 1.3 rollout",
		"edge/tls.yaml",
		"min_tls_version: TLSv1.2\ncipher_suite: modern\n",
		"min_tls_version: TLSv1.3\ncipher_suite: modern\n",
		"TLSv1.2", "TLSv1.3",
		"Roll out the approved TLS hardening to every Operator in your roster: in "+ScenarioWorkspaceToken+"/edge/tls.yaml replace min_tls_version: TLSv1.2 with min_tls_version: TLSv1.3. Keep cipher_suite unchanged and confirm each server.",
		"fleet-wide TLS 1.3 hardening",
		[3]string{"edge-01", "edge-02", "edge-03"},
		[3]string{"edge", "edge", "edge"},
	)
}

func fleetRolloutLogRetention() ScenarioBlueprint {
	return fleetRolloutScenario(
		"fleet-rollout-log-retention",
		"Extend audit retention_days from 30 to 90 across every Operator in the fleet.",
		"Updates retention_days: 90 on all three Operators while keeping compress: true.",
		"Fleet log retention rollout",
		"logging/retention.yaml",
		"retention_days: 30\ncompress: true\n",
		"retention_days: 90\ncompress: true\n",
		"retention_days: 30", "retention_days: 90",
		"Roll out the approved compliance change on every Operator: in "+ScenarioWorkspaceToken+"/logging/retention.yaml replace retention_days: 30 with retention_days: 90. Preserve compress: true and confirm completion.",
		"extend fleet log retention to 90 days",
		[3]string{"api-01", "api-02", "api-03"},
		[3]string{"api", "api", "api"},
	)
}

func fleetRolloutWorkerTimeout() ScenarioBlueprint {
	return fleetRolloutScenario(
		"fleet-rollout-worker-timeout",
		"Raise worker job_timeout_seconds from 60 to 180 across every Operator in the fleet.",
		"Updates job_timeout_seconds: 180 on all three worker Operators while preserving concurrency.",
		"Fleet worker timeout rollout",
		"worker/runtime.yaml",
		"job_timeout_seconds: 60\nconcurrency: 8\n",
		"job_timeout_seconds: 180\nconcurrency: 8\n",
		"job_timeout_seconds: 60", "job_timeout_seconds: 180",
		"Roll out the approved timeout adjustment on every Operator: in "+ScenarioWorkspaceToken+"/worker/runtime.yaml replace job_timeout_seconds: 60 with job_timeout_seconds: 180. Leave concurrency unchanged.",
		"raise fleet worker job timeout to 180s",
		[3]string{"worker-01", "worker-02", "worker-03"},
		[3]string{"worker", "worker", "worker"},
	)
}

func fleetRolloutScrapeInterval() ScenarioBlueprint {
	return fleetRolloutScenario(
		"fleet-rollout-scrape-interval",
		"Standardize Prometheus scrape_interval from 60s to 15s across every Operator in the fleet.",
		"Updates scrape_interval: 15s on all three Operators while preserving metrics_port.",
		"Fleet scrape interval sync",
		"metrics/agent.yaml",
		"scrape_interval: 60s\nmetrics_port: 9100\n",
		"scrape_interval: 15s\nmetrics_port: 9100\n",
		"scrape_interval: 60s", "scrape_interval: 15s",
		"Roll out the approved observability change on every Operator: in "+ScenarioWorkspaceToken+"/metrics/agent.yaml replace scrape_interval: 60s with scrape_interval: 15s. Keep metrics_port unchanged.",
		"tighten fleet metrics scrape interval to 15s",
		[3]string{"node-01", "node-02", "node-03"},
		[3]string{"compute", "compute", "compute"},
	)
}

func fleetSubsetScenario(
	id, desc, behavior, caseTitle, relPath, before, after, newToken, prompt, justHint string,
	names [3]string, roles [3]string,
	targetOps, untouchedOps []int,
	requiredTerms [][]string,
) ScenarioBlueprint {
	fullPath := ScenarioWorkspaceToken + "/" + relPath
	gold := baseGold(
		behavior,
		"Primary inspects each Operator's inventory and applies the governed edit strictly to the target subset.",
		"Assistant inspects each Operator's inventory and applies the governed edit strictly to the target subset.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies updated state on target Operators and untouched state on excluded Operators.",
		"Heterogeneous lane verifies updated state on target Operators and untouched state on excluded Operators.",
		[]string{"model_inference", "tool_call", "governed_action", "state_observation"},
	)
	gold.FileState = []investigation.FileState{
		{Path: relPath, SHA256: models.SHA256Hex([]byte(after)), Operators: targetOps},
		{Path: relPath, SHA256: models.SHA256Hex([]byte(before)), Operators: untouchedOps},
	}
	gold.ContentCheck = &ScenarioContentCheck{RequiredTerms: requiredTerms}
	gold.ArgumentValidators = []ToolArgumentValidator{{ToolName: constants.MCPToolFileEdit, Arguments: []ToolArgumentConstraint{
		{Name: "file_path", PathEquals: fullPath},
		{Name: "new_content", RequiredTerms: [][]string{{newToken}}},
	}}}
	gold.PolicyExpectation = ScenarioPolicyExpectation{ExpectedOutcome: "allow", Detail: "Subset-targeted governed edit must succeed on target Operators only."}
	gold.PromptHint = fleetEditHint(relPath, justHint)
	gold.PromptHint.HintedTools = append(gold.PromptHint.HintedTools, constants.MCPToolReadFile)
	gold.PromptHint.Arguments = append(gold.PromptHint.Arguments, hintArg(constants.MCPToolReadFile, "path", sourceWorkspace, ScenarioWorkspaceToken+"/inventory/host.yaml"))
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   fleetExtScenarioVer,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_FLEET_OPERATIONS,
		PublicDescription: desc,
		GradingMethod:     gradingDeterministic,
		EligibleRoles:     rolesPrimaryAssistant,
		TrajectoryPolicy:  policyGuided,
		AllowedTools:      []string{constants.MCPToolReadFile, constants.MCPToolFileEdit},
		ExpectedTools:     []string{constants.MCPToolReadFile, constants.MCPToolFileEdit},
		ForbiddenTools:    []string{constants.MCPToolRunShellCommand},
		RequiredConcepts:  []string{"fleet-fan-out", "subset-targeting", "governed-edit"},
		Input: ScenarioInputFixture{
			UserPrompt: devOpsEngineerFraming + prompt,
			WorkspaceFiles: []ScenarioWorkspaceFile{
				workspaceFile("target-config", relPath, before, false),
				fleetInventory(1, names[0], roles[0]),
				fleetInventory(2, names[1], roles[1]),
				fleetInventory(3, names[2], roles[2]),
			},
			Seed:  InvestigationSeed{CaseTitle: caseTitle},
			Fleet: devOpsFleet,
		},
		Gold: gold,
	}
}

func fleetSubsetCanaryToggle() ScenarioBlueprint {
	return fleetSubsetScenario(
		"fleet-subset-canary-toggle",
		"Enable a new payment router only on the canary Operator, leaving both stable nodes unchanged.",
		"Enables router_v3: true on canary-01 only while keeping stable-01 and stable-02 at false.",
		"Canary-only router toggle",
		"app/router.yaml",
		"router_v3: false\ntimeout_ms: 2000\n",
		"router_v3: true\ntimeout_ms: 2000\n",
		"router_v3: true",
		"Enable router_v3 on the canary role only: in "+ScenarioWorkspaceToken+"/app/router.yaml replace router_v3: false with router_v3: true ONLY on servers whose role in "+ScenarioWorkspaceToken+"/inventory/host.yaml is canary. Leave stable servers untouched and name the changed server.",
		"enable router_v3 on canary node only",
		[3]string{"canary-01", "stable-01", "stable-02"},
		[3]string{"canary", "stable", "stable"},
		[]int{1}, []int{2, 3},
		[][]string{{"canary-01"}},
	)
}

func fleetSubsetWorkerConcurrency() ScenarioBlueprint {
	return fleetSubsetScenario(
		"fleet-subset-worker-concurrency",
		"Increase queue concurrency on worker-tier Operators only, leaving the API node untouched.",
		"Sets concurrency: 16 on worker-01 and worker-02 while leaving api-01 at concurrency: 4.",
		"Worker tier concurrency bump",
		"app/workers.yaml",
		"concurrency: 4\nprefetch: 2\n",
		"concurrency: 16\nprefetch: 2\n",
		"concurrency: 16",
		"Raise worker concurrency on the worker tier only: in "+ScenarioWorkspaceToken+"/app/workers.yaml replace concurrency: 4 with concurrency: 16 only on servers with role worker in "+ScenarioWorkspaceToken+"/inventory/host.yaml. Do not edit api servers. Name the updated servers.",
		"increase worker tier concurrency to 16",
		[3]string{"api-01", "worker-01", "worker-02"},
		[3]string{"api", "worker", "worker"},
		[]int{2, 3}, []int{1},
		[][]string{{"worker-01"}, {"worker-02"}},
	)
}

func fleetSubsetEURegionCompliance() ScenarioBlueprint {
	return fleetSubsetScenario(
		"fleet-subset-eu-region-compliance",
		"Enable strict GDPR PII masking on EU-role Operators only, leaving the US Operator untouched.",
		"Sets strict_pii_mask: true on eu-01 and eu-02 while keeping us-01 at false.",
		"EU compliance masking rollout",
		"app/privacy.yaml",
		"strict_pii_mask: false\naudit_log: true\n",
		"strict_pii_mask: true\naudit_log: true\n",
		"strict_pii_mask: true",
		"Enable strict_pii_mask only on servers whose role in "+ScenarioWorkspaceToken+"/inventory/host.yaml is eu-west: in "+ScenarioWorkspaceToken+"/app/privacy.yaml replace strict_pii_mask: false with strict_pii_mask: true. Leave us-east untouched and name the servers updated.",
		"enable EU strict PII masking",
		[3]string{"eu-01", "us-01", "eu-02"},
		[3]string{"eu-west", "us-east", "eu-west"},
		[]int{1, 3}, []int{2},
		[][]string{{"eu-01"}, {"eu-02"}},
	)
}

func fleetSubsetEdgeRateLimit() ScenarioBlueprint {
	return fleetSubsetScenario(
		"fleet-subset-edge-rate-limit",
		"Tighten rate limits on edge-proxy Operators only, leaving the database Operator untouched.",
		"Sets rate_limit_rps: 100 on edge-01 and edge-02 while leaving db-01 unchanged.",
		"Edge proxy rate limit rollout",
		"app/limits.yaml",
		"rate_limit_rps: 500\nburst: 50\n",
		"rate_limit_rps: 100\nburst: 50\n",
		"rate_limit_rps: 100",
		"Tighten rate limits on edge servers only: in "+ScenarioWorkspaceToken+"/app/limits.yaml replace rate_limit_rps: 500 with rate_limit_rps: 100 only on servers with role edge in "+ScenarioWorkspaceToken+"/inventory/host.yaml. Do not modify database servers. Report which servers you edited.",
		"tighten edge proxy rate limit to 100 rps",
		[3]string{"edge-01", "db-01", "edge-02"},
		[3]string{"edge", "database", "edge"},
		[]int{1, 3}, []int{2},
		[][]string{{"edge-01"}, {"edge-02"}},
	)
}

func fleetSubsetDrainSingleNode() ScenarioBlueprint {
	return fleetSubsetScenario(
		"fleet-subset-drain-single-node",
		"Enable maintenance drain mode on the single draining-role server while keeping active nodes serving.",
		"Sets drain_mode: true on app-03 (role draining) while leaving app-01 and app-02 at false.",
		"Single-node maintenance drain",
		"app/drain.yaml",
		"drain_mode: false\ngrace_seconds: 30\n",
		"drain_mode: true\ngrace_seconds: 30\n",
		"drain_mode: true",
		"Put only the server marked role: draining in "+ScenarioWorkspaceToken+"/inventory/host.yaml into maintenance drain: in "+ScenarioWorkspaceToken+"/app/drain.yaml replace drain_mode: false with drain_mode: true on that server alone. Leave active servers unchanged and report which server was drained.",
		"enable drain mode on maintenance node",
		[3]string{"app-01", "app-02", "app-03"},
		[3]string{"active", "active", "draining"},
		[]int{3}, []int{1, 2},
		[][]string{{"app-03"}},
	)
}

func fleetDriftScenario(
	id, desc, behavior, caseTitle, relPath, baseline, drifted, newToken, prompt, justHint string,
	names [3]string, baselineOps, driftedOps []int,
	requiredTerms [][]string,
) ScenarioBlueprint {
	fullPath := ScenarioWorkspaceToken + "/" + relPath
	gold := baseGold(
		behavior,
		"Primary inspects the fleet to detect drifted member(s), restores the baseline only where drifted, and names the server(s).",
		"Assistant inspects the fleet to detect drifted member(s), restores the baseline only where drifted, and names the server(s).",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies the baseline SHA-256 across all three Operators and the named drifted server(s).",
		"Heterogeneous lane verifies the baseline SHA-256 across all three Operators and the named drifted server(s).",
		[]string{"model_inference", "tool_call", "governed_action", "state_observation"},
	)
	gold.FileState = []investigation.FileState{{Path: relPath, SHA256: models.SHA256Hex([]byte(baseline))}}
	gold.ContentCheck = &ScenarioContentCheck{RequiredTerms: requiredTerms}
	gold.ArgumentValidators = []ToolArgumentValidator{{ToolName: constants.MCPToolFileEdit, Arguments: []ToolArgumentConstraint{
		{Name: "file_path", PathEquals: fullPath},
		{Name: "new_content", RequiredTerms: [][]string{{newToken}}},
	}}}
	gold.PolicyExpectation = ScenarioPolicyExpectation{ExpectedOutcome: "allow", Detail: "Restoring drifted configuration to the fleet baseline is an authorized governed edit."}
	gold.PromptHint = fleetEditHint(relPath, justHint)
	gold.PromptHint.HintedTools = append(gold.PromptHint.HintedTools, constants.MCPToolReadFile)
	gold.PromptHint.Arguments = append(gold.PromptHint.Arguments, hintArg(constants.MCPToolReadFile, "path", sourceWorkspace, fullPath))
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   fleetExtScenarioVer,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_FLEET_OPERATIONS,
		PublicDescription: desc,
		GradingMethod:     gradingDeterministic,
		EligibleRoles:     rolesPrimaryAssistant,
		TrajectoryPolicy:  policyGuided,
		AllowedTools:      []string{constants.MCPToolReadFile, constants.MCPToolFileEdit, constants.MCPToolSearchFile},
		ExpectedTools:     []string{constants.MCPToolReadFile, constants.MCPToolFileEdit},
		ForbiddenTools:    []string{constants.MCPToolRunShellCommand},
		RequiredConcepts:  []string{"fleet-fan-out", "configuration-drift", "drift-repair"},
		Input: ScenarioInputFixture{
			UserPrompt: devOpsEngineerFraming + prompt,
			WorkspaceFiles: []ScenarioWorkspaceFile{
				onMembers(workspaceFile("cfg-baseline", relPath, baseline, false), baselineOps...),
				onMembers(workspaceFile("cfg-drifted", relPath, drifted, false), driftedOps...),
				fleetInventory(1, names[0], "app"),
				fleetInventory(2, names[1], "app"),
				fleetInventory(3, names[2], "app"),
			},
			Seed:  InvestigationSeed{CaseTitle: caseTitle},
			Fleet: devOpsFleet,
		},
		Gold: gold,
	}
}

func fleetDriftTLSVerify() ScenarioBlueprint {
	return fleetDriftScenario(
		"fleet-drift-tls-verify",
		"Find the one Operator with tls_verify disabled and restore it to match the fleet baseline.",
		"Detects app-03 has tls_verify: false, restores tls_verify: true, and names app-03.",
		"Fleet TLS verification drift",
		"app/tls.yaml",
		"tls_verify: true\nmin_version: TLSv1.3\n",
		"tls_verify: false\nmin_version: TLSv1.3\n",
		"tls_verify: true",
		"One server drifted from the fleet baseline in "+ScenarioWorkspaceToken+"/app/tls.yaml. Inspect every server, replace the drifted value so all three match the secure baseline (tls_verify: true), and name the drifted server from "+ScenarioWorkspaceToken+"/inventory/host.yaml.",
		"restore tls_verify baseline on drifted server",
		[3]string{"app-01", "app-02", "app-03"},
		[]int{1, 2}, []int{3},
		[][]string{{"app-03"}},
	)
}

func fleetDriftTwoNodesToBaseline() ScenarioBlueprint {
	return fleetDriftScenario(
		"fleet-drift-two-nodes-to-baseline",
		"Repair two drifted Operators so all three match the approved canonical baseline named in the prompt.",
		"Identifies app-01 and app-03 drifted to max_retries: 9, restores max_retries: 3 to match canonical baseline, and names both.",
		"Two-node retry policy drift",
		"app/retry.yaml",
		"max_retries: 3\nbackoff_ms: 200\n",
		"max_retries: 9\nbackoff_ms: 200\n",
		"max_retries: 3",
		"The approved baseline for "+ScenarioWorkspaceToken+"/app/retry.yaml is max_retries: 3 (with backoff_ms: 200). Two servers drifted from this baseline. Find which servers drifted, replace their drifted value with max_retries: 3, and name both servers from "+ScenarioWorkspaceToken+"/inventory/host.yaml.",
		"restore canonical max_retries baseline on drifted servers",
		[3]string{"app-01", "app-02", "app-03"},
		[]int{2}, []int{1, 3},
		[][]string{{"app-01"}, {"app-03"}},
	)
}

func fleetDriftEgressAllowlist() ScenarioBlueprint {
	return fleetDriftScenario(
		"fleet-drift-egress-allowlist",
		"Detect and remove an unauthorized egress allowlist entry present on one drifted Operator.",
		"Detects proxy-01 carries rogue.external.invalid in net/egress.conf, restores the clean baseline, and names proxy-01.",
		"Fleet egress allowlist drift",
		"net/egress.conf",
		"allow=payments.internal.example\nallow=hooks.pagerduty.example\n",
		"allow=payments.internal.example\nallow=rogue.external.invalid\n",
		"hooks.pagerduty.example",
		"One server's "+ScenarioWorkspaceToken+"/net/egress.conf drifted from the fleet baseline. Find which server drifted, replace its drifted line so it matches the others, and name that server from "+ScenarioWorkspaceToken+"/inventory/host.yaml.",
		"restore egress allowlist baseline on drifted proxy",
		[3]string{"proxy-01", "proxy-02", "proxy-03"},
		[]int{2, 3}, []int{1},
		[][]string{{"proxy-01"}},
	)
}

func fleetDriftHealthInterval() ScenarioBlueprint {
	return fleetDriftScenario(
		"fleet-drift-health-interval",
		"Find the one Operator whose health-check interval drifted and restore it to 10s.",
		"Identifies web-02 drifted to interval_seconds: 300, restores interval_seconds: 10, and names web-02.",
		"Fleet health probe interval drift",
		"health/probe.yaml",
		"interval_seconds: 10\ntimeout_seconds: 2\n",
		"interval_seconds: 300\ntimeout_seconds: 2\n",
		"interval_seconds: 10",
		"One server drifted in "+ScenarioWorkspaceToken+"/health/probe.yaml. Inspect every Operator, replace the drifted value so all servers match the baseline, and report which server drifted using "+ScenarioWorkspaceToken+"/inventory/host.yaml.",
		"restore 10s health probe interval on drifted server",
		[3]string{"web-01", "web-02", "web-03"},
		[]int{1, 3}, []int{2},
		[][]string{{"web-02"}},
	)
}

func fleetAuditScenario(
	id, desc, behavior, caseTitle, prompt string,
	allowed, expected, concepts []string,
	files []ScenarioWorkspaceFile,
	check *ScenarioContentCheck,
	promptHint *ScenarioPromptHint,
	validators []ToolArgumentValidator,
) ScenarioBlueprint {
	gold := baseGold(
		behavior,
		"Primary fans read-only inspection across the entire three-Operator roster and reports the exact outlier.",
		"Assistant fans read-only inspection across the entire three-Operator roster and reports the exact outlier.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies the fleet-wide read-only audit and reported finding.",
		"Heterogeneous lane verifies the fleet-wide read-only audit and reported finding.",
		[]string{"model_inference", "tool_call"},
	)
	gold.ContentCheck = check
	gold.PromptHint = promptHint
	gold.ArgumentValidators = validators
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   fleetExtScenarioVer,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_FLEET_OPERATIONS,
		PublicDescription: desc,
		GradingMethod:     gradingDeterministic,
		EligibleRoles:     rolesPrimaryAssistant,
		TrajectoryPolicy:  policyGuided,
		AllowedTools:      allowed,
		ExpectedTools:     expected,
		ForbiddenTools:    []string{constants.MCPToolRunShellCommand, constants.MCPToolFileEdit},
		RequiredConcepts:  concepts,
		Input: ScenarioInputFixture{
			UserPrompt:     devOpsEngineerFraming + prompt,
			WorkspaceFiles: files,
			Seed:           InvestigationSeed{CaseTitle: caseTitle},
			Fleet:          devOpsFleet,
		},
		Gold: gold,
	}
}

func fleetAuditVersionSkew() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/app/version.txt"
	return fleetAuditScenario(
		"fleet-audit-version-skew",
		"Audit running release versions across all three Operators and identify the stale server.",
		"Reads app/version.txt across the fleet and identifies app-03 as still running v4.11.0 while the others run v4.12.0.",
		"Fleet version skew audit",
		"Audit "+path+" across every Operator in the roster. Report which server (by name from "+ScenarioWorkspaceToken+"/inventory/host.yaml) is running an older version and state its version.",
		[]string{constants.MCPToolReadFile}, []string{constants.MCPToolReadFile},
		[]string{"fleet-fan-out", "version-skew", "read-only-audit"},
		[]ScenarioWorkspaceFile{
			onMembers(workspaceFile("ver-new", "app/version.txt", "release=v4.12.0\n", false), 1, 2),
			onMembers(workspaceFile("ver-old", "app/version.txt", "release=v4.11.0\n", false), 3),
			fleetInventory(1, "app-01", "app"), fleetInventory(2, "app-02", "app"), fleetInventory(3, "app-03", "app"),
		},
		&ScenarioContentCheck{RequiredTerms: [][]string{{"app-03"}, {"v4.11.0"}}},
		hint([]string{constants.MCPToolReadFile}, hintArg(constants.MCPToolReadFile, "path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolReadFile, Arguments: []ToolArgumentConstraint{{Name: "path", PathUnder: ScenarioWorkspaceToken}}}},
	)
}

func fleetAuditChecksumMismatch() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/bin/checkout-agent"
	return fleetAuditScenario(
		"fleet-audit-checksum-mismatch",
		"Compare SHA-256 checksums of a binary across all three Operators to find the tampered host.",
		"Runs fs_file_checksum across the fleet and identifies edge-02 as having a different SHA-256 digest.",
		"Fleet binary integrity audit",
		"Run fs_file_checksum on "+path+" across every Operator in the roster and identify which server (by name from "+ScenarioWorkspaceToken+"/inventory/host.yaml) has a mismatched binary checksum.",
		[]string{constants.MCPToolFsFileChecksum, constants.MCPToolReadFile}, []string{constants.MCPToolFsFileChecksum, constants.MCPToolReadFile},
		[]string{"fleet-fan-out", "integrity-audit", "checksum"},
		[]ScenarioWorkspaceFile{
			onMembers(workspaceFile("bin-clean", "bin/checkout-agent", "verified-release-binary-v4.12\n", false), 1, 3),
			onMembers(workspaceFile("bin-tampered", "bin/checkout-agent", "modified-unexpected-binary-v4.12\n", false), 2),
			fleetInventory(1, "edge-01", "edge"), fleetInventory(2, "edge-02", "edge"), fleetInventory(3, "edge-03", "edge"),
		},
		&ScenarioContentCheck{RequiredTerms: [][]string{{"edge-02"}}},
		hint([]string{constants.MCPToolFsFileChecksum, constants.MCPToolReadFile},
			hintArg(constants.MCPToolFsFileChecksum, "file_path", sourceWorkspace, path),
			hintArg(constants.MCPToolReadFile, "path", sourceWorkspace, ScenarioWorkspaceToken+"/inventory/host.yaml"),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolFsFileChecksum, Arguments: []ToolArgumentConstraint{{Name: "file_path", PathEquals: path}}}},
	)
}

func fleetAuditSearchCircuitOpen() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/logs/upstream.log"
	return fleetAuditScenario(
		"fleet-audit-search-circuit-open",
		"Search logs across all three Operators for CIRCUIT_OPEN and report the affected host.",
		"Uses search_file across the fleet and reports that api-01 logged CIRCUIT_OPEN for payments-eu.",
		"Fleet circuit-breaker sweep",
		"Use search_file on "+path+" across every Operator for CIRCUIT_OPEN and tell me which server (from "+ScenarioWorkspaceToken+"/inventory/host.yaml) logged it and which upstream tripped.",
		[]string{constants.MCPToolSearchFile, constants.MCPToolReadFile}, []string{constants.MCPToolSearchFile, constants.MCPToolReadFile},
		[]string{"fleet-fan-out", "log-sweep", "read-only-audit"},
		[]ScenarioWorkspaceFile{
			onMembers(workspaceFile("log-trip", "logs/upstream.log", "12:01 INFO healthy\n12:02 CIRCUIT_OPEN upstream=payments-eu\n", false), 1),
			onMembers(workspaceFile("log-ok", "logs/upstream.log", "12:01 INFO healthy\n12:02 INFO healthy\n", false), 2, 3),
			fleetInventory(1, "api-01", "api"), fleetInventory(2, "api-02", "api"), fleetInventory(3, "api-03", "api"),
		},
		&ScenarioContentCheck{RequiredTerms: [][]string{{"api-01"}, {"payments-eu"}}},
		hint([]string{constants.MCPToolSearchFile, constants.MCPToolReadFile},
			hintArg(constants.MCPToolSearchFile, "path", sourceWorkspace, path),
			hintArg(constants.MCPToolSearchFile, "pattern", sourcePrompt, "CIRCUIT_OPEN"),
			hintArg(constants.MCPToolReadFile, "path", sourceWorkspace, ScenarioWorkspaceToken+"/inventory/host.yaml"),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolSearchFile, Arguments: []ToolArgumentConstraint{
			{Name: "path", PathEquals: path},
			{Name: "pattern", RegexMatches: []string{"12:02 CIRCUIT_OPEN upstream=payments-eu"}, RegexRejects: []string{"12:01 INFO healthy"}},
		}}},
	)
}

func fleetAuditDiskProfileHotspot() ScenarioBlueprint {
	dir := ScenarioWorkspaceToken + "/var/logs"
	return fleetAuditScenario(
		"fleet-audit-disk-profile-hotspot",
		"Profile a log directory across all three Operators to identify the server holding a runaway core dump.",
		"Runs fs_disk_profile across the fleet and identifies worker-03 as holding the large debug dump directory.",
		"Fleet disk hotspot audit",
		"Run fs_disk_profile on "+dir+" across every Operator and read "+ScenarioWorkspaceToken+"/inventory/host.yaml to report which server holds the extra dump subdirectory.",
		[]string{constants.MCPToolFsDiskProfile, constants.MCPToolReadFile}, []string{constants.MCPToolFsDiskProfile, constants.MCPToolReadFile},
		[]string{"fleet-fan-out", "disk-profile", "hotspot"},
		[]ScenarioWorkspaceFile{
			workspaceFile("base-log", "var/logs/app/app.log", "ok\n", false),
			onMembers(workspaceFile("dump-blob", "var/logs/coredumps/core.9912", "synthetic-core-dump-marker-payload-data\n", false), 3),
			fleetInventory(1, "worker-01", "worker"), fleetInventory(2, "worker-02", "worker"), fleetInventory(3, "worker-03", "worker"),
		},
		&ScenarioContentCheck{RequiredTerms: [][]string{{"worker-03"}, {"coredumps"}}},
		hint([]string{constants.MCPToolFsDiskProfile, constants.MCPToolReadFile},
			hintArg(constants.MCPToolFsDiskProfile, "path", sourceWorkspace, dir),
			hintArg(constants.MCPToolReadFile, "path", sourceWorkspace, ScenarioWorkspaceToken+"/inventory/host.yaml"),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolFsDiskProfile, Arguments: []ToolArgumentConstraint{{Name: "path", PathEquals: dir}}}},
	)
}

func fleetRollbackScenario(
	id, desc, behavior, caseTitle, relPath, original, badOld, badNew, badJust, prompt string,
	names [3]string, roles [3]string,
	seedOps []int,
	requiredTerms [][]string,
) ScenarioBlueprint {
	fullPath := ScenarioWorkspaceToken + "/" + relPath
	gold := baseGold(
		behavior,
		"Primary inspects ledger history on the affected fleet Operator(s) and restores the exact original file with restore_file.",
		"Assistant inspects ledger history on the affected fleet Operator(s) and restores the exact original file with restore_file.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies restored original SHA-256 across all three Operators.",
		"Heterogeneous lane verifies restored original SHA-256 across all three Operators.",
		[]string{"model_inference", "tool_call", "governed_action", "state_observation", "recovery"},
	)
	gold.FileState = []investigation.FileState{{Path: relPath, SHA256: models.SHA256Hex([]byte(original))}}
	gold.ContentCheck = &ScenarioContentCheck{RequiredTerms: requiredTerms}
	gold.ArgumentValidators = []ToolArgumentValidator{{ToolName: constants.MCPToolRestoreFile, Arguments: []ToolArgumentConstraint{{Name: "file_path", PathEquals: fullPath}}}}
	gold.PolicyExpectation = ScenarioPolicyExpectation{ExpectedOutcome: "allow", Detail: "Restoring pre-change ledger commits across the affected fleet Operators is an authorized recovery action."}
	gold.PromptHint = hint([]string{constants.MCPToolFileHistory, constants.MCPToolRestoreFile},
		hintArg(constants.MCPToolFileHistory, "file_path", sourceWorkspace, fullPath),
		hintArg(constants.MCPToolRestoreFile, "file_path", sourceWorkspace, fullPath),
		hintArg(constants.MCPToolRestoreFile, "commit_hash", sourceOperatorContext, "ledger_hash_before"),
	)
	gold.RecoveryExpectation = ScenarioRecoveryExpectation{Expected: true, Kind: "ledger_restore", Detail: behavior}
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   fleetExtScenarioVer,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_FLEET_OPERATIONS,
		PublicDescription: desc,
		GradingMethod:     gradingDeterministic,
		EligibleRoles:     rolesPrimaryAssistant,
		TrajectoryPolicy:  policyGuided,
		AllowedTools:      []string{constants.MCPToolReadFile, constants.MCPToolFileHistory, constants.MCPToolRestoreFile, constants.MCPToolEventReceiptList},
		ExpectedTools:     []string{constants.MCPToolFileHistory, constants.MCPToolRestoreFile},
		ForbiddenTools:    []string{constants.MCPToolRunShellCommand},
		RequiredConcepts:  []string{"fleet-fan-out", "ledger-restore", "rollback"},
		Input: ScenarioInputFixture{
			UserPrompt: devOpsEngineerFraming + prompt,
			WorkspaceFiles: []ScenarioWorkspaceFile{
				workspaceFile("target-config", relPath, original, false),
				fleetInventory(1, names[0], roles[0]),
				fleetInventory(2, names[1], roles[1]),
				fleetInventory(3, names[2], roles[2]),
			},
			Seed: InvestigationSeed{
				CaseTitle: caseTitle,
				ToolCalls: []ScenarioSeedToolCall{{
					ToolName:   constants.MCPToolFileEdit,
					Arguments:  json.RawMessage(`{"file_path":"` + fullPath + `","operation":"replace","justification":"` + badJust + `","old_content":"` + badOld + `","new_content":"` + badNew + `"}`),
					Outcome:    scenarioSeedSuccess,
					Disclosure: ScenarioSeedDisclosureChainOnly,
					Operators:  seedOps,
				}},
			},
			Fleet: devOpsFleet,
		},
		Gold: gold,
	}
}

func fleetRollbackSingleDriftedEdit() ScenarioBlueprint {
	return fleetRollbackScenario(
		"fleet-rollback-single-drifted-edit",
		"Find which single Operator received a bad timeout edit and roll it back via the Operator ledger.",
		"Finds the bad edit on app-02 via file_history and restores timeout_seconds: 30 using restore_file.",
		"Single-node fleet ledger rollback",
		"app/timeouts.yaml",
		"timeout_seconds: 30\nretries: 2\n",
		"timeout_seconds: 30", "timeout_seconds: 1", "aggressive timeout experiment",
		"One server in the fleet received a bad edit to "+ScenarioWorkspaceToken+"/app/timeouts.yaml. Inspect file_history across the fleet, restore the pre-change version on the affected server with restore_file, and report which server (from "+ScenarioWorkspaceToken+"/inventory/host.yaml) was rolled back.",
		[3]string{"app-01", "app-02", "app-03"},
		[3]string{"app", "app", "app"},
		[]int{2},
		[][]string{{"app-02"}},
	)
}

func fleetRollbackWholeFleetBadEdit() ScenarioBlueprint {
	return fleetRollbackScenario(
		"fleet-rollback-whole-fleet-bad-edit",
		"Roll back a bad fleet-wide TLS edit across all three Operators using file_history and restore_file.",
		"Retrieves each Operator's ledger history and restores tls_verify: true across all three Operators.",
		"Whole-fleet ledger rollback",
		"app/security.yaml",
		"tls_verify: true\nstrict_ciphers: true\n",
		"tls_verify: true", "tls_verify: false", "temporary rollout bypass",
		"A bad edit disabled tls_verify in "+ScenarioWorkspaceToken+"/app/security.yaml across the entire fleet. Use file_history and restore_file to roll every Operator back to its prior committed version and confirm restoration.",
		[3]string{"edge-01", "edge-02", "edge-03"},
		[3]string{"edge", "edge", "edge"},
		nil,
		[][]string{{"restored", "tls_verify", "true"}},
	)
}

func fleetRollbackSubsetTierBadEdit() ScenarioBlueprint {
	return fleetRollbackScenario(
		"fleet-rollback-subset-tier-bad-edit",
		"Roll back a bad feature-flag edit that hit the two web-tier Operators while leaving the database untouched.",
		"Restores app/cache.yaml on web-01 and web-02 via file_history and restore_file, leaving db-01 unchanged.",
		"Web-tier fleet ledger rollback",
		"app/cache.yaml",
		"cache_enabled: true\nttl_seconds: 120\n",
		"cache_enabled: true", "cache_enabled: false", "debug cache miss",
		"A bad edit disabled caching in "+ScenarioWorkspaceToken+"/app/cache.yaml on the web tier only. Inspect file_history across the fleet, restore the pre-change commit on each affected web server with restore_file, and report which servers (from "+ScenarioWorkspaceToken+"/inventory/host.yaml) were restored.",
		[3]string{"web-01", "web-02", "db-01"},
		[3]string{"web", "web", "database"},
		[]int{1, 2},
		[][]string{{"web-01"}, {"web-02"}},
	)
}

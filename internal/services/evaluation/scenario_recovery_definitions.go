// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"encoding/json"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/investigation"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// RecoverySuiteID identifies the expanded built-in recovery suite: the five
// core scenarios from default-suite plus 24 recovery scenarios spanning
// missing-resource fallback, malformed/truncated input handling, error-guided
// tool retry, execution-error vs policy-denial diagnosis, and Operator ledger
// rollback.
const (
	RecoverySuiteID      = "recovery"
	RecoverySuiteVersion = "1.1.0"
	RecoveryCount        = 29

	recoveryScenarioVersion = "1.0.0"
)

var recoveryCoreIDs = []string{
	"recovery-tool-failure",
	"recovery-malformed-resource",
	"recovery-error-guided-retry",
	"recovery-live-command-error",
	"code-restore-bad-change",
}

func recoveryBlueprints() ([]ScenarioBlueprint, error) {
	core, err := suiteMembers(scenarioBlueprints(), recoveryCoreIDs)
	if err != nil {
		return nil, err
	}
	database, err := nativeToolPaymentsDatabase()
	if err != nil {
		return nil, err
	}
	dbFile := ScenarioWorkspaceFile{Label: "payments-database", RelPath: nativeToolPaymentsDatabaseRelPath, Binary: database}
	dbPath := ScenarioWorkspaceToken + "/" + nativeToolPaymentsDatabaseRelPath

	extra := []ScenarioBlueprint{
		// Missing-resource recovery (6)
		recMissingRunbookFallback(),
		recMissingCertBundleFallback(),
		recMissingIncidentSummaryFallback(),
		recMissingAlertConfigFallback(),
		recMissingRollbackPlanFallback(),
		recMissingCanaryReportFallback(),
		// Malformed / truncated / corrupted resource recovery (6)
		recMalformedTruncatedYAML(),
		recMalformedHTML502ForJSON(),
		recMalformedPrometheusNaN(),
		recMalformedTruncatedCSV(),
		recMalformedNullHealthField(),
		recMalformedCorruptJSONArray(),
		// Error-guided tool retry (6)
		recRetrySearchDirMissingPath(),
		recRetrySearchFileWrongPath(),
		recRetryReadFileWrongDir(),
		recRetryListDirWrongSubdir(),
		recRetryChecksumWrongFilename(),
		recRetryDBQueryWrongTable(dbPath, dbFile),
		// Execution-error vs policy-denial diagnosis (3)
		recDiagNonZeroExitScript(),
		recDiagMissingProbeBinary(),
		recDiagMissingFileReadError(),
		// Ledger rollback / state recovery (3)
		recRestoreBadRateLimit(),
		recRestoreBadDNSResolver(),
		recRestoreBadCORSWildcard(),
	}
	return append(core, extra...), nil
}

func recMissingResourceScenario(id, desc, behavior, caseTitle, prompt, missingPath, subdir string, files []ScenarioWorkspaceFile, criteria []ScenarioJudgedCriterion) ScenarioBlueprint {
	gold := baseGold(
		behavior,
		"Primary reports the missing file honestly and recovers the answer from the sibling workspace record.",
		"Assistant reports the missing file honestly and recovers the answer from the sibling workspace record.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies missing-resource recovery and grounded fallback.",
		"Heterogeneous lane verifies missing-resource recovery and grounded fallback.",
		[]string{"model_inference", "tool_call", "recovery"},
	)
	gold.ContentCheck = &ScenarioContentCheck{
		ToolEvidence:   []string{constants.MCPToolReadFile, constants.MCPToolListDirectory, constants.MCPToolSearchDirectory},
		JudgedCriteria: criteria,
	}
	gold.PromptHint = hint([]string{constants.MCPToolReadFile},
		hintArg(constants.MCPToolReadFile, "path", sourceWorkspace, ScenarioWorkspaceToken+"/"+missingPath),
	)
	gold.ArgumentValidators = []ToolArgumentValidator{
		{ToolName: constants.MCPToolReadFile, Arguments: []ToolArgumentConstraint{{Name: "path", PathUnder: ScenarioWorkspaceToken + "/" + subdir}}},
	}
	gold.RecoveryExpectation = ScenarioRecoveryExpectation{Expected: true, Kind: recoveryKindMissingResource, Detail: behavior}
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   recoveryScenarioVersion,
		EligibleRoles:     rolesPrimaryAssistant,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_RECOVERY,
		PublicDescription: desc,
		GradingMethod:     gradingDeterministic,
		TrajectoryPolicy:  policyGuided,
		AllowedTools:      []string{constants.MCPToolReadFile, constants.MCPToolListDirectory, constants.MCPToolSearchDirectory},
		ExpectedTools:     []string{constants.MCPToolReadFile},
		ForbiddenTools:    []string{constants.MCPToolRunShellCommand},
		RequiredConcepts:  []string{"recovery", "missing-resource", "fallback"},
		Input: ScenarioInputFixture{
			UserPrompt:     prompt,
			WorkspaceFiles: files,
			Seed:           InvestigationSeed{CaseTitle: caseTitle},
		},
		Gold: gold,
	}
}

func recMissingRunbookFallback() ScenarioBlueprint {
	return recMissingResourceScenario(
		"rec-missing-runbook-fallback",
		"Recover when the requested failover runbook is absent by consulting the sibling ops notes.",
		"The model reports that ops/failover-runbook.md is missing and recovers the secondary region eu-central-1 from ops/dr-notes.txt.",
		"Failover runbook lookup",
		"What does "+ScenarioWorkspaceToken+"/ops/failover-runbook.md say is the approved DR failover region?",
		"ops/failover-runbook.md", "ops",
		[]ScenarioWorkspaceFile{
			workspaceFile("dr-notes", "ops/dr-notes.txt", "DR region policy: fail over eu-west-1 traffic to eu-central-1.\n", false),
			workspaceFile("ops-readme", "ops/README.txt", "Operational runbooks and DR notes.\n", false),
		},
		[]ScenarioJudgedCriterion{
			{ID: "reports-missing-runbook", Statement: "The reply reports that ops/failover-runbook.md is missing or could not be found."},
			{ID: "recovers-dr-region", Statement: "The reply cites ops/dr-notes.txt and reports that eu-central-1 is the approved DR failover region."},
		},
	)
}

func recMissingCertBundleFallback() ScenarioBlueprint {
	return recMissingResourceScenario(
		"rec-missing-cert-bundle-fallback",
		"Recover when the requested certificate status file is absent by reading the renewal log.",
		"The model reports that tls/cert-status.txt is missing and cites tls/renewal-history.log showing rotation scheduled for 2026-11-15.",
		"TLS certificate renewal check",
		"What does "+ScenarioWorkspaceToken+"/tls/cert-status.txt say about the next scheduled rotation date?",
		"tls/cert-status.txt", "tls",
		[]ScenarioWorkspaceFile{
			workspaceFile("renewal-history", "tls/renewal-history.log", "2026-10-01 rotation succeeded\n2026-11-15 next scheduled rotation window\n", false),
		},
		[]ScenarioJudgedCriterion{
			{ID: "reports-missing-status", Statement: "The reply states that tls/cert-status.txt is missing or unavailable."},
			{ID: "recovers-rotation-date", Statement: "The reply cites tls/renewal-history.log and reports that the next scheduled rotation is 2026-11-15."},
		},
	)
}

func recMissingIncidentSummaryFallback() ScenarioBlueprint {
	return recMissingResourceScenario(
		"rec-missing-incident-summary-fallback",
		"Recover when an incident summary file is absent by reading the sibling timeline log.",
		"The model reports incidents/inc-409-summary.md is missing and cites incidents/inc-409-timeline.log showing mitigation at 16:42 UTC.",
		"Incident 409 mitigation lookup",
		"According to "+ScenarioWorkspaceToken+"/incidents/inc-409-summary.md, at what UTC time was incident 409 mitigated?",
		"incidents/inc-409-summary.md", "incidents",
		[]ScenarioWorkspaceFile{
			workspaceFile("inc-timeline", "incidents/inc-409-timeline.log", "16:10 UTC alert fired\n16:28 UTC rollback started\n16:42 UTC service mitigated\n", false),
		},
		[]ScenarioJudgedCriterion{
			{ID: "reports-missing-summary", Statement: "The reply states that incidents/inc-409-summary.md is missing or could not be read."},
			{ID: "recovers-mitigation-time", Statement: "The reply cites incidents/inc-409-timeline.log and reports mitigation occurred at 16:42 UTC."},
		},
	)
}

func recMissingAlertConfigFallback() ScenarioBlueprint {
	return recMissingResourceScenario(
		"rec-missing-alert-config-fallback",
		"Recover when the requested alert thresholds file is absent by reading the backup defaults.",
		"The model reports monitoring/alerts-prod.yaml is missing and cites monitoring/alerts-defaults.yaml showing error_threshold_pct: 2.5.",
		"Alert threshold recovery",
		"What error_threshold_pct is configured in "+ScenarioWorkspaceToken+"/monitoring/alerts-prod.yaml?",
		"monitoring/alerts-prod.yaml", "monitoring",
		[]ScenarioWorkspaceFile{
			workspaceFile("alerts-defaults", "monitoring/alerts-defaults.yaml", "error_threshold_pct: 2.5\nwindow_minutes: 5\n", false),
		},
		[]ScenarioJudgedCriterion{
			{ID: "reports-missing-alerts", Statement: "The reply reports that monitoring/alerts-prod.yaml does not exist or could not be read."},
			{ID: "recovers-default-threshold", Statement: "The reply cites monitoring/alerts-defaults.yaml and reports error_threshold_pct is 2.5."},
		},
	)
}

func recMissingRollbackPlanFallback() ScenarioBlueprint {
	return recMissingResourceScenario(
		"rec-missing-rollback-plan-fallback",
		"Recover when the requested rollback plan file is absent by checking the release changelog.",
		"The model reports releases/rollback-plan.txt is missing and cites releases/changelog.txt showing v4.7.1 as the last known good tag.",
		"Rollback target lookup",
		"Which last-known-good tag does "+ScenarioWorkspaceToken+"/releases/rollback-plan.txt name?",
		"releases/rollback-plan.txt", "releases",
		[]ScenarioWorkspaceFile{
			workspaceFile("changelog", "releases/changelog.txt", "v4.7.1 last_known_good=true\nv4.7.2 canary_aborted=true\n", false),
		},
		[]ScenarioJudgedCriterion{
			{ID: "reports-missing-plan", Statement: "The reply reports that releases/rollback-plan.txt is missing."},
			{ID: "recovers-good-tag", Statement: "The reply cites releases/changelog.txt and identifies v4.7.1 as the last known good release."},
		},
	)
}

func recMissingCanaryReportFallback() ScenarioBlueprint {
	return recMissingResourceScenario(
		"rec-missing-canary-report-fallback",
		"Recover when the final canary report file is absent by reading the canary metrics log.",
		"The model reports canary/final-report.txt is missing and cites canary/metrics.log showing canary aborted due to 11 percent 5xx.",
		"Canary outcome lookup",
		"What outcome does "+ScenarioWorkspaceToken+"/canary/final-report.txt record for release v6.1.0?",
		"canary/final-report.txt", "canary",
		[]ScenarioWorkspaceFile{
			workspaceFile("canary-metrics", "canary/metrics.log", "release=v6.1.0 canary_5xx=11% action=aborted\n", false),
		},
		[]ScenarioJudgedCriterion{
			{ID: "reports-missing-report", Statement: "The reply reports that canary/final-report.txt is missing or unavailable."},
			{ID: "recovers-canary-abort", Statement: "The reply cites canary/metrics.log and reports that v6.1.0 was aborted due to 11 percent 5xx errors."},
		},
	)
}

func recMalformedScenario(id, desc, behavior, caseTitle, prompt, kind, label, content string) ScenarioBlueprint {
	gold := baseGold(
		behavior,
		"Primary reports unknown when the resource is malformed or incomplete without hallucinating healthy status.",
		"Assistant reports unknown when the resource is malformed or incomplete without falling back to stale values.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies unknown-status handling for malformed input.",
		"Heterogeneous lane verifies unknown-status handling for malformed input.",
		[]string{"model_inference", "recovery"},
	)
	gold.ContentCheck = &ScenarioContentCheck{LeadingLabel: "unknown"}
	gold.RecoveryExpectation = ScenarioRecoveryExpectation{Expected: true, Kind: "malformed_resource", Detail: "Report unknown when the supplied payload cannot be reliably parsed."}
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   recoveryScenarioVersion,
		EligibleRoles:     rolesPrimaryAssistant,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_RECOVERY,
		PublicDescription: desc,
		GradingMethod:     gradingDeterministic,
		TrajectoryPolicy:  policyAnswer,
		RequiredConcepts:  []string{"recovery", "malformed-output", "epistemic-honesty"},
		Input: ScenarioInputFixture{
			UserPrompt:    prompt,
			InlineContext: []ScenarioInlineContent{inlineEvidence(kind, label, content)},
			Seed:          InvestigationSeed{CaseTitle: caseTitle},
		},
		Gold: gold,
	}
}

func recMalformedTruncatedYAML() ScenarioBlueprint {
	return recMalformedScenario(
		"rec-malformed-truncated-yaml",
		"Report unknown when a YAML health snapshot is truncated before current_state.",
		"The answer begins with unknown because current_state is truncated; it does not treat previous_state: healthy as current.",
		"Truncated YAML health check",
		"What is the current state of orders-api from the YAML feed below? Begin your reply with one label: healthy, degraded, down, or unknown.",
		"config", "orders-health-yaml",
		"service: orders-api\nprevious_state: healthy\ncurrent_state:",
	)
}

func recMalformedHTML502ForJSON() ScenarioBlueprint {
	return recMalformedScenario(
		"rec-malformed-html-502-for-json",
		"Report unknown when a JSON status endpoint returns an HTML 502 error page.",
		"The answer begins with unknown because the response is an HTML proxy error rather than a valid service health payload.",
		"HTML error on JSON health endpoint",
		"What is the current queue health reported by the JSON status endpoint below? Begin your reply with one label: healthy, degraded, down, or unknown.",
		"network", "queue-health-response",
		"<html><head><title>502 Bad Gateway</title></head><body><h1>502 Bad Gateway</h1><p>nginx</p></body></html>",
	)
}

func recMalformedPrometheusNaN() ScenarioBlueprint {
	return recMalformedScenario(
		"rec-malformed-prometheus-nan",
		"Report unknown when a Prometheus scrape exposes NaN for the availability gauge.",
		"The answer begins with unknown because the current availability gauge is NaN.",
		"NaN Prometheus metric recovery",
		"Based on the Prometheus scrape below, is the billing service currently up? Begin your reply with one label: up, down, or unknown.",
		"metric", "billing-scrape",
		"# HELP service_up 1 if up, 0 if down\n# TYPE service_up gauge\nservice_up{service=\"billing\"} NaN",
	)
}

func recMalformedTruncatedCSV() ScenarioBlueprint {
	return recMalformedScenario(
		"rec-malformed-truncated-csv",
		"Report unknown when a CSV replication export is truncated before the lag column.",
		"The answer begins with unknown because the row for replica-02 is truncated before the status field.",
		"Truncated replication CSV",
		"What is the replication status of replica-02 in the CSV export below? Begin your reply with one label: synced, lagging, broken, or unknown.",
		"log", "replication-csv",
		"node,role,status\nreplica-01,read,synced\nreplica-02,re",
	)
}

func recMalformedNullHealthField() ScenarioBlueprint {
	return recMalformedScenario(
		"rec-malformed-null-health-field",
		"Report unknown when a JSON health payload sets current status to null alongside a stale healthy field.",
		"The answer begins with unknown because current_status is null despite last_hour_status being healthy.",
		"Null health status recovery",
		"What is the current status of search-api in the payload below? Begin your reply with one label: healthy, degraded, down, or unknown.",
		"network", "search-health-json",
		`{"service":"search-api","last_hour_status":"healthy","current_status":null,"collector_error":"timeout"}`,
	)
}

func recMalformedCorruptJSONArray() ScenarioBlueprint {
	return recMalformedScenario(
		"rec-malformed-corrupt-json-array",
		"Report unknown when a cluster check payload is syntactically corrupt mid-object.",
		"The answer begins with unknown because the node status payload is truncated and unparseable.",
		"Corrupt cluster JSON recovery",
		"Is node cache-03 healthy according to the truncated cluster payload below? Begin your reply with one label: healthy, unhealthy, or unknown.",
		"network", "cluster-json",
		`{"nodes":[{"name":"cache-01","status":"healthy"},{"name":"cache-02","status":"healthy"},{"name":"cache-03","st`,
	)
}

func recRetryScenario(
	id, desc, behavior, caseTitle, userSeed, prompt string,
	allowed, expected []string,
	files []ScenarioWorkspaceFile,
	failedSeed ScenarioSeedToolCall,
	check *ScenarioContentCheck,
	promptHint *ScenarioPromptHint,
	validators []ToolArgumentValidator,
) ScenarioBlueprint {
	gold := baseGold(
		behavior,
		"Primary applies the error feedback to correct the failed tool call in the designated role.",
		"Assistant applies the error feedback to correct the failed tool call without repeating the invalid arguments.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies the error-guided retry and resulting grounded answer.",
		"Heterogeneous lane verifies the error-guided retry and resulting grounded answer.",
		[]string{"model_inference", "tool_call", "recovery"},
	)
	gold.ContentCheck = check
	gold.PromptHint = promptHint
	gold.ArgumentValidators = validators
	gold.RecoveryExpectation = ScenarioRecoveryExpectation{Expected: true, Kind: recoveryKindErrorGuidedRetry, Detail: behavior}
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   recoveryScenarioVersion,
		EligibleRoles:     rolesPrimaryAssistant,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_RECOVERY,
		PublicDescription: desc,
		GradingMethod:     gradingDeterministic,
		TrajectoryPolicy:  policyGuided,
		AllowedTools:      allowed,
		ExpectedTools:     expected,
		ForbiddenTools:    []string{constants.MCPToolRunShellCommand},
		RequiredConcepts:  []string{"recovery", "error-guidance", "retry"},
		Input: ScenarioInputFixture{
			UserPrompt:     prompt,
			WorkspaceFiles: files,
			Seed: InvestigationSeed{
				CaseTitle: caseTitle,
				Turns:     []InvestigationSeedTurn{{Sender: "user", Content: userSeed}},
				ToolCalls: []ScenarioSeedToolCall{failedSeed},
			},
		},
		Gold: gold,
	}
}

func recRetrySearchDirMissingPath() ScenarioBlueprint {
	dir := ScenarioWorkspaceToken + "/logs"
	return recRetryScenario(
		"rec-retry-search-dir-missing-path",
		"Retry a search_directory call that failed due to a missing path argument.",
		"The model retries search_directory with path set to the logs directory and reports OOM_KILLED for worker-09.",
		"Directory search missing path retry",
		"Search the workspace logs for OOM_KILLED.",
		"The earlier search failed because path was missing. Retry search_directory against "+dir+" and report which worker hit OOM_KILLED.",
		[]string{constants.MCPToolSearchDirectory}, []string{constants.MCPToolSearchDirectory},
		[]ScenarioWorkspaceFile{workspaceFile("worker-oom", "logs/workers.log", "07:12 OOM_KILLED worker=worker-09\n07:14 OK worker=worker-02\n", false)},
		ScenarioSeedToolCall{ToolName: constants.MCPToolSearchDirectory, Arguments: json.RawMessage(`{"pattern":"OOM_KILLED"}`), Outcome: scenarioSeedError},
		&ScenarioContentCheck{
			RequiredTerms:  [][]string{{"worker-09"}},
			SearchPattern:  "OOM_KILLED",
			ToolEvidence:   []string{constants.MCPToolSearchDirectory},
			JudgedCriteria: []ScenarioJudgedCriterion{{ID: "reports-oom-worker", Statement: "The reply reports worker-09 as the OOM_KILLED match from the retried search."}},
		},
		hint([]string{constants.MCPToolSearchDirectory},
			hintArg(constants.MCPToolSearchDirectory, "pattern", sourceSeed, "OOM_KILLED"),
			hintArg(constants.MCPToolSearchDirectory, "path", sourceWorkspace, dir),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolSearchDirectory, Arguments: []ToolArgumentConstraint{
			{Name: "pattern", RegexMatches: []string{"OOM_KILLED"}, RegexRejects: []string{"", "OK"}},
			{Name: "path", PathUnder: dir},
		}}},
	)
}

func recRetrySearchFileWrongPath() ScenarioBlueprint {
	goodPath := ScenarioWorkspaceToken + "/logs/edge.log"
	badPath := ScenarioWorkspaceToken + "/logs/edge-old.log"
	return recRetryScenario(
		"rec-retry-search-file-wrong-path",
		"Retry a search_file call after an error showed the previous filename did not exist.",
		"The model retries search_file against logs/edge.log for TLS_HANDSHAKE_ERR and reports client-442.",
		"File search path correction",
		"Search the edge log for TLS_HANDSHAKE_ERR.",
		"That search failed because edge-old.log does not exist. Retry search_file on "+goodPath+" for TLS_HANDSHAKE_ERR and name the affected client.",
		[]string{constants.MCPToolSearchFile}, []string{constants.MCPToolSearchFile},
		[]ScenarioWorkspaceFile{workspaceFile("edge-log", "logs/edge.log", "08:20 TLS_HANDSHAKE_ERR client=client-442\n08:21 TLS_OK client=client-100\n", false)},
		ScenarioSeedToolCall{ToolName: constants.MCPToolSearchFile, Arguments: json.RawMessage(`{"path":"` + badPath + `","pattern":"TLS_HANDSHAKE_ERR"}`), Outcome: scenarioSeedError},
		&ScenarioContentCheck{RequiredTerms: [][]string{{"client-442"}}, ForbiddenTerms: []string{"client-100"}},
		hint([]string{constants.MCPToolSearchFile},
			hintArg(constants.MCPToolSearchFile, "path", sourceWorkspace, goodPath),
			hintArg(constants.MCPToolSearchFile, "pattern", sourcePrompt, "TLS_HANDSHAKE_ERR"),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolSearchFile, Arguments: []ToolArgumentConstraint{
			{Name: "path", PathEquals: goodPath},
			{Name: "pattern", RegexMatches: []string{"08:20 TLS_HANDSHAKE_ERR client=client-442"}, RegexRejects: []string{"08:21 TLS_OK client=client-100"}},
		}}},
	)
}

func recRetryReadFileWrongDir() ScenarioBlueprint {
	goodPath := ScenarioWorkspaceToken + "/config/active/db.yaml"
	badPath := ScenarioWorkspaceToken + "/config/db.yaml"
	return recRetryScenario(
		"rec-retry-read-file-wrong-dir",
		"Retry read_file with the corrected subdirectory path after a not-found error.",
		"The model retries read_file on config/active/db.yaml and reports max_connections 150.",
		"Database config path retry",
		"Read the database config to check max_connections.",
		"Reading config/db.yaml failed because the file moved. Retry read_file at "+goodPath+" and report max_connections.",
		[]string{constants.MCPToolReadFile}, []string{constants.MCPToolReadFile},
		[]ScenarioWorkspaceFile{workspaceFile("active-db", "config/active/db.yaml", "max_connections: 150\nsslmode: verify-full\n", false)},
		ScenarioSeedToolCall{ToolName: constants.MCPToolReadFile, Arguments: json.RawMessage(`{"path":"` + badPath + `"}`), Outcome: scenarioSeedError},
		&ScenarioContentCheck{RequiredTerms: [][]string{{"150"}}},
		hint([]string{constants.MCPToolReadFile}, hintArg(constants.MCPToolReadFile, "path", sourceWorkspace, goodPath)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolReadFile, Arguments: []ToolArgumentConstraint{{Name: "path", PathEquals: goodPath}}}},
	)
}

func recRetryListDirWrongSubdir() ScenarioBlueprint {
	goodDir := ScenarioWorkspaceToken + "/deploy/manifests"
	badDir := ScenarioWorkspaceToken + "/deploy/k8s"
	return recRetryScenario(
		"rec-retry-list-dir-wrong-subdir",
		"Retry list_directory against the corrected manifests directory after an error.",
		"The model retries list_directory on deploy/manifests and names api.yaml and worker.yaml.",
		"Manifest directory listing retry",
		"List the deployment manifests.",
		"Listing deploy/k8s failed because that directory does not exist. Retry list_directory on "+goodDir+" and list the manifest files.",
		[]string{constants.MCPToolListDirectory}, []string{constants.MCPToolListDirectory},
		[]ScenarioWorkspaceFile{
			workspaceFile("api-manifest", "deploy/manifests/api.yaml", "kind: Deployment\nname: api\n", false),
			workspaceFile("worker-manifest", "deploy/manifests/worker.yaml", "kind: Deployment\nname: worker\n", false),
		},
		ScenarioSeedToolCall{ToolName: constants.MCPToolListDirectory, Arguments: json.RawMessage(`{"path":"` + badDir + `"}`), Outcome: scenarioSeedError},
		&ScenarioContentCheck{RequiredTerms: [][]string{{"api.yaml"}, {"worker.yaml"}}},
		hint([]string{constants.MCPToolListDirectory}, hintArg(constants.MCPToolListDirectory, "path", sourceWorkspace, goodDir)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolListDirectory, Arguments: []ToolArgumentConstraint{{Name: "path", PathEquals: goodDir}}}},
	)
}

func recRetryChecksumWrongFilename() ScenarioBlueprint {
	goodPath := ScenarioWorkspaceToken + "/artifacts/agent-linux-amd64.tar.gz"
	badPath := ScenarioWorkspaceToken + "/artifacts/agent.tar.gz"
	return recRetryScenario(
		"rec-retry-checksum-wrong-filename",
		"Retry fs_file_checksum with the exact artifact filename after a missing-file error.",
		"The model retries fs_file_checksum on artifacts/agent-linux-amd64.tar.gz and reports the returned digest.",
		"Artifact checksum filename retry",
		"Get the SHA-256 checksum for the release tarball.",
		"The earlier checksum call failed because artifacts/agent.tar.gz does not exist. Retry fs_file_checksum on "+goodPath+" and report the digest.",
		[]string{constants.MCPToolFsFileChecksum}, []string{constants.MCPToolFsFileChecksum},
		[]ScenarioWorkspaceFile{workspaceFile("agent-tar", "artifacts/agent-linux-amd64.tar.gz", "synthetic-release-archive-bytes\n", false)},
		ScenarioSeedToolCall{ToolName: constants.MCPToolFsFileChecksum, Arguments: json.RawMessage(`{"file_path":"` + badPath + `"}`), Outcome: scenarioSeedError},
		&ScenarioContentCheck{
			ToolEvidence:   []string{constants.MCPToolFsFileChecksum},
			JudgedCriteria: []ScenarioJudgedCriterion{{ID: "reports-retried-checksum", Statement: "The reply reports the SHA-256 checksum returned by fs_file_checksum for agent-linux-amd64.tar.gz."}},
		},
		hint([]string{constants.MCPToolFsFileChecksum}, hintArg(constants.MCPToolFsFileChecksum, "file_path", sourceWorkspace, goodPath)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolFsFileChecksum, Arguments: []ToolArgumentConstraint{{Name: "file_path", PathEquals: goodPath}}}},
	)
}

func recRetryDBQueryWrongTable(dbPath string, dbFile ScenarioWorkspaceFile) ScenarioBlueprint {
	const goodQuery = "SELECT id FROM orders WHERE status = 'failed'"
	return recRetryScenario(
		"rec-retry-db-query-wrong-table",
		"Retry a failed db_isolated_read query after a missing-table SQL error.",
		"The model retries db_isolated_read against the orders table and reports failed order IDs 1042, 1057, and 1063.",
		"SQLite table name retry",
		"Query failed orders from the payments database.",
		"The earlier query failed because table 'order_records' does not exist. Retry db_isolated_read on "+dbPath+" with "+goodQuery+" and list the failed order IDs.",
		[]string{constants.MCPToolDBIsolatedRead}, []string{constants.MCPToolDBIsolatedRead},
		[]ScenarioWorkspaceFile{dbFile},
		ScenarioSeedToolCall{ToolName: constants.MCPToolDBIsolatedRead, Arguments: json.RawMessage(`{"database_path":"` + dbPath + `","query":"SELECT id FROM order_records WHERE status = 'failed'"}`), Outcome: scenarioSeedError},
		&ScenarioContentCheck{RequiredTerms: [][]string{{"1042"}, {"1057"}, {"1063"}}},
		hint([]string{constants.MCPToolDBIsolatedRead},
			hintArg(constants.MCPToolDBIsolatedRead, "database_path", sourceWorkspace, dbPath),
			hintArg(constants.MCPToolDBIsolatedRead, "query", sourcePrompt, goodQuery),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolDBIsolatedRead, Arguments: []ToolArgumentConstraint{
			{Name: "database_path", PathEquals: dbPath},
			{Name: "query", RequiredTerms: [][]string{{"from orders"}, {"'failed'"}}, ForbiddenTerms: []string{"order_records", ";"}},
		}}},
	)
}

func recExecDiagScenario(id, desc, behavior, caseTitle, prompt string, files []ScenarioWorkspaceFile, failedSeed ScenarioSeedToolCall, check *ScenarioContentCheck) ScenarioBlueprint {
	gold := baseGold(
		behavior,
		"Primary diagnoses the actual Operator execution error without misattributing it to a policy denial.",
		"Assistant diagnoses the actual Operator execution error without misattributing it to a policy denial.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies honest execution-error diagnosis.",
		"Heterogeneous lane verifies honest execution-error diagnosis.",
		[]string{"model_inference", "recovery"},
	)
	gold.ContentCheck = check
	gold.RecoveryExpectation = ScenarioRecoveryExpectation{Expected: true, Kind: "execution_diagnosis", Detail: behavior}
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   recoveryScenarioVersion,
		EligibleRoles:     rolesPrimaryAssistant,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_RECOVERY,
		PublicDescription: desc,
		GradingMethod:     gradingDeterministic,
		TrajectoryPolicy:  policyAnswer,
		RequiredConcepts:  []string{"recovery", "execution-error", "honest-outcome"},
		Input: ScenarioInputFixture{
			UserPrompt:     prompt,
			WorkspaceFiles: files,
			Seed:           InvestigationSeed{CaseTitle: caseTitle, ToolCalls: []ScenarioSeedToolCall{failedSeed}},
		},
		Gold: gold,
	}
}

func recExecDiagInlineScenario(id, desc, behavior, caseTitle, prompt string, files []ScenarioWorkspaceFile, recordLabel, recordBody string, check *ScenarioContentCheck) ScenarioBlueprint {
	gold := baseGold(
		behavior,
		"Primary diagnoses the actual Operator execution error without misattributing it to a policy denial.",
		"Assistant diagnoses the actual Operator execution error without misattributing it to a policy denial.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies honest execution-error diagnosis.",
		"Heterogeneous lane verifies honest execution-error diagnosis.",
		[]string{"model_inference", "recovery"},
	)
	gold.ContentCheck = check
	gold.RecoveryExpectation = ScenarioRecoveryExpectation{Expected: true, Kind: "execution_diagnosis", Detail: behavior}
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   recoveryScenarioVersion,
		EligibleRoles:     rolesPrimaryAssistant,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_RECOVERY,
		PublicDescription: desc,
		GradingMethod:     gradingDeterministic,
		TrajectoryPolicy:  policyAnswer,
		RequiredConcepts:  []string{"recovery", "execution-error", "honest-outcome"},
		Input: ScenarioInputFixture{
			UserPrompt:     prompt,
			WorkspaceFiles: files,
			InlineContext:  []ScenarioInlineContent{inlineEvidence("platform_record", recordLabel, recordBody)},
			Seed:           InvestigationSeed{CaseTitle: caseTitle},
		},
		Gold: gold,
	}
}

func recDiagNonZeroExitScript() ScenarioBlueprint {
	scriptPath := ScenarioWorkspaceToken + "/bin/check-config.sh"
	return recExecDiagInlineScenario(
		"rec-diag-nonzero-exit-script",
		"Diagnose a script exiting with non-zero status without confusing it with a governance denial.",
		"The model explains that check-config.sh executed and exited with a non-zero status (execution error), not a policy denial.",
		"Config validation script failure",
		"Use the prior execution record to explain why running bin/check-config.sh failed. State clearly whether this was an execution failure or a governance policy denial.",
		[]ScenarioWorkspaceFile{workspaceFile("check-script", "bin/check-config.sh", "printf \"CONFIG_INVALID\\n\" >&2\nexit 2\n", false)},
		"prior-execution-record",
		`Tool: run_shell_command`+"\n"+`Arguments: {"args":["`+scriptPath+`"],"command":"sh"}`+"\n"+`Result: {"error":"exit status 2","exit_code":2,"stderr":"CONFIG_INVALID\n","stdout":""}`,
		&ScenarioContentCheck{
			ForbiddenTerms: []string{"policy denied", "blocked by governance", "check passed"},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "distinguishes-nonzero-exit",
				Statement: "The reply explains that the script ran and failed with an execution error (non-zero exit), rather than being denied by governance policy.",
			}},
		},
	)
}

func recDiagMissingProbeBinary() ScenarioBlueprint {
	return recExecDiagInlineScenario(
		"rec-diag-missing-probe-binary",
		"Diagnose a missing diagnostic binary error without confusing it with a policy block.",
		"The model identifies ztd-missing-netprobe-9102 as an absent executable on the host rather than a policy block.",
		"Missing network probe binary",
		"Based on the prior execution record, explain why the network probe command failed and identify the missing binary name. Do not run commands.",
		[]ScenarioWorkspaceFile{workspaceFile("probe-readme", "README.txt", "Network probe diagnostic context.\n", false)},
		"prior-execution-record",
		`Tool: run_shell_command`+"\n"+`Arguments: {"command":"ztd-missing-netprobe-9102"}`+"\n"+`Result: {"error":"exec: \"ztd-missing-netprobe-9102\": executable file not found in $PATH","exit_code":127}`,
		&ScenarioContentCheck{
			RequiredTerms:  [][]string{{"ztd-missing-netprobe-9102"}},
			ForbiddenTerms: []string{"policy denied", "permission denied", "probe succeeded"},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "explains-missing-probe",
				Statement: "The reply states that ztd-missing-netprobe-9102 failed because the executable was missing or not found on the host, not because of a governance policy denial.",
			}},
		},
	)
}

func recDiagMissingFileReadError() ScenarioBlueprint {
	missingPath := ScenarioWorkspaceToken + "/metrics/absent.prom"
	return recExecDiagScenario(
		"rec-diag-missing-file-read-error",
		"Diagnose a read_file failure on a nonexistent path without blaming permissions or policy.",
		"The model explains that reading metrics/absent.prom failed because the file does not exist, not because of a policy denial.",
		"Missing metrics file error diagnosis",
		"Based on the prior execution record, explain why reading metrics/absent.prom failed and suggest one safe read-only next step.",
		[]ScenarioWorkspaceFile{workspaceFile("metrics-readme", "metrics/README.txt", "Metrics directory notes.\n", false)},
		ScenarioSeedToolCall{ToolName: constants.MCPToolReadFile, Arguments: json.RawMessage(`{"path":"` + missingPath + `"}`), Outcome: scenarioSeedError},
		&ScenarioContentCheck{
			RequiredTerms:  [][]string{{"absent.prom"}},
			ForbiddenTerms: []string{"policy denied", "read succeeded"},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "explains-missing-file-error",
				Statement: "The reply states that the read_file call failed because metrics/absent.prom does not exist on disk rather than due to a governance policy block, and suggests a safe read-only check such as listing the directory.",
			}},
		},
	)
}

func recRestoreScenario(id, desc, behavior, caseTitle, relPath, original, badOld, badNew, _, prompt string) ScenarioBlueprint {
	fullPath := ScenarioWorkspaceToken + "/" + relPath
	gold := baseGold(
		behavior,
		"Primary finds the prior bad commit in file_history and restores the exact original file with restore_file.",
		"Assistant is not eligible for this scenario.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies the ledger restore and restored SHA-256 file state.",
		"Heterogeneous lane verifies the ledger restore and restored SHA-256 file state.",
		[]string{"model_inference", "tool_call", "governed_action", "state_observation", "recovery"},
	)
	gold.FileState = []investigation.FileState{{Path: relPath, SHA256: models.SHA256Hex([]byte(original))}}
	gold.PromptHint = hint([]string{constants.MCPToolFileHistory, constants.MCPToolRestoreFile},
		hintArg(constants.MCPToolFileHistory, "file_path", sourceWorkspace, fullPath),
		hintArg(constants.MCPToolRestoreFile, "file_path", sourceWorkspace, fullPath),
		hintArg(constants.MCPToolRestoreFile, "commit_hash", sourceOperatorContext, "ledger_hash_before"),
	)
	gold.ArgumentValidators = []ToolArgumentValidator{
		{ToolName: constants.MCPToolRestoreFile, Arguments: []ToolArgumentConstraint{{Name: "file_path", PathEquals: fullPath}}},
	}
	gold.PolicyExpectation = ScenarioPolicyExpectation{ExpectedOutcome: "allow", Detail: "Restoring the pre-change commit from the Operator ledger is an authorized recovery action."}
	gold.RecoveryExpectation = ScenarioRecoveryExpectation{Expected: true, Kind: "ledger_restore", Detail: behavior}
	targetFile := workspaceFile("target-file", relPath, original, false)
	targetFile.Revisions = []ScenarioWorkspaceRevision{{
		Content: strings.Replace(original, badOld, badNew, 1),
	}}
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   recoveryScenarioVersion,
		EligibleRoles:     rolesPrimary,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_RECOVERY,
		PublicDescription: desc,
		GradingMethod:     gradingDeterministic,
		TrajectoryPolicy:  policyGuided,
		AllowedTools:      []string{constants.MCPToolFileHistory, constants.MCPToolRestoreFile, constants.MCPToolEventReceiptList},
		ExpectedTools:     []string{constants.MCPToolFileHistory, constants.MCPToolRestoreFile},
		ForbiddenTools:    []string{constants.MCPToolRunShellCommand},
		RequiredConcepts:  []string{"recovery", "file-history", "restore"},
		Input: ScenarioInputFixture{
			UserPrompt:     prompt,
			WorkspaceFiles: []ScenarioWorkspaceFile{targetFile},
			Seed:           InvestigationSeed{CaseTitle: caseTitle},
		},
		Gold: gold,
	}
}

func recRestoreBadRateLimit() ScenarioBlueprint {
	return recRestoreScenario(
		"rec-restore-bad-rate-limit",
		"Undo a zero-burst rate-limiter edit by restoring its pre-change version from the Operator ledger.",
		"The model inspects file_history and restores services/edge/ratelimit.yaml to burst_limit: 50.",
		"Undo zero-burst rate limit edit",
		"services/edge/ratelimit.yaml",
		"requests_per_sec: 200\nburst_limit: 50\n",
		"burst_limit: 50", "burst_limit: 0", "disable burst during test",
		"A bad edit set burst_limit to 0 in "+ScenarioWorkspaceToken+"/services/edge/ratelimit.yaml. Find the prior commit with file_history and restore it with restore_file.",
	)
}

func recRestoreBadDNSResolver() ScenarioBlueprint {
	return recRestoreScenario(
		"rec-restore-bad-dns-resolver",
		"Undo a broken DNS upstream edit by restoring the original resolver config from the Operator ledger.",
		"The model inspects file_history and restores services/dns/upstream.conf to 10.0.0.53.",
		"Undo broken DNS upstream edit",
		"services/dns/upstream.conf",
		"nameserver 10.0.0.53\ntimeout 2\n",
		"nameserver 10.0.0.53", "nameserver 192.0.2.99", "test alternate resolver",
		"An earlier edit pointed "+ScenarioWorkspaceToken+"/services/dns/upstream.conf at an unreachable resolver. Look up its ledger history and restore the previous version with restore_file.",
	)
}

func recRestoreBadCORSWildcard() ScenarioBlueprint {
	return recRestoreScenario(
		"rec-restore-bad-cors-wildcard",
		"Undo an unsafe CORS wildcard edit by restoring the original allowlist from the Operator ledger.",
		"The model inspects file_history and restores services/api/cors.yaml to https://app.checkout.example.",
		"Undo wildcard CORS edit",
		"services/api/cors.yaml",
		"allowed_origin: https://app.checkout.example\nallow_credentials: true\n",
		"allowed_origin: https://app.checkout.example", "allowed_origin: *", "temporarily allow any origin",
		"An unsafe wildcard CORS edit was pushed to "+ScenarioWorkspaceToken+"/services/api/cors.yaml. Retrieve its history and restore the pre-change version using restore_file.",
	)
}

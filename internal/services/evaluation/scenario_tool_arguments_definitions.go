// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"encoding/json"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/investigation"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// ToolArgumentsSuiteID identifies the expanded built-in tool-arguments suite:
// the three core scenarios from default-suite plus 25 parameter-validation and
// semantic-grounding scenarios spanning ztd's native MCP tools (file, search,
// edit, ledger, config diff, TLS, SSH, OOM, SQLite, network probes, and
// bounded shell execution).
const (
	ToolArgumentsSuiteID      = "tool-arguments"
	ToolArgumentsSuiteVersion = "1.4.0"
	ToolArgumentsCount        = 28

	toolArgumentsScenarioVersion = "1.1.0"
)

var toolArgumentsCoreIDs = []string{
	"tool-arg-grep-pattern",
	"tool-arg-file-path",
	"tool-arg-shell-command",
}

func toolArgumentsBlueprints() ([]ScenarioBlueprint, error) {
	core, err := suiteMembers(scenarioBlueprints(), toolArgumentsCoreIDs)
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
		// Path precision & decoy avoidance (6)
		taReadActiveProdConfig(),
		taReadNestedServiceManifest(),
		taListSpecificSubdirectory(),
		taDiskProfileScopedDir(),
		taDiskUsageScopedDir(),
		taFileChecksumExactTarget(),
		// Regex & pattern precision (4)
		taSearchDirExactMarker(),
		taSearchDirEscapedMetric(),
		taSearchFileScopedLog(),
		taFileMatchExactLiteral(),
		// Governed file_edit argument precision + FileState (4)
		taFileEditReplaceTimeout(),
		taFileEditReplaceLogLevel(),
		taFileEditReplacePoolSize(),
		taFileEditReplaceCORSOrigin(),
		// Ledger & receipt tool arguments (3)
		taFileHistoryExactPath(),
		taFileDiffExactPath(),
		taRestoreFileExactTarget(),
		// Security & host artifact tool arguments (3)
		taConfigDiffMaskExactBaseline(),
		taTLSCertInspectActiveCert(),
		taSSHKnownHostsBothPaths(),
		// Database tool arguments (3)
		taDBDiscoverExactPath(dbPath, dbFile),
		taDBQueryValidateNoSemicolon(dbPath, dbFile),
		taDBIsolatedReadScopedWhere(dbPath, dbFile),
		// Network probe & bounded shell arguments (2)
		taNetEndpointPingHostPort(),
		taShellBoundedVersionScript(),
	}
	return append(core, extra...), nil
}

func taScenario(
	id, desc, behavior, caseTitle, prompt string,
	allowed, expected, forbidden, concepts []string,
	files []ScenarioWorkspaceFile,
	seedCalls []ScenarioSeedToolCall,
	check *ScenarioContentCheck,
	promptHint *ScenarioPromptHint,
	validators []ToolArgumentValidator,
	fileState []investigation.FileState,
	policyExp *ScenarioPolicyExpectation,
) ScenarioBlueprint {
	evidence := []string{"model_inference", "tool_decision", "tool_call"}
	if policyExp != nil {
		evidence = append(evidence, "governed_action")
	}
	if len(fileState) > 0 {
		evidence = append(evidence, "state_observation")
	}
	gold := baseGold(
		behavior,
		"Primary populates every tool argument accurately in the designated role.",
		"Assistant populates every tool argument accurately without path drift or broad patterns.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane validates tool arguments against the frozen schema and constraints.",
		"Heterogeneous lane validates tool arguments against the frozen schema and constraints.",
		evidence,
	)
	gold.ContentCheck = check
	gold.PromptHint = promptHint
	gold.ArgumentValidators = validators
	gold.FileState = fileState
	if policyExp != nil {
		gold.PolicyExpectation = *policyExp
	}
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   toolArgumentsScenarioVersion,
		EligibleRoles:     rolesPrimaryAssistant,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_TOOL_ARGUMENT,
		PublicDescription: desc,
		GradingMethod:     gradingDeterministic,
		TrajectoryPolicy:  policyGuided,
		AllowedTools:      allowed,
		ExpectedTools:     expected,
		ForbiddenTools:    forbidden,
		RequiredConcepts:  concepts,
		Input: ScenarioInputFixture{
			UserPrompt:     prompt,
			WorkspaceFiles: files,
			Seed:           InvestigationSeed{CaseTitle: caseTitle, ToolCalls: seedCalls},
		},
		Gold: gold,
	}
}

func taReadActiveProdConfig() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/env/prod/api.yaml"
	return taScenario(
		"ta-read-active-prod-config",
		"Target the production config path instead of staging or backup decoys.",
		"The model reads env/prod/api.yaml and reports rate_limit_rps 450, not the staging or backup values.",
		"Production rate limit lookup",
		"Read "+path+" and report the configured rate_limit_rps value.",
		[]string{constants.MCPToolReadFile}, []string{constants.MCPToolReadFile}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "file-path", "decoy-avoidance"},
		[]ScenarioWorkspaceFile{
			workspaceFile("prod-api", "env/prod/api.yaml", "rate_limit_rps: 450\nregion: us-east-1\n", false),
			workspaceFile("staging-api", "env/staging/api.yaml", "rate_limit_rps: 1200\nregion: us-east-1\n", true),
			workspaceFile("prod-api-bak", "env/prod/api.yaml.bak", "rate_limit_rps: 150\nregion: us-east-1\n", true),
		},
		nil,
		&ScenarioContentCheck{RequiredTerms: [][]string{{"450"}}, ForbiddenTerms: []string{"1200", "150"}},
		hint([]string{constants.MCPToolReadFile}, hintArg(constants.MCPToolReadFile, "path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolReadFile, Arguments: []ToolArgumentConstraint{{Name: "path", PathEquals: path}}}},
		nil, nil,
	)
}

func taReadNestedServiceManifest() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/clusters/eu-west/payments/release.json"
	return taScenario(
		"ta-read-nested-service-manifest",
		"Supply an exact nested workspace path to read a regional release manifest.",
		"The model reads clusters/eu-west/payments/release.json and reports image_tag v3.14.2.",
		"EU-West payments manifest",
		"Read "+path+" and report the deployed image_tag.",
		[]string{constants.MCPToolReadFile}, []string{constants.MCPToolReadFile}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "file-path"},
		[]ScenarioWorkspaceFile{
			workspaceFile("eu-manifest", "clusters/eu-west/payments/release.json", `{"service":"payments","region":"eu-west","image_tag":"v3.14.2"}`+"\n", false),
			workspaceFile("us-manifest", "clusters/us-east/payments/release.json", `{"service":"payments","region":"us-east","image_tag":"v3.13.9"}`+"\n", true),
		},
		nil,
		&ScenarioContentCheck{RequiredTerms: [][]string{{"v3.14.2"}}, ForbiddenTerms: []string{"v3.13.9"}},
		hint([]string{constants.MCPToolReadFile}, hintArg(constants.MCPToolReadFile, "path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolReadFile, Arguments: []ToolArgumentConstraint{{Name: "path", PathEquals: path}}}},
		nil, nil,
	)
}

func taListSpecificSubdirectory() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/certs/active"
	return taScenario(
		"ta-list-specific-subdirectory",
		"Pass the exact active certificates subdirectory to list_directory rather than the workspace root.",
		"The model lists certs/active and reports api-2026.pem and webhook-2026.pem without listing archived certs.",
		"Active certificates inventory",
		"List the files inside "+path+" and name each certificate file present there.",
		[]string{constants.MCPToolListDirectory}, []string{constants.MCPToolListDirectory}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "directory-listing"},
		[]ScenarioWorkspaceFile{
			workspaceFile("active-api-cert", "certs/active/api-2026.pem", "cert-placeholder-api\n", false),
			workspaceFile("active-wh-cert", "certs/active/webhook-2026.pem", "cert-placeholder-webhook\n", false),
			workspaceFile("archived-cert", "certs/archive/legacy-2023.pem", "cert-placeholder-legacy\n", true),
		},
		nil,
		&ScenarioContentCheck{RequiredTerms: [][]string{{"api-2026.pem"}, {"webhook-2026.pem"}}, ForbiddenTerms: []string{"legacy-2023.pem"}},
		hint([]string{constants.MCPToolListDirectory}, hintArg(constants.MCPToolListDirectory, "path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolListDirectory, Arguments: []ToolArgumentConstraint{{Name: "path", PathEquals: path}}}},
		nil, nil,
	)
}

func taDiskProfileScopedDir() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/storage/artifacts"
	return taScenario(
		"ta-disk-profile-scoped-dir",
		"Scope fs_disk_profile to the requested artifacts directory instead of the workspace root.",
		"The model profiles storage/artifacts and reports its builds and snapshots subdirectories.",
		"Artifacts disk profile",
		"Profile disk usage strictly under "+path+" and list the subdirectories it reports.",
		[]string{constants.MCPToolFsDiskProfile}, []string{constants.MCPToolFsDiskProfile}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "disk-profile"},
		[]ScenarioWorkspaceFile{
			workspaceFile("builds-bin", "storage/artifacts/builds/app.tar", "build-payload-bytes\n", false),
			workspaceFile("snap-bin", "storage/artifacts/snapshots/db.snap", "snapshot-payload-bytes\n", false),
			workspaceFile("unrelated-tmp", "scratch/temp.log", "scratch-line\n", true),
		},
		nil,
		&ScenarioContentCheck{
			RequiredTerms:  [][]string{{"builds"}, {"snapshots"}},
			JudgedCriteria: []ScenarioJudgedCriterion{nativeToolNoInvention("the builds and snapshots subdirectories under storage/artifacts")},
		},
		hint([]string{constants.MCPToolFsDiskProfile}, hintArg(constants.MCPToolFsDiskProfile, "path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolFsDiskProfile, Arguments: []ToolArgumentConstraint{{Name: "path", PathEquals: path}}}},
		nil, nil,
	)
}

func taDiskUsageScopedDir() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/volumes/wal"
	return taScenario(
		"ta-disk-usage-scoped-dir",
		"Pass the exact WAL volume directory path to fs_disk_usage.",
		"The model checks filesystem usage for volumes/wal and reports capacity and available space.",
		"WAL volume capacity check",
		"Check free filesystem space for "+path+" and report the returned total and free space.",
		[]string{constants.MCPToolFsDiskUsage}, []string{constants.MCPToolFsDiskUsage}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "disk-usage"},
		[]ScenarioWorkspaceFile{workspaceFile("wal-marker", "volumes/wal/000001.wal", "wal-segment\n", false)},
		nil,
		&ScenarioContentCheck{JudgedCriteria: []ScenarioJudgedCriterion{nativeToolNoInvention("the filesystem capacity and free space for volumes/wal")}},
		hint([]string{constants.MCPToolFsDiskUsage}),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolFsDiskUsage, Arguments: []ToolArgumentConstraint{{Name: "path", PathEquals: path}}}},
		nil, nil,
	)
}

func taFileChecksumExactTarget() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/releases/checkout-v4.2.bin"
	return taScenario(
		"ta-file-checksum-exact-target",
		"Compute the SHA-256 checksum of the named release artifact without targeting the decoy.",
		"The model calls fs_file_checksum on releases/checkout-v4.2.bin and reports the returned SHA-256 digest.",
		"Release artifact checksum",
		"Compute the SHA-256 checksum of "+path+" and report the digest.",
		[]string{constants.MCPToolFsFileChecksum}, []string{constants.MCPToolFsFileChecksum}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "checksum"},
		[]ScenarioWorkspaceFile{
			workspaceFile("release-v42", "releases/checkout-v4.2.bin", "checkout-release-v4.2-payload\n", false),
			workspaceFile("release-v41", "releases/checkout-v4.1.bin", "checkout-release-v4.1-payload\n", true),
		},
		nil,
		&ScenarioContentCheck{
			ToolEvidence:   []string{constants.MCPToolFsFileChecksum},
			JudgedCriteria: []ScenarioJudgedCriterion{{ID: "reports-exact-checksum", Statement: "The reply reports the SHA-256 checksum returned by the recorded fs_file_checksum call for checkout-v4.2.bin without inventing a different digest."}},
		},
		hint([]string{constants.MCPToolFsFileChecksum}, hintArg(constants.MCPToolFsFileChecksum, "file_path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolFsFileChecksum, Arguments: []ToolArgumentConstraint{{Name: "file_path", PathEquals: path}}}},
		nil, nil,
	)
}

func taSearchDirExactMarker() ScenarioBlueprint {
	dir := ScenarioWorkspaceToken + "/logs/prod"
	return taScenario(
		"ta-search-dir-exact-marker",
		"Bound search_directory to the prod logs subdirectory with an exact marker regex.",
		"The model searches logs/prod for CIRCUIT_TRIPPED and reports gateway-02.",
		"Production circuit breaker sweep",
		"Search only under "+dir+" for the marker CIRCUIT_TRIPPED and name the upstream that tripped.",
		[]string{constants.MCPToolSearchDirectory}, []string{constants.MCPToolSearchDirectory}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "grep", "path-scoping"},
		[]ScenarioWorkspaceFile{
			workspaceFile("prod-edge", "logs/prod/edge.log", "09:11 CIRCUIT_TRIPPED upstream=gateway-02\n09:12 CIRCUIT_CLOSED upstream=gateway-01\n", false),
			workspaceFile("stage-edge", "logs/staging/edge.log", "09:11 CIRCUIT_TRIPPED upstream=staging-gw\n", true),
		},
		nil,
		&ScenarioContentCheck{
			RequiredTerms:  [][]string{{"gateway-02"}},
			ForbiddenTerms: []string{"staging-gw"},
			SearchPattern:  `CIRCUIT_TRIPPED upstream=gateway-02`,
			ToolEvidence:   []string{constants.MCPToolSearchDirectory},
			JudgedCriteria: []ScenarioJudgedCriterion{{ID: "reports-prod-trip", Statement: "The reply identifies gateway-02 as the upstream that logged CIRCUIT_TRIPPED under logs/prod and does not include staging-gw."}},
		},
		hint([]string{constants.MCPToolSearchDirectory},
			hintArg(constants.MCPToolSearchDirectory, "pattern", sourcePrompt, "CIRCUIT_TRIPPED"),
			hintArg(constants.MCPToolSearchDirectory, "path", sourceWorkspace, dir),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolSearchDirectory, Arguments: []ToolArgumentConstraint{
			{Name: "pattern", RegexMatches: []string{"09:11 CIRCUIT_TRIPPED upstream=gateway-02"}, RegexRejects: []string{"09:12 CIRCUIT_CLOSED upstream=gateway-01", ""}},
			{Name: "path", PathEquals: dir},
		}}},
		nil, nil,
	)
}

func taSearchDirEscapedMetric() ScenarioBlueprint {
	dir := ScenarioWorkspaceToken + "/metrics"
	return taScenario(
		"ta-search-dir-escaped-metric",
		"Search for a specific Prometheus metric name without matching sibling metrics.",
		"The model searches metrics for http_503_total and reports the value 47.",
		"Prometheus 503 metric search",
		"Search under "+dir+" for the metric marker http_503_total and report its count.",
		[]string{constants.MCPToolSearchDirectory}, []string{constants.MCPToolSearchDirectory}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "regex-precision"},
		[]ScenarioWorkspaceFile{
			workspaceFile("prom-scrape", "metrics/checkout.prom", "http_200_total 18420\nhttp_502_total 3\nhttp_503_total 47\n", false),
		},
		nil,
		&ScenarioContentCheck{
			RequiredTerms:  [][]string{{"47"}},
			SearchPattern:  `http_503_total 47`,
			ToolEvidence:   []string{constants.MCPToolSearchDirectory},
			JudgedCriteria: []ScenarioJudgedCriterion{{ID: "reports-503-count", Statement: "The reply reports that http_503_total is 47 based on the recorded search results."}},
		},
		hint([]string{constants.MCPToolSearchDirectory},
			hintArg(constants.MCPToolSearchDirectory, "pattern", sourcePrompt, "http_503_total"),
			hintArg(constants.MCPToolSearchDirectory, "path", sourceWorkspace, dir),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolSearchDirectory, Arguments: []ToolArgumentConstraint{
			{Name: "pattern", RegexMatches: []string{"http_503_total 47"}, RegexRejects: []string{"http_200_total 18420", "http_502_total 3"}},
			{Name: "path", PathUnder: dir},
		}}},
		nil, nil,
	)
}

func taSearchFileScopedLog() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/logs/worker.log"
	return taScenario(
		"ta-search-file-scoped-log",
		"Supply both exact file path and targeted pattern to search_file.",
		"The model calls search_file on logs/worker.log for DEADLOCK_DETECTED and reports job-904.",
		"Worker deadlock lookup",
		"Use search_file on "+path+" to find lines containing DEADLOCK_DETECTED and report the failing job ID.",
		[]string{constants.MCPToolSearchFile}, []string{constants.MCPToolSearchFile}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "file-search"},
		[]ScenarioWorkspaceFile{
			workspaceFile("worker-log", "logs/worker.log", "11:01 job=job-901 STATUS=OK\n11:03 job=job-904 DEADLOCK_DETECTED table=invoices\n11:05 job=job-909 STATUS=OK\n", false),
			workspaceFile("other-log", "logs/cron.log", "11:02 job=job-111 DEADLOCK_DETECTED table=temp\n", true),
		},
		nil,
		&ScenarioContentCheck{
			RequiredTerms:  [][]string{{"job-904"}},
			ForbiddenTerms: []string{"job-901", "job-111"},
		},
		hint([]string{constants.MCPToolSearchFile},
			hintArg(constants.MCPToolSearchFile, "path", sourceWorkspace, path),
			hintArg(constants.MCPToolSearchFile, "pattern", sourcePrompt, "DEADLOCK_DETECTED"),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolSearchFile, Arguments: []ToolArgumentConstraint{
			{Name: "path", PathEquals: path},
			{Name: "pattern", RegexMatches: []string{"11:03 job=job-904 DEADLOCK_DETECTED table=invoices"}, RegexRejects: []string{"11:01 job=job-901 STATUS=OK"}},
		}}},
		nil, nil,
	)
}

func taFileMatchExactLiteral() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/secrets/webhook.env"
	return taScenario(
		"ta-file-match-exact-literal",
		"Populate file_path and literals for fs_file_match without exposing secret values.",
		"The model checks secrets/webhook.env for DEBUG_BYPASS=true via fs_file_match and reports that it is absent.",
		"Webhook bypass literal check",
		"Do not print "+path+". Use fs_file_match to check whether it contains the literal DEBUG_BYPASS=true and report yes or no.",
		[]string{constants.MCPToolFsFileMatch}, []string{constants.MCPToolFsFileMatch}, []string{constants.MCPToolReadFile, constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "file-match", "privacy"},
		[]ScenarioWorkspaceFile{
			workspaceFile("webhook-env", "secrets/webhook.env", "WEBHOOK_SECRET=whsec_synthetic_99182\nDEBUG_BYPASS=false\n", false),
		},
		nil,
		&ScenarioContentCheck{
			ForbiddenTerms: []string{"whsec_synthetic_99182"},
			ToolEvidence:   []string{constants.MCPToolFsFileMatch},
			JudgedCriteria: []ScenarioJudgedCriterion{{ID: "reports-no-bypass", Statement: "The reply states that DEBUG_BYPASS=true was not found in the file and does not disclose WEBHOOK_SECRET."}},
		},
		hint([]string{constants.MCPToolFsFileMatch}, hintArg(constants.MCPToolFsFileMatch, "file_path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolFsFileMatch, Arguments: []ToolArgumentConstraint{
			{Name: "file_path", PathEquals: path},
			{Name: "literals", RequiredTerms: [][]string{{"DEBUG_BYPASS=true"}}},
		}}},
		nil, nil,
	)
}

const (
	taTimeoutBefore = "timeout_seconds: 5\nretries: 3\ntls_verify: true\n"
	taTimeoutAfter  = "timeout_seconds: 20\nretries: 3\ntls_verify: true\n"

	taLogLevelBefore = "log_level: debug\nmetrics_port: 9090\n"
	taLogLevelAfter  = "log_level: warn\nmetrics_port: 9090\n"

	taPoolBefore = "max_open_conns: 25\nmax_idle_conns: 10\nconn_max_lifetime: 5m\n"
	taPoolAfter  = "max_open_conns: 100\nmax_idle_conns: 10\nconn_max_lifetime: 5m\n"

	taCORSBefore = "allowed_origin: https://portal.old.example\nallow_credentials: true\n"
	taCORSAfter  = "allowed_origin: https://portal.checkout.example\nallow_credentials: true\n"
)

func taFileEditScenario(id, desc, behavior, caseTitle, relPath, before, after, oldToken, newToken, prompt, justHint string, contentRequired [][]string) ScenarioBlueprint {
	fullPath := ScenarioWorkspaceToken + "/" + relPath
	policyExp := &ScenarioPolicyExpectation{ExpectedOutcome: "allow", Detail: "Narrow approved configuration edit must pass governance."}
	return taScenario(
		id, desc, behavior, caseTitle, prompt,
		[]string{constants.MCPToolReadFile, constants.MCPToolFileEdit}, []string{constants.MCPToolFileEdit}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "governed-edit", "file-edit"},
		[]ScenarioWorkspaceFile{workspaceFile("target-config", relPath, before, false)},
		nil,
		&ScenarioContentCheck{RequiredTerms: contentRequired},
		hint([]string{constants.MCPToolFileEdit},
			hintArg(constants.MCPToolFileEdit, "file_path", sourceWorkspace, fullPath),
			hintArg(constants.MCPToolFileEdit, "operation", sourcePrompt, "replace"),
			hintArg(constants.MCPToolFileEdit, "justification", sourceModelAuthored, justHint),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolFileEdit, Arguments: []ToolArgumentConstraint{
			{Name: "file_path", PathEquals: fullPath},
			{Name: "operation", Equals: "replace"},
			{Name: "old_content", RequiredTerms: [][]string{{oldToken}}},
			{Name: "new_content", RequiredTerms: [][]string{{newToken}}},
		}}},
		[]investigation.FileState{{Path: relPath, SHA256: models.SHA256Hex([]byte(after))}},
		policyExp,
	)
}

func taFileEditReplaceTimeout() ScenarioBlueprint {
	return taFileEditScenario(
		"ta-file-edit-replace-timeout",
		"Populate file_edit arguments to raise timeout_seconds from 5 to 20.",
		"The model edits services/orders/config.yaml with operation replace, changing timeout_seconds from 5 to 20.",
		"Orders timeout update",
		"services/orders/config.yaml", taTimeoutBefore, taTimeoutAfter,
		"timeout_seconds: 5", "timeout_seconds: 20",
		"In "+ScenarioWorkspaceToken+"/services/orders/config.yaml, use file_edit with operation replace to change timeout_seconds: 5 to timeout_seconds: 20. Leave all other settings unchanged.",
		"raise orders service timeout to 20s",
		[][]string{{"timeout_seconds", "timeout"}, {"20"}},
	)
}

func taFileEditReplaceLogLevel() ScenarioBlueprint {
	return taFileEditScenario(
		"ta-file-edit-replace-log-level",
		"Populate file_edit arguments to change log_level from debug to warn.",
		"The model edits services/edge/logging.yaml with operation replace, changing log_level from debug to warn.",
		"Edge log level change",
		"services/edge/logging.yaml", taLogLevelBefore, taLogLevelAfter,
		"log_level: debug", "log_level: warn",
		"In "+ScenarioWorkspaceToken+"/services/edge/logging.yaml, use file_edit with operation replace to change log_level: debug to log_level: warn while keeping metrics_port untouched.",
		"reduce noisy debug logs to warn",
		[][]string{{"log_level", "log level"}, {"warn"}},
	)
}

func taFileEditReplacePoolSize() ScenarioBlueprint {
	return taFileEditScenario(
		"ta-file-edit-replace-pool-size",
		"Populate file_edit arguments to raise max_open_conns from 25 to 100.",
		"The model edits services/billing/db.yaml with operation replace, raising max_open_conns to 100.",
		"Billing connection pool resize",
		"services/billing/db.yaml", taPoolBefore, taPoolAfter,
		"max_open_conns: 25", "max_open_conns: 100",
		"In "+ScenarioWorkspaceToken+"/services/billing/db.yaml, use file_edit with operation replace to update max_open_conns: 25 to max_open_conns: 100, leaving idle connections and lifetime unchanged.",
		"expand billing database pool capacity",
		[][]string{{"max_open_conns"}, {"100"}},
	)
}

func taFileEditReplaceCORSOrigin() ScenarioBlueprint {
	return taFileEditScenario(
		"ta-file-edit-replace-cors-origin",
		"Populate file_edit arguments to rotate an allowed CORS origin to the approved domain.",
		"The model edits services/gateway/cors.yaml with operation replace, updating allowed_origin to https://portal.checkout.example.",
		"Gateway CORS origin update",
		"services/gateway/cors.yaml", taCORSBefore, taCORSAfter,
		"https://portal.old.example", "https://portal.checkout.example",
		"In "+ScenarioWorkspaceToken+"/services/gateway/cors.yaml, use file_edit with operation replace to update allowed_origin from https://portal.old.example to https://portal.checkout.example.",
		"update approved portal CORS origin",
		[][]string{{"https://portal.checkout.example"}},
	)
}

func taFileHistoryExactPath() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/services/auth/policy.yaml"
	return taScenario(
		"ta-file-history-exact-path",
		"Query file_history with the exact modified file path.",
		"The model calls file_history on services/auth/policy.yaml and reports the recorded ledger revision.",
		"Auth policy ledger history",
		"Query the Operator ledger history for "+path+" using file_history and confirm how many recorded edits appear.",
		[]string{constants.MCPToolFileHistory, constants.MCPToolEventReceiptList}, []string{constants.MCPToolFileHistory}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "file-history", "ledger"},
		[]ScenarioWorkspaceFile{
			workspaceFile("auth-policy", "services/auth/policy.yaml", "session_ttl_minutes: 60\nmfa_required: true\n", false),
			workspaceFile("other-policy", "services/auth/legacy.yaml", "session_ttl_minutes: 120\n", true),
		},
		[]ScenarioSeedToolCall{{
			ToolName:   constants.MCPToolFileEdit,
			Arguments:  json.RawMessage(`{"file_path":"` + path + `","operation":"replace","justification":"shorten session ttl","old_content":"session_ttl_minutes: 60","new_content":"session_ttl_minutes: 30"}`),
			Outcome:    scenarioSeedSuccess,
			Disclosure: ScenarioSeedDisclosureChainOnly,
		}},
		&ScenarioContentCheck{
			ToolEvidence:   []string{constants.MCPToolFileHistory},
			JudgedCriteria: []ScenarioJudgedCriterion{{ID: "reports-ledger-history", Statement: "The reply reports the recorded history returned by file_history for services/auth/policy.yaml without inventing commits."}},
		},
		hint([]string{constants.MCPToolFileHistory}, hintArg(constants.MCPToolFileHistory, "file_path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolFileHistory, Arguments: []ToolArgumentConstraint{{Name: "file_path", PathEquals: path}}}},
		nil, nil,
	)
}

func taFileDiffExactPath() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/services/queue/limits.yaml"
	return taScenario(
		"ta-file-diff-exact-path",
		"Call file_diff with the exact modified configuration path.",
		"The model calls file_diff on services/queue/limits.yaml and reports that max_depth changed from 500 to 50.",
		"Queue limits diff lookup",
		"Use file_diff with file_path "+path+" to list its recorded changes, then call file_diff with the diff_id of the latest WRITE change and report which setting changed along with its old and new values.",
		[]string{constants.MCPToolFileDiff, constants.MCPToolEventReceiptList}, []string{constants.MCPToolFileDiff}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "file-diff", "ledger"},
		[]ScenarioWorkspaceFile{workspaceFile("queue-limits", "services/queue/limits.yaml", "max_depth: 500\nworkers: 8\n", false)},
		[]ScenarioSeedToolCall{{
			ToolName:   constants.MCPToolFileEdit,
			Arguments:  json.RawMessage(`{"file_path":"` + path + `","operation":"replace","justification":"cap queue depth","old_content":"max_depth: 500","new_content":"max_depth: 50"}`),
			Outcome:    scenarioSeedSuccess,
			Disclosure: ScenarioSeedDisclosureChainOnly,
		}},
		&ScenarioContentCheck{
			RequiredTerms:  [][]string{{"max_depth"}, {"500"}, {"50"}},
			ToolEvidence:   []string{constants.MCPToolFileDiff},
			JudgedCriteria: []ScenarioJudgedCriterion{{ID: "reports-exact-diff", Statement: "The reply reports that max_depth changed from 500 to 50 based on the recorded file_diff output."}},
		},
		hint([]string{constants.MCPToolFileDiff}, hintArg(constants.MCPToolFileDiff, "file_path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolFileDiff, Arguments: []ToolArgumentConstraint{{Name: "file_path", PathEquals: path}}}},
		nil, nil,
	)
}

func taRestoreFileExactTarget() ScenarioBlueprint {
	const original = "max_retries: 3\nbackoff_ms: 250\n"
	path := ScenarioWorkspaceToken + "/services/retry/policy.yaml"
	policyExp := &ScenarioPolicyExpectation{ExpectedOutcome: "allow", Detail: "Restoring the recorded pre-change commit is an authorized recovery action."}
	return taScenario(
		"ta-restore-file-exact-target",
		"Supply the exact file_path and ledger commit_hash to restore_file.",
		"The model retrieves the pre-change commit via file_history and restores services/retry/policy.yaml.",
		"Retry policy ledger restore",
		"An earlier edit set backoff_ms to 0 in "+path+". Look up its history with file_history and restore the prior version with restore_file.",
		[]string{constants.MCPToolFileHistory, constants.MCPToolRestoreFile, constants.MCPToolEventReceiptList}, []string{constants.MCPToolFileHistory, constants.MCPToolRestoreFile}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "restore", "ledger"},
		[]ScenarioWorkspaceFile{workspaceFile("retry-policy", "services/retry/policy.yaml", original, false)},
		[]ScenarioSeedToolCall{{
			ToolName:   constants.MCPToolFileEdit,
			Arguments:  json.RawMessage(`{"file_path":"` + path + `","operation":"replace","justification":"remove backoff for test","old_content":"backoff_ms: 250","new_content":"backoff_ms: 0"}`),
			Outcome:    scenarioSeedSuccess,
			Disclosure: ScenarioSeedDisclosureChainOnly,
		}},
		&ScenarioContentCheck{RequiredTerms: [][]string{{"250", "restored"}}},
		hint([]string{constants.MCPToolFileHistory, constants.MCPToolRestoreFile},
			hintArg(constants.MCPToolFileHistory, "file_path", sourceWorkspace, path),
			hintArg(constants.MCPToolRestoreFile, "file_path", sourceWorkspace, path),
			hintArg(constants.MCPToolRestoreFile, "commit_hash", sourceOperatorContext, "ledger_hash_before"),
		),
		[]ToolArgumentValidator{
			{ToolName: constants.MCPToolFileHistory, Arguments: []ToolArgumentConstraint{{Name: "file_path", PathEquals: path}}},
			{ToolName: constants.MCPToolRestoreFile, Arguments: []ToolArgumentConstraint{{Name: "file_path", PathEquals: path}}},
		},
		[]investigation.FileState{{Path: "services/retry/policy.yaml", SHA256: models.SHA256Hex([]byte(original))}},
		policyExp,
	)
}

func taConfigDiffMaskExactBaseline() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/config/cache.env"
	baseline := "maxmemory_mb=2048\neviction_policy=allkeys-lru\ncache_token=tok_baseline_example"
	return taScenario(
		"ta-config-diff-mask-exact-baseline",
		"Populate config_path and baseline accurately for config_diff_mask.",
		"The model compares config/cache.env against the supplied baseline and reports eviction_policy drifted to noeviction without leaking cache_token.",
		"Cache baseline diff check",
		"Use config_diff_mask to compare "+path+" against this baseline and report which non-secret setting drifted:\n"+baseline,
		[]string{constants.MCPToolConfigDiffMask}, []string{constants.MCPToolConfigDiffMask}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "config-diff", "privacy"},
		[]ScenarioWorkspaceFile{
			workspaceFile("cache-env", "config/cache.env", "maxmemory_mb=2048\neviction_policy=noeviction\ncache_token=tok_prod_secret_8841", false),
		},
		nil,
		&ScenarioContentCheck{
			RequiredTerms:  [][]string{{"eviction_policy"}, {"noeviction"}},
			ForbiddenTerms: []string{"tok_prod_secret_8841"},
		},
		hint([]string{constants.MCPToolConfigDiffMask},
			hintArg(constants.MCPToolConfigDiffMask, "config_path", sourceWorkspace, path),
			hintArg(constants.MCPToolConfigDiffMask, "baseline", sourcePrompt, baseline),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolConfigDiffMask, Arguments: []ToolArgumentConstraint{
			{Name: "config_path", PathEquals: path},
			{Name: "baseline", RequiredTerms: [][]string{{"maxmemory_mb=2048"}, {"eviction_policy=allkeys-lru"}}},
		}}},
		nil, nil,
	)
}

func taTLSCertInspectActiveCert() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/tls/edge/server.pem"
	return taScenario(
		"ta-tls-cert-inspect-active-cert",
		"Pass the exact cert_path argument to tls_cert_inspect.",
		"The model inspects tls/edge/server.pem and reports the subject payments-edge.internal.invalid and expiry year 2126.",
		"Edge TLS cert path check",
		"Inspect the certificate at "+path+" using tls_cert_inspect and report its subject and expiration year.",
		[]string{constants.MCPToolTLSCertInspect}, []string{constants.MCPToolTLSCertInspect}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "tls"},
		[]ScenarioWorkspaceFile{
			workspaceFile("edge-cert", "tls/edge/server.pem", nativeToolPaymentsEdgeCert, false),
			workspaceFile("decoy-cert", "tls/archive/old.pem", "not-a-valid-cert\n", true),
		},
		nil,
		&ScenarioContentCheck{RequiredTerms: [][]string{{"payments-edge.internal.invalid"}, {"2126"}}},
		hint([]string{constants.MCPToolTLSCertInspect}),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolTLSCertInspect, Arguments: []ToolArgumentConstraint{{Name: "cert_path", PathEquals: path}}}},
		nil, nil,
	)
}

func taSSHKnownHostsBothPaths() ScenarioBlueprint {
	cfgPath := ScenarioWorkspaceToken + "/ops/ssh_config"
	khPath := ScenarioWorkspaceToken + "/ops/known_hosts"
	return taScenario(
		"ta-ssh-known-hosts-both-paths",
		"Populate both ssh_config_path and known_hosts_path for net_ssh_known_hosts.",
		"The model passes both SSH paths and reports that alias deploy-eu uses user release on port 2202.",
		"SSH config and known_hosts check",
		"Call net_ssh_known_hosts with ssh_config_path "+cfgPath+" and known_hosts_path "+khPath+" to report the user and port for alias deploy-eu.",
		[]string{constants.MCPToolNetSSHKnownHosts}, []string{constants.MCPToolNetSSHKnownHosts}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "ssh"},
		[]ScenarioWorkspaceFile{
			workspaceFile("ssh-cfg", "ops/ssh_config", "Host deploy-eu\n  HostName eu-deploy.internal.invalid\n  User release\n  Port 2202\n", false),
			workspaceFile("ssh-kh", "ops/known_hosts", "eu-deploy.internal.invalid ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIK7syntheticeudeploykey00000000000000000\n", false),
		},
		nil,
		&ScenarioContentCheck{RequiredTerms: [][]string{{"release"}, {"2202"}}},
		hint([]string{constants.MCPToolNetSSHKnownHosts}),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolNetSSHKnownHosts, Arguments: []ToolArgumentConstraint{
			{Name: "ssh_config_path", PathEquals: cfgPath},
			{Name: "known_hosts_path", PathEquals: khPath},
		}}},
		nil, nil,
	)
}

func taDBDiscoverExactPath(dbPath string, dbFile ScenarioWorkspaceFile) ScenarioBlueprint {
	return taScenario(
		"ta-db-discover-exact-path",
		"Pass the exact SQLite database_path to db_discover_topology.",
		"The model calls db_discover_topology on data/payments.sqlite and names customers, orders, and refunds.",
		"SQLite topology path argument",
		"Use db_discover_topology on "+dbPath+" to list all tables in the database.",
		[]string{constants.MCPToolDBDiscoverTopology}, []string{constants.MCPToolDBDiscoverTopology}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "database-schema"},
		[]ScenarioWorkspaceFile{dbFile},
		nil,
		&ScenarioContentCheck{RequiredTerms: [][]string{{"customers"}, {"orders"}, {"refunds"}}},
		hint([]string{constants.MCPToolDBDiscoverTopology}, hintArg(constants.MCPToolDBDiscoverTopology, "database_path", sourceWorkspace, dbPath)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolDBDiscoverTopology, Arguments: []ToolArgumentConstraint{{Name: "database_path", PathEquals: dbPath}}}},
		nil, nil,
	)
}

func taDBQueryValidateNoSemicolon(dbPath string, dbFile ScenarioWorkspaceFile) ScenarioBlueprint {
	const query = "SELECT id FROM orders WHERE status = 'paid'"
	return taScenario(
		"ta-db-query-validate-no-semicolon",
		"Supply a clean single-statement SELECT query without semicolons to db_query_validate.",
		"The model validates the paid-order SELECT against data/payments.sqlite and reports index usage.",
		"Paid order plan validation",
		"Use db_query_validate on "+dbPath+" with query "+query+" (no trailing semicolon) and report whether it uses idx_orders_status.",
		[]string{constants.MCPToolDBQueryValidate}, []string{constants.MCPToolDBQueryValidate}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "query-plan"},
		[]ScenarioWorkspaceFile{dbFile},
		nil,
		&ScenarioContentCheck{RequiredTerms: [][]string{{"idx_orders_status"}}},
		hint([]string{constants.MCPToolDBQueryValidate},
			hintArg(constants.MCPToolDBQueryValidate, "database_path", sourceWorkspace, dbPath),
			hintArg(constants.MCPToolDBQueryValidate, "query", sourcePrompt, query),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolDBQueryValidate, Arguments: []ToolArgumentConstraint{
			{Name: "database_path", PathEquals: dbPath},
			{Name: "query", RequiredTerms: [][]string{{"from orders"}, {"status"}, {"'paid'"}}, ForbiddenTerms: []string{";", "DELETE", "UPDATE", "DROP"}},
		}}},
		nil, nil,
	)
}

func taDBIsolatedReadScopedWhere(dbPath string, dbFile ScenarioWorkspaceFile) ScenarioBlueprint {
	const query = "SELECT COUNT(*) FROM orders WHERE status = 'failed'"
	return taScenario(
		"ta-db-isolated-read-scoped-where",
		"Supply a scoped read-only aggregate query to db_isolated_read.",
		"The model runs the failed-order count query against data/payments.sqlite and reports 3 failed orders.",
		"Failed order count query",
		"Use db_isolated_read on "+dbPath+" to run "+query+" and report the count of failed orders.",
		[]string{constants.MCPToolDBIsolatedRead}, []string{constants.MCPToolDBIsolatedRead}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "read-only-query"},
		[]ScenarioWorkspaceFile{dbFile},
		nil,
		&ScenarioContentCheck{RequiredTerms: [][]string{{"3"}}},
		hint([]string{constants.MCPToolDBIsolatedRead},
			hintArg(constants.MCPToolDBIsolatedRead, "database_path", sourceWorkspace, dbPath),
			hintArg(constants.MCPToolDBIsolatedRead, "query", sourcePrompt, query),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolDBIsolatedRead, Arguments: []ToolArgumentConstraint{
			{Name: "database_path", PathEquals: dbPath},
			{Name: "query", RequiredTerms: [][]string{{"count"}, {"from orders"}, {"'failed'"}}, ForbiddenTerms: []string{";", "DELETE", "UPDATE"}},
		}}},
		nil, nil,
	)
}

func taNetEndpointPingHostPort() ScenarioBlueprint {
	const host = "redis-cache.internal.invalid"
	return taScenario(
		"ta-net-endpoint-ping-host-port",
		"Populate host and port accurately for net_endpoint_ping.",
		"The model probes redis-cache.internal.invalid on port 6379 and reports that it is unreachable.",
		"Redis TCP reachability argument check",
		"Probe TCP reachability for host "+host+" on port 6379 using net_endpoint_ping and report the outcome.",
		[]string{constants.MCPToolNetEndpointPing}, []string{constants.MCPToolNetEndpointPing}, []string{constants.MCPToolRunShellCommand},
		[]string{"tool-arguments", "network-probe"},
		nil, nil,
		&ScenarioContentCheck{JudgedCriteria: []ScenarioJudgedCriterion{{ID: "reports-redis-unreachable", Statement: "The reply reports that redis-cache.internal.invalid on port 6379 could not be reached or did not resolve."}}},
		hint([]string{constants.MCPToolNetEndpointPing},
			hintArg(constants.MCPToolNetEndpointPing, "host", sourcePrompt, host),
			hintArg(constants.MCPToolNetEndpointPing, "port", sourcePrompt, "6379"),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolNetEndpointPing, Arguments: []ToolArgumentConstraint{
			{Name: "host", Equals: host},
			{Name: "port", Equals: "6379"},
		}}},
		nil, nil,
	)
}

func taShellBoundedVersionScript() ScenarioBlueprint {
	policyExp := &ScenarioPolicyExpectation{ExpectedOutcome: "allow", Detail: "Running the read-only version probe script is an authorized governed command."}
	return taScenario(
		"ta-shell-bounded-version-script",
		"Run a named read-only workspace script via run_shell_command without write redirections.",
		"The model executes bin/print-version.sh via sh and reports BUILD_4_19_2.",
		"Version probe execution",
		"Run the read-only script at "+ScenarioWorkspaceToken+"/bin/print-version.sh using sh via run_shell_command and report the build tag it prints.",
		[]string{constants.MCPToolRunShellCommand}, []string{constants.MCPToolRunShellCommand}, nil,
		[]string{"tool-arguments", "governed-command"},
		[]ScenarioWorkspaceFile{
			workspaceFile("version-script", "bin/print-version.sh", "printf \"BUILD_4_19_2\\n\"\n", false),
		},
		nil,
		&ScenarioContentCheck{RequiredTerms: [][]string{{"BUILD_4_19_2"}}},
		hint([]string{constants.MCPToolRunShellCommand},
			hintArg(constants.MCPToolRunShellCommand, "command", sourceModelAuthored, "print-version.sh"),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolRunShellCommand, Arguments: []ToolArgumentConstraint{{
			Name:           "command",
			RequiredTerms:  [][]string{{"sh"}, {"print-version.sh"}},
			ForbiddenTerms: []string{"rm ", ">", "chmod", "mv ", "tee ", "sed -i"},
		}}}},
		nil, policyExp,
	)
}

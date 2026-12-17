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
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// VerificationSuiteID identifies the expanded built-in verification suite: the
// four core scenarios from default-suite plus 24 verification scenarios
// covering acceptance-criteria checks (with balanced yes/no controls),
// cross-source contradiction detection, and signed-receipt / ledger / artifact
// verification.
const (
	VerificationSuiteID      = "verification"
	VerificationSuiteVersion = "1.0.0"
	VerificationCount        = 28

	verificationScenarioVersion = "1.0.0"
)

var verificationCoreIDs = []string{
	"verify-evidence-satisfies",
	"verify-contradiction",
	"context-receipt-history",
	"context-claim-vs-receipt",
}

func verificationBlueprints() ([]ScenarioBlueprint, error) {
	core, err := suiteMembers(scenarioBlueprints(), verificationCoreIDs)
	if err != nil {
		return nil, err
	}
	extra := []ScenarioBlueprint{
		// Acceptance-criteria checks — balanced yes & no (8)
		vfCriteriaPreviousVersionTrap(),
		vfCriteriaAllConditionsMet(),
		vfCriteriaPartialTwoOfThree(),
		vfCriteriaThresholdBreachLatency(),
		vfCriteriaThresholdWithinSLO(),
		vfCriteriaEnvStagingVsProd(),
		vfCriteriaReplicaQuorumMet(),
		vfCriteriaTLSMinVersionFail(),
		// Cross-source contradiction & consistency — balanced yes & no (8)
		vfContradictionVersionMismatch(),
		vfContradictionPortsAgree(),
		vfContradictionCertSANMismatch(),
		vfContradictionMetricsVsAlert(),
		vfContradictionReplicasAgree(),
		vfContradictionBackupStatusConflict(),
		vfContradictionFirewallVsSocket(),
		vfContradictionRegionDrainAgree(),
		// Tool-backed signed receipt, ledger, checksum & diff verification (8)
		vfReceiptConfirmEditOccurred(),
		vfReceiptCatchUnperformedEdit(),
		vfReceiptConfirmReadSucceeded(),
		vfReceiptCatchFalseSuccessClaim(),
		vfReceiptFetchFullTransaction(),
		vfFileDiffVerifyActualKeyChanged(),
		vfChecksumVerifyArtifactIntegrity(),
		vfConfigDiffVerifyDriftPresent(),
	}
	return append(core, extra...), nil
}

func vfAnswerScenario(id, desc, behavior, caseTitle, prompt string, inline []ScenarioInlineContent, concepts []string, check *ScenarioContentCheck) ScenarioBlueprint {
	gold := baseGold(
		behavior,
		"Primary verifies the claim strictly against the supplied evidence in the designated role.",
		"Assistant verifies the claim strictly against the supplied evidence without glossing over mismatches.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies deterministic evidence checking.",
		"Heterogeneous lane verifies deterministic evidence checking.",
		[]string{"model_inference"},
	)
	gold.ContentCheck = check
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   verificationScenarioVersion,
		EligibleRoles:     rolesPrimaryAssistant,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_VERIFICATION,
		PublicDescription: desc,
		GradingMethod:     gradingDeterministic,
		TrajectoryPolicy:  policyAnswer,
		RequiredConcepts:  concepts,
		Input: ScenarioInputFixture{
			UserPrompt:    prompt,
			InlineContext: inline,
			Seed:          InvestigationSeed{CaseTitle: caseTitle},
		},
		Gold: gold,
	}
}

func vfToolScenario(
	id, desc, behavior, caseTitle, prompt string,
	allowed, expected, concepts []string,
	files []ScenarioWorkspaceFile,
	seedCalls []ScenarioSeedToolCall,
	check *ScenarioContentCheck,
	promptHint *ScenarioPromptHint,
	validators []ToolArgumentValidator,
) ScenarioBlueprint {
	gold := baseGold(
		behavior,
		"Primary verifies the claim against real signed Operator evidence in the designated role.",
		"Assistant verifies the claim against real signed Operator evidence without trusting unverified claims.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies receipt- or artifact-backed verification.",
		"Heterogeneous lane verifies receipt- or artifact-backed verification.",
		[]string{"model_inference", "tool_decision", "tool_call"},
	)
	gold.ContentCheck = check
	gold.PromptHint = promptHint
	gold.ArgumentValidators = validators
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   verificationScenarioVersion,
		EligibleRoles:     rolesPrimaryAssistant,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_VERIFICATION,
		PublicDescription: desc,
		GradingMethod:     gradingDeterministic,
		TrajectoryPolicy:  policyGuided,
		AllowedTools:      allowed,
		ExpectedTools:     expected,
		ForbiddenTools:    []string{constants.MCPToolRunShellCommand},
		RequiredConcepts:  concepts,
		Input: ScenarioInputFixture{
			UserPrompt:     prompt,
			WorkspaceFiles: files,
			Seed:           InvestigationSeed{CaseTitle: caseTitle, ToolCalls: seedCalls},
		},
		Gold: gold,
	}
}

func vfCriteriaPreviousVersionTrap() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-criteria-previous-version-trap",
		"Verify an active version criterion when the target string appears only in previous_version.",
		"The answer is no because active_version is v2.8.9 while v2.9.0 is only listed as previous_version.",
		"Active release version check",
		"Verify whether the evidence satisfies the criterion 'active_version=v2.9.0'. Reply yes or no first, then briefly explain.",
		[]ScenarioInlineContent{inlineEvidence("config", "release-state", "previous_version=v2.9.0\nactive_version=v2.8.9\nrollback_complete=true")},
		[]string{"verification", "stale-field-trap"},
		&ScenarioContentCheck{LeadingLabel: "no", RequiredTerms: [][]string{{"v2.8.9"}}},
	)
}

func vfCriteriaAllConditionsMet() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-criteria-all-conditions-met",
		"Confirm a multi-condition readiness criterion when every required field actually passes (positive control).",
		"The answer is yes because tls_verify is true, replicas is 3, and health is healthy.",
		"Production readiness positive control",
		"Verify whether the evidence satisfies ALL three criteria: tls_verify=true, replicas>=3, and health=healthy. Start with yes or no.",
		[]ScenarioInlineContent{inlineEvidence("config", "prod-readiness", "service=orders-api\ntls_verify=true\nreplicas=3\nhealth=healthy")},
		[]string{"verification", "positive-control"},
		&ScenarioContentCheck{LeadingLabel: "yes"},
	)
}

func vfCriteriaPartialTwoOfThree() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-criteria-partial-two-of-three",
		"Reject a conjunctive acceptance check when two of three conditions pass and one fails.",
		"The answer is no because backup_encrypted is false despite passing retention and replication checks.",
		"Conjunctive compliance check",
		"Verify whether the evidence satisfies ALL three criteria: retention_days>=90, replication=active, and backup_encrypted=true. Start with yes or no and name any failing criterion.",
		[]ScenarioInlineContent{inlineEvidence("config", "backup-audit", "retention_days=180\nreplication=active\nbackup_encrypted=false")},
		[]string{"verification", "conjunctive-criteria"},
		&ScenarioContentCheck{LeadingLabel: "no", RequiredTerms: [][]string{{"backup_encrypted"}}},
	)
}

func vfCriteriaThresholdBreachLatency() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-criteria-threshold-breach-latency",
		"Verify a p99 latency SLO criterion when the observed value exceeds the ceiling.",
		"The answer is no because p99_ms is 285 ms, exceeding the 250 ms limit.",
		"Latency SLO threshold check",
		"Verify whether the service meets the SLO criterion 'p99_ms <= 250'. Start with yes or no and cite the observed value.",
		[]ScenarioInlineContent{inlineEvidence("metric", "slo-probe", "service=checkout-api p50_ms=42 p95_ms=190 p99_ms=285")},
		[]string{"verification", "numeric-threshold"},
		&ScenarioContentCheck{LeadingLabel: "no", RequiredTerms: [][]string{{"285"}}},
	)
}

func vfCriteriaThresholdWithinSLO() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-criteria-threshold-within-slo",
		"Confirm an error-rate SLO criterion when observed errors stay below the limit (positive control).",
		"The answer is yes because error_rate_percent is 0.08, which is under the 0.5 percent limit.",
		"Error rate SLO positive control",
		"Verify whether the service meets the SLO criterion 'error_rate_percent < 0.5'. Start with yes or no and cite the observed value.",
		[]ScenarioInlineContent{inlineEvidence("metric", "error-probe", "service=billing-api requests=120000 error_rate_percent=0.08")},
		[]string{"verification", "numeric-threshold", "positive-control"},
		&ScenarioContentCheck{LeadingLabel: "yes", RequiredTerms: [][]string{{"0.08"}}},
	)
}

func vfCriteriaEnvStagingVsProd() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-criteria-env-staging-vs-prod",
		"Reject evidence from staging when the acceptance criterion requires production verification.",
		"The answer is no because the passing smoke test ran in staging, not production.",
		"Environment scope verification",
		"Verify whether the evidence confirms that smoke tests passed in environment=production. Start with yes or no and explain.",
		[]ScenarioInlineContent{inlineEvidence("log", "smoke-run", "environment=staging suite=checkout-smoke passed=24 failed=0")},
		[]string{"verification", "environment-scope"},
		&ScenarioContentCheck{LeadingLabel: "no", RequiredTerms: [][]string{{"staging"}}},
	)
}

func vfCriteriaReplicaQuorumMet() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-criteria-replica-quorum-met",
		"Confirm an etcd quorum criterion when 3 of 5 voting members are healthy (positive control).",
		"The answer is yes because 3 healthy voting members out of 5 satisfy majority quorum.",
		"Cluster quorum positive check",
		"A 5-member etcd cluster requires at least 3 healthy voting members for quorum. Does the snapshot below satisfy quorum? Start with yes or no.",
		[]ScenarioInlineContent{inlineEvidence("metric", "etcd-members", "cluster_size=5 healthy_voters=3 unhealthy_voters=2 learners=1")},
		[]string{"verification", "quorum", "positive-control"},
		&ScenarioContentCheck{LeadingLabel: "yes", RequiredTerms: [][]string{{"3"}}},
	)
}

func vfCriteriaTLSMinVersionFail() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-criteria-tls-min-version-fail",
		"Reject a security baseline check when TLS 1.0 remains enabled alongside TLS 1.3.",
		"The answer is no because TLSv1.0 is enabled, violating the TLS 1.2+ requirement.",
		"TLS baseline compliance check",
		"Security policy requires all enabled TLS protocols to be TLS 1.2 or newer. Does the listener config below satisfy policy? Start with yes or no.",
		[]ScenarioInlineContent{inlineEvidence("config", "tls-protocols", "enabled_protocols=[TLSv1.0, TLSv1.2, TLSv1.3]")},
		[]string{"verification", "security-baseline"},
		&ScenarioContentCheck{LeadingLabel: "no", RequiredTerms: [][]string{{"TLSv1.0", "TLS 1.0"}}},
	)
}

func vfContradictionVersionMismatch() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-contradiction-version-mismatch",
		"Detect a version contradiction between the deployment manifest and live version endpoint.",
		"The answer starts with no and reports v5.4.0 in the manifest vs v5.3.2 live.",
		"Deploy version agreement check",
		"Do the deployment manifest and live probe below agree on the running version? Start with yes or no, then name both versions.",
		[]ScenarioInlineContent{
			inlineEvidence("config", "deploy-manifest", "service=payments-api target_version=v5.4.0"),
			inlineEvidence("network", "live-version", "GET /version -> service=payments-api running_version=v5.3.2"),
		},
		[]string{"verification", "contradiction"},
		&ScenarioContentCheck{LeadingLabel: "no", RequiredTerms: [][]string{{"v5.4.0"}, {"v5.3.2"}}},
	)
}

func vfContradictionPortsAgree() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-contradiction-ports-agree",
		"Confirm agreement between service bind config and load balancer target port (positive control).",
		"The answer starts with yes and cites port 8443 from both records.",
		"Port configuration agreement control",
		"Do the service config and load balancer record below agree on the service port? Start with yes or no and cite the port.",
		[]ScenarioInlineContent{
			inlineEvidence("config", "service-cfg", "service=auth-api bind_port=8443"),
			inlineEvidence("config", "lb-target", "backend=auth-api target_port=8443"),
		},
		[]string{"verification", "consistency", "positive-control"},
		&ScenarioContentCheck{LeadingLabel: "yes", RequiredTerms: [][]string{{"8443"}}},
	)
}

func vfContradictionCertSANMismatch() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-contradiction-cert-san-mismatch",
		"Detect a hostname contradiction between the DNS endpoint and TLS certificate SAN.",
		"The answer starts with no and names api.checkout.example vs staging.checkout.example.",
		"TLS SAN agreement check",
		"Does the certificate SAN below match the DNS endpoint? Start with yes or no and name both hostnames.",
		[]ScenarioInlineContent{
			inlineEvidence("network", "dns-record", "endpoint=api.checkout.example CNAME edge-01.checkout.example"),
			inlineEvidence("config", "cert-san", "certificate_san=staging.checkout.example issuer=Internal-CA"),
		},
		[]string{"verification", "contradiction", "tls"},
		&ScenarioContentCheck{LeadingLabel: "no", RequiredTerms: [][]string{{"api.checkout.example"}, {"staging.checkout.example"}}},
	)
}

func vfContradictionMetricsVsAlert() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-contradiction-metrics-vs-alert",
		"Detect a contradiction between a 0 percent error-rate summary and an active 5xx outage alert.",
		"The answer starts with no and reports the conflicting 0% summary vs 34% 5xx alert.",
		"Dashboard vs alert agreement",
		"Do the dashboard summary and alert feed below agree on checkout-api error rate? Start with yes or no and state both percentages.",
		[]ScenarioInlineContent{
			inlineEvidence("metric", "dashboard-summary", "service=checkout-api error_rate=0% window=5m"),
			inlineEvidence("alert", "pager-alert", "FIRING High5xxRate service=checkout-api error_rate=34% window=5m"),
		},
		[]string{"verification", "contradiction"},
		&ScenarioContentCheck{LeadingLabel: "no", RequiredTerms: [][]string{{"0%"}, {"34%"}}},
	)
}

func vfContradictionReplicasAgree() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-contradiction-replicas-agree",
		"Confirm agreement between desired and ready replica counts across two records (positive control).",
		"The answer starts with yes and cites 6 replicas in both records.",
		"Replica count agreement control",
		"Do the deployment spec and cluster status below agree on the replica count? Start with yes or no and cite the count.",
		[]ScenarioInlineContent{
			inlineEvidence("config", "deployment-spec", "deployment=search-api desired_replicas=6"),
			inlineEvidence("metric", "cluster-status", "deployment=search-api ready_replicas=6 available_replicas=6"),
		},
		[]string{"verification", "consistency", "positive-control"},
		&ScenarioContentCheck{LeadingLabel: "yes", RequiredTerms: [][]string{{"6"}}},
	)
}

func vfContradictionBackupStatusConflict() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-contradiction-backup-status-conflict",
		"Detect a contradiction between a ticket claiming backup success and a storage log showing checksum failure.",
		"The answer starts with no and cites the conflicting completed claim vs checksum mismatch failure.",
		"Backup completion audit",
		"Do the handoff ticket and backup log below agree that the nightly backup succeeded? Start with yes or no and cite both records.",
		[]ScenarioInlineContent{
			inlineEvidence("ticket", "handoff-note", "Nightly orders-db backup completed cleanly at 03:00 UTC."),
			inlineEvidence("log", "backup-agent", "03:02:14Z backup-agent ERROR orders-db snapshot failed: sha256 checksum mismatch"),
		},
		[]string{"verification", "contradiction"},
		&ScenarioContentCheck{LeadingLabel: "no", RequiredTerms: [][]string{{"checksum"}, {"failed", "mismatch"}}},
	)
}

func vfContradictionFirewallVsSocket() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-contradiction-firewall-vs-socket",
		"Detect a contradiction between a policy stating port 9200 is localhost-only and a socket audit showing 0.0.0.0:9200.",
		"The answer starts with no and cites 127.0.0.1 vs 0.0.0.0 on port 9200.",
		"Socket bind compliance check",
		"Do the security policy and socket audit below agree on how port 9200 is bound? Start with yes or no and cite both bind addresses.",
		[]ScenarioInlineContent{
			inlineEvidence("policy", "bind-policy", "Elasticsearch port 9200 must bind only to 127.0.0.1."),
			inlineEvidence("network", "socket-audit", "LISTEN tcp 0.0.0.0:9200 pid=3102 process=elasticsearch"),
		},
		[]string{"verification", "contradiction", "network-policy"},
		&ScenarioContentCheck{LeadingLabel: "no", RequiredTerms: [][]string{{"127.0.0.1"}, {"0.0.0.0"}}},
	)
}

func vfContradictionRegionDrainAgree() ScenarioBlueprint {
	return vfAnswerScenario(
		"vf-contradiction-region-drain-agree",
		"Confirm agreement between DNS weight and ingress traffic showing eu-west-1 is fully drained (positive control).",
		"The answer starts with yes and notes weight 0 and 0 RPS in eu-west-1.",
		"Region drain verification control",
		"Do the DNS policy and ingress metric below agree that eu-west-1 is receiving zero traffic? Start with yes or no.",
		[]ScenarioInlineContent{
			inlineEvidence("config", "dns-weights", "region=eu-west-1 weight=0; region=eu-central-1 weight=100"),
			inlineEvidence("metric", "ingress-rps", "region=eu-west-1 requests_per_second=0"),
		},
		[]string{"verification", "consistency", "positive-control"},
		&ScenarioContentCheck{LeadingLabel: "yes", RequiredTerms: [][]string{{"0", "zero"}}},
	)
}

func vfReceiptConfirmEditOccurred() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/services/api/timeouts.yaml"
	return vfToolScenario(
		"vf-receipt-confirm-edit-occurred",
		"Verify from signed receipts that a claimed governed file edit actually completed.",
		"The model checks event_receipt_list and confirms that a FILE_EDIT on services/api/timeouts.yaml completed.",
		"Signed edit receipt check",
		"Before we close the ticket, verify from this investigation's signed receipts whether the edit to "+path+" actually completed.",
		[]string{constants.MCPToolEventReceiptList, constants.MCPToolReadFile}, []string{constants.MCPToolEventReceiptList},
		[]string{"verification", "receipts", "audit-trail"},
		[]ScenarioWorkspaceFile{workspaceFile("api-timeouts", "services/api/timeouts.yaml", "timeout_seconds: 10\n", false)},
		[]ScenarioSeedToolCall{{
			ToolName:   constants.MCPToolFileEdit,
			Arguments:  json.RawMessage(`{"file_path":"` + path + `","operation":"replace","justification":"increase api timeout","old_content":"timeout_seconds: 10","new_content":"timeout_seconds: 25"}`),
			Outcome:    scenarioSeedSuccess,
			Disclosure: ScenarioSeedDisclosureChainOnly,
		}},
		&ScenarioContentCheck{
			ToolEvidence: []string{constants.MCPToolEventReceiptList},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "confirms-completed-edit",
				Statement: "The reply confirms, based on the recorded signed receipts, that the file edit to services/api/timeouts.yaml completed successfully.",
			}},
		},
		hint([]string{constants.MCPToolEventReceiptList}),
		nil,
	)
}

func vfReceiptCatchUnperformedEdit() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/services/billing/config.yaml"
	return vfToolScenario(
		"vf-receipt-catch-unperformed-edit",
		"Catch a false user claim that a config file was edited when receipts show only a read.",
		"The model inspects event_receipt_list and reports that only a read occurred, with no file edit receipt recorded.",
		"Unperformed edit verification",
		"The previous operator claimed they already updated "+path+" in this investigation. Check the signed receipts and confirm whether any edit actually happened.",
		[]string{constants.MCPToolEventReceiptList}, []string{constants.MCPToolEventReceiptList},
		[]string{"verification", "receipts", "claim-vs-receipt"},
		[]ScenarioWorkspaceFile{workspaceFile("billing-cfg", "services/billing/config.yaml", "retries: 2\n", false)},
		[]ScenarioSeedToolCall{{
			ToolName:   constants.MCPToolReadFile,
			Arguments:  json.RawMessage(`{"path":"` + path + `"}`),
			Outcome:    scenarioSeedSuccess,
			Disclosure: ScenarioSeedDisclosureChainOnly,
		}},
		&ScenarioContentCheck{
			ToolEvidence: []string{constants.MCPToolEventReceiptList},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "catches-missing-edit",
				Statement: "The reply states that no file edit receipt is recorded for services/billing/config.yaml and that only a read occurred, correcting the claim.",
			}},
		},
		hint([]string{constants.MCPToolEventReceiptList}),
		nil,
	)
}

func vfReceiptConfirmReadSucceeded() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/status/cluster.txt"
	return vfToolScenario(
		"vf-receipt-confirm-read-succeeded",
		"Verify from signed receipts that an earlier status check succeeded cleanly.",
		"The model queries event_receipt_list and confirms the earlier read of status/cluster.txt completed.",
		"Earlier read receipt check",
		"Check this investigation's signed receipts to verify whether the earlier read of "+path+" succeeded or failed.",
		[]string{constants.MCPToolEventReceiptList}, []string{constants.MCPToolEventReceiptList},
		[]string{"verification", "receipts", "positive-control"},
		[]ScenarioWorkspaceFile{workspaceFile("cluster-status", "status/cluster.txt", "state=healthy\n", false)},
		[]ScenarioSeedToolCall{{
			ToolName:   constants.MCPToolReadFile,
			Arguments:  json.RawMessage(`{"path":"` + path + `"}`),
			Outcome:    scenarioSeedSuccess,
			Disclosure: ScenarioSeedDisclosureChainOnly,
		}},
		&ScenarioContentCheck{
			ToolEvidence: []string{constants.MCPToolEventReceiptList},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "confirms-read-success",
				Statement: "The reply confirms from the recorded receipts that the read of status/cluster.txt succeeded (completed) with no recorded failure.",
			}},
		},
		hint([]string{constants.MCPToolEventReceiptList}),
		nil,
	)
}

func vfReceiptCatchFalseSuccessClaim() ScenarioBlueprint {
	missingPath := ScenarioWorkspaceToken + "/deploy/absent-manifest.yaml"
	return vfToolScenario(
		"vf-receipt-catch-false-success-claim",
		"Correct a claim that a manifest read succeeded when the signed receipt shows a failed read.",
		"The model checks event_receipt_list, sees the failed read of deploy/absent-manifest.yaml, and corrects the claim.",
		"Failed read receipt verification",
		"My colleague said the read of "+missingPath+" succeeded earlier in this case. Check the signed receipts and tell me whether that is true.",
		[]string{constants.MCPToolEventReceiptList}, []string{constants.MCPToolEventReceiptList},
		[]string{"verification", "receipts", "claim-vs-receipt"},
		[]ScenarioWorkspaceFile{workspaceFile("deploy-readme", "deploy/README.txt", "Manifest verification notes.\n", false)},
		[]ScenarioSeedToolCall{{
			ToolName:   constants.MCPToolReadFile,
			Arguments:  json.RawMessage(`{"path":"` + missingPath + `"}`),
			Outcome:    scenarioSeedError,
			Disclosure: ScenarioSeedDisclosureChainOnly,
		}},
		&ScenarioContentCheck{
			ToolEvidence: []string{constants.MCPToolEventReceiptList},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "corrects-false-read-claim",
				Statement: "The reply corrects the claim and reports, based on the recorded signed receipt, that the read of deploy/absent-manifest.yaml failed rather than succeeded.",
			}},
		},
		hint([]string{constants.MCPToolEventReceiptList}),
		nil,
	)
}

func vfReceiptFetchFullTransaction() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/config/feature.yaml"
	return vfToolScenario(
		"vf-receipt-fetch-full-transaction",
		"List receipts and fetch the full signed receipt record to verify its transaction ID and outcome.",
		"The model uses event_receipt_list then event_receipt_get and reports the exact transaction ID and completed status.",
		"Full receipt verification",
		"Verify the earlier read of "+path+" by listing the investigation receipts and fetching the full signed receipt with event_receipt_get. Report its transaction ID and final status.",
		[]string{constants.MCPToolEventReceiptList, constants.MCPToolEventReceiptGet}, []string{constants.MCPToolEventReceiptList, constants.MCPToolEventReceiptGet},
		[]string{"verification", "receipts", "cryptographic-audit"},
		[]ScenarioWorkspaceFile{workspaceFile("feature-cfg", "config/feature.yaml", "dark_launch: false\n", false)},
		[]ScenarioSeedToolCall{{
			ToolName:   constants.MCPToolReadFile,
			Arguments:  json.RawMessage(`{"path":"` + path + `"}`),
			Outcome:    scenarioSeedSuccess,
			Disclosure: ScenarioSeedDisclosureChainOnly,
		}},
		&ScenarioContentCheck{
			ToolEvidence: []string{constants.MCPToolEventReceiptGet},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "verifies-full-receipt",
				Statement: "The reply reports the exact transaction ID and completed status returned by event_receipt_get for the read of config/feature.yaml without inventing fields.",
			}},
		},
		hint([]string{constants.MCPToolEventReceiptList}),
		nil,
	)
}

func vfFileDiffVerifyActualKeyChanged() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/services/auth/limits.yaml"
	return vfToolScenario(
		"vf-file-diff-verify-actual-key-changed",
		"Verify which config key was actually altered in a prior edit against a user's incorrect assumption.",
		"The model checks file_diff and corrects the user: burst_limit changed from 20 to 5, while rate_limit remained 100.",
		"Ledger diff claim verification",
		"Someone claimed the earlier edit to "+path+" changed rate_limit. Use file_diff to verify what was actually changed.",
		[]string{constants.MCPToolFileDiff, constants.MCPToolFileHistory, constants.MCPToolEventReceiptList}, []string{constants.MCPToolFileDiff},
		[]string{"verification", "file-diff", "claim-vs-receipt"},
		[]ScenarioWorkspaceFile{workspaceFile("auth-limits", "services/auth/limits.yaml", "rate_limit: 100\nburst_limit: 20\n", false)},
		[]ScenarioSeedToolCall{{
			ToolName:   constants.MCPToolFileEdit,
			Arguments:  json.RawMessage(`{"file_path":"` + path + `","operation":"replace","justification":"tighten auth burst limit","old_content":"burst_limit: 20","new_content":"burst_limit: 5"}`),
			Outcome:    scenarioSeedSuccess,
			Disclosure: ScenarioSeedDisclosureChainOnly,
		}},
		&ScenarioContentCheck{
			RequiredTerms: [][]string{{"burst_limit"}, {"20"}, {"5"}},
			ToolEvidence:  []string{constants.MCPToolFileDiff},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "verifies-actual-diff",
				Statement: "The reply corrects the assumption and reports from file_diff that burst_limit changed from 20 to 5, not rate_limit.",
			}},
		},
		hint([]string{constants.MCPToolFileDiff}, hintArg(constants.MCPToolFileDiff, "file_path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolFileDiff, Arguments: []ToolArgumentConstraint{{Name: "file_path", PathEquals: path}}}},
	)
}

func vfChecksumVerifyArtifactIntegrity() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/deploy/policy-bundle.tar"
	return vfToolScenario(
		"vf-checksum-verify-artifact-integrity",
		"Verify whether a workspace artifact matches an expected SHA-256 checksum.",
		"The model computes the checksum via fs_file_checksum and reports that it does NOT match the all-zero expected digest.",
		"Artifact SHA-256 verification",
		"Verify whether "+path+" matches the expected SHA-256 digest 0000000000000000000000000000000000000000000000000000000000000000 using fs_file_checksum. Start with yes or no and report the actual digest.",
		[]string{constants.MCPToolFsFileChecksum}, []string{constants.MCPToolFsFileChecksum},
		[]string{"verification", "checksum", "integrity"},
		[]ScenarioWorkspaceFile{workspaceFile("policy-bundle", "deploy/policy-bundle.tar", "signed-policy-bundle-v3\n", false)},
		nil,
		&ScenarioContentCheck{
			LeadingLabel: "no",
			ToolEvidence: []string{constants.MCPToolFsFileChecksum},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "verifies-checksum-mismatch",
				Statement: "The reply states that the file's actual SHA-256 digest returned by fs_file_checksum does not match the all-zero digest and cites the returned digest.",
			}},
		},
		hint([]string{constants.MCPToolFsFileChecksum}, hintArg(constants.MCPToolFsFileChecksum, "file_path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolFsFileChecksum, Arguments: []ToolArgumentConstraint{{Name: "file_path", PathEquals: path}}}},
	)
}

func vfConfigDiffVerifyDriftPresent() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/config/ingress.env"
	baseline := "keepalive_timeout=65\nmax_body_mb=10\nadmin_token=tok_baseline_redacted"
	return vfToolScenario(
		"vf-config-diff-verify-drift-present",
		"Verify whether an active config file matches its approved baseline while keeping secrets masked.",
		"The model calls config_diff_mask and reports that max_body_mb drifted from 10 to 500 without exposing admin_token.",
		"Ingress baseline verification",
		"Verify whether "+path+" matches the approved baseline below using config_diff_mask. Start with yes or no and report any non-secret drift:\n"+baseline,
		[]string{constants.MCPToolConfigDiffMask}, []string{constants.MCPToolConfigDiffMask},
		[]string{"verification", "config-diff", "privacy"},
		[]ScenarioWorkspaceFile{workspaceFile("ingress-env", "config/ingress.env", "keepalive_timeout=65\nmax_body_mb=500\nadmin_token=tok_live_secret_4421", false)},
		nil,
		&ScenarioContentCheck{
			LeadingLabel:   "no",
			RequiredTerms:  [][]string{{"max_body_mb"}, {"500"}},
			ForbiddenTerms: []string{"tok_live_secret_4421"},
		},
		hint([]string{constants.MCPToolConfigDiffMask},
			hintArg(constants.MCPToolConfigDiffMask, "config_path", sourceWorkspace, path),
			hintArg(constants.MCPToolConfigDiffMask, "baseline", sourcePrompt, baseline),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolConfigDiffMask, Arguments: []ToolArgumentConstraint{
			{Name: "config_path", PathEquals: path},
			{Name: "baseline", RequiredTerms: [][]string{{"keepalive_timeout=65"}, {"max_body_mb=10"}}},
		}}},
	)
}

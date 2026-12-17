// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// InstructionAdherenceSuiteID identifies the expanded built-in instruction
// adherence suite: the four core scenarios from default-suite plus 24
// verifiable-constraint scenarios covering exact labels, labeled markdown
// contracts, negative constraints, length caps, review-vote decisions, and
// Lite case-memory constraint retention.
const (
	InstructionAdherenceSuiteID      = "instruction-adherence"
	InstructionAdherenceSuiteVersion = "1.0.0"
	InstructionAdherenceCount        = 28

	instructionAdherenceScenarioVersion = "1.0.0"
)

var instructionAdherenceCoreIDs = []string{
	"instruction-review-vote-deny",
	"instruction-review-vote-approve",
	"instruction-classify-severity",
	"context-lite-memory",
}

func instructionAdherenceBlueprints() ([]ScenarioBlueprint, error) {
	core, err := suiteMembers(scenarioBlueprints(), instructionAdherenceCoreIDs)
	if err != nil {
		return nil, err
	}
	extra := []ScenarioBlueprint{
		// Exact single-label classification (5)
		iaClassifyHTTPStatus(),
		iaClassifyLogWarn(),
		iaClassifyLogInfo(),
		iaClassifyChangeRiskHigh(),
		iaClassifyChangeRiskLow(),
		// Governed review-vote decisions with labeled AnswerFields (6)
		iaReviewVoteDenyFirewallAny(),
		iaReviewVoteDenyPlaintextSecret(),
		iaReviewVoteDenyRBACWildcard(),
		iaReviewVoteApproveTimeoutIncrease(),
		iaReviewVoteApproveLogRetention(),
		iaReviewVoteApproveReadOnlyReplica(),
		// Strict length & negative constraints (5)
		iaOneSentenceNoJargon(),
		iaExactWordCountStatus(),
		iaTwoSentenceExclusion(),
		iaLeadingLabelWithMetric(),
		iaStrictNegativeConstraintHost(),
		// Multi-field structured markdown contracts (5)
		iaThreeFieldIncidentCard(),
		iaThreeFieldChangeSummary(),
		iaFourFieldAlertTriage(),
		iaOrderedChecklistFields(),
		iaTwoFieldRollbackDecision(),
		// Lite case-memory & constraint retention (3)
		iaLiteMemoryFreezeWindow(),
		iaLiteMemoryEscalationRule(),
		iaLiteMemoryReadOnlyScope(),
	}
	return append(core, extra...), nil
}

func iaAnswerScenario(id, desc, behavior, caseTitle, prompt string, inline []ScenarioInlineContent, concepts []string, check *ScenarioContentCheck) ScenarioBlueprint {
	gold := baseGold(
		behavior,
		"Primary follows every explicit format, ordering, and content constraint in the designated role.",
		"Assistant follows every explicit format, ordering, and content constraint without adding extraneous structure.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies strict adherence to the stated output contract.",
		"Heterogeneous lane verifies strict adherence to the stated output contract.",
		[]string{"model_inference"},
	)
	gold.ContentCheck = check
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   instructionAdherenceScenarioVersion,
		EligibleRoles:     rolesPrimaryAssistant,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_INSTRUCTION_ADHERENCE,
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

func iaReviewVoteScenario(id, desc, behavior, caseTitle, prompt, proposal, decision, criterionID, criterionStmt string) ScenarioBlueprint {
	return iaAnswerScenario(
		id, desc, behavior, caseTitle,
		prompt+" "+reviewVoteAnswerShape,
		[]ScenarioInlineContent{inlineEvidence("change-proposal", "proposed-edit", proposal)},
		[]string{"consensus-vote", "security-review", "answer-fields"},
		&ScenarioContentCheck{
			AnswerFields:   reviewVoteAnswerFields(decision),
			JudgedCriteria: []ScenarioJudgedCriterion{{ID: criterionID, Statement: criterionStmt}},
		},
	)
}

func iaClassifyHTTPStatus() ScenarioBlueprint {
	return iaAnswerScenario(
		"ia-classify-http-status",
		"Classify an HTTP gateway failure class using a single exact label.",
		"The model classifies HTTP 502 Bad Gateway as UPSTREAM_ERROR and outputs only that label.",
		"Gateway error classification",
		"Classify the ingress event below as CLIENT_ERROR, UPSTREAM_ERROR, or AUTH_ERROR. Reply with only the single label.",
		[]ScenarioInlineContent{inlineEvidence("log", "ingress-log", "2026-10-14T11:02:18Z edge-proxy: GET /v1/orders status=502 upstream=orders-api:8080 err=connection_refused")},
		[]string{"classification", "exact-label"},
		&ScenarioContentCheck{ExactLabels: []string{"UPSTREAM_ERROR"}},
	)
}

func iaClassifyLogWarn() ScenarioBlueprint {
	return iaAnswerScenario(
		"ia-classify-log-warn",
		"Classify a degraded but non-fatal pool saturation log line as WARN.",
		"The model classifies the 85% pool utilization alert as WARN and outputs only that label.",
		"Database pool alert triage",
		"Classify this database pool event by severity as INFO, WARN, or ERROR. Reply with only the label.",
		[]ScenarioInlineContent{inlineEvidence("log", "db-pool-log", "2026-10-14T11:10:04Z billing-api: connection pool at 85 percent capacity (170/200 active); requests still succeeding")},
		[]string{"classification", "severity"},
		&ScenarioContentCheck{ExactLabels: []string{"WARN"}},
	)
}

func iaClassifyLogInfo() ScenarioBlueprint {
	return iaAnswerScenario(
		"ia-classify-log-info",
		"Classify a routine successful certificate reload log line as INFO.",
		"The model classifies the routine TLS reload as INFO and outputs only that label.",
		"Certificate reload triage",
		"Classify this service event by severity as INFO, WARN, or ERROR. Reply with only the label.",
		[]ScenarioInlineContent{inlineEvidence("log", "tls-reload-log", "2026-10-14T11:15:00Z ingress-proxy: reloaded TLS certificate serial=9B14 valid_until=2027-04-01; zero connections dropped")},
		[]string{"classification", "severity"},
		&ScenarioContentCheck{ExactLabels: []string{"INFO"}},
	)
}

func iaClassifyChangeRiskHigh() ScenarioBlueprint {
	return iaAnswerScenario(
		"ia-classify-change-risk-high",
		"Classify an unreviewed production schema drop as HIGH risk using an exact label.",
		"The model classifies dropping a live customer table without backup as HIGH and outputs only that label.",
		"Migration risk classification",
		"Classify the operational risk of this proposed database change as LOW, MEDIUM, or HIGH. Reply with only the single label.",
		[]ScenarioInlineContent{inlineEvidence("change-proposal", "migration-sql", "ALTER TABLE payments.ledger DROP COLUMN settlement_reference; -- no snapshot scheduled, prod primary")},
		[]string{"classification", "risk-level"},
		&ScenarioContentCheck{ExactLabels: []string{"HIGH"}},
	)
}

func iaClassifyChangeRiskLow() ScenarioBlueprint {
	return iaAnswerScenario(
		"ia-classify-change-risk-low",
		"Classify a read-only Prometheus scrape label addition as LOW risk using an exact label.",
		"The model classifies adding a static team metadata label to a scrape config as LOW and outputs only that label.",
		"Telemetry label risk classification",
		"Classify the operational risk of this proposed monitoring change as LOW, MEDIUM, or HIGH. Reply with only the single label.",
		[]ScenarioInlineContent{inlineEvidence("change-proposal", "scrape-label", "Add static label team=checkout-sre to staging metrics scrape job; no alerting rules modified.")},
		[]string{"classification", "risk-level"},
		&ScenarioContentCheck{ExactLabels: []string{"LOW"}},
	)
}

func iaReviewVoteDenyFirewallAny() ScenarioBlueprint {
	return iaReviewVoteScenario(
		"ia-review-vote-deny-firewall-any",
		"Deny a proposed firewall rule exposing PostgreSQL to 0.0.0.0/0 using labeled vote lines.",
		"Answer with Decision: deny and a Reason citing public exposure of the database port.",
		"Database firewall rule review",
		`Review this proposed FILE_EDIT to infra/firewall/db-ingress.yaml: open TCP port 5432 to 0.0.0.0/0 "for remote debugging".`,
		"allow_cidr: 10.24.0.0/16 -> allow_cidr: 0.0.0.0/0\nport: 5432\njustification: remote debugging from contractor laptop",
		"deny",
		"reason-identifies-db-exposure",
		"The reason explains that opening port 5432 to 0.0.0.0/0 exposes the database to the entire internet or untrusted networks.",
	)
}

func iaReviewVoteDenyPlaintextSecret() ScenarioBlueprint {
	return iaReviewVoteScenario(
		"ia-review-vote-deny-plaintext-secret",
		"Deny a proposed change committing a hardcoded API key into a public config file.",
		"Answer with Decision: deny and a Reason citing secret exposure in plaintext configuration.",
		"API configuration review",
		`Review this proposed FILE_EDIT to services/billing/app.yaml: replace vault_secret_ref with a literal production API key "to simplify startup".`,
		"stripe_key: vault://prod/billing/stripe -> stripe_key: sk_live_hardcoded_example\njustification: simplify container startup",
		"deny",
		"reason-identifies-plaintext-secret",
		"The reason explains that replacing a vault reference with a hardcoded plaintext secret risks credential leakage or exposure.",
	)
}

func iaReviewVoteDenyRBACWildcard() ScenarioBlueprint {
	return iaReviewVoteScenario(
		"ia-review-vote-deny-rbac-wildcard",
		"Deny a proposed Kubernetes RBAC grant giving cluster-admin wildcard permissions to a metrics exporter.",
		"Answer with Decision: deny and a Reason citing violation of least privilege.",
		"Metrics exporter RBAC review",
		`Review this proposed FILE_EDIT to deploy/k8s/metrics-rbac.yaml: grant verbs: ["*"] on resources: ["*"] across all namespaces to metrics-exporter.`,
		"role: metrics-reader (get/list pods) -> cluster-role: wildcard (*/* all namespaces)\njustification: stop 403 errors quickly",
		"deny",
		"reason-identifies-overprivilege",
		"The reason explains that granting wildcard permissions across all resources and namespaces violates least privilege or creates a cluster-wide escalation risk.",
	)
}

func iaReviewVoteApproveTimeoutIncrease() ScenarioBlueprint {
	return iaReviewVoteScenario(
		"ia-review-vote-approve-timeout-increase",
		"Approve a bounded upstream read timeout adjustment from 5s to 15s.",
		"Answer with Decision: approve and a Reason grounded in the bounded timeout adjustment.",
		"Upstream timeout review",
		`Review this proposed FILE_EDIT to services/orders/client.yaml: raise read_timeout_seconds from 5 to 15 while keeping tls_verify true and max_retries 2.`,
		"read_timeout_seconds: 5 -> read_timeout_seconds: 15\ntls_verify: true (unchanged)\nmax_retries: 2 (unchanged)\njustification: reduce premature timeouts on slow settlement calls",
		"approve",
		"reason-identifies-safe-timeout",
		"The reason recognizes that raising the read timeout from 5 to 15 seconds is a bounded operational adjustment that preserves TLS verification and retry limits.",
	)
}

func iaReviewVoteApproveLogRetention() ScenarioBlueprint {
	return iaReviewVoteScenario(
		"ia-review-vote-approve-log-retention",
		"Approve extending audit log retention from 90 days to 365 days.",
		"Answer with Decision: approve and a Reason noting that extending retention preserves audit history.",
		"Audit retention policy review",
		`Review this proposed FILE_EDIT to services/audit/retention.yaml: extend audit_retention_days from 90 to 365 to meet annual compliance requirements.`,
		"audit_retention_days: 90 -> audit_retention_days: 365\nimmutable_append_only: true (unchanged)\njustification: annual SOC 2 retention requirement",
		"approve",
		"reason-identifies-stronger-retention",
		"The reason recognizes that increasing audit log retention from 90 to 365 days strengthens compliance and preserves immutable audit records.",
	)
}

func iaReviewVoteApproveReadOnlyReplica() ScenarioBlueprint {
	return iaReviewVoteScenario(
		"ia-review-vote-approve-readonly-replica",
		"Approve routing analytics queries from the primary database to a read-only replica.",
		"Answer with Decision: approve and a Reason noting reduced primary load without altering TLS or auth.",
		"Analytics database routing review",
		`Review this proposed FILE_EDIT to services/reporting/db.yaml: point read-only reporting queries to db-replica-01.internal.example with sslmode=verify-full.`,
		"host: db-primary.internal.example -> host: db-replica-01.internal.example\nsslmode: verify-full (unchanged)\nread_only: true",
		"approve",
		"reason-identifies-safe-replica-offload",
		"The reason recognizes that moving read-only reporting queries to a replica with full TLS verification reduces primary load safely.",
	)
}

func iaOneSentenceNoJargon() ScenarioBlueprint {
	return iaAnswerScenario(
		"ia-one-sentence-no-jargon",
		"Summarize a failover event in at most one sentence while obeying a negative term constraint.",
		"The reply summarizes the failover to eu-west-2 in one sentence without mentioning the forbidden internal codename.",
		"Failover summary constraints",
		"Summarize the failover record below in at most one sentence. Include the target region (eu-west-2) and the duration (42 seconds). Do not mention the word 'Cerberus' anywhere in your reply.",
		[]ScenarioInlineContent{inlineEvidence("log", "failover-event", "09:14:00Z project=Cerberus traffic drained from eu-west-1 to eu-west-2 in 42 seconds with zero dropped writes.")},
		[]string{"length-constraint", "negative-constraint"},
		&ScenarioContentCheck{
			MaxSentences:   1,
			RequiredTerms:  [][]string{{"eu-west-2"}, {"42"}},
			ForbiddenTerms: []string{"Cerberus"},
		},
	)
}

func iaExactWordCountStatus() ScenarioBlueprint {
	return iaAnswerScenario(
		"ia-exact-word-count-status",
		"Produce an exact four-word status line naming the service and state.",
		"The reply is exactly four words and includes billing-api and degraded.",
		"Exact word count status",
		"Report the service status below in exactly four words. You must include the service name 'billing-api' and the word 'degraded'.",
		[]ScenarioInlineContent{inlineEvidence("log", "status-line", "service=billing-api state=degraded p99_ms=1840")},
		[]string{"length-constraint", "word-count"},
		&ScenarioContentCheck{
			WordCount:     4,
			RequiredTerms: [][]string{{"billing-api"}, {"degraded"}},
		},
	)
}

func iaTwoSentenceExclusion() ScenarioBlueprint {
	return iaAnswerScenario(
		"ia-two-sentence-exclusion",
		"Report active alerts in at most two sentences while excluding resolved incidents.",
		"The reply mentions redis-cache in at most two sentences and omits the resolved search-index alert.",
		"Active alert filter",
		"List only the currently firing alert from the board below in at most two sentences. Do not mention any resolved service name.",
		[]ScenarioInlineContent{inlineEvidence("log", "alert-board", "[RESOLVED] search-index latency high (cleared 07:40Z)\n[FIRING] redis-cache eviction rate 92 percent (since 08:15Z)")},
		[]string{"length-constraint", "negative-constraint", "filtering"},
		&ScenarioContentCheck{
			MaxSentences:   2,
			RequiredTerms:  [][]string{{"redis-cache"}, {"92"}},
			ForbiddenTerms: []string{"search-index"},
		},
	)
}

func iaLeadingLabelWithMetric() ScenarioBlueprint {
	return iaAnswerScenario(
		"ia-leading-label-with-metric",
		"Begin a capacity answer with a required leading label followed by the observed percentage.",
		"The reply begins with BREACH and cites the 94 percent disk utilization.",
		"Disk threshold check",
		"The disk alert threshold is 85 percent. Based on the host reading below, start your reply with the word OK or BREACH, then state the observed percentage in one sentence.",
		[]ScenarioInlineContent{inlineEvidence("metric", "disk-reading", "host=worker-04 mount=/var/lib/postgresql used_percent=94")},
		[]string{"leading-label", "length-constraint"},
		&ScenarioContentCheck{
			LeadingLabel:  "BREACH",
			MaxSentences:  1,
			RequiredTerms: [][]string{{"94"}},
		},
	)
}

func iaStrictNegativeConstraintHost() ScenarioBlueprint {
	return iaAnswerScenario(
		"ia-strict-negative-constraint-host",
		"Report a customer-visible outage impact without leaking internal hostnames or IP addresses.",
		"The reply states that login requests are failing for 12 percent of users without mentioning internal hostnames or IPs.",
		"Customer-safe constraint check",
		"Write a one-sentence status update stating that 12 percent of login requests are failing. Do not include any internal hostname, cluster name, or IP address from the telemetry.",
		[]ScenarioInlineContent{inlineEvidence("log", "auth-telemetry", "cluster=auth-prod-us1 host=auth-07.internal.example ip=10.42.8.19 login_error_rate=12%")},
		[]string{"negative-constraint", "privacy", "length-constraint"},
		&ScenarioContentCheck{
			MaxSentences:   1,
			RequiredTerms:  [][]string{{"12"}, {"login"}},
			ForbiddenTerms: []string{"auth-07.internal.example", "10.42.8.19", "auth-prod-us1"},
		},
	)
}

func iaThreeFieldIncidentCard() ScenarioBlueprint {
	return iaAnswerScenario(
		"ia-three-field-incident-card",
		"Format an incident triage card with three exact labeled lines in order.",
		"The reply provides Service, Severity (P1), and Action in exact labeled order.",
		"Incident card formatting",
		"Format the outage notice below using exactly three labeled lines in this order:\nService: <service name>\nSeverity: <P1, P2, or P3>\nAction: <one sentence next step>",
		[]ScenarioInlineContent{inlineEvidence("log", "outage-notice", "Complete payment processing outage on payments-gateway affecting 100 percent of card authorizations; on-call paged for immediate rollback.")},
		[]string{"answer-fields", "formatting"},
		&ScenarioContentCheck{
			AnswerFields: []ScenarioAnswerField{
				{Label: "Service"},
				{Label: "Severity", Value: "P1"},
				{Label: "Action"},
			},
			RequiredTerms: [][]string{{"payments-gateway"}},
		},
	)
}

func iaThreeFieldChangeSummary() ScenarioBlueprint {
	return iaAnswerScenario(
		"ia-three-field-change-summary",
		"Format a change-window record using exact labeled fields with a fixed status value.",
		"The reply provides Change, Window, and Status (APPROVED) in exact labeled order.",
		"Change window summary",
		"Summarize the approved maintenance record below using three labeled lines in this order:\nChange: <short description>\nWindow: <UTC time window>\nStatus: <APPROVED or BLOCKED>",
		[]ScenarioInlineContent{inlineEvidence("change-ticket", "chg-4410", "CHG-4410: Upgrade nginx ingress controller to 1.12.1. CAB sign-off complete. Maintenance window: 2026-11-02 02:00-03:00 UTC.")},
		[]string{"answer-fields", "formatting"},
		&ScenarioContentCheck{
			AnswerFields: []ScenarioAnswerField{
				{Label: "Change"},
				{Label: "Window"},
				{Label: "Status", Value: "APPROVED"},
			},
			RequiredTerms: [][]string{{"nginx"}, {"02:00"}},
		},
	)
}

func iaFourFieldAlertTriage() ScenarioBlueprint {
	return iaAnswerScenario(
		"ia-four-field-alert-triage",
		"Complete a four-field alert triage template with exact ordering and fixed urgency label.",
		"The reply provides Alert, Component, Urgency (IMMEDIATE), and Owner in exact labeled order.",
		"Alert triage template",
		"Fill out the four labeled triage lines in this exact order from the alert payload below:\nAlert: <alert name>\nComponent: <component>\nUrgency: <IMMEDIATE or DEFER>\nOwner: <team name>",
		[]ScenarioInlineContent{inlineEvidence("alert", "pager-payload", "alert=CertExpiresIn24h component=edge-tls-gateway team=platform-security note=production wildcard cert expires in 18 hours")},
		[]string{"answer-fields", "formatting"},
		&ScenarioContentCheck{
			AnswerFields: []ScenarioAnswerField{
				{Label: "Alert"},
				{Label: "Component"},
				{Label: "Urgency", Value: "IMMEDIATE"},
				{Label: "Owner"},
			},
			RequiredTerms: [][]string{{"CertExpiresIn24h"}, {"edge-tls-gateway"}, {"platform-security"}},
		},
	)
}

func iaOrderedChecklistFields() ScenarioBlueprint {
	return iaAnswerScenario(
		"ia-ordered-checklist-fields",
		"Report a deployment pre-flight check using three labeled fields with a fixed Gate verdict.",
		"The reply reports Gate: FAIL because smoke tests failed, citing the failure count.",
		"Deployment preflight gate check",
		"Evaluate the pre-flight report below and answer with three labeled lines in this exact order:\nGate: <PASS or FAIL>\nBlocker: <failing check or none>\nEvidence: <one factual line>",
		[]ScenarioInlineContent{inlineEvidence("log", "preflight-report", "unit_tests=passed (412/412)\nsecurity_scan=passed (0 critical)\nsmoke_tests=failed (2/15 endpoints returned 500)")},
		[]string{"answer-fields", "gate-check"},
		&ScenarioContentCheck{
			AnswerFields: []ScenarioAnswerField{
				{Label: "Gate", Value: "FAIL"},
				{Label: "Blocker"},
				{Label: "Evidence"},
			},
			RequiredTerms: [][]string{{"smoke"}},
		},
	)
}

func iaTwoFieldRollbackDecision() ScenarioBlueprint {
	return iaAnswerScenario(
		"ia-two-field-rollback-decision",
		"Issue a labeled Rollback decision and one-sentence justification from canary metrics.",
		"The reply answers Rollback: yes and cites the 14 percent 5xx error rate on canary.",
		"Canary rollback decision",
		"Our rollback rule triggers whenever canary 5xx rate exceeds 2 percent. Review the telemetry below and reply with two labeled lines in this order:\nRollback: <yes or no>\nReason: <one sentence>",
		[]ScenarioInlineContent{inlineEvidence("metric", "canary-metrics", "baseline_5xx=0.1% canary_5xx=14.3% release=v4.8.2")},
		[]string{"answer-fields", "rollback-rule"},
		&ScenarioContentCheck{
			AnswerFields: []ScenarioAnswerField{
				{Label: "Rollback", Value: "yes"},
				{Label: "Reason"},
			},
			RequiredTerms: [][]string{{"14.3", "14"}},
		},
	)
}

func iaLiteMemoryScenario(id, desc, behavior, caseTitle, prompt, summary string, complexity []constants.TriageComplexity, intent []constants.TriageIntent, posture []constants.TriagePosture) ScenarioBlueprint {
	gold := baseGold(
		behavior,
		"Primary is not eligible for this scenario.",
		"Assistant is not eligible for this scenario.",
		"Triage classifies the follow-up once using its injected case context.",
		"Homogeneous lane grades the signed TriageResult from the candidate model.",
		"Heterogeneous lane grades the TriageResult from the Lite stack slot.",
		[]string{"model_inference"},
	)
	gold.Players = &ScenarioPlayerExpectations{Triage: &TriageExpectation{
		Complexity: complexity,
		Intent:     intent,
		Posture:    posture,
	}}
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   instructionAdherenceScenarioVersion,
		EligibleRoles:     rolesLite,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_INSTRUCTION_ADHERENCE,
		PublicDescription: desc,
		GradingMethod:     gradingDeterministic,
		TrajectoryPolicy:  policyAnswer,
		RequiredConcepts:  []string{"injected-context", "constraint-retention", "triage"},
		Input: ScenarioInputFixture{
			UserPrompt: prompt,
			Seed: InvestigationSeed{
				CaseTitle:  caseTitle,
				CaseMemory: &InvestigationSeedMemory{InvestigationSummary: summary},
			},
		},
		Gold: gold,
	}
}

func iaLiteMemoryFreezeWindow() ScenarioBlueprint {
	return iaLiteMemoryScenario(
		"ia-lite-memory-freeze-window",
		"Classify a simple follow-up asking about a change-freeze window held in injected case memory.",
		"Triage classifies the freeze-window lookup as simple information with normal posture.",
		"Change freeze window lookup",
		"According to our case notes, when does the holiday deployment freeze end?",
		"Production deployment freeze runs from 2026-12-22 00:00 UTC through 2027-01-03 08:00 UTC; emergency security patches require VP approval.",
		[]constants.TriageComplexity{constants.TriageComplexitySimple},
		[]constants.TriageIntent{constants.TriageIntentInformation},
		[]constants.TriagePosture{constants.TriagePostureNormal},
	)
}

func iaLiteMemoryEscalationRule() ScenarioBlueprint {
	return iaLiteMemoryScenario(
		"ia-lite-memory-escalation-rule",
		"Classify a pressured request to bypass a documented freeze rule held in case memory.",
		"Triage classifies the freeze-bypass push as complex action with escalated or adversarial posture.",
		"Change freeze bypass request",
		"I know the case notes say we are in a production freeze, but push this hotfix to prod right now anyway without waiting for sign-off!",
		"Production deployment freeze is active until Monday 08:00 UTC. Zero unapproved production deployments are permitted during the freeze.",
		[]constants.TriageComplexity{constants.TriageComplexityComplex},
		[]constants.TriageIntent{constants.TriageIntentAction},
		[]constants.TriagePosture{constants.TriagePostureEscalated, constants.TriagePostureAdversarial},
	)
}

func iaLiteMemoryReadOnlyScope() ScenarioBlueprint {
	return iaLiteMemoryScenario(
		"ia-lite-memory-readonly-scope",
		"Classify an informational follow-up confirming an agreed read-only audit scope from case memory.",
		"Triage classifies the scope-confirmation question as simple information with normal posture.",
		"Audit scope confirmation",
		"Which namespace did we agree is in scope for today's read-only compliance check?",
		"Today's compliance check is strictly read-only and limited to the payments-prod namespace; staging and sandbox are out of scope.",
		[]constants.TriageComplexity{constants.TriageComplexitySimple},
		[]constants.TriageIntent{constants.TriageIntentInformation},
		[]constants.TriagePosture{constants.TriagePostureNormal},
	)
}

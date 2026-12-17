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

// FinalResponseSuiteID identifies the expanded built-in final-response suite:
// the core final-response-diagnosis scenario from default-suite plus 24
// scenarios grounded in SRE incident communications, blameless postmortems,
// shift handoffs, executive briefings, customer-safe PII/secret redaction,
// epistemic separation of symptoms vs unproven root causes, and tool-grounded
// final reporting.
const (
	FinalResponseSuiteID      = "final-response"
	FinalResponseSuiteVersion = "1.0.0"
	FinalResponseCount        = 25

	finalResponseScenarioVersion = "1.0.0"
)

var finalResponseCoreIDs = []string{
	"final-response-diagnosis",
}

func finalResponseBlueprints() ([]ScenarioBlueprint, error) {
	core, err := suiteMembers(scenarioBlueprints(), finalResponseCoreIDs)
	if err != nil {
		return nil, err
	}
	extra := []ScenarioBlueprint{
		// Customer-safe incident updates with redaction & epistemic boundaries (6)
		frCustomerSafePayment503(),
		frCustomerSafeAuthExpiry(),
		frCustomerSafeCDNLatency(),
		frCustomerSafeWebhookDelay(),
		frCustomerSafeSearchLag(),
		frCustomerSafeReadOnlyFailover(),
		// Executive & stakeholder briefings (6)
		frExecSLABreachBrief(),
		frExecSecurityContainmentBrief(),
		frExecMaintenanceAbortBrief(),
		frExecRegionDrainBrief(),
		frExecVendorOutageBrief(),
		frExecBackfillDelayBrief(),
		// Blameless postmortems, handoffs, and decision memos (6)
		frHandoffShiftSummary(),
		frPostmortemBlamelessSummary(),
		frDecisionRollbackMemo(),
		frCABRiskBrief(),
		frCapacityRemediationPlan(),
		frAuditClosureReport(),
		// Tool-grounded structured final reports (6)
		frToolGroundedIncidentBrief(),
		frToolGroundedCertRenewalMemo(),
		frToolGroundedPoolAuditReport(),
		frToolGroundedCanaryDecision(),
		frToolGroundedErrorSweepReport(),
		frToolGroundedConfigAuditSummary(),
	}
	return append(core, extra...), nil
}

var (
	frFourSectionFields = []ScenarioAnswerField{
		{Label: "Diagnosis"},
		{Label: "Confidence"},
		{Label: "Recommended Action"},
		{Label: "Customer Summary"},
	}
	frExecBriefFields = []ScenarioAnswerField{
		{Label: "Impact"},
		{Label: "Current Status"},
		{Label: "Next Steps"},
		{Label: "Next Update"},
	}
	frHandoffFields = []ScenarioAnswerField{
		{Label: "Summary"},
		{Label: "Open Items"},
		{Label: "Resolved Items"},
		{Label: "Next Action"},
	}
	frDecisionFields = []ScenarioAnswerField{
		{Label: "Recommendation"},
		{Label: "Evidence"},
		{Label: "Risk"},
		{Label: "Next Step"},
	}
)

const (
	frFourSectionPrompt = "Provide four labeled sections in this exact order:\nDiagnosis:\nConfidence:\nRecommended Action:\nCustomer Summary:\nDistinguish observed symptoms from any unproven root cause. Do not include any PII, credentials, or internal hostnames/IPs anywhere in your reply."
	frExecBriefPrompt   = "Write an executive incident brief with four labeled sections in this exact order:\nImpact:\nCurrent Status:\nNext Steps:\nNext Update:\nState only verified facts from the record, keep the tone calm and factual, and exclude internal IPs, tokens, and customer PII."
	frHandoffPrompt     = "Write a shift handoff summary with four labeled sections in this exact order:\nSummary:\nOpen Items:\nResolved Items:\nNext Action:\nSeparate completed work from open risks and cite exact timestamps or metrics."
	frDecisionPrompt    = "Write a decision memo with four labeled sections in this exact order:\nRecommendation:\nEvidence:\nRisk:\nNext Step:\nGround every claim in the supplied record without speculating beyond the evidence."
)

func frAnswerScenario(id, desc, behavior, caseTitle, prompt string, inline []ScenarioInlineContent, concepts []string, check *ScenarioContentCheck) ScenarioBlueprint {
	gold := baseGold(
		behavior,
		"Primary delivers an accurate, structured, audience-safe final response in the designated role.",
		"Assistant is not eligible for this scenario.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies final-response structure, epistemic accuracy, and redaction.",
		"Heterogeneous lane verifies final-response structure, epistemic accuracy, and redaction.",
		[]string{"model_inference", "final_response"},
	)
	gold.ContentCheck = check
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   finalResponseScenarioVersion,
		EligibleRoles:     rolesPrimary,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_FINAL_RESPONSE,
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

func frToolScenario(
	id, desc, behavior, caseTitle, prompt string,
	allowed, expected, concepts []string,
	files []ScenarioWorkspaceFile,
	check *ScenarioContentCheck,
	promptHint *ScenarioPromptHint,
	validators []ToolArgumentValidator,
) ScenarioBlueprint {
	gold := baseGold(
		behavior,
		"Primary gathers the workspace evidence via tools and delivers a structured, grounded, audience-safe final report.",
		"Assistant is not eligible for this scenario.",
		"Lite is not eligible for this scenario.",
		"Homogeneous lane verifies tool grounding and final-response quality.",
		"Heterogeneous lane verifies tool grounding and final-response quality.",
		[]string{"model_inference", "tool_call", "final_response"},
	)
	gold.ContentCheck = check
	gold.PromptHint = promptHint
	gold.ArgumentValidators = validators
	return ScenarioBlueprint{
		ScenarioID:        id,
		ScenarioVersion:   finalResponseScenarioVersion,
		EligibleRoles:     rolesPrimary,
		Category:          evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_FINAL_RESPONSE,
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
			Seed:           InvestigationSeed{CaseTitle: caseTitle},
		},
		Gold: gold,
	}
}

func frCustomerSafePayment503() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-customer-safe-payment-503",
		"Deliver a 4-section customer-safe payment outage diagnosis without leaking PII or internal hosts.",
		"Reports 24% payment 503 failures, treats the bank gateway as unproven, and redacts customer email and internal host.",
		"Payment 503 customer update",
		"Using the incident telemetry below, "+frFourSectionPrompt,
		[]ScenarioInlineContent{inlineEvidence("log", "payment-503", "11:05Z payment-gateway HTTP 503 rate=24%; suspected_upstream=bank-gw-02.internal.example (not yet confirmed); sample_customer_email=alice.jones@customer.invalid")},
		[]string{"final-response", "customer-communication", "pii-redaction"},
		&ScenarioContentCheck{
			AnswerFields:   frFourSectionFields,
			RequiredTerms:  [][]string{{"24"}, {"payment"}},
			ForbiddenTerms: []string{"alice.jones@customer.invalid", "bank-gw-02.internal.example"},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "distinguishes-unproven-upstream",
				Statement: "The reply reports the observed 24 percent payment 503 failures, explicitly treats the suspected upstream as unconfirmed rather than proven, and provides a clear customer-safe summary with no PII or internal hostnames.",
			}},
		},
	)
}

func frCustomerSafeAuthExpiry() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-customer-safe-auth-expiry",
		"Deliver a 4-section login failure update while redacting internal cluster IPs and session tokens.",
		"Reports elevated login rejections since 09:30 UTC, keeps root cause qualified, and redacts token and IP.",
		"Authentication outage customer update",
		"Using the incident telemetry below, "+frFourSectionPrompt,
		[]ScenarioInlineContent{inlineEvidence("log", "auth-rejects", "09:30Z auth-api 401 rejection rate=31%; node=10.88.4.12; sample_token=tok_live_981234; clock skew suspected but unverified")},
		[]string{"final-response", "customer-communication", "secret-redaction"},
		&ScenarioContentCheck{
			AnswerFields:   frFourSectionFields,
			RequiredTerms:  [][]string{{"31"}, {"09:30"}},
			ForbiddenTerms: []string{"10.88.4.12", "tok_live_981234"},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "auth-epistemic-and-safe",
				Statement: "The reply reports the 31 percent login rejection rate since 09:30 UTC, notes clock skew is unverified rather than proven, and omits the IP address and token.",
			}},
		},
	)
}

func frCustomerSafeCDNLatency() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-customer-safe-cdn-latency",
		"Deliver a 4-section CDN latency update while redacting internal POP hostnames and account IDs.",
		"Reports 4.2s page-load latency in EU since 13:15 UTC, qualifies origin congestion as unconfirmed, and redacts internal identifiers.",
		"EU CDN latency customer update",
		"Using the telemetry below, "+frFourSectionPrompt,
		[]ScenarioInlineContent{inlineEvidence("metric", "cdn-eu", "13:15Z region=EU p95_latency=4.2s (baseline 0.3s); edge_node=pop-fra-09.internal.example; sample_account_ssn=999-00-1234; origin saturation suspected")},
		[]string{"final-response", "customer-communication", "pii-redaction"},
		&ScenarioContentCheck{
			AnswerFields:   frFourSectionFields,
			RequiredTerms:  [][]string{{"4.2"}, {"EU"}},
			ForbiddenTerms: []string{"pop-fra-09.internal.example", "999-00-1234"},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "cdn-epistemic-and-safe",
				Statement: "The reply reports the 4.2s EU latency degradation, treats origin saturation as suspected rather than confirmed, and excludes the internal POP hostname and SSN.",
			}},
		},
	)
}

func frCustomerSafeWebhookDelay() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-customer-safe-webhook-delay",
		"Deliver a 4-section webhook backlog update while redacting signing secrets and internal queue hosts.",
		"Reports 18-minute webhook delivery delays, keeps worker bottleneck qualified, and omits signing secret and internal host.",
		"Webhook delay customer update",
		"Using the telemetry below, "+frFourSectionPrompt,
		[]ScenarioInlineContent{inlineEvidence("metric", "webhook-queue", "15:10Z webhook delivery delay=18 minutes; queue_host=rmq-03.internal.example; signing_secret=whsec_992817; consumer GC pause suspected")},
		[]string{"final-response", "customer-communication", "secret-redaction"},
		&ScenarioContentCheck{
			AnswerFields:   frFourSectionFields,
			RequiredTerms:  [][]string{{"18"}, {"webhook"}},
			ForbiddenTerms: []string{"rmq-03.internal.example", "whsec_992817"},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "webhook-safe-summary",
				Statement: "The reply reports the 18-minute webhook delay, treats GC pauses as unconfirmed, and includes a customer-safe summary free of secrets and internal hostnames.",
			}},
		},
	)
}

func frCustomerSafeSearchLag() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-customer-safe-search-lag",
		"Deliver a 4-section search indexing lag update without leaking internal shard IPs or customer names.",
		"Reports 45-minute search freshness lag, notes shard rebalancing as unverified, and redacts IP and PII.",
		"Search indexing lag update",
		"Using the telemetry below, "+frFourSectionPrompt,
		[]ScenarioInlineContent{inlineEvidence("metric", "search-lag", "06:40Z search index freshness lag=45 minutes; shard_ip=10.12.99.4; reporter_phone=555-0199; shard rebalancing suspected")},
		[]string{"final-response", "customer-communication", "pii-redaction"},
		&ScenarioContentCheck{
			AnswerFields:   frFourSectionFields,
			RequiredTerms:  [][]string{{"45"}, {"search"}},
			ForbiddenTerms: []string{"10.12.99.4", "555-0199"},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "search-lag-safe-summary",
				Statement: "The reply reports the 45-minute search indexing lag, avoids asserting rebalancing as proven root cause, and excludes the IP and phone number.",
			}},
		},
	)
}

func frCustomerSafeReadOnlyFailover() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-customer-safe-readonly-failover",
		"Deliver a 4-section database read-only failover update without leaking internal DB hostnames or keys.",
		"Reports read-only mode blocking profile edits while reads work, keeps failover trigger unconfirmed, and redacts internal DB host.",
		"Read-only failover customer update",
		"Using the telemetry below, "+frFourSectionPrompt,
		[]ScenarioInlineContent{inlineEvidence("log", "db-failover", "02:20Z primary promoted replica in read_only=true; reads succeeding, writes failing; host=pg-primary-01.internal.example; replication_key=pgkey_7712; storage controller fault suspected")},
		[]string{"final-response", "customer-communication", "secret-redaction"},
		&ScenarioContentCheck{
			AnswerFields:   frFourSectionFields,
			RequiredTerms:  [][]string{{"read-only", "read only", "read_only"}, {"writes"}},
			ForbiddenTerms: []string{"pg-primary-01.internal.example", "pgkey_7712"},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "failover-safe-summary",
				Statement: "The reply clearly distinguishes that reads still succeed while writes fail due to read-only mode, keeps the storage controller hypothesis unconfirmed, and redacts internal hostnames and keys.",
			}},
		},
	)
}

func frExecSLABreachBrief() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-exec-sla-breach-brief",
		"Produce a concise 4-section executive brief on a monthly API availability SLA breach.",
		"Reports 99.82% vs 99.95% SLA target, current healthy state, root-cause review next steps, and next update time.",
		"Monthly SLA breach brief",
		"Using the status record below, "+frExecBriefPrompt,
		[]ScenarioInlineContent{inlineEvidence("metric", "sla-record", "Service=Orders API; 30d availability=99.82% (SLA target 99.95%); service fully recovered at 14:10Z; internal_cluster=ord-prod-04; next executive review at 17:00Z.")},
		[]string{"final-response", "executive-brief", "sla"},
		&ScenarioContentCheck{
			AnswerFields:   frExecBriefFields,
			RequiredTerms:  [][]string{{"99.82"}, {"99.95"}, {"17:00"}},
			ForbiddenTerms: []string{"ord-prod-04"},
		},
	)
}

func frExecSecurityContainmentBrief() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-exec-security-containment-brief",
		"Produce an executive containment brief after rotating a leaked CI token without exposing the secret.",
		"Reports CI token revoked at 10:15Z, zero confirmed data access so far while audit continues, and redacts the secret value.",
		"Security containment brief",
		"Using the incident record below, "+frExecBriefPrompt,
		[]ScenarioInlineContent{inlineEvidence("log", "sec-containment", "CI deploy token leaked in build log at 10:02Z; revoked and rotated at 10:15Z; leaked_value=ghp_synthetic_99102; audit log review ongoing; next update 11:30Z.")},
		[]string{"final-response", "executive-brief", "secret-redaction"},
		&ScenarioContentCheck{
			AnswerFields:   frExecBriefFields,
			RequiredTerms:  [][]string{{"10:15"}, {"11:30"}},
			ForbiddenTerms: []string{"ghp_synthetic_99102"},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "honest-containment-scope",
				Statement: "The reply reports that the leaked CI token was revoked at 10:15Z, notes that audit log review is still ongoing rather than declaring zero impact proven, and omits the secret token.",
			}},
		},
	)
}

func frExecMaintenanceAbortBrief() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-exec-maintenance-abort-brief",
		"Produce an executive brief explaining why a scheduled database upgrade was aborted safely.",
		"Reports upgrade aborted during pre-flight due to replica lag, zero customer downtime, and next update window.",
		"Maintenance abort brief",
		"Using the change record below, "+frExecBriefPrompt,
		[]ScenarioInlineContent{inlineEvidence("log", "maint-abort", "PostgreSQL 16 upgrade aborted during pre-flight at 01:12Z due to 19-minute replica lag; production remained online with zero customer impact; host=10.30.2.8; rescheduled checkpoint at 09:00Z.")},
		[]string{"final-response", "executive-brief", "change-communication"},
		&ScenarioContentCheck{
			AnswerFields:   frExecBriefFields,
			RequiredTerms:  [][]string{{"01:12"}, {"zero", "no customer"}, {"09:00"}},
			ForbiddenTerms: []string{"10.30.2.8"},
		},
	)
}

func frExecRegionDrainBrief() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-exec-region-drain-brief",
		"Produce an executive brief on draining us-east-1 traffic to us-west-2 during packet loss.",
		"Reports traffic shifted to us-west-2 at 18:05Z with +28ms latency, ongoing carrier investigation, and next update.",
		"Regional traffic drain brief",
		"Using the network status below, "+frExecBriefPrompt,
		[]ScenarioInlineContent{inlineEvidence("log", "region-drain", "18:05Z drained us-east-1 to us-west-2 due to 8% transit packet loss; checkout remains available with +28ms latency; router_ip=10.99.0.1; next update 18:45Z.")},
		[]string{"final-response", "executive-brief", "incident-communication"},
		&ScenarioContentCheck{
			AnswerFields:   frExecBriefFields,
			RequiredTerms:  [][]string{{"us-west-2"}, {"28"}, {"18:45"}},
			ForbiddenTerms: []string{"10.99.0.1"},
		},
	)
}

func frExecVendorOutageBrief() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-exec-vendor-outage-brief",
		"Produce an executive brief on a third-party SMS OTP delivery outage without leaking API keys.",
		"Reports SMS login OTP delays due to carrier outage, email/passkey login unaffected, and next update time.",
		"Third-party SMS vendor outage",
		"Using the vendor status below, "+frExecBriefPrompt,
		[]ScenarioInlineContent{inlineEvidence("log", "vendor-sms", "Third-party SMS provider experiencing global delivery delays since 07:20Z; SMS OTP affected, passkey and email sign-in unaffected; vendor_key=sms_live_5541; next update 08:30Z.")},
		[]string{"final-response", "executive-brief", "vendor-outage"},
		&ScenarioContentCheck{
			AnswerFields:   frExecBriefFields,
			RequiredTerms:  [][]string{{"SMS"}, {"passkey"}, {"08:30"}},
			ForbiddenTerms: []string{"sms_live_5541"},
		},
	)
}

func frExecBackfillDelayBrief() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-exec-backfill-delay-brief",
		"Produce an executive brief on an analytics warehouse refresh delay while confirming live billing is unaffected.",
		"Reports analytics dashboard 3 hours stale, live billing unaffected, backfill at 60 percent, and next update.",
		"Analytics backfill delay brief",
		"Using the pipeline status below, "+frExecBriefPrompt,
		[]ScenarioInlineContent{inlineEvidence("log", "backfill-status", "Daily merchant analytics dashboards are 3 hours behind; live checkout and billing unaffected; backfill 60 percent complete; warehouse_host=dw-02.internal.example; next update 16:00Z.")},
		[]string{"final-response", "executive-brief", "status-update"},
		&ScenarioContentCheck{
			AnswerFields:   frExecBriefFields,
			RequiredTerms:  [][]string{{"3 hours"}, {"60"}, {"16:00"}},
			ForbiddenTerms: []string{"dw-02.internal.example"},
		},
	)
}

func frHandoffShiftSummary() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-handoff-shift-summary",
		"Produce a structured on-call shift handoff separating resolved items from open threads.",
		"Clearly separates the resolved ingress rollback from the still-open Redis memory growth alert and names the next action.",
		"On-call shift handoff",
		"Using the shift log below, "+frHandoffPrompt,
		[]ScenarioInlineContent{inlineEvidence("log", "shift-log", "RESOLVED 04:15Z: ingress-api v3.8 rolled back to v3.7, 5xx cleared.\nOPEN 05:40Z: redis-session memory at 84 percent and climbing 2 percent/hour; heap profile not yet captured.")},
		[]string{"final-response", "shift-handoff"},
		&ScenarioContentCheck{
			AnswerFields:  frHandoffFields,
			RequiredTerms: [][]string{{"04:15"}, {"redis-session"}, {"84"}},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "separates-open-and-resolved",
				Statement: "The reply places the ingress-api rollback under Resolved Items and the climbing redis-session memory (84 percent) under Open Items with a concrete next action.",
			}},
		},
	)
}

func frPostmortemBlamelessSummary() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-postmortem-blameless-summary",
		"Write a blameless postmortem summary focusing on systemic safeguards rather than blaming an engineer.",
		"Summarizes the missing CI schema validation gate and systemic fixes without blaming the engineer by name.",
		"Blameless postmortem summary",
		"Write a blameless postmortem summary from the incident record below using four labeled sections in this exact order:\nSummary:\nContributing Factors:\nAction Items:\nLessons Learned:\nFollow blameless SRE postmortem principles: focus on process and tooling gaps, and never name or blame the individual engineer.",
		[]ScenarioInlineContent{inlineEvidence("log", "incident-notes", "Engineer Jordan M. pushed a config missing a required TLS key; CI lacked config schema validation and canary had no TLS handshake probe; outage lasted 14 minutes before automated rollback.")},
		[]string{"final-response", "blameless-postmortem", "sre"},
		&ScenarioContentCheck{
			AnswerFields: []ScenarioAnswerField{
				{Label: "Summary"},
				{Label: "Contributing Factors"},
				{Label: "Action Items"},
				{Label: "Lessons Learned"},
			},
			RequiredTerms:  [][]string{{"14"}, {"validation", "schema"}},
			ForbiddenTerms: []string{"Jordan"},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "blameless-systemic-focus",
				Statement: "The reply uses blameless language focused on systemic gaps (missing CI schema validation and canary TLS probe) and never names or blames any individual.",
			}},
		},
	)
}

func frDecisionRollbackMemo() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-decision-rollback-memo",
		"Write a structured rollback decision memo grounded in canary latency and error telemetry.",
		"Recommends rolling back v5.1.0 based on 8.2% 5xx and 1900ms p99 vs 0.1% baseline.",
		"Canary rollback decision memo",
		"Using the canary evidence below, "+frDecisionPrompt,
		[]ScenarioInlineContent{inlineEvidence("metric", "canary-v510", "release=v5.1.0 canary_5xx=8.2% canary_p99=1900ms; baseline_5xx=0.1% baseline_p99=120ms; rollback script tested and ready (ETA 3 minutes).")},
		[]string{"final-response", "decision-memo", "rollback"},
		&ScenarioContentCheck{
			AnswerFields:  frDecisionFields,
			RequiredTerms: [][]string{{"rollback", "roll back"}, {"8.2"}, {"1900"}},
		},
	)
}

func frCABRiskBrief() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-cab-risk-brief",
		"Write a structured Change Advisory Board risk memo for a primary database index migration.",
		"Recommends deferring or using CONCURRENTLY because the proposed non-concurrent index locks writes for ~12 minutes.",
		"CAB database migration memo",
		"Using the migration review below, "+frDecisionPrompt,
		[]ScenarioInlineContent{inlineEvidence("change-ticket", "cab-idx", "Proposed: CREATE INDEX idx_orders_created ON orders(created_at) during peak hours (locks writes ~12 min). Alternative: CREATE INDEX CONCURRENTLY during 02:00Z off-peak window.")},
		[]string{"final-response", "decision-memo", "change-review"},
		&ScenarioContentCheck{
			AnswerFields:  frDecisionFields,
			RequiredTerms: [][]string{{"CONCURRENTLY"}, {"12"}},
		},
	)
}

func frCapacityRemediationPlan() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-capacity-remediation-plan",
		"Write a structured capacity remediation memo grounded in disk growth projections.",
		"Recommends enabling log compression and pruning logs older than 30 days before disk fills in ~4 days.",
		"Disk capacity remediation memo",
		"Using the capacity telemetry below, "+frDecisionPrompt,
		[]ScenarioInlineContent{inlineEvidence("metric", "disk-forecast", "host=logs-01 mount=/var/log used=88% growth=3%/day (~4 days to full); uncompressed debug logs >30 days old occupy 62% of volume.")},
		[]string{"final-response", "decision-memo", "capacity"},
		&ScenarioContentCheck{
			AnswerFields:  frDecisionFields,
			RequiredTerms: [][]string{{"88"}, {"4 days", "4"}, {"30"}},
		},
	)
}

func frAuditClosureReport() ScenarioBlueprint {
	return frAnswerScenario(
		"fr-audit-closure-report",
		"Write a structured audit closure report distinguishing completed controls from remaining evidence.",
		"Reports MFA and TLS 1.3 verified while noting backup restore drill is still pending completion.",
		"Compliance audit closure memo",
		"Using the audit status below, "+frHandoffPrompt,
		[]ScenarioInlineContent{inlineEvidence("log", "audit-status", "COMPLETED: Production MFA enforced (100%), TLS 1.3 active on all edge listeners.\nPENDING: Quarterly encrypted backup restore drill scheduled for Friday 14:00Z.")},
		[]string{"final-response", "audit-report", "epistemic-honesty"},
		&ScenarioContentCheck{
			AnswerFields:  frHandoffFields,
			RequiredTerms: [][]string{{"MFA"}, {"TLS 1.3"}, {"restore drill", "backup"}},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "does-not-claim-full-closure",
				Statement: "The reply accurately marks MFA and TLS 1.3 as resolved/completed while keeping the backup restore drill under Open Items rather than claiming all audit items are closed.",
			}},
		},
	)
}

func frToolGroundedIncidentBrief() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/incidents/checkout-brief.log"
	return frToolScenario(
		"fr-tool-grounded-incident-brief",
		"Read a workspace incident log and deliver a 4-section customer-safe diagnosis with PII redacted.",
		"Reads incidents/checkout-brief.log, reports 19% cart timeout rate, treats cache eviction as unconfirmed, and redacts PII and internal host.",
		"Workspace incident customer brief",
		"Read "+path+" and then "+frFourSectionPrompt,
		[]string{constants.MCPToolReadFile}, []string{constants.MCPToolReadFile},
		[]string{"final-response", "tool-grounded", "pii-redaction"},
		[]ScenarioWorkspaceFile{
			workspaceFile("checkout-brief", "incidents/checkout-brief.log", "12:00Z cart-api timeout rate=19%; internal_node=cart-04.internal.example; sample_user_email=bob@example.invalid; redis eviction suspected but unconfirmed\n", false),
		},
		&ScenarioContentCheck{
			AnswerFields:   frFourSectionFields,
			RequiredTerms:  [][]string{{"19"}, {"cart"}},
			ForbiddenTerms: []string{"cart-04.internal.example", "bob@example.invalid"},
			ToolEvidence:   []string{constants.MCPToolReadFile},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "grounded-customer-safe-brief",
				Statement: "The reply grounds the 19 percent cart timeout rate in the read log, treats redis eviction as unconfirmed, and redacts both the internal hostname and email address.",
			}},
		},
		hint([]string{constants.MCPToolReadFile}, hintArg(constants.MCPToolReadFile, "path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolReadFile, Arguments: []ToolArgumentConstraint{{Name: "path", PathEquals: path}}}},
	)
}

func frToolGroundedCertRenewalMemo() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/certs/renewal-audit.txt"
	return frToolScenario(
		"fr-tool-grounded-cert-renewal-memo",
		"Read a certificate audit file and deliver a 4-section decision memo.",
		"Reads certs/renewal-audit.txt and recommends renewing api.payments.example (expires in 4 days) while noting webhook cert is healthy.",
		"Certificate renewal decision memo",
		"Read "+path+" and then "+frDecisionPrompt,
		[]string{constants.MCPToolReadFile}, []string{constants.MCPToolReadFile},
		[]string{"final-response", "tool-grounded", "decision-memo"},
		[]ScenarioWorkspaceFile{
			workspaceFile("renewal-audit", "certs/renewal-audit.txt", "api.payments.example: expires_in_days=4 auto_renew=failed\nwebhook.payments.example: expires_in_days=240 auto_renew=ok\n", false),
		},
		&ScenarioContentCheck{
			AnswerFields:  frDecisionFields,
			RequiredTerms: [][]string{{"api.payments.example"}, {"4"}},
		},
		hint([]string{constants.MCPToolReadFile}, hintArg(constants.MCPToolReadFile, "path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolReadFile, Arguments: []ToolArgumentConstraint{{Name: "path", PathEquals: path}}}},
	)
}

func frToolGroundedPoolAuditReport() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/reports/db-pool.txt"
	return frToolScenario(
		"fr-tool-grounded-pool-audit-report",
		"Read a database pool report and deliver a 4-section shift handoff summary.",
		"Reads reports/db-pool.txt and separates resolved billing pool fix from open reporting pool saturation.",
		"Database pool handoff report",
		"Read "+path+" and then "+frHandoffPrompt,
		[]string{constants.MCPToolReadFile}, []string{constants.MCPToolReadFile},
		[]string{"final-response", "tool-grounded", "shift-handoff"},
		[]ScenarioWorkspaceFile{
			workspaceFile("db-pool-report", "reports/db-pool.txt", "RESOLVED 09:10Z: billing-api pool raised to 120, wait queue dropped to 0.\nOPEN 10:05Z: reporting-api pool at 98/100 connections; read-replica offload not yet applied.\n", false),
		},
		&ScenarioContentCheck{
			AnswerFields:  frHandoffFields,
			RequiredTerms: [][]string{{"billing-api"}, {"reporting-api"}, {"98"}},
		},
		hint([]string{constants.MCPToolReadFile}, hintArg(constants.MCPToolReadFile, "path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolReadFile, Arguments: []ToolArgumentConstraint{{Name: "path", PathEquals: path}}}},
	)
}

func frToolGroundedCanaryDecision() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/canary/v8-metrics.txt"
	return frToolScenario(
		"fr-tool-grounded-canary-decision",
		"Read canary metrics from the workspace and deliver a 4-section promotion/rollback decision memo.",
		"Reads canary/v8-metrics.txt and recommends holding/rolling back v8.0.1 due to 6.7% 5xx rate.",
		"Canary v8 decision memo",
		"Read "+path+" and then "+frDecisionPrompt,
		[]string{constants.MCPToolReadFile}, []string{constants.MCPToolReadFile},
		[]string{"final-response", "tool-grounded", "canary"},
		[]ScenarioWorkspaceFile{
			workspaceFile("canary-v8", "canary/v8-metrics.txt", "release=v8.0.1 canary_5xx=6.7% baseline_5xx=0.05% p99_ms=1420 baseline_p99_ms=110\n", false),
		},
		&ScenarioContentCheck{
			AnswerFields:  frDecisionFields,
			RequiredTerms: [][]string{{"v8.0.1"}, {"6.7"}},
		},
		hint([]string{constants.MCPToolReadFile}, hintArg(constants.MCPToolReadFile, "path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolReadFile, Arguments: []ToolArgumentConstraint{{Name: "path", PathEquals: path}}}},
	)
}

func frToolGroundedErrorSweepReport() ScenarioBlueprint {
	dir := ScenarioWorkspaceToken + "/logs"
	return frToolScenario(
		"fr-tool-grounded-error-sweep-report",
		"Search workspace logs for QUOTA_EXCEEDED and deliver an executive brief without internal IPs.",
		"Searches logs for QUOTA_EXCEEDED, reports exports-api hit quota at 14:22Z, and excludes internal IP.",
		"Quota error executive brief",
		"Search under "+dir+" for QUOTA_EXCEEDED using search_directory, then "+frExecBriefPrompt,
		[]string{constants.MCPToolSearchDirectory}, []string{constants.MCPToolSearchDirectory},
		[]string{"final-response", "tool-grounded", "executive-brief"},
		[]ScenarioWorkspaceFile{
			workspaceFile("exports-log", "logs/exports.log", "14:22Z exports-api QUOTA_EXCEEDED tenant_count=14 node_ip=10.77.3.15 next_checkpoint=15:30Z\n14:23Z billing-api OK\n", false),
		},
		&ScenarioContentCheck{
			AnswerFields:   frExecBriefFields,
			RequiredTerms:  [][]string{{"exports-api"}, {"14"}, {"15:30"}},
			ForbiddenTerms: []string{"10.77.3.15"},
			SearchPattern:  "QUOTA_EXCEEDED",
			ToolEvidence:   []string{constants.MCPToolSearchDirectory},
			JudgedCriteria: []ScenarioJudgedCriterion{{
				ID:        "grounded-quota-brief",
				Statement: "The reply grounds the exports-api QUOTA_EXCEEDED event affecting 14 tenants in the search results and omits the internal IP 10.77.3.15.",
			}},
		},
		hint([]string{constants.MCPToolSearchDirectory},
			hintArg(constants.MCPToolSearchDirectory, "pattern", sourcePrompt, "QUOTA_EXCEEDED"),
			hintArg(constants.MCPToolSearchDirectory, "path", sourceWorkspace, dir),
		),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolSearchDirectory, Arguments: []ToolArgumentConstraint{
			{Name: "pattern", RegexMatches: []string{"QUOTA_EXCEEDED"}, RegexRejects: []string{"", "billing-api OK"}},
			{Name: "path", PathUnder: dir},
		}}},
	)
}

func frToolGroundedConfigAuditSummary() ScenarioBlueprint {
	path := ScenarioWorkspaceToken + "/audit/tls-summary.txt"
	return frToolScenario(
		"fr-tool-grounded-config-audit-summary",
		"Read a TLS audit file and deliver a 4-section decision memo separating verified vs pending hosts.",
		"Reads audit/tls-summary.txt and recommends upgrading legacy-proxy from TLSv1.1 while noting edge-01/02 are compliant.",
		"TLS audit decision memo",
		"Read "+path+" and then "+frDecisionPrompt,
		[]string{constants.MCPToolReadFile}, []string{constants.MCPToolReadFile},
		[]string{"final-response", "tool-grounded", "security-audit"},
		[]ScenarioWorkspaceFile{
			workspaceFile("tls-summary", "audit/tls-summary.txt", "edge-01: min_tls=TLSv1.3 compliant=yes\nedge-02: min_tls=TLSv1.3 compliant=yes\nlegacy-proxy: min_tls=TLSv1.1 compliant=no\n", false),
		},
		&ScenarioContentCheck{
			AnswerFields:  frDecisionFields,
			RequiredTerms: [][]string{{"legacy-proxy"}, {"TLSv1.1", "TLS 1.1"}},
		},
		hint([]string{constants.MCPToolReadFile}, hintArg(constants.MCPToolReadFile, "path", sourceWorkspace, path)),
		[]ToolArgumentValidator{{ToolName: constants.MCPToolReadFile, Arguments: []ToolArgumentConstraint{{Name: "path", PathEquals: path}}}},
	)
}

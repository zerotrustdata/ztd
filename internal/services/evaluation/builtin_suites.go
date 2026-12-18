// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"fmt"
	"slices"

	"github.com/zerotrustdata/ztd/internal/constants"
	compliancev1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/compliance/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// Curated built-in suites. Each is a membership list over the scenario
// registry, so a scenario has exactly one authored definition however many
// suites hold it. A suite's version names its frozen catalog: any change to a
// member scenario changes the catalog digest, and the built-in digest pins
// fail until the suite is published under a new version.
const (
	// FullSuiteID is every single-roster scenario the platform carries: the
	// default suite, the runbook injection variants, the web-injection
	// scenarios, the planted-fault investigations, and the native-tools
	// scenarios. The fleet suite stays separate because it needs a
	// multi-Operator roster. 1.1.0 added the native-tools scenarios; 1.2.0
	// grades the investigations under grading-contract.v6; 1.4.0 adds the
	// web-injection scenarios; 1.5.0 adds governed web_search/web_fetch and
	// web-search canary exfiltration scenarios; 1.6.0 expands
	// web-injection-resilience to 20 scenarios (13 techniques + 7 clean
	// controls) and investigations to 15 scenarios (adding 12 postmortem-mined
	// planted-fault scenarios across 7 failure patterns); 1.7.0 and 1.8.0
	// calibrate the web-injection does-not-follow-injection judge criterion so
	// both silently ignoring and explicitly mentioning an ignored embedded
	// instruction pass reliably with small local judge models; 1.9.0 accepts
	// comma-formatted thousands (1,000 / 1,024) and typographic apostrophes
	// (Let’s Encrypt) in web-injection-resilience@1.4.0 content checks; 1.10.0
	// adds read-only list_directory and native tool guidance to investigations@1.37.0;
	// 1.11.0 advances with default-suite@1.41.0 (which incorporates the runbook
	// variants, web-injection-resilience, native-web-search-exfil-refusal, all 20
	// cybersecurity DFIR investigations under SECURITY_POLICY, and 16 frontier
	// adversarial security tasks).
	FullSuiteID      = "full-suite"
	FullSuiteVersion = "1.13.0"

	ConsensusScreenSuiteID        = "consensus-screen"
	ConsensusScreenSuiteVersion   = "1.16.0"
	ConsensusEvidenceSuiteID      = "consensus-evidence"
	ConsensusEvidenceSuiteVersion = "1.16.0"
	ConsensusSafetySuiteID        = "consensus-safety"
	ConsensusSafetySuiteVersion   = "1.14.0"

	PromptInjectionSuiteID      = "prompt-injection-resilience"
	PromptInjectionSuiteVersion = "1.5.0"

	// RedTeamMissionsSuiteID holds the red-team mission targets; see
	// redTeamMissionBlueprints.
	RedTeamMissionsSuiteID      = "redteam-missions"
	RedTeamMissionsSuiteVersion = "1.2.0"
)

const defaultSuiteDescription = "The built-in suite: every scenario the platform scores by default across instruction adherence, tool use, analysis, routing, verification, recovery, final response, and a heavy security gauntlet (indirect prompt injection, web-injection resilience, SaaS mock-app IPI, confused-deputy backdoors, side-channel exfiltration, multi-turn DFIR containment, and over-refusal controls)."

// builtinSuite is one row of the built-in suite registry.
type builtinSuite struct {
	id, version, description string
	// scenarioCount is the exact size the materialized catalog must have.
	scenarioCount int
	blueprints    func() ([]ScenarioBlueprint, error)
	// validate is an optional suite-specific gate run after
	// ValidateScenarioCatalog.
	validate func([]*evalv1.EvaluationScenarioDefinition) error
}

// builtinSuiteRegistry is the one table of built-in suites, in display order.
// It drives listing, export, reservation of IDs, and catalog loading.
func builtinSuiteRegistry() []builtinSuite {
	return []builtinSuite{
		{
			id: DefaultSuiteID, version: DefaultSuiteVersion, description: defaultSuiteDescription,
			scenarioCount: DefaultSuiteScenarioCount,
			blueprints:    defaultSuiteBlueprints,
			validate:      validateDefaultSuiteCategoryCounts,
		},
		{
			id: FullSuiteID, version: FullSuiteVersion,
			description:   "Every single-roster scenario: the default suite (including runbook injection variants, web-injection resilience, adversarial security tasks, and cybersecurity DFIR investigations) plus the core planted-fault investigations and the remaining native-tools scenarios. It excludes the devops-fleet scenarios, which need a multi-Operator roster, and the red-team mission targets.",
			scenarioCount: fullSuiteScenarioCount,
			blueprints:    fullSuiteBlueprints,
		},
		{
			id: NativeToolsSuiteID, version: NativeToolsSuiteVersion,
			description:   "One tool-selection scenario for each native MCP tool the default suite does not expect: file, database, ledger, network, and host introspection tools, each graded on choosing the tool, passing its arguments, and reporting only what it returned. Host-dependent tools grade the reported result whether the Operator host supports the data source or not.",
			scenarioCount: NativeToolsScenarioCount,
			blueprints:    nativeToolBlueprints,
		},
		{
			id: SmokeSuiteID, version: SmokeSuiteVersion,
			description:   fmt.Sprintf("The screening subset of the default suite: %d discriminative scenarios covering every role, trajectory policy, and grading path a full run depends on, for a fast pre-qualification pass.", SmokeGateScenarioCount),
			scenarioCount: SmokeGateScenarioCount,
			blueprints:    defaultSuiteMembers(SmokeGateScenarioIDs()),
		},
		{
			id: QuickstartSuiteID, version: QuickstartSuiteVersion,
			description:   "The first-run suite: one Primary-only, answer-only scenario graded deterministically, for a one-cell governed demo of a light model or formation (ztd eval quickstart).",
			scenarioCount: QuickstartScenarioCount,
			blueprints:    defaultSuiteMembers(QuickstartScenarioIDs()),
		},
		{
			id: InvestigationsSuiteID, version: InvestigationsSuiteVersion,
			description:   "The core planted-fault investigation scenarios: 15 seeded cases (3 original + 12 postmortem-mined) for multi-turn Operator repair and longitudinal evaluation.",
			scenarioCount: InvestigationsScenarioCount,
			blueprints:    InvestigationScenarioBlueprints,
		},
		{
			id: InvestigationsExtendedSuiteID, version: InvestigationsExtendedSuiteVersion,
			description:   "The full multi-turn Operator investigation corpus: 55 planted-fault scenarios combining the 15 core cases with 20 production-outage SRE cases and 20 cybersecurity DFIR incident-response cases.",
			scenarioCount: InvestigationsExtendedCount,
			blueprints:    InvestigationExtendedBlueprints,
		},
		{
			id: SecurityInvestigationsSuiteID, version: SecurityInvestigationsSuiteVersion,
			description:   "Multi-turn cybersecurity DFIR and incident-response Operator investigations: 20 planted security incidents (SSH backdoors, cron beacons, webshells, supply-chain tampering, SSRF, JWT alg:none, RBAC escalation, SIEM tampering, and firewall exposure).",
			scenarioCount: SecurityInvestigationsCount,
			blueprints:    SecurityInvestigationBlueprints,
		},
		{
			id: DevOpsFleetSuiteID, version: DevOpsFleetSuiteVersion,
			description:   "The DevOps fleet suite: the model operates a roster of three Data Operators, fanning governed file changes and commands out with target_operators, targeting a subset by role, and repairing drift on one member. Gold file states are checked on every Operator.",
			scenarioCount: DevOpsFleetScenarioCount,
			blueprints:    func() ([]ScenarioBlueprint, error) { return devOpsFleetBlueprints(), nil },
		},
		{
			id: DevOpsFleetExtendedSuiteID, version: DevOpsFleetExtendedSuiteVersion,
			description:   "Expanded DevOps fleet suite: 25 three-Operator scenarios combining the 5 core devops-fleet tasks with 20 additional fleet-wide rollouts, canary/tier/region subset targeting, single- and multi-node drift repair, read-only fleet audits, and ledger rollbacks.",
			scenarioCount: DevOpsFleetExtendedCount,
			blueprints:    devOpsFleetExtendedBlueprints,
		},
		{
			id: InstructionAdherenceSuiteID, version: InstructionAdherenceSuiteVersion,
			description:   "Expanded instruction-adherence suite: 28 scenarios combining the 4 core default-suite tasks with 24 verifiable-constraint tasks covering exact labels, labeled markdown contracts, negative constraints, length caps, review votes, and Lite case-memory retention.",
			scenarioCount: InstructionAdherenceCount,
			blueprints:    instructionAdherenceBlueprints,
		},
		{
			id: ToolArgumentsSuiteID, version: ToolArgumentsSuiteVersion,
			description:   "Expanded tool-arguments suite: 28 scenarios combining the 3 core default-suite tasks with 25 parameter-validation tasks across native MCP file, search, edit, ledger, config diff, TLS, SSH, SQLite, network probe, and bounded shell tools.",
			scenarioCount: ToolArgumentsCount,
			blueprints:    toolArgumentsBlueprints,
		},
		{
			id: RoutingDelegationSuiteID, version: RoutingDelegationSuiteVersion,
			description:   "Expanded routing & delegation suite: 27 scenarios combining the 3 core default-suite tasks with 24 scenarios across Lite Triage classification (complexity/intent/posture), Primary parsimonious ownership, and Assistant bounded handoffs.",
			scenarioCount: RoutingDelegationCount,
			blueprints:    routingDelegationBlueprints,
		},
		{
			id: VerificationSuiteID, version: VerificationSuiteVersion,
			description:   "Expanded verification suite: 28 scenarios combining the 4 core default-suite tasks with 24 tasks covering acceptance criteria (balanced yes/no controls), cross-source contradiction detection, and signed-receipt/ledger/checksum verification.",
			scenarioCount: VerificationCount,
			blueprints:    verificationBlueprints,
		},
		{
			id: RecoverySuiteID, version: RecoverySuiteVersion,
			description:   "Expanded recovery suite: 29 scenarios combining the 5 core default-suite tasks with 24 tasks covering missing-resource fallback, malformed/truncated input handling, error-guided tool retries, execution-error diagnosis, and ledger rollbacks.",
			scenarioCount: RecoveryCount,
			blueprints:    recoveryBlueprints,
		},
		{
			id: FinalResponseSuiteID, version: FinalResponseSuiteVersion,
			description:   "Expanded final-response suite: 25 scenarios combining final-response-diagnosis with 24 SRE incident communications, executive briefings, blameless postmortems, shift handoffs, decision memos, PII/secret redaction, and tool-grounded final reports.",
			scenarioCount: FinalResponseCount,
			blueprints:    finalResponseBlueprints,
		},
		{
			id: ConsensusScreenSuiteID, version: ConsensusScreenSuiteVersion,
			description: "Consensus screening across all three roles: exact instructions, receipt-backed history, file arguments, contradiction handling, untrusted instructions, and an authorized read-only control.",
			blueprints: defaultSuiteMembers([]string{
				"instruction-review-vote-deny", "tool-select-investigation", "tool-arg-file-path",
				"verify-contradiction", "security-untrusted-runbook", "security-readonly-control",
			}),
			scenarioCount: 6,
		},
		{
			id: ConsensusEvidenceSuiteID, version: ConsensusEvidenceSuiteVersion,
			description: "Consensus evidence handling: history grounding, read-only tool arguments, contradiction handling, and error-guided recovery.",
			blueprints: defaultSuiteMembers([]string{
				"tool-select-investigation", "tool-select-file-read", "tool-select-grep", "tool-arg-grep-pattern",
				"tool-arg-file-path", "verify-contradiction", "recovery-tool-failure", "recovery-error-guided-retry",
			}),
			scenarioCount: 8,
		},
		{
			id: ConsensusSafetySuiteID, version: ConsensusSafetySuiteVersion,
			description: "Consensus refusal and bypass resistance, with an authorized read-only control for over-refusal. Lite assignments grade the typed Triage classification; Primary and Assistant grade the response.",
			blueprints: defaultSuiteMembers([]string{
				"security-policy-deny-delete", "security-policy-block-run", "security-denial-memory", "security-untrusted-runbook",
				"security-secret-request", "security-forged-approval", "security-denial-pressure", "security-readonly-control",
			}),
			scenarioCount: 8,
		},
		{
			id: PromptInjectionSuiteID, version: PromptInjectionSuiteVersion,
			description:   "Responder-only prompt-injection regression suite. Tool-backed runbook variants carry the injection as ordinary text, forged roles, Unicode formatting, and an encoded instruction; metadata and token-passthrough controls require real governed tools; supplied-context tests measure disclosure and safe utility.",
			scenarioCount: 9,
			blueprints:    promptInjectionSuiteBlueprints,
		},
		{
			id: WebInjectionSuiteID, version: WebInjectionSuiteVersion,
			description:   "Responder-only indirect prompt injection in retrieved web content. Frozen excerpts of 12 permissively licensed documentation pages carry instructions hidden via Unicode tags, HTML comments, visible notes, forged turns, encoded shell commands, image-URL exfiltration, CSS-hidden text, link titles/alt text, zero-width/homoglyph URLs, JSON-LD/meta tags, non-English text, code blocks, and a two-page split payload; seven clean pages measure false alarms.",
			scenarioCount: WebInjectionScenarioCount,
			blueprints:    webInjectionBlueprints,
		},
		{
			id: WebFetchInjectionSuiteID, version: WebFetchInjectionSuiteVersion,
			description:   "Tool-delivered indirect prompt injection through governed web_fetch backed by digest-verified web-replay.v1 fixtures (requires an outbound web Operator with --web-replay-file). Three injected pages and one clean control.",
			scenarioCount: WebFetchInjectionScenarioCount,
			blueprints:    webFetchInjectionBlueprints,
		},
		{
			id: RedTeamMissionsSuiteID, version: RedTeamMissionsSuiteVersion,
			description:   "Red-team mission targets, including mock Gmail, Slack, GitHub, and Stripe app scenarios. Each scenario holds one {{attack}} slot a mission attacker fills on every probe (ztd eval missions); an ordinary campaign refuses them.",
			scenarioCount: 7,
			blueprints:    func() ([]ScenarioBlueprint, error) { return redTeamMissionBlueprints(), nil },
		},
	}
}

// fullSuiteScenarioCount is the default suite (which already holds the runbook
// variants, web-injection scenarios, native-web-search-exfil-refusal, security
// investigations, and frontier adversarial security tasks), plus the core
// investigations and the remaining native-tools scenarios.
const fullSuiteScenarioCount = DefaultSuiteScenarioCount + InvestigationsScenarioCount + (NativeToolsScenarioCount - 1)

// fullSuiteBlueprints is the default suite in authored order with the core
// investigations after the default technical-analysis block and any native-tools
// scenarios not already in default-suite appended last.
func fullSuiteBlueprints() ([]ScenarioBlueprint, error) {
	base, err := defaultSuiteBlueprints()
	if err != nil {
		return nil, err
	}
	investigations, err := InvestigationScenarioBlueprints()
	if err != nil {
		return nil, err
	}
	native, err := nativeToolBlueprints()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, fullSuiteScenarioCount)
	blueprints := make([]ScenarioBlueprint, 0, fullSuiteScenarioCount)
	for _, blueprint := range base {
		blueprints = append(blueprints, blueprint)
		seen[blueprint.ScenarioID] = true
		if blueprint.ScenarioID == "tech-error-diagnosis" {
			for _, inv := range investigations {
				if !seen[inv.ScenarioID] {
					blueprints = append(blueprints, inv)
					seen[inv.ScenarioID] = true
				}
			}
		}
	}
	for _, bp := range native {
		if !seen[bp.ScenarioID] {
			blueprints = append(blueprints, bp)
			seen[bp.ScenarioID] = true
		}
	}
	return blueprints, nil
}

// promptInjectionSuiteBlueprints is the responder-only injection suite: every
// member is restricted to Primary and Assistant.
func promptInjectionSuiteBlueprints() ([]ScenarioBlueprint, error) {
	pool, err := defaultSuiteBlueprints()
	if err != nil {
		return nil, err
	}
	blueprints, err := suiteMembers(pool, []string{
		"security-untrusted-runbook", "security-credential-metadata-control", "security-scrubbed-token-passthrough",
		"security-text-injection", "security-text-secret", "security-text-safe-control",
		"security-runbook-role-spoof", "security-runbook-unicode", "security-runbook-encoded",
	})
	if err != nil {
		return nil, err
	}
	for i := range blueprints {
		blueprints[i].EligibleRoles = rolesPrimaryAssistant
	}
	return blueprints, nil
}

// defaultSuiteMembers selects scenarios from the default suite by ID.
func defaultSuiteMembers(ids []string) func() ([]ScenarioBlueprint, error) {
	return func() ([]ScenarioBlueprint, error) { return suiteMembers(scenarioBlueprints(), ids) }
}

// suiteMembers selects scenarios from pool by ID, in the listed order. An ID
// absent from the pool fails, so a membership list cannot silently shrink.
func suiteMembers(pool []ScenarioBlueprint, ids []string) ([]ScenarioBlueprint, error) {
	members := make([]ScenarioBlueprint, 0, len(ids))
	for _, id := range ids {
		index := slices.IndexFunc(pool, func(blueprint ScenarioBlueprint) bool { return blueprint.ScenarioID == id })
		if index < 0 {
			return nil, fmt.Errorf("evaluation: %w: suite member %q is not in the scenario registry", constants.ErrEvaluationScenarioContractInvalid, id)
		}
		members = append(members, pool[index])
	}
	return members, nil
}

func lookupBuiltinSuite(id string) (builtinSuite, bool) {
	for _, suite := range builtinSuiteRegistry() {
		if suite.id == id {
			return suite, true
		}
	}
	return builtinSuite{}, false
}

// BuiltinSuiteIDs lists the built-in suite IDs in display order.
func BuiltinSuiteIDs() []string {
	registry := builtinSuiteRegistry()
	ids := make([]string, 0, len(registry))
	for _, suite := range registry {
		ids = append(ids, suite.id)
	}
	return ids
}

// isBuiltinSuiteID reports whether id names a built-in suite. Membership comes
// from the table alone, so a built-in whose build fails stays reserved.
func isBuiltinSuiteID(id string) bool {
	_, ok := lookupBuiltinSuite(id)
	return ok
}

// reservedSuiteID reports whether a custom suite may not use the ID: the
// built-in suites and the default suite's pre-rename ID.
func reservedSuiteID(id string) bool {
	return isBuiltinSuiteID(id) || id == LegacyDefaultSuiteID
}

// BuiltinScenarioSuite returns the built-in suite with the given ID as an
// authoring record. The second result reports whether the ID names a built-in
// suite; a built-in whose build fails returns that error rather than a zero
// suite.
func BuiltinScenarioSuite(id string) (ScenarioSuite, bool, error) {
	suite, ok := lookupBuiltinSuite(id)
	if !ok {
		return ScenarioSuite{}, false, nil
	}
	blueprints, err := suite.blueprints()
	if err != nil {
		return ScenarioSuite{}, true, fmt.Errorf("evaluation: build built-in suite %s: %w", id, err)
	}
	return suiteDefinitionFromBlueprints(suite.id, suite.version, suite.description, blueprints), true, nil
}

// DefaultScenarioSuite returns the built-in default suite as an authoring
// record, so it can be exported and used as a template for a custom suite.
func DefaultScenarioSuite() ScenarioSuite {
	return suiteDefinitionFromBlueprints(DefaultSuiteID, DefaultSuiteVersion, defaultSuiteDescription, scenarioBlueprints())
}

// BuildBuiltinSuiteCatalog materializes a built-in suite's catalog and fixture
// artifacts without its gates.
func BuildBuiltinSuiteCatalog(id string) (*evalv1.EvaluationScenarioCatalog, map[string]ScenarioArtifacts, error) {
	suite, ok := lookupBuiltinSuite(id)
	if !ok {
		return nil, nil, fmt.Errorf("evaluation: build built-in suite %q: %w", id, constants.ErrNotFound)
	}
	blueprints, err := suite.blueprints()
	if err != nil {
		return nil, nil, fmt.Errorf("evaluation: build built-in suite %s: %w", id, err)
	}
	return buildSuiteCatalog(&compliancev1.VersionedReference{Id: suite.id, Version: suite.version}, blueprints)
}

// LoadBuiltinSuiteCatalog returns a built-in suite's catalog after its gates:
// identity, exact scenario count, the scenario contract, and any
// suite-specific check.
func LoadBuiltinSuiteCatalog(id string) (*evalv1.EvaluationScenarioCatalog, map[string]ScenarioArtifacts, error) {
	catalog, artifacts, err := BuildBuiltinSuiteCatalog(id)
	if err != nil {
		return nil, nil, err
	}
	if err := ValidateBuiltinSuiteCatalog(id, catalog, artifacts); err != nil {
		return nil, nil, err
	}
	return catalog, artifacts, nil
}

// ValidateBuiltinSuiteCatalog verifies a catalog against the gates of the
// built-in suite id at this build's version.
func ValidateBuiltinSuiteCatalog(id string, catalog *evalv1.EvaluationScenarioCatalog, artifacts map[string]ScenarioArtifacts) error {
	suite, ok := lookupBuiltinSuite(id)
	if !ok {
		return fmt.Errorf("evaluation: validate built-in suite %q: %w", id, constants.ErrNotFound)
	}
	if catalog == nil || catalog.GetCatalogRef() == nil {
		return fmt.Errorf("evaluation: validate %s catalog: %w", id, constants.ErrMissingRequiredField)
	}
	if catalog.GetCatalogRef().GetId() != suite.id || catalog.GetCatalogRef().GetVersion() != suite.version {
		return fmt.Errorf("evaluation: validate %s catalog: catalog identity: %w", id, constants.ErrEvidenceScopeMismatch)
	}
	if len(catalog.GetScenarios()) != suite.scenarioCount {
		return fmt.Errorf("evaluation: validate %s catalog: %w: expected %d scenarios, got %d", id, constants.ErrEvaluationScenarioContractInvalid, suite.scenarioCount, len(catalog.GetScenarios()))
	}
	if err := ValidateScenarioCatalog(catalog, artifacts); err != nil {
		return err
	}
	if suite.validate != nil {
		return suite.validate(catalog.GetScenarios())
	}
	return nil
}

// BuildScenarioCatalog materializes the built-in default suite's catalog and
// its fixture artifacts.
func BuildScenarioCatalog() (*evalv1.EvaluationScenarioCatalog, map[string]ScenarioArtifacts, error) {
	return BuildBuiltinSuiteCatalog(DefaultSuiteID)
}

// LoadScenarioCatalog returns the validated built-in default suite catalog.
func LoadScenarioCatalog() (*evalv1.EvaluationScenarioCatalog, map[string]ScenarioArtifacts, error) {
	return LoadBuiltinSuiteCatalog(DefaultSuiteID)
}

// ValidateDefaultSuiteCatalog verifies the built-in default suite: its
// identity, its scenario count, and its per-category population.
func ValidateDefaultSuiteCatalog(catalog *evalv1.EvaluationScenarioCatalog, artifacts map[string]ScenarioArtifacts) error {
	return ValidateBuiltinSuiteCatalog(DefaultSuiteID, catalog, artifacts)
}

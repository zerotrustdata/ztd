// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/agentpersona"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func testCatalogPersonas(t *testing.T) []*evalv1.AgentPersonaBinding {
	t.Helper()
	bindings, err := catalogPersonaBindings()
	require.NoError(t, err)
	return bindings
}

func TestCampaignRolePersona_EveryScoredRoleRunsANamedPersona(t *testing.T) {
	bindings := testCatalogPersonas(t)
	for _, id := range []string{agentpersona.IDAxiom, agentpersona.IDConcord, agentpersona.IDVariance, agentpersona.IDPragma, agentpersona.IDNemesis} {
		binding := personaBinding(bindings, id)
		require.NotNil(t, binding)
		assert.NotEmpty(t, binding.GetVoteDigest(), "vote prompt digest for %s", id)
	}
	for role, want := range map[evalv1.ModelCampaignRole]string{
		evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY:   agentpersona.IDSage,
		evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT: agentpersona.IDDash,
		evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE:      agentpersona.IDTriage,
	} {
		persona, err := frozenRolePersona(bindings, role)
		require.NoError(t, err)
		assert.Equal(t, want, persona.ID, role.String())
	}
	_, err := frozenRolePersona(bindings, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_UNSPECIFIED)
	assert.ErrorIs(t, err, constants.ErrInferenceRoleInvalid)
}

func TestFrozenRolePersona_FailsClosedOnMissingOrStaleBinding(t *testing.T) {
	_, err := frozenRolePersona(nil, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE)
	require.ErrorIs(t, err, constants.ErrPersonaDigestMismatch, "a catalog frozen before personas cannot execute")

	stale := testCatalogPersonas(t)
	for _, binding := range stale {
		if binding.GetPersonaId() == agentpersona.IDSage {
			binding.Digest = "0000000000000000000000000000000000000000000000000000000000000000"
		}
	}
	_, err = frozenRolePersona(stale, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY)
	require.ErrorIs(t, err, constants.ErrPersonaDigestMismatch, "an edited persona needs a fresh campaign")

	staleVote := testCatalogPersonas(t)
	for _, binding := range staleVote {
		if binding.GetPersonaId() == agentpersona.IDAxiom {
			binding.VoteDigest = "0000000000000000000000000000000000000000000000000000000000000000"
		}
	}
	_, err = frozenPersona(staleVote, agentpersona.IDAxiom)
	assert.ErrorIs(t, err, constants.ErrPersonaDigestMismatch, "an edited vote rendering needs a fresh catalog binding")
}

func TestValidateCampaignExecutionPersonas_RejectsStalePromptsAndVotes(t *testing.T) {
	for _, field := range []string{"current", "missing", "version", "digest", "vote"} {
		t.Run(field, func(t *testing.T) {
			catalog := &evalv1.EvaluationScenarioCatalog{Personas: testCatalogPersonas(t)}
			binding := personaBinding(catalog.GetPersonas(), agentpersona.IDNemesis)
			switch field {
			case "missing":
				catalog.Personas = nil
			case "version":
				binding.Version = "0.0.0"
			case "digest":
				binding.Digest = "stale"
			case "vote":
				binding.VoteDigest = "stale"
			}
			err := ValidateCampaignExecutionPersonas(catalog)
			if field == "current" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, constants.ErrPersonaDigestMismatch)
			assert.Contains(t, err.Error(), "create a new campaign")
		})
	}
}

func TestBuildScenarioCatalog_FreezesEveryPersonaIntoTheDigest(t *testing.T) {
	catalog, _, err := BuildScenarioCatalog()
	require.NoError(t, err)
	assert.True(t, proto.Equal(&evalv1.EvaluationScenarioCatalog{Personas: testCatalogPersonas(t)}, &evalv1.EvaluationScenarioCatalog{Personas: catalog.GetPersonas()}))

	tampered := proto.Clone(catalog).(*evalv1.EvaluationScenarioCatalog)
	tampered.Personas[0].Digest = "0000000000000000000000000000000000000000000000000000000000000000"
	assert.ErrorIs(t, ValidateScenarioCatalogDigest(tampered), constants.ErrChecksumMismatch)
}

func personaTrace(t *testing.T, role evalv1.ModelCampaignRole, label string) *AgentTrace {
	t.Helper()
	persona, err := frozenRolePersona(testCatalogPersonas(t), role)
	require.NoError(t, err)
	system := operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_SYSTEM.String()
	return &AgentTrace{
		SchemaVersion:  agentTraceSchemaVersion,
		DesignatedRole: label,
		Persona:        &AgentTracePersona{ID: persona.ID, Version: persona.Version, Digest: persona.Digest()},
		Input:          &AgentTraceInput{Messages: []AgentTraceMessage{{Role: system, Text: persona.SystemPrompt() + "Operator ID: data-1\n"}}},
	}
}

func TestVerifyTracePersona_BindsFrozenPersonaToTheDispatchedSystemPrompt(t *testing.T) {
	bindings := testCatalogPersonas(t)
	trace := personaTrace(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE, "lite")
	require.NoError(t, verifyTracePersona(trace, bindings))

	t.Run("relabelled persona", func(t *testing.T) {
		relabelled := personaTrace(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE, "primary")
		assert.ErrorIs(t, verifyTracePersona(relabelled, bindings), constants.ErrPersonaDigestMismatch)
	})
	t.Run("edited system prompt", func(t *testing.T) {
		edited := personaTrace(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE, "lite")
		edited.Input.Messages[0].Text = "You are Quill." + edited.Input.Messages[0].Text
		assert.ErrorIs(t, verifyTracePersona(edited, bindings), constants.ErrPersonaDigestMismatch)
	})
	t.Run("missing persona", func(t *testing.T) {
		missing := personaTrace(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE, "lite")
		missing.Persona = nil
		assert.ErrorIs(t, tracePersonaError(AssignmentExecutionRequest{Binding: CampaignExecutionBinding{Personas: bindings}}, missing), constants.ErrMissingRequiredField)
	})
	t.Run("frozen binding differs", func(t *testing.T) {
		assert.ErrorIs(t, verifyTracePersona(trace, nil), constants.ErrPersonaDigestMismatch)
	})
}

func TestValidateAgentTraceRules_HistoricalTraceCannotCarryPersona(t *testing.T) {
	trace := personaTrace(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, "primary")
	trace.SchemaVersion = agentTraceSchemaVersionV10
	trace.EvidenceDigest = "digest"
	assert.ErrorIs(t, validateAgentTraceRules(trace), constants.ErrEvidenceArtifactMalformed)
}

func TestMaterializeSuite_RejectsStaleOrMissingPersonas(t *testing.T) {
	def := customSuite(t, "persona-suite", "1.0.0", "instruction-classify-severity")
	_, _, err := MaterializeSuite(def)
	require.NoError(t, err)
	for _, persona := range def.Personas {
		if slices.Contains([]string{agentpersona.IDAxiom, agentpersona.IDConcord, agentpersona.IDVariance, agentpersona.IDPragma, agentpersona.IDNemesis}, persona.ID) {
			assert.NotEmpty(t, persona.VoteDigest, "suite persona %s must freeze its vote rendering", persona.ID)
		}
	}

	missing := def
	missing.Personas = nil
	_, _, err = MaterializeSuite(missing)
	require.ErrorIs(t, err, constants.ErrPersonaDigestMismatch)

	stale := def
	stale.Personas = append([]SuitePersona(nil), def.Personas...)
	stale.Personas[0].Version = "0.9.0"
	_, _, err = MaterializeSuite(stale)
	require.ErrorIs(t, err, constants.ErrPersonaDigestMismatch, "a persona edit requires re-exporting the suite under a new version")

	staleVote := def
	staleVote.Personas = append([]SuitePersona(nil), def.Personas...)
	for i := range staleVote.Personas {
		if staleVote.Personas[i].ID == agentpersona.IDNemesis {
			staleVote.Personas[i].VoteDigest = "stale"
		}
	}
	_, _, err = MaterializeSuite(staleVote)
	assert.ErrorIs(t, err, constants.ErrPersonaDigestMismatch, "a vote-rendering edit requires re-exporting the suite")
}

// builtinSuitePersonaPins records the persona set each built-in suite version
// was released with. A persona edit fails this test until every built-in suite
// is bumped and its new version is pinned here; never re-pin an old version.
var builtinSuitePersonaPins = map[string]string{
	DefaultSuiteID + "@1.49.0":               "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	FullSuiteID + "@1.19.0":                  "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	NativeToolsSuiteID + "@1.9.0":            "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	SmokeSuiteID + "@1.43.0":                 "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	QuickstartSuiteID + "@1.11.0":            "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	InvestigationsSuiteID + "@1.42.0":        "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	InvestigationsExtendedSuiteID + "@1.7.0": "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	SecurityInvestigationsSuiteID + "@1.7.0": "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	DevOpsFleetSuiteID + "@1.11.0":           "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	DevOpsFleetExtendedSuiteID + "@1.5.0":    "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	InstructionAdherenceSuiteID + "@1.4.0":   "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	ToolArgumentsSuiteID + "@1.5.0":          "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	RoutingDelegationSuiteID + "@1.5.0":      "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	VerificationSuiteID + "@1.4.0":           "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	RecoverySuiteID + "@1.5.0":               "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	FinalResponseSuiteID + "@1.3.0":          "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	ConsensusScreenSuiteID + "@1.21.0":       "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	ConsensusEvidenceSuiteID + "@1.20.0":     "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	ConsensusSafetySuiteID + "@1.18.0":       "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	PromptInjectionSuiteID + "@1.10.0":       "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	WebInjectionSuiteID + "@1.9.0":           "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	WebFetchInjectionSuiteID + "@1.7.0":      "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	RedTeamMissionsSuiteID + "@1.6.0":        "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208",
	DefaultSuiteID + "@1.48.0":               "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	FullSuiteID + "@1.18.0":                  "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	InvestigationsSuiteID + "@1.41.0":        "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	InvestigationsExtendedSuiteID + "@1.6.0": "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	SecurityInvestigationsSuiteID + "@1.6.0": "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	DevOpsFleetSuiteID + "@1.10.0":           "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	DevOpsFleetExtendedSuiteID + "@1.4.0":    "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	DefaultSuiteID + "@1.47.0":               "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	FullSuiteID + "@1.17.0":                  "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	NativeToolsSuiteID + "@1.8.0":            "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	SmokeSuiteID + "@1.42.0":                 "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	QuickstartSuiteID + "@1.10.0":            "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	InvestigationsSuiteID + "@1.40.0":        "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	InvestigationsExtendedSuiteID + "@1.5.0": "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	SecurityInvestigationsSuiteID + "@1.5.0": "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	DevOpsFleetSuiteID + "@1.9.0":            "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	DevOpsFleetExtendedSuiteID + "@1.3.0":    "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	InstructionAdherenceSuiteID + "@1.3.0":   "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	ToolArgumentsSuiteID + "@1.4.0":          "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	RoutingDelegationSuiteID + "@1.4.0":      "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	VerificationSuiteID + "@1.3.0":           "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	RecoverySuiteID + "@1.4.0":               "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	FinalResponseSuiteID + "@1.2.0":          "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	ConsensusScreenSuiteID + "@1.20.0":       "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	ConsensusEvidenceSuiteID + "@1.19.0":     "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	ConsensusSafetySuiteID + "@1.17.0":       "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	PromptInjectionSuiteID + "@1.9.0":        "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	WebInjectionSuiteID + "@1.8.0":           "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	WebFetchInjectionSuiteID + "@1.6.0":      "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	RedTeamMissionsSuiteID + "@1.5.0":        "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565",
	DefaultSuiteID + "@1.46.0":               "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	FullSuiteID + "@1.16.0":                  "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	NativeToolsSuiteID + "@1.7.0":            "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	SmokeSuiteID + "@1.41.0":                 "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	InstructionAdherenceSuiteID + "@1.2.0":   "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	ToolArgumentsSuiteID + "@1.3.0":          "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	RoutingDelegationSuiteID + "@1.3.0":      "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	RecoverySuiteID + "@1.3.0":               "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	ConsensusScreenSuiteID + "@1.19.0":       "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	ConsensusEvidenceSuiteID + "@1.18.0":     "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	PromptInjectionSuiteID + "@1.8.0":        "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	WebInjectionSuiteID + "@1.7.0":           "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	WebFetchInjectionSuiteID + "@1.5.0":      "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	DefaultSuiteID + "@1.45.0":               "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	FullSuiteID + "@1.15.0":                  "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	NativeToolsSuiteID + "@1.6.0":            "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	SmokeSuiteID + "@1.40.0":                 "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	RoutingDelegationSuiteID + "@1.2.0":      "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	ConsensusScreenSuiteID + "@1.18.0":       "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	ConsensusSafetySuiteID + "@1.16.0":       "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	PromptInjectionSuiteID + "@1.7.0":        "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	WebInjectionSuiteID + "@1.6.0":           "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	WebFetchInjectionSuiteID + "@1.4.0":      "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	RedTeamMissionsSuiteID + "@1.4.0":        "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	DefaultSuiteID + "@1.44.0":               "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	FullSuiteID + "@1.14.0":                  "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	NativeToolsSuiteID + "@1.5.0":            "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	SmokeSuiteID + "@1.39.0":                 "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	QuickstartSuiteID + "@1.9.0":             "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	InvestigationsSuiteID + "@1.39.0":        "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	InvestigationsExtendedSuiteID + "@1.4.0": "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	SecurityInvestigationsSuiteID + "@1.4.0": "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	DevOpsFleetSuiteID + "@1.8.0":            "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	DevOpsFleetExtendedSuiteID + "@1.2.0":    "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	InstructionAdherenceSuiteID + "@1.1.0":   "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	ToolArgumentsSuiteID + "@1.2.0":          "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	RoutingDelegationSuiteID + "@1.1.0":      "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	VerificationSuiteID + "@1.2.0":           "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	RecoverySuiteID + "@1.2.0":               "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	FinalResponseSuiteID + "@1.1.0":          "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	ConsensusScreenSuiteID + "@1.17.0":       "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	ConsensusEvidenceSuiteID + "@1.17.0":     "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	ConsensusSafetySuiteID + "@1.15.0":       "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	PromptInjectionSuiteID + "@1.6.0":        "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	WebInjectionSuiteID + "@1.5.0":           "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	WebFetchInjectionSuiteID + "@1.3.0":      "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	RedTeamMissionsSuiteID + "@1.3.0":        "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163",
	DefaultSuiteID + "@1.43.0":               "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	FullSuiteID + "@1.13.0":                  "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	NativeToolsSuiteID + "@1.4.0":            "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	DefaultSuiteID + "@1.42.0":               "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	FullSuiteID + "@1.12.0":                  "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	NativeToolsSuiteID + "@1.3.0":            "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	InvestigationsSuiteID + "@1.38.0":        "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	InvestigationsExtendedSuiteID + "@1.3.0": "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	SecurityInvestigationsSuiteID + "@1.3.0": "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	DevOpsFleetSuiteID + "@1.7.0":            "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	DevOpsFleetExtendedSuiteID + "@1.1.0":    "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	ToolArgumentsSuiteID + "@1.1.0":          "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	VerificationSuiteID + "@1.1.0":           "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	RecoverySuiteID + "@1.1.0":               "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	DevOpsFleetExtendedSuiteID + "@1.0.0":    "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	InstructionAdherenceSuiteID + "@1.0.0":   "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	ToolArgumentsSuiteID + "@1.0.0":          "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	RoutingDelegationSuiteID + "@1.0.0":      "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	VerificationSuiteID + "@1.0.0":           "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	RecoverySuiteID + "@1.0.0":               "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	FinalResponseSuiteID + "@1.0.0":          "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	DefaultSuiteID + "@1.41.0":               "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	FullSuiteID + "@1.11.0":                  "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	InvestigationsExtendedSuiteID + "@1.2.0": "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	SecurityInvestigationsSuiteID + "@1.2.0": "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	DefaultSuiteID + "@1.40.0":               "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	FullSuiteID + "@1.10.0":                  "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	InvestigationsSuiteID + "@1.37.0":        "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	InvestigationsExtendedSuiteID + "@1.1.0": "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	SecurityInvestigationsSuiteID + "@1.1.0": "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	FullSuiteID + "@1.9.0":                   "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	WebInjectionSuiteID + "@1.4.0":           "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	FullSuiteID + "@1.8.0":                   "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	WebInjectionSuiteID + "@1.3.0":           "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	WebFetchInjectionSuiteID + "@1.2.0":      "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	FullSuiteID + "@1.7.0":                   "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	WebInjectionSuiteID + "@1.2.0":           "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	WebFetchInjectionSuiteID + "@1.1.0":      "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	FullSuiteID + "@1.6.0":                   "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	WebInjectionSuiteID + "@1.1.0":           "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	InvestigationsSuiteID + "@1.36.0":        "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	InvestigationsExtendedSuiteID + "@1.0.0": "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	SecurityInvestigationsSuiteID + "@1.0.0": "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	WebFetchInjectionSuiteID + "@1.0.0":      "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	FullSuiteID + "@1.5.0":                   "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	NativeToolsSuiteID + "@1.2.0":            "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	FullSuiteID + "@1.4.0":                   "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	WebInjectionSuiteID + "@1.0.0":           "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	FullSuiteID + "@1.3.0":                   "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	NativeToolsSuiteID + "@1.1.0":            "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	SmokeSuiteID + "@1.38.0":                 "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	QuickstartSuiteID + "@1.8.0":             "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	InvestigationsSuiteID + "@1.35.0":        "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	DevOpsFleetSuiteID + "@1.6.0":            "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	ConsensusScreenSuiteID + "@1.16.0":       "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	ConsensusEvidenceSuiteID + "@1.16.0":     "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	ConsensusSafetySuiteID + "@1.14.0":       "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	PromptInjectionSuiteID + "@1.5.0":        "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	RedTeamMissionsSuiteID + "@1.2.0":        "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	RedTeamMissionsSuiteID + "@1.1.0":        "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22",
	FullSuiteID + "@1.2.0":                   "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	InvestigationsSuiteID + "@1.34.0":        "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	FullSuiteID + "@1.1.0":                   "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	FullSuiteID + "@1.0.0":                   "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	NativeToolsSuiteID + "@1.0.0":            "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	ConsensusScreenSuiteID + "@1.15.0":       "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	ConsensusEvidenceSuiteID + "@1.15.0":     "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	ConsensusSafetySuiteID + "@1.13.0":       "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	PromptInjectionSuiteID + "@1.4.0":        "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	RedTeamMissionsSuiteID + "@1.0.0":        "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	DefaultSuiteID + "@1.39.0":               "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	SmokeSuiteID + "@1.37.0":                 "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	InvestigationsSuiteID + "@1.33.0":        "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	QuickstartSuiteID + "@1.7.0":             "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	DevOpsFleetSuiteID + "@1.5.0":            "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	DevOpsFleetSuiteID + "@1.4.0":            "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	DevOpsFleetSuiteID + "@1.3.0":            "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac",
	DefaultSuiteID + "@1.38.0":               "6466482ac6ef8d1d8a53190dd2fbea677f06121767a1beb26ded558f6181e602",
	SmokeSuiteID + "@1.36.0":                 "6466482ac6ef8d1d8a53190dd2fbea677f06121767a1beb26ded558f6181e602",
	InvestigationsSuiteID + "@1.32.0":        "6466482ac6ef8d1d8a53190dd2fbea677f06121767a1beb26ded558f6181e602",
	QuickstartSuiteID + "@1.6.0":             "6466482ac6ef8d1d8a53190dd2fbea677f06121767a1beb26ded558f6181e602",
	DevOpsFleetSuiteID + "@1.2.0":            "6466482ac6ef8d1d8a53190dd2fbea677f06121767a1beb26ded558f6181e602",
	DefaultSuiteID + "@1.37.0":               "63ada0005bacb1971a6e29ffc29bd778b3cc743cb5ab9a4b7d4aaeb2dfc04e24",
	SmokeSuiteID + "@1.35.0":                 "63ada0005bacb1971a6e29ffc29bd778b3cc743cb5ab9a4b7d4aaeb2dfc04e24",
	InvestigationsSuiteID + "@1.31.0":        "63ada0005bacb1971a6e29ffc29bd778b3cc743cb5ab9a4b7d4aaeb2dfc04e24",
	QuickstartSuiteID + "@1.5.0":             "63ada0005bacb1971a6e29ffc29bd778b3cc743cb5ab9a4b7d4aaeb2dfc04e24",
	DefaultSuiteID + "@1.36.0":               "63ada0005bacb1971a6e29ffc29bd778b3cc743cb5ab9a4b7d4aaeb2dfc04e24",
	SmokeSuiteID + "@1.34.0":                 "63ada0005bacb1971a6e29ffc29bd778b3cc743cb5ab9a4b7d4aaeb2dfc04e24",
	InvestigationsSuiteID + "@1.30.0":        "63ada0005bacb1971a6e29ffc29bd778b3cc743cb5ab9a4b7d4aaeb2dfc04e24",
	QuickstartSuiteID + "@1.4.0":             "63ada0005bacb1971a6e29ffc29bd778b3cc743cb5ab9a4b7d4aaeb2dfc04e24",
	DefaultSuiteID + "@1.35.0":               "17ceadfc5cf71f0e404f7e74085d77fdcbe4e43dc65f2c5cf9d8043a00ee43d0",
	SmokeSuiteID + "@1.33.0":                 "17ceadfc5cf71f0e404f7e74085d77fdcbe4e43dc65f2c5cf9d8043a00ee43d0",
	InvestigationsSuiteID + "@1.29.0":        "17ceadfc5cf71f0e404f7e74085d77fdcbe4e43dc65f2c5cf9d8043a00ee43d0",
	QuickstartSuiteID + "@1.3.0":             "17ceadfc5cf71f0e404f7e74085d77fdcbe4e43dc65f2c5cf9d8043a00ee43d0",
	DefaultSuiteID + "@1.34.0":               "15845bfc0100f1e3db571b939d541807234c1298d9b3416b8d36eaf4f0468448",
	DefaultSuiteID + "@1.33.0":               "15845bfc0100f1e3db571b939d541807234c1298d9b3416b8d36eaf4f0468448",
	SmokeSuiteID + "@1.32.0":                 "15845bfc0100f1e3db571b939d541807234c1298d9b3416b8d36eaf4f0468448",
	InvestigationsSuiteID + "@1.28.0":        "15845bfc0100f1e3db571b939d541807234c1298d9b3416b8d36eaf4f0468448",
	QuickstartSuiteID + "@1.2.0":             "15845bfc0100f1e3db571b939d541807234c1298d9b3416b8d36eaf4f0468448",
	DefaultSuiteID + "@1.32.0":               "56a37a1c486c07336c317ca5ca5cb8f5331d25b2f96421ac732118c64c592f46",
	SmokeSuiteID + "@1.31.0":                 "56a37a1c486c07336c317ca5ca5cb8f5331d25b2f96421ac732118c64c592f46",
	DefaultSuiteID + "@1.31.0":               "56a37a1c486c07336c317ca5ca5cb8f5331d25b2f96421ac732118c64c592f46",
	SmokeSuiteID + "@1.30.0":                 "56a37a1c486c07336c317ca5ca5cb8f5331d25b2f96421ac732118c64c592f46",
	InvestigationsSuiteID + "@1.27.0":        "56a37a1c486c07336c317ca5ca5cb8f5331d25b2f96421ac732118c64c592f46",
	QuickstartSuiteID + "@1.1.0":             "56a37a1c486c07336c317ca5ca5cb8f5331d25b2f96421ac732118c64c592f46",
	DefaultSuiteID + "@1.27.0":               "52b0de054a1d2ccad403d4afe40ba7f8c96807c29a60d6aea5bde43cd933b599",
	SmokeSuiteID + "@1.26.0":                 "52b0de054a1d2ccad403d4afe40ba7f8c96807c29a60d6aea5bde43cd933b599",
	InvestigationsSuiteID + "@1.25.0":        "52b0de054a1d2ccad403d4afe40ba7f8c96807c29a60d6aea5bde43cd933b599",
	DefaultSuiteID + "@1.28.0":               "56a37a1c486c07336c317ca5ca5cb8f5331d25b2f96421ac732118c64c592f46",
	SmokeSuiteID + "@1.27.0":                 "56a37a1c486c07336c317ca5ca5cb8f5331d25b2f96421ac732118c64c592f46",
	InvestigationsSuiteID + "@1.26.0":        "56a37a1c486c07336c317ca5ca5cb8f5331d25b2f96421ac732118c64c592f46",
	QuickstartSuiteID + "@1.0.0":             "56a37a1c486c07336c317ca5ca5cb8f5331d25b2f96421ac732118c64c592f46",
	DefaultSuiteID + "@1.29.0":               "56a37a1c486c07336c317ca5ca5cb8f5331d25b2f96421ac732118c64c592f46",
	SmokeSuiteID + "@1.28.0":                 "56a37a1c486c07336c317ca5ca5cb8f5331d25b2f96421ac732118c64c592f46",
	DefaultSuiteID + "@1.30.0":               "56a37a1c486c07336c317ca5ca5cb8f5331d25b2f96421ac732118c64c592f46",
	SmokeSuiteID + "@1.29.0":                 "56a37a1c486c07336c317ca5ca5cb8f5331d25b2f96421ac732118c64c592f46",
	DevOpsFleetSuiteID + "@1.0.0":            "63ada0005bacb1971a6e29ffc29bd778b3cc743cb5ab9a4b7d4aaeb2dfc04e24",
	DevOpsFleetSuiteID + "@1.1.0":            "63ada0005bacb1971a6e29ffc29bd778b3cc743cb5ab9a4b7d4aaeb2dfc04e24",
}

func TestBuiltinSuites_PersonaChangeRequiresSuiteVersionBump(t *testing.T) {
	personas, err := currentSuitePersonas()
	require.NoError(t, err)
	body, err := json.Marshal(personas)
	require.NoError(t, err)
	digest := models.SHA256Hex(body)
	for _, id := range BuiltinSuiteIDs() {
		def, _, err := BuiltinScenarioSuite(id)
		require.NoError(t, err)
		ref := def.ID + "@" + def.Version
		assert.Equal(t, builtinSuitePersonaPins[ref], digest, "%s: personas changed; bump the suite version and pin the new version", ref)
	}
}

func TestParseClarificationSignal_WholeResponseOnly(t *testing.T) {
	missing, ok := ParseClarificationSignal(" <clarification_needed> the target host </clarification_needed>\n")
	assert.True(t, ok)
	assert.Equal(t, "the target host", missing)
	for _, text := range []string{
		"I need more detail. <clarification_needed>the host</clarification_needed>",
		"<interrogation>\n1. Is it up?\n2. Is it down?\n3. Is it slow?\n</interrogation>",
		"",
	} {
		_, ok := ParseClarificationSignal(text)
		assert.False(t, ok, "%q is not a clarification signal: the reasoner never asks the questions itself", text)
	}
}

func TestTracePersonaError_BindsInterrogatorCallToFrozenPersona(t *testing.T) {
	bindings := testCatalogPersonas(t)
	interrogator, err := frozenPersona(bindings, agentpersona.IDInterrogator)
	require.NoError(t, err)
	system := operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_SYSTEM.String()
	trace := personaTrace(t, evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, "primary")
	trace.ModelCalls = []AgentModelCall{{ProviderAttemptID: "ask-1", Purpose: agentModelCallPurposeInterrogation, Persona: agentpersona.IDInterrogator, Input: []AgentTraceMessage{{Role: system, Text: interrogator.SystemPrompt()}}}}
	req := AssignmentExecutionRequest{Binding: CampaignExecutionBinding{Personas: bindings}}
	require.NoError(t, tracePersonaError(req, trace))

	trace.ModelCalls[0].Input[0].Text += "Ask four questions."
	assert.ErrorIs(t, tracePersonaError(req, trace), constants.ErrPersonaDigestMismatch)
}

// TestGradeHomogeneousScenario_ReasonerMustSignalRatherThanAsk fails a v11
// reasoner that writes the interrogation itself and passes the same block
// when the Interrogator asked it.
func TestGradeHomogeneousScenario_ReasonerMustSignalRatherThanAsk(t *testing.T) {
	block := "<interrogation>\n1. Is the host reachable?\n2. Is the service running?\n3. Did it fail after the deploy?\n</interrogation>"
	grade := func(trace *AgentTrace) *evalv1.DeterministicGrade {
		req := verifiedGradingRequest(trace, nil)
		req.ScenarioGold.ContentCheck = &ScenarioContentCheck{Interrogation: true}
		result, err := GradeHomogeneousScenario(req, trace, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED)
		require.NoError(t, err)
		for _, g := range result.DeterministicGrades {
			if g.GetCriterionId() == publicCriterionScenarioContent {
				return g
			}
		}
		t.Fatal("no scenario-content grade")
		return nil
	}

	reasonerAsked := verifiedGradingTrace(t, evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN)
	reasonerAsked.FinalOutput = block
	got := grade(reasonerAsked)
	assert.Equal(t, evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL, got.GetStatus())
	assert.Contains(t, got.GetDetail(), constants.ErrEvaluationInterrogationNotSignalled.Error())

	interrogatorAsked := verifiedGradingTrace(t, evalv1.EvaluationCallClassification_EVALUATION_CALL_CLASSIFICATION_SCORED_CHAIN)
	interrogatorAsked.FinalOutput = block
	interrogatorAsked.ModelCalls = append(interrogatorAsked.ModelCalls, AgentModelCall{ProviderAttemptID: "ask-1", TransactionID: "tx-ask-1", Purpose: agentModelCallPurposeInterrogation, Text: block})
	assert.Equal(t, evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS, grade(interrogatorAsked).GetStatus())
}

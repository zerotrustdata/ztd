// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/conformance/oracle/oracletest"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// testOperatorTopology is a distinct-runtime topology without anchors, for
// tests whose executor reads only the role sessions.
func testOperatorTopology(inferenceSessionID, dataSessionID string) CampaignOperatorTopology {
	return fleetOf(
		CampaignOperatorRuntime{OperatorID: "inf-op", OperatorSessionID: inferenceSessionID},
		testDataMember("data-op", dataSessionID, ""),
	)
}

func topologyOperator(id, session string, capabilities ...constants.OperatorCapability) *operatorv1.OperatorDocument {
	config := &operatorv1.OperatorRuntimeConfig{}
	for _, capability := range capabilities {
		config.Capabilities = append(config.Capabilities, string(capability))
	}
	return &operatorv1.OperatorDocument{
		Id:                id,
		OperatorSessionId: session,
		Status:            string(constants.OperatorStatusActive),
		OperatorType:      string(constants.OperatorTypeRemote),
		RuntimeConfig:     config,
	}
}

// anchoredOperator binds signer's key to the operator document, as enrollment does.
func anchoredOperator(doc *operatorv1.OperatorDocument, signer oracletest.Signer) *operatorv1.OperatorDocument {
	anchor := signer.Anchor(doc.GetId())
	doc.ActuatorKeyId = anchor.GetKeyId()
	doc.ActuatorPublicKey = anchor.GetPublicKeyHex()
	return doc
}

func TestResolveCampaignOperatorTopology(t *testing.T) {
	inference := topologyOperator("i1", "infer-1", constants.OperatorCapabilityInference)
	data := topologyOperator("d1", "data-1", constants.OperatorCapabilityData)
	observer := topologyOperator("obs", "obs-1", constants.OperatorCapabilityObserver)
	both := topologyOperator("embedded", "embedded-1", constants.OperatorCapabilityData, constants.OperatorCapabilityInference)
	inactive := topologyOperator("i1", "infer-1", constants.OperatorCapabilityInference)
	inactive.Status = string(constants.OperatorStatusOffline)
	geminiInference := topologyOperator("gemini", "gemini-1", constants.OperatorCapabilityInference)
	geminiInference.RuntimeConfig.InferenceHostedProviders = []string{constants.InferenceProviderGemini}

	tests := []struct {
		name       string
		operators  []*operatorv1.OperatorDocument
		hosted     []string
		wantShared bool
		want       CampaignOperatorTopology
		wantErr    error
	}{
		{
			name:      "dedicated runtimes per role",
			operators: []*operatorv1.OperatorDocument{inference, data},
			want: fleetOf(
				CampaignOperatorRuntime{OperatorID: "i1", OperatorSessionID: "infer-1"},
				testDataMember("d1", "data-1", ""),
			),
		},
		{
			name:      "the data role resolves past non-data decoys",
			operators: []*operatorv1.OperatorDocument{inference, observer, data},
			want: fleetOf(
				CampaignOperatorRuntime{OperatorID: "i1", OperatorSessionID: "infer-1"},
				testDataMember("d1", "data-1", ""),
			),
		},
		{
			name:       "one operator holding both capabilities serves both roles on one runtime",
			operators:  []*operatorv1.OperatorDocument{both},
			wantShared: true,
			want: fleetOf(
				CampaignOperatorRuntime{OperatorID: "embedded", OperatorSessionID: "embedded-1"},
				testDataMember("embedded", "embedded-1", ""),
			),
		},
		{
			name:      "a Gemini and local formation runs inference on the Operator that serves gemini",
			operators: []*operatorv1.OperatorDocument{both, geminiInference},
			hosted:    []string{constants.InferenceProviderGemini},
			want: fleetOf(
				CampaignOperatorRuntime{OperatorID: "gemini", OperatorSessionID: "gemini-1"},
				testDataMember("embedded", "embedded-1", ""),
			),
		},
		{
			name:      "no inference operator serves the hosted classes",
			operators: []*operatorv1.OperatorDocument{both, geminiInference},
			hosted:    []string{constants.InferenceProviderGemini, constants.InferenceProviderAnthropic},
			wantErr:   constants.ErrInferenceOperatorNotFound,
		},
		{
			name:      "several data operators are ambiguous",
			operators: []*operatorv1.OperatorDocument{inference, data, topologyOperator("d2", "data-2", constants.OperatorCapabilityData)},
			wantErr:   constants.ErrDataOperatorAmbiguous,
		},
		{
			name:      "several inference operators are ambiguous",
			operators: []*operatorv1.OperatorDocument{inference, topologyOperator("i2", "infer-2", constants.OperatorCapabilityInference), data},
			wantErr:   constants.ErrInferenceOperatorAmbiguous,
		},
		{
			name:      "no inference operator",
			operators: []*operatorv1.OperatorDocument{data},
			wantErr:   constants.ErrInferenceOperatorNotFound,
		},
		{
			name:      "observers are not data operators",
			operators: []*operatorv1.OperatorDocument{inference, observer},
			wantErr:   constants.ErrDataOperatorNotFound,
		},
		{
			name:      "inactive operators are ignored",
			operators: []*operatorv1.OperatorDocument{inactive, data},
			wantErr:   constants.ErrInferenceOperatorNotFound,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := ResolveCampaignOperatorTopology(test.operators, "", DataFleetSelection{}, test.hosted)
			if test.wantErr != nil {
				require.ErrorIs(t, err, test.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.want.Inference, got.Inference)
			require.Len(t, got.Fleet, len(test.want.Fleet))
			assert.Equal(t, test.want.Fleet[0].CampaignOperatorRuntime, got.Fleet[0].CampaignOperatorRuntime)
			_, shared := got.SharedMember()
			assert.Equal(t, test.wantShared, shared)
			require.NoError(t, got.Validate())
			require.ErrorIs(t, got.ValidateAnchored(), constants.ErrConformanceAnchorMissing)
		})
	}
}

func TestResolveCampaignOperatorTopologyForDataOperatorFollowsStableIdentityAcrossSessions(t *testing.T) {
	inference := topologyOperator("inference", "inference-session", constants.OperatorCapabilityInference)
	oldSession := topologyOperator("data-stable", "old-session", constants.OperatorCapabilityData)
	oldSession.Status = string(constants.OperatorStatusOffline)
	newSession := topologyOperator("data-stable", "new-session", constants.OperatorCapabilityData)
	otherData := topologyOperator("other-data", "other-session", constants.OperatorCapabilityData)
	embedded := topologyOperator("embedded", "embedded-session", constants.OperatorCapabilityData)
	embedded.OperatorType = string(constants.OperatorTypeEmbedded)

	topology, err := ResolveCampaignOperatorTopology(
		[]*operatorv1.OperatorDocument{inference, oldSession, newSession, otherData, embedded},
		"",
		DataFleetSelection{OperatorIDs: []string{"data-stable"}},
		nil,
	)

	require.NoError(t, err)
	require.Len(t, topology.Fleet, 1)
	assert.Equal(t, "data-stable", topology.Fleet[0].OperatorID)
	assert.Equal(t, "new-session", topology.Fleet[0].OperatorSessionID)
}

func TestResolveCampaignOperatorTopologyForDataOperatorFailsClosed(t *testing.T) {
	inference := topologyOperator("inference", "inference-session", constants.OperatorCapabilityInference)
	wrongCapability := topologyOperator("stable-id", "wrong-capability", constants.OperatorCapabilityObserver)
	inactive := topologyOperator("stable-id", "offline", constants.OperatorCapabilityData)
	inactive.Status = string(constants.OperatorStatusOffline)
	otherEmbedded := topologyOperator("other-embedded", "embedded-session", constants.OperatorCapabilityData)
	otherEmbedded.OperatorType = string(constants.OperatorTypeEmbedded)
	first := topologyOperator("stable-id", "session-1", constants.OperatorCapabilityData)
	second := topologyOperator("stable-id", "session-2", constants.OperatorCapabilityData)

	for _, test := range []struct {
		name      string
		operators []*operatorv1.OperatorDocument
		wantErr   error
	}{
		{name: "missing stable operator does not fall back to embedded", operators: []*operatorv1.OperatorDocument{inference, otherEmbedded}, wantErr: constants.ErrDataOperatorNotFound},
		{name: "stable operator lacks data capability", operators: []*operatorv1.OperatorDocument{inference, wrongCapability, otherEmbedded}, wantErr: constants.ErrDataOperatorNotFound},
		{name: "stable operator is offline", operators: []*operatorv1.OperatorDocument{inference, inactive, otherEmbedded}, wantErr: constants.ErrDataOperatorNotFound},
		{name: "several active sessions are ambiguous", operators: []*operatorv1.OperatorDocument{inference, first, second}, wantErr: constants.ErrDataOperatorAmbiguous},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := ResolveCampaignOperatorTopology(test.operators, "", DataFleetSelection{OperatorIDs: []string{"stable-id"}}, nil)
			require.ErrorIs(t, err, test.wantErr)
		})
	}
}

func TestResolveCampaignOperatorTopologyRejectsDuplicatePinnedOperator(t *testing.T) {
	inference := topologyOperator("inference", "inference-session", constants.OperatorCapabilityInference)
	data := topologyOperator("data-stable", "data-session", constants.OperatorCapabilityData)

	_, err := ResolveCampaignOperatorTopology(
		[]*operatorv1.OperatorDocument{inference, data},
		"",
		DataFleetSelection{OperatorIDs: []string{"data-stable", "data-stable"}},
		nil,
	)
	require.ErrorIs(t, err, constants.ErrHarnessRosterDuplicate)
}

func TestCampaignOperatorTopology_WithAnchorsBindsEachRuntime(t *testing.T) {
	inferenceSigner, dataSigner := oracletest.NewSigner(t), oracletest.NewSigner(t)
	operators := []*operatorv1.OperatorDocument{
		anchoredOperator(topologyOperator("i1", "infer-1", constants.OperatorCapabilityInference), inferenceSigner),
		anchoredOperator(topologyOperator("d1", "data-1", constants.OperatorCapabilityData), dataSigner),
	}
	topology, err := ResolveCampaignOperatorTopology(operators, "", DataFleetSelection{}, nil)
	require.NoError(t, err)

	anchored, err := topology.WithAnchors(operators)

	require.NoError(t, err)
	require.NoError(t, anchored.ValidateAnchored())
	assert.Equal(t, inferenceSigner.KeyID, anchored.Inference.Anchor.GetKeyId())
	assert.Equal(t, dataSigner.KeyID, anchored.Fleet[0].Anchor.GetKeyId())
	assert.Nil(t, topology.Fleet[0].Anchor, "WithAnchors must not mutate the receiver")
}

func TestCampaignOperatorTopology_SharedRuntimePinsOneKeyForBothRoles(t *testing.T) {
	signer := oracletest.NewSigner(t)
	operators := []*operatorv1.OperatorDocument{
		anchoredOperator(topologyOperator("embedded", "embedded-1", constants.OperatorCapabilityData, constants.OperatorCapabilityInference), signer),
	}
	topology, err := ResolveCampaignOperatorTopology(operators, "", DataFleetSelection{}, nil)
	require.NoError(t, err)

	anchored, err := topology.WithAnchors(operators)

	require.NoError(t, err)
	_, shared := anchored.SharedMember()
	require.True(t, shared)
	require.NoError(t, anchored.ValidateAnchored())
	assert.Equal(t, anchored.Inference.Anchor.GetKeyId(), anchored.Fleet[0].Anchor.GetKeyId())

	anchored.Inference.Anchor = oracletest.NewSigner(t).Anchor("embedded")
	require.ErrorIs(t, anchored.ValidateAnchored(), constants.ErrConformanceAnchorInvalid)
}

func TestCampaignOperatorTopology_WithAnchorsFailsClosed(t *testing.T) {
	signer := oracletest.NewSigner(t)
	unbound := []*operatorv1.OperatorDocument{
		anchoredOperator(topologyOperator("i1", "infer-1", constants.OperatorCapabilityInference), signer),
		topologyOperator("d1", "data-1", constants.OperatorCapabilityData),
	}
	topology, err := ResolveCampaignOperatorTopology(unbound, "", DataFleetSelection{}, nil)
	require.NoError(t, err)

	_, err = topology.WithAnchors(unbound)
	require.ErrorIs(t, err, constants.ErrConformanceAnchorInvalid, "a document that binds no key fails closed")

	_, err = topology.WithAnchors(unbound[:1])
	require.ErrorIs(t, err, constants.ErrConformanceAnchorMissing, "a session absent from the registry fails closed")
}

func TestCampaignOperatorTopology_ValidateAnchoredRejectsAnchorForAnotherRuntime(t *testing.T) {
	signer := oracletest.NewSigner(t)
	topology := testOperatorTopology("infer-1", "data-1")
	topology.Inference.Anchor = signer.Anchor(topology.Inference.OperatorID)
	topology.Fleet[0].Anchor = signer.Anchor("operator-other")

	require.ErrorIs(t, topology.ValidateAnchored(), constants.ErrConformanceAnchorMissing)
}

func TestCampaignOperatorTopology_ForScenarioRunsAFleetScenarioOnItsOwnPositions(t *testing.T) {
	run := fleetOf(
		CampaignOperatorRuntime{OperatorID: "inf-op", OperatorSessionID: "inf-session"},
		testDataMember("op-a", "op-a-session", "/srv/a"),
		testDataMember("op-b", "op-b-session", "/srv/b"),
		testDataMember("op-c", "op-c-session", "/srv/c"),
	)

	scoped, err := run.ForScenario(ScenarioFleet{MinOperators: 2, DeployTargets: 1})
	require.NoError(t, err)
	require.Len(t, scoped.Fleet, 2, "a deploy joins at [3], the position the gold names")
	assert.Equal(t, "op-a", scoped.Fleet[0].OperatorID)
	assert.Equal(t, "op-b", scoped.Fleet[1].OperatorID)
	assert.Len(t, run.Fleet, 3, "the run's frozen roster is not narrowed")

	whole, err := run.ForScenario(ScenarioFleet{})
	require.NoError(t, err)
	assert.Len(t, whole.Fleet, 3, "a scenario that declares no fleet runs on any roster")

	_, err = run.ForScenario(ScenarioFleet{MinOperators: 4})
	require.ErrorIs(t, err, constants.ErrHarnessRosterTooSmall)
}

func TestResolveCampaignOperatorTopologyWithJudge_SplitsSubjectAndJudgeOperators(t *testing.T) {
	subjectSigner := oracletest.NewSigner(t)
	judgeSigner := oracletest.NewSigner(t)

	nebiusOp := anchoredOperator(topologyOperator("op-nebius", "sess-nebius", constants.OperatorCapabilityData, constants.OperatorCapabilityInference), subjectSigner)
	nebiusOp.RuntimeConfig.InferenceHostedProviders = []string{constants.InferenceProviderNebius}

	llamaOp := anchoredOperator(topologyOperator("op-beepboop", "sess-beepboop", constants.OperatorCapabilityData, constants.OperatorCapabilityInference), judgeSigner)
	llamaOp.RuntimeConfig.InferenceLlamacppEndpoint = "http://127.0.0.1:11481"

	operators := []*operatorv1.OperatorDocument{nebiusOp, llamaOp}

	topology, err := ResolveCampaignOperatorTopologyWithJudge(
		operators,
		"sess-nebius",
		DataFleetSelection{OperatorIDs: []string{"op-nebius"}},
		[]string{constants.InferenceProviderNebius},
		[]string{constants.InferenceProviderLlamaCpp},
	)
	require.NoError(t, err)
	assert.Equal(t, "op-nebius", topology.Inference.OperatorID)
	assert.Equal(t, "sess-nebius", topology.Inference.OperatorSessionID)
	assert.True(t, topology.HasSeparateJudgeInference())
	assert.Equal(t, "op-beepboop", topology.EffectiveJudgeInference().OperatorID)
	assert.Equal(t, "sess-beepboop", topology.EffectiveJudgeInference().OperatorSessionID)

	anchored, err := topology.WithAnchors(operators)
	require.NoError(t, err)
	require.NoError(t, anchored.ValidateAnchored())
	assert.Equal(t, subjectSigner.KeyID, anchored.Inference.Anchor.GetKeyId())
	assert.Equal(t, judgeSigner.KeyID, anchored.JudgeInference.Anchor.GetKeyId())

	// When one operator serves both subject and judge, JudgeInference stays empty.
	llamaWithNebius := anchoredOperator(topologyOperator("op-beepboop", "sess-beepboop", constants.OperatorCapabilityData, constants.OperatorCapabilityInference), judgeSigner)
	llamaWithNebius.RuntimeConfig.InferenceLlamacppEndpoint = "http://127.0.0.1:11481"
	llamaWithNebius.RuntimeConfig.InferenceHostedProviders = []string{constants.InferenceProviderNebius}
	combined, err := ResolveCampaignOperatorTopologyWithJudge(
		[]*operatorv1.OperatorDocument{llamaWithNebius},
		"",
		DataFleetSelection{OperatorIDs: []string{"op-beepboop"}},
		[]string{constants.InferenceProviderNebius},
		[]string{constants.InferenceProviderLlamaCpp},
	)
	require.NoError(t, err)
	assert.False(t, combined.HasSeparateJudgeInference())
	assert.Equal(t, "op-beepboop", combined.EffectiveJudgeInference().OperatorID)
}

func TestResolveCampaignOperatorTopologyWithJudgeSession_PinsExplicitJudgeAmongMultipleLlamaCpp(t *testing.T) {
	t.Parallel()
	subjectSigner := oracletest.NewSigner(t)
	beepSigner := oracletest.NewSigner(t)
	livingSigner := oracletest.NewSigner(t)

	metaOp := anchoredOperator(topologyOperator("op-meta", "sess-meta", constants.OperatorCapabilityData, constants.OperatorCapabilityInference), subjectSigner)
	metaOp.RuntimeConfig.InferenceHostedProviders = []string{constants.InferenceProviderMeta}

	beepOp := anchoredOperator(topologyOperator("op-beepboop", "sess-beepboop", constants.OperatorCapabilityData, constants.OperatorCapabilityInference), beepSigner)
	beepOp.RuntimeConfig.InferenceLlamacppEndpoint = "http://127.0.0.1:11481"

	livingOp := anchoredOperator(topologyOperator("op-livingroom", "sess-livingroom", constants.OperatorCapabilityData, constants.OperatorCapabilityInference), livingSigner)
	livingOp.RuntimeConfig.InferenceLlamacppEndpoint = "http://127.0.0.1:11480"

	operators := []*operatorv1.OperatorDocument{metaOp, beepOp, livingOp}

	// Without explicit judge session, two llamacpp Operators are ambiguous.
	_, err := ResolveCampaignOperatorTopologyWithJudge(
		operators,
		"sess-meta",
		DataFleetSelection{OperatorIDs: []string{"op-meta"}},
		[]string{constants.InferenceProviderMeta},
		[]string{constants.InferenceProviderLlamaCpp},
	)
	require.ErrorIs(t, err, constants.ErrInferenceOperatorAmbiguous)

	// Pinning judge session resolves hosted subject + livingroom judge cleanly.
	topology, err := ResolveCampaignOperatorTopologyWithJudgeSession(
		operators,
		"sess-meta",
		"sess-livingroom",
		DataFleetSelection{OperatorIDs: []string{"op-meta"}},
		[]string{constants.InferenceProviderMeta},
		[]string{constants.InferenceProviderLlamaCpp},
	)
	require.NoError(t, err)
	assert.Equal(t, "op-meta", topology.Inference.OperatorID)
	assert.True(t, topology.HasSeparateJudgeInference())
	assert.Equal(t, "op-livingroom", topology.EffectiveJudgeInference().OperatorID)
	assert.Equal(t, "sess-livingroom", topology.EffectiveJudgeInference().OperatorSessionID)

	// Also supports splitting two llamacpp GPUs: beepboop subject + livingroom judge.
	splitLocal, err := ResolveCampaignOperatorTopologyWithJudgeSession(
		operators,
		"sess-beepboop",
		"sess-livingroom",
		DataFleetSelection{OperatorIDs: []string{"op-meta"}},
		[]string{constants.InferenceProviderLlamaCpp},
		[]string{constants.InferenceProviderLlamaCpp},
	)
	require.NoError(t, err)
	assert.Equal(t, "op-beepboop", splitLocal.Inference.OperatorID)
	assert.True(t, splitLocal.HasSeparateJudgeInference())
	assert.Equal(t, "op-livingroom", splitLocal.EffectiveJudgeInference().OperatorID)
}

func TestResolveCampaignOperatorTopologyWithJudgeAndEscalateSession_RoutesDecisionOnlyEscalation(t *testing.T) {
	t.Parallel()
	engineSigner := oracletest.NewSigner(t)
	decisionSigner := oracletest.NewSigner(t)
	metaSigner := oracletest.NewSigner(t)

	engineOp := anchoredOperator(topologyOperator("op-engine", "sess-engine", constants.OperatorCapabilityData, constants.OperatorCapabilityInference), engineSigner)
	engineOp.RuntimeConfig.InferenceEngine = true

	decisionOp := anchoredOperator(topologyOperator("op-decision", "sess-decision", constants.OperatorCapabilityInference), decisionSigner)
	decisionOp.RuntimeConfig.InferenceLlamacppEndpoint = "http://127.0.0.1:11490"
	decisionOp.RuntimeConfig.InferenceDecisionOnly = true

	metaOp := anchoredOperator(topologyOperator("op-meta", "sess-meta", constants.OperatorCapabilityInference), metaSigner)
	metaOp.RuntimeConfig.InferenceHostedProviders = []string{constants.InferenceProviderMeta}

	operators := []*operatorv1.OperatorDocument{engineOp, decisionOp, metaOp}
	fleet := DataFleetSelection{OperatorIDs: []string{"op-engine"}}

	// Case 1: 100% local ztd-engine subject + --decision-only llamacpp primary judge + ztd-engine escalation judge.
	localTopo, err := ResolveCampaignOperatorTopologyWithJudgeAndEscalateSession(
		operators,
		"sess-engine",
		"sess-decision",
		"",
		fleet,
		[]string{constants.InferenceProviderZTDEngine},
		[]string{constants.InferenceProviderLlamaCpp},
		[]string{constants.InferenceProviderZTDEngine},
	)
	require.NoError(t, err)
	assert.Equal(t, "op-engine", localTopo.Inference.OperatorID)
	assert.Equal(t, "op-decision", localTopo.EffectiveJudgeInference().OperatorID)
	assert.True(t, localTopo.HasSeparateEscalateJudgeInference())
	assert.Equal(t, "op-engine", localTopo.EffectiveEscalateJudgeInference().OperatorID)
	anchoredLocal, err := localTopo.WithAnchors(operators)
	require.NoError(t, err)
	require.NoError(t, anchoredLocal.ValidateAnchored())

	// Case 2: ztd-engine subject + --decision-only llamacpp primary judge + hosted meta escalation judge (3 distinct Operators).
	hybridTopo, err := ResolveCampaignOperatorTopologyWithJudgeAndEscalateSession(
		operators,
		"sess-engine",
		"sess-decision",
		"",
		fleet,
		[]string{constants.InferenceProviderZTDEngine},
		[]string{constants.InferenceProviderLlamaCpp},
		[]string{constants.InferenceProviderMeta},
	)
	require.NoError(t, err)
	assert.Equal(t, "op-engine", hybridTopo.Inference.OperatorID)
	assert.Equal(t, "op-decision", hybridTopo.EffectiveJudgeInference().OperatorID)
	assert.True(t, hybridTopo.HasSeparateEscalateJudgeInference())
	assert.Equal(t, "op-meta", hybridTopo.EffectiveEscalateJudgeInference().OperatorID)
	anchoredHybrid, err := hybridTopo.WithAnchors(operators)
	require.NoError(t, err)
	require.NoError(t, anchoredHybrid.ValidateAnchored())
}

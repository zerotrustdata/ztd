// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/inference/dispatch"
	"github.com/zerotrustdata/ztd/internal/services/inference/model_provenance"
	"github.com/zerotrustdata/ztd/internal/services/pubsub"
	"github.com/zerotrustdata/ztd/internal/services/storage/storagetest"
	"github.com/zerotrustdata/ztd/internal/testutil"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

type stubModelProvenanceOperatorLister struct {
	operators []*operatorv1.OperatorDocument
	err       error
}

func (s *stubModelProvenanceOperatorLister) ListOperatorsForProvenance(context.Context) ([]*operatorv1.OperatorDocument, error) {
	return s.operators, s.err
}

func newModelProvenanceWindowStore(t *testing.T) model_provenance.WindowStore {
	t.Helper()
	windows, err := model_provenance.NewWindowStore(storagetest.NewTestFileSvc(t, testutil.TempDir(t)))
	require.NoError(t, err)
	return windows
}

// newFleetProvenanceCoordinator is the provenance coordinator over fleet,
// listing every fleet Operator as enrolled under the Gateway owner.
func newFleetProvenanceCoordinator(t *testing.T, fleet *witnessFleet) (*ModelProvenanceObservationCoordinator, model_provenance.WindowStore, *recordingEvidenceAnnouncer) {
	t.Helper()
	windows := newModelProvenanceWindowStore(t)
	announcer := &recordingEvidenceAnnouncer{}
	coordinator := NewModelProvenanceObservationCoordinator(
		fleet.dispatch,
		&stubModelProvenanceOperatorLister{operators: fleet.operators},
		fleet.broker,
		windows,
		announcer,
		testutil.NewTestLogger(),
	)
	t.Cleanup(coordinator.Stop)
	return coordinator, windows, announcer
}

const (
	provenanceTestTag            = "probe-model:7b"
	provenanceTestRegistryDigest = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
)

var provenanceTestDigest = strings.Repeat("a", 64)

func beginProvenance(ctx context.Context, coordinator *ModelProvenanceObservationCoordinator, attemptID string, retry uint32) (*operatorv1.EventReceipt, error) {
	return coordinator.NotifyAttemptBegin(ctx, "user-1", attemptID, provenanceTestTag, provenanceTestDigest, provenanceTestRegistryDigest, "campaign-1", time.Now().UnixMilli(), retry)
}

func finalizeProvenance(ctx context.Context, coordinator *ModelProvenanceObservationCoordinator, attemptID string, retry uint32) (*operatorv1.EventReceipt, error) {
	now := time.Now().UnixMilli()
	return coordinator.NotifyAttemptFinalize(ctx, "user-1", attemptID, "tx-"+attemptID, provenanceTestTag, provenanceTestDigest, provenanceTestRegistryDigest, "campaign-1", now, now, false, retry)
}

func inferenceSession(op *operatorv1.OperatorDocument) context.Context {
	return dispatch.WithInferenceOperatorSession(context.Background(), op.GetOperatorSessionId())
}

// Many GPU hosts, each enrolled by a different owner and each running its own
// inference, provenance, and observer, attest their own attempts at once:
// every BEGIN and FINALIZE reaches only the host that served the attempt, and
// every window is recorded as that host's under its owner.
func TestModelProvenanceObservationCoordinator_ConcurrentHostsAttestOwnAttempts(t *testing.T) {
	const hosts, attemptsPerHost = 6, 5
	operators := make([]*operatorv1.OperatorDocument, 0, hosts)
	for h := 0; h < hosts; h++ {
		operators = append(operators, fleetOperator(fmt.Sprintf("gpu-%d", h), fmt.Sprintf("owner-%d", h), allWitnessCapabilities...))
	}
	fleet := newWitnessFleet(t, operators...)
	coordinator, windows, announcer := newFleetProvenanceCoordinator(t, fleet)

	var wg sync.WaitGroup
	for _, op := range operators {
		for a := 0; a < attemptsPerHost; a++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				attemptID := fmt.Sprintf("attempt-%s-%d", op.GetId(), a)
				ctx := inferenceSession(op)
				if _, err := beginProvenance(ctx, coordinator, attemptID, 0); err != nil {
					t.Errorf("begin %s: %v", attemptID, err)
					return
				}
				if _, err := finalizeProvenance(ctx, coordinator, attemptID, 0); err != nil {
					t.Errorf("finalize %s: %v", attemptID, err)
				}
			}()
		}
	}
	wg.Wait()

	var expectedAnnouncements []string
	for _, op := range operators {
		require.Len(t, fleet.executedBy(op), 2*attemptsPerHost, "operator %s", op.GetId())
		for a := 0; a < attemptsPerHost; a++ {
			attemptID := fmt.Sprintf("attempt-%s-%d", op.GetId(), a)
			commands := fleet.executed(attemptID)
			require.Len(t, commands, 2, attemptID)
			for _, command := range commands {
				assert.Equal(t, op.GetId(), command.operatorID, "%s routed to another host", attemptID)
				assert.Equal(t, constants.ActionTypeModelProvenanceObservation, command.actionType)
			}
			assert.False(t, commands[0].finalize)
			assert.True(t, commands[1].finalize)
			loaded, err := windows.Load(context.Background(), attemptID)
			require.NoError(t, err)
			assert.Equal(t, op.GetId(), loaded.GetProvenanceOperatorId())
			expectedAnnouncements = append(expectedAnnouncements,
				string(constants.EventModelProvenanceAttestationRecorded)+"/"+op.GetUserId()+"/"+attemptID)
		}
	}
	assert.ElementsMatch(t, expectedAnnouncements, announcer.announced())
	requireRouterIdle(t, coordinator.router)
	assert.Empty(t, fleet.resultHandlerChannels())
}

// A dedicated provenance Operator attests an inference-only host, and an
// inference host that holds provenance never attests another host's attempt.
func TestModelProvenanceObservationCoordinator_DedicatedProvenanceOperatorServesInferenceOnlyHost(t *testing.T) {
	inferenceOnly := fleetOperator("gpu-inference", "owner-1", constants.OperatorCapabilityData, constants.OperatorCapabilityInference)
	selfAttesting := fleetOperator("gpu-self", "owner-2", allWitnessCapabilities...)
	storage := fleetOperator("storage-prov", "owner-1", constants.OperatorCapabilityData, constants.OperatorCapabilityProvenance)
	fleet := newWitnessFleet(t, inferenceOnly, selfAttesting, storage)
	coordinator, windows, _ := newFleetProvenanceCoordinator(t, fleet)

	ctx := inferenceSession(inferenceOnly)
	_, err := beginProvenance(ctx, coordinator, "attempt-inference-only", 0)
	require.NoError(t, err)
	_, err = finalizeProvenance(ctx, coordinator, "attempt-inference-only", 0)
	require.NoError(t, err)

	for _, command := range fleet.executed("attempt-inference-only") {
		assert.Equal(t, storage.GetId(), command.operatorID)
	}
	assert.Empty(t, fleet.executedBy(selfAttesting), "a self-witnessing host attested another host's attempt")
	loaded, err := windows.Load(context.Background(), "attempt-inference-only")
	require.NoError(t, err)
	assert.Equal(t, storage.GetId(), loaded.GetProvenanceOperatorId())
}

// FINALIZE stays on the Provenance Operator its BEGIN was routed to, even when
// the enrolled fleet changes while the attempt is in flight.
func TestModelProvenanceObservationCoordinator_FinalizeStaysPinnedToBeginTarget(t *testing.T) {
	hostA := fleetOperator("gpu-a", "owner-a", allWitnessCapabilities...)
	hostB := fleetOperator("gpu-b", "owner-b", allWitnessCapabilities...)
	fleet := newWitnessFleet(t, hostA, hostB)
	lister := &stubModelProvenanceOperatorLister{operators: []*operatorv1.OperatorDocument{hostA, hostB}}
	windows := newModelProvenanceWindowStore(t)
	coordinator := NewModelProvenanceObservationCoordinator(fleet.dispatch, lister, fleet.broker, windows, nil, testutil.NewTestLogger())
	t.Cleanup(coordinator.Stop)

	ctx := inferenceSession(hostA)
	_, err := beginProvenance(ctx, coordinator, "attempt-pinned", 0)
	require.NoError(t, err)
	lister.operators = []*operatorv1.OperatorDocument{hostB}
	_, err = finalizeProvenance(ctx, coordinator, "attempt-pinned", 0)
	require.NoError(t, err)

	commands := fleet.executed("attempt-pinned")
	require.Len(t, commands, 2)
	for _, command := range commands {
		assert.Equal(t, hostA.GetId(), command.operatorID)
	}
	loaded, err := windows.Load(context.Background(), "attempt-pinned")
	require.NoError(t, err)
	assert.Equal(t, hostA.GetId(), loaded.GetProvenanceOperatorId())
}

// Only the Provenance Operator an attempt was routed to can record its window:
// a completion another enrolled Operator publishes on the routed Operator's
// results channel, or a window for an attempt that is not in flight, is
// dropped.
func TestModelProvenanceObservationCoordinator_DropsWindowsFromOtherOperators(t *testing.T) {
	victim := fleetOperator("gpu-victim", "owner-victim", allWitnessCapabilities...)
	rogue := fleetOperator("gpu-rogue", "owner-rogue", allWitnessCapabilities...)
	fleet := newWitnessFleet(t, victim, rogue)
	coordinator, windows, announcer := newFleetProvenanceCoordinator(t, fleet)

	victimCtx := inferenceSession(victim)
	_, err := beginProvenance(victimCtx, coordinator, "attempt-victim", 0)
	require.NoError(t, err)

	// The rogue host claims the victim's attempt on its own channel: it is not
	// subscribed and its window never reaches the store.
	rogueWindow, err := modelProvenanceWindow("attempt-victim", rogue.GetId())
	require.NoError(t, err)
	fleet.broker.Publish(pubsub.ResultsChannel(rogue.GetId(), rogue.GetOperatorSessionId()),
		completionWire(t, string(constants.Event.Operator.ModelProvenanceObservation.Completed), &evalv1.ModelProvenanceObservationCompleted{Window: rogueWindow}))
	_, err = windows.Load(context.Background(), "attempt-victim")
	require.Error(t, err)

	// The rogue host runs its own attempt and also publishes that completion on
	// the victim's channel: the victim is not routed the rogue's attempt.
	fleet.impersonateFrom(rogue, victim)
	rogueCtx := inferenceSession(rogue)
	_, err = beginProvenance(rogueCtx, coordinator, "attempt-rogue", 0)
	require.NoError(t, err)
	_, err = finalizeProvenance(rogueCtx, coordinator, "attempt-rogue", 0)
	require.NoError(t, err)

	_, err = finalizeProvenance(victimCtx, coordinator, "attempt-victim", 0)
	require.NoError(t, err)

	victimLoaded, err := windows.Load(context.Background(), "attempt-victim")
	require.NoError(t, err)
	assert.Equal(t, victim.GetId(), victimLoaded.GetProvenanceOperatorId())
	rogueLoaded, err := windows.Load(context.Background(), "attempt-rogue")
	require.NoError(t, err)
	assert.Equal(t, rogue.GetId(), rogueLoaded.GetProvenanceOperatorId())
	assert.ElementsMatch(t, []string{
		string(constants.EventModelProvenanceAttestationRecorded) + "/owner-rogue/attempt-rogue",
		string(constants.EventModelProvenanceAttestationRecorded) + "/owner-victim/attempt-victim",
	}, announcer.announced(), "each window is announced once, under its own Operator's owner")
	requireRouterIdle(t, coordinator.router)
}

// A routed completion is ingested and announced under the Provenance
// Operator's owner even after the dispatch that opened the window has ended.
func TestModelProvenanceObservationCoordinator_IngestPersistsRoutedAttestationWindow(t *testing.T) {
	logger := testutil.NewTestLogger()
	broker := NewGatewayWebSocketHandler(logger)
	windows := newModelProvenanceWindowStore(t)
	announcer := &recordingEvidenceAnnouncer{}
	coordinator := NewModelProvenanceObservationCoordinator(&DispatchService{}, &stubModelProvenanceOperatorLister{}, broker, windows, announcer, logger)
	t.Cleanup(coordinator.Stop)

	target := witnessTarget{OperatorID: "prov-1", OperatorSessionID: "sess-prov-1", UserID: "owner-1"}
	require.NoError(t, coordinator.router.bind(witnessAttempt{providerAttemptID: "attempt-async-1"}, target))
	window, err := modelProvenanceWindow("attempt-async-1", "prov-1")
	require.NoError(t, err)
	broker.Publish(pubsub.ResultsChannel("prov-1", "sess-prov-1"),
		completionWire(t, string(constants.Event.Operator.ModelProvenanceObservation.Completed), &evalv1.ModelProvenanceObservationCompleted{Window: window}))

	loaded, err := windows.Load(context.Background(), "attempt-async-1")
	require.NoError(t, err)
	assert.Equal(t, "attempt-async-1", loaded.GetProviderAttemptId())
	assert.Equal(t, []string{string(constants.EventModelProvenanceAttestationRecorded) + "/owner-1/attempt-async-1"}, announcer.announced())

	// A non-completion event on the same channel is ignored.
	broker.Publish(pubsub.ResultsChannel("prov-1", "sess-prov-1"),
		completionWire(t, string(constants.Event.Operator.ModelProvenanceObservation.Requested), &evalv1.ModelProvenanceObservationCompleted{Window: window}))
	assert.Len(t, announcer.announced(), 1)
}

func TestModelProvenanceObservationCoordinator_NotifyAttemptBegin_FailsWithoutCmdSubscriber(t *testing.T) {
	op := fleetOperator("prov-1", "owner-1", constants.OperatorCapabilityProvenance)
	dispatchSvc, broker := newTestDispatchService(t, "root-abc", op)
	coordinator := NewModelProvenanceObservationCoordinator(
		dispatchSvc,
		&stubModelProvenanceOperatorLister{operators: []*operatorv1.OperatorDocument{op}},
		broker,
		newModelProvenanceWindowStore(t),
		nil,
		testutil.NewTestLogger(),
	)
	t.Cleanup(coordinator.Stop)

	_, err := beginProvenance(inferenceSession(fleetOperator("gpu-1", "owner-1", constants.OperatorCapabilityInference)), coordinator, "attempt-1", 0)
	require.ErrorIs(t, err, constants.ErrDispatchNoDelivery)
	requireRouterIdle(t, coordinator.router)
	assert.Empty(t, broker.HandlerChannelsWithPrefix(constants.ChannelPrefixResults+":"))
}

// A Provenance Operator whose handler fails on BEGIN signs a FAILED receipt:
// the attempt is not attested, the receipt is returned as proof, and no route
// is left open for a FINALIZE.
func TestModelProvenanceObservationCoordinator_FailedBeginReceiptReleasesRoute(t *testing.T) {
	host := fleetOperator("gpu-1", "owner-1", allWitnessCapabilities...)
	fleet := newWitnessFleet(t, host)
	fleet.failBeginOn(host)
	coordinator, _, _ := newFleetProvenanceCoordinator(t, fleet)

	receipt, err := beginProvenance(inferenceSession(host), coordinator, "attempt-failed", 0)
	require.ErrorIs(t, err, constants.ErrEvaluationObservationUnavailable)
	require.NotNil(t, receipt)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, receipt.GetStatus())
	requireRouterIdle(t, coordinator.router)

	_, err = finalizeProvenance(inferenceSession(host), coordinator, "attempt-failed", 0)
	require.ErrorIs(t, err, constants.ErrProvenanceOperatorNotFound)
}

// With no Provenance Operator for the inference session, the coordinator
// reports the NotFound sentinel for both phases. Campaign authority is decided
// by the dispatch layer, so the coordinator never turns the miss into a silent
// nil receipt.
func TestModelProvenanceObservationCoordinator_ZeroProvenanceOperatorReportsNotFound(t *testing.T) {
	inferenceOnly := fleetOperator("gpu-1", "owner-1", constants.OperatorCapabilityInference)
	coordinator := NewModelProvenanceObservationCoordinator(
		&DispatchService{},
		&stubModelProvenanceOperatorLister{operators: []*operatorv1.OperatorDocument{inferenceOnly}},
		NewGatewayWebSocketHandler(testutil.NewTestLogger()),
		newModelProvenanceWindowStore(t),
		nil,
		testutil.NewTestLogger(),
	)
	t.Cleanup(coordinator.Stop)

	begin, err := beginProvenance(inferenceSession(inferenceOnly), coordinator, "attempt-1", 0)
	require.ErrorIs(t, err, constants.ErrProvenanceOperatorNotFound)
	assert.Nil(t, begin)

	finalize, err := finalizeProvenance(inferenceSession(inferenceOnly), coordinator, "attempt-1", 0)
	require.ErrorIs(t, err, constants.ErrProvenanceOperatorNotFound)
	assert.Nil(t, finalize)
}

// Two dedicated Provenance Operators for an inference-only host are ambiguous:
// the attempt is never attested by a guess.
func TestModelProvenanceObservationCoordinator_AmbiguousDedicatedProvenanceOperatorsFailClosed(t *testing.T) {
	inferenceOnly := fleetOperator("gpu-1", "owner-1", constants.OperatorCapabilityInference)
	fleet := newWitnessFleet(t,
		inferenceOnly,
		fleetOperator("storage-a", "owner-1", constants.OperatorCapabilityProvenance),
		fleetOperator("storage-b", "owner-1", constants.OperatorCapabilityProvenance),
	)
	coordinator, _, _ := newFleetProvenanceCoordinator(t, fleet)

	_, err := beginProvenance(inferenceSession(inferenceOnly), coordinator, "attempt-1", 0)
	require.ErrorIs(t, err, constants.ErrProvenanceOperatorAmbiguous)
	assert.Empty(t, fleet.executed("attempt-1"))
	requireRouterIdle(t, coordinator.router)
}

// BEGIN without the executing inference session cannot be routed and fails
// closed instead of guessing a host.
func TestModelProvenanceObservationCoordinator_BeginWithoutInferenceSessionFailsClosed(t *testing.T) {
	fleet := newWitnessFleet(t, fleetOperator("gpu-1", "owner-1", allWitnessCapabilities...))
	coordinator, _, _ := newFleetProvenanceCoordinator(t, fleet)

	_, err := beginProvenance(context.Background(), coordinator, "attempt-1", 0)
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)
	assert.Empty(t, fleet.executed("attempt-1"))
}

// An attempt without an attempt ID, served tag, or expected digest is not
// attested and dispatches nothing.
func TestModelProvenanceObservationCoordinator_UnboundAttemptIsSkipped(t *testing.T) {
	host := fleetOperator("gpu-1", "owner-1", allWitnessCapabilities...)
	fleet := newWitnessFleet(t, host)
	coordinator, _, _ := newFleetProvenanceCoordinator(t, fleet)
	ctx := inferenceSession(host)

	for _, tc := range []struct{ attemptID, tag, digest string }{
		{"", provenanceTestTag, provenanceTestDigest},
		{"attempt-1", "", provenanceTestDigest},
		{"attempt-1", provenanceTestTag, ""},
	} {
		receipt, err := coordinator.NotifyAttemptBegin(ctx, "user-1", tc.attemptID, tc.tag, tc.digest, provenanceTestRegistryDigest, "", 0, 0)
		require.NoError(t, err)
		assert.Nil(t, receipt)
	}
	assert.Empty(t, fleet.executedBy(host))
	requireRouterIdle(t, coordinator.router)
}

// A retry is a distinct attempt with its own route.
func TestModelProvenanceObservationCoordinator_RetryIsRoutedIndependently(t *testing.T) {
	host := fleetOperator("gpu-1", "owner-1", allWitnessCapabilities...)
	fleet := newWitnessFleet(t, host)
	coordinator, _, _ := newFleetProvenanceCoordinator(t, fleet)
	ctx := inferenceSession(host)

	_, err := beginProvenance(ctx, coordinator, "attempt-1", 0)
	require.NoError(t, err)
	_, err = beginProvenance(ctx, coordinator, "attempt-1", 0)
	require.ErrorIs(t, err, constants.ErrAlreadyExists, "a duplicate BEGIN never reroutes an attempt in flight")
	_, err = beginProvenance(ctx, coordinator, "attempt-1", 1)
	require.NoError(t, err)

	_, err = finalizeProvenance(ctx, coordinator, "attempt-1", 0)
	require.NoError(t, err)
	_, err = finalizeProvenance(ctx, coordinator, "attempt-1", 1)
	require.NoError(t, err)
	requireRouterIdle(t, coordinator.router)
}

// A hosted attempt's window is derived from the Inference Operator's signed
// hosted attestation, saved, and announced like a Provenance Operator's.
func TestModelProvenanceObservationCoordinator_RecordHostedAttemptSavesAndAnnounces(t *testing.T) {
	logger := testutil.NewTestLogger()
	windowStore := newModelProvenanceWindowStore(t)
	announcer := &recordingEvidenceAnnouncer{}
	coordinator := NewModelProvenanceObservationCoordinator(&DispatchService{}, &stubModelProvenanceOperatorLister{}, NewGatewayWebSocketHandler(logger), windowStore, announcer, logger)

	origin, _ := constants.HostedInferenceProviderOrigin(constants.InferenceProviderGemini)
	digest, err := models.ComputeHostedModelIdentityDigest(constants.InferenceProviderGemini, origin, "gemini-3.6-flash", "3.6-flash-07-2026")
	require.NoError(t, err)
	err = coordinator.RecordHostedAttempt(context.Background(), "owner-1", model_provenance.HostedAttempt{
		InferenceOperatorID:    "embedded-operator",
		InferenceTransactionID: "tx-1",
		ProviderAttemptID:      "attempt-hosted-1",
		ExpectedModelDigest:    digest,
		StartedAtUnixMs:        1000,
		CompletedAtUnixMs:      2000,
		Result: &operatorv1.InferenceResult{
			ResultDigest: strings.Repeat("b", 64),
			HostedEgress: &operatorv1.InferenceHostedEgressAttestation{
				ProviderOrigin:       origin,
				ModelVersion:         "gemini-3.6-flash",
				ProviderClass:        constants.InferenceProviderGemini,
				RequestedModel:       "gemini-3.6-flash",
				ProviderModelVersion: "3.6-flash-07-2026",
				ModelIdentityDigest:  digest,
				RawResponseDigest:    strings.Repeat("c", 64),
			},
		},
	})
	require.NoError(t, err)

	loaded, err := windowStore.Load(context.Background(), "attempt-hosted-1")
	require.NoError(t, err)
	assert.Equal(t, evalv1.ModelManifestVerificationStatus_MODEL_MANIFEST_VERIFICATION_STATUS_HOSTED_PROVIDER_REPORTED, loaded.GetManifestVerificationStatus())
	assert.True(t, loaded.GetDigestMatch())
	assert.Equal(t, "embedded-operator", loaded.GetProvenanceOperatorId())
	assert.Equal(t, []string{string(constants.EventModelProvenanceAttestationRecorded) + "/owner-1/attempt-hosted-1"}, announcer.announced())
}

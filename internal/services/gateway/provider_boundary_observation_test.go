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
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/inference/provider_observer"
	"github.com/zerotrustdata/ztd/internal/services/pubsub"
	"github.com/zerotrustdata/ztd/internal/services/storage/storagetest"
	"github.com/zerotrustdata/ztd/internal/testutil"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

type stubProviderBoundaryOperatorLister struct {
	operators []*operatorv1.OperatorDocument
	err       error
}

func (s *stubProviderBoundaryOperatorLister) ListOperatorsForObservation(context.Context) ([]*operatorv1.OperatorDocument, error) {
	return s.operators, s.err
}

// mutableProviderBoundaryOperatorLister is an enrolled fleet that changes
// while attempts are in flight.
type mutableProviderBoundaryOperatorLister struct {
	mu        sync.Mutex
	operators []*operatorv1.OperatorDocument
}

func (l *mutableProviderBoundaryOperatorLister) ListOperatorsForObservation(context.Context) ([]*operatorv1.OperatorDocument, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]*operatorv1.OperatorDocument(nil), l.operators...), nil
}

func (l *mutableProviderBoundaryOperatorLister) set(operators ...*operatorv1.OperatorDocument) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.operators = operators
}

func newProviderBoundaryWindowStore(t *testing.T) provider_observer.WindowStore {
	t.Helper()
	windows, err := provider_observer.NewWindowStore(storagetest.NewTestFileSvc(t, testutil.TempDir(t)))
	require.NoError(t, err)
	return windows
}

// newFleetObservationCoordinator is the provider-boundary coordinator over
// fleet, listing every fleet Operator as enrolled under the Gateway owner.
func newFleetObservationCoordinator(t *testing.T, fleet *witnessFleet) (*ProviderBoundaryObservationCoordinator, provider_observer.WindowStore, *recordingEvidenceAnnouncer) {
	t.Helper()
	windows := newProviderBoundaryWindowStore(t)
	announcer := &recordingEvidenceAnnouncer{}
	coordinator := NewProviderBoundaryObservationCoordinator(
		fleet.dispatch,
		&stubProviderBoundaryOperatorLister{operators: fleet.operators},
		fleet.broker,
		windows,
		announcer,
		testutil.NewTestLogger(),
	)
	t.Cleanup(coordinator.Stop)
	return coordinator, windows, announcer
}

func beginObservation(ctx context.Context, coordinator *ProviderBoundaryObservationCoordinator, attemptID string, retry uint32) (*operatorv1.EventReceipt, error) {
	return coordinator.NotifyAttemptBegin(ctx, "user-1", attemptID, time.Now().UnixMilli(), retry)
}

func finalizeObservation(ctx context.Context, coordinator *ProviderBoundaryObservationCoordinator, attemptID string, retry uint32) (*operatorv1.EventReceipt, error) {
	now := time.Now().UnixMilli()
	return coordinator.NotifyAttemptFinalize(ctx, "user-1", attemptID, "tx-"+attemptID, now, now, false, retry)
}

func observationCompletionWire(t *testing.T, window *evalv1.ProviderBoundaryObservationWindow) []byte {
	t.Helper()
	return completionWire(t, string(constants.Event.Operator.ProviderBoundaryObservation.Completed), &evalv1.ProviderBoundaryObservationCompleted{Window: window})
}

// Many GPU hosts, each enrolled by a different owner and each running its own
// inference, provenance, and observer, observe their own attempts at once,
// alongside the Gateway's embedded Operator doing the same: every BEGIN and
// FINALIZE reaches only the host that served the attempt, and every window is
// recorded as that host's under its owner.
func TestProviderBoundaryObservationCoordinator_ConcurrentHostsObserveOwnAttempts(t *testing.T) {
	const hosts, attemptsPerHost = 6, 5
	operators := []*operatorv1.OperatorDocument{embeddedFleetOperator("owner-gateway", allWitnessCapabilities...)}
	for h := 0; h < hosts; h++ {
		operators = append(operators, fleetOperator(fmt.Sprintf("gpu-%d", h), fmt.Sprintf("owner-%d", h), allWitnessCapabilities...))
	}
	fleet := newWitnessFleet(t, operators...)
	coordinator, windows, announcer := newFleetObservationCoordinator(t, fleet)

	var wg sync.WaitGroup
	for _, op := range operators {
		for a := 0; a < attemptsPerHost; a++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				attemptID := fmt.Sprintf("attempt-%s-%d", op.GetId(), a)
				ctx := inferenceSession(op)
				if _, err := beginObservation(ctx, coordinator, attemptID, 0); err != nil {
					t.Errorf("begin %s: %v", attemptID, err)
					return
				}
				if _, err := finalizeObservation(ctx, coordinator, attemptID, 0); err != nil {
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
				assert.Equal(t, constants.ActionTypeProviderBoundaryObservation, command.actionType)
			}
			assert.False(t, commands[0].finalize)
			assert.True(t, commands[1].finalize)
			loaded, err := windows.Load(context.Background(), attemptID)
			require.NoError(t, err)
			assert.Equal(t, op.GetId(), loaded.GetObserverId())
			expectedAnnouncements = append(expectedAnnouncements,
				string(constants.EventProviderBoundaryObservationRecorded)+"/"+op.GetUserId()+"/"+attemptID)
		}
	}
	assert.ElementsMatch(t, expectedAnnouncements, announcer.announced())
	requireRouterIdle(t, coordinator.router)
	assert.Empty(t, fleet.resultHandlerChannels())
}

// A dedicated observer witnesses an inference-only host, and an inference host
// that holds observer never observes another host's attempt.
func TestProviderBoundaryObservationCoordinator_DedicatedObserverServesInferenceOnlyHost(t *testing.T) {
	inferenceOnly := fleetOperator("gpu-inference", "owner-1", constants.OperatorCapabilityData, constants.OperatorCapabilityInference)
	selfObserving := fleetOperator("gpu-self", "owner-2", allWitnessCapabilities...)
	dedicated := fleetOperator("host-observer", "owner-1", constants.OperatorCapabilityObserver)
	fleet := newWitnessFleet(t, inferenceOnly, selfObserving, dedicated)
	coordinator, windows, _ := newFleetObservationCoordinator(t, fleet)

	ctx := inferenceSession(inferenceOnly)
	_, err := beginObservation(ctx, coordinator, "attempt-inference-only", 0)
	require.NoError(t, err)
	_, err = finalizeObservation(ctx, coordinator, "attempt-inference-only", 0)
	require.NoError(t, err)

	commands := fleet.executed("attempt-inference-only")
	require.Len(t, commands, 2)
	for _, command := range commands {
		assert.Equal(t, dedicated.GetId(), command.operatorID)
	}
	assert.Empty(t, fleet.executedBy(selfObserving), "a self-observing host observed another host's attempt")
	loaded, err := windows.Load(context.Background(), "attempt-inference-only")
	require.NoError(t, err)
	assert.Equal(t, dedicated.GetId(), loaded.GetObserverId())
}

// The Gateway's embedded Operator, as the one dedicated observer, witnesses an
// outbound inference-only host through the in-process processor.
func TestProviderBoundaryObservationCoordinator_EmbeddedDedicatedObserver(t *testing.T) {
	inferenceOnly := fleetOperator("gpu-inference", "owner-1", constants.OperatorCapabilityInference)
	embedded := embeddedFleetOperator("owner-1", constants.OperatorCapabilityData, constants.OperatorCapabilityObserver)
	fleet := newWitnessFleet(t, inferenceOnly, embedded)
	coordinator, windows, announcer := newFleetObservationCoordinator(t, fleet)

	ctx := inferenceSession(inferenceOnly)
	require.NoError(t, coordinator.PreflightCommandDelivery(ctx, []string{inferenceOnly.GetOperatorSessionId()}))
	_, err := beginObservation(ctx, coordinator, "attempt-1", 0)
	require.NoError(t, err)
	_, err = finalizeObservation(ctx, coordinator, "attempt-1", 0)
	require.NoError(t, err)

	for _, command := range fleet.executed("attempt-1") {
		assert.Equal(t, embedded.GetId(), command.operatorID)
	}
	loaded, err := windows.Load(context.Background(), "attempt-1")
	require.NoError(t, err)
	assert.Equal(t, embedded.GetId(), loaded.GetObserverId())
	assert.Equal(t, []string{string(constants.EventProviderBoundaryObservationRecorded) + "/owner-1/attempt-1"}, announcer.announced())
	requireRouterIdle(t, coordinator.router)
}

// FINALIZE stays on the observer its BEGIN was routed to, even when the
// enrolled fleet changes while the attempt is in flight.
func TestProviderBoundaryObservationCoordinator_FinalizeStaysPinnedToBeginTarget(t *testing.T) {
	inferenceOnly := fleetOperator("gpu-inference", "owner-1", constants.OperatorCapabilityInference)
	first := fleetOperator("observer-a", "owner-1", constants.OperatorCapabilityObserver)
	second := fleetOperator("observer-b", "owner-1", constants.OperatorCapabilityObserver)
	fleet := newWitnessFleet(t, inferenceOnly, first, second)
	lister := &mutableProviderBoundaryOperatorLister{}
	lister.set(inferenceOnly, first)
	windows := newProviderBoundaryWindowStore(t)
	coordinator := NewProviderBoundaryObservationCoordinator(fleet.dispatch, lister, fleet.broker, windows, nil, testutil.NewTestLogger())
	t.Cleanup(coordinator.Stop)

	ctx := inferenceSession(inferenceOnly)
	_, err := beginObservation(ctx, coordinator, "attempt-pinned", 0)
	require.NoError(t, err)
	// The first observer is replaced by the second mid-attempt.
	lister.set(inferenceOnly, second)
	_, err = finalizeObservation(ctx, coordinator, "attempt-pinned", 0)
	require.NoError(t, err)

	commands := fleet.executed("attempt-pinned")
	require.Len(t, commands, 2)
	for _, command := range commands {
		assert.Equal(t, first.GetId(), command.operatorID)
	}
	assert.Empty(t, fleet.executedBy(second))
	loaded, err := windows.Load(context.Background(), "attempt-pinned")
	require.NoError(t, err)
	assert.Equal(t, first.GetId(), loaded.GetObserverId())

	// The next attempt routes to the current observer.
	_, err = beginObservation(ctx, coordinator, "attempt-next", 0)
	require.NoError(t, err)
	_, err = finalizeObservation(ctx, coordinator, "attempt-next", 0)
	require.NoError(t, err)
	for _, command := range fleet.executed("attempt-next") {
		assert.Equal(t, second.GetId(), command.operatorID)
	}
	requireRouterIdle(t, coordinator.router)
}

// Only the observer an attempt was routed to can record its window: a
// completion another enrolled Operator publishes on the routed observer's
// results channel, or a window for an attempt that is not in flight, is
// dropped.
func TestProviderBoundaryObservationCoordinator_DropsWindowsFromOtherOperators(t *testing.T) {
	victim := fleetOperator("gpu-victim", "owner-victim", allWitnessCapabilities...)
	rogue := fleetOperator("gpu-rogue", "owner-rogue", allWitnessCapabilities...)
	fleet := newWitnessFleet(t, victim, rogue)
	coordinator, windows, announcer := newFleetObservationCoordinator(t, fleet)

	victimCtx := inferenceSession(victim)
	_, err := beginObservation(victimCtx, coordinator, "attempt-victim", 0)
	require.NoError(t, err)

	// The rogue host claims the victim's attempt on its own channel: it is not
	// subscribed and its window never reaches the store.
	rogueWindow, err := providerBoundaryWindow("attempt-victim", rogue.GetId())
	require.NoError(t, err)
	fleet.broker.Publish(pubsub.ResultsChannel(rogue.GetId(), rogue.GetOperatorSessionId()), observationCompletionWire(t, rogueWindow))
	_, err = windows.Load(context.Background(), "attempt-victim")
	require.Error(t, err)

	// The rogue host runs its own attempt and also publishes that completion on
	// the victim's channel: the victim is not routed the rogue's attempt.
	fleet.impersonateFrom(rogue, victim)
	rogueCtx := inferenceSession(rogue)
	_, err = beginObservation(rogueCtx, coordinator, "attempt-rogue", 0)
	require.NoError(t, err)
	_, err = finalizeObservation(rogueCtx, coordinator, "attempt-rogue", 0)
	require.NoError(t, err)

	_, err = finalizeObservation(victimCtx, coordinator, "attempt-victim", 0)
	require.NoError(t, err)

	victimLoaded, err := windows.Load(context.Background(), "attempt-victim")
	require.NoError(t, err)
	assert.Equal(t, victim.GetId(), victimLoaded.GetObserverId())
	rogueLoaded, err := windows.Load(context.Background(), "attempt-rogue")
	require.NoError(t, err)
	assert.Equal(t, rogue.GetId(), rogueLoaded.GetObserverId())
	assert.ElementsMatch(t, []string{
		string(constants.EventProviderBoundaryObservationRecorded) + "/owner-rogue/attempt-rogue",
		string(constants.EventProviderBoundaryObservationRecorded) + "/owner-victim/attempt-victim",
	}, announcer.announced(), "each window is announced once, under its own observer's owner")
	requireRouterIdle(t, coordinator.router)
}

// A routed completion that arrives after the BEGIN dispatch's context ended is
// still ingested: the window outlives the request that opened it.
func TestProviderBoundaryObservationCoordinator_IngestOutlivesBeginContext(t *testing.T) {
	host := fleetOperator("gpu-1", "owner-1", allWitnessCapabilities...)
	fleet := newWitnessFleet(t, host)
	coordinator, windows, announcer := newFleetObservationCoordinator(t, fleet)

	beginCtx, cancel := context.WithCancel(inferenceSession(host))
	_, err := beginObservation(beginCtx, coordinator, "attempt-async", 0)
	require.NoError(t, err)
	cancel()

	window, err := providerBoundaryWindow("attempt-async", host.GetId())
	require.NoError(t, err)
	fleet.broker.Publish(pubsub.ResultsChannel(host.GetId(), host.GetOperatorSessionId()), observationCompletionWire(t, window))

	loaded, err := windows.Load(context.Background(), "attempt-async")
	require.NoError(t, err)
	assert.Equal(t, host.GetId(), loaded.GetObserverId())
	assert.Equal(t, []string{string(constants.EventProviderBoundaryObservationRecorded) + "/owner-1/attempt-async"}, announcer.announced())
}

// Results-channel traffic that is not a completed window is ignored.
func TestProviderBoundaryObservationCoordinator_IngestIgnoresNonCompletions(t *testing.T) {
	host := fleetOperator("gpu-1", "owner-1", allWitnessCapabilities...)
	fleet := newWitnessFleet(t, host)
	coordinator, _, announcer := newFleetObservationCoordinator(t, fleet)

	_, err := beginObservation(inferenceSession(host), coordinator, "attempt-1", 0)
	require.NoError(t, err)
	channel := pubsub.ResultsChannel(host.GetId(), host.GetOperatorSessionId())
	window, err := providerBoundaryWindow("attempt-1", host.GetId())
	require.NoError(t, err)

	fleet.broker.Publish(channel, []byte("not an envelope"))
	fleet.broker.Publish(channel, completionWire(t, string(constants.Event.Operator.ProviderBoundaryObservation.Requested), &evalv1.ProviderBoundaryObservationCompleted{Window: window}))
	fleet.broker.Publish(channel, completionWire(t, string(constants.Event.Operator.ProviderBoundaryObservation.Completed), &evalv1.ProviderBoundaryObservationCompleted{}))
	assert.Empty(t, announcer.announced())
}

// An observer whose handler fails on BEGIN signs a FAILED receipt: the attempt
// is not observed, the receipt is returned as proof, and no route is left open
// for a FINALIZE.
func TestProviderBoundaryObservationCoordinator_FailedBeginReceiptReleasesRoute(t *testing.T) {
	host := fleetOperator("gpu-1", "owner-1", allWitnessCapabilities...)
	fleet := newWitnessFleet(t, host)
	fleet.failBeginOn(host)
	coordinator, _, _ := newFleetObservationCoordinator(t, fleet)

	receipt, err := beginObservation(inferenceSession(host), coordinator, "attempt-failed", 0)
	require.ErrorIs(t, err, constants.ErrEvaluationObservationUnavailable)
	require.NotNil(t, receipt)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, receipt.GetStatus())
	requireRouterIdle(t, coordinator.router)
	assert.Empty(t, fleet.resultHandlerChannels())

	_, err = finalizeObservation(inferenceSession(host), coordinator, "attempt-failed", 0)
	require.ErrorIs(t, err, constants.ErrProviderBoundaryObserverNotFound)
}

func TestProviderBoundaryObservationCoordinator_NotifyAttemptBegin_FailsWithoutCmdSubscriber(t *testing.T) {
	observer := fleetOperator("observer-1", "owner-1", constants.OperatorCapabilityObserver)
	dispatchSvc, broker := newTestDispatchService(t, "root-abc", observer)
	coordinator := NewProviderBoundaryObservationCoordinator(
		dispatchSvc,
		&stubProviderBoundaryOperatorLister{operators: []*operatorv1.OperatorDocument{observer}},
		broker,
		newProviderBoundaryWindowStore(t),
		nil,
		testutil.NewTestLogger(),
	)
	t.Cleanup(coordinator.Stop)

	_, err := beginObservation(inferenceSession(fleetOperator("gpu-1", "owner-1", constants.OperatorCapabilityInference)), coordinator, "attempt-1", 0)
	require.ErrorIs(t, err, constants.ErrDispatchNoDelivery)
	requireRouterIdle(t, coordinator.router)
	assert.Empty(t, broker.HandlerChannelsWithPrefix(constants.ChannelPrefixResults+":"))
}

// Selection failures fail closed before anything is dispatched or routed.
func TestProviderBoundaryObservationCoordinator_SelectionFailuresFailClosed(t *testing.T) {
	inferenceOnly := fleetOperator("gpu-1", "owner-1", constants.OperatorCapabilityInference)
	for _, tc := range []struct {
		name      string
		operators []*operatorv1.OperatorDocument
		ctx       context.Context
		want      error
	}{
		{
			name:      "no observer",
			operators: []*operatorv1.OperatorDocument{inferenceOnly},
			ctx:       inferenceSession(inferenceOnly),
			want:      constants.ErrProviderBoundaryObserverNotFound,
		},
		{
			name: "inactive self observer and no dedicated observer",
			operators: func() []*operatorv1.OperatorDocument {
				op := fleetOperator("gpu-1", "owner-1", allWitnessCapabilities...)
				op.Status = string(constants.OperatorStatusOffline)
				return []*operatorv1.OperatorDocument{op}
			}(),
			ctx:  inferenceSession(inferenceOnly),
			want: constants.ErrProviderBoundaryObserverNotFound,
		},
		{
			name: "ambiguous dedicated observers",
			operators: []*operatorv1.OperatorDocument{
				inferenceOnly,
				fleetOperator("observer-a", "owner-1", constants.OperatorCapabilityObserver),
				fleetOperator("observer-b", "owner-1", constants.OperatorCapabilityObserver),
			},
			ctx:  inferenceSession(inferenceOnly),
			want: constants.ErrProviderBoundaryObserverAmbiguous,
		},
		{
			name:      "no inference session",
			operators: []*operatorv1.OperatorDocument{fleetOperator("gpu-1", "owner-1", allWitnessCapabilities...)},
			ctx:       context.Background(),
			want:      constants.ErrMissingRequiredField,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fleet := newWitnessFleet(t, tc.operators...)
			coordinator, _, _ := newFleetObservationCoordinator(t, fleet)

			receipt, err := beginObservation(tc.ctx, coordinator, "attempt-1", 0)
			require.ErrorIs(t, err, tc.want)
			assert.Nil(t, receipt)
			assert.Empty(t, fleet.executed("attempt-1"))
			requireRouterIdle(t, coordinator.router)
		})
	}
}

func TestProviderBoundaryObservationCoordinator_ListerErrorFailsClosed(t *testing.T) {
	coordinator := NewProviderBoundaryObservationCoordinator(
		&DispatchService{},
		&stubProviderBoundaryOperatorLister{err: constants.ErrServiceUnavailable},
		NewGatewayWebSocketHandler(testutil.NewTestLogger()),
		newProviderBoundaryWindowStore(t),
		nil,
		testutil.NewTestLogger(),
	)
	t.Cleanup(coordinator.Stop)

	_, err := beginObservation(inferenceSession(fleetOperator("gpu-1", "owner-1", allWitnessCapabilities...)), coordinator, "attempt-1", 0)
	require.ErrorIs(t, err, constants.ErrServiceUnavailable)
	require.ErrorIs(t, coordinator.PreflightCommandDelivery(context.Background(), []string{"sess-gpu-1"}), constants.ErrServiceUnavailable)
}

func TestProviderBoundaryObservationCoordinator_FinalizeWithoutBeginReportsNotFound(t *testing.T) {
	host := fleetOperator("gpu-1", "owner-1", allWitnessCapabilities...)
	fleet := newWitnessFleet(t, host)
	coordinator, _, _ := newFleetObservationCoordinator(t, fleet)

	receipt, err := finalizeObservation(inferenceSession(host), coordinator, "attempt-1", 0)
	require.ErrorIs(t, err, constants.ErrProviderBoundaryObserverNotFound)
	assert.Nil(t, receipt)
	assert.Empty(t, fleet.executed("attempt-1"))
}

// An attempt without an attempt ID is not observed and dispatches nothing.
func TestProviderBoundaryObservationCoordinator_UnboundAttemptIsSkipped(t *testing.T) {
	host := fleetOperator("gpu-1", "owner-1", allWitnessCapabilities...)
	fleet := newWitnessFleet(t, host)
	coordinator, _, _ := newFleetObservationCoordinator(t, fleet)
	ctx := inferenceSession(host)

	begin, err := beginObservation(ctx, coordinator, "", 0)
	require.NoError(t, err)
	assert.Nil(t, begin)
	finalize, err := finalizeObservation(ctx, coordinator, "", 0)
	require.NoError(t, err)
	assert.Nil(t, finalize)
	assert.Empty(t, fleet.executedBy(host))
}

// A coordinator missing a dependency reports the Gateway service as
// unavailable instead of dispatching.
func TestProviderBoundaryObservationCoordinator_NotReadyIsServiceUnavailable(t *testing.T) {
	coordinator := NewProviderBoundaryObservationCoordinator(nil, nil, nil, nil, nil, testutil.NewTestLogger())
	ctx := inferenceSession(fleetOperator("gpu-1", "owner-1", allWitnessCapabilities...))

	_, err := beginObservation(ctx, coordinator, "attempt-1", 0)
	require.ErrorIs(t, err, constants.ErrServiceUnavailable)
	_, err = finalizeObservation(ctx, coordinator, "attempt-1", 0)
	require.ErrorIs(t, err, constants.ErrServiceUnavailable)
	require.ErrorIs(t, coordinator.PreflightCommandDelivery(ctx, []string{"sess-gpu-1"}), constants.ErrServiceUnavailable)
	coordinator.Stop()
}

// A retry is a distinct attempt with its own route, and a duplicate BEGIN
// never reroutes an attempt already in flight.
func TestProviderBoundaryObservationCoordinator_RetryIsRoutedIndependently(t *testing.T) {
	host := fleetOperator("gpu-1", "owner-1", allWitnessCapabilities...)
	fleet := newWitnessFleet(t, host)
	coordinator, _, _ := newFleetObservationCoordinator(t, fleet)
	ctx := inferenceSession(host)

	_, err := beginObservation(ctx, coordinator, "attempt-1", 0)
	require.NoError(t, err)
	_, err = beginObservation(ctx, coordinator, "attempt-1", 0)
	require.ErrorIs(t, err, constants.ErrAlreadyExists)
	_, err = beginObservation(ctx, coordinator, "attempt-1", 1)
	require.NoError(t, err)

	_, err = finalizeObservation(ctx, coordinator, "attempt-1", 0)
	require.NoError(t, err)
	_, err = finalizeObservation(ctx, coordinator, "attempt-1", 1)
	require.NoError(t, err)
	requireRouterIdle(t, coordinator.router)
}

// Stop drops every in-flight route and results subscription.
func TestProviderBoundaryObservationCoordinator_StopDropsRoutes(t *testing.T) {
	hostA := fleetOperator("gpu-a", "owner-a", allWitnessCapabilities...)
	hostB := fleetOperator("gpu-b", "owner-b", allWitnessCapabilities...)
	fleet := newWitnessFleet(t, hostA, hostB)
	coordinator, _, _ := newFleetObservationCoordinator(t, fleet)

	_, err := beginObservation(inferenceSession(hostA), coordinator, "attempt-a", 0)
	require.NoError(t, err)
	_, err = beginObservation(inferenceSession(hostB), coordinator, "attempt-b", 0)
	require.NoError(t, err)
	require.Len(t, fleet.resultHandlerChannels(), 2)

	coordinator.Stop()
	requireRouterIdle(t, coordinator.router)
	assert.Empty(t, fleet.resultHandlerChannels())
	_, err = finalizeObservation(inferenceSession(hostA), coordinator, "attempt-a", 0)
	require.ErrorIs(t, err, constants.ErrProviderBoundaryObserverNotFound)
}

// Delivery preflight resolves the observer of every inference session a
// campaign uses and requires each to be reachable.
func TestProviderBoundaryObservationCoordinator_PreflightCommandDelivery(t *testing.T) {
	hostA := fleetOperator("gpu-a", "owner-a", allWitnessCapabilities...)
	hostB := fleetOperator("gpu-b", "owner-b", allWitnessCapabilities...)
	inferenceOnly := fleetOperator("gpu-inference", "owner-1", constants.OperatorCapabilityInference)
	fleet := newWitnessFleet(t, hostA, hostB, inferenceOnly)
	coordinator, _, _ := newFleetObservationCoordinator(t, fleet)
	ctx := context.Background()
	sessions := []string{hostA.GetOperatorSessionId(), hostB.GetOperatorSessionId()}

	require.ErrorIs(t, coordinator.PreflightCommandDelivery(ctx, nil), constants.ErrMissingRequiredField)

	// No live connection on either observer.
	err := coordinator.PreflightCommandDelivery(ctx, sessions)
	require.ErrorIs(t, err, constants.ErrEvaluationObservationUnavailable)
	assert.Contains(t, err.Error(), hostA.GetOperatorSessionId())

	// One host connected; the other is still unreachable and named.
	fleet.subscribeWebSocket(hostA)
	require.NoError(t, coordinator.PreflightCommandDelivery(ctx, sessions[:1]))
	err = coordinator.PreflightCommandDelivery(ctx, sessions)
	require.ErrorIs(t, err, constants.ErrEvaluationObservationUnavailable)
	assert.Contains(t, err.Error(), hostB.GetOperatorSessionId())

	fleet.subscribeWebSocket(hostB)
	require.NoError(t, coordinator.PreflightCommandDelivery(ctx, sessions))

	// An inference-only host with no dedicated observer cannot be observed.
	require.ErrorIs(t, coordinator.PreflightCommandDelivery(ctx, append(sessions, inferenceOnly.GetOperatorSessionId())),
		constants.ErrProviderBoundaryObserverNotFound)
}

// An embedded observer is deliverable only while the in-process processor is
// wired.
func TestProviderBoundaryObservationCoordinator_PreflightEmbeddedObserver(t *testing.T) {
	inferenceOnly := fleetOperator("gpu-inference", "owner-1", constants.OperatorCapabilityInference)
	embedded := embeddedFleetOperator("owner-1", constants.OperatorCapabilityObserver)
	lister := &stubProviderBoundaryOperatorLister{operators: []*operatorv1.OperatorDocument{inferenceOnly, embedded}}
	sessions := []string{inferenceOnly.GetOperatorSessionId()}
	broker := NewGatewayWebSocketHandler(testutil.NewTestLogger())
	windows := newProviderBoundaryWindowStore(t)

	wired := NewProviderBoundaryObservationCoordinator(
		&DispatchService{embeddedProcessor: embeddedEnvelopeProcessorFunc(func(context.Context, []byte) (*operatorv1.EventReceipt, error) {
			return nil, constants.ErrServiceUnavailable
		})},
		lister, broker, windows, nil, testutil.NewTestLogger())
	require.NoError(t, wired.PreflightCommandDelivery(context.Background(), sessions))

	unwired := NewProviderBoundaryObservationCoordinator(&DispatchService{}, lister, broker, windows, nil, testutil.NewTestLogger())
	require.ErrorIs(t, unwired.PreflightCommandDelivery(context.Background(), sessions), constants.ErrEvaluationObservationUnavailable)
}

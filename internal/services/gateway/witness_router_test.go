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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/pubsub"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// routerIngest records every ingest call a witness router makes.
type routerIngest struct {
	mu      sync.Mutex
	calls   []routerIngestCall
	ctxErrs []error
}

type routerIngestCall struct {
	target witnessTarget
	data   string
}

func (r *routerIngest) ingest(ctx context.Context, target witnessTarget, data []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, routerIngestCall{target: target, data: string(data)})
	r.ctxErrs = append(r.ctxErrs, ctx.Err())
}

func (r *routerIngest) snapshot() []routerIngestCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]routerIngestCall(nil), r.calls...)
}

func newTestWitnessRouter(t *testing.T) (*witnessRouter, *GatewayWebSocketHandler, *routerIngest) {
	t.Helper()
	logger := testutil.NewTestLogger()
	broker := NewGatewayWebSocketHandler(logger)
	recorder := &routerIngest{}
	router := newWitnessRouter(string(constants.OperatorCapabilityObserver), broker, recorder.ingest, logger)
	t.Cleanup(router.stop)
	return router, broker, recorder
}

func routerTarget(id string) witnessTarget {
	return witnessTarget{OperatorID: id, OperatorSessionID: "sess-" + id, UserID: "owner-" + id}
}

func resultsChannelOf(target witnessTarget) string {
	return pubsub.ResultsChannel(target.OperatorID, target.OperatorSessionID)
}

func TestWitnessRouter_RoutesEachAttemptToItsOwnWitness(t *testing.T) {
	router, _, _ := newTestWitnessRouter(t)
	hostA, hostB := routerTarget("host-a"), routerTarget("host-b")
	attemptA := witnessAttempt{providerAttemptID: "attempt-a"}
	attemptB := witnessAttempt{providerAttemptID: "attempt-b"}

	require.NoError(t, router.bind(attemptA, hostA))
	require.NoError(t, router.bind(attemptB, hostB))

	got, ok := router.target(attemptA)
	require.True(t, ok)
	assert.Equal(t, hostA, got)
	got, ok = router.target(attemptB)
	require.True(t, ok)
	assert.Equal(t, hostB, got)

	assert.True(t, router.routes(hostA, "attempt-a"))
	assert.False(t, router.routes(hostA, "attempt-b"), "host-a must not be routed host-b's attempt")
	assert.True(t, router.routes(hostB, "attempt-b"))
	assert.False(t, router.routes(hostB, "attempt-a"), "host-b must not be routed host-a's attempt")
	assert.False(t, router.routes(hostA, ""), "an empty attempt ID is never routed")

	_, ok = router.target(witnessAttempt{providerAttemptID: "attempt-a", retryCount: 1})
	assert.False(t, ok, "a retry that was never bound has no route")
}

func TestWitnessRouter_RoutesMatchesAnyRetryOnTheSameTarget(t *testing.T) {
	router, _, _ := newTestWitnessRouter(t)
	host := routerTarget("host-a")
	require.NoError(t, router.bind(witnessAttempt{providerAttemptID: "attempt-a", retryCount: 2}, host))

	assert.True(t, router.routes(host, "attempt-a"))
	// The same retry identity of a session with the same operator ID but a
	// different session or owner is another witness.
	assert.False(t, router.routes(witnessTarget{OperatorID: "host-a", OperatorSessionID: "sess-other", UserID: host.UserID}, "attempt-a"))
	assert.False(t, router.routes(witnessTarget{OperatorID: "host-a", OperatorSessionID: host.OperatorSessionID, UserID: "owner-other"}, "attempt-a"))
}

func TestWitnessRouter_DuplicateBindKeepsOriginalRoute(t *testing.T) {
	router, _, _ := newTestWitnessRouter(t)
	hostA, hostB := routerTarget("host-a"), routerTarget("host-b")
	attempt := witnessAttempt{providerAttemptID: "attempt-a"}
	require.NoError(t, router.bind(attempt, hostA))

	err := router.bind(attempt, hostB)
	require.ErrorIs(t, err, constants.ErrAlreadyExists)
	assert.Contains(t, err.Error(), hostA.OperatorSessionID)

	got, ok := router.target(attempt)
	require.True(t, ok)
	assert.Equal(t, hostA, got, "a duplicate BEGIN must not reroute an attempt in flight")
	assert.False(t, router.routes(hostB, "attempt-a"))

	require.NoError(t, router.bind(witnessAttempt{providerAttemptID: "attempt-a", retryCount: 1}, hostA),
		"a retry is a distinct attempt")
}

func TestWitnessRouter_OneRefcountedSubscriptionPerWitness(t *testing.T) {
	router, broker, recorder := newTestWitnessRouter(t)
	host := routerTarget("host-a")
	first := witnessAttempt{providerAttemptID: "attempt-1"}
	second := witnessAttempt{providerAttemptID: "attempt-2"}
	require.NoError(t, router.bind(first, host))
	require.NoError(t, router.bind(second, host))

	assert.Equal(t, []string{resultsChannelOf(host)}, broker.HandlerChannelsWithPrefix(resultsChannelOf(host)))
	broker.Publish(resultsChannelOf(host), []byte("completion-1"))
	require.Len(t, recorder.snapshot(), 1, "two attempts on one witness share one subscription")

	router.release(first)
	assert.Equal(t, []string{resultsChannelOf(host)}, broker.HandlerChannelsWithPrefix(resultsChannelOf(host)),
		"the witness stays subscribed while another attempt is in flight")
	broker.Publish(resultsChannelOf(host), []byte("completion-2"))
	require.Len(t, recorder.snapshot(), 2)

	router.release(second)
	assert.Empty(t, broker.HandlerChannelsWithPrefix(resultsChannelOf(host)), "the last release unsubscribes")
	broker.Publish(resultsChannelOf(host), []byte("completion-late"))
	assert.Len(t, recorder.snapshot(), 2, "no ingest after the witness has no attempt in flight")
	requireRouterIdle(t, router)
}

func TestWitnessRouter_IngestReceivesPublishingWitnessWithLiveContext(t *testing.T) {
	router, broker, recorder := newTestWitnessRouter(t)
	hostA, hostB := routerTarget("host-a"), routerTarget("host-b")
	require.NoError(t, router.bind(witnessAttempt{providerAttemptID: "attempt-a"}, hostA))
	require.NoError(t, router.bind(witnessAttempt{providerAttemptID: "attempt-b"}, hostB))

	broker.Publish(resultsChannelOf(hostB), []byte("from-b"))
	broker.Publish(resultsChannelOf(hostA), []byte("from-a"))

	calls := recorder.snapshot()
	require.Len(t, calls, 2)
	assert.Equal(t, routerIngestCall{target: hostB, data: "from-b"}, calls[0])
	assert.Equal(t, routerIngestCall{target: hostA, data: "from-a"}, calls[1])
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	for _, err := range recorder.ctxErrs {
		assert.NoError(t, err, "ingest must not inherit a dispatch context")
	}
}

func TestWitnessRouter_ReleaseUnknownAttemptIsNoop(t *testing.T) {
	router, broker, _ := newTestWitnessRouter(t)
	host := routerTarget("host-a")
	attempt := witnessAttempt{providerAttemptID: "attempt-a"}
	require.NoError(t, router.bind(attempt, host))

	router.release(witnessAttempt{providerAttemptID: "attempt-unknown"})
	router.release(witnessAttempt{providerAttemptID: "attempt-a", retryCount: 1})
	_, ok := router.target(attempt)
	assert.True(t, ok)
	assert.NotEmpty(t, broker.HandlerChannelsWithPrefix(resultsChannelOf(host)))

	router.release(attempt)
	router.release(attempt)
	requireRouterIdle(t, router)
	assert.Empty(t, broker.HandlerChannelsWithPrefix(resultsChannelOf(host)))
}

func TestWitnessRouter_StopUnsubscribesEverythingAndRebindResubscribes(t *testing.T) {
	router, broker, recorder := newTestWitnessRouter(t)
	hostA, hostB := routerTarget("host-a"), routerTarget("host-b")
	require.NoError(t, router.bind(witnessAttempt{providerAttemptID: "attempt-a"}, hostA))
	require.NoError(t, router.bind(witnessAttempt{providerAttemptID: "attempt-b"}, hostB))

	router.stop()
	requireRouterIdle(t, router)
	assert.Empty(t, broker.HandlerChannelsWithPrefix(constants.ChannelPrefixResults+":"))
	broker.Publish(resultsChannelOf(hostA), []byte("after-stop"))
	assert.Empty(t, recorder.snapshot())

	require.NoError(t, router.bind(witnessAttempt{providerAttemptID: "attempt-a"}, hostA))
	broker.Publish(resultsChannelOf(hostA), []byte("after-rebind"))
	assert.Equal(t, []routerIngestCall{{target: hostA, data: "after-rebind"}}, recorder.snapshot())
}

// Many witnesses binding, publishing, and releasing at once leave no route,
// subscription, or handler behind, and every completion reaches only the
// witness it was published by.
func TestWitnessRouter_ConcurrentFleetLeavesNothingBehind(t *testing.T) {
	router, broker, recorder := newTestWitnessRouter(t)
	const witnesses, attemptsPerWitness = 8, 50

	var wg sync.WaitGroup
	for w := 0; w < witnesses; w++ {
		target := routerTarget(fmt.Sprintf("host-%d", w))
		for a := 0; a < attemptsPerWitness; a++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				attempt := witnessAttempt{providerAttemptID: fmt.Sprintf("%s-attempt-%d", target.OperatorID, a)}
				if err := router.bind(attempt, target); err != nil {
					t.Errorf("bind %s: %v", attempt.providerAttemptID, err)
					return
				}
				if !router.routes(target, attempt.providerAttemptID) {
					t.Errorf("attempt %s not routed to %s", attempt.providerAttemptID, target.OperatorID)
				}
				broker.Publish(resultsChannelOf(target), []byte(target.OperatorID))
				router.release(attempt)
			}()
		}
	}
	wg.Wait()

	requireRouterIdle(t, router)
	assert.Empty(t, broker.HandlerChannelsWithPrefix(constants.ChannelPrefixResults+":"))
	calls := recorder.snapshot()
	assert.NotEmpty(t, calls)
	for _, call := range calls {
		assert.Equal(t, call.target.OperatorID, call.data, "a completion was ingested as another witness's")
	}
}

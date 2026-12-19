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
	"log/slog"
	"sync"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/pubsub"
)

// witnessTarget is the Operator session that witnesses one attempt: the
// provider-boundary observer or the model provenance Operator its BEGIN was
// routed to.
type witnessTarget struct {
	OperatorID        string
	OperatorSessionID string
	UserID            string
}

// witnessAttempt identifies one dispatched provider attempt.
type witnessAttempt struct {
	providerAttemptID string
	retryCount        uint32
}

type witnessSubscription struct {
	unregister func()
	attempts   int
}

// witnessRouter pins each attempt to the witness its BEGIN was routed to, so
// FINALIZE reaches the same Operator session however many witnesses are
// enrolled and however many attempts run at once. It listens on a witness's
// results channel only while that witness has an attempt in flight, and its
// ingest callback accepts a completion only from the witness the attempt was
// routed to: one enrolled Operator cannot record another attempt's window.
//
// A witness publishes its completion before it signs the FINALIZE receipt, on
// the same ordered connection, and the Gateway runs in-process handlers
// synchronously; release after FINALIZE returns therefore never drops the
// completion that FINALIZE produced.
type witnessRouter struct {
	kind   string
	pubsub *GatewayWebSocketHandler
	ingest func(ctx context.Context, target witnessTarget, data []byte)
	logger *slog.Logger

	mu            sync.Mutex
	bound         map[witnessAttempt]witnessTarget
	subscriptions map[witnessTarget]*witnessSubscription
}

func newWitnessRouter(
	kind string,
	broker *GatewayWebSocketHandler,
	ingest func(ctx context.Context, target witnessTarget, data []byte),
	logger *slog.Logger,
) *witnessRouter {
	return &witnessRouter{
		kind:          kind,
		pubsub:        broker,
		ingest:        ingest,
		logger:        logger,
		bound:         make(map[witnessAttempt]witnessTarget),
		subscriptions: make(map[witnessTarget]*witnessSubscription),
	}
}

// bind routes attempt to target and subscribes to the target's results
// channel when it is the target's first attempt in flight. An attempt already
// in flight is not rebound.
func (r *witnessRouter) bind(attempt witnessAttempt, target witnessTarget) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.bound[attempt]; ok {
		return fmt.Errorf("%s witness: attempt %s retry %d already routed to operator session %s: %w",
			r.kind, attempt.providerAttemptID, attempt.retryCount, existing.OperatorSessionID, constants.ErrAlreadyExists)
	}
	sub, ok := r.subscriptions[target]
	if !ok {
		resultsChannel := pubsub.ResultsChannel(target.OperatorID, target.OperatorSessionID)
		unregister := r.pubsub.RegisterHandler(resultsChannel, func(_ string, data []byte) {
			// Completions arrive on the witness connection's read loop; never
			// tie durable ingest to the dispatch context that sent the command.
			r.ingest(context.Background(), target, data)
		})
		sub = &witnessSubscription{unregister: unregister}
		r.subscriptions[target] = sub
		r.logger.Info("Witness results channel subscribed",
			"witness", r.kind,
			"operator_id", target.OperatorID,
			"operator_session_id", target.OperatorSessionID,
			"results_channel", resultsChannel)
	}
	sub.attempts++
	r.bound[attempt] = target
	return nil
}

// target returns the witness attempt was routed to.
func (r *witnessRouter) target(attempt witnessAttempt) (witnessTarget, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	target, ok := r.bound[attempt]
	return target, ok
}

// routes reports whether an attempt with providerAttemptID is in flight on
// target, at any retry.
func (r *witnessRouter) routes(target witnessTarget, providerAttemptID string) bool {
	if providerAttemptID == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for attempt, bound := range r.bound {
		if attempt.providerAttemptID == providerAttemptID && bound == target {
			return true
		}
	}
	return false
}

// release ends attempt's routing and unsubscribes from its witness's results
// channel when no other attempt is in flight there. Unsubscribing under the
// router lock, as bind subscribes, keeps at most one handler per witness
// channel: the broker invokes handlers outside its own lock, so this never
// waits on an ingest in progress.
func (r *witnessRouter) release(attempt witnessAttempt) {
	r.mu.Lock()
	defer r.mu.Unlock()
	target, ok := r.bound[attempt]
	if !ok {
		return
	}
	delete(r.bound, attempt)
	sub := r.subscriptions[target]
	if sub == nil {
		return
	}
	sub.attempts--
	if sub.attempts > 0 {
		return
	}
	sub.unregister()
	delete(r.subscriptions, target)
	r.logger.Info("Witness results channel unsubscribed",
		"witness", r.kind,
		"operator_id", target.OperatorID,
		"operator_session_id", target.OperatorSessionID)
}

// stop unsubscribes from every witness results channel and drops every
// in-flight route.
func (r *witnessRouter) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, sub := range r.subscriptions {
		sub.unregister()
	}
	r.subscriptions = make(map[witnessTarget]*witnessSubscription)
	r.bound = make(map[witnessAttempt]witnessTarget)
}

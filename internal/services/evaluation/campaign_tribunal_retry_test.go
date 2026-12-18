// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/tribunal"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// Every producer appends an attempt and its retry back to back, so the verifier
// requires a retry to be the very next model call after its predecessor. This
// test preserves historical sealed trace verification rules for retry chains.
func TestVerifyRetryChains_RejectsForgedTribunalChains(t *testing.T) {
	member := func(attempt, stage, persona, tool string, retry uint32, retryOf string, transient bool) AgentModelCall {
		call := AgentModelCall{
			ProviderAttemptID: attempt, TransactionID: "tx-" + attempt, LoopTurn: 1, ToolCallID: tool,
			Purpose: agentModelCallPurposeTribunalPrefix + stage, Persona: persona, RetryCount: retry, RetryOf: retryOf,
		}
		if transient {
			call.Error = string(ExecutionFailureProvider)
			call.Receipt = &AgentTraceReceipt{EventReceipt: &operatorv1.EventReceipt{Status: operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, FailureCode: transientCode}}
		}
		return call
	}
	axiom, nemesis, auditor := string(tribunal.MemberAxiom), string(tribunal.MemberNemesis), tribunal.PersonaAuditor
	generate, marshal, audit := string(tribunal.StageGenerate), string(tribunal.StageMarshal), string(tribunal.StageAudit)
	tests := []struct {
		name  string
		calls []AgentModelCall
		valid bool
	}{
		{name: "valid member chain between other calls", valid: true, calls: []AgentModelCall{
			member("a1", generate, axiom, "t1", 0, "", false),
			member("n1", generate, nemesis, "t1", 0, "", true), member("n2", generate, nemesis, "t1", 1, "n1", false),
			member("m1", marshal, tribunal.PersonaMarshal, "t1", 0, "", false),
		}},
		{name: "valid Auditor chains in sequence", valid: true, calls: []AgentModelCall{
			member("u1", audit, auditor, "t1", 0, "", true), member("u2", audit, auditor, "t1", 1, "u1", false),
			member("u3", audit, auditor, "t1", 0, "", true), member("u4", audit, auditor, "t1", 1, "u3", false),
		}},
		{name: "round 1 Nemesis retried by a round 2 call over the calls between them", calls: []AgentModelCall{
			member("n1", generate, nemesis, "t1", 0, "", true),
			member("a2", generate, axiom, "t1", 0, "", false),
			member("n2", generate, nemesis, "t1", 1, "n1", false),
		}},
		{name: "retry names a predecessor an intervening call separates", calls: []AgentModelCall{
			member("u1", audit, auditor, "t1", 0, "", true),
			member("u2", audit, auditor, "t1", 0, "", false),
			member("u3", audit, auditor, "t1", 1, "u1", false),
		}},
		{name: "chain across stages", calls: []AgentModelCall{
			member("a1", generate, axiom, "t1", 0, "", true), member("m1", marshal, tribunal.PersonaMarshal, "t1", 1, "a1", false),
		}},
		{name: "chain across personas", calls: []AgentModelCall{
			member("a1", generate, axiom, "t1", 0, "", true), member("n1", generate, nemesis, "t1", 1, "a1", false),
		}},
		{name: "chain across tool calls", calls: []AgentModelCall{
			member("a1", generate, axiom, "t1", 0, "", true), member("a2", generate, axiom, "t2", 1, "a1", false),
		}},
		{name: "chain from a Tribunal member to the agent's turn", calls: []AgentModelCall{
			member("a1", generate, axiom, "t1", 0, "", true),
			{ProviderAttemptID: "turn-2", TransactionID: "tx-turn-2", Purpose: agentModelCallPurposeTurn, LoopTurn: 1, RetryCount: 1, RetryOf: "a1"},
		}},
		{name: "first model call retries", calls: []AgentModelCall{member("a2", generate, axiom, "t1", 1, "a1", false)}},
		{name: "a retried attempt retried again over the first retry", calls: []AgentModelCall{
			member("a1", generate, axiom, "t1", 0, "", true), member("a2", generate, axiom, "t1", 1, "a1", true), member("a3", generate, axiom, "t1", 1, "a1", false),
		}},
		{name: "retry of a completed member call", calls: []AgentModelCall{
			member("a1", generate, axiom, "t1", 0, "", false), member("a2", generate, axiom, "t1", 1, "a1", false),
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := verifyRetryChains(&AgentTrace{ModelCalls: tt.calls})
			if tt.valid {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, constants.ErrEvaluationEvidenceTraceMismatch)
		})
	}
}

// retryBudget is a scenario budget of limit under parent, stopped with the test.
func retryBudget(t *testing.T, parent context.Context, limit time.Duration) *scenarioBudget {
	t.Helper()
	budget, stop := newScenarioBudget(parent, limit)
	t.Cleanup(stop)
	return budget
}

func setBudgetDeadline(budget *scenarioBudget, deadline time.Time) {
	budget.mu.Lock()
	defer budget.mu.Unlock()
	budget.deadline = deadline
}

func TestScenarioBudget_HoldDefersExpiryUntilRelease(t *testing.T) {
	t.Run("a credit that covers the passed deadline keeps the budget alive", func(t *testing.T) {
		budget := retryBudget(t, t.Context(), time.Hour)
		budget.hold()
		setBudgetDeadline(budget, time.Now().Add(-10*time.Second))
		budget.expire()
		require.NoError(t, budget.Err(), "an expiry during a hold is deferred")

		budget.release(time.Minute)

		require.NoError(t, budget.Err())
		select {
		case <-budget.Done():
			t.Fatal("the credited budget must not end")
		default:
		}
		deadline, _ := budget.Deadline()
		assert.WithinDuration(t, time.Now().Add(50*time.Second), deadline, 5*time.Second)
	})
	t.Run("a credit that does not cover it ends the budget at release", func(t *testing.T) {
		budget := retryBudget(t, t.Context(), time.Hour)
		budget.hold()
		setBudgetDeadline(budget, time.Now().Add(-time.Minute))
		budget.expire()
		require.NoError(t, budget.Err())

		budget.release(5 * time.Second)

		select {
		case <-budget.Done():
		default:
			t.Fatal("an uncovered deadline ends the budget at release")
		}
		assert.Equal(t, context.DeadlineExceeded, budget.Err(), "the loop matches the exact deadline error")
	})
	t.Run("no credit ends an expired budget at release", func(t *testing.T) {
		budget := retryBudget(t, t.Context(), time.Hour)
		budget.hold()
		setBudgetDeadline(budget, time.Now().Add(-time.Second))

		budget.release(0)

		assert.Equal(t, context.DeadlineExceeded, budget.Err())
	})
	t.Run("an unexpired budget re-arms for the time left", func(t *testing.T) {
		budget := retryBudget(t, t.Context(), 20*time.Millisecond)
		budget.hold()
		budget.release(30 * time.Millisecond)

		select {
		case <-budget.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("a released budget must end at its credited deadline")
		}
		assert.Equal(t, context.DeadlineExceeded, budget.Err())
	})
	t.Run("a timer that fires during the hold does not end the budget", func(t *testing.T) {
		budget := retryBudget(t, t.Context(), time.Hour)
		budget.hold()
		setBudgetDeadline(budget, time.Now().Add(time.Millisecond))
		budget.timer.Reset(time.Millisecond)

		assert.Never(t, func() bool { return budget.Err() != nil }, 60*time.Millisecond, 5*time.Millisecond)

		budget.release(0)
		assert.Equal(t, context.DeadlineExceeded, budget.Err())
	})
}

func TestScenarioBudget_HoldKeepsTheParentInCharge(t *testing.T) {
	t.Run("parent cancellation ends the budget immediately", func(t *testing.T) {
		parent, cancel := context.WithCancel(t.Context())
		budget := retryBudget(t, parent, time.Hour)
		budget.hold()

		cancel()

		select {
		case <-budget.Done():
		case <-time.After(time.Second):
			t.Fatal("the parent's end must end a held budget")
		}
		require.ErrorIs(t, budget.Err(), context.Canceled)
		budget.release(time.Hour)
		require.ErrorIs(t, budget.Err(), context.Canceled, "release after the parent ended only drops the hold")
	})
	t.Run("a credit past the parent's deadline is refused, not granted in part", func(t *testing.T) {
		parent, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		budget := retryBudget(t, parent, 30*time.Second)
		budget.hold()
		before, _ := budget.Deadline()

		budget.release(2 * time.Minute)

		require.NoError(t, budget.Err())
		after, _ := budget.Deadline()
		assert.Equal(t, before, after, "the whole credit is refused")
	})
	t.Run("a refused credit leaves a passed deadline to end the budget", func(t *testing.T) {
		parent, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		budget := retryBudget(t, parent, 30*time.Second)
		budget.hold()
		setBudgetDeadline(budget, time.Now().Add(-time.Second))

		budget.release(2 * time.Minute)

		assert.Equal(t, context.DeadlineExceeded, budget.Err())
	})
}

func TestScenarioBudget_HoldsNest(t *testing.T) {
	budget := retryBudget(t, t.Context(), time.Hour)
	budget.hold()
	budget.hold()
	setBudgetDeadline(budget, time.Now().Add(-time.Second))

	budget.release(0)
	require.NoError(t, budget.Err(), "an outer hold still defers expiry")
	budget.release(0)
	assert.Equal(t, context.DeadlineExceeded, budget.Err(), "only the last release evaluates the budget")
}

func TestScenarioBudget_NilBudgetHasNothingToHold(t *testing.T) {
	var budget *scenarioBudget
	assert.NotPanics(t, func() {
		budget.hold()
		budget.release(time.Minute)
	})
}

// budgetHolds reports the budget's hold count under its lock.
func budgetHolds(budget *scenarioBudget) int {
	budget.mu.Lock()
	defer budget.mu.Unlock()
	return budget.holds
}

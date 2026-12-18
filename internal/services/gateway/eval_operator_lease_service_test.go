// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/response"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestEvalOperatorLeaseService_IsolationAndConflicts(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	svc := NewEvalOperatorLeaseService()
	svc.now = func() time.Time { return now }

	// Single-operator run (dev/CI): embedded-operator serves all roles cleanly.
	resp, conflict, err := svc.Acquire("user-a", models.EvalOperatorLeaseRequest{
		RunID:               "run-local",
		DataOperatorIDs:     []string{"embedded-operator"},
		InferenceOperatorID: "beepboop",
		JudgeOperatorID:     "embedded-operator",
		TribunalOperatorID:  "embedded-operator",
		TTLSeconds:          60,
	})
	require.NoError(t, err)
	assert.Nil(t, conflict)
	assert.Equal(t, "run-local", resp.RunID)
	assert.Equal(t, now.Add(60*time.Second), resp.ExpiresAt)

	// Idempotent renewal by same owner succeeds.
	now = now.Add(15 * time.Second)
	resp, conflict, err = svc.Acquire("user-a", models.EvalOperatorLeaseRequest{
		RunID:               "run-local",
		DataOperatorIDs:     []string{"embedded-operator"},
		InferenceOperatorID: "beepboop",
		JudgeOperatorID:     "embedded-operator",
		TribunalOperatorID:  "embedded-operator",
		TTLSeconds:          60,
	})
	require.NoError(t, err)
	assert.Nil(t, conflict)
	assert.Equal(t, now.Add(60*time.Second), resp.ExpiresAt)

	// Another user cannot overwrite or release user-a's active lease.
	_, _, err = svc.Acquire("user-b", models.EvalOperatorLeaseRequest{
		RunID:           "run-local",
		DataOperatorIDs: []string{"op-other"},
		TTLSeconds:      10,
	})
	require.ErrorIs(t, err, constants.ErrForbidden)
	released, err := svc.Release("user-b", "run-local")
	require.ErrorIs(t, err, constants.ErrForbidden)
	assert.False(t, released)

	// Second run using embedded-operator for L2 Tribunal conflicts with run-local's Data Roster.
	_, conflict, err = svc.Acquire("user-b", models.EvalOperatorLeaseRequest{
		RunID:               "run-gemini",
		DataOperatorIDs:     []string{"op-gemini"},
		InferenceOperatorID: "op-gemini",
		JudgeOperatorID:     "op-gemini",
		TribunalOperatorID:  "embedded-operator",
	})
	require.ErrorIs(t, err, constants.ErrEvalOperatorLedgerConflict)
	require.NotNil(t, conflict)
	assert.Equal(t, "embedded-operator", conflict.OperatorID)
	assert.Equal(t, "run-local", conflict.ConflictingRunID)
	assert.Equal(t, models.EvalOperatorLeaseRoleData, conflict.ConflictingRole)
	assert.Equal(t, models.EvalOperatorLeaseRoleTribunal, conflict.RequestedRole)

	// Releasing run-local clears embedded-operator; now run-gemini and run-local-isolated coexist!
	released, err = svc.Release("user-a", "run-local")
	require.NoError(t, err)
	assert.True(t, released)
	released, err = svc.Release("user-a", "run-local")
	require.NoError(t, err)
	assert.False(t, released)

	_, conflict, err = svc.Acquire("user-b", models.EvalOperatorLeaseRequest{
		RunID:               "run-gemini",
		DataOperatorIDs:     []string{"op-gemini"},
		InferenceOperatorID: "op-gemini",
		JudgeOperatorID:     "op-gemini",
		TribunalOperatorID:  "embedded-operator",
	})
	require.NoError(t, err)
	assert.Nil(t, conflict)

	// Reverse order: a run attempting to use embedded-operator as Data while run-gemini uses it for Tribunal fails closed.
	_, conflict, err = svc.Acquire("user-a", models.EvalOperatorLeaseRequest{
		RunID:               "run-local-bad",
		DataOperatorIDs:     []string{"embedded-operator"},
		InferenceOperatorID: "beepboop",
		JudgeOperatorID:     "embedded-operator",
		TribunalOperatorID:  "embedded-operator",
	})
	require.ErrorIs(t, err, constants.ErrEvalOperatorLedgerConflict)
	require.NotNil(t, conflict)
	assert.Equal(t, "embedded-operator", conflict.OperatorID)
	assert.Equal(t, "run-gemini", conflict.ConflictingRunID)
	assert.Equal(t, models.EvalOperatorLeaseRoleTribunal, conflict.ConflictingRole)
	assert.Equal(t, models.EvalOperatorLeaseRoleData, conflict.RequestedRole)

	// Isolated Data Operator + shared Tribunal/Judge on embedded-operator succeeds concurrently!
	_, conflict, err = svc.Acquire("user-a", models.EvalOperatorLeaseRequest{
		RunID:               "run-local-clean",
		DataOperatorIDs:     []string{"op-local-data"},
		InferenceOperatorID: "beepboop",
		JudgeOperatorID:     "embedded-operator",
		TribunalOperatorID:  "embedded-operator",
	})
	require.NoError(t, err)
	assert.Nil(t, conflict)

	// Duplicate Data Operator across two runs fails closed.
	_, conflict, err = svc.Acquire("user-a", models.EvalOperatorLeaseRequest{
		RunID:               "run-local-dup",
		DataOperatorIDs:     []string{"op-local-data"},
		InferenceOperatorID: "beepboop",
	})
	require.ErrorIs(t, err, constants.ErrEvalOperatorLedgerConflict)
	require.NotNil(t, conflict)
	assert.Equal(t, "op-local-data", conflict.OperatorID)
	assert.Equal(t, models.EvalOperatorLeaseRoleData, conflict.ConflictingRole)
	assert.Equal(t, models.EvalOperatorLeaseRoleData, conflict.RequestedRole)

	// Judge writing onto another run's Data Operator fails closed.
	_, conflict, err = svc.Acquire("user-a", models.EvalOperatorLeaseRequest{
		RunID:               "run-meta",
		DataOperatorIDs:     []string{"op-meta"},
		InferenceOperatorID: "op-meta",
		JudgeOperatorID:     "op-gemini",
	})
	require.ErrorIs(t, err, constants.ErrEvalOperatorLedgerConflict)
	require.NotNil(t, conflict)
	assert.Equal(t, "op-gemini", conflict.OperatorID)
	assert.Equal(t, models.EvalOperatorLeaseRoleData, conflict.ConflictingRole)
	assert.Equal(t, models.EvalOperatorLeaseRoleJudge, conflict.RequestedRole)

	// TTL expiry automatically frees leases from crashed runners.
	now = now.Add(5 * time.Minute)
	_, conflict, err = svc.Acquire("user-a", models.EvalOperatorLeaseRequest{
		RunID:           "run-after-expiry",
		DataOperatorIDs: []string{"op-local-data"},
	})
	require.NoError(t, err)
	assert.Nil(t, conflict)
}

func TestEvalOperatorLeaseService_ValidationAndConcurrency(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	svc := NewEvalOperatorLeaseService()
	svc.now = func() time.Time { return now }

	t.Run("rejects invalid inputs", func(t *testing.T) {
		_, _, err := svc.Acquire("user-a", models.EvalOperatorLeaseRequest{DataOperatorIDs: []string{"op-1"}})
		require.ErrorIs(t, err, constants.ErrMissingRequiredField)

		_, _, err = svc.Acquire("user-a", models.EvalOperatorLeaseRequest{RunID: "bad/run", DataOperatorIDs: []string{"op-1"}})
		require.ErrorIs(t, err, constants.ErrValidationFailed)

		_, _, err = svc.Acquire("user-a", models.EvalOperatorLeaseRequest{RunID: "run-1", DataOperatorIDs: []string{"  "}})
		require.ErrorIs(t, err, constants.ErrMissingRequiredField)

		_, _, err = svc.Acquire("user-a", models.EvalOperatorLeaseRequest{RunID: "run-1", DataOperatorIDs: []string{"op-1"}, TTLSeconds: -5})
		require.ErrorIs(t, err, constants.ErrValidationFailed)

		_, err = svc.Release("user-a", "bad/run")
		require.ErrorIs(t, err, constants.ErrValidationFailed)
	})

	t.Run("clamps TTL and handles exact expiry boundary", func(t *testing.T) {
		resp, _, err := svc.Acquire("user-a", models.EvalOperatorLeaseRequest{
			RunID:           "run-short",
			DataOperatorIDs: []string{"op-clamp"},
			TTLSeconds:      1,
		})
		require.NoError(t, err)
		assert.Equal(t, now.Add(minEvalOperatorLeaseTTL), resp.ExpiresAt)

		resp, _, err = svc.Acquire("user-a", models.EvalOperatorLeaseRequest{
			RunID:           "run-short",
			DataOperatorIDs: []string{"op-clamp"},
			TTLSeconds:      9999,
		})
		require.NoError(t, err)
		assert.Equal(t, now.Add(maxEvalOperatorLeaseTTL), resp.ExpiresAt)

		// Exact boundary now == expiresAt expires the lease.
		now = resp.ExpiresAt
		_, _, err = svc.Acquire("user-b", models.EvalOperatorLeaseRequest{
			RunID:           "run-next",
			DataOperatorIDs: []string{"op-clamp"},
		})
		require.NoError(t, err)
	})

	t.Run("concurrent acquire and release stay race-free", func(t *testing.T) {
		liveSvc := NewEvalOperatorLeaseService()
		var wg sync.WaitGroup
		for i := range 16 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				runID := "run-race-" + string(rune('a'+idx))
				_, _, _ = liveSvc.Acquire("user-a", models.EvalOperatorLeaseRequest{
					RunID:           runID,
					DataOperatorIDs: []string{"op-shared"},
					TTLSeconds:      30,
				})
				_, _ = liveSvc.Release("user-a", runID)
			}(i)
		}
		wg.Wait()
	})
}

func TestEvalOperatorLeaseController_HTTPContract(t *testing.T) {
	t.Parallel()

	logger := testutil.NewTestLogger()
	_, err := newEvalOperatorLeaseController(EvalOperatorLeaseControllerDeps{Logger: logger})
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)

	ctrl, err := newEvalOperatorLeaseController(EvalOperatorLeaseControllerDeps{
		Logger:    logger,
		Responder: response.NewWriter(logger),
		Service:   NewEvalOperatorLeaseService(),
	})
	require.NoError(t, err)

	withUser := func(req *http.Request, userID string) *http.Request {
		if userID == "" {
			return req
		}
		return req.WithContext(context.WithValue(req.Context(), constants.ContextKeyUserID, userID))
	}

	postLease := func(userID string, req models.EvalOperatorLeaseRequest) *httptest.ResponseRecorder {
		raw, err := json.Marshal(req)
		require.NoError(t, err)
		httpReq := withUser(httptest.NewRequest(http.MethodPost, constants.APIPaths.EvalOperatorLeases, bytes.NewReader(raw)), userID)
		rec := httptest.NewRecorder()
		ctrl.handleLeases(rec, httpReq)
		return rec
	}

	// Unauthenticated request (missing user_id in context) fails closed with 401.
	recNoAuth := postLease("", models.EvalOperatorLeaseRequest{
		RunID:           "run-noauth",
		DataOperatorIDs: []string{"embedded-operator"},
	})
	require.Equal(t, http.StatusUnauthorized, recNoAuth.Code)

	// Wrong HTTP methods return 405.
	getRec := httptest.NewRecorder()
	ctrl.handleLeases(getRec, withUser(httptest.NewRequest(http.MethodGet, constants.APIPaths.EvalOperatorLeases, nil), "user-a"))
	require.Equal(t, http.StatusMethodNotAllowed, getRec.Code)

	postByRunRec := httptest.NewRecorder()
	ctrl.handleLeaseByRun(postByRunRec, withUser(httptest.NewRequest(http.MethodPost, constants.APIPaths.EvalOperatorLeasesByRun+"run-a", nil), "user-a"))
	require.Equal(t, http.StatusMethodNotAllowed, postByRunRec.Code)

	// Oversized body returns 413.
	bigBody := bytes.NewReader([]byte(strings.Repeat("a", evalOperatorLeaseMaxBodyBytes+10)))
	bigRec := httptest.NewRecorder()
	ctrl.handleLeases(bigRec, withUser(httptest.NewRequest(http.MethodPost, constants.APIPaths.EvalOperatorLeases, bigBody), "user-a"))
	require.Equal(t, http.StatusRequestEntityTooLarge, bigRec.Code)

	rec1 := postLease("user-a", models.EvalOperatorLeaseRequest{
		RunID:              "run-a",
		DataOperatorIDs:    []string{"embedded-operator"},
		TribunalOperatorID: "embedded-operator",
	})
	require.Equal(t, http.StatusOK, rec1.Code)

	// Non-owner cannot overwrite or delete user-a's lease (403 Forbidden).
	recSteal := postLease("user-b", models.EvalOperatorLeaseRequest{
		RunID:           "run-a",
		DataOperatorIDs: []string{"op-other"},
	})
	require.Equal(t, http.StatusForbidden, recSteal.Code)

	delOtherRec := httptest.NewRecorder()
	ctrl.handleLeaseByRun(delOtherRec, withUser(httptest.NewRequest(http.MethodDelete, constants.APIPaths.EvalOperatorLeasesByRun+"run-a", nil), "user-b"))
	require.Equal(t, http.StatusForbidden, delOtherRec.Code)

	rec2 := postLease("user-b", models.EvalOperatorLeaseRequest{
		RunID:              "run-b",
		DataOperatorIDs:    []string{"op-meta"},
		TribunalOperatorID: "embedded-operator",
	})
	require.Equal(t, http.StatusConflict, rec2.Code)
	var conflict models.EvalOperatorLeaseConflict
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &conflict))
	assert.Equal(t, "embedded-operator", conflict.OperatorID)
	assert.Equal(t, "run-a", conflict.ConflictingRunID)

	delReq := withUser(httptest.NewRequest(http.MethodDelete, constants.APIPaths.EvalOperatorLeasesByRun+"run-a", nil), "user-a")
	delRec := httptest.NewRecorder()
	ctrl.handleLeaseByRun(delRec, delReq)
	require.Equal(t, http.StatusOK, delRec.Code)
	var rel models.EvalOperatorLeaseReleaseResponse
	require.NoError(t, json.Unmarshal(delRec.Body.Bytes(), &rel))
	assert.True(t, rel.Released)

	rec3 := postLease("user-b", models.EvalOperatorLeaseRequest{
		RunID:              "run-b",
		DataOperatorIDs:    []string{"op-meta"},
		TribunalOperatorID: "embedded-operator",
	})
	require.Equal(t, http.StatusOK, rec3.Code)
}

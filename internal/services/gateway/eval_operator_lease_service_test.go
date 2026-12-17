// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	resp, conflict, err := svc.Acquire(models.EvalOperatorLeaseRequest{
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

	// Idempotent renewal by same run succeeds.
	now = now.Add(15 * time.Second)
	resp, conflict, err = svc.Acquire(models.EvalOperatorLeaseRequest{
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

	// Second run using embedded-operator for L2 Tribunal conflicts with run-local's Data Roster.
	_, conflict, err = svc.Acquire(models.EvalOperatorLeaseRequest{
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
	assert.Equal(t, "data", conflict.ConflictingRole)
	assert.Equal(t, "tribunal", conflict.RequestedRole)

	// Releasing run-local clears embedded-operator; now run-gemini and run-local-isolated coexist!
	assert.True(t, svc.Release("run-local"))
	assert.False(t, svc.Release("run-local"))

	_, conflict, err = svc.Acquire(models.EvalOperatorLeaseRequest{
		RunID:               "run-gemini",
		DataOperatorIDs:     []string{"op-gemini"},
		InferenceOperatorID: "op-gemini",
		JudgeOperatorID:     "op-gemini",
		TribunalOperatorID:  "embedded-operator",
	})
	require.NoError(t, err)
	assert.Nil(t, conflict)

	// Reverse order: a run attempting to use embedded-operator as Data while run-gemini uses it for Tribunal fails closed.
	_, conflict, err = svc.Acquire(models.EvalOperatorLeaseRequest{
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
	assert.Equal(t, "tribunal", conflict.ConflictingRole)
	assert.Equal(t, "data", conflict.RequestedRole)

	// Isolated Data Operator + shared Tribunal/Judge on embedded-operator succeeds concurrently!
	_, conflict, err = svc.Acquire(models.EvalOperatorLeaseRequest{
		RunID:               "run-local-clean",
		DataOperatorIDs:     []string{"op-local-data"},
		InferenceOperatorID: "beepboop",
		JudgeOperatorID:     "embedded-operator",
		TribunalOperatorID:  "embedded-operator",
	})
	require.NoError(t, err)
	assert.Nil(t, conflict)

	// Duplicate Data Operator across two runs fails closed.
	_, conflict, err = svc.Acquire(models.EvalOperatorLeaseRequest{
		RunID:               "run-local-dup",
		DataOperatorIDs:     []string{"op-local-data"},
		InferenceOperatorID: "beepboop",
	})
	require.ErrorIs(t, err, constants.ErrEvalOperatorLedgerConflict)
	require.NotNil(t, conflict)
	assert.Equal(t, "op-local-data", conflict.OperatorID)
	assert.Equal(t, "data", conflict.ConflictingRole)
	assert.Equal(t, "data", conflict.RequestedRole)

	// Judge writing onto another run's Data Operator fails closed.
	_, conflict, err = svc.Acquire(models.EvalOperatorLeaseRequest{
		RunID:               "run-meta",
		DataOperatorIDs:     []string{"op-meta"},
		InferenceOperatorID: "op-meta",
		JudgeOperatorID:     "op-gemini",
	})
	require.ErrorIs(t, err, constants.ErrEvalOperatorLedgerConflict)
	require.NotNil(t, conflict)
	assert.Equal(t, "op-gemini", conflict.OperatorID)
	assert.Equal(t, "data", conflict.ConflictingRole)
	assert.Equal(t, "judge", conflict.RequestedRole)

	// TTL expiry automatically frees leases from crashed runners.
	now = now.Add(5 * time.Minute)
	_, conflict, err = svc.Acquire(models.EvalOperatorLeaseRequest{
		RunID:           "run-after-expiry",
		DataOperatorIDs: []string{"op-local-data"},
	})
	require.NoError(t, err)
	assert.Nil(t, conflict)
}

func TestEvalOperatorLeaseController_HTTPContract(t *testing.T) {
	t.Parallel()

	logger := testutil.NewTestLogger()
	ctrl := newEvalOperatorLeaseController(EvalOperatorLeaseControllerDeps{
		Logger:    logger,
		Responder: response.NewWriter(logger),
		Service:   NewEvalOperatorLeaseService(),
	})

	postLease := func(req models.EvalOperatorLeaseRequest) *httptest.ResponseRecorder {
		raw, err := json.Marshal(req)
		require.NoError(t, err)
		httpReq := httptest.NewRequest(http.MethodPost, constants.APIPaths.EvalOperatorLeases, bytes.NewReader(raw))
		rec := httptest.NewRecorder()
		ctrl.handleLeases(rec, httpReq)
		return rec
	}

	rec1 := postLease(models.EvalOperatorLeaseRequest{
		RunID:              "run-a",
		DataOperatorIDs:    []string{"embedded-operator"},
		TribunalOperatorID: "embedded-operator",
	})
	require.Equal(t, http.StatusOK, rec1.Code)

	rec2 := postLease(models.EvalOperatorLeaseRequest{
		RunID:              "run-b",
		DataOperatorIDs:    []string{"op-meta"},
		TribunalOperatorID: "embedded-operator",
	})
	require.Equal(t, http.StatusConflict, rec2.Code)
	var conflict models.EvalOperatorLeaseConflict
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &conflict))
	assert.Equal(t, "embedded-operator", conflict.OperatorID)
	assert.Equal(t, "run-a", conflict.ConflictingRunID)

	delReq := httptest.NewRequest(http.MethodDelete, constants.APIPaths.EvalOperatorLeasesByRun+"run-a", nil)
	delRec := httptest.NewRecorder()
	ctrl.handleLeaseByRun(delRec, delReq)
	require.Equal(t, http.StatusOK, delRec.Code)
	var rel models.EvalOperatorLeaseReleaseResponse
	require.NoError(t, json.Unmarshal(delRec.Body.Bytes(), &rel))
	assert.True(t, rel.Released)

	rec3 := postLease(models.EvalOperatorLeaseRequest{
		RunID:              "run-b",
		DataOperatorIDs:    []string{"op-meta"},
		TribunalOperatorID: "embedded-operator",
	})
	require.Equal(t, http.StatusOK, rec3.Code)
}

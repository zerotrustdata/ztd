// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/marshaler"
	"github.com/zerotrustdata/ztd/internal/models"
)

// --- handleLandingPage ---

func TestHandleLandingPage_NonRootPathReturns404(t *testing.T) {
	h, _, _ := setupTestHTTPHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/some/other/path", nil)
	rr := httptest.NewRecorder()

	h.healthController.handleLandingPage(rr, req)
	assert.Equal(t, http.StatusNotFound, rr.Code)
}

// --- handleHealth ---

func TestHandleHealth_NotReadyReturns503(t *testing.T) {
	h, _, _ := setupTestHTTPHandler(t)
	h.healthController.isReady = func() bool { return false }

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.Health, nil)
	rr := httptest.NewRecorder()

	h.healthController.handleHealth(rr, req)
	assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
	assert.JSONEq(t, `{"error":"service initializing"}`, rr.Body.String())
}

func TestHandleHealth_GovernanceReadyTrueWhenCallbackTrue(t *testing.T) {
	h, _, infra := setupTestHTTPHandler(t)
	h.healthController.isGovernanceReady = func(context.Context) bool { return true }

	settings := models.SettingsDocument{
		Settings:  &models.PlatformSettings{ActuatorKeyID: "test-key-id"},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	settingsBytes, err := json.Marshal(settings)
	require.NoError(t, err)
	require.NoError(t, infra.DocStore.DocSet(t.Context(),
		marshaler.CollectionName(constants.CollectionSettings),
		marshaler.DocumentID(constants.DocIDPlatformSettings),
		settingsBytes,
	))

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.Health, nil)
	rr := httptest.NewRecorder()

	h.healthController.handleHealth(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)

	var resp models.HealthResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	assert.True(t, resp.GovernanceReady)
}

func TestHandleHealth_GovernanceReadyFalseWhenCallbackFalse(t *testing.T) {
	h, _, infra := setupTestHTTPHandler(t)
	h.healthController.isGovernanceReady = func(context.Context) bool { return false }

	settings := models.SettingsDocument{
		Settings:  &models.PlatformSettings{ActuatorKeyID: "test-key-id"},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	settingsBytes, err := json.Marshal(settings)
	require.NoError(t, err)
	require.NoError(t, infra.DocStore.DocSet(t.Context(),
		marshaler.CollectionName(constants.CollectionSettings),
		marshaler.DocumentID(constants.DocIDPlatformSettings),
		settingsBytes,
	))

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.Health, nil)
	rr := httptest.NewRecorder()

	h.healthController.handleHealth(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)

	var resp models.HealthResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	assert.False(t, resp.GovernanceReady)
}

func TestHandleHealth_GovernanceReadyFalseWhenCallbackNil(t *testing.T) {
	h, _, infra := setupTestHTTPHandler(t)
	h.healthController.isGovernanceReady = nil

	settings := models.SettingsDocument{
		Settings:  &models.PlatformSettings{ActuatorKeyID: "test-key-id"},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	settingsBytes, err := json.Marshal(settings)
	require.NoError(t, err)
	require.NoError(t, infra.DocStore.DocSet(t.Context(),
		marshaler.CollectionName(constants.CollectionSettings),
		marshaler.DocumentID(constants.DocIDPlatformSettings),
		settingsBytes,
	))

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.Health, nil)
	rr := httptest.NewRecorder()

	h.healthController.handleHealth(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)

	var resp models.HealthResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	assert.False(t, resp.GovernanceReady)
}

func TestHandleHealth_ConsensusSummaryPopulated(t *testing.T) {
	h, _, infra := setupTestHTTPHandler(t)
	want := models.HealthConsensus{Bound: true, Provider: "application", Quorum: 2, Members: 3, Usable: 2, Ready: true}
	h.healthController.consensusHealth = func(context.Context) models.HealthConsensus { return want }

	settings := models.SettingsDocument{
		Settings:  &models.PlatformSettings{ActuatorKeyID: "test-key-id"},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	settingsBytes, err := json.Marshal(settings)
	require.NoError(t, err)
	require.NoError(t, infra.DocStore.DocSet(t.Context(),
		marshaler.CollectionName(constants.CollectionSettings),
		marshaler.DocumentID(constants.DocIDPlatformSettings),
		settingsBytes,
	))

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.Health, nil)
	rr := httptest.NewRecorder()

	h.healthController.handleHealth(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)

	var resp models.HealthResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	assert.Equal(t, want, resp.Consensus)
}

func TestHandleHealth_PublicMirrorSummaryPopulated(t *testing.T) {
	h, _, infra := setupTestHTTPHandler(t)
	settings := models.SettingsDocument{
		Settings:  &models.PlatformSettings{ActuatorKeyID: "test-key-id"},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	settingsBytes, err := json.Marshal(settings)
	require.NoError(t, err)
	require.NoError(t, infra.DocStore.DocSet(t.Context(),
		marshaler.CollectionName(constants.CollectionSettings),
		marshaler.DocumentID(constants.DocIDPlatformSettings),
		settingsBytes,
	))

	tests := []struct {
		name string
		want *models.HealthPublicMirror
	}{
		{
			name: "verifying with stage",
			want: &models.HealthPublicMirror{State: models.PublicMirrorStateVerifying, Stage: "snapshots"},
		},
		{
			name: "ready without stage",
			want: &models.HealthPublicMirror{State: models.PublicMirrorStateReady},
		},
		{
			name: "failed",
			want: &models.HealthPublicMirror{State: models.PublicMirrorStateFailed},
		},
		{
			name: "disabled nil",
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h.healthController.publicMirrorHealth = func() *models.HealthPublicMirror { return tc.want }
			req := httptest.NewRequest(http.MethodGet, constants.APIPaths.Health, nil)
			rr := httptest.NewRecorder()
			h.healthController.handleHealth(rr, req)
			require.Equal(t, http.StatusOK, rr.Code)

			var resp models.HealthResponse
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
			assert.Equal(t, tc.want, resp.PublicMirror)
		})
	}
}

func TestHandleHealth_VersionAndStateRootPopulated(t *testing.T) {
	h, cfg, infra := setupTestHTTPHandler(t)
	cfg.Version = "9.9.9-test"
	cfg.Gateway.Posture = constants.PostureConsensus

	settings := models.SettingsDocument{
		Settings:  &models.PlatformSettings{ActuatorKeyID: "test-key-id"},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	settingsBytes, err := json.Marshal(settings)
	require.NoError(t, err)
	require.NoError(t, infra.DocStore.DocSet(t.Context(),
		marshaler.CollectionName(constants.CollectionSettings),
		marshaler.DocumentID(constants.DocIDPlatformSettings),
		settingsBytes,
	))

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.Health, nil)
	rr := httptest.NewRecorder()

	h.healthController.handleHealth(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)

	var resp models.HealthResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	assert.Equal(t, "9.9.9-test", resp.Version)
	assert.Equal(t, constants.GatewayModeGateway, resp.Mode)
	assert.NotEmpty(t, resp.StateMerkleRoot, "StateMerkleRoot should be populated from state root service")
	assert.Equal(t, constants.PostureConsensus, resp.Posture, "Posture should reflect the gateway's configured posture")
}

func TestHandleHealth_IsReadyNilProceedsToDBCheck(t *testing.T) {
	h, _, infra := setupTestHTTPHandler(t)
	h.healthController.isReady = nil

	// Ensure platform_settings does not exist so we hit the 503 path
	infra.DocStore.DocDelete(t.Context(),
		marshaler.CollectionName(constants.CollectionSettings),
		marshaler.DocumentID(constants.DocIDPlatformSettings),
	)

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.Health, nil)
	rr := httptest.NewRecorder()

	h.healthController.handleHealth(rr, req)
	assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
	assert.JSONEq(t, `{"error":"platform_settings not ready"}`, rr.Body.String())
}

// --- handleState ---

func TestHandleState_NotReadyReturns503(t *testing.T) {
	h, _, _ := setupTestHTTPHandler(t)
	h.healthController.isReady = func() bool { return false }

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.State, nil)
	rr := httptest.NewRecorder()

	h.healthController.handleState(rr, req)
	assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
	assert.JSONEq(t, `{"error":"service initializing"}`, rr.Body.String())
}

func TestHandleState_ReturnsStateMerkleRoot(t *testing.T) {
	h, _, _ := setupTestHTTPHandler(t)
	h.healthController.isReady = func() bool { return true }

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.State, nil)
	rr := httptest.NewRecorder()

	h.healthController.handleState(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)

	var resp models.StateResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	assert.NotEmpty(t, resp.StateMerkleRoot, "State endpoint should return a non-empty merkle root")
}

func TestHandleState_StateRootFailureReturns503(t *testing.T) {
	h, _, infra := setupTestHTTPHandler(t)
	h.healthController.isReady = func() bool { return true }

	// Force state root calculation to fail by dropping the commitment table the root read queries
	_, err := infra.DB.db.Exec("DROP TABLE state_nodes")
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.State, nil)
	rr := httptest.NewRecorder()

	h.healthController.handleState(rr, req)
	assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
	assert.JSONEq(t, `{"error":"state root calculation failed"}`, rr.Body.String())
}

func TestHandleState_IsReadyNilReturns200(t *testing.T) {
	h, _, _ := setupTestHTTPHandler(t)
	h.healthController.isReady = nil

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.State, nil)
	rr := httptest.NewRecorder()

	h.healthController.handleState(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)

	var resp models.StateResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	assert.NotEmpty(t, resp.StateMerkleRoot)
}

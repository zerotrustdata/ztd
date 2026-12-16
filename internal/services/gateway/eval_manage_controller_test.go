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
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/response"
)

func TestRouteAuthRegistry_EvalManageRoutes(t *testing.T) {
	reg := NewRouteAuthRegistry(false)

	assert.Equal(t, RouteAuthDual, reg.AuthMode(constants.APIPaths.EvalManageCatalog))
	assert.Equal(t, RouteAuthDual, reg.AuthMode(constants.APIPaths.EvalManageExec))
	assert.Equal(t, RouteAuthDual, reg.AuthMode(constants.APIPaths.EvalManageTasks))
	assert.Equal(t, RouteAuthDual, reg.AuthMode(constants.APIPaths.EvalManageTasksByID+"eval-123"))
	assert.Equal(t, RouteAuthDual, reg.AuthMode(constants.APIPaths.EvalManageTasksByID+"eval-123/cancel"))

	// Publication state remains strictly mTLS.
	assert.Equal(t, RouteAuthMTLS, reg.AuthMode(constants.EvalCampaignPublicationStatePath("run-1")))

	// Non-human app and operator certificates must be denied on eval management routes.
	assert.False(t, mtlsIdentityRouteAllowed(mtlsIdentityApp, http.MethodGet, constants.APIPaths.EvalManageCatalog))
	assert.False(t, mtlsIdentityRouteAllowed(mtlsIdentityApp, http.MethodPost, constants.APIPaths.EvalManageExec))
	assert.False(t, mtlsIdentityRouteAllowed(mtlsIdentityOperator, http.MethodPost, constants.APIPaths.EvalManageTasks))
}

type fakeEvalManageUsers struct {
	users   map[string]*models.User
	firstID string
}

func (f *fakeEvalManageUsers) GetByID(_ context.Context, userID string) (*models.User, error) {
	return f.users[userID], nil
}

func (f *fakeEvalManageUsers) IsFirstUser(_ context.Context, userID string) (bool, error) {
	return userID == f.firstID, nil
}

func newTestEvalManageController(t *testing.T) (*EvalManageController, string, string) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ownerID := "user-owner"
	otherID := "user-other"
	users := &fakeEvalManageUsers{
		firstID: ownerID,
		users: map[string]*models.User{
			ownerID: {ID: ownerID, Status: constants.UserStatusActive},
			otherID: {ID: otherID, Status: constants.UserStatusActive},
		},
	}

	runner := &fakeEvalCommandRunner{
		startFn: func(_ context.Context, inv EvalCommandInvocation) (EvalProcessHandle, error) {
			_, _ = io.WriteString(inv.Stdout, `{"campaigns":[]}`)
			return &fakeEvalProcessHandle{}, nil
		},
	}
	manageSvc, _ := newTestEvalManageService(t, runner)
	cfg := &config.Config{}
	cfg.Gateway.MaxPayloadBytes = 1024 * 1024

	ctrl := newEvalManageController(EvalManageControllerDeps{
		Cfg:       cfg,
		Logger:    logger,
		ManageSvc: manageSvc,
		UserSvc:   users,
		Responder: response.NewWriter(logger),
	})
	return ctrl, ownerID, otherID
}

func withUserContext(r *http.Request, userID string) *http.Request {
	if userID == "" {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), constants.ContextKeyUserID, userID))
}

func TestEvalManageController_AuthorizationAndEndpoints(t *testing.T) {
	ctrl, ownerID, otherID := newTestEvalManageController(t)

	t.Run("unauthenticated request returns 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, constants.APIPaths.EvalManageCatalog, nil)
		rec := httptest.NewRecorder()
		ctrl.handleCatalog(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("non-owner user returns 403", func(t *testing.T) {
		req := withUserContext(httptest.NewRequest(http.MethodGet, constants.APIPaths.EvalManageCatalog, nil), otherID)
		rec := httptest.NewRecorder()
		ctrl.handleCatalog(rec, req)
		assert.Equal(t, http.StatusForbidden, rec.Code)
	})

	t.Run("owner can read catalog and exec valid command", func(t *testing.T) {
		req := withUserContext(httptest.NewRequest(http.MethodGet, constants.APIPaths.EvalManageCatalog, nil), ownerID)
		rec := httptest.NewRecorder()
		ctrl.handleCatalog(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)

		var cat models.EvalCommandCatalog
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &cat))
		assert.NotEmpty(t, cat.Groups)

		body, err := json.Marshal(models.EvalCommandRequest{Command: []string{"campaigns", "list"}})
		require.NoError(t, err)
		execReq := withUserContext(httptest.NewRequest(http.MethodPost, constants.APIPaths.EvalManageExec, bytes.NewReader(body)), ownerID)
		execRec := httptest.NewRecorder()
		ctrl.handleExec(execRec, execReq)
		require.Equal(t, http.StatusOK, execRec.Code)

		var execResp models.EvalExecResponse
		require.NoError(t, json.Unmarshal(execRec.Body.Bytes(), &execResp))
		assert.True(t, execResp.OK)
		assert.Equal(t, "campaigns list", execResp.CommandKey)
		assert.JSONEq(t, `{"campaigns":[]}`, string(execResp.Data))
	})

	t.Run("unknown command returns 400", func(t *testing.T) {
		body, err := json.Marshal(models.EvalCommandRequest{Command: []string{"unknown", "cmd"}})
		require.NoError(t, err)
		req := withUserContext(httptest.NewRequest(http.MethodPost, constants.APIPaths.EvalManageExec, bytes.NewReader(body)), ownerID)
		rec := httptest.NewRecorder()
		ctrl.handleExec(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("owner can start, list, inspect, and delete background tasks", func(t *testing.T) {
		body, err := json.Marshal(models.EvalCommandRequest{Command: []string{"campaigns", "list"}})
		require.NoError(t, err)
		startReq := withUserContext(httptest.NewRequest(http.MethodPost, constants.APIPaths.EvalManageTasks, bytes.NewReader(body)), ownerID)
		startRec := httptest.NewRecorder()
		ctrl.handleTasks(startRec, startReq)
		require.Equal(t, http.StatusAccepted, startRec.Code)

		var sum models.EvalTaskSummary
		require.NoError(t, json.Unmarshal(startRec.Body.Bytes(), &sum))
		require.NotEmpty(t, sum.ID)

		require.Eventually(t, func() bool {
			getReq := withUserContext(httptest.NewRequest(http.MethodGet, constants.APIPaths.EvalManageTasksByID+sum.ID, nil), ownerID)
			getRec := httptest.NewRecorder()
			ctrl.handleTaskByID(getRec, getReq)
			if getRec.Code != http.StatusOK {
				return false
			}
			var detail models.EvalTaskDetail
			return json.Unmarshal(getRec.Body.Bytes(), &detail) == nil && detail.Status == models.EvalTaskStatusCompleted
		}, 2*time.Second, 10*time.Millisecond)

		listReq := withUserContext(httptest.NewRequest(http.MethodGet, constants.APIPaths.EvalManageTasks, nil), ownerID)
		listRec := httptest.NewRecorder()
		ctrl.handleTasks(listRec, listReq)
		require.Equal(t, http.StatusOK, listRec.Code)
		var listResp models.EvalTaskListResponse
		require.NoError(t, json.Unmarshal(listRec.Body.Bytes(), &listResp))
		assert.Len(t, listResp.Tasks, 1)

		delReq := withUserContext(httptest.NewRequest(http.MethodDelete, constants.APIPaths.EvalManageTasksByID+sum.ID, nil), ownerID)
		delRec := httptest.NewRecorder()
		ctrl.handleTaskByID(delRec, delReq)
		require.Equal(t, http.StatusOK, delRec.Code)
	})
}

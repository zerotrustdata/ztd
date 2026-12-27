// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Router-level integration tests for the platform enrollment controller.
// These tests prove the auth mode and transport availability of every
// platform enrollment route, satisfying the Phase 3 exit criterion:
//
//   - request, status, and complete are reachable on the HTTPS router
//     (buildPublicRouter) without authentication (RouteAuthNone).
//   - pending and decision require authentication (denial by missing
//     identity).
//   - pending and decision deny non-owner identities (active second user).
//   - pending and decision deny inactive identities (disabled first user).
//   - pending and decision deny revoked/expired identities.
//   - pending and decision deny app identities (mTLS app URI SAN with no
//     app policy).
//
// The tests exercise the real auth middleware, real web session service, real
// user service, and real platform enrollment controller through the full
// router chain. They do not mock internal services.

package gateway

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/marshaler"
	"github.com/zerotrustdata/ztd/internal/models"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// platformEnrollmentRouterEnv bundles the services needed by the
// router-level integration tests. The HTTPS router is pre-built from the
// full HTTPHandler so every test exercises the real middleware chain.
type platformEnrollmentRouterEnv struct {
	svc         *GatewayModeService
	testEnv     *platformEnrollmentTestEnv
	httpsRouter http.Handler
	enrollSvc   *PlatformEnrollmentService
	userSvc     *UserService
	webSession  *WebSessionService
	ownerID     string
}

// setupPlatformEnrollmentRouterEnv constructs a full GatewayModeService with
// the in-process OperatorPubSubService wired with PlatformEnrollmentDeps,
// creates the first user (the owner), and pre-builds the HTTPS router. The
// gateway is NOT started (no port binding); the router is exercised
// directly via httptest.
func setupPlatformEnrollmentRouterEnv(t *testing.T) *platformEnrollmentRouterEnv {
	t.Helper()

	env := setupPlatformEnrollmentEnv(t, true)
	h := env.svc.GetHTTPHandler()
	require.NotNil(t, h, "HTTP handler must be wired after construction")

	return &platformEnrollmentRouterEnv{
		svc:         env.svc,
		testEnv:     env,
		httpsRouter: h.buildPublicRouter(),
		enrollSvc:   env.enrollSvc,
		userSvc:     env.userSvc,
		webSession:  env.svc.webSessionSvc,
		ownerID:     env.ownerID,
	}
}

// createWebSessionCookie creates a valid web session for the given user ID
// and returns the cookie to attach to a test request.
func createWebSessionCookie(t *testing.T, env *platformEnrollmentRouterEnv, userID string) *http.Cookie {
	t.Helper()
	session, err := env.webSession.CreateWebSession(t.Context(), userID)
	require.NoError(t, err)
	require.NotNil(t, session)
	return &http.Cookie{Name: constants.WebSessionCookieName, Value: session.ID}
}

// createExpiredWebSessionCookie creates a web session document with an
// already-expired timestamp, simulating a revoked/expired session.
func createExpiredWebSessionCookie(t *testing.T, env *platformEnrollmentRouterEnv, userID string) *http.Cookie {
	t.Helper()
	sessionID := "expired-pe-router-session"
	session := &models.WebSession{
		ID:              sessionID,
		UserID:          userID,
		ExpiresAtUnixMs: time.Now().Add(-1 * time.Hour).UnixMilli(),
		CreatedAtUnixMs: time.Now().Add(-2 * time.Hour).UnixMilli(),
	}
	sessionBytes, err := json.Marshal(session)
	require.NoError(t, err)
	require.NoError(t, env.svc.docStore.DocSet(t.Context(), "web_sessions", sessionID, sessionBytes))
	return &http.Cookie{Name: constants.WebSessionCookieName, Value: sessionID}
}

// appMTLSCert returns a synthetic x509 certificate carrying an app SPIFFE
// URI SAN, simulating an mTLS-authenticated app identity with no app policy.
func appMTLSCert(t *testing.T) *x509.Certificate {
	t.Helper()
	appURI, err := url.Parse("spiffe://ztd.local/app/rogue-app")
	require.NoError(t, err)
	return &x509.Certificate{URIs: []*url.URL{appURI}}
}

// ============================================================================
// Transport availability tests
// ============================================================================

// TestPlatformEnrollmentRouter_PublicRoutesReachableOnHTTPS proves that
// request, status, and complete are registered on the HTTPS router
// (buildPublicRouter) and reachable without authentication. A 400 (bad
// request) proves the handler was invoked; a 401/403 would mean the auth
// middleware blocked it; a 404 would mean the route is not registered.
func TestPlatformEnrollmentRouter_PublicRoutesReachableOnHTTPS(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)

	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{
			name:   "request",
			method: http.MethodPost,
			path:   constants.APIPaths.AuthPlatformEnrollmentRequest,
			body:   `{}`,
		},
		{
			name:   "status",
			method: http.MethodGet,
			path:   constants.APIPaths.AuthPlatformEnrollmentStatus,
			body:   "",
		},
		{
			name:   "complete",
			method: http.MethodPost,
			path:   constants.APIPaths.AuthPlatformEnrollmentComplete,
			body:   `{}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var bodyReader *bytes.Reader
			if tc.body != "" {
				bodyReader = bytes.NewReader([]byte(tc.body))
			} else {
				bodyReader = bytes.NewReader(nil)
			}
			req := httptest.NewRequest(tc.method, tc.path, bodyReader)
			req.Header.Set("Content-Type", "application/json")
			req.TLS = nil
			rr := httptest.NewRecorder()

			env.httpsRouter.ServeHTTP(rr, req)

			assert.NotEqual(t, http.StatusNotFound, rr.Code,
				"HTTPS router must register the %s route (got 404)", tc.name)
			assert.NotEqual(t, http.StatusUnauthorized, rr.Code,
				"HTTPS router must not block the %s route with auth (RouteAuthNone)", tc.name)
			assert.NotEqual(t, http.StatusForbidden, rr.Code,
				"HTTPS router must not block the %s route with auth (RouteAuthNone)", tc.name)
		})
	}
}

// TestPlatformEnrollmentRouter_OwnerRoutesReachableOnHTTPSWithOwner proves
// that pending and decision are registered on the HTTPS router and reachable
// when the active first user (the owner) presents a valid web session
// cookie. Pending returns 200 with an empty list; decision on a nonexistent
// request returns 404 (not 401/403), proving the handler was reached and
// the owner was authorized.
func TestPlatformEnrollmentRouter_OwnerRoutesReachableOnHTTPSWithOwner(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)

	t.Run("pending returns 200 with owner cookie", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, constants.APIPaths.AuthPlatformEnrollmentPending, nil)
		req.AddCookie(createWebSessionCookie(t, env, env.ownerID))
		rr := httptest.NewRecorder()

		env.httpsRouter.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusOK, rr.Code, "owner cookie must reach the pending handler")
		var resp models.PlatformEnrollmentPendingResponse
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
		assert.Empty(t, resp.Requests, "no pending requests exist yet")
	})

	t.Run("decision reaches handler with owner cookie (404 for nonexistent)", func(t *testing.T) {
		body, err := json.Marshal(models.PlatformEnrollmentDecisionRequest{
			RequestID: "nonexistent-request-id",
			Decision:  models.PlatformEnrollmentDecisionApprove,
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentDecision, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(createWebSessionCookie(t, env, env.ownerID))
		rr := httptest.NewRecorder()

		env.httpsRouter.ServeHTTP(rr, req)

		// 404 proves the handler was reached (owner authorized) and the
		// request was not found. A 401/403 would mean auth failed.
		assert.Equal(t, http.StatusNotFound, rr.Code, "owner cookie must reach the decision handler; nonexistent request returns 404")
	})
}

// ============================================================================
// Auth mode denial tests (HTTPS router)
// ============================================================================

// TestPlatformEnrollmentRouter_OwnerRoutesDenyMissingIdentity proves that
// pending and decision deny requests with no authentication context (no
// web session cookie, no mTLS certificate). The auth middleware returns 401.
func TestPlatformEnrollmentRouter_OwnerRoutesDenyMissingIdentity(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)

	t.Run("pending denies missing identity", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, constants.APIPaths.AuthPlatformEnrollmentPending, nil)
		req.TLS = nil
		rr := httptest.NewRecorder()

		env.httpsRouter.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code, "pending must deny missing identity")
	})

	t.Run("decision denies missing identity", func(t *testing.T) {
		body, err := json.Marshal(models.PlatformEnrollmentDecisionRequest{
			RequestID: "any",
			Decision:  models.PlatformEnrollmentDecisionApprove,
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentDecision, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.TLS = nil
		rr := httptest.NewRecorder()

		env.httpsRouter.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code, "decision must deny missing identity")
	})
}

// TestPlatformEnrollmentRouter_OwnerRoutesDenyNonOwner proves that pending
// and decision deny an authenticated but non-owner identity (an active
// second user). The auth middleware stamps the second user's ID in context;
// the controller's requireActiveFirstUser rejects with 403.
func TestPlatformEnrollmentRouter_OwnerRoutesDenyNonOwner(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)

	secondUser, err := env.userSvc.CreateUser(t.Context())
	require.NoError(t, err)
	require.NotEqual(t, env.ownerID, secondUser.ID, "second user must be a different user")

	t.Run("pending denies non-owner", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, constants.APIPaths.AuthPlatformEnrollmentPending, nil)
		req.AddCookie(createWebSessionCookie(t, env, secondUser.ID))
		rr := httptest.NewRecorder()

		env.httpsRouter.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusForbidden, rr.Code, "pending must deny non-owner")
	})

	t.Run("decision denies non-owner", func(t *testing.T) {
		body, err := json.Marshal(models.PlatformEnrollmentDecisionRequest{
			RequestID: "any",
			Decision:  models.PlatformEnrollmentDecisionApprove,
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentDecision, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(createWebSessionCookie(t, env, secondUser.ID))
		rr := httptest.NewRecorder()

		env.httpsRouter.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusForbidden, rr.Code, "decision must deny non-owner")
	})
}

// TestPlatformEnrollmentRouter_OwnerRoutesDenyInactiveOwner proves that
// pending and decision deny an inactive (disabled) first user. The auth
// middleware's web session validation rejects disabled users with 401
// ("identity disabled"), providing defense-in-depth before the controller's
// own IsActive check.
func TestPlatformEnrollmentRouter_OwnerRoutesDenyInactiveOwner(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)

	// Create a web session for the owner BEFORE disabling, so the session
	// exists but the user is inactive when the request is made.
	cookie := createWebSessionCookie(t, env, env.ownerID)

	require.NoError(t, env.userSvc.Disable(t.Context(), env.ownerID, "test-inactive", "test-actor", ""))

	t.Run("pending denies inactive owner", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, constants.APIPaths.AuthPlatformEnrollmentPending, nil)
		req.AddCookie(cookie)
		rr := httptest.NewRecorder()

		env.httpsRouter.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code, "pending must deny inactive owner")
		assert.Contains(t, rr.Body.String(), "identity disabled",
			"middleware must reject the disabled user's session")
	})

	t.Run("decision denies inactive owner", func(t *testing.T) {
		body, err := json.Marshal(models.PlatformEnrollmentDecisionRequest{
			RequestID: "any",
			Decision:  models.PlatformEnrollmentDecisionApprove,
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentDecision, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(cookie)
		rr := httptest.NewRecorder()

		env.httpsRouter.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code, "decision must deny inactive owner")
		assert.Contains(t, rr.Body.String(), "identity disabled",
			"middleware must reject the disabled user's session")
	})
}

// TestPlatformEnrollmentRouter_OwnerRoutesDenyRevokedSession proves that
// pending and decision deny an expired/revoked web session. The auth
// middleware's web session validation rejects expired sessions with 401
// ("web session expired").
func TestPlatformEnrollmentRouter_OwnerRoutesDenyRevokedSession(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)

	cookie := createExpiredWebSessionCookie(t, env, env.ownerID)

	t.Run("pending denies expired session", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, constants.APIPaths.AuthPlatformEnrollmentPending, nil)
		req.AddCookie(cookie)
		rr := httptest.NewRecorder()

		env.httpsRouter.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code, "pending must deny expired session")
		assert.Contains(t, rr.Body.String(), "web session expired",
			"middleware must reject the expired session")
	})

	t.Run("decision denies expired session", func(t *testing.T) {
		body, err := json.Marshal(models.PlatformEnrollmentDecisionRequest{
			RequestID: "any",
			Decision:  models.PlatformEnrollmentDecisionApprove,
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentDecision, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(cookie)
		rr := httptest.NewRecorder()

		env.httpsRouter.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusUnauthorized, rr.Code, "decision must deny expired session")
		assert.Contains(t, rr.Body.String(), "web session expired",
			"middleware must reject the expired session")
	})
}

// TestPlatformEnrollmentRouter_OwnerRoutesDenyAppIdentity proves that
// pending and decision deny an mTLS-authenticated app identity. The auth
// middleware's handleAppAuth path looks up the app policy; with no policy
// (deny-by-default), the request is rejected. An app identity must never
// reach the owner-only decision endpoint.
func TestPlatformEnrollmentRouter_OwnerRoutesDenyAppIdentity(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)

	cert := appMTLSCert(t)

	t.Run("pending denies app identity", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, constants.APIPaths.AuthPlatformEnrollmentPending, nil)
		req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}
		rr := httptest.NewRecorder()

		env.httpsRouter.ServeHTTP(rr, req)

		assert.True(t, rr.Code == http.StatusUnauthorized || rr.Code == http.StatusForbidden,
			"pending must deny app identity (got %d; expected 401 or 403)", rr.Code)
	})

	t.Run("decision denies app identity", func(t *testing.T) {
		body, err := json.Marshal(models.PlatformEnrollmentDecisionRequest{
			RequestID: "any",
			Decision:  models.PlatformEnrollmentDecisionApprove,
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentDecision, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}
		rr := httptest.NewRecorder()

		env.httpsRouter.ServeHTTP(rr, req)

		assert.True(t, rr.Code == http.StatusUnauthorized || rr.Code == http.StatusForbidden,
			"decision must deny app identity (got %d; expected 401 or 403)", rr.Code)
	})
}

// ============================================================================
// Full flow test through the router
// ============================================================================

// TestPlatformEnrollmentRouter_FullApproveFlowThroughHTTPS proves the
// complete enrollment flow through the HTTPS router: create a request,
// list pending (owner sees it), approve it (owner decides), and verify the
// request is no longer pending. This exercises the real auth middleware,
// real controller, real enrollment service, and real governance pipeline
// end-to-end through the router chain.
func TestPlatformEnrollmentRouter_FullApproveFlowThroughHTTPS(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)

	// Generate a dashboard CSR and create a request via the HTTPS router
	// (RouteAuthNone — no auth needed).
	csr, _ := generateAppCSRAndKey(t)
	token, tokenHash := newPlatformEnrollmentTestToken(t)
	createBody, err := json.Marshal(models.PlatformEnrollmentCreateRequest{
		TokenHash:     tokenHash,
		ComponentKind: models.PlatformComponentDashboard,
		InstanceID:    "dashboard-router-1",
		Hostname:      "dashboard-router.local",
		App:           &models.PlatformAppCSRPayload{CSRPEM: csr},
	})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentRequest, bytes.NewReader(createBody))
	req.Header.Set("Content-Type", "application/json")
	req.TLS = nil
	rr := httptest.NewRecorder()
	env.httpsRouter.ServeHTTP(rr, req)
	require.Equal(t, http.StatusCreated, rr.Code, "request creation must succeed via HTTPS router")

	var createResp models.PlatformEnrollmentCreateResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &createResp))
	require.NotEmpty(t, createResp.RequestID)
	rememberPlatformEnrollmentTestToken(createResp.RequestID, token)
	assert.NotContains(t, rr.Body.String(), `"token"`, "create response must not return the requester token")

	// List pending as the owner — the request must appear.
	pendingReq := httptest.NewRequest(http.MethodGet, constants.APIPaths.AuthPlatformEnrollmentPending, nil)
	pendingReq.AddCookie(createWebSessionCookie(t, env, env.ownerID))
	pendingRR := httptest.NewRecorder()
	env.httpsRouter.ServeHTTP(pendingRR, pendingReq)
	require.Equal(t, http.StatusOK, pendingRR.Code, "pending list must succeed with owner cookie")

	var pendingResp models.PlatformEnrollmentPendingResponse
	require.NoError(t, json.Unmarshal(pendingRR.Body.Bytes(), &pendingResp))
	require.Len(t, pendingResp.Requests, 1, "one pending request must be visible to the owner")
	assert.Equal(t, createResp.RequestID, pendingResp.Requests[0].RequestID)
	assert.Equal(t, models.PlatformComponentDashboard, pendingResp.Requests[0].ComponentKind)
	// The pending list must never expose the requester token.
	assert.NotContains(t, pendingRR.Body.String(), platformEnrollmentTestToken(t, createResp.RequestID),
		"pending list must never expose the requester token")

	// Approve the request as the owner via the decision endpoint.
	decBody, err := json.Marshal(models.PlatformEnrollmentDecisionRequest{
		RequestID: createResp.RequestID,
		Decision:  models.PlatformEnrollmentDecisionApprove,
	})
	require.NoError(t, err)
	decReq := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentDecision, bytes.NewReader(decBody))
	decReq.Header.Set("Content-Type", "application/json")
	decReq.AddCookie(createWebSessionCookie(t, env, env.ownerID))
	decRR := httptest.NewRecorder()
	env.httpsRouter.ServeHTTP(decRR, decReq)
	require.Equal(t, http.StatusOK, decRR.Code, "decision must succeed with owner cookie")

	var decResp models.PlatformEnrollmentDecisionResponse
	require.NoError(t, json.Unmarshal(decRR.Body.Bytes(), &decResp))
	assert.Equal(t, createResp.RequestID, decResp.RequestID)
	assert.Equal(t, models.PlatformEnrollmentStateApproved, decResp.State)

	// Approved requests no longer await an owner decision and are excluded from the pending list.
	pendingReq2 := httptest.NewRequest(http.MethodGet, constants.APIPaths.AuthPlatformEnrollmentPending, nil)
	pendingReq2.AddCookie(createWebSessionCookie(t, env, env.ownerID))
	pendingRR2 := httptest.NewRecorder()
	env.httpsRouter.ServeHTTP(pendingRR2, pendingReq2)
	require.Equal(t, http.StatusOK, pendingRR2.Code)

	var pendingResp2 models.PlatformEnrollmentPendingResponse
	require.NoError(t, json.Unmarshal(pendingRR2.Body.Bytes(), &pendingResp2))
	assert.Empty(t, pendingResp2.Requests)
}

// TestPlatformEnrollmentRouter_StatusNoStoreHeader proves that the status
// endpoint sets Cache-Control: no-store, preventing intermediate caches from
// storing token-scoped responses.
func TestPlatformEnrollmentRouter_StatusNoStoreHeader(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)

	// Create a request so we have a valid token to query status.
	csr, _ := generateAppCSRAndKey(t)
	token, tokenHash := newPlatformEnrollmentTestToken(t)
	createBody, _ := json.Marshal(models.PlatformEnrollmentCreateRequest{
		TokenHash:     tokenHash,
		ComponentKind: models.PlatformComponentDashboard,
		InstanceID:    "dashboard-nostore-1",
		Hostname:      "dashboard-nostore.local",
		App:           &models.PlatformAppCSRPayload{CSRPEM: csr},
	})
	req := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentRequest, bytes.NewReader(createBody))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	env.httpsRouter.ServeHTTP(rr, req)
	require.Equal(t, http.StatusCreated, rr.Code)
	var createResp models.PlatformEnrollmentCreateResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &createResp))
	rememberPlatformEnrollmentTestToken(createResp.RequestID, token)

	// Query status and verify the no-store header.
	statusReq := httptest.NewRequest(http.MethodGet, constants.APIPaths.AuthPlatformEnrollmentStatus+"?token="+url.QueryEscape(platformEnrollmentTestToken(t, createResp.RequestID)), nil)
	statusRR := httptest.NewRecorder()
	env.httpsRouter.ServeHTTP(statusRR, statusReq)
	require.Equal(t, http.StatusOK, statusRR.Code)
	assert.Equal(t, "no-store", statusRR.Header().Get("Cache-Control"),
		"status endpoint must set Cache-Control: no-store")
}

// TestPlatformEnrollmentRouter_PendingNoStoreHeader proves that the pending
// endpoint sets Cache-Control: no-store, preventing intermediate caches from
// storing owner-visible metadata.
func TestPlatformEnrollmentRouter_PendingNoStoreHeader(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.AuthPlatformEnrollmentPending, nil)
	req.AddCookie(createWebSessionCookie(t, env, env.ownerID))
	rr := httptest.NewRecorder()
	env.httpsRouter.ServeHTTP(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, "no-store", rr.Header().Get("Cache-Control"),
		"pending endpoint must set Cache-Control: no-store")
}

// TestPlatformEnrollmentRouter_PreBootstrapRequestRejected proves that the
// request endpoint rejects enrollment requests before the gateway is
// bootstrapped (no users exist). This is invariant 1: a gateway with no users
// never issues a platform certificate. The test creates a fresh gateway
// without an owner and asserts the request is rejected with 403.
func TestPlatformEnrollmentRouter_PreBootstrapRequestRejected(t *testing.T) {
	// Build a gateway with NO owner (not bootstrapped).
	env := setupPlatformEnrollmentEnv(t, false)
	h := env.svc.GetHTTPHandler()
	require.NotNil(t, h)
	httpsRouter := h.buildPublicRouter()

	csr, _ := generateAppCSRAndKey(t)
	_, tokenHash := newPlatformEnrollmentTestToken(t)
	body, err := json.Marshal(models.PlatformEnrollmentCreateRequest{
		TokenHash:     tokenHash,
		ComponentKind: models.PlatformComponentDashboard,
		InstanceID:    "dashboard-pre-bootstrap-1",
		Hostname:      "dashboard-pre-bootstrap.local",
		App:           &models.PlatformAppCSRPayload{CSRPEM: csr},
	})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentRequest, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	httpsRouter.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusForbidden, rr.Code,
		"pre-bootstrap request must be rejected with 403 (invariant 1)")
	assert.Contains(t, rr.Body.String(), constants.ErrPlatformEnrollmentRequiresBootstrap.Error(),
		"the typed bootstrap-required error must be returned")
}

// TestPlatformEnrollmentRouter_CSRValidationRejectsInvalidBody proves that
// the request endpoint validates the request body and rejects invalid JSON
// with 400, proving the handler was reached (not blocked by auth) and
// performs input validation.
func TestPlatformEnrollmentRouter_CSRValidationRejectsInvalidBody(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)

	t.Run("invalid JSON returns 400", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentRequest, bytes.NewReader([]byte("not json")))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		env.httpsRouter.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusBadRequest, rr.Code, "invalid JSON must return 400")
	})

	t.Run("invalid component kind returns 400", func(t *testing.T) {
		body, err := json.Marshal(models.PlatformEnrollmentCreateRequest{
			ComponentKind: models.PlatformComponentKind("unknown"),
			InstanceID:    "x",
			Hostname:      "x.local",
			App:           &models.PlatformAppCSRPayload{CSRPEM: "invalid"},
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentRequest, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		env.httpsRouter.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusBadRequest, rr.Code, "invalid component kind must return 400")
	})

	t.Run("malformed token hash returns 400", func(t *testing.T) {
		body, err := json.Marshal(models.PlatformEnrollmentCreateRequest{
			TokenHash: strings.Repeat("A", 64), ComponentKind: models.PlatformComponentDashboard,
			InstanceID: "dashboard-invalid-token-hash", Hostname: "dashboard.local",
			App: &models.PlatformAppCSRPayload{CSRPEM: "invalid"},
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentRequest, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		env.httpsRouter.ServeHTTP(rr, req)
		assert.Equal(t, http.StatusBadRequest, rr.Code, "malformed create token hash must return 400")
	})
}

// TestPlatformEnrollmentRouter_MethodEnforcement proves that each route
// rejects the wrong HTTP method with 405 Method Not Allowed.
func TestPlatformEnrollmentRouter_MethodEnforcement(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)

	cases := []struct {
		name        string
		path        string
		wrongMethod string
	}{
		{"request rejects GET", constants.APIPaths.AuthPlatformEnrollmentRequest, http.MethodGet},
		{"status rejects POST", constants.APIPaths.AuthPlatformEnrollmentStatus, http.MethodPost},
		{"complete rejects GET", constants.APIPaths.AuthPlatformEnrollmentComplete, http.MethodGet},
		{"pending rejects POST", constants.APIPaths.AuthPlatformEnrollmentPending, http.MethodPost},
		{"enrolled rejects POST", constants.APIPaths.AuthPlatformEnrollmentEnrolled, http.MethodPost},
		{"decision rejects GET", constants.APIPaths.AuthPlatformEnrollmentDecision, http.MethodGet},
		{"revoke rejects GET", constants.APIPaths.AuthPlatformEnrollmentRevoke, http.MethodGet},
		{"receipts rejects POST", constants.APIPaths.AuthPlatformEnrollmentReceipts, http.MethodPost},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.wrongMethod, tc.path, nil)
			// Add owner cookie for pending/decision so we get past auth
			// and reach the method check.
			req.AddCookie(createWebSessionCookie(t, env, env.ownerID))
			rr := httptest.NewRecorder()
			env.httpsRouter.ServeHTTP(rr, req)

			assert.Equal(t, http.StatusMethodNotAllowed, rr.Code,
				"wrong method must return 405")
		})
	}
}

func postPlatformEnrollmentRevoke(t *testing.T, env *platformEnrollmentRouterEnv, cookie *http.Cookie, requestID string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(models.PlatformEnrollmentRevokeRequest{RequestID: requestID, Reason: "retired"})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentRevoke, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rr := httptest.NewRecorder()
	env.httpsRouter.ServeHTTP(rr, req)
	return rr
}

func TestPlatformEnrollmentRouter_RevokeAuthorizationAndRequestStates(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)
	ownerCookie := createWebSessionCookie(t, env, env.ownerID)

	t.Run("missing identity is rejected", func(t *testing.T) {
		rr := postPlatformEnrollmentRevoke(t, env, nil, "missing-request")
		assert.Equal(t, http.StatusUnauthorized, rr.Code)
	})

	t.Run("non-owner identity is rejected", func(t *testing.T) {
		secondUser, err := env.userSvc.CreateUser(t.Context())
		require.NoError(t, err)
		rr := postPlatformEnrollmentRevoke(t, env, createWebSessionCookie(t, env, secondUser.ID), "missing-request")
		assert.Equal(t, http.StatusForbidden, rr.Code)
	})

	t.Run("missing request is not found", func(t *testing.T) {
		rr := postPlatformEnrollmentRevoke(t, env, ownerCookie, "missing-request")
		assert.Equal(t, http.StatusNotFound, rr.Code)
	})

	csr, _ := generateAppCSRAndKey(t)
	pending, err := createPlatformEnrollmentRequest(t, env.enrollSvc, context.Background(), models.PlatformEnrollmentCreateRequest{
		ComponentKind: models.PlatformComponentDashboard,
		InstanceID:    "dashboard-revoke-pending",
		Hostname:      "dashboard-revoke-pending.local",
		App:           &models.PlatformAppCSRPayload{CSRPEM: csr},
	}, "https://gateway.local/console")
	require.NoError(t, err)

	t.Run("pending request is rejected", func(t *testing.T) {
		rr := postPlatformEnrollmentRevoke(t, env, ownerCookie, pending.RequestID)
		assert.Equal(t, http.StatusForbidden, rr.Code)
		assert.Contains(t, rr.Body.String(), constants.ErrPlatformEnrollmentNotApproved.Error())
	})

	deniedCSR, _ := generateAppCSRAndKey(t)
	denied, err := createPlatformEnrollmentRequest(t, env.enrollSvc, context.Background(), models.PlatformEnrollmentCreateRequest{
		ComponentKind: models.PlatformComponentDashboard,
		InstanceID:    "dashboard-revoke-denied",
		Hostname:      "dashboard-revoke-denied.local",
		App:           &models.PlatformAppCSRPayload{CSRPEM: deniedCSR},
	}, "https://gateway.local/console")
	require.NoError(t, err)
	_, err = env.enrollSvc.Decide(context.Background(), env.ownerID, models.PlatformEnrollmentDecisionRequest{
		RequestID: denied.RequestID,
		Decision:  models.PlatformEnrollmentDecisionDeny,
	})
	require.NoError(t, err)

	t.Run("denied request is rejected", func(t *testing.T) {
		rr := postPlatformEnrollmentRevoke(t, env, ownerCookie, denied.RequestID)
		assert.Equal(t, http.StatusForbidden, rr.Code)
		assert.Contains(t, rr.Body.String(), constants.ErrPlatformEnrollmentRequestDenied.Error())
	})

	completedCSR, completedKey := generateAppCSRAndKey(t)
	requestID, token, approved := createAndApproveRequest(t, env.testEnv, models.PlatformComponentDashboard, "dashboard-revoke-completed", "dashboard-revoke-completed.local", completedCSR, "")
	_, err = env.enrollSvc.Complete(context.Background(), token, models.PlatformEnrollmentProofs{App: signCompletionTranscript(t, approved, completedKey)})
	require.NoError(t, err)

	t.Run("completed and already revoked requests succeed", func(t *testing.T) {
		for range 2 {
			rr := postPlatformEnrollmentRevoke(t, env, ownerCookie, requestID)
			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			var response models.PlatformEnrollmentRevokeResponse
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &response))
			assert.Equal(t, models.PlatformEnrollmentStateRevoked, response.State)
		}
	})
}

func TestPlatformEnrollmentRouter_BatchDecisionAuthorizationAndAtomicResult(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)
	batch := models.PlatformEnrollmentBatchDecisionRequest{Decision: models.PlatformEnrollmentDecisionApprove, Reason: "reviewed"}
	for i := 0; i < 2; i++ {
		csr, _ := generateAppCSRAndKey(t)
		response, err := createPlatformEnrollmentRequest(t, env.enrollSvc, t.Context(), models.PlatformEnrollmentCreateRequest{
			ComponentKind: models.PlatformComponentDashboard, InstanceID: fmt.Sprintf("batch-%d", i), Hostname: "batch.local",
			App: &models.PlatformAppCSRPayload{CSRPEM: csr},
		}, "https://gateway.local")
		require.NoError(t, err)
		batch.Requests = append(batch.Requests, models.PlatformEnrollmentDecisionTarget{RequestID: response.RequestID, Fingerprints: response.Fingerprints})
	}
	body, err := json.Marshal(batch)
	require.NoError(t, err)
	outsider, err := env.userSvc.CreateUser(t.Context())
	require.NoError(t, err)
	for _, tc := range []struct {
		name, user string
		want       int
	}{
		{"anonymous", "", http.StatusUnauthorized}, {"non-owner", outsider.ID, http.StatusForbidden}, {"owner", env.ownerID, http.StatusOK}, {"already decided", env.ownerID, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentBatchDecision, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			if tc.user != "" {
				req.AddCookie(createWebSessionCookie(t, env, tc.user))
			}
			rr := httptest.NewRecorder()
			env.httpsRouter.ServeHTTP(rr, req)
			require.Equal(t, tc.want, rr.Code, rr.Body.String())
			if tc.want == http.StatusOK {
				var resp models.PlatformEnrollmentBatchDecisionResponse
				require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
				require.Len(t, resp.Requests, 2)
				require.NotEmpty(t, resp.ReceiptID)
			}
		})
	}
}

func TestPlatformEnrollmentRouter_ReceiptsEndpointReturnsAllEnrollmentReceiptsForOwner(t *testing.T) {
	env := setupPlatformEnrollmentRouterEnv(t)
	operatorCSR, operatorKey := generateOperatorCSRAndKey(t)
	requestID, token, approved := createAndApproveRequest(t, env.testEnv,
		models.PlatformComponentOperator, "operator-receipts", "operator-receipts.local",
		"", operatorCSR)
	_, err := env.enrollSvc.Complete(t.Context(), token, models.PlatformEnrollmentProofs{
		Operator: signCompletionTranscript(t, approved, operatorKey),
	})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.AuthPlatformEnrollmentReceipts+"?request_id="+url.QueryEscape(requestID), nil)
	req.AddCookie(createWebSessionCookie(t, env, env.ownerID))
	rr := httptest.NewRecorder()
	env.httpsRouter.ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	var resp models.PlatformEnrollmentReceiptsResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	assert.Equal(t, requestID, resp.RequestID)
	require.Len(t, resp.Receipts, 4)
	actions := make([]string, len(resp.Receipts))
	for i, raw := range resp.Receipts {
		receipt := &operatorv1.EventReceipt{}
		require.NoError(t, (protojson.UnmarshalOptions{DiscardUnknown: false}).Unmarshal(raw, receipt))
		actions[i] = receipt.GetActionType()
		assert.Equal(t, string(constants.DocIDEmbeddedOperator), receipt.GetDeterministicStageEvidence()[0].GetOperatorId())
	}
	assert.Equal(t, []string{
		string(constants.ActionTypePlatformEnrollmentCreate),
		string(constants.ActionTypePlatformEnrollmentDecide),
		string(constants.ActionTypePlatformEnrollmentIssue),
		string(constants.ActionTypePlatformEnrollmentCreateSession),
	}, actions)
}

func TestPlatformEnrollmentRouter_BrowserBootstrappedOwnerCanIssueOperator(t *testing.T) {
	testEnv := setupPlatformEnrollmentEnv(t, false)
	h := testEnv.svc.GetHTTPHandler()
	require.NotNil(t, h, "HTTP handler must be wired after construction")
	httpsRouter := h.buildPublicRouter()

	waitCtx, cancelWait := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancelWait)
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- testEnv.userSvc.WaitForAnyUser(waitCtx)
	}()

	// First owner signs in through the browser console bootstrap challenge.
	bootstrapReq := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPasskeysConsoleRegisterChallenge, strings.NewReader(`{}`))
	bootstrapReq.Header.Set("Content-Type", "application/json")
	bootstrapRR := httptest.NewRecorder()
	httpsRouter.ServeHTTP(bootstrapRR, bootstrapReq)
	require.Equal(t, http.StatusOK, bootstrapRR.Code, bootstrapRR.Body.String())

	var bootstrapResp models.PasskeyRegisterChallengeResponse
	require.NoError(t, json.Unmarshal(bootstrapRR.Body.Bytes(), &bootstrapResp))
	require.True(t, bootstrapResp.Success)
	require.NotEmpty(t, bootstrapResp.UserID)
	ownerID := bootstrapResp.UserID

	select {
	case err := <-waitDone:
		require.NoError(t, err, "WaitForAnyUser must unblock when browser bootstrap creates the first owner")
	case <-time.After(2 * time.Second):
		cancelWait()
		<-waitDone
		t.Fatal("WaitForAnyUser did not unblock after browser bootstrap created the first owner")
	}

	// Verify the persisted user has organization_id and owner role, and the
	// matching organizations document exists.
	owner, err := testEnv.userSvc.GetByID(t.Context(), ownerID)
	require.NoError(t, err)
	require.NotNil(t, owner)
	assert.Equal(t, ownerID, owner.OrganizationID, "browser-bootstrapped owner must have organization_id")
	assert.Equal(t, []string{string(constants.UserRoleOwner)}, owner.Roles, "browser-bootstrapped owner must have the owner role")

	orgDoc, err := testEnv.docStore.DocGet(t.Context(), marshaler.CollectionName(constants.CollectionOrganizations), owner.OrganizationID)
	require.NoError(t, err)
	require.NotNil(t, orgDoc, "organizations record must exist for browser-bootstrapped owner")
	var org models.Organization
	require.NoError(t, orgDoc.DecodeWire(&org))
	assert.Equal(t, owner.OrganizationID, org.ID)
	assert.Equal(t, ownerID, org.OwnerUserID)
	assert.Equal(t, []string{ownerID}, org.MemberUserIDs)

	// Approve and complete an Operator enrollment as the browser-bootstrapped owner.
	operatorCSR, operatorKey := generateOperatorCSRAndKey(t)
	createResp, err := createPlatformEnrollmentRequest(t, testEnv.enrollSvc, t.Context(), models.PlatformEnrollmentCreateRequest{
		ComponentKind:     models.PlatformComponentOperator,
		InstanceID:        "browser-owner-op",
		Hostname:          "browser-owner-op.local",
		SystemFingerprint: "browser-owner-op-fp",
		Operator: &models.PlatformOperatorCSRPayload{
			OperatorCSRPEM:    operatorCSR,
			ActuatorPublicKey: testActuatorPublicKeyHex,
			AuditorPublicKey:  testAuditorPublicKeyHex,
			AuditorKeyID:      testAuditorKeyID,
		},
	}, "https://gateway.local/console")
	require.NoError(t, err)
	requestID := createResp.RequestID
	token := platformEnrollmentTestToken(t, requestID)

	session, err := testEnv.svc.webSessionSvc.CreateWebSession(t.Context(), ownerID)
	require.NoError(t, err)
	decisionBody, err := json.Marshal(models.PlatformEnrollmentDecisionRequest{
		RequestID: requestID,
		Decision:  models.PlatformEnrollmentDecisionApprove,
	})
	require.NoError(t, err)
	decideReq := httptest.NewRequest(http.MethodPost, constants.APIPaths.AuthPlatformEnrollmentDecision, bytes.NewReader(decisionBody))
	decideReq.Header.Set("Content-Type", "application/json")
	decideReq.AddCookie(&http.Cookie{Name: constants.WebSessionCookieName, Value: session.ID})
	decideRR := httptest.NewRecorder()
	httpsRouter.ServeHTTP(decideRR, decideReq)
	require.Equal(t, http.StatusOK, decideRR.Code, decideRR.Body.String())

	approved, err := testEnv.enrollSvc.GetRequest(t.Context(), requestID)
	require.NoError(t, err)
	completed, err := testEnv.enrollSvc.Complete(t.Context(), token, models.PlatformEnrollmentProofs{
		Operator: signCompletionTranscript(t, approved, operatorKey),
	})
	require.NoError(t, err, "Operator issuance must succeed for a browser-bootstrapped owner")
	require.NotNil(t, completed.Operator)
	assert.NotEmpty(t, completed.Operator.OperatorID)
	assert.NotEmpty(t, completed.Operator.OperatorSessionID)
	assert.NotEmpty(t, completed.Operator.OperatorCert)
}

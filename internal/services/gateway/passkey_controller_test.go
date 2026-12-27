// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/response"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// newTestPasskeyController constructs a PasskeyController backed by a real
// PasskeyHandler with a minimal PasskeyService. The service stores are never
// reached on the method-guard / auth-guard early-return paths exercised below,
// keeping this a fast Tier 1 unit test with no DB.
func newTestPasskeyController(t *testing.T) *PasskeyController {
	t.Helper()
	logger := testutil.NewTestLogger()
	resp := response.NewWriter(logger)
	h := NewPasskeyHandler(PasskeyHandlerDeps{Service: &PasskeyService{logger: logger}, Responder: resp})
	return newPasskeyController(PasskeyControllerDeps{Handler: h})
}

func TestNewPasskeyService_RequiresDependencies(t *testing.T) {
	logger := testutil.NewTestLogger()
	docStore := &DocumentStoreService{}
	userSvc := NewUserService(docStore, logger)
	cfg := &PasskeyConfig{RpID: "localhost", RpName: "ztd"}

	cases := []struct {
		name     string
		docStore *DocumentStoreService
		userSvc  *UserService
		logger   *slog.Logger
		cfg      *PasskeyConfig
	}{
		{name: "nil docStore", userSvc: userSvc, logger: logger, cfg: cfg},
		{name: "nil userSvc", docStore: docStore, logger: logger, cfg: cfg},
		{name: "nil logger", docStore: docStore, userSvc: userSvc, cfg: cfg},
		{name: "nil cfg", docStore: docStore, userSvc: userSvc, logger: logger},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, err := NewPasskeyService(tc.docStore, tc.userSvc, tc.logger, tc.cfg)
			require.ErrorIs(t, err, constants.ErrMissingRequiredField)
			assert.Nil(t, svc)
		})
	}
}

func TestNewPasskeyController_Wiring(t *testing.T) {
	c := newTestPasskeyController(t)

	assert.NotNil(t, c.PasskeyHandler(), "PasskeyHandler accessor should return the wrapped handler")
}

func TestNewPasskeyController_NilDeps(t *testing.T) {
	c := newPasskeyController(PasskeyControllerDeps{})
	require.NotNil(t, c)
	assert.Nil(t, c.PasskeyHandler(), "PasskeyHandler accessor should be nil when no handler is wired")
}

// TestPasskeyController_CfgReturningMethods_Delegate verifies the four
// cfg-returning methods return a non-nil http.HandlerFunc that delegates to
// the underlying PasskeyHandler. A GET request hits the underlying handler's
// POST-only method guard and returns 405, proving the call reached it.
func TestPasskeyController_CfgReturningMethods_Delegate(t *testing.T) {
	c := newTestPasskeyController(t)
	cfg := passkeyHandlerConfig{}

	cases := []struct {
		name string
		fn   func(cfg passkeyHandlerConfig) http.HandlerFunc
	}{
		{"registerChallenge", c.registerChallenge},
		{"registerVerify", c.registerVerify},
		{"authenticateChallenge", c.authenticateChallenge},
		{"authenticateVerify", c.authenticateVerify},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hf := tc.fn(cfg)
			require.NotNil(t, hf, "cfg-returning method should produce a non-nil handler")

			req := httptest.NewRequest(http.MethodGet, "/auth/passkeys", nil)
			rr := httptest.NewRecorder()
			hf(rr, req)

			assert.Equal(t, http.StatusMethodNotAllowed, rr.Code, "GET should hit the POST-only guard in the underlying handler")
			assert.Contains(t, rr.Body.String(), "method not allowed")
		})
	}
}

// TestPasskeyController_DirectHandlerMethods_Delegate verifies the eight
// direct-delegation methods route through to the underlying PasskeyHandler.
// Each is exercised via an early-return guard (wrong method or missing user
// context) so no DB access is needed.
func TestPasskeyController_DirectHandlerMethods_Delegate(t *testing.T) {
	c := newTestPasskeyController(t)

	t.Run("cliStatus/POST->405", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/auth/passkeys/cli/status", nil)
		rr := httptest.NewRecorder()
		c.cliStatus(rr, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
	})

	t.Run("handleApprovalPage/POST->405", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/approve/abc", nil)
		rr := httptest.NewRecorder()
		c.handleApprovalPage(rr, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
	})

	t.Run("handleApprovalAction/no-user->401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/abc/challenge", nil)
		rr := httptest.NewRecorder()
		c.handleApprovalAction(rr, req)
		assert.Equal(t, http.StatusUnauthorized, rr.Code)
	})

	t.Run("handleCLIListSuspended/POST->405", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/approvals/cli", nil)
		rr := httptest.NewRecorder()
		c.handleCLIListSuspended(rr, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
	})

	t.Run("handleListSuspendedTransactions/POST->405", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals", nil)
		rr := httptest.NewRecorder()
		c.handleListSuspendedTransactions(rr, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
	})

	t.Run("listCredentials/POST->405", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/passkeys", nil)
		rr := httptest.NewRecorder()
		c.listCredentials(rr, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
	})

	t.Run("revokeCredential/POST->405", func(t *testing.T) {
		// RevokeCredential guards on DELETE; POST hits the 405 path.
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/passkeys/cred1", nil)
		rr := httptest.NewRecorder()
		c.revokeCredential(rr, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
	})
}

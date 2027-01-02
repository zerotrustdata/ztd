// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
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
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

type fakeGatewayControl struct {
	mu           sync.Mutex
	pending      []models.PlatformEnrollmentPendingRequest
	pendingErr   error
	operators    []*operatorv1.OperatorDocument
	operatorsErr error
	mintErr      error
	capturedMint []models.DeviceLinkKeyCreateRequest
}

func (f *fakeGatewayControl) ListPending(_ context.Context) ([]models.PlatformEnrollmentPendingRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pendingErr != nil {
		return nil, f.pendingErr
	}
	out := make([]models.PlatformEnrollmentPendingRequest, len(f.pending))
	copy(out, f.pending)
	return out, nil
}

func (f *fakeGatewayControl) ListOperators(_ context.Context) ([]*operatorv1.OperatorDocument, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.operatorsErr != nil {
		return nil, f.operatorsErr
	}
	out := make([]*operatorv1.OperatorDocument, len(f.operators))
	copy(out, f.operators)
	return out, nil
}

func (f *fakeGatewayControl) MintDeviceLinkKey(_ context.Context, req models.DeviceLinkKeyCreateRequest) (*models.DeviceLinkKeyCreateResponse, error) {
	f.mu.Lock()
	f.capturedMint = append(f.capturedMint, req)
	mintErr := f.mintErr
	f.mu.Unlock()
	if mintErr != nil {
		return nil, mintErr
	}
	exp := time.Date(2026, 12, 31, 15, 5, 0, 0, time.UTC)
	return &models.DeviceLinkKeyCreateResponse{
		Key:               "ztd_dlk_test_key_123",
		KeyID:             "keyid123",
		ExpiresAt:         exp,
		TTLSeconds:        req.TTLSeconds,
		RootCAFingerprint: "abcdef",
		Keys: []models.DeviceLinkKeyIssued{
			{KeyID: "keyid123", LinkKey: "ztd_dlk_test_key_123", ExpiresAt: exp},
		},
	}, nil
}

type fakeDispatcher struct {
	mu       sync.Mutex
	captured *operatorv1.InferenceDispatchRequest
	resp     *operatorv1.InferenceDispatchResponse
	err      error
}

func (f *fakeDispatcher) Dispatch(_ context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
	f.mu.Lock()
	f.captured = req
	customResp := f.resp
	customErr := f.err
	f.mu.Unlock()
	if customErr != nil {
		return nil, customErr
	}
	if customResp != nil {
		return customResp, nil
	}
	return &operatorv1.InferenceDispatchResponse{
		TransactionId: "tx-ex-999",
		Result: &operatorv1.InferenceResult{
			Model:            req.GetModel(),
			FinishReason:     "stop",
			PromptTokens:     12,
			CompletionTokens: 5,
			TotalTokens:      17,
			OutputHash:       "hash1234",
			Parts: []*operatorv1.InferenceResponsePart{
				{Part: &operatorv1.InferenceResponsePart_Text{Text: "Hello from opendevops.ai Exchange!"}},
			},
		},
		Receipt: &operatorv1.EventReceipt{
			TransactionId: "tx-ex-999",
			Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
			Signature:     "mldsa65-sig",
		},
	}, nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestEnrichListing_PendingReconnectOverridesStaleOperator(t *testing.T) {
	t.Parallel()

	rec := ListingRecord{
		ID:           "listing-reconnect",
		Name:         "Reconnecting Node",
		Model:        "SmolLM2-135M-Instruct-Q4_K_M",
		Capabilities: []string{"inference"},
		OperatorID:   "op-old-stale",
	}
	snap := GatewaySnapshot{
		PendingByBinding: map[string]PendingView{
			"listing-reconnect": {
				RequestID:      "req-reconnect-1",
				Hostname:       "node-1",
				ApproveCommand: "ztd auth enroll approve req-reconnect-1 --yes",
			},
		},
		OperatorByID: map[string]OperatorView{
			"op-old-stale": {
				OperatorID: "op-old-stale",
				Status:     "stale",
			},
		},
	}

	view := enrichListing(rec, snap)
	assert.Equal(t, "pending_approval", view.State)
	require.NotNil(t, view.Pending)
	assert.Equal(t, "req-reconnect-1", view.Pending.RequestID)
}

func TestClientIP_IgnoresSpoofedLeftmostXFFAndNonLoopback(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		remoteAddr string
		xff        string
		realIP     string
		want       string
	}{
		{
			name:       "loopback uses rightmost non-loopback XFF ignoring spoofed leftmost",
			remoteAddr: "127.0.0.1:41234",
			xff:        "1.2.3.4, 203.0.113.5",
			want:       "203.0.113.5",
		},
		{
			name:       "loopback skips trailing loopback hops in XFF",
			remoteAddr: "[::1]:41234",
			xff:        "9.9.9.9, 198.51.100.7, 127.0.0.1",
			want:       "198.51.100.7",
		},
		{
			name:       "loopback stops on invalid rightmost XFF and falls back to RemoteAddr",
			remoteAddr: "127.0.0.1:41234",
			xff:        "203.0.113.5, not-an-ip",
			want:       "127.0.0.1",
		},
		{
			name:       "loopback ignores spoofed X-Real-IP when XFF is malformed",
			remoteAddr: "127.0.0.1:41234",
			xff:        "203.0.113.5, not-an-ip",
			realIP:     "198.51.100.99",
			want:       "127.0.0.1",
		},
		{
			name:       "loopback ignores spoofed X-Real-IP when XFF contains only loopback hops",
			remoteAddr: "127.0.0.1:41234",
			xff:        "127.0.0.1, ::1",
			realIP:     "198.51.100.99",
			want:       "127.0.0.1",
		},
		{
			name:       "IPv4-mapped IPv6 loopback RemoteAddr unmaps before loopback check",
			remoteAddr: "[::ffff:7f00:1]:41234",
			xff:        "1.2.3.4, 203.0.113.42",
			want:       "203.0.113.42",
		},
		{
			name:       "loopback uses valid non-loopback X-Real-IP when XFF absent",
			remoteAddr: "127.0.0.1:41234",
			realIP:     "203.0.113.9",
			want:       "203.0.113.9",
		},
		{
			name:       "non-loopback RemoteAddr ignores XFF and X-Real-IP completely",
			remoteAddr: "198.51.100.25:55555",
			xff:        "1.1.1.1, 2.2.2.2",
			realIP:     "3.3.3.3",
			want:       "198.51.100.25",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodPost, "/api/exchange/listings", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if tc.realIP != "" {
				req.Header.Set("X-Real-IP", tc.realIP)
			}
			assert.Equal(t, tc.want, clientIP(req))
		})
	}
}

func TestIPRateLimiter_EnforcesHardCapAndSweepsExpiredBuckets(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	limiter := newIPRateLimiter(RateLimitConfig{
		Requests:   2,
		Window:     time.Minute,
		MaxBuckets: 3,
	}, func() time.Time { return now })

	assert.True(t, limiter.Allow("198.51.100.1"))
	assert.True(t, limiter.Allow("198.51.100.2"))
	assert.True(t, limiter.Allow("198.51.100.3"))

	// Table is full (3/3): new unique IP fails closed (429), existing IP still allowed within its own limit.
	assert.False(t, limiter.Allow("198.51.100.4"))
	assert.True(t, limiter.Allow("198.51.100.1"))
	assert.False(t, limiter.Allow("198.51.100.1"))

	// Advance past window -> opportunistic sweep clears expired buckets and admits new IPs.
	now = now.Add(61 * time.Second)
	assert.True(t, limiter.Allow("198.51.100.4"))
	assert.True(t, limiter.Allow("198.51.100.5"))
}

func TestIPRateLimiter_DefaultsNonPositiveWindowToMinute(t *testing.T) {
	t.Parallel()

	for _, badWindow := range []time.Duration{0, -5 * time.Second} {
		now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
		limiter := newIPRateLimiter(RateLimitConfig{
			Requests: 2,
			Window:   badWindow,
		}, func() time.Time { return now })

		assert.Equal(t, time.Minute, limiter.window)
		assert.True(t, limiter.Allow("198.51.100.10"))
		assert.True(t, limiter.Allow("198.51.100.10"))
		assert.False(t, limiter.Allow("198.51.100.10"), "rate limiting must stay active when configured window <= 0")

		now = now.Add(61 * time.Second)
		assert.True(t, limiter.Allow("198.51.100.10"))
	}
}

func TestSafeModelsDirAndEndpointValidation(t *testing.T) {
	t.Parallel()

	t.Run("models_dir rejects leading dash, traversal, and control chars", func(t *testing.T) {
		t.Parallel()
		valid := []string{"", "~/models", "/workspace/models", "./models", "models-v2/gguf"}
		for _, dir := range valid {
			assert.True(t, isSafeModelsDir(dir), "expected valid models_dir: %q", dir)
		}
		invalid := []string{
			"-evil",
			"--inference-engine",
			"~/-evil",
			"~/../etc",
			"/workspace/../etc/passwd",
			"~/models; rm -rf /",
			"~/models\n--flag",
			"~other/models",
			strings.Repeat("a", 300),
		}
		for _, dir := range invalid {
			assert.False(t, isSafeModelsDir(dir), "expected invalid models_dir: %q", dir)
		}
	})

	t.Run("formatCLIEndpointArg rejects whitespace and shell metacharacters", func(t *testing.T) {
		t.Parallel()
		ep, err := formatCLIEndpointArg("https://enroll.opendevops.ai:8443")
		require.NoError(t, err)
		assert.Equal(t, "enroll.opendevops.ai", ep)

		epPort, err := formatCLIEndpointArg("https://enroll.opendevops.ai:9443")
		require.NoError(t, err)
		assert.Equal(t, "enroll.opendevops.ai:9443", epPort)

		badEndpoints := []string{
			"enroll.opendevops.ai; curl evil.test",
			"enroll.opendevops.ai --evil",
			"-evil.example.com",
			"host$(id).example.com",
			"https://user:pass@enroll.opendevops.ai",
			"https://enroll.opendevops.ai/path",
		}
		for _, bad := range badEndpoints {
			_, err := formatCLIEndpointArg(bad)
			assert.Error(t, err, "expected invalid endpoint: %q", bad)
		}
	})

	t.Run("isLoopbackOrUnspecifiedEndpoint detects loopback and unspecified hosts", func(t *testing.T) {
		t.Parallel()
		for _, loop := range []string{
			"127.0.0.1",
			"127.0.0.1:8443",
			"https://127.0.0.1:8443",
			"127.0.1.1",
			"localhost",
			"localhost:8443",
			"sub.localhost",
			"sub.localhost:8443",
			"https://sub.localhost:8443",
			"[::1]:8443",
			"::1",
			"[::ffff:7f00:1]",
			"[::ffff:7f00:1]:8443",
			"[::ffff:0:0]",
			"0.0.0.0",
			"::",
		} {
			assert.True(t, isLoopbackOrUnspecifiedEndpoint(loop), "expected loopback/unspecified: %q", loop)
		}
		for _, pub := range []string{
			"enroll.opendevops.ai",
			"enroll.opendevops.ai:8443",
			"https://enroll.opendevops.ai:8443",
			"34.63.83.239",
		} {
			assert.False(t, isLoopbackOrUnspecifiedEndpoint(pub), "expected public endpoint: %q", pub)
		}
	})
}

func TestExchangeServer_ContentTypeAndSecurityHeaders(t *testing.T) {
	t.Parallel()

	ctrl := &fakeGatewayControl{}
	live := NewLiveState(ctrl, nil, time.Minute, slog.New(slog.DiscardHandler))
	srv := NewExchangeServer(nil, ctrl, &fakeDispatcher{}, live, ServerConfig{
		PublicEndpoint: "enroll.opendevops.ai",
		AppEnrolled:    true,
		Logger:         slog.New(slog.DiscardHandler),
	})

	// POST /api/exchange/listings without application/json -> 415 + nosniff.
	req1 := httptest.NewRequest(http.MethodPost, "/api/exchange/listings", strings.NewReader(`{"name":"A","model":"m1"}`))
	req1.Header.Set("Content-Type", "text/plain")
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, req1)
	assert.Equal(t, http.StatusUnsupportedMediaType, rec1.Code)
	assert.Equal(t, "nosniff", rec1.Header().Get("X-Content-Type-Options"))

	// POST /api/exchange/chat without Content-Type -> 415 + nosniff.
	req2 := httptest.NewRequest(http.MethodPost, "/api/exchange/chat", strings.NewReader(`{"listing_id":"x","messages":[{"role":"user","content":"hi"}]}`))
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusUnsupportedMediaType, rec2.Code)
	assert.Equal(t, "nosniff", rec2.Header().Get("X-Content-Type-Options"))

	// POST /api/exchange/listings/{id}/link-key with non-empty body and text/plain -> 415 + nosniff.
	req3 := httptest.NewRequest(http.MethodPost, "/api/exchange/listings/id-1/link-key", strings.NewReader(`{"passcode":"p"}`))
	req3.Header.Set("Content-Type", "text/plain")
	rec3 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec3, req3)
	assert.Equal(t, http.StatusUnsupportedMediaType, rec3.Code)
	assert.Equal(t, "nosniff", rec3.Header().Get("X-Content-Type-Options"))

	// POST /api/exchange/listings with unsafe models_dir (leading dash / ..) -> 400.
	for _, badDir := range []string{"-evil", "~/../etc"} {
		body, err := json.Marshal(CreateListingRequest{Name: "Test", Model: "m1", ModelsDir: badDir})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/exchange/listings", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "models_dir=%q must be rejected", badDir)
	}
}

func TestIsVerifiedReceipt_RequiresCompletedStatusAndMatchingTxID(t *testing.T) {
	t.Parallel()

	assert.True(t, isVerifiedReceipt("tx-1", &operatorv1.EventReceipt{
		TransactionId: "tx-1",
		Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
		Signature:     "sig",
	}))
	assert.False(t, isVerifiedReceipt("tx-1", nil))
	assert.False(t, isVerifiedReceipt("", &operatorv1.EventReceipt{
		TransactionId: "tx-1",
		Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
		Signature:     "sig",
	}))
	assert.False(t, isVerifiedReceipt("tx-1", &operatorv1.EventReceipt{
		TransactionId: "tx-other",
		Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
		Signature:     "sig",
	}))
	assert.False(t, isVerifiedReceipt("tx-1", &operatorv1.EventReceipt{
		TransactionId: "tx-1",
		Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED,
		Signature:     "sig",
	}))
	assert.False(t, isVerifiedReceipt("tx-1", &operatorv1.EventReceipt{
		TransactionId: "tx-1",
		Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_UNSPECIFIED,
		Signature:     "sig",
	}))
	assert.False(t, isVerifiedReceipt("tx-1", &operatorv1.EventReceipt{
		TransactionId: "tx-1",
		Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
		Signature:     "",
	}))
}

func TestLiveState_SyncOnce_RequestIDValidationAndErrorSemantics(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	ctrl := &fakeGatewayControl{
		pending: []models.PlatformEnrollmentPendingRequest{
			{
				RequestID:         "req-bad; rm -rf /",
				ComponentKind:     models.PlatformComponentOperator,
				Hostname:          "node-1",
				ExternalBindingID: "listing-unsafe",
				Capabilities:      constants.OperatorCapabilities{constants.OperatorCapabilityInference},
				ExpiresAt:         now.Add(5 * time.Minute),
			},
			{
				RequestID:         "req_safe-123",
				ComponentKind:     models.PlatformComponentOperator,
				Hostname:          "node-2",
				ExternalBindingID: "listing-safe",
				Capabilities:      constants.OperatorCapabilities{constants.OperatorCapabilityInference},
				ExpiresAt:         now.Add(5 * time.Minute),
			},
		},
	}
	live := NewLiveState(ctrl, nil, time.Minute, slog.New(slog.DiscardHandler))
	live.now = func() time.Time { return now }

	require.NoError(t, live.SyncOnce(t.Context()))
	snap := live.Snapshot()
	assert.True(t, snap.Connected)
	assert.Equal(t, now, snap.SyncedAt)
	assert.Empty(t, snap.PendingByBinding["listing-unsafe"].ApproveCommand, "unsafe request_id must not populate approve_command")
	assert.Equal(t, "ztd auth enroll approve req_safe-123 --yes", snap.PendingByBinding["listing-safe"].ApproveCommand)

	// Partial failure must NOT advance SyncedAt and must mark Connected=false.
	errOps := errors.New("operators unavailable")
	now = now.Add(time.Minute)
	ctrl.mu.Lock()
	ctrl.operatorsErr = errOps
	ctrl.mu.Unlock()

	err := live.SyncOnce(t.Context())
	require.ErrorIs(t, err, errOps)
	partialSnap := live.Snapshot()
	assert.False(t, partialSnap.Connected)
	assert.Equal(t, now.Add(-time.Minute), partialSnap.SyncedAt, "partial failure must not advance SyncedAt")

	// Dual failure must return joined errors containing both failures.
	errPending := errors.New("pending unavailable")
	ctrl.mu.Lock()
	ctrl.pendingErr = errPending
	ctrl.mu.Unlock()

	dualErr := live.SyncOnce(t.Context())
	require.ErrorIs(t, dualErr, errPending)
	require.ErrorIs(t, dualErr, errOps)
	assert.False(t, live.Snapshot().Connected)
}

func TestIsOperatorStatusUpdatedEvent_UsesTypedConstants(t *testing.T) {
	t.Parallel()

	for _, ev := range []constants.EventType{
		constants.EventOperatorStatusUpdatedActive,
		constants.EventOperatorStatusUpdatedOffline,
		constants.EventOperatorStatusUpdatedStale,
		constants.EventOperatorStatusUpdatedStopped,
		constants.EventOperatorStatusUpdatedTerminated,
	} {
		assert.True(t, isOperatorStatusUpdatedEvent(string(ev)), "expected event %s to match", ev)
	}
	assert.False(t, isOperatorStatusUpdatedEvent("ztd.v1.operator.status.updated.bogus"))
	assert.False(t, isOperatorStatusUpdatedEvent(string(constants.EventOperatorHeartbeatReceived)))
}

func TestAppInferenceDispatcher_RejectsOversizedResponse(t *testing.T) {
	t.Parallel()

	oversized := bytes.Repeat([]byte("a"), maxInferenceResponseBytes+1)
	disp := &AppInferenceDispatcher{
		baseURL: "https://gateway.local",
		httpClient: &http.Client{
			Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(oversized)),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}

	_, err := disp.Dispatch(t.Context(), &operatorv1.InferenceDispatchRequest{Model: "m1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds")
}

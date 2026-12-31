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

type fakeLinkKeyMinter struct {
	fn func(ctx context.Context, req models.DeviceLinkKeyCreateRequest) (*models.DeviceLinkKeyCreateResponse, error)
}

func (f *fakeLinkKeyMinter) MintDeviceLinkKey(ctx context.Context, req models.DeviceLinkKeyCreateRequest) (*models.DeviceLinkKeyCreateResponse, error) {
	return f.fn(ctx, req)
}

type fakeInferenceDispatcher struct {
	fn func(ctx context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error)
}

func (f *fakeInferenceDispatcher) Dispatch(ctx context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
	return f.fn(ctx, req)
}

func TestInferenceProxy_HealthAndAuth(t *testing.T) {
	t.Parallel()

	proxy, err := NewInferenceProxy(&fakeInferenceDispatcher{}, InferenceProxyConfig{
		Secret:          "bridge-secret-123",
		GatewayEndpoint: "https://enroll.opendevops.ai:8443",
		AppEnrolled:     true,
		LinkKeyMinter:   &fakeLinkKeyMinter{},
		Logger:          slog.New(slog.DiscardHandler),
	})
	require.NoError(t, err)
	h := proxy.Handler()

	// Missing secret -> 401.
	reqUnauth := httptest.NewRequest(http.MethodGet, "/health", nil)
	recUnauth := httptest.NewRecorder()
	h.ServeHTTP(recUnauth, reqUnauth)
	assert.Equal(t, http.StatusUnauthorized, recUnauth.Code)
	assert.Equal(t, "nosniff", recUnauth.Header().Get("X-Content-Type-Options"))

	// Valid secret -> 200.
	reqOK := httptest.NewRequest(http.MethodGet, "/health", nil)
	reqOK.Header.Set(HeaderBridgeSecret, "bridge-secret-123")
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, reqOK)
	assert.Equal(t, http.StatusOK, recOK.Code)
	assert.Equal(t, "nosniff", recOK.Header().Get("X-Content-Type-Options"))

	var health ProxyHealthResponse
	require.NoError(t, json.NewDecoder(recOK.Body).Decode(&health))
	assert.True(t, health.OK)
	assert.True(t, health.AppEnrolled)
	assert.True(t, health.LinkKeysEnabled)
	assert.Equal(t, "https://enroll.opendevops.ai:8443", health.GatewayEndpoint)
}

func TestInferenceProxy_RejectsInvalidGatewayEndpoint(t *testing.T) {
	t.Parallel()

	for _, bad := range []string{
		"enroll.opendevops.ai; rm -rf /",
		"enroll.opendevops.ai --evil",
		"-evil.example.com",
		"https://user:pass@enroll.opendevops.ai:8443",
	} {
		_, err := NewInferenceProxy(&fakeInferenceDispatcher{}, InferenceProxyConfig{
			Secret:          "bridge-secret-123",
			GatewayEndpoint: bad,
			AppEnrolled:     true,
			Logger:          slog.New(slog.DiscardHandler),
		})
		assert.Error(t, err, "expected invalid gateway endpoint to be rejected: %q", bad)
	}
}

func TestInferenceProxy_ChatForwardingAndReceipt(t *testing.T) {
	t.Parallel()

	var (
		mu       sync.Mutex
		captured *operatorv1.InferenceDispatchRequest
		receipt  = &operatorv1.EventReceipt{
			TransactionId: "tx-abc-123",
			Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
			Signature:     "mldsa65-sig-hex",
		}
	)

	dispatcher := &fakeInferenceDispatcher{
		fn: func(_ context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
			mu.Lock()
			captured = req
			rec := receipt
			mu.Unlock()
			return &operatorv1.InferenceDispatchResponse{
				TransactionId: "tx-abc-123",
				Result: &operatorv1.InferenceResult{
					Model:            "SmolLM2-135M-Instruct-Q4_K_M",
					FinishReason:     "stop",
					PromptTokens:     24,
					CompletionTokens: 9,
					TotalTokens:      33,
					OutputHash:       "deadbeef0123",
					Parts: []*operatorv1.InferenceResponsePart{
						{Part: &operatorv1.InferenceResponsePart_Text{Text: "Hi! How can I help?"}},
					},
				},
				Receipt: rec,
			}, nil
		},
	}

	t0 := time.Date(2026, 12, 30, 21, 0, 0, 0, time.UTC)
	calls := 0
	proxy, err := NewInferenceProxy(dispatcher, InferenceProxyConfig{
		Secret:          "bridge-secret-123",
		GatewayEndpoint: "https://enroll.opendevops.ai:8443",
		AppEnrolled:     true,
		Logger:          slog.New(slog.DiscardHandler),
		Now: func() time.Time {
			calls++
			if calls%2 == 1 {
				return t0
			}
			return t0.Add(420 * time.Millisecond)
		},
	})
	require.NoError(t, err)
	h := proxy.Handler()

	temp := float32(0.7)
	maxTok := int32(256)
	payload, err := json.Marshal(ChatProxyRequest{
		RentalID:          "rental-1",
		ProviderAttemptID: "attempt-1",
		OperatorID:        "op-123",
		OperatorSessionID: "sess-123",
		Model:             "SmolLM2-135M-Instruct-Q4_K_M",
		Messages: []ChatProxyMessage{
			{Role: "system", Content: "Be concise."},
			{Role: "user", Content: "Hello!"},
		},
		Temperature: &temp,
		MaxTokens:   &maxTok,
	})
	require.NoError(t, err)

	// Missing Content-Type -> 415.
	reqBadCT := httptest.NewRequest(http.MethodPost, "/v1/inference/chat", bytes.NewReader(payload))
	reqBadCT.Header.Set(HeaderBridgeSecret, "bridge-secret-123")
	recBadCT := httptest.NewRecorder()
	h.ServeHTTP(recBadCT, reqBadCT)
	assert.Equal(t, http.StatusUnsupportedMediaType, recBadCT.Code)

	// Valid request with COMPLETED receipt -> 200 and Verified: true.
	req := httptest.NewRequest(http.MethodPost, "/v1/inference/chat", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderBridgeSecret, "bridge-secret-123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	var out ChatProxyResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&out))
	assert.Equal(t, "rental-1", out.RentalID)
	assert.Equal(t, "attempt-1", out.ProviderAttemptID)
	assert.Equal(t, "SmolLM2-135M-Instruct-Q4_K_M", out.Model)
	assert.Equal(t, "Hi! How can I help?", out.Content)
	assert.Equal(t, "stop", out.FinishReason)
	assert.Equal(t, int32(24), out.Usage.PromptTokens)
	assert.Equal(t, int32(9), out.Usage.CompletionTokens)
	assert.Equal(t, int32(33), out.Usage.TotalTokens)
	assert.Equal(t, int64(420), out.LatencyMS)
	assert.Equal(t, ChatProxyReceipt{
		TransactionID:     "tx-abc-123",
		OperatorID:        "op-123",
		OperatorSessionID: "sess-123",
		OutputHash:        "deadbeef0123",
		Verified:          true,
	}, out.Receipt)

	mu.Lock()
	require.NotNil(t, captured)
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_PRIMARY, captured.GetRole())
	assert.Equal(t, constants.InferenceRequestSchemaVersion, captured.GetRequestSchemaVersion())
	assert.Equal(t, "sess-123", captured.GetTargetOperatorSessionId())
	assert.Equal(t, "attempt-1", captured.GetProviderAttemptId())
	assert.Equal(t, "SmolLM2-135M-Instruct-Q4_K_M", captured.GetModel())
	require.Len(t, captured.GetMessages(), 2)
	assert.Equal(t, operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_SYSTEM, captured.GetMessages()[0].GetRole())
	assert.Equal(t, operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER, captured.GetMessages()[1].GetRole())

	// Non-COMPLETED receipt status -> Verified: false.
	receipt = &operatorv1.EventReceipt{
		TransactionId: "tx-abc-123",
		Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED,
		Signature:     "mldsa65-sig-hex",
	}
	mu.Unlock()

	req2 := httptest.NewRequest(http.MethodPost, "/v1/inference/chat", bytes.NewReader(payload))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set(HeaderBridgeSecret, "bridge-secret-123")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusOK, rec2.Code)
	var out2 ChatProxyResponse
	require.NoError(t, json.NewDecoder(rec2.Body).Decode(&out2))
	assert.False(t, out2.Receipt.Verified, "FAILED receipt status must not be marked Verified")
}

func TestInferenceProxy_RevokeCancelsInFlightChat_TrimmedRentalID(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	dispatcher := &fakeInferenceDispatcher{
		fn: func(ctx context.Context, _ *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}

	proxy, err := NewInferenceProxy(dispatcher, InferenceProxyConfig{
		Secret:          "bridge-secret-123",
		GatewayEndpoint: "https://enroll.opendevops.ai:8443",
		AppEnrolled:     true,
		Logger:          slog.New(slog.DiscardHandler),
	})
	require.NoError(t, err)
	h := proxy.Handler()

	var wg sync.WaitGroup
	t.Cleanup(wg.Wait)

	chatDone := make(chan struct {
		status int
		errOut ProxyErrorResponse
	}, 1)

	wg.Add(1)
	go func() {
		defer wg.Done()
		body, _ := json.Marshal(ChatProxyRequest{
			// Include surrounding whitespace to verify handleChat trims before registerInFlight.
			RentalID:          "  rental-kill-me  ",
			ProviderAttemptID: "attempt-kill-1",
			OperatorID:        "op-1",
			OperatorSessionID: "sess-1",
			Model:             "SmolLM2-135M-Instruct-Q4_K_M",
			Messages:          []ChatProxyMessage{{Role: "user", Content: "Write a long poem."}},
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/inference/chat", bytes.NewReader(body)).WithContext(t.Context())
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(HeaderBridgeSecret, "bridge-secret-123")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var parsed ProxyErrorResponse
		_ = json.NewDecoder(rec.Body).Decode(&parsed)
		chatDone <- struct {
			status int
			errOut ProxyErrorResponse
		}{status: rec.Code, errOut: parsed}
	}()

	<-started

	// Revoke without surrounding whitespace must still cancel the in-flight chat.
	revokeBody, err := json.Marshal(RevokeRentalRequest{
		RentalID: "rental-kill-me",
		Reason:   "buyer_stopped",
	})
	require.NoError(t, err)

	// Non-JSON Content-Type on revoke -> 415.
	badRevokeReq := httptest.NewRequest(http.MethodPost, "/v1/rentals/revoke", bytes.NewReader(revokeBody)).WithContext(t.Context())
	badRevokeReq.Header.Set(HeaderBridgeSecret, "bridge-secret-123")
	badRevokeRec := httptest.NewRecorder()
	h.ServeHTTP(badRevokeRec, badRevokeReq)
	assert.Equal(t, http.StatusUnsupportedMediaType, badRevokeRec.Code)

	revokeReq := httptest.NewRequest(http.MethodPost, "/v1/rentals/revoke", bytes.NewReader(revokeBody)).WithContext(t.Context())
	revokeReq.Header.Set("Content-Type", "application/json")
	revokeReq.Header.Set(HeaderBridgeSecret, "bridge-secret-123")
	revokeRec := httptest.NewRecorder()
	h.ServeHTTP(revokeRec, revokeReq)
	assert.Equal(t, http.StatusOK, revokeRec.Code)

	var revOut RevokeRentalResponse
	require.NoError(t, json.NewDecoder(revokeRec.Body).Decode(&revOut))
	assert.True(t, revOut.Revoked)
	assert.Equal(t, 1, revOut.CanceledInFlight)

	res := <-chatDone
	assert.Equal(t, http.StatusServiceUnavailable, res.status)
	assert.Equal(t, "CANCELED", res.errOut.Code)
}

func TestInferenceProxy_ErrorClassificationAndValidation(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		dispatch   error
		wantStatus int
		wantCode   string
	}{
		{
			name:       "model not found",
			dispatch:   &DispatchHTTPError{Status: http.StatusNotFound, Code: operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_MODEL_NOT_FOUND},
			wantStatus: http.StatusNotFound,
			wantCode:   "MODEL_NOT_FOUND",
		},
		{
			name:       "context overflow",
			dispatch:   &DispatchHTTPError{Status: http.StatusUnprocessableEntity, Code: operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_CONTEXT_OVERFLOW},
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   "CONTEXT_OVERFLOW",
		},
		{
			name:       "governance rejected",
			dispatch:   &DispatchHTTPError{Status: http.StatusForbidden, Code: operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_GOVERNANCE_REJECTED},
			wantStatus: http.StatusForbidden,
			wantCode:   "GOVERNANCE_REJECTED",
		},
		{
			name:       "operator offline",
			dispatch:   &DispatchHTTPError{Status: http.StatusServiceUnavailable, Code: operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_NO_DELIVERY},
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   "OPERATOR_OFFLINE",
		},
		{
			name:       "backend timeout",
			dispatch:   &DispatchHTTPError{Status: http.StatusGatewayTimeout, Code: operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_BACKEND_TIMEOUT},
			wantStatus: http.StatusGatewayTimeout,
			wantCode:   "TIMEOUT",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			status, code, _, _ := classifyProxyDispatchError(t.Context(), tc.dispatch)
			assert.Equal(t, tc.wantStatus, status)
			assert.Equal(t, tc.wantCode, code)
		})
	}
}

func TestInferenceProxy_CreateLinkKey(t *testing.T) {
	t.Parallel()

	var (
		captured models.DeviceLinkKeyCreateRequest
		mintErr  error
	)
	minter := &fakeLinkKeyMinter{
		fn: func(_ context.Context, req models.DeviceLinkKeyCreateRequest) (*models.DeviceLinkKeyCreateResponse, error) {
			if mintErr != nil {
				return nil, mintErr
			}
			captured = req
			exp := time.Date(2026, 12, 31, 17, 0, 0, 0, time.UTC)
			return &models.DeviceLinkKeyCreateResponse{
				Key:               "ztd_dlk_mock123",
				KeyID:             "abcdef0123456789",
				ExpiresAt:         exp,
				TTLSeconds:        req.TTLSeconds,
				RootCAFingerprint: "deadbeef",
				Keys: []models.DeviceLinkKeyIssued{
					{KeyID: "abcdef0123456789", LinkKey: "ztd_dlk_mock123", ExpiresAt: exp},
				},
			}, nil
		},
	}

	proxy, err := NewInferenceProxy(&fakeInferenceDispatcher{}, InferenceProxyConfig{
		Secret:          "bridge-secret-123",
		GatewayEndpoint: "https://enroll.opendevops.ai:8443",
		AppEnrolled:     true,
		LinkKeyMinter:   minter,
		Logger:          slog.New(slog.DiscardHandler),
	})
	require.NoError(t, err)
	h := proxy.Handler()

	postLinkKey := func(body, contentType string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/link-keys", strings.NewReader(body)).WithContext(t.Context())
		req.Header.Set(HeaderBridgeSecret, "bridge-secret-123")
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Missing Content-Type -> 415.
	assert.Equal(t, http.StatusUnsupportedMediaType, postLinkKey(`{"external_binding_id":"listing-99"}`, "").Code)

	// Disallowed capability ("data") -> 400.
	assert.Equal(t, http.StatusBadRequest, postLinkKey(`{"capabilities":["data"]}`, "application/json").Code)

	// Unsafe models_dir (shell metacharacters, leading -, path traversal ..) -> 400.
	for _, badDir := range []string{"~/models; rm -rf /", "-evil", "--flag", "~/../etc"} {
		body, err := json.Marshal(LinkKeyProxyRequest{ModelsDir: badDir})
		require.NoError(t, err)
		assert.Equal(t, http.StatusBadRequest, postLinkKey(string(body), "application/json").Code, "models_dir=%q must be rejected", badDir)
	}

	// Valid request -> 201 with standard --link-key ztd operator start command.
	okRec := postLinkKey(`{"external_binding_id":"listing-99"}`, "application/json")
	require.Equal(t, http.StatusCreated, okRec.Code)
	assert.Equal(t, "nosniff", okRec.Header().Get("X-Content-Type-Options"))

	var out LinkKeyProxyResponse
	require.NoError(t, json.NewDecoder(okRec.Body).Decode(&out))
	assert.Equal(t, "listing-99", captured.ExternalBindingID)
	assert.Equal(t, models.PlatformComponentOperator, captured.AllowedComponentKind)
	assert.Equal(t, constants.OperatorCapabilities{constants.OperatorCapabilityInference}, captured.AllowedCapabilities)
	assert.Equal(t, DefaultLinkKeyTTLSeconds, captured.TTLSeconds)
	assert.Equal(t, 1, captured.Count)
	assert.Equal(t, "ztd_dlk_mock123", out.LinkKey)
	assert.Equal(t, "enroll.opendevops.ai", out.Endpoint)
	assert.Equal(t, "ztd operator start -e enroll.opendevops.ai --capabilities inference --link-key ztd_dlk_mock123 --inference-engine --inference-llamacpp-model-root ~/models", out.Command)

	// Ollama engine omits --inference-engine flags.
	ollamaRec := postLinkKey(`{"external_binding_id":"listing-100","engine":"ollama"}`, "application/json")
	require.Equal(t, http.StatusCreated, ollamaRec.Code)
	var ollamaOut LinkKeyProxyResponse
	require.NoError(t, json.NewDecoder(ollamaRec.Body).Decode(&ollamaOut))
	assert.Equal(t, "ztd operator start -e enroll.opendevops.ai --capabilities inference --link-key ztd_dlk_mock123", ollamaOut.Command)

	// Mint failure returns sanitized error message (never leaking raw internal error text).
	mintErr = errors.New("internal mTLS dial tcp 10.0.0.5:8443: secret internal details")
	failRec := postLinkKey(`{"external_binding_id":"listing-101"}`, "application/json")
	require.Equal(t, http.StatusBadGateway, failRec.Code)
	var errOut ProxyErrorResponse
	require.NoError(t, json.NewDecoder(failRec.Body).Decode(&errOut))
	assert.Equal(t, "LINK_KEY_MINT_FAILED", errOut.Code)
	assert.Equal(t, "Gateway failed to mint device link key", errOut.Error)
	assert.NotContains(t, errOut.Error, "10.0.0.5")
}

func TestAppInferenceDispatcher_RejectsOversizedResponse(t *testing.T) {
	t.Parallel()

	oversized := bytes.Repeat([]byte("x"), maxInferenceResponseBytes+1)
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

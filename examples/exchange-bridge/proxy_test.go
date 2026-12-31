// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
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
	srv := httptest.NewServer(proxy.Handler())
	defer srv.Close()

	// Missing secret -> 401.
	resp, err := srv.Client().Get(srv.URL + "/health")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	// Valid secret -> 200.
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+"/health", nil)
	require.NoError(t, err)
	req.Header.Set(HeaderBridgeSecret, "bridge-secret-123")
	okResp, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer okResp.Body.Close()
	assert.Equal(t, http.StatusOK, okResp.StatusCode)

	var health ProxyHealthResponse
	require.NoError(t, json.NewDecoder(okResp.Body).Decode(&health))
	assert.True(t, health.OK)
	assert.True(t, health.AppEnrolled)
	assert.True(t, health.LinkKeysEnabled)
	assert.Equal(t, "https://enroll.opendevops.ai:8443", health.GatewayEndpoint)
}

func TestInferenceProxy_ChatForwardingAndReceipt(t *testing.T) {
	t.Parallel()

	var (
		mu       sync.Mutex
		captured *operatorv1.InferenceDispatchRequest
	)

	dispatcher := &fakeInferenceDispatcher{
		fn: func(_ context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
			mu.Lock()
			captured = req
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
				Receipt: &operatorv1.EventReceipt{
					TransactionId: "tx-abc-123",
					Signature:     "mldsa65-sig-hex",
				},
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
			if calls == 1 {
				return t0
			}
			return t0.Add(420 * time.Millisecond)
		},
	})
	require.NoError(t, err)
	srv := httptest.NewServer(proxy.Handler())
	defer srv.Close()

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

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/inference/chat", bytes.NewReader(payload))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderBridgeSecret, "bridge-secret-123")

	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var out ChatProxyResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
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
	defer mu.Unlock()
	require.NotNil(t, captured)
	assert.Equal(t, operatorv1.ModelRole_MODEL_ROLE_PRIMARY, captured.GetRole())
	assert.Equal(t, constants.InferenceRequestSchemaVersion, captured.GetRequestSchemaVersion())
	assert.Equal(t, "sess-123", captured.GetTargetOperatorSessionId())
	assert.Equal(t, "attempt-1", captured.GetProviderAttemptId())
	assert.Equal(t, "SmolLM2-135M-Instruct-Q4_K_M", captured.GetModel())
	require.Len(t, captured.GetMessages(), 2)
	assert.Equal(t, operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_SYSTEM, captured.GetMessages()[0].GetRole())
	assert.Equal(t, operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER, captured.GetMessages()[1].GetRole())
}

func TestInferenceProxy_RevokeCancelsInFlightChat(t *testing.T) {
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
	srv := httptest.NewServer(proxy.Handler())
	defer srv.Close()

	chatDone := make(chan struct {
		status int
		errOut ProxyErrorResponse
	}, 1)

	go func() {
		body, _ := json.Marshal(ChatProxyRequest{
			RentalID:          "rental-kill-me",
			ProviderAttemptID: "attempt-kill-1",
			OperatorID:        "op-1",
			OperatorSessionID: "sess-1",
			Model:             "SmolLM2-135M-Instruct-Q4_K_M",
			Messages:          []ChatProxyMessage{{Role: "user", Content: "Write a long poem."}},
		})
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/inference/chat", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(HeaderBridgeSecret, "bridge-secret-123")
		resp, doErr := srv.Client().Do(req)
		if doErr != nil {
			chatDone <- struct {
				status int
				errOut ProxyErrorResponse
			}{status: 0}
			return
		}
		defer resp.Body.Close()
		var parsed ProxyErrorResponse
		_ = json.NewDecoder(resp.Body).Decode(&parsed)
		chatDone <- struct {
			status int
			errOut ProxyErrorResponse
		}{status: resp.StatusCode, errOut: parsed}
	}()

	<-started

	revokeBody, err := json.Marshal(RevokeRentalRequest{
		RentalID: "rental-kill-me",
		Reason:   "buyer_stopped",
	})
	require.NoError(t, err)
	revokeReq, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/rentals/revoke", bytes.NewReader(revokeBody))
	require.NoError(t, err)
	revokeReq.Header.Set("Content-Type", "application/json")
	revokeReq.Header.Set(HeaderBridgeSecret, "bridge-secret-123")

	revokeResp, err := srv.Client().Do(revokeReq)
	require.NoError(t, err)
	defer revokeResp.Body.Close()
	assert.Equal(t, http.StatusOK, revokeResp.StatusCode)

	var revOut RevokeRentalResponse
	require.NoError(t, json.NewDecoder(revokeResp.Body).Decode(&revOut))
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
			status, code, _, _ := classifyProxyDispatchError(context.Background(), tc.dispatch)
			assert.Equal(t, tc.wantStatus, status)
			assert.Equal(t, tc.wantCode, code)
		})
	}
}

func TestInferenceProxy_CreateLinkKey(t *testing.T) {
	t.Parallel()

	var captured models.DeviceLinkKeyCreateRequest
	minter := &fakeLinkKeyMinter{
		fn: func(_ context.Context, req models.DeviceLinkKeyCreateRequest) (*models.DeviceLinkKeyCreateResponse, error) {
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
	srv := httptest.NewServer(proxy.Handler())
	defer srv.Close()

	// Disallowed capability ("data") -> 400.
	badCapReq, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/link-keys", bytes.NewReader([]byte(`{"capabilities":["data"]}`)))
	require.NoError(t, err)
	badCapReq.Header.Set(HeaderBridgeSecret, "bridge-secret-123")
	badCapResp, err := srv.Client().Do(badCapReq)
	require.NoError(t, err)
	badCapResp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, badCapResp.StatusCode)

	// Unsafe models_dir with shell metacharacters -> 400.
	badDirReq, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/link-keys", bytes.NewReader([]byte(`{"models_dir":"~/models; rm -rf /"}`)))
	require.NoError(t, err)
	badDirReq.Header.Set(HeaderBridgeSecret, "bridge-secret-123")
	badDirResp, err := srv.Client().Do(badDirReq)
	require.NoError(t, err)
	badDirResp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, badDirResp.StatusCode)

	// Valid request -> 201 with standard --link-key ztd operator start command.
	okReq, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/link-keys", bytes.NewReader([]byte(`{"external_binding_id":"listing-99"}`)))
	require.NoError(t, err)
	okReq.Header.Set(HeaderBridgeSecret, "bridge-secret-123")
	okResp, err := srv.Client().Do(okReq)
	require.NoError(t, err)
	defer okResp.Body.Close()
	require.Equal(t, http.StatusCreated, okResp.StatusCode)

	var out LinkKeyProxyResponse
	require.NoError(t, json.NewDecoder(okResp.Body).Decode(&out))
	assert.Equal(t, "listing-99", captured.ExternalBindingID)
	assert.Equal(t, models.PlatformComponentOperator, captured.AllowedComponentKind)
	assert.Equal(t, constants.OperatorCapabilities{constants.OperatorCapabilityInference}, captured.AllowedCapabilities)
	assert.Equal(t, DefaultLinkKeyTTLSeconds, captured.TTLSeconds)
	assert.Equal(t, 1, captured.Count)
	assert.Equal(t, "ztd_dlk_mock123", out.LinkKey)
	assert.Equal(t, "enroll.opendevops.ai", out.Endpoint)
	assert.Equal(t, "ztd operator start -e enroll.opendevops.ai --capabilities inference --link-key ztd_dlk_mock123 --inference-engine --inference-llamacpp-model-root ~/models", out.Command)

	// Ollama engine omits --inference-engine flags.
	ollamaReq, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/link-keys", bytes.NewReader([]byte(`{"external_binding_id":"listing-100","engine":"ollama"}`)))
	require.NoError(t, err)
	ollamaReq.Header.Set(HeaderBridgeSecret, "bridge-secret-123")
	ollamaResp, err := srv.Client().Do(ollamaReq)
	require.NoError(t, err)
	defer ollamaResp.Body.Close()
	require.Equal(t, http.StatusCreated, ollamaResp.StatusCode)
	var ollamaOut LinkKeyProxyResponse
	require.NoError(t, json.NewDecoder(ollamaResp.Body).Decode(&ollamaOut))
	assert.Equal(t, "ztd operator start -e enroll.opendevops.ai --capabilities inference --link-key ztd_dlk_mock123", ollamaOut.Command)
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestInferenceProxy_LiveServerChatAndRevoke(t *testing.T) {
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
	t.Cleanup(srv.Close)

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
			RentalID:          "  rental-live-1  ",
			ProviderAttemptID: "attempt-live-1",
			OperatorID:        "op-1",
			OperatorSessionID: "sess-1",
			Model:             "SmolLM2-135M-Instruct-Q4_K_M",
			Messages:          []ChatProxyMessage{{Role: "user", Content: "Stream check"}},
		})
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/inference/chat", bytes.NewReader(body))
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
		defer func() { _ = resp.Body.Close() }()
		var parsed ProxyErrorResponse
		_ = json.NewDecoder(resp.Body).Decode(&parsed)
		chatDone <- struct {
			status int
			errOut ProxyErrorResponse
		}{status: resp.StatusCode, errOut: parsed}
	}()

	<-started

	revokeBody, err := json.Marshal(RevokeRentalRequest{
		RentalID: "rental-live-1",
		Reason:   "buyer_stopped",
	})
	require.NoError(t, err)
	revokeReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/rentals/revoke", bytes.NewReader(revokeBody))
	require.NoError(t, err)
	revokeReq.Header.Set("Content-Type", "application/json")
	revokeReq.Header.Set(HeaderBridgeSecret, "bridge-secret-123")

	revokeResp, err := srv.Client().Do(revokeReq)
	require.NoError(t, err)
	t.Cleanup(func() { _ = revokeResp.Body.Close() })
	assert.Equal(t, http.StatusOK, revokeResp.StatusCode)
	assert.Equal(t, "nosniff", revokeResp.Header.Get("X-Content-Type-Options"))

	var revOut RevokeRentalResponse
	require.NoError(t, json.NewDecoder(revokeResp.Body).Decode(&revOut))
	assert.True(t, revOut.Revoked)
	assert.Equal(t, 1, revOut.CanceledInFlight)

	res := <-chatDone
	assert.Equal(t, http.StatusServiceUnavailable, res.status)
	assert.Equal(t, "CANCELED", res.errOut.Code)
}

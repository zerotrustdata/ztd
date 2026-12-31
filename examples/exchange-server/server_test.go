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
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

type fakeGatewayControl struct {
	mu           sync.Mutex
	pending      []models.PlatformEnrollmentPendingRequest
	operators    []*operatorv1.OperatorDocument
	capturedMint []models.DeviceLinkKeyCreateRequest
}

func (f *fakeGatewayControl) ListPending(_ context.Context) ([]models.PlatformEnrollmentPendingRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]models.PlatformEnrollmentPendingRequest, len(f.pending))
	copy(out, f.pending)
	return out, nil
}

func (f *fakeGatewayControl) ListOperators(_ context.Context) ([]*operatorv1.OperatorDocument, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*operatorv1.OperatorDocument, len(f.operators))
	copy(out, f.operators)
	return out, nil
}

func (f *fakeGatewayControl) MintDeviceLinkKey(_ context.Context, req models.DeviceLinkKeyCreateRequest) (*models.DeviceLinkKeyCreateResponse, error) {
	f.mu.Lock()
	f.capturedMint = append(f.capturedMint, req)
	f.mu.Unlock()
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
}

func (f *fakeDispatcher) Dispatch(_ context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
	f.mu.Lock()
	f.captured = req
	f.mu.Unlock()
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
			Signature:     "mldsa65-sig",
		},
	}, nil
}

func TestExchangeServer_EndToEndLifecycleAndPlayground(t *testing.T) {
	t.Parallel()

	store, err := OpenStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	now := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)
	ctrl := &fakeGatewayControl{}
	disp := &fakeDispatcher{}
	live := NewLiveState(ctrl, store, time.Minute, slog.New(slog.DiscardHandler))
	live.now = func() time.Time { return now }

	srv := NewExchangeServer(store, ctrl, disp, live, ServerConfig{
		PublicEndpoint: "enroll.opendevops.ai",
		AppEnrolled:    true,
		Logger:         slog.New(slog.DiscardHandler),
		Now:            func() time.Time { return now },
		LinkKeyRate:    RateLimitConfig{Requests: 10, Window: time.Minute},
		ChatRate:       RateLimitConfig{Requests: 10, Window: time.Minute},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Disallowed capability ("data") fails closed with 400.
	badResp, err := ts.Client().Post(ts.URL+"/api/exchange/listings", "application/json", bytes.NewReader([]byte(`{"name":"Bad","model":"m1","capabilities":["data"]}`)))
	require.NoError(t, err)
	badResp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, badResp.StatusCode)

	// 2. Create a valid listing -> returns 201 with scoped --link-key command and waiting state.
	createResp, err := ts.Client().Post(ts.URL+"/api/exchange/listings", "application/json", bytes.NewReader([]byte(`{"name":"Demo SmolLM2","model":"SmolLM2-135M-Instruct-Q4_K_M","engine":"ztd-engine","models_dir":"~/models"}`)))
	require.NoError(t, err)
	defer createResp.Body.Close()
	require.Equal(t, http.StatusCreated, createResp.StatusCode)

	var created LinkKeyCommandResponse
	require.NoError(t, json.NewDecoder(createResp.Body).Decode(&created))
	assert.NotEmpty(t, created.Listing.ID)
	assert.Equal(t, "waiting", created.Listing.State)
	assert.Equal(t, "ztd_dlk_test_key_123", created.LinkKey)
	assert.Equal(t, "ztd operator start -e enroll.opendevops.ai --capabilities inference --link-key ztd_dlk_test_key_123 --inference-engine --inference-llamacpp-model-root ~/models", created.Command)

	ctrl.mu.Lock()
	require.Len(t, ctrl.capturedMint, 1)
	assert.Equal(t, created.Listing.ID, ctrl.capturedMint[0].ExternalBindingID)
	assert.Equal(t, models.PlatformComponentOperator, ctrl.capturedMint[0].AllowedComponentKind)
	assert.Equal(t, constants.OperatorCapabilities{constants.OperatorCapabilityInference}, ctrl.capturedMint[0].AllowedCapabilities)
	ctrl.mu.Unlock()

	// 3. Operator connects with link-key -> Gateway reports pending enrollment with external_binding_id.
	ctrl.mu.Lock()
	ctrl.pending = []models.PlatformEnrollmentPendingRequest{
		{
			RequestID:         "req-pending-1",
			ComponentKind:     models.PlatformComponentOperator,
			Hostname:          "gpu-node-01",
			ExternalBindingID: created.Listing.ID,
			Capabilities:      constants.OperatorCapabilities{constants.OperatorCapabilityInference},
			ExpiresAt:         now.Add(5 * time.Minute),
		},
	}
	ctrl.mu.Unlock()
	require.NoError(t, live.SyncOnce(context.Background()))

	getPending, err := ts.Client().Get(ts.URL + "/api/exchange/listings/" + created.Listing.ID)
	require.NoError(t, err)
	defer getPending.Body.Close()
	var pendingView ListingView
	require.NoError(t, json.NewDecoder(getPending.Body).Decode(&pendingView))
	assert.Equal(t, "pending_approval", pendingView.State)
	require.NotNil(t, pendingView.Pending)
	assert.Equal(t, "req-pending-1", pendingView.Pending.RequestID)
	assert.Equal(t, "ztd auth enroll approve req-pending-1 --yes", pendingView.Pending.ApproveCommand)

	// 4. Owner approves -> Operator becomes active on Gateway -> listing flips online & binds operator_id in SQLite.
	ctrl.mu.Lock()
	ctrl.pending = nil
	ctrl.operators = []*operatorv1.OperatorDocument{
		{
			Id:                   "op-live-1",
			OperatorSessionId:    "sess-live-1",
			OperatorType:         string(constants.OperatorTypeRemote),
			Status:               string(constants.OperatorStatusActive),
			CurrentHostname:      "gpu-node-01",
			ExternalBindingId:    created.Listing.ID,
			OperatorCapabilities: []string{"inference"},
			LastHeartbeatAt:      timestamppb.New(now),
			RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
				Capabilities:    []string{"inference"},
				InferenceEngine: true,
			},
			LatestHeartbeatSnapshot: &operatorv1.HeartbeatResult{
				SystemIdentity:     &operatorv1.SystemIdentity{Os: "linux", Architecture: "amd64", CpuCount: 4, MemoryMb: 8192},
				PerformanceMetrics: &operatorv1.PerformanceMetrics{CpuPercent: 8.5, MemoryTotalMb: 8192, MemoryUsedMb: 1024},
			},
		},
	}
	ctrl.mu.Unlock()
	require.NoError(t, live.SyncOnce(context.Background()))

	getOnline, err := ts.Client().Get(ts.URL + "/api/exchange/listings/" + created.Listing.ID)
	require.NoError(t, err)
	defer getOnline.Body.Close()
	var onlineView ListingView
	require.NoError(t, json.NewDecoder(getOnline.Body).Decode(&onlineView))
	assert.Equal(t, "online", onlineView.State)
	require.NotNil(t, onlineView.Operator)
	assert.Equal(t, "op-live-1", onlineView.Operator.OperatorID)
	assert.Equal(t, "sess-live-1", onlineView.Operator.OperatorSessionID)
	assert.Equal(t, 4, onlineView.Operator.Hardware.CPUCount)

	// 5. Execute governed playground chat -> returns response + verified L5 receipt.
	chatPayload, err := json.Marshal(ChatRequest{
		ListingID: created.Listing.ID,
		Messages:  []ChatMessage{{Role: "user", Content: "Hi!"}},
	})
	require.NoError(t, err)
	chatResp, err := ts.Client().Post(ts.URL+"/api/exchange/chat", "application/json", bytes.NewReader(chatPayload))
	require.NoError(t, err)
	defer chatResp.Body.Close()
	require.Equal(t, http.StatusOK, chatResp.StatusCode)

	var chatOut ChatResponse
	require.NoError(t, json.NewDecoder(chatResp.Body).Decode(&chatOut))
	assert.Equal(t, "Hello from opendevops.ai Exchange!", chatOut.Content)
	assert.Equal(t, "tx-ex-999", chatOut.Receipt.TransactionID)
	assert.True(t, chatOut.Receipt.Verified)
	assert.Equal(t, "op-live-1", chatOut.Receipt.OperatorID)

	disp.mu.Lock()
	require.NotNil(t, disp.captured)
	assert.Equal(t, "sess-live-1", disp.captured.GetTargetOperatorSessionId())
	assert.Equal(t, constants.InferenceRequestSchemaVersion, disp.captured.GetRequestSchemaVersion())
	disp.mu.Unlock()
}

func TestExchangeServer_RateLimitAndPasscode(t *testing.T) {
	t.Parallel()

	store, err := OpenStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	ctrl := &fakeGatewayControl{}
	live := NewLiveState(ctrl, store, time.Minute, slog.New(slog.DiscardHandler))
	srv := NewExchangeServer(store, ctrl, &fakeDispatcher{}, live, ServerConfig{
		PublicEndpoint:   "enroll.opendevops.ai",
		ProviderPasscode: "secret-pass",
		AppEnrolled:      true,
		Logger:           slog.New(slog.DiscardHandler),
		LinkKeyRate:      RateLimitConfig{Requests: 2, Window: time.Minute},
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Missing passcode -> 401.
	r1, err := ts.Client().Post(ts.URL+"/api/exchange/listings", "application/json", bytes.NewReader([]byte(`{"name":"A","model":"m1"}`)))
	require.NoError(t, err)
	r1.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, r1.StatusCode)

	// Valid passcode -> 201 (2nd hit in window).
	r2, err := ts.Client().Post(ts.URL+"/api/exchange/listings", "application/json", bytes.NewReader([]byte(`{"name":"A","model":"m1","passcode":"secret-pass"}`)))
	require.NoError(t, err)
	r2.Body.Close()
	assert.Equal(t, http.StatusCreated, r2.StatusCode)

	// 3rd hit within window -> 429 rate limited.
	r3, err := ts.Client().Post(ts.URL+"/api/exchange/listings", "application/json", bytes.NewReader([]byte(`{"name":"B","model":"m1","passcode":"secret-pass"}`)))
	require.NoError(t, err)
	r3.Body.Close()
	assert.Equal(t, http.StatusTooManyRequests, r3.StatusCode)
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

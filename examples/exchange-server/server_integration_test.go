// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := OpenStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestExchangeServer_EndToEndLifecycleAndPlayground(t *testing.T) {
	store := openTestStore(t)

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
	t.Cleanup(ts.Close)

	// 1. Disallowed capability ("data") fails closed with 400.
	badResp, err := ts.Client().Post(ts.URL+"/api/exchange/listings", "application/json", bytes.NewReader([]byte(`{"name":"Bad","model":"m1","capabilities":["data"]}`)))
	require.NoError(t, err)
	_ = badResp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, badResp.StatusCode)
	assert.Equal(t, "nosniff", badResp.Header.Get("X-Content-Type-Options"))

	// 2. Create a valid listing -> returns 201 with scoped --link-key command, one-time owner_token, and waiting state.
	createResp, err := ts.Client().Post(ts.URL+"/api/exchange/listings", "application/json", bytes.NewReader([]byte(`{"name":"Demo SmolLM2","model":"SmolLM2-135M-Instruct-Q4_K_M","engine":"ztd-engine","models_dir":"~/models"}`)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = createResp.Body.Close() })
	require.Equal(t, http.StatusCreated, createResp.StatusCode)

	var created LinkKeyCommandResponse
	require.NoError(t, json.NewDecoder(createResp.Body).Decode(&created))
	assert.NotEmpty(t, created.Listing.ID)
	assert.Len(t, created.OwnerToken, 64, "owner_token must be 32-byte hex returned once at creation")
	assert.Equal(t, "waiting", created.Listing.State)
	assert.Equal(t, "ztd_dlk_test_key_123", created.LinkKey)
	assert.Equal(t, "ztd operator start -e enroll.opendevops.ai --capabilities inference --link-key ztd_dlk_test_key_123 --inference-engine --inference-llamacpp-model-root ~/models", created.Command)

	// Stored DB record stores only SHA-256 hash, never raw owner_token.
	storedRec, err := store.Get(t.Context(), created.Listing.ID)
	require.NoError(t, err)
	assert.Equal(t, sha256Hex(created.OwnerToken), storedRec.OwnerTokenHash)
	assert.NotEqual(t, created.OwnerToken, storedRec.OwnerTokenHash)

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
	require.NoError(t, live.SyncOnce(t.Context()))

	getPending, err := ts.Client().Get(ts.URL + "/api/exchange/listings/" + created.Listing.ID)
	require.NoError(t, err)
	t.Cleanup(func() { _ = getPending.Body.Close() })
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
	require.NoError(t, live.SyncOnce(t.Context()))

	getOnline, err := ts.Client().Get(ts.URL + "/api/exchange/listings/" + created.Listing.ID)
	require.NoError(t, err)
	t.Cleanup(func() { _ = getOnline.Body.Close() })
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
	t.Cleanup(func() { _ = chatResp.Body.Close() })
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

func TestExchangeServer_OwnerTokenSeededRejectionAndChunkedEmptyBody(t *testing.T) {
	store := openTestStore(t)
	now := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)

	// Seed a featured operator listing directly.
	require.NoError(t, store.UpsertSeededOperator(t.Context(), ListingRecord{
		ID:           "seeded-listing-1",
		Name:         "Featured Demo",
		Model:        "SmolLM2-135M",
		Capabilities: []string{"inference"},
		Engine:       "ztd-engine",
		ModelsDir:    "/workspace/models",
		OperatorID:   "op-seeded-1",
		CreatedAt:    now,
		UpdatedAt:    now,
	}))

	ctrl := &fakeGatewayControl{}
	live := NewLiveState(ctrl, store, time.Minute, slog.New(slog.DiscardHandler))
	srv := NewExchangeServer(store, ctrl, &fakeDispatcher{}, live, ServerConfig{
		PublicEndpoint: "enroll.opendevops.ai",
		AppEnrolled:    true,
		Logger:         slog.New(slog.DiscardHandler),
		Now:            func() time.Time { return now },
		LinkKeyRate:    RateLimitConfig{Requests: 20, Window: time.Minute},
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	// Create a normal listing and capture its one-time owner_token.
	createResp, err := ts.Client().Post(ts.URL+"/api/exchange/listings", "application/json", strings.NewReader(`{"name":"User Node","model":"SmolLM2-135M"}`))
	require.NoError(t, err)
	t.Cleanup(func() { _ = createResp.Body.Close() })
	require.Equal(t, http.StatusCreated, createResp.StatusCode)
	var created LinkKeyCommandResponse
	require.NoError(t, json.NewDecoder(createResp.Body).Decode(&created))
	require.NotEmpty(t, created.OwnerToken)

	// Regenerating without X-Exchange-Owner-Token -> 403 Forbidden.
	reqNoTok, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/api/exchange/listings/"+created.Listing.ID+"/link-key", nil)
	require.NoError(t, err)
	respNoTok, err := ts.Client().Do(reqNoTok)
	require.NoError(t, err)
	_ = respNoTok.Body.Close()
	assert.Equal(t, http.StatusForbidden, respNoTok.StatusCode)

	// Regenerating with wrong X-Exchange-Owner-Token -> 403 Forbidden.
	reqBadTok, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/api/exchange/listings/"+created.Listing.ID+"/link-key", nil)
	require.NoError(t, err)
	reqBadTok.Header.Set(HeaderOwnerToken, "0000000000000000000000000000000000000000000000000000000000000000")
	respBadTok, err := ts.Client().Do(reqBadTok)
	require.NoError(t, err)
	_ = respBadTok.Body.Close()
	assert.Equal(t, http.StatusForbidden, respBadTok.StatusCode)

	// Regenerating with valid X-Exchange-Owner-Token and chunked empty body (ContentLength == -1) -> 201 Created, no owner_token re-emitted.
	chunkedEmpty := io.NopCloser(strings.NewReader("   \n\t "))
	reqChunked, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/api/exchange/listings/"+created.Listing.ID+"/link-key", chunkedEmpty)
	require.NoError(t, err)
	reqChunked.ContentLength = -1
	reqChunked.Header.Set(HeaderOwnerToken, created.OwnerToken)
	respChunked, err := ts.Client().Do(reqChunked)
	require.NoError(t, err)
	t.Cleanup(func() { _ = respChunked.Body.Close() })
	require.Equal(t, http.StatusCreated, respChunked.StatusCode)
	var regen LinkKeyCommandResponse
	require.NoError(t, json.NewDecoder(respChunked.Body).Decode(&regen))
	assert.Equal(t, "ztd_dlk_test_key_123", regen.LinkKey)
	assert.Empty(t, regen.OwnerToken, "regenerate must not return owner_token")

	// Regenerating link key on seeded/featured listing -> 403 Forbidden even if a header is supplied.
	reqSeeded, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/api/exchange/listings/seeded-listing-1/link-key", nil)
	require.NoError(t, err)
	reqSeeded.Header.Set(HeaderOwnerToken, created.OwnerToken)
	respSeeded, err := ts.Client().Do(reqSeeded)
	require.NoError(t, err)
	_ = respSeeded.Body.Close()
	assert.Equal(t, http.StatusForbidden, respSeeded.StatusCode)
}

func TestExchangeServer_MintFailureDoesNotCreateOrphanedListing(t *testing.T) {
	store := openTestStore(t)
	ctrl := &fakeGatewayControl{mintErr: errors.New("gateway down")}
	live := NewLiveState(ctrl, store, time.Minute, slog.New(slog.DiscardHandler))
	srv := NewExchangeServer(store, ctrl, &fakeDispatcher{}, live, ServerConfig{
		PublicEndpoint: "enroll.opendevops.ai",
		AppEnrolled:    true,
		Logger:         slog.New(slog.DiscardHandler),
	})

	req := httptest.NewRequest(http.MethodPost, "/api/exchange/listings", strings.NewReader(`{"name":"Orphan Test","model":"m1"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadGateway, rec.Code)
	listings, err := store.List(t.Context())
	require.NoError(t, err)
	assert.Empty(t, listings, "failed link-key mint must not insert an orphaned SQLite row")
}

func TestExchangeServer_RateLimitPasscodeAndXFFSpoof(t *testing.T) {
	store := openTestStore(t)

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
	t.Cleanup(ts.Close)

	postWithXFF := func(body, xff string) int {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/api/exchange/listings", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		resp, err := ts.Client().Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	// Missing passcode -> 401 (1st hit for real IP 203.0.113.10).
	assert.Equal(t, http.StatusUnauthorized, postWithXFF(`{"name":"A","model":"m1"}`, "10.0.0.1, 203.0.113.10"))

	// Valid passcode with DIFFERENT spoofed leftmost IP but same rightmost real IP -> 201 (2nd hit for 203.0.113.10).
	assert.Equal(t, http.StatusCreated, postWithXFF(`{"name":"A","model":"m1","passcode":"secret-pass"}`, "10.0.0.2, 203.0.113.10"))

	// 3rd hit with YET ANOTHER spoofed leftmost IP must still hit 429 for 203.0.113.10!
	assert.Equal(t, http.StatusTooManyRequests, postWithXFF(`{"name":"B","model":"m1","passcode":"secret-pass"}`, "10.0.0.3, 203.0.113.10"))
}

func TestExchangeServer_HealthReturns503WhenStoreFails(t *testing.T) {
	store, err := OpenStore(":memory:")
	require.NoError(t, err)
	require.NoError(t, store.Close())

	ctrl := &fakeGatewayControl{}
	live := NewLiveState(ctrl, store, time.Minute, slog.New(slog.DiscardHandler))
	srv := NewExchangeServer(store, ctrl, &fakeDispatcher{}, live, ServerConfig{
		PublicEndpoint: "enroll.opendevops.ai",
		AppEnrolled:    true,
		Logger:         slog.New(slog.DiscardHandler),
	})

	req := httptest.NewRequest(http.MethodGet, "/api/exchange/health", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	var health HealthResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&health))
	assert.False(t, health.OK)
}

func TestLiveState_SyncOnce_BindsWinningOnlineOperatorOnly(t *testing.T) {
	store := openTestStore(t)
	now := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)

	require.NoError(t, store.Create(t.Context(), ListingRecord{
		ID:             "listing-winner",
		Name:           "Winner Node",
		Model:          "SmolLM2-135M",
		Capabilities:   []string{"inference"},
		Engine:         "ztd-engine",
		ModelsDir:      "~/models",
		OwnerTokenHash: sha256Hex("tok"),
		CreatedAt:      now,
		UpdatedAt:      now,
	}))

	// Online operator comes FIRST, followed by an offline historical operator with the same ExternalBindingId.
	ctrl := &fakeGatewayControl{
		operators: []*operatorv1.OperatorDocument{
			{
				Id:                   "op-online-winner",
				OperatorSessionId:    "sess-winner",
				OperatorType:         string(constants.OperatorTypeRemote),
				Status:               string(constants.OperatorStatusActive),
				CurrentHostname:      "gpu-winner",
				ExternalBindingId:    "listing-winner",
				OperatorCapabilities: []string{"inference"},
				LastHeartbeatAt:      timestamppb.New(now),
			},
			{
				Id:                   "op-old-stopped",
				OperatorSessionId:    "sess-old",
				OperatorType:         string(constants.OperatorTypeRemote),
				Status:               string(constants.OperatorStatusStopped),
				CurrentHostname:      "gpu-old",
				ExternalBindingId:    "listing-winner",
				OperatorCapabilities: []string{"inference"},
				LastHeartbeatAt:      timestamppb.New(now.Add(-time.Hour)),
			},
		},
	}

	live := NewLiveState(ctrl, store, time.Minute, slog.New(slog.DiscardHandler))
	live.now = func() time.Time { return now }
	require.NoError(t, live.SyncOnce(t.Context()))

	rec, err := store.Get(t.Context(), "listing-winner")
	require.NoError(t, err)
	assert.Equal(t, "op-online-winner", rec.OperatorID, "SQLite binding must persist the winning online operator, not a later historical stopped operator")
}

func TestStore_ListLimitScanTimestampErrorsAndSeededUpsert(t *testing.T) {
	store := openTestStore(t)
	now := time.Date(2026, 12, 31, 15, 0, 0, 0, time.UTC)

	// 1. UpsertSeededOperator is idempotent and marks Seeded=true.
	require.NoError(t, store.UpsertSeededOperator(t.Context(), ListingRecord{
		ID:           "seed-1",
		Name:         "Demo One",
		Model:        "m1",
		Capabilities: []string{"inference"},
		Engine:       "ztd-engine",
		ModelsDir:    "/workspace/models",
		OperatorID:   "op-seed",
		CreatedAt:    now,
		UpdatedAt:    now,
	}))
	require.NoError(t, store.UpsertSeededOperator(t.Context(), ListingRecord{
		ID:           "seed-2-ignored",
		Name:         "Demo One Updated",
		Model:        "m2",
		Capabilities: []string{"inference"},
		Engine:       "ztd-engine",
		ModelsDir:    "/workspace/models",
		OperatorID:   "op-seed",
		CreatedAt:    now.Add(time.Minute),
		UpdatedAt:    now.Add(time.Minute),
	}))
	got, err := store.Get(t.Context(), "seed-1")
	require.NoError(t, err)
	assert.True(t, got.Seeded)
	assert.Empty(t, got.OwnerTokenHash)
	assert.Equal(t, "Demo One Updated", got.Name)
	assert.Equal(t, "m2", got.Model)

	// 2. scanListingRow propagates corrupt timestamp parse errors instead of ignoring them.
	_, err = store.db.ExecContext(t.Context(), `
INSERT INTO listings (id, name, model, capabilities_json, engine, models_dir, operator_id, owner_token_hash, seeded, created_at, updated_at)
VALUES ('bad-ts', 'Bad TS', 'm1', '["inference"]', 'ztd-engine', '~/models', '', '', 0, 'not-a-timestamp', 'not-a-timestamp')`)
	require.NoError(t, err)
	_, err = store.Get(t.Context(), "bad-ts")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse created_at")

	// Clean up corrupt row before testing List limit.
	_, err = store.db.ExecContext(t.Context(), `DELETE FROM listings WHERE id = 'bad-ts'`)
	require.NoError(t, err)

	// 3. List enforces MaxListListings bound.
	tx, err := store.db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	stmt, err := tx.PrepareContext(t.Context(), `
INSERT INTO listings (id, name, model, capabilities_json, engine, models_dir, operator_id, owner_token_hash, seeded, created_at, updated_at)
VALUES (?, ?, 'm1', '["inference"]', 'ztd-engine', '~/models', '', '', 0, ?, ?)`)
	require.NoError(t, err)
	defer func() { _ = stmt.Close() }()
	tsStr := now.UTC().Format(time.RFC3339Nano)
	for i := 0; i < MaxListListings+10; i++ {
		_, err = stmt.ExecContext(t.Context(), fmt.Sprintf("bulk-%04d", i), "Bulk", tsStr, tsStr)
		require.NoError(t, err)
	}
	require.NoError(t, stmt.Close())
	require.NoError(t, tx.Commit())

	listed, err := store.List(t.Context())
	require.NoError(t, err)
	assert.Len(t, listed, MaxListListings)
}

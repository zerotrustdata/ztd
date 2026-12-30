// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"io"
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

func TestMapPendingEnrollment(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 30, 19, 56, 0, 0, time.UTC)

	t.Run("maps valid operator enrollment", func(t *testing.T) {
		t.Parallel()
		req := models.PlatformEnrollmentPendingRequest{
			RequestID:         "req_abc-123",
			ComponentKind:     models.PlatformComponentOperator,
			Hostname:          "demo-inference-01",
			SystemFingerprint: "fp-1234",
			Capabilities:      constants.OperatorCapabilities{constants.OperatorCapabilityInference, constants.OperatorCapabilityProvenance},
			ExpiresAt:         now.Add(5 * time.Minute),
		}

		ev, ok, reason := MapPendingEnrollment(req, now)
		require.True(t, ok, "unexpected skip reason: %s", reason)
		assert.Equal(t, EventEnrollmentPending, ev.Event)
		assert.Equal(t, "2026-12-30T19:56:00.000Z", ev.OccurredAt)
		assert.Equal(t, "demo-inference-01", ev.Hostname)
		assert.Equal(t, []string{"inference", "provenance"}, ev.Capabilities)
		assert.Equal(t, "req_abc-123", ev.RequestID)
		assert.Equal(t, "fp-1234", ev.SystemFingerprint)
		assert.Equal(t, "2026-12-30T20:01:00.000Z", ev.ExpiresAt)
	})

	t.Run("skips non-operator enrollment", func(t *testing.T) {
		t.Parallel()
		req := models.PlatformEnrollmentPendingRequest{
			RequestID:     "req_app_1",
			ComponentKind: models.PlatformComponentApplication,
			Hostname:      "app-host",
			Capabilities:  constants.OperatorCapabilities{constants.OperatorCapabilityInference},
			ExpiresAt:     now.Add(5 * time.Minute),
		}
		_, ok, reason := MapPendingEnrollment(req, now)
		assert.False(t, ok)
		assert.Equal(t, "non_operator_component", reason)
	})

	t.Run("skips expired enrollment", func(t *testing.T) {
		t.Parallel()
		req := models.PlatformEnrollmentPendingRequest{
			RequestID:     "req_exp_1",
			ComponentKind: models.PlatformComponentOperator,
			Hostname:      "demo-01",
			Capabilities:  constants.OperatorCapabilities{constants.OperatorCapabilityInference},
			ExpiresAt:     now.Add(-1 * time.Second),
		}
		_, ok, reason := MapPendingEnrollment(req, now)
		assert.False(t, ok)
		assert.Equal(t, "expired_request", reason)
	})

	t.Run("rejects invalid request_id characters", func(t *testing.T) {
		t.Parallel()
		req := models.PlatformEnrollmentPendingRequest{
			RequestID:     "req/bad id",
			ComponentKind: models.PlatformComponentOperator,
			Hostname:      "demo-01",
			Capabilities:  constants.OperatorCapabilities{constants.OperatorCapabilityInference},
			ExpiresAt:     now.Add(5 * time.Minute),
		}
		_, ok, reason := MapPendingEnrollment(req, now)
		assert.False(t, ok)
		assert.Equal(t, "invalid_request_id", reason)
	})
}

func TestMapOperatorStatus(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 30, 19, 57, 0, 0, time.UTC)

	t.Run("maps active operator with ztd-engine cpu tuning and heartbeat telemetry", func(t *testing.T) {
		t.Parallel()
		op := &operatorv1.OperatorDocument{
			Id:                   "operator_abc123",
			OperatorSessionId:    "session_abc123",
			OperatorType:         string(constants.OperatorTypeRemote),
			Status:               string(constants.OperatorStatusActive),
			CurrentHostname:      "demo-inference-01",
			OperatorCapabilities: []string{"inference", "observer"},
			LastHeartbeatAt:      timestamppb.New(now.Add(-5 * time.Second)),
			StaleAt:              timestamppb.New(now.Add(55 * time.Second)),
			RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
				Capabilities:    []string{"inference", "observer"},
				InferenceEngine: true,
				Platform:        "linux",
				InferenceLlamacppTuning: &operatorv1.LlamaCppTuning{
					GpuLayers: "0",
					Device:    "none",
				},
			},
			LatestHeartbeatSnapshot: &operatorv1.HeartbeatResult{
				SystemIdentity: &operatorv1.SystemIdentity{
					Hostname:     "demo-inference-01",
					Os:           "linux",
					Architecture: "amd64",
					CpuCount:     4,
					MemoryMb:     8192,
				},
				PerformanceMetrics: &operatorv1.PerformanceMetrics{
					CpuPercent:    12.5,
					MemoryTotalMb: 8192,
					MemoryUsedMb:  1024,
				},
			},
		}

		ev, ok, reason := MapOperatorStatus(op, now)
		require.True(t, ok, "unexpected skip reason: %s", reason)
		assert.Equal(t, EventOperatorStatus, ev.Event)
		assert.Equal(t, "online", ev.Status)
		assert.Equal(t, "demo-inference-01", ev.Hostname)
		assert.Equal(t, []string{"inference", "observer"}, ev.Capabilities)
		assert.Equal(t, "operator_abc123", ev.OperatorID)
		assert.Equal(t, "session_abc123", ev.OperatorSessionID)
		assert.Equal(t, "2026-12-30T19:56:55.000Z", ev.LastHeartbeatAt)
		assert.Equal(t, "2026-12-30T19:57:55.000Z", ev.StaleAt)
		require.NotNil(t, ev.RuntimeConfig)
		assert.Equal(t, "ztd-engine", ev.RuntimeConfig.Engine)
		assert.Equal(t, "cpu", ev.RuntimeConfig.Compute)
		assert.Empty(t, ev.RuntimeConfig.ModelNames)
		assert.NotNil(t, ev.RuntimeConfig.ModelNames) // encodes as [], not null
		assert.Equal(t, BridgeHardware{
			OS:           "linux",
			Arch:         "amd64",
			CPUCount:     4,
			MemoryMB:     8192,
			CPUPercent:   12.5,
			MemoryUsedMB: 1024,
		}, ev.Hardware)
	})

	t.Run("maps terminated to stopped and provides non-null stale_at and valid hardware when snapshot absent", func(t *testing.T) {
		t.Parallel()
		op := &operatorv1.OperatorDocument{
			Id:                   "operator_term",
			OperatorSessionId:    "session_term",
			OperatorType:         string(constants.OperatorTypeRemote),
			Status:               string(constants.OperatorStatusTerminated),
			CurrentHostname:      "gpu-host-02",
			OperatorCapabilities: []string{"inference"},
			// LastHeartbeatAt intentionally slightly ahead of now to verify clamping.
			LastHeartbeatAt: timestamppb.New(now.Add(45 * time.Second)),
			RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
				Capabilities:    []string{"inference"},
				InferenceEngine: true,
				Platform:        "linux",
				InferenceLlamacppTuning: &operatorv1.LlamaCppTuning{
					GpuLayers: "all",
				},
			},
		}

		ev, ok, reason := MapOperatorStatus(op, now)
		require.True(t, ok, "unexpected skip reason: %s", reason)
		assert.Equal(t, "stopped", ev.Status)
		assert.Equal(t, ev.OccurredAt, ev.LastHeartbeatAt, "future heartbeat must be clamped to occurred_at")
		assert.Equal(t, "2026-12-30T19:58:00.000Z", ev.StaleAt, "unset stale_at must fall back to last_heartbeat_at + 60s")
		assert.Equal(t, 1, ev.Hardware.CPUCount, "cpu_count must satisfy >= 1")
		assert.Equal(t, "linux", ev.Hardware.OS)
		assert.Equal(t, "gpu", ev.RuntimeConfig.Compute)
	})

	t.Run("omits inference engine on data-only operator", func(t *testing.T) {
		t.Parallel()
		op := &operatorv1.OperatorDocument{
			Id:                   "operator_data_only",
			OperatorSessionId:    "session_data_only",
			OperatorType:         string(constants.OperatorTypeRemote),
			Status:               string(constants.OperatorStatusActive),
			CurrentHostname:      "sandbox-01",
			OperatorCapabilities: []string{"data"},
			LastHeartbeatAt:      timestamppb.New(now.Add(-5 * time.Second)),
			RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
				Capabilities:            []string{"data"},
				InferenceOllamaEndpoint: "http://127.0.0.1:11434",
			},
		}
		ev, ok, reason := MapOperatorStatus(op, now)
		require.True(t, ok, "unexpected skip reason: %s", reason)
		assert.Empty(t, ev.RuntimeConfig.Engine)
	})

	t.Run("skips embedded operator and unclaimed slots", func(t *testing.T) {
		t.Parallel()
		embedded := &operatorv1.OperatorDocument{
			Id:           string(constants.DocIDEmbeddedOperator),
			OperatorType: string(constants.OperatorTypeEmbedded),
			Status:       string(constants.OperatorStatusActive),
		}
		_, ok, reason := MapOperatorStatus(embedded, now)
		assert.False(t, ok)
		assert.Equal(t, "embedded_operator", reason)

		slot := &operatorv1.OperatorDocument{
			Id:           "slot-1",
			OperatorType: string(constants.OperatorTypeRemote),
			IsSlot:       true,
			Claimed:      false,
			Status:       string(constants.OperatorStatusOffline),
		}
		_, ok, reason = MapOperatorStatus(slot, now)
		assert.False(t, ok)
		assert.Equal(t, "unclaimed_slot", reason)
	})
}

func TestMonotonicClock_StrictlyIncreasingPerHostname(t *testing.T) {
	t.Parallel()

	fixed := time.Date(2026, 12, 30, 19, 56, 0, 0, time.UTC)
	clock := NewMonotonicClock(func() time.Time { return fixed })

	t1 := clock.Next("Demo-Host")
	t2 := clock.Next("demo-host")
	t3 := clock.Next("other-host")

	assert.Equal(t, fixed, t1)
	assert.True(t, t2.After(t1), "same hostname must advance monotonically")
	assert.Equal(t, fixed, t3, "independent hostnames track independently")
}

type fakeGatewayReader struct {
	mu        sync.Mutex
	pending   []models.PlatformEnrollmentPendingRequest
	operators []*operatorv1.OperatorDocument
}

func (f *fakeGatewayReader) ListPending(_ context.Context) ([]models.PlatformEnrollmentPendingRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]models.PlatformEnrollmentPendingRequest, len(f.pending))
	copy(out, f.pending)
	return out, nil
}

func (f *fakeGatewayReader) ListOperators(_ context.Context) ([]*operatorv1.OperatorDocument, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*operatorv1.OperatorDocument, len(f.operators))
	copy(out, f.operators)
	return out, nil
}

func TestBridgeSyncOnce_OrderingHeadersDedupAndNotifications(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 30, 19, 56, 0, 0, time.UTC)

	var (
		receivedMu     sync.Mutex
		receivedEvents []map[string]any
		receivedSecret string
		notifications  []OwnerNotification
	)

	bridgeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedMu.Lock()
		receivedSecret = r.Header.Get(HeaderBridgeSecret)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		var decoded map[string]any
		assert.NoError(t, json.Unmarshal(body, &decoded))
		receivedEvents = append(receivedEvents, decoded)
		receivedMu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"matched":true,"capabilities_match":true}`))
	}))
	defer bridgeSrv.Close()

	notifySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var note OwnerNotification
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&note))
		receivedMu.Lock()
		notifications = append(notifications, note)
		receivedMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer notifySrv.Close()

	poster, err := NewBridgeClient(bridgeSrv.URL, "super-secret-value", true, false, bridgeSrv.Client(), nil)
	require.NoError(t, err)

	reader := &fakeGatewayReader{
		pending: []models.PlatformEnrollmentPendingRequest{
			{
				RequestID:         "req_demo_01",
				ComponentKind:     models.PlatformComponentOperator,
				Hostname:          "demo-inference-01",
				SystemFingerprint: "fp-demo",
				Capabilities:      constants.OperatorCapabilities{constants.OperatorCapabilityInference},
				ExpiresAt:         now.Add(5 * time.Minute),
			},
		},
		operators: []*operatorv1.OperatorDocument{
			{
				Id:                   "op_demo_01",
				OperatorSessionId:    "sess_demo_01",
				OperatorType:         string(constants.OperatorTypeRemote),
				Status:               string(constants.OperatorStatusActive),
				CurrentHostname:      "demo-inference-01",
				OperatorCapabilities: []string{"inference"},
				LastHeartbeatAt:      timestamppb.New(now.Add(-2 * time.Second)),
				StaleAt:              timestamppb.New(now.Add(58 * time.Second)),
				RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
					Capabilities:    []string{"inference"},
					InferenceEngine: true,
				},
				LatestHeartbeatSnapshot: &operatorv1.HeartbeatResult{
					SystemIdentity:     &operatorv1.SystemIdentity{Os: "linux", Architecture: "amd64", CpuCount: 8, MemoryMb: 16384},
					PerformanceMetrics: &operatorv1.PerformanceMetrics{CpuPercent: 5.5, MemoryTotalMb: 16384, MemoryUsedMb: 2048},
				},
			},
		},
	}

	bridge := NewBridge(reader, poster, BridgeConfig{
		NotifyWebhookURL: notifySrv.URL,
		NotifyHTTPClient: notifySrv.Client(),
		Logger:           slog.New(slog.DiscardHandler),
		Now:              func() time.Time { return now },
	})

	require.NoError(t, bridge.SyncOnce(context.Background()))
	// Second sync with unchanged state must deduplicate both events and notifications.
	require.NoError(t, bridge.SyncOnce(context.Background()))

	receivedMu.Lock()
	defer receivedMu.Unlock()

	assert.Equal(t, "super-secret-value", receivedSecret)
	require.Len(t, receivedEvents, 2, "unchanged second sync must be deduplicated")
	assert.Equal(t, EventEnrollmentPending, receivedEvents[0]["event"], "enrollment.pending must be posted before operator.status")
	assert.Equal(t, EventOperatorStatus, receivedEvents[1]["event"])

	// Verify occurred_at strictly increases across both events for the same hostname.
	tPending, err := time.Parse(time.RFC3339Nano, receivedEvents[0]["occurred_at"].(string))
	require.NoError(t, err)
	tStatus, err := time.Parse(time.RFC3339Nano, receivedEvents[1]["occurred_at"].(string))
	require.NoError(t, err)
	assert.True(t, tStatus.After(tPending), "operator.status occurred_at must be strictly after enrollment.pending")

	require.Len(t, notifications, 1)
	assert.Equal(t, "req_demo_01", notifications[0].RequestID)
	assert.Contains(t, notifications[0].ApproveCommand, "./ztd auth enroll approve req_demo_01 --yes")
}

func TestBridgeClient_ValidatesHTTPSAndAuthErrors(t *testing.T) {
	t.Parallel()

	_, err := NewBridgeClient("http://example.com/bridge", "secret", false, false, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "https")

	_, err = NewBridgeClient(DefaultBridgeURL, "", false, false, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "GATEWAY_BRIDGE_SECRET")

	unauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"Unauthorized"}`))
	}))
	defer unauthSrv.Close()

	client, err := NewBridgeClient(unauthSrv.URL, "wrong", true, false, unauthSrv.Client(), nil)
	require.NoError(t, err)

	resp, code, err := client.PostEvent(context.Background(), map[string]string{"event": "enrollment.pending"})
	require.Error(t, err)
	assert.Equal(t, http.StatusUnauthorized, code)
	assert.Equal(t, "Unauthorized", resp.Error)
	assert.Contains(t, err.Error(), "HTTP 401")
}

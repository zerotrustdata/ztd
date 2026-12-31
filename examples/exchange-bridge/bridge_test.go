// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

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
	mu           sync.Mutex
	pending      []models.PlatformEnrollmentPendingRequest
	pendingErr   error
	operators    []*operatorv1.OperatorDocument
	operatorsErr error
}

func (f *fakeGatewayReader) ListPending(_ context.Context) ([]models.PlatformEnrollmentPendingRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pendingErr != nil {
		return nil, f.pendingErr
	}
	out := make([]models.PlatformEnrollmentPendingRequest, len(f.pending))
	copy(out, f.pending)
	return out, nil
}

func (f *fakeGatewayReader) ListOperators(_ context.Context) ([]*operatorv1.OperatorDocument, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.operatorsErr != nil {
		return nil, f.operatorsErr
	}
	out := make([]*operatorv1.OperatorDocument, len(f.operators))
	copy(out, f.operators)
	return out, nil
}

func TestBridgeClient_ValidatesHTTPSAndAuthErrors(t *testing.T) {
	t.Parallel()

	_, err := NewBridgeClient("http://example.com/bridge", "secret", false, false, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "https")

	_, err = NewBridgeClient(DefaultBridgeURL, "", false, false, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "GATEWAY_BRIDGE_SECRET")

	httpClient := &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Body:       io.NopCloser(bytes.NewReader([]byte(`{"error":"Unauthorized"}`))),
				Header:     make(http.Header),
			}, nil
		}),
	}
	client, err := NewBridgeClient("http://127.0.0.1:9999/bridge", "wrong", true, false, httpClient, nil)
	require.NoError(t, err)

	resp, code, err := client.PostEvent(t.Context(), map[string]string{"event": "enrollment.pending"})
	require.Error(t, err)
	assert.Equal(t, http.StatusUnauthorized, code)
	assert.Equal(t, "Unauthorized", resp.Error)
	assert.Contains(t, err.Error(), "HTTP 401")
}

func TestPostNotification_EnforcesHTTPSAndLoopbackRule(t *testing.T) {
	t.Parallel()

	note := OwnerNotification{Text: "alert", Event: EventEnrollmentPending, RequestID: "req_1"}

	// Non-HTTPS remote webhook is rejected even when allowInsecureLocal=true.
	err := PostNotification(t.Context(), nil, "http://hooks.example.com/notify", true, note)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "https")

	// Loopback HTTP is rejected when allowInsecureLocal=false.
	err = PostNotification(t.Context(), nil, "http://127.0.0.1:8080/notify", false, note)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "https")

	// Loopback HTTP succeeds when allowInsecureLocal=true.
	var called atomic.Int32
	httpClient := &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			called.Add(1)
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Body:       io.NopCloser(bytes.NewReader(nil)),
				Header:     make(http.Header),
			}, nil
		}),
	}
	require.NoError(t, PostNotification(t.Context(), httpClient, "http://127.0.0.1:8080/notify", true, note))
	assert.Equal(t, int32(1), called.Load())
}

func TestBridgeSyncOnce_JoinsPendingAndOperatorErrors(t *testing.T) {
	t.Parallel()

	errPending := errors.New("pending failed")
	errOps := errors.New("ops failed")
	reader := &fakeGatewayReader{
		pendingErr:   errPending,
		operatorsErr: errOps,
	}
	bridge := NewBridge(reader, nil, BridgeConfig{Logger: slog.New(slog.DiscardHandler)})

	err := bridge.SyncOnce(t.Context())
	require.ErrorIs(t, err, errPending)
	require.ErrorIs(t, err, errOps)
}

func TestBridgeNotifyNewPending_RetriesAfterWebhookFailure(t *testing.T) {
	t.Parallel()

	var attempts atomic.Int32
	httpClient := &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			n := attempts.Add(1)
			status := http.StatusNoContent
			if n == 1 {
				status = http.StatusInternalServerError
			}
			return &http.Response{
				StatusCode: status,
				Body:       io.NopCloser(bytes.NewReader(nil)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	bridge := NewBridge(&fakeGatewayReader{}, nil, BridgeConfig{
		NotifyWebhookURL:   "https://hooks.example.com/notify",
		NotifyHTTPClient:   httpClient,
		AllowInsecureLocal: false,
		Logger:             slog.New(slog.DiscardHandler),
	})

	ev := PendingEnrollmentEvent{
		Event:        EventEnrollmentPending,
		Hostname:     "demo-01",
		RequestID:    "req_retry_1",
		Capabilities: []string{"inference"},
	}
	matched := true
	resp := BridgeResponse{Matched: true, CapabilitiesMatch: &matched}

	// First attempt fails (500) -> must NOT mark notifiedPending.
	bridge.notifyNewPending(t.Context(), ev, resp)
	assert.Equal(t, int32(1), attempts.Load())

	// Second attempt retries and succeeds (204) -> marks notifiedPending.
	bridge.notifyNewPending(t.Context(), ev, resp)
	assert.Equal(t, int32(2), attempts.Load())

	// Third attempt is deduplicated.
	bridge.notifyNewPending(t.Context(), ev, resp)
	assert.Equal(t, int32(2), attempts.Load())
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
}

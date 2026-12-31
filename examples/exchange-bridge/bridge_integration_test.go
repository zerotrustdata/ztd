// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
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

func TestBridgeSyncOnce_OrderingHeadersDedupAndNotifications(t *testing.T) {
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
	t.Cleanup(bridgeSrv.Close)

	notifySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var note OwnerNotification
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&note))
		receivedMu.Lock()
		notifications = append(notifications, note)
		receivedMu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(notifySrv.Close)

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
		NotifyWebhookURL:   notifySrv.URL,
		NotifyHTTPClient:   notifySrv.Client(),
		AllowInsecureLocal: true,
		Logger:             slog.New(slog.DiscardHandler),
		Now:                func() time.Time { return now },
	})

	require.NoError(t, bridge.SyncOnce(t.Context()))
	// Second sync with unchanged state must deduplicate both events and notifications.
	require.NoError(t, bridge.SyncOnce(t.Context()))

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

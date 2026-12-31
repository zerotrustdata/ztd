// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/cli/api"
	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/cli/sse"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const maxInferenceResponseBytes = 4 * 1024 * 1024

var requestIDRegex = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)

// GatewayControl abstracts owner-CLI mTLS reads and standard Device Link Key minting.
type GatewayControl interface {
	ListPending(ctx context.Context) ([]models.PlatformEnrollmentPendingRequest, error)
	ListOperators(ctx context.Context) ([]*operatorv1.OperatorDocument, error)
	MintDeviceLinkKey(ctx context.Context, req models.DeviceLinkKeyCreateRequest) (*models.DeviceLinkKeyCreateResponse, error)
}

// InferenceDispatcher abstracts enrolled-app mTLS governed inference dispatch.
type InferenceDispatcher interface {
	Dispatch(ctx context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error)
}

// DispatchHTTPError represents a structured failure from Gateway
// POST /api/v1/inference/dispatch.
type DispatchHTTPError struct {
	Status  int
	Code    operatorv1.InferenceDispatchFailureCode
	Message string
}

func (e *DispatchHTTPError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("gateway inference dispatch HTTP %d (%s): %s", e.Status, e.Code.String(), e.Message)
	}
	return fmt.Sprintf("gateway inference dispatch HTTP %d (%s)", e.Status, e.Code.String())
}

// APIGatewayControl talks to Gateway over owner CLI mTLS.
type APIGatewayControl struct {
	client *api.Client
	userID string
}

// NewAPIGatewayControl wraps an authenticated ztd CLI API client.
func NewAPIGatewayControl(client *api.Client, userID string) *APIGatewayControl {
	return &APIGatewayControl{client: client, userID: userID}
}

// ListPending reads GET /api/v1/auth/platform-enrollments/pending.
func (c *APIGatewayControl) ListPending(ctx context.Context) ([]models.PlatformEnrollmentPendingRequest, error) {
	body, err := c.client.DoRequestContext(ctx, http.MethodGet, constants.APIPaths.AuthPlatformEnrollmentPending, nil)
	if err != nil {
		return nil, fmt.Errorf("fetch pending enrollments: %w", err)
	}
	var resp models.PlatformEnrollmentPendingResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode pending enrollments: %w", err)
	}
	return resp.Requests, nil
}

// ListOperators reads GET /api/v1/operators?user_id=<userID>.
func (c *APIGatewayControl) ListOperators(ctx context.Context) ([]*operatorv1.OperatorDocument, error) {
	path := constants.APIPaths.Operators + "?user_id=" + url.QueryEscape(c.userID)
	body, err := c.client.DoRequestContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, fmt.Errorf("fetch operators: %w", err)
	}
	var resp models.OperatorSlotResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode operators: %w", err)
	}
	return resp.Operators, nil
}

// MintDeviceLinkKey calls Gateway POST /api/v1/auth/device-link-keys.
func (c *APIGatewayControl) MintDeviceLinkKey(ctx context.Context, req models.DeviceLinkKeyCreateRequest) (*models.DeviceLinkKeyCreateResponse, error) {
	body, err := c.client.DoRequestContext(ctx, http.MethodPost, constants.APIPaths.AuthDeviceLinkKeys, req)
	if err != nil {
		return nil, fmt.Errorf("mint device link key: %w", err)
	}
	var resp models.DeviceLinkKeyCreateResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode device link key response: %w", err)
	}
	return &resp, nil
}

// AppInferenceDispatcher calls Gateway POST /api/v1/inference/dispatch over
// enrolled platform app mTLS (`ztd auth enroll app ztd-exchange`).
type AppInferenceDispatcher struct {
	baseURL    string
	httpClient *http.Client
}

// NewAppInferenceDispatcher builds a PQ TLS 1.3 mTLS client for appName.
func NewAppInferenceDispatcher(fileSvc fs.RuntimeFileService, cfg *config.Config, appName string, timeout time.Duration) (*AppInferenceDispatcher, error) {
	if strings.TrimSpace(appName) == "" {
		appName = DefaultAppName
	}
	if timeout <= 0 {
		timeout = DefaultInferenceTimeout
	}
	if _, err := auth.LoadAppIdentity(fileSvc, cfg, appName); err != nil {
		return nil, fmt.Errorf("load app identity %q: %w", appName, err)
	}
	trustBundle, err := auth.ReadTrustBundle(fileSvc, cfg)
	if err != nil {
		return nil, fmt.Errorf("read gateway trust bundle: %w", err)
	}
	caPool := x509.NewCertPool()
	if !caPool.AppendCertsFromPEM(trustBundle) {
		return nil, constants.ErrFailedToParseTrustBundle
	}

	tlsCfg := &tls.Config{
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return auth.LoadAppIdentity(fileSvc, cfg, appName)
		},
		RootCAs:          caPool,
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: certs.FIPSCurvePreferences(),
	}

	transport := httpclient.NewIPv4Transport(tlsCfg)
	transport.ForceAttemptHTTP2 = true

	return &AppInferenceDispatcher{
		baseURL: strings.TrimRight(cfg.OperatorPublicURL(), "/"),
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   timeout,
		},
	}, nil
}

// Dispatch forwards a governed InferenceDispatchRequest over app mTLS.
func (d *AppInferenceDispatcher) Dispatch(ctx context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
	body, err := protojson.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal inference dispatch request: %w", err)
	}
	targetURL := d.baseURL + constants.APIPaths.InferenceDispatch
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body)) //nolint:gosec // G704: targetURL is built from configured Gateway OperatorPublicURL + static API path
	if err != nil {
		return nil, fmt.Errorf("create inference dispatch request: %w", err)
	}
	httpReq.Header.Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)

	resp, err := d.httpClient.Do(httpReq) //nolint:gosec // G704: targetURL is built from configured Gateway OperatorPublicURL + static API path
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxInferenceResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read inference dispatch response: %w", err)
	}
	if len(respBody) > maxInferenceResponseBytes {
		return nil, fmt.Errorf("inference dispatch response exceeds %d-byte limit", maxInferenceResponseBytes)
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		failure := &operatorv1.InferenceDispatchFailure{}
		if uErr := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(respBody, failure); uErr == nil && (failure.GetCode() != 0 || failure.GetError() != "") {
			return nil, &DispatchHTTPError{
				Status:  resp.StatusCode,
				Code:    failure.GetCode(),
				Message: failure.GetError(),
			}
		}
		return nil, &DispatchHTTPError{
			Status:  resp.StatusCode,
			Message: strings.TrimSpace(string(respBody)),
		}
	}

	out := &operatorv1.InferenceDispatchResponse{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(respBody, out); err != nil {
		return nil, fmt.Errorf("decode inference dispatch response: %w", err)
	}
	return out, nil
}

// PendingView describes an Operator enrollment awaiting Gateway owner approval.
type PendingView struct {
	RequestID         string   `json:"request_id"`
	Hostname          string   `json:"hostname"`
	Capabilities      []string `json:"capabilities"`
	SystemFingerprint string   `json:"system_fingerprint,omitempty"`
	ExpiresAt         string   `json:"expires_at"`
	ApproveCommand    string   `json:"approve_command,omitempty"`
}

// HardwareView summarizes Operator host telemetry.
type HardwareView struct {
	OS           string  `json:"os"`
	Arch         string  `json:"arch"`
	CPUCount     int     `json:"cpu_count"`
	MemoryMB     float64 `json:"memory_mb"`
	CPUPercent   float64 `json:"cpu_percent"`
	MemoryUsedMB float64 `json:"memory_used_mb"`
}

// OperatorView describes live Gateway state for an enrolled Operator.
type OperatorView struct {
	OperatorID        string       `json:"operator_id"`
	OperatorSessionID string       `json:"operator_session_id"`
	Hostname          string       `json:"hostname"`
	ExternalBindingID string       `json:"external_binding_id,omitempty"`
	Status            string       `json:"status"` // online | stale | offline | stopped
	Capabilities      []string     `json:"capabilities"`
	Engine            string       `json:"engine,omitempty"`
	Compute           string       `json:"compute,omitempty"`
	LastHeartbeatAt   string       `json:"last_heartbeat_at,omitempty"`
	Hardware          HardwareView `json:"hardware"`
}

// GatewaySnapshot is an immutable point-in-time view of Gateway state.
type GatewaySnapshot struct {
	SyncedAt          time.Time
	Connected         bool
	PendingByBinding  map[string]PendingView
	OperatorByBinding map[string]OperatorView
	OperatorByID      map[string]OperatorView
}

// LiveState maintains a thread-safe real-time cache of Gateway pending
// enrollments and Operator statuses via SSE + periodic reconciliation.
type LiveState struct {
	control      GatewayControl
	store        *Store
	syncInterval time.Duration
	logger       *slog.Logger
	now          func() time.Time

	mu       sync.RWMutex
	snapshot GatewaySnapshot
}

// NewLiveState constructs a Gateway state synchronizer.
func NewLiveState(control GatewayControl, store *Store, syncInterval time.Duration, logger *slog.Logger) *LiveState {
	if syncInterval <= 0 {
		syncInterval = 10 * time.Second
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &LiveState{
		control:      control,
		store:        store,
		syncInterval: syncInterval,
		logger:       logger,
		now:          time.Now,
		snapshot: GatewaySnapshot{
			PendingByBinding:  make(map[string]PendingView),
			OperatorByBinding: make(map[string]OperatorView),
			OperatorByID:      make(map[string]OperatorView),
		},
	}
}

// Snapshot returns the latest cached Gateway state.
func (l *LiveState) Snapshot() GatewaySnapshot {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.snapshot
}

// SyncOnce fetches pending enrollments and operators from Gateway and updates
// both the in-memory snapshot and any newly matched listing operator_id bindings.
func (l *LiveState) SyncOnce(ctx context.Context) error {
	pendingReqs, pendingErr := l.control.ListPending(ctx)
	ops, opsErr := l.control.ListOperators(ctx)
	if pendingErr != nil && opsErr != nil {
		l.mu.Lock()
		l.snapshot.Connected = false
		l.mu.Unlock()
		return errors.Join(pendingErr, opsErr)
	}

	now := l.now().UTC()
	nextPending := make(map[string]PendingView)
	if pendingErr == nil {
		for _, req := range pendingReqs {
			if req.ComponentKind != models.PlatformComponentOperator {
				continue
			}
			binding := strings.TrimSpace(req.ExternalBindingID)
			if binding == "" {
				continue
			}
			if !req.ExpiresAt.IsZero() && !req.ExpiresAt.After(now) {
				continue
			}
			caps := make([]string, 0, len(req.Capabilities))
			for _, c := range req.Capabilities {
				caps = append(caps, string(c))
			}
			reqID := strings.TrimSpace(req.RequestID)
			approveCmd := ""
			if requestIDRegex.MatchString(reqID) {
				approveCmd = fmt.Sprintf("ztd auth enroll approve %s --yes", reqID)
			} else {
				l.logger.Warn("skipping approve_command for pending enrollment with invalid request_id", "request_id", req.RequestID)
			}
			nextPending[binding] = PendingView{
				RequestID:         reqID,
				Hostname:          req.Hostname,
				Capabilities:      caps,
				SystemFingerprint: req.SystemFingerprint,
				ExpiresAt:         req.ExpiresAt.UTC().Format(time.RFC3339),
				ApproveCommand:    approveCmd,
			}
		}
	}

	nextOpByBinding := make(map[string]OperatorView)
	nextOpByID := make(map[string]OperatorView)
	if opsErr == nil {
		for _, op := range ops {
			view, ok := mapOperatorView(op)
			if !ok {
				continue
			}
			nextOpByID[view.OperatorID] = view
			if view.ExternalBindingID != "" {
				// Prefer active/online operator if multiple historical records share a binding.
				existing, exists := nextOpByBinding[view.ExternalBindingID]
				if !exists || operatorStatusRank(view.Status) > operatorStatusRank(existing.Status) {
					nextOpByBinding[view.ExternalBindingID] = view
				}
			}
		}
		if l.store != nil {
			for bindingID, winner := range nextOpByBinding {
				if err := l.store.BindOperator(ctx, bindingID, winner.OperatorID, now); err != nil {
					l.logger.Warn("failed persisting operator binding", "listing_id", bindingID, "operator_id", winner.OperatorID, "error", err)
				}
			}
		}
	}

	l.mu.Lock()
	if pendingErr == nil {
		l.snapshot.PendingByBinding = nextPending
	}
	if opsErr == nil {
		l.snapshot.OperatorByBinding = nextOpByBinding
		l.snapshot.OperatorByID = nextOpByID
	}
	if pendingErr == nil && opsErr == nil {
		l.snapshot.SyncedAt = now
	}
	l.snapshot.Connected = pendingErr == nil && opsErr == nil
	l.mu.Unlock()

	return errors.Join(pendingErr, opsErr)
}

// Run subscribes to Gateway SSE and runs periodic reconciliation until ctx is cancelled.
func (l *LiveState) Run(ctx context.Context, sseClient *sse.Client) {
	trigger := make(chan struct{}, 1)
	signal := func() {
		select {
		case trigger <- struct{}{}:
		default:
		}
	}

	var wg sync.WaitGroup
	if sseClient != nil {
		sseClient.SetReconnectOnClose(true)
		sseClient.SetOnConnect(func() {
			l.logger.Info("connected to Gateway SSE stream")
			signal()
		})
		sseClient.SetOnDisconnect(func(err error) {
			l.logger.Warn("Gateway SSE stream disconnected", "error", err)
		})
		wg.Add(1)
		go func() {
			defer wg.Done()
			sseClient.Run(ctx, func(eventType, data string) {
				ev, ok := sse.DecodeEvent(eventType, data)
				if !ok {
					return
				}
				if ev.Type == string(constants.EventPlatformApprovalsChanged) ||
					ev.Type == string(constants.EventOperatorHeartbeatReceived) ||
					isOperatorStatusUpdatedEvent(ev.Type) {
					signal()
				}
			})
		}()
	}

	if err := l.SyncOnce(ctx); err != nil && ctx.Err() == nil {
		l.logger.Warn("initial Gateway sync failed", "error", err)
	}

	ticker := time.NewTicker(l.syncInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-trigger:
			if err := l.SyncOnce(ctx); err != nil && ctx.Err() == nil {
				l.logger.Warn("SSE-triggered Gateway sync failed", "error", err)
			}
		case <-ticker.C:
			if err := l.SyncOnce(ctx); err != nil && ctx.Err() == nil {
				l.logger.Warn("periodic Gateway sync failed", "error", err)
			}
		}
	}
}

func isOperatorStatusUpdatedEvent(evType string) bool {
	switch constants.EventType(evType) {
	case constants.EventOperatorStatusUpdatedActive,
		constants.EventOperatorStatusUpdatedOffline,
		constants.EventOperatorStatusUpdatedStale,
		constants.EventOperatorStatusUpdatedStopped,
		constants.EventOperatorStatusUpdatedTerminated:
		return true
	default:
		return false
	}
}

func operatorStatusRank(status string) int {
	switch status {
	case "online":
		return 4
	case "stale":
		return 3
	case "offline":
		return 2
	case "stopped":
		return 1
	default:
		return 0
	}
}

func mapOperatorView(op *operatorv1.OperatorDocument) (OperatorView, bool) {
	if op == nil {
		return OperatorView{}, false
	}
	if constants.OperatorType(op.GetOperatorType()) == constants.OperatorTypeEmbedded || op.GetId() == string(constants.DocIDEmbeddedOperator) {
		return OperatorView{}, false
	}
	if op.GetIsSlot() && !op.GetClaimed() {
		return OperatorView{}, false
	}

	var status string
	switch constants.OperatorStatus(op.GetStatus()) {
	case constants.OperatorStatusActive:
		status = "online"
	case constants.OperatorStatusStale:
		status = "stale"
	case constants.OperatorStatusOffline:
		status = "offline"
	case constants.OperatorStatusStopped, constants.OperatorStatusTerminated:
		status = "stopped"
	default:
		return OperatorView{}, false
	}

	opCaps := operatorcapability.GetOperatorCapabilities(op)
	caps := make([]string, 0, len(opCaps))
	for _, c := range opCaps {
		caps = append(caps, string(c))
	}

	hostname := strings.TrimSpace(op.GetCurrentHostname())
	if hostname == "" {
		hostname = strings.TrimSpace(op.GetLatestHeartbeatSnapshot().GetSystemIdentity().GetHostname())
	}
	if hostname == "" {
		hostname = strings.TrimSpace(op.GetName())
	}

	rc := op.GetRuntimeConfig()
	engine := ""
	if opCaps.Has(constants.OperatorCapabilityInference) {
		switch {
		case rc.GetInferenceEngine():
			engine = string(constants.InferenceProviderZTDEngine)
		case rc.GetInferenceLlamacppManaged() || strings.TrimSpace(rc.GetInferenceLlamacppEndpoint()) != "":
			engine = string(constants.InferenceProviderLlamaCpp)
		default:
			engine = string(constants.InferenceProviderOllama)
		}
	}

	compute := ""
	if tuning := rc.GetInferenceLlamacppTuning(); tuning != nil {
		gl := strings.TrimSpace(tuning.GetGpuLayers())
		dev := strings.TrimSpace(tuning.GetDevice())
		switch {
		case gl == "0" || strings.EqualFold(dev, "none"):
			compute = "cpu"
		case gl != "" || dev != "":
			compute = "gpu"
		}
	}

	lastHB := ""
	if op.GetLastHeartbeatAt() != nil {
		lastHB = op.GetLastHeartbeatAt().AsTime().UTC().Format(time.RFC3339)
	}

	return OperatorView{
		OperatorID:        strings.TrimSpace(op.GetId()),
		OperatorSessionID: strings.TrimSpace(op.GetOperatorSessionId()),
		Hostname:          hostname,
		ExternalBindingID: strings.TrimSpace(op.GetExternalBindingId()),
		Status:            status,
		Capabilities:      caps,
		Engine:            engine,
		Compute:           compute,
		LastHeartbeatAt:   lastHB,
		Hardware:          mapHardwareView(op),
	}, true
}

func mapHardwareView(op *operatorv1.OperatorDocument) HardwareView {
	hb := op.GetLatestHeartbeatSnapshot()
	sys := hb.GetSystemIdentity()
	perf := hb.GetPerformanceMetrics()

	osName := strings.TrimSpace(sys.GetOs())
	if osName == "" {
		osName = strings.TrimSpace(op.GetRuntimeConfig().GetPlatform())
	}
	memTotal := float64(perf.GetMemoryTotalMb())
	if memTotal <= 0 {
		memTotal = float64(sys.GetMemoryMb())
	}
	if memTotal < 0 {
		memTotal = 0
	}
	cpuPct := perf.GetCpuPercent()
	if math.IsNaN(cpuPct) || math.IsInf(cpuPct, 0) || cpuPct < 0 {
		cpuPct = 0
	}
	if cpuPct > 100 {
		cpuPct = 100
	}
	memUsed := float64(perf.GetMemoryUsedMb())
	if memUsed < 0 {
		memUsed = 0
	}
	cpuCount := int(sys.GetCpuCount())
	if cpuCount < 0 {
		cpuCount = 0
	}

	return HardwareView{
		OS:           osName,
		Arch:         strings.TrimSpace(sys.GetArchitecture()),
		CPUCount:     cpuCount,
		MemoryMB:     memTotal,
		CPUPercent:   cpuPct,
		MemoryUsedMB: memUsed,
	}
}

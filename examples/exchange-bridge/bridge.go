// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/cli/api"
	"github.com/zerotrustdata/ztd/internal/cli/sse"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// GatewayReader abstracts the Gateway mTLS endpoints consumed by the Exchange
// Bridge. The Bridge reads pending enrollments and operator status, and mints
// standard short-TTL one-time Device Link Keys when requested; it never
// approves enrollments automatically.
type GatewayReader interface {
	ListPending(ctx context.Context) ([]models.PlatformEnrollmentPendingRequest, error)
	ListOperators(ctx context.Context) ([]*operatorv1.OperatorDocument, error)
}

// EventPoster delivers a single JSON event to the Exchange bridge-sync endpoint.
type EventPoster interface {
	PostEvent(ctx context.Context, payload any) (BridgeResponse, int, error)
}

// APIGatewayReader implements GatewayReader and LinkKeyMinter against a ztd
// Gateway using the owner's enrolled CLI mTLS identity.
type APIGatewayReader struct {
	client *api.Client
	userID string
}

// NewAPIGatewayReader constructs a Gateway reader/minter for userID.
func NewAPIGatewayReader(client *api.Client, userID string) *APIGatewayReader {
	return &APIGatewayReader{client: client, userID: userID}
}

// ListPending reads GET /api/v1/auth/platform-enrollments/pending.
func (r *APIGatewayReader) ListPending(ctx context.Context) ([]models.PlatformEnrollmentPendingRequest, error) {
	body, err := r.client.DoRequestContext(ctx, http.MethodGet, constants.APIPaths.AuthPlatformEnrollmentPending, nil)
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
func (r *APIGatewayReader) ListOperators(ctx context.Context) ([]*operatorv1.OperatorDocument, error) {
	path := constants.APIPaths.Operators + "?user_id=" + url.QueryEscape(r.userID)
	body, err := r.client.DoRequestContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, fmt.Errorf("fetch operators: %w", err)
	}
	var resp models.OperatorSlotResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode operators: %w", err)
	}
	return resp.Operators, nil
}

// MintDeviceLinkKey calls Gateway POST /api/v1/auth/device-link-keys to mint a
// standard short-TTL, single-use Device Link Key (`ztd_dlk_...`).
func (r *APIGatewayReader) MintDeviceLinkKey(ctx context.Context, req models.DeviceLinkKeyCreateRequest) (*models.DeviceLinkKeyCreateResponse, error) {
	body, err := r.client.DoRequestContext(ctx, http.MethodPost, constants.APIPaths.AuthDeviceLinkKeys, req)
	if err != nil {
		return nil, fmt.Errorf("mint device link key: %w", err)
	}
	var resp models.DeviceLinkKeyCreateResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decode device link key response: %w", err)
	}
	return &resp, nil
}

// BridgeConfig tunes Bridge behavior.
type BridgeConfig struct {
	SyncInterval       time.Duration
	MaxStoppedAge      time.Duration
	UnmatchedCooldown  time.Duration
	NotifyWebhookURL   string
	NotifyHTTPClient   *http.Client
	AllowInsecureLocal bool
	Logger             *slog.Logger
	Now                func() time.Time
}

// Bridge watches ztd Gateway state and pushes pending enrollments and operator
// status/heartbeats to ztd Exchange.
type Bridge struct {
	reader             GatewayReader
	poster             EventPoster
	clock              *MonotonicClock
	syncInterval       time.Duration
	maxStoppedAge      time.Duration
	unmatchedCooldown  time.Duration
	notifyWebhookURL   string
	notifyHTTPClient   *http.Client
	allowInsecureLocal bool
	logger             *slog.Logger

	mu                 sync.Mutex
	sentPending        map[string]string    // request_id -> accepted digest
	notifiedPending    map[string]bool      // request_id -> local/webhook alert emitted
	lastOperatorDigest map[string]string    // operator_id -> last accepted state digest
	seenOperators      map[string]bool      // operator_id -> previously synced by this bridge
	unmatchedUntil     map[string]time.Time // operator_id -> skip retries until cooldown expires
}

// NewBridge wires explicit dependencies for a Bridge sync loop.
func NewBridge(reader GatewayReader, poster EventPoster, cfg BridgeConfig) *Bridge {
	if cfg.SyncInterval <= 0 {
		cfg.SyncInterval = 30 * time.Second
	}
	if cfg.MaxStoppedAge <= 0 {
		cfg.MaxStoppedAge = time.Hour
	}
	if cfg.UnmatchedCooldown <= 0 {
		cfg.UnmatchedCooldown = 60 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Bridge{
		reader:             reader,
		poster:             poster,
		clock:              NewMonotonicClock(cfg.Now),
		syncInterval:       cfg.SyncInterval,
		maxStoppedAge:      cfg.MaxStoppedAge,
		unmatchedCooldown:  cfg.UnmatchedCooldown,
		notifyWebhookURL:   strings.TrimSpace(cfg.NotifyWebhookURL),
		notifyHTTPClient:   cfg.NotifyHTTPClient,
		allowInsecureLocal: cfg.AllowInsecureLocal,
		logger:             cfg.Logger,
		sentPending:        make(map[string]string),
		notifiedPending:    make(map[string]bool),
		lastOperatorDigest: make(map[string]string),
		seenOperators:      make(map[string]bool),
		unmatchedUntil:     make(map[string]time.Time),
	}
}

// SyncOnce reconciles pending enrollments FIRST, then operator statuses.
// Sending pending enrollments before operator statuses guarantees first-linking
// succeeds on startup and reconnect.
func (b *Bridge) SyncOnce(ctx context.Context) error {
	pendingErr := b.SyncPending(ctx)
	opErr := b.SyncOperators(ctx)
	return errors.Join(pendingErr, opErr)
}

// SyncPending fetches pending operator enrollments and posts any new or changed
// requests to bridge-sync.
func (b *Bridge) SyncPending(ctx context.Context) error {
	requests, err := b.reader.ListPending(ctx)
	if err != nil {
		return err
	}

	activeIDs := make(map[string]struct{}, len(requests))
	var firstErr error
	for _, req := range requests {
		if req.ComponentKind != models.PlatformComponentOperator {
			continue
		}
		activeIDs[req.RequestID] = struct{}{}

		occurredAt := b.clock.Next(req.Hostname)
		ev, ok, reason := MapPendingEnrollment(req, occurredAt)
		if !ok {
			b.logger.Debug("skipping pending enrollment",
				"request_id", req.RequestID,
				"hostname", req.Hostname,
				"reason", reason)
			continue
		}

		digest := pendingDigest(ev)
		if b.alreadySentPending(ev.RequestID, digest) {
			continue
		}

		resp, statusCode, postErr := b.poster.PostEvent(ctx, ev)
		if postErr != nil {
			b.logger.Warn("failed to push enrollment.pending",
				"request_id", ev.RequestID,
				"hostname", ev.Hostname,
				"http_status", statusCode,
				"error", postErr)
			if firstErr == nil {
				firstErr = postErr
			}
			continue
		}

		if resp.Matched {
			b.markPendingSent(ev.RequestID, digest)
			capMatch := resp.CapabilitiesMatch != nil && *resp.CapabilitiesMatch
			if resp.CapabilitiesMatch != nil && !capMatch {
				b.logger.Warn("CAPABILITY MISMATCH on pending enrollment — DO NOT APPROVE without reviewing",
					"request_id", ev.RequestID,
					"hostname", ev.Hostname,
					"capabilities", ev.Capabilities)
			} else {
				b.logger.Info("pushed enrollment.pending",
					"request_id", ev.RequestID,
					"hostname", ev.Hostname,
					"external_binding_id", ev.ExternalBindingID,
					"capabilities", ev.Capabilities,
					"capabilities_match", capMatch,
					"ignored", resp.Ignored,
					"approve_cmd", fmt.Sprintf("./ztd auth enroll approve %s --yes", ev.RequestID))
			}
		} else {
			b.logger.Info("enrollment.pending not matched by Exchange",
				"request_id", ev.RequestID,
				"hostname", ev.Hostname,
				"external_binding_id", ev.ExternalBindingID,
				"reason", resp.Reason)
		}

		b.notifyNewPending(ctx, ev, resp)
	}

	b.prunePending(activeIDs)
	return firstErr
}

// SyncOperators fetches all Operators and posts status/heartbeat updates for
// remote Operators whose status, session, or heartbeat changed.
func (b *Bridge) SyncOperators(ctx context.Context) error {
	operators, err := b.reader.ListOperators(ctx)
	if err != nil {
		return err
	}

	var firstErr error
	for _, op := range operators {
		hostname := resolveOperatorHostname(op)
		occurredAt := b.clock.Next(hostname)
		ev, ok, reason := MapOperatorStatus(op, occurredAt)
		if !ok {
			if reason != "embedded_operator" && reason != "unclaimed_slot" {
				b.logger.Debug("skipping operator",
					"operator_id", op.GetId(),
					"hostname", hostname,
					"reason", reason)
			}
			continue
		}

		// Skip ancient historical non-online records (stale/offline/stopped) that
		// predate this bridge process so startup never floods the Exchange with
		// abandoned leases from days ago.
		if ev.Status != "online" && !b.wasOperatorSeen(ev.OperatorID) {
			if op.GetLastHeartbeatAt() == nil && op.GetStartedAt() == nil {
				continue
			}
			lastHB := resolveLastHeartbeat(op, occurredAt)
			if occurredAt.Sub(lastHB) > b.maxStoppedAge {
				continue
			}
		}

		digest := operatorDigest(ev)
		if b.alreadySentOperator(ev.OperatorID, digest) {
			continue
		}
		if b.inUnmatchedCooldown(ev.OperatorID, occurredAt) {
			continue
		}

		resp, statusCode, postErr := b.poster.PostEvent(ctx, ev)
		if postErr != nil {
			b.logger.Warn("failed to push operator.status",
				"operator_id", ev.OperatorID,
				"hostname", ev.Hostname,
				"status", ev.Status,
				"http_status", statusCode,
				"error", postErr)
			if firstErr == nil {
				firstErr = postErr
			}
			continue
		}

		if resp.Matched {
			b.markOperatorSent(ev.OperatorID, digest)
			capMatch := resp.CapabilitiesMatch != nil && *resp.CapabilitiesMatch
			b.logger.Info("pushed operator.status",
				"operator_id", ev.OperatorID,
				"operator_session_id", ev.OperatorSessionID,
				"hostname", ev.Hostname,
				"external_binding_id", ev.ExternalBindingID,
				"status", ev.Status,
				"capabilities", ev.Capabilities,
				"capabilities_match", capMatch,
				"ignored", resp.Ignored)
		} else {
			if resp.Reason == "unknown_or_ambiguous_hostname" {
				b.markUnmatchedCooldown(ev.OperatorID, occurredAt.Add(b.unmatchedCooldown))
			}
			b.logger.Info("operator.status not matched by Exchange",
				"operator_id", ev.OperatorID,
				"hostname", ev.Hostname,
				"external_binding_id", ev.ExternalBindingID,
				"status", ev.Status,
				"reason", resp.Reason)
		}
	}
	return firstErr
}

// Run subscribes to the Gateway SSE stream for real-time enrollment and
// operator events, and runs a periodic reconciliation ticker to catch derived
// staleness transitions (INV-OP-STALE-01). Blocks until ctx is cancelled.
func (b *Bridge) Run(ctx context.Context, sseClient *sse.Client) {
	pendingTrigger := make(chan struct{}, 1)
	operatorTrigger := make(chan struct{}, 1)
	fullTrigger := make(chan struct{}, 1)

	signal := func(ch chan struct{}) {
		select {
		case ch <- struct{}{}:
		default:
		}
	}

	var wg sync.WaitGroup
	if sseClient != nil {
		sseClient.SetReconnectOnClose(true)
		sseClient.SetOnConnect(func() {
			b.logger.Info("connected to Gateway SSE stream; scheduling full sync")
			signal(fullTrigger)
		})
		sseClient.SetOnDisconnect(func(err error) {
			b.logger.Warn("Gateway SSE stream disconnected", "error", err)
		})

		wg.Add(1)
		go func() {
			defer wg.Done()
			sseClient.Run(ctx, func(eventType, data string) {
				ev, ok := sse.DecodeEvent(eventType, data)
				if !ok {
					return
				}
				switch {
				case ev.Type == string(constants.EventPlatformApprovalsChanged):
					signal(pendingTrigger)
				case ev.Type == string(constants.EventOperatorHeartbeatReceived):
					signal(operatorTrigger)
				case isOperatorStatusUpdatedEvent(ev.Type):
					signal(operatorTrigger)
				}
			})
		}()
	}

	// Initial sync before waiting on SSE/ticker so startup works even if SSE
	// takes a moment to connect.
	if err := b.SyncOnce(ctx); err != nil && ctx.Err() == nil {
		b.logger.Warn("initial sync completed with errors", "error", err)
	}

	ticker := time.NewTicker(b.syncInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-fullTrigger:
			if err := b.SyncOnce(ctx); err != nil && ctx.Err() == nil {
				b.logger.Warn("full sync completed with errors", "error", err)
			}
		case <-pendingTrigger:
			if err := b.SyncPending(ctx); err != nil && ctx.Err() == nil {
				b.logger.Warn("pending sync failed", "error", err)
			}
		case <-operatorTrigger:
			if err := b.SyncOperators(ctx); err != nil && ctx.Err() == nil {
				b.logger.Warn("operator sync failed", "error", err)
			}
		case <-ticker.C:
			if err := b.SyncOnce(ctx); err != nil && ctx.Err() == nil {
				b.logger.Warn("periodic sync completed with errors", "error", err)
			}
		}
	}
}

func (b *Bridge) alreadySentPending(requestID, digest string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sentPending[requestID] == digest
}

func (b *Bridge) markPendingSent(requestID, digest string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sentPending[requestID] = digest
}

func (b *Bridge) prunePending(active map[string]struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id := range b.sentPending {
		if _, ok := active[id]; !ok {
			delete(b.sentPending, id)
			delete(b.notifiedPending, id)
		}
	}
}

func (b *Bridge) wasOperatorSeen(operatorID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.seenOperators[operatorID]
}

func (b *Bridge) alreadySentOperator(operatorID, digest string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastOperatorDigest[operatorID] == digest
}

func (b *Bridge) markOperatorSent(operatorID, digest string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lastOperatorDigest[operatorID] = digest
	b.seenOperators[operatorID] = true
	delete(b.unmatchedUntil, operatorID)
}

func (b *Bridge) inUnmatchedCooldown(operatorID string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	until, ok := b.unmatchedUntil[operatorID]
	return ok && now.Before(until)
}

func (b *Bridge) markUnmatchedCooldown(operatorID string, until time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.unmatchedUntil[operatorID] = until
}

func (b *Bridge) notifyNewPending(ctx context.Context, ev PendingEnrollmentEvent, resp BridgeResponse) {
	if b.notifyWebhookURL == "" {
		return
	}
	b.mu.Lock()
	alreadyNotified := b.notifiedPending[ev.RequestID]
	b.mu.Unlock()
	if alreadyNotified {
		return
	}

	approveCmd := fmt.Sprintf("./ztd auth enroll approve %s --yes", ev.RequestID)
	statusNote := "unmatched listing"
	if resp.Matched {
		if resp.CapabilitiesMatch != nil && !*resp.CapabilitiesMatch {
			statusNote = "CAPABILITY MISMATCH — DO NOT APPROVE"
			approveCmd = ""
		} else {
			statusNote = "capabilities verified"
		}
	}
	text := fmt.Sprintf("ztd Exchange pending enrollment: host=%s caps=[%s] (%s) request_id=%s",
		ev.Hostname, strings.Join(ev.Capabilities, ","), statusNote, ev.RequestID)
	if approveCmd != "" {
		text += " | " + approveCmd
	}

	note := OwnerNotification{
		Text:              text,
		Content:           text,
		Event:             EventEnrollmentPending,
		Hostname:          ev.Hostname,
		RequestID:         ev.RequestID,
		Capabilities:      ev.Capabilities,
		CapabilitiesMatch: resp.CapabilitiesMatch,
		ApproveCommand:    approveCmd,
	}
	if err := PostNotification(ctx, b.notifyHTTPClient, b.notifyWebhookURL, b.allowInsecureLocal, note); err != nil {
		b.logger.Warn("owner notification webhook failed", "request_id", ev.RequestID, "error", err)
		return
	}
	b.mu.Lock()
	b.notifiedPending[ev.RequestID] = true
	b.mu.Unlock()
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

func pendingDigest(ev PendingEnrollmentEvent) string {
	return strings.Join([]string{
		ev.Hostname,
		ev.ExternalBindingID,
		strings.Join(ev.Capabilities, ","),
		ev.SystemFingerprint,
		ev.ExpiresAt,
	}, "|")
}

func operatorDigest(ev OperatorStatusEvent) string {
	return strings.Join([]string{
		ev.Hostname,
		ev.ExternalBindingID,
		ev.OperatorSessionID,
		ev.Status,
		ev.LastHeartbeatAt,
		ev.StaleAt,
		strings.Join(ev.Capabilities, ","),
		fmt.Sprintf("%d|%.0f|%.1f|%.0f", ev.Hardware.CPUCount, ev.Hardware.MemoryMB, ev.Hardware.CPUPercent, ev.Hardware.MemoryUsedMB),
	}, "|")
}

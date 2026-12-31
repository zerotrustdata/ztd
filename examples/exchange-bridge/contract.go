// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// DefaultBridgeURL is the published ztd Exchange bridge-sync receiver.
	DefaultBridgeURL = "https://ztd-exchange.lovable.app/api/public/gateway/bridge-sync"

	// HeaderBridgeSecret authenticates bridge-sync requests.
	HeaderBridgeSecret = "X-Bridge-Secret"

	// MaxBridgePayloadBytes is the receiver's hard 64 KiB body limit.
	MaxBridgePayloadBytes = 65536

	EventEnrollmentPending = "enrollment.pending"
	EventOperatorStatus    = "operator.status"
)

// PendingEnrollmentEvent matches the Exchange "enrollment.pending" contract.
type PendingEnrollmentEvent struct {
	Event             string   `json:"event"`
	OccurredAt        string   `json:"occurred_at"`
	Hostname          string   `json:"hostname"`
	ExternalBindingID string   `json:"external_binding_id,omitempty"`
	Capabilities      []string `json:"capabilities"`
	RequestID         string   `json:"request_id"`
	SystemFingerprint string   `json:"system_fingerprint"`
	ExpiresAt         string   `json:"expires_at"`
}

// OperatorStatusEvent matches the Exchange "operator.status" contract.
type OperatorStatusEvent struct {
	Event             string               `json:"event"`
	OccurredAt        string               `json:"occurred_at"`
	Hostname          string               `json:"hostname"`
	ExternalBindingID string               `json:"external_binding_id,omitempty"`
	Capabilities      []string             `json:"capabilities"`
	OperatorID        string               `json:"operator_id"`
	OperatorSessionID string               `json:"operator_session_id"`
	Status            string               `json:"status"`
	LastHeartbeatAt   string               `json:"last_heartbeat_at"`
	StaleAt           string               `json:"stale_at"`
	RuntimeConfig     *BridgeRuntimeConfig `json:"runtime_config,omitempty"`
	Hardware          BridgeHardware       `json:"hardware"`
}

// BridgeRuntimeConfig describes the Operator's inference runtime settings.
type BridgeRuntimeConfig struct {
	Engine     string   `json:"engine"`
	Compute    string   `json:"compute"`
	ModelNames []string `json:"model_names"`
}

// BridgeHardware carries the six required host hardware telemetry fields.
type BridgeHardware struct {
	OS           string  `json:"os"`
	Arch         string  `json:"arch"`
	CPUCount     int     `json:"cpu_count"`
	MemoryMB     float64 `json:"memory_mb"`
	CPUPercent   float64 `json:"cpu_percent"`
	MemoryUsedMB float64 `json:"memory_used_mb"`
}

// BridgeResponse represents the JSON response from POST /api/public/gateway/bridge-sync.
type BridgeResponse struct {
	Matched           bool   `json:"matched"`
	CapabilitiesMatch *bool  `json:"capabilities_match,omitempty"`
	Ignored           bool   `json:"ignored,omitempty"`
	Reason            string `json:"reason,omitempty"`
	Error             string `json:"error,omitempty"`
}

// OwnerNotification is an optional non-blocking JSON alert posted to an
// owner-configured webhook (Slack, Discord, ntfy.sh, etc.).
type OwnerNotification struct {
	Text              string   `json:"text"`
	Content           string   `json:"content"`
	Event             string   `json:"event"`
	Hostname          string   `json:"hostname"`
	RequestID         string   `json:"request_id,omitempty"`
	Capabilities      []string `json:"capabilities,omitempty"`
	CapabilitiesMatch *bool    `json:"capabilities_match,omitempty"`
	ApproveCommand    string   `json:"approve_command,omitempty"`
}

// BridgeClient posts single typed events to the Exchange bridge-sync endpoint.
type BridgeClient struct {
	endpoint   string
	secret     string
	httpClient *http.Client
	dryRun     bool
	out        io.Writer
}

func validateEndpointURL(rawURL, label string, allowInsecureLocal bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("%s is required", label)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("invalid %s %q", label, trimmed)
	}
	switch parsed.Scheme {
	case "https":
		return parsed, nil
	case "http":
		host := strings.ToLower(parsed.Hostname())
		if allowInsecureLocal && (host == "localhost" || host == "127.0.0.1" || host == "::1") {
			return parsed, nil
		}
		return nil, fmt.Errorf("%s must use https (got %q)", label, parsed.Scheme)
	default:
		return nil, fmt.Errorf("%s must use https (got %q)", label, parsed.Scheme)
	}
}

// NewBridgeClient validates endpoint security and returns a configured poster.
func NewBridgeClient(endpoint, secret string, allowInsecureLocal, dryRun bool, httpClient *http.Client, out io.Writer) (*BridgeClient, error) {
	parsed, err := validateEndpointURL(endpoint, "bridge URL", allowInsecureLocal)
	if err != nil {
		return nil, err
	}
	if !dryRun && strings.TrimSpace(secret) == "" {
		return nil, errors.New("GATEWAY_BRIDGE_SECRET is required unless --dry-run is set")
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &BridgeClient{
		endpoint:   parsed.String(),
		secret:     secret,
		httpClient: httpClient,
		dryRun:     dryRun,
		out:        out,
	}, nil
}

// PostEvent marshals a single event object and delivers it to bridge-sync.
func (c *BridgeClient) PostEvent(ctx context.Context, payload any) (BridgeResponse, int, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return BridgeResponse{}, 0, fmt.Errorf("marshal bridge event: %w", err)
	}
	if len(body) > MaxBridgePayloadBytes {
		return BridgeResponse{}, 0, fmt.Errorf("bridge event size %d exceeds %d-byte limit", len(body), MaxBridgePayloadBytes)
	}
	if c.dryRun {
		if c.out != nil {
			_, _ = fmt.Fprintf(c.out, "[dry-run] POST %s\n%s\n", c.endpoint, string(body))
		}
		matched := true
		return BridgeResponse{Matched: true, CapabilitiesMatch: &matched}, http.StatusOK, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return BridgeResponse{}, 0, fmt.Errorf("create bridge request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderBridgeSecret, c.secret)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return BridgeResponse{}, 0, fmt.Errorf("post bridge event: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if err != nil {
		return BridgeResponse{}, resp.StatusCode, fmt.Errorf("read bridge response: %w", err)
	}

	var parsed BridgeResponse
	if len(bytes.TrimSpace(respBody)) > 0 {
		_ = json.Unmarshal(respBody, &parsed)
	}
	if resp.StatusCode != http.StatusOK {
		msg := parsed.Error
		if msg == "" {
			msg = strings.TrimSpace(string(respBody))
		}
		return parsed, resp.StatusCode, fmt.Errorf("bridge returned HTTP %d: %s", resp.StatusCode, msg)
	}
	return parsed, resp.StatusCode, nil
}

// PostNotification sends a best-effort JSON alert to an owner-configured
// webhookURL. Never includes bridge secrets or link-keys. Requires https://
// unless allowInsecureLocal is true and the host is loopback.
func PostNotification(ctx context.Context, httpClient *http.Client, webhookURL string, allowInsecureLocal bool, note OwnerNotification) error {
	trimmed := strings.TrimSpace(webhookURL)
	if trimmed == "" {
		return nil
	}
	parsed, err := validateEndpointURL(trimmed, "notification webhook URL", allowInsecureLocal)
	if err != nil {
		return err
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	body, err := json.Marshal(note)
	if err != nil {
		return fmt.Errorf("marshal notification: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, parsed.String(), bytes.NewReader(body)) //nolint:gosec // G704: owner-configured notification webhook URL validated above
	if err != nil {
		return fmt.Errorf("create notification request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req) //nolint:gosec // G704: owner-configured notification webhook URL validated above
	if err != nil {
		return fmt.Errorf("post notification: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("notification webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

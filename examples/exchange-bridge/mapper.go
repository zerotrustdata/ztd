// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"math"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const (
	maxHostnameLen     = 253
	maxRequestIDLen    = 200
	maxFingerprintLen  = 1000
	maxCapabilityCount = 20
	maxCapabilityLen   = 40
	maxOperatorIDLen   = 200
	maxSessionIDLen    = 200
	maxEngineLen       = 40
	maxComputeLen      = 40
	maxModelCount      = 20
	maxModelNameLen    = 100
	maxOSLen           = 60
	maxArchLen         = 40
	minCPUCount        = 1
	maxCPUCount        = 10000
	minStaleWindow     = 60 * time.Second
	maxStaleWindow     = 10 * time.Minute
)

var requestIDRegex = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// MonotonicClock produces strictly increasing UTC timestamps per hostname
// (case-insensitive) so Exchange ordering never drops back-to-back events
// emitted within the same millisecond (e.g., pending enrollment immediately
// followed by operator status).
type MonotonicClock struct {
	mu   sync.Mutex
	now  func() time.Time
	last map[string]time.Time
}

// NewMonotonicClock returns a per-hostname monotonic clock backed by nowFn.
func NewMonotonicClock(nowFn func() time.Time) *MonotonicClock {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &MonotonicClock{
		now:  nowFn,
		last: make(map[string]time.Time),
	}
}

// Next returns a strictly increasing UTC timestamp for hostname.
func (c *MonotonicClock) Next(hostname string) time.Time {
	key := strings.ToLower(strings.TrimSpace(hostname))
	c.mu.Lock()
	defer c.mu.Unlock()

	ts := c.now().UTC().Truncate(time.Millisecond)
	if prev, ok := c.last[key]; ok && !ts.After(prev) {
		ts = prev.Add(time.Millisecond)
	}
	c.last[key] = ts
	return ts
}

// MapPendingEnrollment maps a Gateway pending platform enrollment request into
// the Exchange "enrollment.pending" event. Returns ok=false with a skip reason
// for non-operator enrollments, expired requests, or incomplete records.
func MapPendingEnrollment(req models.PlatformEnrollmentPendingRequest, occurredAt time.Time) (PendingEnrollmentEvent, bool, string) {
	if req.ComponentKind != models.PlatformComponentOperator {
		return PendingEnrollmentEvent{}, false, "non_operator_component"
	}
	hostname := strings.TrimSpace(req.Hostname)
	if hostname == "" || len(hostname) > maxHostnameLen {
		return PendingEnrollmentEvent{}, false, "invalid_hostname"
	}
	reqID := strings.TrimSpace(req.RequestID)
	if reqID == "" || len(reqID) > maxRequestIDLen || !requestIDRegex.MatchString(reqID) {
		return PendingEnrollmentEvent{}, false, "invalid_request_id"
	}
	caps := normalizeCapabilities(req.Capabilities)
	if len(caps) == 0 {
		return PendingEnrollmentEvent{}, false, "empty_capabilities"
	}
	nowUTC := occurredAt.UTC()
	expiresUTC := req.ExpiresAt.UTC()
	if req.ExpiresAt.IsZero() || !expiresUTC.After(nowUTC) {
		return PendingEnrollmentEvent{}, false, "expired_request"
	}
	fingerprint := strings.TrimSpace(req.SystemFingerprint)
	if len(fingerprint) > maxFingerprintLen {
		fingerprint = fingerprint[:maxFingerprintLen]
	}

	return PendingEnrollmentEvent{
		Event:             EventEnrollmentPending,
		OccurredAt:        formatISO8601(nowUTC),
		Hostname:          hostname,
		ExternalBindingID: strings.TrimSpace(req.ExternalBindingID),
		Capabilities:      caps,
		RequestID:         reqID,
		SystemFingerprint: fingerprint,
		ExpiresAt:         formatISO8601(expiresUTC),
	}, true, ""
}

// MapOperatorStatus maps a Gateway OperatorDocument into the Exchange
// "operator.status" event. Embedded operators and unclaimed slots are skipped.
func MapOperatorStatus(op *operatorv1.OperatorDocument, occurredAt time.Time) (OperatorStatusEvent, bool, string) {
	if op == nil {
		return OperatorStatusEvent{}, false, "nil_operator"
	}
	if constants.OperatorType(op.GetOperatorType()) == constants.OperatorTypeEmbedded || op.GetId() == string(constants.DocIDEmbeddedOperator) {
		return OperatorStatusEvent{}, false, "embedded_operator"
	}
	if op.GetIsSlot() && !op.GetClaimed() {
		return OperatorStatusEvent{}, false, "unclaimed_slot"
	}

	status, ok := mapOperatorStatusEnum(constants.OperatorStatus(op.GetStatus()))
	if !ok {
		return OperatorStatusEvent{}, false, "unrecognized_status"
	}

	opID := strings.TrimSpace(op.GetId())
	if len(opID) < 3 || len(opID) > maxOperatorIDLen {
		return OperatorStatusEvent{}, false, "invalid_operator_id"
	}
	sessionID := strings.TrimSpace(op.GetOperatorSessionId())
	if sessionID == "" || len(sessionID) > maxSessionIDLen {
		return OperatorStatusEvent{}, false, "invalid_operator_session_id"
	}

	hostname := resolveOperatorHostname(op)
	if hostname == "" || len(hostname) > maxHostnameLen {
		return OperatorStatusEvent{}, false, "invalid_hostname"
	}

	caps := normalizeCapabilities(operatorcapability.GetOperatorCapabilities(op))
	if len(caps) == 0 {
		return OperatorStatusEvent{}, false, "empty_capabilities"
	}

	nowUTC := occurredAt.UTC()
	lastHB := resolveLastHeartbeat(op, nowUTC)
	staleAt := resolveStaleAt(op, lastHB)

	return OperatorStatusEvent{
		Event:             EventOperatorStatus,
		OccurredAt:        formatISO8601(nowUTC),
		Hostname:          hostname,
		ExternalBindingID: strings.TrimSpace(op.GetExternalBindingId()),
		Capabilities:      caps,
		OperatorID:        opID,
		OperatorSessionID: sessionID,
		Status:            status,
		LastHeartbeatAt:   formatISO8601(lastHB),
		StaleAt:           formatISO8601(staleAt),
		RuntimeConfig:     mapRuntimeConfig(op, caps),
		Hardware:          mapHardware(op),
	}, true, ""
}

func mapOperatorStatusEnum(status constants.OperatorStatus) (string, bool) {
	switch status {
	case constants.OperatorStatusActive:
		return "online", true
	case constants.OperatorStatusStale:
		return "stale", true
	case constants.OperatorStatusOffline:
		return "offline", true
	case constants.OperatorStatusStopped, constants.OperatorStatusTerminated:
		return "stopped", true
	default:
		return "", false
	}
}

func resolveOperatorHostname(op *operatorv1.OperatorDocument) string {
	if h := strings.TrimSpace(op.GetCurrentHostname()); h != "" {
		return h
	}
	if h := strings.TrimSpace(op.GetLatestHeartbeatSnapshot().GetSystemIdentity().GetHostname()); h != "" {
		return h
	}
	return strings.TrimSpace(op.GetName())
}

func resolveLastHeartbeat(op *operatorv1.OperatorDocument, occurredAt time.Time) time.Time {
	var hb time.Time
	switch {
	case op.GetLastHeartbeatAt() != nil:
		hb = op.GetLastHeartbeatAt().AsTime().UTC()
	case op.GetStartedAt() != nil:
		hb = op.GetStartedAt().AsTime().UTC()
	default:
		hb = occurredAt
	}
	// Lovable rejects last_heartbeat_at > occurred_at + 30s (DB 500). Clamp to occurredAt.
	if hb.After(occurredAt) {
		hb = occurredAt
	}
	return hb
}

func resolveStaleAt(op *operatorv1.OperatorDocument, lastHB time.Time) time.Time {
	if op.GetStaleAt() != nil {
		return op.GetStaleAt().AsTime().UTC()
	}
	// ztd omits stale_at on non-active operators (INV-OP-STALE-01), but the
	// Exchange contract requires a non-null ISO 8601 stale_at timestamp.
	window := minStaleWindow
	if hbMs := op.GetRuntimeConfig().GetHeartbeatIntervalMs(); hbMs > 0 {
		candidate := 2 * time.Duration(hbMs) * time.Millisecond
		if candidate > window {
			window = candidate
		}
		if window > maxStaleWindow {
			window = maxStaleWindow
		}
	}
	return lastHB.Add(window)
}

func mapRuntimeConfig(op *operatorv1.OperatorDocument, caps []string) *BridgeRuntimeConfig {
	rc := op.GetRuntimeConfig()
	hasInference := false
	for _, c := range caps {
		if c == string(constants.OperatorCapabilityInference) {
			hasInference = true
			break
		}
	}

	engine := ""
	if hasInference {
		switch {
		case rc.GetInferenceEngine():
			engine = string(constants.InferenceProviderZTDEngine)
		case rc.GetInferenceLlamacppManaged() || strings.TrimSpace(rc.GetInferenceLlamacppEndpoint()) != "":
			engine = string(constants.InferenceProviderLlamaCpp)
		case strings.TrimSpace(rc.GetInferenceOllamaEndpoint()) != "":
			engine = string(constants.InferenceProviderOllama)
		default:
			engine = string(constants.InferenceProviderOllama)
		}
	}

	compute := ""
	if tuning := rc.GetInferenceLlamacppTuning(); tuning != nil {
		gpuLayers := strings.TrimSpace(tuning.GetGpuLayers())
		device := strings.TrimSpace(tuning.GetDevice())
		switch {
		case gpuLayers == "0" || strings.EqualFold(device, "none"):
			compute = "cpu"
		case gpuLayers != "" || device != "":
			compute = "gpu"
		}
	}

	modelsList := make([]string, 0, len(rc.GetInferenceDecisionModels()))
	for _, m := range rc.GetInferenceDecisionModels() {
		trimmed := strings.TrimSpace(m)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > maxModelNameLen {
			trimmed = trimmed[:maxModelNameLen]
		}
		modelsList = append(modelsList, trimmed)
		if len(modelsList) >= maxModelCount {
			break
		}
	}

	return &BridgeRuntimeConfig{
		Engine:     truncate(engine, maxEngineLen),
		Compute:    truncate(compute, maxComputeLen),
		ModelNames: modelsList,
	}
}

func mapHardware(op *operatorv1.OperatorDocument) BridgeHardware {
	hb := op.GetLatestHeartbeatSnapshot()
	sys := hb.GetSystemIdentity()
	perf := hb.GetPerformanceMetrics()

	osName := strings.TrimSpace(sys.GetOs())
	if osName == "" {
		osName = strings.TrimSpace(op.GetRuntimeConfig().GetPlatform())
	}
	arch := strings.TrimSpace(sys.GetArchitecture())

	cpuCount := int(sys.GetCpuCount())
	if cpuCount < minCPUCount {
		cpuCount = minCPUCount
	}
	if cpuCount > maxCPUCount {
		cpuCount = maxCPUCount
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

	return BridgeHardware{
		OS:           truncate(osName, maxOSLen),
		Arch:         truncate(arch, maxArchLen),
		CPUCount:     cpuCount,
		MemoryMB:     memTotal,
		CPUPercent:   cpuPct,
		MemoryUsedMB: memUsed,
	}
}

func normalizeCapabilities(caps constants.OperatorCapabilities) []string {
	if len(caps) == 0 {
		return nil
	}
	out := make([]string, 0, len(caps))
	seen := make(map[string]struct{}, len(caps))
	for _, capVal := range caps {
		s := strings.TrimSpace(string(capVal))
		if s == "" || len(s) > maxCapabilityLen {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
		if len(out) >= maxCapabilityCount {
			break
		}
	}
	return out
}

func formatISO8601(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}

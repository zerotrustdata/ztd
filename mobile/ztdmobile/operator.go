// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package ztdmobile

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/security"
	"github.com/zerotrustdata/ztd/internal/services/logging"
)

// Config holds gomobile-compatible configuration for starting a mobile
// outbound ztd Operator. All fields are primitive types or []byte for clean
// Kotlin/Swift bindings.
type Config struct {
	// GatewayEndpoint is the remote Gateway host or host:port (no scheme).
	GatewayEndpoint string
	// GatewayHTTPSPort overrides the Gateway HTTPS/mTLS port (0 uses default).
	GatewayHTTPSPort int
	// DeviceLinkKey authenticates bootstrap enrollment with the Gateway.
	DeviceLinkKey string
	// TrustBundlePEM optionally pins the Gateway CA bundle in memory.
	TrustBundlePEM []byte

	// RuntimeDir is the private app directory that holds .ztd/ runtime state
	// (SQLite LFEA DB, Git ledger, sealed secrets, scratch files).
	RuntimeDir string
	// WorkspaceDir is the isolated user workspace directory that governed
	// workspace file tools are strictly confined to. Must be distinct from
	// RuntimeDir and LlamaCppModelRoot.
	WorkspaceDir string

	// DeviceID is a stable app-scoped device identifier (required so distinct
	// mobile devices never collide on system_fingerprint).
	DeviceID string
	// DeviceName is the human-readable device hostname/label (e.g. Build.MODEL).
	DeviceName string

	// EnableData enables the workspace-confined data capability.
	EnableData bool
	// EnableInference enables the inference capability using llama.cpp.
	EnableInference bool

	// LlamaCppManaged supervises a bundled loopback llama-server binary
	// (e.g. nativeLibraryDir/libllama_server.so) when true.
	LlamaCppManaged bool
	// LlamaCppEndpoint points to an external loopback llama-server when
	// LlamaCppManaged is false.
	LlamaCppEndpoint string
	// LlamaCppServerBin is the absolute path to the bundled llama-server binary
	// when LlamaCppManaged is true.
	LlamaCppServerBin string
	// LlamaCppModelRoot is the directory holding local GGUF weights (must sit
	// outside RuntimeDir/.ztd per INV-OP-STOR-04).
	LlamaCppModelRoot string
	// LlamaCppPort selects the loopback port for managed llama-server (0 uses default).
	LlamaCppPort int
	// LlamaCppCtxSize sets --ctx-size when > 0.
	LlamaCppCtxSize int
	// LlamaCppGPULayers sets --n-gpu-layers ("auto", "all", or non-negative integer).
	LlamaCppGPULayers string
	// LlamaCppParallel sets --parallel when > 0.
	LlamaCppParallel int
	// LlamaCppModelsMax sets --models-max when > 0.
	LlamaCppModelsMax int
	// LlamaCppKeepAlive sets keep-alive ("-1" resident or "0" unload after request).
	LlamaCppKeepAlive string

	// HeartbeatIntervalMs overrides the Operator heartbeat interval in ms (0 uses default).
	HeartbeatIntervalMs int
	// LogLevel selects log verbosity ("debug", "info", "warn", "error").
	LogLevel string
	// AppVersion optionally stamps the mobile host version into Operator metadata.
	AppVersion string
}

// LocalModelInfo describes one discovered GGUF file in LlamaCppModelRoot.
type LocalModelInfo struct {
	Name      string `json:"name"`
	RelPath   string `json:"rel_path"`
	SizeBytes int64  `json:"size_bytes"`
}

// AuditEventSummary carries safe metadata for one local LFEA event record
// (never raw execution content, per INV-STOR-LOG-01).
type AuditEventSummary struct {
	ID          int64  `json:"id"`
	Timestamp   string `json:"timestamp"`
	Type        string `json:"type"`
	ExecutionID string `json:"execution_id,omitempty"`
	ExitCode    int    `json:"exit_code"`
	DurationMs  int64  `json:"duration_ms"`
}

// AuditSummary is the read-only local evidence snapshot rendered by mobile UIs.
type AuditSummary struct {
	OperatorID   string              `json:"operator_id"`
	SessionID    string              `json:"session_id"`
	ChainSeq     int64               `json:"chain_seq"`
	ChainHash    string              `json:"chain_hash"`
	RecentEvents []AuditEventSummary `json:"recent_events"`
}

// Operator manages one embedded outbound ztd Operator lifecycle inside a mobile
// application process.
type Operator struct {
	cfg      Config
	keyring  *keyringBridgeAdapter
	listener EventListener

	mu                   sync.RWMutex
	starting             bool
	startCancel          context.CancelFunc
	startDone            chan struct{}
	runtime              *serve.OperatorRuntime
	state                string
	operatorID           string
	sessionID            string
	actuatorPublicKeyHex string
	cancelWatch          context.CancelFunc
	watchDone            chan struct{}
	stopDone             chan struct{}
	auditWG              sync.WaitGroup
}

// NewOperator validates cfg and keyring and constructs a stopped mobile Operator.
// Call Start to enroll with the remote Gateway and begin serving governed work.
func NewOperator(cfg *Config, keyring KeyringBridge, listener EventListener) (*Operator, error) {
	if cfg == nil {
		return nil, fmt.Errorf("ztdmobile: config: %w", constants.ErrMissingRequiredField)
	}
	kr, err := newKeyringBridgeAdapter(keyring)
	if err != nil {
		return nil, err
	}
	normalized, err := validateAndNormalizeConfig(*cfg)
	if err != nil {
		return nil, err
	}
	return &Operator{
		cfg:      normalized,
		keyring:  kr,
		listener: listener,
		state:    string(serve.OperatorLifecycleStopped),
	}, nil
}

func validateAndNormalizeConfig(cfg Config) (Config, error) {
	cfg.GatewayEndpoint = strings.TrimSpace(cfg.GatewayEndpoint)
	if cfg.GatewayEndpoint == "" {
		return Config{}, fmt.Errorf("ztdmobile: gateway endpoint: %w", constants.ErrEndpointRequired)
	}
	cfg.DeviceLinkKey = strings.TrimSpace(cfg.DeviceLinkKey)
	if cfg.DeviceLinkKey == "" {
		return Config{}, fmt.Errorf("ztdmobile: device link key: %w", constants.ErrDeviceLinkKeyRequired)
	}
	cfg.DeviceID = strings.TrimSpace(cfg.DeviceID)
	if cfg.DeviceID == "" {
		return Config{}, fmt.Errorf("ztdmobile: %w", constants.ErrMobileDeviceIDRequired)
	}
	cfg.RuntimeDir = strings.TrimSpace(cfg.RuntimeDir)
	if cfg.RuntimeDir == "" {
		return Config{}, fmt.Errorf("ztdmobile: runtime dir: %w", constants.ErrMissingRequiredField)
	}
	cfg.WorkspaceDir = strings.TrimSpace(cfg.WorkspaceDir)
	if cfg.WorkspaceDir == "" {
		return Config{}, fmt.Errorf("ztdmobile: workspace dir: %w", constants.ErrMissingRequiredField)
	}

	absRuntime, err := filepath.Abs(cfg.RuntimeDir)
	if err != nil {
		return Config{}, fmt.Errorf("ztdmobile: resolve runtime dir: %w", err)
	}
	absWorkspace, err := filepath.Abs(cfg.WorkspaceDir)
	if err != nil {
		return Config{}, fmt.Errorf("ztdmobile: resolve workspace dir: %w", err)
	}
	if pathsOverlap(absRuntime, absWorkspace) {
		return Config{}, fmt.Errorf("ztdmobile: runtime dir and workspace dir must not overlap: %w", constants.ErrValidationFailed)
	}
	cfg.RuntimeDir = absRuntime
	cfg.WorkspaceDir = absWorkspace

	if !cfg.EnableData && !cfg.EnableInference {
		return Config{}, fmt.Errorf("ztdmobile: enable at least one capability (data or inference): %w", constants.ErrOperatorCapabilityInvalid)
	}
	if cfg.EnableInference {
		cfg.LlamaCppModelRoot = strings.TrimSpace(cfg.LlamaCppModelRoot)
		cfg.LlamaCppEndpoint = strings.TrimSpace(cfg.LlamaCppEndpoint)
		cfg.LlamaCppServerBin = strings.TrimSpace(cfg.LlamaCppServerBin)
		if !cfg.LlamaCppManaged {
			if cfg.LlamaCppEndpoint == "" {
				return Config{}, fmt.Errorf("ztdmobile: inference requires llama.cpp managed mode or loopback endpoint: %w", constants.ErrMissingRequiredField)
			}
			if err := validateLoopbackLlamaEndpoint(cfg.LlamaCppEndpoint); err != nil {
				return Config{}, err
			}
		}
		if cfg.LlamaCppModelRoot == "" {
			return Config{}, fmt.Errorf("ztdmobile: %w", constants.ErrInferenceLlamaCppModelRootRequired)
		}
		absModelRoot, err := filepath.Abs(cfg.LlamaCppModelRoot)
		if err != nil {
			return Config{}, fmt.Errorf("ztdmobile: resolve model root: %w", err)
		}
		if pathsOverlap(absModelRoot, absRuntime) || pathsOverlap(absModelRoot, absWorkspace) {
			return Config{}, fmt.Errorf("ztdmobile: model root must not overlap runtime or workspace dir: %w", constants.ErrValidationFailed)
		}
		cfg.LlamaCppModelRoot = absModelRoot
	}
	if cfg.HeartbeatIntervalMs < 0 {
		return Config{}, fmt.Errorf("ztdmobile: heartbeat interval must be non-negative: %w", constants.ErrValidationFailed)
	}
	if _, err := parseMobileLogLevel(cfg.LogLevel); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func validateLoopbackLlamaEndpoint(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("ztdmobile: invalid llama.cpp endpoint: %w: %w", constants.ErrValidationFailed, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("ztdmobile: llama.cpp endpoint must use http or https: %w", constants.ErrValidationFailed)
	}
	if u.User != nil {
		return fmt.Errorf("ztdmobile: llama.cpp endpoint must not contain credentials: %w", constants.ErrValidationFailed)
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return fmt.Errorf("ztdmobile: llama.cpp endpoint host required: %w", constants.ErrValidationFailed)
	}
	if host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return fmt.Errorf("ztdmobile: llama.cpp endpoint must be loopback (127.0.0.1, ::1, or localhost): %w", constants.ErrValidationFailed)
		}
	}
	return nil
}

func pathsOverlap(a, b string) bool {
	ra, errA := security.ResolveExistingPath(a)
	if errA != nil {
		ra = filepath.Clean(a)
	}
	rb, errB := security.ResolveExistingPath(b)
	if errB != nil {
		rb = filepath.Clean(b)
	}
	if ra == rb {
		return true
	}
	return isPathWithin(ra, rb) || isPathWithin(rb, ra)
}

func isPathWithin(base, candidate string) bool {
	rel, err := filepath.Rel(base, candidate)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (o *Operator) capabilities() constants.OperatorCapabilities {
	var caps constants.OperatorCapabilities
	if o.cfg.EnableData {
		caps = append(caps, constants.OperatorCapabilityData)
	}
	if o.cfg.EnableInference {
		caps = append(caps, constants.OperatorCapabilityInference)
	}
	return caps.Canonical()
}

func (o *Operator) buildServeOptions() serve.ServeOperatorOptions {
	var heartbeat time.Duration
	if o.cfg.HeartbeatIntervalMs > 0 {
		heartbeat = time.Duration(o.cfg.HeartbeatIntervalMs) * time.Millisecond
	}
	keepAlive := strings.TrimSpace(o.cfg.LlamaCppKeepAlive)
	if o.cfg.EnableInference && keepAlive == "" {
		// Default mobile inference to unload models after each request to
		// preserve device RAM unless the caller explicitly pins resident (-1).
		keepAlive = constants.InferenceUnloadKeepAlive
	}
	var tuning config.LlamaCppTuning
	if o.cfg.LlamaCppManaged {
		tuning = config.LlamaCppTuning{
			CtxSize:   o.cfg.LlamaCppCtxSize,
			GPULayers: strings.TrimSpace(o.cfg.LlamaCppGPULayers),
			Parallel:  o.cfg.LlamaCppParallel,
			ModelsMax: o.cfg.LlamaCppModelsMax,
		}
	}
	return serve.ServeOperatorOptions{
		OperatorCapabilities:       o.capabilities(),
		ExecutionProfile:           constants.OperatorExecutionProfileWorkspaceOnly,
		LogLevel:                   o.cfg.LogLevel,
		Endpoint:                   o.cfg.GatewayEndpoint,
		HTTPSPort:                  o.cfg.GatewayHTTPSPort,
		DeviceLinkKey:              o.cfg.DeviceLinkKey,
		TrustBundlePEM:             append([]byte(nil), o.cfg.TrustBundlePEM...),
		WorkingDir:                 o.cfg.WorkspaceDir,
		RuntimeBaseDir:             o.cfg.RuntimeDir,
		DeviceID:                   o.cfg.DeviceID,
		Hostname:                   strings.TrimSpace(o.cfg.DeviceName),
		HeartbeatInterval:          heartbeat,
		Keyring:                    o.keyring,
		InferenceLlamaCppEndpoint:  o.cfg.LlamaCppEndpoint,
		InferenceLlamaCppModelRoot: o.cfg.LlamaCppModelRoot,
		InferenceLlamaCppManaged:   o.cfg.LlamaCppManaged,
		InferenceLlamaCppServerBin: o.cfg.LlamaCppServerBin,
		InferenceLlamaCppPort:      o.cfg.LlamaCppPort,
		InferenceLlamaCppTuning:    tuning,
		InferenceKeepAlive:         keepAlive,
	}
}

// Start creates the isolated runtime/workspace directories if needed, enrolls
// with the remote Gateway, and begins serving governed actions.
func (o *Operator) Start() error {
	for {
		o.mu.Lock()
		if o.stopDone != nil {
			stopDone := o.stopDone
			o.mu.Unlock()
			<-stopDone
			continue
		}
		if o.starting || o.runtime != nil {
			o.mu.Unlock()
			return constants.ErrGatewayAlreadyRunning
		}
		startCtx, startCancel := context.WithCancel(context.Background())
		startDone := make(chan struct{})
		o.starting = true
		o.startCancel = startCancel
		o.startDone = startDone
		o.mu.Unlock()

		return o.startWithContext(startCtx, startCancel, startDone)
	}
}

func (o *Operator) startWithContext(startCtx context.Context, startCancel context.CancelFunc, startDone chan struct{}) error {
	defer func() {
		o.mu.Lock()
		o.starting = false
		o.startCancel = nil
		o.startDone = nil
		o.mu.Unlock()
		close(startDone)
	}()

	for _, dir := range []string{o.cfg.RuntimeDir, o.cfg.WorkspaceDir} {
		if err := os.MkdirAll(dir, constants.PermDirPrivate); err != nil {
			startCancel()
			return fmt.Errorf("ztdmobile: create directory: %w", err)
		}
	}
	if o.cfg.EnableInference && o.cfg.LlamaCppModelRoot != "" {
		if err := os.MkdirAll(o.cfg.LlamaCppModelRoot, constants.PermDirPrivate); err != nil {
			startCancel()
			return fmt.Errorf("ztdmobile: create model root: %w", err)
		}
	}

	logger, err := newMobileLogger(o.cfg.LogLevel, o.listener)
	if err != nil {
		startCancel()
		return err
	}

	version := strings.TrimSpace(o.cfg.AppVersion)
	if version == "" {
		version = "mobile"
	}

	rt, err := serve.StartOperator(startCtx, o.buildServeOptions(), serve.VersionInfo{
		Version: version,
		BuildID: "ztdmobile",
	}, serve.OperatorRuntimeDeps{
		Logger:           logger,
		ClientIdentity:   certs.NewClientIdentity(tls.Certificate{}),
		OnLifecycleEvent: o.handleLifecycleEvent,
	})
	if err != nil {
		startCancel()
		return err
	}

	watchCtx, watchCancel := context.WithCancel(context.Background())
	watchDone := make(chan struct{})

	o.mu.Lock()
	if startCtx.Err() != nil {
		o.mu.Unlock()
		watchCancel()
		startCancel()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), time.Duration(constants.ShutdownTimeout)*time.Second)
		defer shutdownCancel()
		_ = rt.Stop(shutdownCtx)
		return startCtx.Err()
	}
	o.runtime = rt
	o.operatorID = rt.OperatorID()
	o.sessionID = rt.SessionID()
	o.actuatorPublicKeyHex = rt.ActuatorPublicKeyHex()
	o.cancelWatch = func() {
		watchCancel()
		startCancel()
	}
	o.watchDone = watchDone
	o.mu.Unlock()

	go func() {
		defer close(watchDone)
		select {
		case startErr := <-rt.Failed():
			o.teardownRuntime(rt, serve.OperatorLifecycleFailed, logging.ErrorKindValue(startErr))
		case <-rt.Done():
			o.teardownRuntime(rt, serve.OperatorLifecycleStopped, "")
		case <-watchCtx.Done():
		}
	}()

	return nil
}

// teardownRuntime detaches rt when it exits asynchronously (remote shutdown or
// fatal runtime failure), waits for in-flight AuditSummaryJSON reads, closes
// local resources, and emits the terminal lifecycle event.
func (o *Operator) teardownRuntime(rt *serve.OperatorRuntime, terminalState serve.OperatorLifecycleState, detail string) {
	o.mu.Lock()
	if o.runtime != rt {
		o.mu.Unlock()
		return
	}
	stopDone := make(chan struct{})
	cancel := o.cancelWatch
	o.runtime = nil
	o.cancelWatch = nil
	o.watchDone = nil
	o.stopDone = stopDone
	o.mu.Unlock()

	defer func() {
		o.mu.Lock()
		if o.stopDone == stopDone {
			o.stopDone = nil
		}
		o.mu.Unlock()
		close(stopDone)
	}()

	if cancel != nil {
		cancel()
	}
	o.auditWG.Wait()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), time.Duration(constants.ShutdownTimeout)*time.Second)
	defer shutdownCancel()
	_ = rt.Stop(shutdownCtx)

	o.handleLifecycleEvent(serve.OperatorLifecycleEvent{
		State:      terminalState,
		OperatorID: rt.OperatorID(),
		SessionID:  rt.SessionID(),
		Detail:     detail,
	})
}

// Stop gracefully drains in-flight governed transactions, stops the managed
// llama-server (if any), closes local LFEA storage, and releases the runtime lock.
func (o *Operator) Stop() error {
	for {
		o.mu.Lock()
		if o.stopDone != nil {
			stopDone := o.stopDone
			o.mu.Unlock()
			<-stopDone
			continue
		}
		if o.starting {
			cancelStart := o.startCancel
			startDone := o.startDone
			o.mu.Unlock()
			if cancelStart != nil {
				cancelStart()
			}
			if startDone != nil {
				<-startDone
			}
			continue
		}
		rt := o.runtime
		cancel := o.cancelWatch
		watchDone := o.watchDone
		if rt == nil {
			o.mu.Unlock()
			return nil
		}
		stopDone := make(chan struct{})
		o.runtime = nil
		o.cancelWatch = nil
		o.watchDone = nil
		o.stopDone = stopDone
		o.mu.Unlock()

		defer func() {
			o.mu.Lock()
			if o.stopDone == stopDone {
				o.stopDone = nil
			}
			o.mu.Unlock()
			close(stopDone)
		}()

		if cancel != nil {
			cancel()
		}
		o.auditWG.Wait()

		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), time.Duration(constants.ShutdownTimeout)*time.Second)
		defer shutdownCancel()

		err := rt.Stop(shutdownCtx)
		if watchDone != nil {
			<-watchDone
		}
		return err
	}
}

func (o *Operator) handleLifecycleEvent(ev serve.OperatorLifecycleEvent) {
	o.mu.Lock()
	o.state = string(ev.State)
	if ev.OperatorID != "" {
		o.operatorID = ev.OperatorID
	}
	if ev.SessionID != "" {
		o.sessionID = ev.SessionID
	}
	listener := o.listener
	o.mu.Unlock()

	if listener != nil {
		listener.OnStateChange(string(ev.State), ev.OperatorID, ev.SessionID, ev.Detail)
	}
}

// State returns the latest lifecycle state string (e.g. "stopped", "enrolling",
// "connecting", "active", "reconnecting", "failed").
func (o *Operator) State() string {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.state
}

// OperatorID returns the enrolled Operator ID, or empty before enrollment.
func (o *Operator) OperatorID() string {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.operatorID
}

// SessionID returns the active Operator session ID, or empty before enrollment.
func (o *Operator) SessionID() string {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.sessionID
}

// ActuatorPublicKeyHex returns the enrolled ML-DSA-65 Actuator public key in hex.
func (o *Operator) ActuatorPublicKeyHex() string {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.actuatorPublicKeyHex
}

// WorkspaceDir returns the canonical workspace directory path.
func (o *Operator) WorkspaceDir() string {
	return o.cfg.WorkspaceDir
}

// ListLocalModelsJSON discovers .gguf weight files under LlamaCppModelRoot and
// encodes them as a JSON array of LocalModelInfo objects.
func (o *Operator) ListLocalModelsJSON() (string, error) {
	root := strings.TrimSpace(o.cfg.LlamaCppModelRoot)
	if root == "" {
		return "[]", nil
	}
	var modelsList []LocalModelInfo
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if !strings.EqualFold(filepath.Ext(d.Name()), ".gguf") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			rel = d.Name()
		}
		modelsList = append(modelsList, LocalModelInfo{
			Name:      strings.TrimSuffix(d.Name(), filepath.Ext(d.Name())),
			RelPath:   filepath.ToSlash(rel),
			SizeBytes: info.Size(),
		})
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("ztdmobile: list local models: %w", err)
	}
	sort.Slice(modelsList, func(i, j int) bool {
		return modelsList[i].RelPath < modelsList[j].RelPath
	})
	if modelsList == nil {
		modelsList = []LocalModelInfo{}
	}
	raw, err := json.Marshal(modelsList)
	if err != nil {
		return "", fmt.Errorf("ztdmobile: marshal local models: %w", err)
	}
	return string(raw), nil
}

// AuditSummaryJSON returns a JSON-encoded AuditSummary containing local LFEA
// audit chain head and safe metadata for up to maxEvents recent events.
func (o *Operator) AuditSummaryJSON(maxEvents int) (string, error) {
	o.mu.RLock()
	rt := o.runtime
	opID := o.operatorID
	sessID := o.sessionID
	if rt == nil || rt.LocalEventsStore() == nil {
		o.mu.RUnlock()
		return "", constants.ErrServiceUnavailable
	}
	o.auditWG.Add(1)
	o.mu.RUnlock()
	defer o.auditWG.Done()

	if maxEvents <= 0 {
		maxEvents = 25
	}
	if maxEvents > 200 {
		maxEvents = 200
	}

	store := rt.LocalEventsStore()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	chainSeq, chainHash, err := store.GetAuditChainHead(ctx)
	if err != nil {
		return "", fmt.Errorf("ztdmobile: audit chain head: %w", err)
	}
	events, err := store.ListEvents(sessID, maxEvents, 0)
	if err != nil {
		return "", fmt.Errorf("ztdmobile: list local events: %w", err)
	}

	recent := make([]AuditEventSummary, 0, len(events))
	for _, ev := range events {
		if ev == nil {
			continue
		}
		recent = append(recent, AuditEventSummary{
			ID:          ev.ID,
			Timestamp:   ev.Timestamp.UTC().Format(time.RFC3339),
			Type:        string(ev.Type),
			ExecutionID: ev.ExecutionID,
			ExitCode:    ev.CommandExitCode,
			DurationMs:  ev.ExecutionDurationMs,
		})
	}
	summary := AuditSummary{
		OperatorID:   opID,
		SessionID:    sessID,
		ChainSeq:     chainSeq,
		ChainHash:    chainHash,
		RecentEvents: recent,
	}
	raw, err := json.Marshal(summary)
	if err != nil {
		return "", fmt.Errorf("ztdmobile: marshal audit summary: %w", err)
	}
	return string(raw), nil
}

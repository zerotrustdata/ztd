// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const (
	// DefaultProxyAppName is the platform-enrolled ztd application identity
	// used to call Gateway /api/v1/inference/* endpoints over ML-DSA-65 mTLS.
	DefaultProxyAppName = "ztd-exchange"

	// MaxChatRequestBytes bounds inbound /v1/inference/chat JSON bodies.
	MaxChatRequestBytes = 256 * 1024

	// MaxRevokeRequestBytes bounds inbound /v1/rentals/revoke JSON bodies.
	MaxRevokeRequestBytes = 16 * 1024

	// MaxLinkKeyRequestBytes bounds inbound /v1/link-keys JSON bodies.
	MaxLinkKeyRequestBytes = 16 * 1024

	// DefaultLinkKeyTTLSeconds defaults freshly minted Exchange link keys to 5 minutes.
	DefaultLinkKeyTTLSeconds = 300

	// DefaultInferenceTimeout caps a single forwarded chat completion.
	DefaultInferenceTimeout = 5 * time.Minute

	maxInferenceResponseBytes = 4 * 1024 * 1024
	bodyReadTimeout           = 15 * time.Second
)

var (
	safeModelsDirPattern   = regexp.MustCompile(`^(?:~/)?[A-Za-z0-9._/][A-Za-z0-9._/-]{0,255}$`)
	safeCLIEndpointPattern = regexp.MustCompile(`^(?:[A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?|\[[0-9A-Fa-f:]+\])(?::[0-9]{1,5})?$`)
)

// ProxyHealthResponse is returned by GET /health.
type ProxyHealthResponse struct {
	OK              bool   `json:"ok"`
	AppEnrolled     bool   `json:"app_enrolled"`
	LinkKeysEnabled bool   `json:"link_keys_enabled"`
	GatewayEndpoint string `json:"gateway_endpoint"`
}

// ChatProxyMessage is a single conversation turn in POST /v1/inference/chat.
type ChatProxyMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatProxyRequest matches the Exchange → Bridge inference forwarding contract.
type ChatProxyRequest struct {
	RentalID          string             `json:"rental_id"`
	ProviderAttemptID string             `json:"provider_attempt_id"`
	OperatorID        string             `json:"operator_id"`
	OperatorSessionID string             `json:"operator_session_id"`
	Model             string             `json:"model"`
	Messages          []ChatProxyMessage `json:"messages"`
	Temperature       *float32           `json:"temperature,omitempty"`
	MaxTokens         *int32             `json:"max_tokens,omitempty"`
	Stream            bool               `json:"stream,omitempty"`
}

// ChatProxyUsage reports token counts returned by the executing Operator.
type ChatProxyUsage struct {
	PromptTokens     int32 `json:"prompt_tokens"`
	CompletionTokens int32 `json:"completion_tokens"`
	TotalTokens      int32 `json:"total_tokens"`
}

// ChatProxyReceipt surfaces the verified L5 EventReceipt metadata for buyers.
type ChatProxyReceipt struct {
	TransactionID     string `json:"transaction_id"`
	OperatorID        string `json:"operator_id"`
	OperatorSessionID string `json:"operator_session_id"`
	OutputHash        string `json:"output_hash"`
	Verified          bool   `json:"verified"`
}

// ChatProxyResponse is the 200 OK JSON body returned by POST /v1/inference/chat.
type ChatProxyResponse struct {
	RentalID          string           `json:"rental_id"`
	ProviderAttemptID string           `json:"provider_attempt_id"`
	Model             string           `json:"model"`
	Content           string           `json:"content"`
	FinishReason      string           `json:"finish_reason"`
	Usage             ChatProxyUsage   `json:"usage"`
	LatencyMS         int64            `json:"latency_ms"`
	Receipt           ChatProxyReceipt `json:"receipt"`
}

// RevokeRentalRequest is accepted by POST /v1/rentals/revoke.
type RevokeRentalRequest struct {
	RentalID string `json:"rental_id"`
	Reason   string `json:"reason,omitempty"`
}

// RevokeRentalResponse is returned by POST /v1/rentals/revoke.
type RevokeRentalResponse struct {
	Revoked          bool `json:"revoked"`
	CanceledInFlight int  `json:"canceled_in_flight"`
}

// ProxyErrorResponse is returned on any non-200 response from the proxy.
type ProxyErrorResponse struct {
	Error     string `json:"error"`
	Code      string `json:"code"`
	Retryable bool   `json:"retryable"`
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

// LinkKeyProxyRequest is accepted by POST /v1/link-keys from the Exchange backend.
type LinkKeyProxyRequest struct {
	ExternalBindingID string   `json:"external_binding_id,omitempty"`
	Capabilities      []string `json:"capabilities,omitempty"`
	TTLSeconds        int      `json:"ttl_seconds,omitempty"`
	Engine            string   `json:"engine,omitempty"`
	ModelsDir         string   `json:"models_dir,omitempty"`
}

// LinkKeyProxyResponse is returned by POST /v1/link-keys with the freshly
// minted one-time Device Link Key and a ready-to-paste `ztd operator start`
// command using the standard `--link-key` flow.
type LinkKeyProxyResponse struct {
	KeyID             string    `json:"key_id"`
	LinkKey           string    `json:"link_key"`
	Endpoint          string    `json:"endpoint"`
	Capabilities      []string  `json:"capabilities"`
	ExternalBindingID string    `json:"external_binding_id,omitempty"`
	ExpiresAt         time.Time `json:"expires_at"`
	TTLSeconds        int       `json:"ttl_seconds"`
	RootCAFingerprint string    `json:"root_ca_fingerprint"`
	Command           string    `json:"command"`
}

// InferenceDispatcher abstracts POST /api/v1/inference/dispatch for testing.
type InferenceDispatcher interface {
	Dispatch(ctx context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error)
}

// LinkKeyMinter abstracts Gateway POST /api/v1/auth/device-link-keys for testing.
type LinkKeyMinter interface {
	MintDeviceLinkKey(ctx context.Context, req models.DeviceLinkKeyCreateRequest) (*models.DeviceLinkKeyCreateResponse, error)
}

// AppInferenceDispatcher calls Gateway POST /api/v1/inference/dispatch using an
// enrolled platform application mTLS identity (`ztd auth enroll app <name>`).
type AppInferenceDispatcher struct {
	baseURL    string
	httpClient *http.Client
}

// NewAppInferenceDispatcher loads the enrolled app certificate for appName and
// builds a post-quantum TLS 1.3 mTLS client targeting cfg.OperatorPublicURL().
func NewAppInferenceDispatcher(fileSvc fs.RuntimeFileService, cfg *config.Config, appName string, timeout time.Duration) (*AppInferenceDispatcher, error) {
	if strings.TrimSpace(appName) == "" {
		appName = DefaultProxyAppName
	}
	if timeout <= 0 {
		timeout = DefaultInferenceTimeout
	}
	if _, err := auth.LoadAppIdentity(fileSvc, cfg, appName); err != nil {
		return nil, fmt.Errorf("load app identity %q (enroll with './ztd auth enroll app %s'): %w", appName, appName, err)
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

// Dispatch posts an InferenceDispatchRequest as canonical protojson over app
// mTLS and decodes either InferenceDispatchResponse or InferenceDispatchFailure.
func (d *AppInferenceDispatcher) Dispatch(ctx context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
	body, err := protojson.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal inference dispatch request: %w", err)
	}
	url := d.baseURL + constants.APIPaths.InferenceDispatch
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create inference dispatch request: %w", err)
	}
	httpReq.Header.Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)

	resp, err := d.httpClient.Do(httpReq)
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

// InferenceProxyConfig configures the server-to-server Exchange proxy.
type InferenceProxyConfig struct {
	Secret          string
	GatewayEndpoint string
	AppEnrolled     bool
	LinkKeyMinter   LinkKeyMinter
	Logger          *slog.Logger
	Now             func() time.Time
}

// InferenceProxy serves GET /health, POST /v1/link-keys, POST /v1/inference/chat,
// and POST /v1/rentals/revoke for the Exchange backend.
type InferenceProxy struct {
	dispatcher      InferenceDispatcher
	linkKeyMinter   LinkKeyMinter
	secret          []byte
	gatewayEndpoint string
	cliEndpoint     string
	appEnrolled     bool
	logger          *slog.Logger
	now             func() time.Time

	nextID   atomic.Uint64
	mu       sync.Mutex
	inFlight map[string]map[uint64]context.CancelFunc
}

// NewInferenceProxy constructs an authenticated HTTP handler for the proxy.
func NewInferenceProxy(dispatcher InferenceDispatcher, cfg InferenceProxyConfig) (*InferenceProxy, error) {
	secret := strings.TrimSpace(cfg.Secret)
	if secret == "" {
		return nil, errors.New("GATEWAY_BRIDGE_SECRET is required to enable the inference proxy")
	}
	cliEndpoint, err := formatCLIEndpointArg(cfg.GatewayEndpoint)
	if err != nil {
		return nil, fmt.Errorf("invalid gateway endpoint: %w", err)
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &InferenceProxy{
		dispatcher:      dispatcher,
		linkKeyMinter:   cfg.LinkKeyMinter,
		secret:          []byte(secret),
		gatewayEndpoint: strings.TrimSpace(cfg.GatewayEndpoint),
		cliEndpoint:     cliEndpoint,
		appEnrolled:     cfg.AppEnrolled,
		logger:          cfg.Logger,
		now:             cfg.Now,
		inFlight:        make(map[string]map[uint64]context.CancelFunc),
	}, nil
}

// Handler returns the http.Handler serving all proxy endpoints.
func (p *InferenceProxy) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", p.withAuth(p.handleHealth))
	mux.HandleFunc("/v1/link-keys", p.withAuth(p.handleCreateLinkKey))
	mux.HandleFunc("/v1/inference/chat", p.withAuth(p.handleChat))
	mux.HandleFunc("/v1/rentals/revoke", p.withAuth(p.handleRevoke))
	return mux
}

func (p *InferenceProxy) handleCreateLinkKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeProxyError(w, http.StatusMethodNotAllowed, "INVALID_REQUEST", "Method not allowed", false)
		return
	}
	if !hasJSONContentType(r) {
		writeProxyError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json", false)
		return
	}
	if p.linkKeyMinter == nil {
		writeProxyError(w, http.StatusServiceUnavailable, "BRIDGE_UNAVAILABLE", "Gateway owner link-key minting is not enabled", false)
		return
	}
	var req LinkKeyProxyRequest
	if err := decodeStrictJSONWithDeadline(w, r.Body, MaxLinkKeyRequestBytes, &req); err != nil {
		writeProxyError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error(), false)
		return
	}

	caps, err := parseExchangeLinkKeyCapabilities(req.Capabilities)
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error(), false)
		return
	}

	ttl := req.TTLSeconds
	if ttl == 0 {
		ttl = DefaultLinkKeyTTLSeconds
	}
	if ttl < int(constants.DeviceLinkKeyMinTTL/time.Second) || ttl > int(constants.DeviceLinkKeyMaxTTL/time.Second) {
		writeProxyError(w, http.StatusBadRequest, "INVALID_REQUEST", "ttl_seconds must be between 1 and 300", false)
		return
	}

	engine := strings.ToLower(strings.TrimSpace(req.Engine))
	if engine == "" && caps.Has(constants.OperatorCapabilityInference) {
		engine = string(constants.InferenceProviderZTDEngine)
	}
	switch engine {
	case "", string(constants.InferenceProviderZTDEngine), string(constants.InferenceProviderOllama), string(constants.InferenceProviderLlamaCpp):
	default:
		writeProxyError(w, http.StatusBadRequest, "INVALID_REQUEST", fmt.Sprintf("unsupported engine %q (expected ztd-engine, ollama, or llamacpp)", engine), false)
		return
	}

	modelsDir := strings.TrimSpace(req.ModelsDir)
	if modelsDir == "" && (engine == string(constants.InferenceProviderZTDEngine) || engine == string(constants.InferenceProviderLlamaCpp)) {
		modelsDir = "~/models"
	}
	if !isSafeModelsDir(modelsDir) {
		writeProxyError(w, http.StatusBadRequest, "INVALID_REQUEST", "models_dir contains unsupported characters or path traversal", false)
		return
	}

	bindingID := strings.TrimSpace(req.ExternalBindingID)
	createReq := models.DeviceLinkKeyCreateRequest{
		TTLSeconds: ttl,
		Count:      1,
		DeviceLinkKeyScope: models.DeviceLinkKeyScope{
			AllowedComponentKind: models.PlatformComponentOperator,
			AllowedCapabilities:  caps,
			ExternalBindingID:    bindingID,
		},
	}

	resp, err := p.linkKeyMinter.MintDeviceLinkKey(r.Context(), createReq)
	if err != nil {
		p.logger.Warn("device link key mint failed",
			"external_binding_id", bindingID,
			"capabilities", caps.String(),
			"error", err)
		writeProxyError(w, http.StatusBadGateway, "LINK_KEY_MINT_FAILED", "Gateway failed to mint device link key", true)
		return
	}

	linkKey := strings.TrimSpace(resp.Key)
	keyID := strings.TrimSpace(resp.KeyID)
	if linkKey == "" && len(resp.Keys) > 0 {
		linkKey = strings.TrimSpace(resp.Keys[0].LinkKey)
		keyID = strings.TrimSpace(resp.Keys[0].KeyID)
	}
	if linkKey == "" {
		writeProxyError(w, http.StatusBadGateway, "LINK_KEY_MINT_FAILED", "Gateway returned empty device link key", true)
		return
	}

	endpointArg := p.cliEndpoint
	command := buildOperatorStartCommand(endpointArg, caps, linkKey, engine, modelsDir)
	capStrings := make([]string, 0, len(caps))
	for _, c := range caps {
		capStrings = append(capStrings, string(c))
	}

	p.logger.Info("minted one-time device link key for operator",
		"key_id", keyID,
		"external_binding_id", bindingID,
		"capabilities", caps.String(),
		"expires_at", resp.ExpiresAt.Format(time.RFC3339))

	writeProxyJSON(w, http.StatusCreated, LinkKeyProxyResponse{
		KeyID:             keyID,
		LinkKey:           linkKey,
		Endpoint:          endpointArg,
		Capabilities:      capStrings,
		ExternalBindingID: bindingID,
		ExpiresAt:         resp.ExpiresAt,
		TTLSeconds:        resp.TTLSeconds,
		RootCAFingerprint: resp.RootCAFingerprint,
		Command:           command,
	})
}

func parseExchangeLinkKeyCapabilities(raw []string) (constants.OperatorCapabilities, error) {
	if len(raw) == 0 {
		return constants.OperatorCapabilities{constants.OperatorCapabilityInference}, nil
	}
	var parsed constants.OperatorCapabilities
	if err := parsed.Set(strings.Join(raw, ",")); err != nil {
		return nil, fmt.Errorf("invalid capabilities: %w", err)
	}
	for _, c := range parsed {
		switch c {
		case constants.OperatorCapabilityInference, constants.OperatorCapabilityProvenance, constants.OperatorCapabilityObserver:
		default:
			return nil, fmt.Errorf("capability %q is not permitted via Exchange link-key minting", c)
		}
	}
	return parsed, nil
}

func isSafeModelsDir(dir string) bool {
	if dir == "" {
		return true
	}
	if strings.Contains(dir, "..") {
		return false
	}
	return safeModelsDirPattern.MatchString(dir)
}

func formatCLIEndpointArg(gatewayEndpoint string) (string, error) {
	trimmed := strings.TrimSpace(gatewayEndpoint)
	if trimmed == "" {
		return "enroll.opendevops.ai", nil
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return "", fmt.Errorf("endpoint %q must not contain whitespace", trimmed)
	}
	var candidate string
	if strings.Contains(trimmed, "://") {
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed.Hostname() == "" {
			return "", fmt.Errorf("invalid endpoint URL %q", trimmed)
		}
		if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
			return "", fmt.Errorf("endpoint URL %q must not include userinfo, path, query, or fragment", trimmed)
		}
		port := parsed.Port()
		if port == "" || port == fmt.Sprintf("%d", constants.Ports.OperatorHttps) {
			candidate = parsed.Hostname()
			if strings.Contains(candidate, ":") {
				candidate = "[" + candidate + "]"
			}
		} else {
			candidate = parsed.Host
		}
	} else {
		candidate = strings.TrimSuffix(trimmed, fmt.Sprintf(":%d", constants.Ports.OperatorHttps))
	}
	if !safeCLIEndpointPattern.MatchString(candidate) {
		return "", fmt.Errorf("endpoint %q contains invalid characters", trimmed)
	}
	return candidate, nil
}

func buildOperatorStartCommand(endpoint string, caps constants.OperatorCapabilities, linkKey, engine, modelsDir string) string {
	parts := []string{
		"ztd", "operator", "start",
		"-e", endpoint,
		"--capabilities", caps.String(),
		"--link-key", linkKey,
	}
	if caps.Has(constants.OperatorCapabilityInference) {
		switch engine {
		case string(constants.InferenceProviderZTDEngine):
			parts = append(parts, "--inference-engine", "--inference-llamacpp-model-root", modelsDir)
		case string(constants.InferenceProviderLlamaCpp):
			parts = append(parts, "--inference-llamacpp-managed", "--inference-llamacpp-model-root", modelsDir)
		case string(constants.InferenceProviderOllama), "":
			// Ollama is the default external provider; no extra flags needed.
		}
	}
	return strings.Join(parts, " ")
}

func (p *InferenceProxy) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		presented := r.Header.Get(HeaderBridgeSecret)
		if subtle.ConstantTimeCompare([]byte(presented), p.secret) != 1 {
			writeProxyError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", false)
			return
		}
		next(w, r)
	}
}

func (p *InferenceProxy) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeProxyError(w, http.StatusMethodNotAllowed, "INVALID_REQUEST", "Method not allowed", false)
		return
	}
	writeProxyJSON(w, http.StatusOK, ProxyHealthResponse{
		OK:              p.dispatcher != nil && p.appEnrolled,
		AppEnrolled:     p.appEnrolled,
		LinkKeysEnabled: p.linkKeyMinter != nil,
		GatewayEndpoint: p.gatewayEndpoint,
	})
}

func (p *InferenceProxy) handleChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeProxyError(w, http.StatusMethodNotAllowed, "INVALID_REQUEST", "Method not allowed", false)
		return
	}
	if !hasJSONContentType(r) {
		writeProxyError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json", false)
		return
	}
	if p.dispatcher == nil || !p.appEnrolled {
		writeProxyError(w, http.StatusServiceUnavailable, "OPERATOR_OFFLINE", "Inference bridge app identity is not enrolled", false)
		return
	}

	var req ChatProxyRequest
	if err := decodeStrictJSONWithDeadline(w, r.Body, MaxChatRequestBytes, &req); err != nil {
		writeProxyError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error(), false)
		return
	}
	if req.Stream {
		writeProxyError(w, http.StatusBadRequest, "INVALID_REQUEST", "Streaming is not yet enabled; send stream: false", false)
		return
	}

	// Normalize identifiers upfront so in-flight registration matches handleRevoke.
	req.RentalID = strings.TrimSpace(req.RentalID)
	req.ProviderAttemptID = strings.TrimSpace(req.ProviderAttemptID)
	req.OperatorID = strings.TrimSpace(req.OperatorID)
	req.OperatorSessionID = strings.TrimSpace(req.OperatorSessionID)
	req.Model = strings.TrimSpace(req.Model)

	protoReq, err := buildInferenceDispatchRequest(req)
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error(), false)
		return
	}

	callCtx, cancel := context.WithCancel(r.Context())
	token := p.registerInFlight(req.RentalID, cancel)
	defer func() {
		p.unregisterInFlight(req.RentalID, token)
		cancel()
	}()

	started := p.now()
	resp, err := p.dispatcher.Dispatch(callCtx, protoReq)
	latencyMS := p.now().Sub(started).Milliseconds()
	if latencyMS < 0 {
		latencyMS = 0
	}
	if err != nil {
		status, code, msg, retryable := classifyProxyDispatchError(callCtx, err)
		p.logger.Warn("inference proxy dispatch failed",
			"rental_id", req.RentalID,
			"provider_attempt_id", req.ProviderAttemptID,
			"operator_session_id", req.OperatorSessionID,
			"model", req.Model,
			"http_status", status,
			"code", code,
			"latency_ms", latencyMS,
			"error", err)
		writeProxyError(w, status, code, msg, retryable)
		return
	}

	result := resp.GetResult()
	receipt := resp.GetReceipt()
	content := extractAssistantText(result.GetParts())
	modelServed := result.GetModel()
	if modelServed == "" {
		modelServed = req.Model
	}
	opID := req.OperatorID
	opSessionID := req.OperatorSessionID
	txID := resp.GetTransactionId()
	if txID == "" {
		txID = receipt.GetTransactionId()
	}

	p.logger.Info("inference proxy dispatch completed",
		"rental_id", req.RentalID,
		"provider_attempt_id", req.ProviderAttemptID,
		"operator_session_id", opSessionID,
		"model", modelServed,
		"transaction_id", txID,
		"total_tokens", result.GetTotalTokens(),
		"latency_ms", latencyMS)

	writeProxyJSON(w, http.StatusOK, ChatProxyResponse{
		RentalID:          req.RentalID,
		ProviderAttemptID: req.ProviderAttemptID,
		Model:             modelServed,
		Content:           content,
		FinishReason:      result.GetFinishReason(),
		Usage: ChatProxyUsage{
			PromptTokens:     result.GetPromptTokens(),
			CompletionTokens: result.GetCompletionTokens(),
			TotalTokens:      result.GetTotalTokens(),
		},
		LatencyMS: latencyMS,
		Receipt: ChatProxyReceipt{
			TransactionID:     txID,
			OperatorID:        opID,
			OperatorSessionID: opSessionID,
			OutputHash:        result.GetOutputHash(),
			Verified:          isVerifiedReceipt(txID, receipt),
		},
	})
}

func (p *InferenceProxy) handleRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeProxyError(w, http.StatusMethodNotAllowed, "INVALID_REQUEST", "Method not allowed", false)
		return
	}
	if !hasJSONContentType(r) {
		writeProxyError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json", false)
		return
	}
	var req RevokeRentalRequest
	if err := decodeStrictJSONWithDeadline(w, r.Body, MaxRevokeRequestBytes, &req); err != nil {
		writeProxyError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error(), false)
		return
	}
	rentalID := strings.TrimSpace(req.RentalID)
	if rentalID == "" {
		writeProxyError(w, http.StatusBadRequest, "INVALID_REQUEST", "rental_id is required", false)
		return
	}

	canceled := p.cancelRental(rentalID)
	p.logger.Info("rental revoked on inference proxy",
		"rental_id", rentalID,
		"reason", strings.TrimSpace(req.Reason),
		"canceled_in_flight", canceled)

	writeProxyJSON(w, http.StatusOK, RevokeRentalResponse{
		Revoked:          true,
		CanceledInFlight: canceled,
	})
}

func (p *InferenceProxy) registerInFlight(rentalID string, cancel context.CancelFunc) uint64 {
	id := p.nextID.Add(1)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inFlight[rentalID] == nil {
		p.inFlight[rentalID] = make(map[uint64]context.CancelFunc)
	}
	p.inFlight[rentalID][id] = cancel
	return id
}

func (p *InferenceProxy) unregisterInFlight(rentalID string, id uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if m := p.inFlight[rentalID]; m != nil {
		delete(m, id)
		if len(m) == 0 {
			delete(p.inFlight, rentalID)
		}
	}
}

func (p *InferenceProxy) cancelRental(rentalID string) int {
	p.mu.Lock()
	cancels := p.inFlight[rentalID]
	delete(p.inFlight, rentalID)
	p.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
	return len(cancels)
}

func buildInferenceDispatchRequest(req ChatProxyRequest) (*operatorv1.InferenceDispatchRequest, error) {
	rentalID := strings.TrimSpace(req.RentalID)
	attemptID := strings.TrimSpace(req.ProviderAttemptID)
	opID := strings.TrimSpace(req.OperatorID)
	sessionID := strings.TrimSpace(req.OperatorSessionID)
	model := strings.TrimSpace(req.Model)

	switch {
	case rentalID == "":
		return nil, errors.New("rental_id is required")
	case attemptID == "":
		return nil, errors.New("provider_attempt_id is required")
	case opID == "":
		return nil, errors.New("operator_id is required")
	case sessionID == "":
		return nil, errors.New("operator_session_id is required")
	case model == "":
		return nil, errors.New("model is required")
	case len(req.Messages) == 0:
		return nil, errors.New("messages must not be empty")
	}

	protoMsgs := make([]*operatorv1.InferenceMessage, 0, len(req.Messages))
	for i, m := range req.Messages {
		role, ok := mapChatRole(m.Role)
		if !ok {
			return nil, fmt.Errorf("messages[%d].role %q must be system, user, or assistant", i, m.Role)
		}
		if strings.TrimSpace(m.Content) == "" {
			return nil, fmt.Errorf("messages[%d].content must not be empty", i)
		}
		protoMsgs = append(protoMsgs, &operatorv1.InferenceMessage{
			Role: role,
			Parts: []*operatorv1.InferenceMessagePart{
				{Part: &operatorv1.InferenceMessagePart_Text{Text: m.Content}},
			},
		})
	}

	var temp float32
	if req.Temperature != nil {
		if *req.Temperature < 0 || *req.Temperature > 2 {
			return nil, errors.New("temperature must be between 0 and 2")
		}
		temp = *req.Temperature
	}

	var maxTokens int32
	if req.MaxTokens != nil {
		if *req.MaxTokens < 1 || *req.MaxTokens > 8192 {
			return nil, errors.New("max_tokens must be between 1 and 8192")
		}
		maxTokens = *req.MaxTokens
	}

	return &operatorv1.InferenceDispatchRequest{
		Role:                    operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
		Model:                   model,
		Temperature:             temp,
		MaxTokens:               maxTokens,
		RequestSchemaVersion:    constants.InferenceRequestSchemaVersion,
		TargetOperatorSessionId: sessionID,
		ProviderAttemptId:       attemptID,
		Messages:                protoMsgs,
		Stream:                  false,
	}, nil
}

func mapChatRole(role string) (operatorv1.InferenceMessageRole, bool) {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "system":
		return operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_SYSTEM, true
	case "user":
		return operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER, true
	case "assistant":
		return operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_ASSISTANT, true
	default:
		return operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_UNSPECIFIED, false
	}
}

func extractAssistantText(parts []*operatorv1.InferenceResponsePart) string {
	var b strings.Builder
	for _, part := range parts {
		if t, ok := part.GetPart().(*operatorv1.InferenceResponsePart_Text); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

func classifyProxyDispatchError(ctx context.Context, err error) (int, string, string, bool) {
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return http.StatusServiceUnavailable, "CANCELED", "Inference request was canceled", false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return http.StatusGatewayTimeout, "TIMEOUT", "Inference request timed out", true
	}

	var httpErr *DispatchHTTPError
	if errors.As(err, &httpErr) {
		switch httpErr.Code {
		case operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_OPERATOR_NOT_FOUND,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_OPERATOR_NOT_CAPABLE,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_NO_DELIVERY,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_BACKEND_UNAVAILABLE,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_BACKEND_NOT_REGISTERED:
			return http.StatusServiceUnavailable, "OPERATOR_OFFLINE", "Target operator is offline or unavailable", false
		case operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_BACKEND_TRANSIENT:
			return http.StatusServiceUnavailable, "OPERATOR_OFFLINE", "Inference backend temporarily unavailable", true
		case operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_MODEL_NOT_FOUND,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_MODEL_REF_INVALID:
			return http.StatusNotFound, "MODEL_NOT_FOUND", "Requested model is not available on this operator", false
		case operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_CONTEXT_OVERFLOW:
			return http.StatusUnprocessableEntity, "CONTEXT_OVERFLOW", "Prompt exceeds the model context window", false
		case operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_GOVERNANCE_REJECTED,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_MODEL_OVERRIDE_DENIED:
			return http.StatusForbidden, "GOVERNANCE_REJECTED", "Request was rejected by ztd governance policy", false
		case operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_CANCELED,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_CALLER_DISCONNECTED:
			return http.StatusServiceUnavailable, "CANCELED", "Inference request was canceled", false
		case operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_RESULT_TIMEOUT,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_BACKEND_TIMEOUT,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_OUTCOME_UNKNOWN:
			return http.StatusGatewayTimeout, "TIMEOUT", "Inference request timed out", true
		case operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_MESSAGES_REQUIRED,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_MESSAGE_INVALID,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_GENERATION_OPTIONS_INVALID,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_JSON_INVALID:
			return http.StatusBadRequest, "INVALID_REQUEST", "Invalid inference request parameters", false
		default:
			if httpErr.Status == http.StatusUnauthorized || httpErr.Status == http.StatusForbidden {
				return http.StatusServiceUnavailable, "INTERNAL", "Bridge application identity rejected by Gateway", false
			}
			return http.StatusServiceUnavailable, "INTERNAL", "Gateway inference dispatch failed", false
		}
	}

	return http.StatusServiceUnavailable, "INTERNAL", "Unable to reach ztd Gateway", true
}

func isVerifiedReceipt(txID string, receipt *operatorv1.EventReceipt) bool {
	return receipt != nil &&
		txID != "" &&
		receipt.GetTransactionId() == txID &&
		strings.TrimSpace(receipt.GetSignature()) != "" &&
		receipt.GetStatus() == operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED
}

func hasJSONContentType(r *http.Request) bool {
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	if ct == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return false
	}
	return strings.EqualFold(mediaType, "application/json")
}

func decodeStrictJSONWithDeadline(w http.ResponseWriter, r io.Reader, maxBytes int64, dst any) error {
	if r == nil {
		return errors.New("request body is empty")
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(bodyReadTimeout))
	defer func() { _ = rc.SetReadDeadline(time.Time{}) }()

	body, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return errors.New("failed to read request body")
	}
	if int64(len(body)) > maxBytes {
		return fmt.Errorf("request body exceeds %d-byte limit", maxBytes)
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return errors.New("request body is empty")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errors.New("invalid JSON request body")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

func writeProxyJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeProxyError(w http.ResponseWriter, status int, code, msg string, retryable bool) {
	writeProxyJSON(w, status, ProxyErrorResponse{
		Error:     msg,
		Code:      code,
		Retryable: retryable,
	})
}

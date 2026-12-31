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
	"net/http"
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

	// MaxInviteRequestBytes bounds inbound /v1/invites JSON bodies.
	MaxInviteRequestBytes = 16 * 1024

	// DefaultInviteTTLSeconds defaults freshly minted Exchange invites to 5 minutes.
	DefaultInviteTTLSeconds = 300

	// DefaultInferenceTimeout caps a single forwarded chat completion.
	DefaultInferenceTimeout = 5 * time.Minute
)

// ProxyHealthResponse is returned by GET /health.
type ProxyHealthResponse struct {
	OK              bool   `json:"ok"`
	AppEnrolled     bool   `json:"app_enrolled"`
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

// InviteProxyRequest is accepted by POST /v1/invites from the Exchange backend.
type InviteProxyRequest struct {
	ExternalBindingID string `json:"external_binding_id"`
	TTLSeconds        int    `json:"ttl_seconds,omitempty"`
	AutoApprove       *bool  `json:"auto_approve,omitempty"`
	Endpoint          string `json:"endpoint,omitempty"`
	Port              int    `json:"port,omitempty"`
}

// InferenceDispatcher abstracts POST /api/v1/inference/dispatch for testing.
type InferenceDispatcher interface {
	Dispatch(ctx context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error)
}

// InviteMinter abstracts POST /api/v1/inference/invites for testing.
type InviteMinter interface {
	MintInferenceInvite(ctx context.Context, req models.InferenceInviteCreateRequest) (*models.InferenceInviteCreateResponse, error)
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

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, fmt.Errorf("read inference dispatch response: %w", err)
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

// MintInferenceInvite calls Gateway POST /api/v1/inference/invites over app mTLS.
func (d *AppInferenceDispatcher) MintInferenceInvite(ctx context.Context, req models.InferenceInviteCreateRequest) (*models.InferenceInviteCreateResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal inference invite request: %w", err)
	}
	targetURL := d.baseURL + constants.APIPaths.InferenceInvites
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create inference invite request: %w", err)
	}
	httpReq.Header.Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)

	resp, err := d.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return nil, fmt.Errorf("read inference invite response: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("gateway inference invite HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	var out models.InferenceInviteCreateResponse
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, fmt.Errorf("decode inference invite response: %w", err)
	}
	return &out, nil
}

// ListInferenceOperators calls Gateway GET /api/v1/inference/operators over app mTLS.
func (d *AppInferenceDispatcher) ListInferenceOperators(ctx context.Context) ([]*operatorv1.OperatorDocument, error) {
	targetURL := d.baseURL + constants.APIPaths.InferenceOperators
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create inference operators request: %w", err)
	}
	resp, err := d.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, fmt.Errorf("read inference operators response: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("gateway inference operators HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	var slotResp models.OperatorSlotResponse
	if err := json.Unmarshal(respBody, &slotResp); err != nil {
		return nil, fmt.Errorf("decode inference operators response: %w", err)
	}
	return slotResp.Operators, nil
}

// InferenceProxyConfig configures the server-to-server Exchange inference proxy.
type InferenceProxyConfig struct {
	Secret          string
	GatewayEndpoint string
	AppEnrolled     bool
	InviteMinter    InviteMinter
	Logger          *slog.Logger
	Now             func() time.Time
}

// InferenceProxy serves GET /health, POST /v1/invites, POST /v1/inference/chat,
// and POST /v1/rentals/revoke for the Exchange backend.
type InferenceProxy struct {
	dispatcher      InferenceDispatcher
	inviteMinter    InviteMinter
	secret          []byte
	gatewayEndpoint string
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
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	minter := cfg.InviteMinter
	if minter == nil {
		if m, ok := dispatcher.(InviteMinter); ok {
			minter = m
		}
	}
	return &InferenceProxy{
		dispatcher:      dispatcher,
		inviteMinter:    minter,
		secret:          []byte(secret),
		gatewayEndpoint: cfg.GatewayEndpoint,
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
	mux.HandleFunc("/v1/invites", p.withAuth(p.handleCreateInvite))
	mux.HandleFunc("/v1/inference/chat", p.withAuth(p.handleChat))
	mux.HandleFunc("/v1/rentals/revoke", p.withAuth(p.handleRevoke))
	return mux
}

func (p *InferenceProxy) handleCreateInvite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeProxyError(w, http.StatusMethodNotAllowed, "INVALID_REQUEST", "Method not allowed", false)
		return
	}
	if p.inviteMinter == nil || !p.appEnrolled {
		writeProxyError(w, http.StatusServiceUnavailable, "BRIDGE_UNAVAILABLE", "Inference bridge app identity is not enrolled", false)
		return
	}
	var req InviteProxyRequest
	if err := decodeStrictJSON(r.Body, MaxInviteRequestBytes, &req); err != nil {
		writeProxyError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error(), false)
		return
	}
	if strings.TrimSpace(req.ExternalBindingID) == "" {
		writeProxyError(w, http.StatusBadRequest, "INVALID_REQUEST", "external_binding_id is required", false)
		return
	}
	ttl := req.TTLSeconds
	if ttl <= 0 {
		ttl = DefaultInviteTTLSeconds
	}
	autoApprove := true
	if req.AutoApprove != nil {
		autoApprove = *req.AutoApprove
	}
	resp, err := p.inviteMinter.MintInferenceInvite(r.Context(), models.InferenceInviteCreateRequest{
		ExternalBindingID: strings.TrimSpace(req.ExternalBindingID),
		TTLSeconds:        ttl,
		AutoApprove:       autoApprove,
		Endpoint:          strings.TrimSpace(req.Endpoint),
		Port:              req.Port,
	})
	if err != nil {
		p.logger.Warn("inference invite mint failed",
			"external_binding_id", req.ExternalBindingID,
			"error", err)
		writeProxyError(w, http.StatusBadGateway, "INVITE_MINT_FAILED", err.Error(), true)
		return
	}
	p.logger.Info("minted inference-only operator invite",
		"key_id", resp.KeyID,
		"external_binding_id", resp.ExternalBindingID,
		"auto_approve", resp.AutoApprove,
		"expires_at", resp.ExpiresAt.Format(time.RFC3339))
	writeProxyJSON(w, http.StatusCreated, resp)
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
		GatewayEndpoint: p.gatewayEndpoint,
	})
}

func (p *InferenceProxy) handleChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeProxyError(w, http.StatusMethodNotAllowed, "INVALID_REQUEST", "Method not allowed", false)
		return
	}
	if p.dispatcher == nil || !p.appEnrolled {
		writeProxyError(w, http.StatusServiceUnavailable, "OPERATOR_OFFLINE", "Inference bridge app identity is not enrolled", false)
		return
	}

	var req ChatProxyRequest
	if err := decodeStrictJSON(r.Body, MaxChatRequestBytes, &req); err != nil {
		writeProxyError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error(), false)
		return
	}
	if req.Stream {
		writeProxyError(w, http.StatusBadRequest, "INVALID_REQUEST", "Streaming is not yet enabled; send stream: false", false)
		return
	}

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
	opID := strings.TrimSpace(req.OperatorID)
	opSessionID := strings.TrimSpace(req.OperatorSessionID)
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
			Verified:          txID != "" && receipt != nil && receipt.GetSignature() != "",
		},
	})
}

func (p *InferenceProxy) handleRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeProxyError(w, http.StatusMethodNotAllowed, "INVALID_REQUEST", "Method not allowed", false)
		return
	}
	var req RevokeRentalRequest
	if err := decodeStrictJSON(r.Body, MaxRevokeRequestBytes, &req); err != nil {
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
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_MODEL_OVERRIDE_DENIED,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_OPERATOR_NOT_CAPABLE:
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
				return http.StatusBadGateway, "INTERNAL", "Bridge application identity rejected by Gateway", false
			}
			return http.StatusBadGateway, "INTERNAL", "Gateway inference dispatch failed", false
		}
	}

	return http.StatusBadGateway, "INTERNAL", "Unable to reach ztd Gateway", true
}

func decodeStrictJSON(r io.Reader, maxBytes int64, dst any) error {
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

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/uuid"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const (
	DefaultAppName             = "ztd-exchange"
	DefaultInferenceTimeout    = 2 * time.Minute
	DefaultLinkKeyTTLSeconds   = 300
	MaxCreateListingBytes      = 16 * 1024
	MaxChatRequestBytes        = 64 * 1024
	MaxChatMaxTokens           = 512
	DefaultChatMaxTokens       = 256
	DefaultMaxRateLimitBuckets = 10000
	HeaderOwnerToken           = "X-Exchange-Owner-Token"
	bodyReadTimeout            = 15 * time.Second
)

var (
	safeModelsDirPattern   = regexp.MustCompile(`^(?:~/)?[A-Za-z0-9._/][A-Za-z0-9._/-]{0,255}$`)
	safeModelNamePattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)
	safeCLIEndpointPattern = regexp.MustCompile(`^(?:[A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?|\[[0-9A-Fa-f:]+\])(?::[0-9]{1,5})?$`)
)

// ServerConfig wires ExchangeServer dependencies and policy limits.
type ServerConfig struct {
	PublicEndpoint   string
	ProviderPasscode string
	AppEnrolled      bool
	Logger           *slog.Logger
	Now              func() time.Time
	LinkKeyRate      RateLimitConfig
	ChatRate         RateLimitConfig
}

// RateLimitConfig configures a per-IP fixed-window token bucket.
type RateLimitConfig struct {
	Requests   int
	Window     time.Duration
	MaxBuckets int
}

// ExchangeServer serves the first-party opendevops.ai/api/exchange/* API.
type ExchangeServer struct {
	store            *Store
	control          GatewayControl
	dispatcher       InferenceDispatcher
	live             *LiveState
	publicEndpoint   string
	providerPasscode []byte
	appEnrolled      bool
	logger           *slog.Logger
	now              func() time.Time
	linkKeyLimiter   *ipRateLimiter
	chatLimiter      *ipRateLimiter
}

// NewExchangeServer constructs an ExchangeServer with explicit dependencies.
func NewExchangeServer(store *Store, control GatewayControl, dispatcher InferenceDispatcher, live *LiveState, cfg ServerConfig) *ExchangeServer {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.LinkKeyRate.Requests <= 0 {
		cfg.LinkKeyRate = RateLimitConfig{Requests: 10, Window: time.Minute}
	}
	if cfg.ChatRate.Requests <= 0 {
		cfg.ChatRate = RateLimitConfig{Requests: 20, Window: time.Minute}
	}
	endpoint, err := formatCLIEndpointArg(cfg.PublicEndpoint)
	if err != nil {
		cfg.Logger.Error("invalid public endpoint; falling back to default", "endpoint", cfg.PublicEndpoint, "error", err)
		endpoint = "enroll.opendevops.ai"
	}
	return &ExchangeServer{
		store:            store,
		control:          control,
		dispatcher:       dispatcher,
		live:             live,
		publicEndpoint:   endpoint,
		providerPasscode: []byte(strings.TrimSpace(cfg.ProviderPasscode)),
		appEnrolled:      cfg.AppEnrolled,
		logger:           cfg.Logger,
		now:              cfg.Now,
		linkKeyLimiter:   newIPRateLimiter(cfg.LinkKeyRate, cfg.Now),
		chatLimiter:      newIPRateLimiter(cfg.ChatRate, cfg.Now),
	}
}

// Handler returns the http.Handler mounted at /api/exchange/*.
func (s *ExchangeServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/exchange/health", s.handleHealth)
	mux.HandleFunc("/api/exchange/listings", s.handleListings)
	mux.HandleFunc("/api/exchange/listings/", s.handleListingByID)
	mux.HandleFunc("/api/exchange/chat", s.handleChat)
	return mux
}

// HealthResponse is returned by GET /api/exchange/health.
type HealthResponse struct {
	OK               bool   `json:"ok"`
	GatewayConnected bool   `json:"gateway_connected"`
	AppEnrolled      bool   `json:"app_enrolled"`
	PasscodeRequired bool   `json:"passcode_required"`
	GatewayEndpoint  string `json:"gateway_endpoint"`
	OnlineOperators  int    `json:"online_operators"`
	ListingsCount    int    `json:"listings_count"`
}

// ListingView enriches a persisted ListingRecord with real-time Gateway state.
type ListingView struct {
	ListingRecord
	State    string        `json:"state"` // online | pending_approval | waiting | stale | offline | stopped
	Pending  *PendingView  `json:"pending,omitempty"`
	Operator *OperatorView `json:"operator,omitempty"`
}

// ListingsResponse is returned by GET /api/exchange/listings.
type ListingsResponse struct {
	GatewayEndpoint  string        `json:"gateway_endpoint"`
	PasscodeRequired bool          `json:"passcode_required"`
	SyncedAt         string        `json:"synced_at,omitempty"`
	Listings         []ListingView `json:"listings"`
}

// CreateListingRequest is accepted by POST /api/exchange/listings.
type CreateListingRequest struct {
	Name         string   `json:"name"`
	Model        string   `json:"model"`
	Capabilities []string `json:"capabilities,omitempty"`
	Engine       string   `json:"engine,omitempty"`
	ModelsDir    string   `json:"models_dir,omitempty"`
	Passcode     string   `json:"passcode,omitempty"`
}

// RegenerateLinkKeyRequest is accepted by POST /api/exchange/listings/{id}/link-key.
type RegenerateLinkKeyRequest struct {
	Passcode string `json:"passcode,omitempty"`
}

// LinkKeyCommandResponse is returned when creating a listing or regenerating its link-key.
type LinkKeyCommandResponse struct {
	Listing           ListingView `json:"listing"`
	KeyID             string      `json:"key_id"`
	LinkKey           string      `json:"link_key"`
	OwnerToken        string      `json:"owner_token,omitempty"`
	Endpoint          string      `json:"endpoint"`
	ExpiresAt         time.Time   `json:"expires_at"`
	TTLSeconds        int         `json:"ttl_seconds"`
	RootCAFingerprint string      `json:"root_ca_fingerprint"`
	Command           string      `json:"command"`
}

// ChatMessage represents a chat turn in POST /api/exchange/chat.
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatRequest is accepted by POST /api/exchange/chat.
type ChatRequest struct {
	ListingID   string        `json:"listing_id"`
	Messages    []ChatMessage `json:"messages"`
	Temperature *float32      `json:"temperature,omitempty"`
	MaxTokens   *int32        `json:"max_tokens,omitempty"`
}

// ChatUsage reports token usage from the executing Operator.
type ChatUsage struct {
	PromptTokens     int32 `json:"prompt_tokens"`
	CompletionTokens int32 `json:"completion_tokens"`
	TotalTokens      int32 `json:"total_tokens"`
}

// ChatReceipt surfaces verified L5 EventReceipt metadata.
type ChatReceipt struct {
	TransactionID     string `json:"transaction_id"`
	OperatorID        string `json:"operator_id"`
	OperatorSessionID string `json:"operator_session_id"`
	OutputHash        string `json:"output_hash"`
	Verified          bool   `json:"verified"`
}

// ChatResponse is returned by POST /api/exchange/chat.
type ChatResponse struct {
	ListingID    string      `json:"listing_id"`
	Model        string      `json:"model"`
	Content      string      `json:"content"`
	FinishReason string      `json:"finish_reason"`
	Usage        ChatUsage   `json:"usage"`
	LatencyMS    int64       `json:"latency_ms"`
	Receipt      ChatReceipt `json:"receipt"`
}

// ErrorResponse is returned on non-2xx API responses.
type ErrorResponse struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

func (s *ExchangeServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Method not allowed")
		return
	}
	snap := s.live.Snapshot()
	listings, err := s.store.List(r.Context())
	if err != nil {
		s.logger.Error("health check failed to list listings", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, HealthResponse{
			OK:               false,
			GatewayConnected: snap.Connected,
			AppEnrolled:      s.appEnrolled,
			PasscodeRequired: len(s.providerPasscode) > 0,
			GatewayEndpoint:  s.publicEndpoint,
		})
		return
	}
	online := 0
	for _, rec := range listings {
		view := enrichListing(rec, snap)
		if view.State == "online" {
			online++
		}
	}
	writeJSON(w, http.StatusOK, HealthResponse{
		OK:               snap.Connected && s.appEnrolled,
		GatewayConnected: snap.Connected,
		AppEnrolled:      s.appEnrolled,
		PasscodeRequired: len(s.providerPasscode) > 0,
		GatewayEndpoint:  s.publicEndpoint,
		OnlineOperators:  online,
		ListingsCount:    len(listings),
	})
}

func (s *ExchangeServer) handleListings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		records, err := s.store.List(r.Context())
		if err != nil {
			s.logger.Error("list listings failed", "error", err)
			writeJSONError(w, http.StatusInternalServerError, "INTERNAL", "Failed to load listings")
			return
		}
		snap := s.live.Snapshot()
		views := make([]ListingView, 0, len(records))
		for _, rec := range records {
			views = append(views, enrichListing(rec, snap))
		}
		syncedAt := ""
		if !snap.SyncedAt.IsZero() {
			syncedAt = snap.SyncedAt.UTC().Format(time.RFC3339)
		}
		writeJSON(w, http.StatusOK, ListingsResponse{
			GatewayEndpoint:  s.publicEndpoint,
			PasscodeRequired: len(s.providerPasscode) > 0,
			SyncedAt:         syncedAt,
			Listings:         views,
		})

	case http.MethodPost:
		if !s.linkKeyLimiter.Allow(clientIP(r)) {
			writeJSONError(w, http.StatusTooManyRequests, "RATE_LIMITED", "Too many link-key requests; wait a minute and retry")
			return
		}
		if !hasJSONContentType(r) {
			writeJSONError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json")
			return
		}
		var req CreateListingRequest
		if err := decodeStrictJSONWithDeadline(w, r.Body, MaxCreateListingBytes, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
			return
		}
		if !s.checkPasscode(req.Passcode, r.Header.Get("X-Exchange-Passcode")) {
			writeJSONError(w, http.StatusUnauthorized, "PASSCODE_REQUIRED", "Valid provider passcode is required")
			return
		}

		name := strings.TrimSpace(req.Name)
		if name == "" || len(name) > 80 {
			writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", "name must be 1-80 characters")
			return
		}
		caps, err := parseExchangeCapabilities(req.Capabilities)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
			return
		}
		modelName := strings.TrimSpace(req.Model)
		if caps.Has(constants.OperatorCapabilityInference) {
			if modelName == "" || !safeModelNamePattern.MatchString(modelName) {
				writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", "model is required for inference listings (alphanumeric, . _ : / -)")
				return
			}
		} else if modelName != "" && !safeModelNamePattern.MatchString(modelName) {
			writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", "model contains invalid characters")
			return
		}

		engine := strings.ToLower(strings.TrimSpace(req.Engine))
		if engine == "" && caps.Has(constants.OperatorCapabilityInference) {
			engine = string(constants.InferenceProviderZTDEngine)
		}
		switch engine {
		case "", string(constants.InferenceProviderZTDEngine), string(constants.InferenceProviderOllama), string(constants.InferenceProviderLlamaCpp):
		default:
			writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", "engine must be ztd-engine, ollama, or llamacpp")
			return
		}

		modelsDir := strings.TrimSpace(req.ModelsDir)
		if modelsDir == "" && (engine == string(constants.InferenceProviderZTDEngine) || engine == string(constants.InferenceProviderLlamaCpp)) {
			modelsDir = "~/models"
		}
		if !isSafeModelsDir(modelsDir) {
			writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", "models_dir contains unsupported characters or path traversal")
			return
		}

		id, err := uuid.NewString()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "INTERNAL", "Failed to generate listing ID")
			return
		}
		ownerToken, ownerTokenHash, err := generateOwnerToken()
		if err != nil {
			s.logger.Error("generate owner token failed", "error", err)
			writeJSONError(w, http.StatusInternalServerError, "INTERNAL", "Failed to generate owner token")
			return
		}
		capStrings := make([]string, 0, len(caps))
		for _, c := range caps {
			capStrings = append(capStrings, string(c))
		}

		now := s.now().UTC()
		rec := ListingRecord{
			ID:             id,
			Name:           name,
			Model:          modelName,
			Capabilities:   capStrings,
			Engine:         engine,
			ModelsDir:      modelsDir,
			OwnerTokenHash: ownerTokenHash,
			Seeded:         false,
			CreatedAt:      now,
			UpdatedAt:      now,
		}

		// Mint the Device Link Key before inserting into SQLite so failed mints
		// never leave orphaned listing rows behind.
		resp, status, code, msg := s.mintLinkKeyForListing(r.Context(), rec)
		if status != http.StatusCreated {
			writeJSONError(w, status, code, msg)
			return
		}
		if err := s.store.Create(r.Context(), rec); err != nil {
			s.logger.Error("create listing failed", "error", err)
			writeJSONError(w, http.StatusInternalServerError, "INTERNAL", "Failed to save listing")
			return
		}
		resp.OwnerToken = ownerToken
		writeJSON(w, http.StatusCreated, resp)

	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Method not allowed")
	}
}

func (s *ExchangeServer) handleListingByID(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rest := strings.TrimPrefix(r.URL.Path, "/api/exchange/listings/")
	rest = strings.Trim(rest, "/")
	if rest == "" {
		writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "Listing not found")
		return
	}

	parts := strings.Split(rest, "/")
	listingID := parts[0]

	if len(parts) == 1 {
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Method not allowed")
			return
		}
		rec, err := s.store.Get(r.Context(), listingID)
		if errors.Is(err, ErrListingNotFound) {
			writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "Listing not found")
			return
		}
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "INTERNAL", "Failed to load listing")
			return
		}
		writeJSON(w, http.StatusOK, enrichListing(rec, s.live.Snapshot()))
		return
	}

	if len(parts) == 2 && parts[1] == "link-key" {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Method not allowed")
			return
		}
		if !s.linkKeyLimiter.Allow(clientIP(r)) {
			writeJSONError(w, http.StatusTooManyRequests, "RATE_LIMITED", "Too many link-key requests; wait a minute and retry")
			return
		}
		body, err := readBodyWithDeadline(w, r.Body, MaxCreateListingBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
			return
		}
		var req RegenerateLinkKeyRequest
		if len(bytes.TrimSpace(body)) > 0 {
			if !hasJSONContentType(r) {
				writeJSONError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json")
				return
			}
			if err := decodeStrictJSONBytes(body, &req); err != nil {
				writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
				return
			}
		} else if strings.TrimSpace(r.Header.Get("Content-Type")) != "" && !hasJSONContentType(r) {
			writeJSONError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json")
			return
		}
		if !s.checkPasscode(req.Passcode, r.Header.Get("X-Exchange-Passcode")) {
			writeJSONError(w, http.StatusUnauthorized, "PASSCODE_REQUIRED", "Valid provider passcode is required")
			return
		}
		rec, err := s.store.Get(r.Context(), listingID)
		if errors.Is(err, ErrListingNotFound) {
			writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "Listing not found")
			return
		}
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "INTERNAL", "Failed to load listing")
			return
		}
		if rec.Seeded || strings.TrimSpace(rec.OwnerTokenHash) == "" {
			writeJSONError(w, http.StatusForbidden, "FORBIDDEN", "Seeded or unmanaged listings cannot regenerate link keys")
			return
		}
		presentedToken := strings.TrimSpace(r.Header.Get(HeaderOwnerToken))
		if presentedToken == "" || subtle.ConstantTimeCompare([]byte(sha256Hex(presentedToken)), []byte(rec.OwnerTokenHash)) != 1 {
			writeJSONError(w, http.StatusForbidden, "FORBIDDEN", "Valid X-Exchange-Owner-Token header is required")
			return
		}
		resp, status, code, msg := s.mintLinkKeyForListing(r.Context(), rec)
		if status != http.StatusCreated {
			writeJSONError(w, status, code, msg)
			return
		}
		writeJSON(w, http.StatusCreated, resp)
		return
	}

	writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "Route not found")
}

func (s *ExchangeServer) mintLinkKeyForListing(ctx context.Context, rec ListingRecord) (LinkKeyCommandResponse, int, string, string) {
	caps, err := parseExchangeCapabilities(rec.Capabilities)
	if err != nil {
		return LinkKeyCommandResponse{}, http.StatusBadRequest, "INVALID_REQUEST", err.Error()
	}
	minted, err := s.control.MintDeviceLinkKey(ctx, models.DeviceLinkKeyCreateRequest{
		TTLSeconds: DefaultLinkKeyTTLSeconds,
		Count:      1,
		DeviceLinkKeyScope: models.DeviceLinkKeyScope{
			AllowedComponentKind: models.PlatformComponentOperator,
			AllowedCapabilities:  caps,
			ExternalBindingID:    rec.ID,
		},
	})
	if err != nil {
		s.logger.Warn("mint device link key failed", "listing_id", rec.ID, "error", err)
		return LinkKeyCommandResponse{}, http.StatusBadGateway, "LINK_KEY_MINT_FAILED", "Gateway failed to mint device link key"
	}

	linkKey := strings.TrimSpace(minted.Key)
	keyID := strings.TrimSpace(minted.KeyID)
	if linkKey == "" && len(minted.Keys) > 0 {
		linkKey = strings.TrimSpace(minted.Keys[0].LinkKey)
		keyID = strings.TrimSpace(minted.Keys[0].KeyID)
	}
	if linkKey == "" {
		return LinkKeyCommandResponse{}, http.StatusBadGateway, "LINK_KEY_MINT_FAILED", "Gateway returned empty device link key"
	}

	cmd := buildOperatorStartCommand(s.publicEndpoint, caps, linkKey, rec.Engine, rec.ModelsDir)
	s.logger.Info("minted one-time device link key",
		"listing_id", rec.ID,
		"key_id", keyID,
		"capabilities", caps.String(),
		"expires_at", minted.ExpiresAt.Format(time.RFC3339))

	return LinkKeyCommandResponse{
		Listing:           enrichListing(rec, s.live.Snapshot()),
		KeyID:             keyID,
		LinkKey:           linkKey,
		Endpoint:          s.publicEndpoint,
		ExpiresAt:         minted.ExpiresAt,
		TTLSeconds:        minted.TTLSeconds,
		RootCAFingerprint: minted.RootCAFingerprint,
		Command:           cmd,
	}, http.StatusCreated, "", ""
}

func (s *ExchangeServer) handleChat(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Method not allowed")
		return
	}
	if !s.chatLimiter.Allow(clientIP(r)) {
		writeJSONError(w, http.StatusTooManyRequests, "RATE_LIMITED", "Too many playground requests; wait a moment and retry")
		return
	}
	if !hasJSONContentType(r) {
		writeJSONError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json")
		return
	}
	if s.dispatcher == nil || !s.appEnrolled {
		writeJSONError(w, http.StatusServiceUnavailable, "DISPATCH_UNAVAILABLE", "Exchange inference dispatch is not configured")
		return
	}

	var req ChatRequest
	if err := decodeStrictJSONWithDeadline(w, r.Body, MaxChatRequestBytes, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
		return
	}
	listingID := strings.TrimSpace(req.ListingID)
	if listingID == "" {
		writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", "listing_id is required")
		return
	}
	if len(req.Messages) == 0 || len(req.Messages) > 20 {
		writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", "messages must contain 1-20 turns")
		return
	}

	rec, err := s.store.Get(r.Context(), listingID)
	if errors.Is(err, ErrListingNotFound) {
		writeJSONError(w, http.StatusNotFound, "NOT_FOUND", "Listing not found")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "INTERNAL", "Failed to load listing")
		return
	}

	view := enrichListing(rec, s.live.Snapshot())
	if view.State != "online" || view.Operator == nil || view.Operator.OperatorSessionID == "" {
		writeJSONError(w, http.StatusServiceUnavailable, "OPERATOR_OFFLINE", "Target Operator is not currently online")
		return
	}
	if !hasString(view.Operator.Capabilities, string(constants.OperatorCapabilityInference)) {
		writeJSONError(w, http.StatusBadRequest, "NOT_INFERENCE_CAPABLE", "Listing Operator does not advertise inference capability")
		return
	}
	if strings.TrimSpace(rec.Model) == "" {
		writeJSONError(w, http.StatusBadRequest, "MODEL_UNCONFIGURED", "Listing has no model configured")
		return
	}

	protoMsgs := make([]*operatorv1.InferenceMessage, 0, len(req.Messages))
	for i, m := range req.Messages {
		role, ok := mapChatRole(m.Role)
		if !ok {
			writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", fmt.Sprintf("messages[%d].role must be system, user, or assistant", i))
			return
		}
		if strings.TrimSpace(m.Content) == "" {
			writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", fmt.Sprintf("messages[%d].content must not be empty", i))
			return
		}
		protoMsgs = append(protoMsgs, &operatorv1.InferenceMessage{
			Role: role,
			Parts: []*operatorv1.InferenceMessagePart{
				{Part: &operatorv1.InferenceMessagePart_Text{Text: m.Content}},
			},
		})
	}

	var temp float32 = 0.2
	if req.Temperature != nil {
		if *req.Temperature < 0 || *req.Temperature > 2 {
			writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", "temperature must be between 0 and 2")
			return
		}
		temp = *req.Temperature
	}

	var maxTokens int32 = DefaultChatMaxTokens
	if req.MaxTokens != nil {
		if *req.MaxTokens < 1 || *req.MaxTokens > MaxChatMaxTokens {
			writeJSONError(w, http.StatusBadRequest, "INVALID_REQUEST", fmt.Sprintf("max_tokens must be between 1 and %d", MaxChatMaxTokens))
			return
		}
		maxTokens = *req.MaxTokens
	}

	attemptID, err := uuid.NewString()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "INTERNAL", "Failed to generate attempt ID")
		return
	}

	started := s.now()
	dispatchResp, err := s.dispatcher.Dispatch(r.Context(), &operatorv1.InferenceDispatchRequest{
		Role:                    operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
		Model:                   rec.Model,
		Temperature:             temp,
		MaxTokens:               maxTokens,
		RequestSchemaVersion:    constants.InferenceRequestSchemaVersion,
		TargetOperatorSessionId: view.Operator.OperatorSessionID,
		ProviderAttemptId:       "ex-" + attemptID,
		Messages:                protoMsgs,
		Stream:                  false,
	})
	latencyMS := s.now().Sub(started).Milliseconds()
	if latencyMS < 0 {
		latencyMS = 0
	}
	if err != nil {
		status, code, msg := classifyDispatchError(r.Context(), err)
		s.logger.Warn("exchange chat dispatch failed",
			"listing_id", listingID,
			"operator_id", view.Operator.OperatorID,
			"model", rec.Model,
			"http_status", status,
			"code", code,
			"error", err)
		writeJSONError(w, status, code, msg)
		return
	}

	result := dispatchResp.GetResult()
	receipt := dispatchResp.GetReceipt()
	txID := dispatchResp.GetTransactionId()
	if txID == "" {
		txID = receipt.GetTransactionId()
	}
	modelServed := result.GetModel()
	if modelServed == "" {
		modelServed = rec.Model
	}

	writeJSON(w, http.StatusOK, ChatResponse{
		ListingID:    listingID,
		Model:        modelServed,
		Content:      extractAssistantText(result.GetParts()),
		FinishReason: result.GetFinishReason(),
		Usage: ChatUsage{
			PromptTokens:     result.GetPromptTokens(),
			CompletionTokens: result.GetCompletionTokens(),
			TotalTokens:      result.GetTotalTokens(),
		},
		LatencyMS: latencyMS,
		Receipt: ChatReceipt{
			TransactionID:     txID,
			OperatorID:        view.Operator.OperatorID,
			OperatorSessionID: view.Operator.OperatorSessionID,
			OutputHash:        result.GetOutputHash(),
			Verified:          isVerifiedReceipt(txID, receipt),
		},
	})
}

func enrichListing(rec ListingRecord, snap GatewaySnapshot) ListingView {
	view := ListingView{
		ListingRecord: rec,
		State:         "waiting",
	}
	if pending, ok := snap.PendingByBinding[rec.ID]; ok {
		p := pending
		view.Pending = &p
		view.State = "pending_approval"
	}
	applyOperator := func(o OperatorView, updateID bool) {
		view.Operator = &o
		if updateID {
			view.OperatorID = o.OperatorID
		}
		if o.Status == "online" {
			view.State = "online"
			view.Pending = nil
		} else if view.Pending == nil {
			view.State = o.Status
		}
	}
	if op, ok := snap.OperatorByBinding[rec.ID]; ok {
		applyOperator(op, true)
		return view
	}
	if rec.OperatorID != "" {
		if op, ok := snap.OperatorByID[rec.OperatorID]; ok {
			applyOperator(op, false)
		}
	}
	return view
}

func (s *ExchangeServer) checkPasscode(bodyCode, headerCode string) bool {
	if len(s.providerPasscode) == 0 {
		return true
	}
	candidate := strings.TrimSpace(headerCode)
	if candidate == "" {
		candidate = strings.TrimSpace(bodyCode)
	}
	return subtle.ConstantTimeCompare([]byte(candidate), s.providerPasscode) == 1
}

func parseExchangeCapabilities(raw []string) (constants.OperatorCapabilities, error) {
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
			return nil, fmt.Errorf("capability %q is not permitted on Exchange", c)
		}
	}
	return parsed, nil
}

func isVerifiedReceipt(txID string, receipt *operatorv1.EventReceipt) bool {
	return receipt != nil &&
		txID != "" &&
		receipt.GetTransactionId() == txID &&
		strings.TrimSpace(receipt.GetSignature()) != "" &&
		receipt.GetStatus() == operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED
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

func generateOwnerToken() (rawHex, hashHex string, err error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", "", fmt.Errorf("read random owner token: %w", err)
	}
	rawHex = hex.EncodeToString(buf[:])
	return rawHex, sha256Hex(rawHex), nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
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

func isLoopbackOrUnspecifiedEndpoint(endpoint string) bool {
	host := strings.TrimSpace(endpoint)
	if host == "" {
		return false
	}
	if strings.Contains(host, "://") {
		if parsed, err := url.Parse(host); err == nil && parsed.Hostname() != "" {
			host = parsed.Hostname()
		}
	} else if splitHost, _, err := net.SplitHostPort(host); err == nil {
		host = splitHost
	} else {
		host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	}
	lowerHost := strings.TrimSuffix(strings.ToLower(host), ".")
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") {
		return true
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		return ip.IsLoopback() || ip.IsUnspecified()
	}
	return false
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
		}
	}
	return strings.Join(parts, " ")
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

func classifyDispatchError(ctx context.Context, err error) (int, string, string) {
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return http.StatusServiceUnavailable, "CANCELED", "Inference request was canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return http.StatusGatewayTimeout, "TIMEOUT", "Inference request timed out"
	}
	var httpErr *DispatchHTTPError
	if errors.As(err, &httpErr) {
		switch httpErr.Code {
		case operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_OPERATOR_NOT_FOUND,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_OPERATOR_NOT_CAPABLE,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_NO_DELIVERY,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_BACKEND_UNAVAILABLE,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_BACKEND_NOT_REGISTERED,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_BACKEND_TRANSIENT:
			return http.StatusServiceUnavailable, "OPERATOR_OFFLINE", "Target Operator is offline or unavailable"
		case operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_MODEL_NOT_FOUND,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_MODEL_REF_INVALID:
			return http.StatusNotFound, "MODEL_NOT_FOUND", "Requested model is not loaded on this Operator"
		case operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_CONTEXT_OVERFLOW:
			return http.StatusUnprocessableEntity, "CONTEXT_OVERFLOW", "Prompt exceeds the model context window"
		case operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_GOVERNANCE_REJECTED,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_MODEL_OVERRIDE_DENIED:
			return http.StatusForbidden, "GOVERNANCE_REJECTED", "Request was rejected by ztd governance policy"
		case operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_RESULT_TIMEOUT,
			operatorv1.InferenceDispatchFailureCode_INFERENCE_DISPATCH_FAILURE_CODE_BACKEND_TIMEOUT:
			return http.StatusGatewayTimeout, "TIMEOUT", "Inference request timed out"
		default:
			return http.StatusServiceUnavailable, "DISPATCH_FAILED", "Gateway inference dispatch failed"
		}
	}
	return http.StatusServiceUnavailable, "DISPATCH_FAILED", "Unable to reach ztd Gateway"
}

func hasString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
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

func readBodyWithDeadline(w http.ResponseWriter, r io.Reader, maxBytes int64) ([]byte, error) {
	if r == nil {
		return nil, nil
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(bodyReadTimeout))
	defer func() { _ = rc.SetReadDeadline(time.Time{}) }()

	body, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, errors.New("failed to read request body")
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("request body exceeds %d-byte limit", maxBytes)
	}
	return body, nil
}

func decodeStrictJSONWithDeadline(w http.ResponseWriter, r io.Reader, maxBytes int64, dst any) error {
	body, err := readBodyWithDeadline(w, r, maxBytes)
	if err != nil {
		return err
	}
	return decodeStrictJSONBytes(body, dst)
}

func decodeStrictJSONBytes(body []byte, dst any) error {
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

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, ErrorResponse{Error: msg, Code: code})
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		host = strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(r.RemoteAddr), "]"), "[")
	}
	remoteAddr, parseErr := netip.ParseAddr(host)
	if parseErr == nil {
		remoteAddr = remoteAddr.Unmap()
		if remoteAddr.IsLoopback() {
			if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
				parts := strings.Split(xff, ",")
				for i := len(parts) - 1; i >= 0; i-- {
					candidate := strings.TrimSpace(parts[i])
					if candidate == "" {
						continue
					}
					addr, err := netip.ParseAddr(candidate)
					if err != nil {
						// Stop walking on malformed proxy hop to prevent falling back to spoofed leftmost entries.
						break
					}
					addr = addr.Unmap()
					if addr.IsLoopback() {
						continue
					}
					return addr.String()
				}
				return remoteAddr.String()
			}
			if realIP := strings.TrimSpace(r.Header.Get("X-Real-IP")); realIP != "" {
				if addr, err := netip.ParseAddr(realIP); err == nil {
					addr = addr.Unmap()
					if !addr.IsLoopback() {
						return addr.String()
					}
				}
			}
		}
		return remoteAddr.String()
	}
	if host == "" {
		return "unknown"
	}
	return host
}

type ipRateLimiter struct {
	limit      int
	window     time.Duration
	maxBuckets int
	now        func() time.Time

	mu        sync.Mutex
	lastSweep time.Time
	buckets   map[string][]time.Time
}

func newIPRateLimiter(cfg RateLimitConfig, now func() time.Time) *ipRateLimiter {
	if now == nil {
		now = time.Now
	}
	window := cfg.Window
	if window <= 0 {
		window = time.Minute
	}
	maxBuckets := cfg.MaxBuckets
	if maxBuckets <= 0 {
		maxBuckets = DefaultMaxRateLimitBuckets
	}
	return &ipRateLimiter{
		limit:      cfg.Requests,
		window:     window,
		maxBuckets: maxBuckets,
		now:        now,
		lastSweep:  now(),
		buckets:    make(map[string][]time.Time),
	}
}

func (l *ipRateLimiter) sweepLocked(cutoff time.Time, now time.Time) {
	for k, hits := range l.buckets {
		kept := hits[:0]
		for _, ts := range hits {
			if ts.After(cutoff) {
				kept = append(kept, ts)
			}
		}
		if len(kept) == 0 {
			delete(l.buckets, k)
		} else {
			l.buckets[k] = kept
		}
	}
	l.lastSweep = now
}

func (l *ipRateLimiter) Allow(key string) bool {
	now := l.now()
	cutoff := now.Add(-l.window)

	l.mu.Lock()
	defer l.mu.Unlock()

	_, exists := l.buckets[key]
	if now.Sub(l.lastSweep) >= l.window || (!exists && len(l.buckets) >= l.maxBuckets) {
		l.sweepLocked(cutoff, now)
		_, exists = l.buckets[key]
	}
	if !exists && len(l.buckets) >= l.maxBuckets {
		return false
	}

	hits := l.buckets[key]
	kept := hits[:0]
	for _, ts := range hits {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= l.limit {
		if len(kept) == 0 {
			delete(l.buckets, key)
		} else {
			l.buckets[key] = kept
		}
		return false
	}
	l.buckets[key] = append(kept, now)
	return true
}

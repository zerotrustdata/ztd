// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/logging"
)

const defaultMaxBodyBytes int64 = 8 << 20

// ServerConfig configures Server. Backend, Guard, and Logger are required.
type ServerConfig struct {
	Backend      Backend
	Guard        *Guard
	Logger       *slog.Logger
	MaxBodyBytes int64
	// JumpForward is the default for requests that do not set jump_forward.
	JumpForward bool
	// PromptCache, when set, restores and saves signed prompt KV states on disk.
	PromptCache *PromptCache
}

// Server is the engine's OpenAI-compatible HTTP surface.
type Server struct {
	backend      Backend
	guard        *Guard
	logger       *slog.Logger
	maxBodyBytes int64
	jumpForward  bool
	promptCache  *PromptCache
}

// NewServer validates required dependencies and constructs a Server
// (INV-CODE-16).
func NewServer(cfg ServerConfig) (*Server, error) {
	if cfg.Backend == nil || cfg.Guard == nil || cfg.Logger == nil {
		return nil, fmt.Errorf("engine server: backend, guard, and logger are required: %w", constants.ErrMissingRequiredField)
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = defaultMaxBodyBytes
	}
	return &Server{
		backend:      cfg.Backend,
		guard:        cfg.Guard,
		logger:       cfg.Logger,
		maxBodyBytes: maxBody,
		jumpForward:  cfg.JumpForward,
		promptCache:  cfg.PromptCache,
	}, nil
}

// FlushCache saves the conversation held in the backend's KV cache to the
// prompt cache and waits for pending writes to finish. Call it at shutdown.
func (s *Server) FlushCache() {
	if s.promptCache == nil {
		return
	}
	if f, ok := s.backend.(Flusher); ok {
		f.Flush(s.promptCache.Scope(s.backend.ModelDigest(), s.guard.Policy().Digest()))
	}
	s.promptCache.Wait()
}

// ValidateListenAddr verifies that addr is a valid host:port and, unless
// allowNonLoopback is true, resolves strictly to a loopback host
// (127.0.0.1, ::1, or localhost) so the unauthenticated local engine listener
// fails closed against accidental LAN exposure (INV-CODE-04).
func ValidateListenAddr(addr string, allowNonLoopback bool) error {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrEngineListenAddress, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		return fmt.Errorf("%w: invalid port %q", constants.ErrEngineListenAddress, portStr)
	}
	if allowNonLoopback {
		return nil
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%w: %q is not loopback (pass --allow-non-loopback to expose beyond localhost)", constants.ErrEngineListenAddress, addr)
	}
	return nil
}

// Handler returns the HTTP routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", s.chatCompletions)
	mux.HandleFunc("GET /v1/models", s.models)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, HealthResponse{Status: "ok"})
	})
	return mux
}

// --- Typed OpenAI-compatible HTTP wire contracts (INV-TYPE-05) ---

// HealthResponse is the typed payload for GET /health.
type HealthResponse struct {
	Status string `json:"status"`
}

// ModelsResponse is the typed payload for GET /v1/models.
type ModelsResponse struct {
	Object string       `json:"object"`
	Data   []ModelEntry `json:"data"`
}

// ModelEntry describes one loaded model in GET /v1/models.
type ModelEntry struct {
	ID      string       `json:"id"`
	Object  string       `json:"object"`
	OwnedBy string       `json:"owned_by"`
	ZTD     ModelZTDMeta `json:"ztd"`
}

// ModelZTDMeta carries ztd provenance metadata for a loaded model.
type ModelZTDMeta struct {
	ModelDigest string `json:"model_digest"`
}

// StreamOptions configures streaming behavior on ChatCompletionRequest.
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// ChatCompletionRequest is the typed request payload for
// POST /v1/chat/completions.
type ChatCompletionRequest struct {
	Model               string             `json:"model"`
	Messages            json.RawMessage    `json:"messages"`
	Tools               []OpenAITool       `json:"tools,omitempty"`
	ToolChoice          json.RawMessage    `json:"tool_choice,omitempty"`
	ParallelToolCalls   *bool              `json:"parallel_tool_calls,omitempty"`
	Stream              bool               `json:"stream,omitempty"`
	StreamOptions       *StreamOptions     `json:"stream_options,omitempty"`
	MaxTokens           *int               `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int               `json:"max_completion_tokens,omitempty"`
	Temperature         *float32           `json:"temperature,omitempty"`
	TopP                *float32           `json:"top_p,omitempty"`
	TopK                *int               `json:"top_k,omitempty"`
	MinP                *float32           `json:"min_p,omitempty"`
	Seed                *uint32            `json:"seed,omitempty"`
	EnableThinking      *bool              `json:"enable_thinking,omitempty"`
	LogitBias           map[string]float32 `json:"logit_bias,omitempty"`
	// JumpForward overrides the server default for this request.
	JumpForward *bool `json:"jump_forward,omitempty"`
	// CanonicalGrammar overrides whether the tool-call grammar is pinned to
	// canonical JSON whitespace (default: on when jump-forward is on).
	CanonicalGrammar *bool `json:"canonical_grammar,omitempty"`
	// PromptCache set to false skips the on-disk prompt cache for this request.
	PromptCache *bool `json:"prompt_cache,omitempty"`
}

// Usage reports token counts for a chat completion.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Timings mirror llama-server's timing field names plus policy overhead.
type Timings struct {
	CacheN             int     `json:"cache_n"`
	PromptN            int     `json:"prompt_n"`
	PromptMS           float64 `json:"prompt_ms"`
	PredictedN         int     `json:"predicted_n"`
	ForcedN            int     `json:"forced_n"`
	Jumps              int     `json:"jumps"`
	RestoredN          int     `json:"restored_n"`
	CacheRestoreMS     float64 `json:"cache_restore_ms"`
	CacheSnapshotMS    float64 `json:"cache_snapshot_ms"`
	PredictedMS        float64 `json:"predicted_ms"`
	PredictedPerSecond float64 `json:"predicted_per_second"`
	PolicyMS           float64 `json:"policy_ms"`
	SampleMS           float64 `json:"sample_ms"`
	ForwardMS          float64 `json:"forward_ms"`
	ParseMS            float64 `json:"parse_ms"`
}

// ZTDInfo is the typed governance evidence attached to every engine response.
type ZTDInfo struct {
	PolicyDigest  string            `json:"policy_digest"`
	GrammarSHA256 string            `json:"grammar_sha256,omitempty"`
	ChatFormat    string            `json:"chat_format,omitempty"`
	GrammarLazy   bool              `json:"grammar_lazy,omitempty"`
	Tainted       bool              `json:"tainted,omitempty"`
	RemovedTools  map[string]string `json:"removed_tools,omitempty"`
	Decisions     []DecisionRef     `json:"decisions,omitempty"`
}

// DecisionRef summarizes one signed, logged policy decision in a response.
type DecisionRef struct {
	Seq       uint64 `json:"seq"`
	Hash      string `json:"hash"`
	Decision  string `json:"decision"`
	Reason    string `json:"reason,omitempty"`
	Signature string `json:"signature,omitempty"`
	Stage     string `json:"stage"`
	Tool      string `json:"tool"`
}

// ChatCompletionResponse is the typed non-streaming completion payload.
type ChatCompletionResponse struct {
	ID      string                 `json:"id"`
	Object  string                 `json:"object"`
	Created int64                  `json:"created"`
	Model   string                 `json:"model"`
	Choices []ChatCompletionChoice `json:"choices"`
	Usage   Usage                  `json:"usage"`
	Timings Timings                `json:"timings"`
	ZTD     ZTDInfo                `json:"ztd"`
}

// ChatCompletionChoice is one choice in ChatCompletionResponse.
type ChatCompletionChoice struct {
	Index        int     `json:"index"`
	Message      Message `json:"message"`
	FinishReason string  `json:"finish_reason"`
}

// ChatCompletionChunk is one typed SSE frame for streaming completions.
type ChatCompletionChunk struct {
	ID      string                      `json:"id"`
	Object  string                      `json:"object"`
	Created int64                       `json:"created"`
	Model   string                      `json:"model"`
	Choices []ChatCompletionChunkChoice `json:"choices"`
	Usage   *Usage                      `json:"usage,omitempty"`
	Timings *Timings                    `json:"timings,omitempty"`
	ZTD     *ZTDInfo                    `json:"ztd,omitempty"`
}

// ChatCompletionChunkChoice is one choice delta in ChatCompletionChunk.
type ChatCompletionChunkChoice struct {
	Index        int                 `json:"index"`
	Delta        ChatCompletionDelta `json:"delta"`
	FinishReason *string             `json:"finish_reason"`
}

// ChatCompletionDelta carries incremental assistant output in a streaming
// chunk. Tool calls are only populated after emission policy approval.
type ChatCompletionDelta struct {
	Role             string     `json:"role,omitempty"`
	Content          *string    `json:"content,omitempty"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
}

// ErrorEnvelope is the typed OpenAI-compatible error body.
type ErrorEnvelope struct {
	Error ErrorDetail `json:"error"`
}

// ErrorDetail describes one error returned by the engine HTTP API.
type ErrorDetail struct {
	Type    string   `json:"type"`
	Code    string   `json:"code"`
	Message string   `json:"message"`
	ZTD     *ZTDInfo `json:"ztd,omitempty"`
}

func (s *Server) models(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, ModelsResponse{
		Object: "list",
		Data: []ModelEntry{{
			ID:      s.backend.ModelName(),
			Object:  "model",
			OwnedBy: "ztd",
			ZTD:     ModelZTDMeta{ModelDigest: s.backend.ModelDigest()},
		}},
	})
}

func (s *Server) chatCompletions(w http.ResponseWriter, r *http.Request) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, s.maxBodyBytes))
	var req ChatCompletionRequest
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON body", nil)
		return
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "request body must contain a single JSON object", nil)
		return
	}
	if req.Model != "" && req.Model != s.backend.ModelName() {
		writeError(w, http.StatusNotFound, "model_not_found", fmt.Sprintf("model %q is not loaded", req.Model), nil)
		return
	}

	var msgs []ChatMessage
	if err := json.Unmarshal(req.Messages, &msgs); err != nil || len(msgs) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request_error", "messages must be a non-empty array", nil)
		return
	}
	genOpts, err := validateSamplingOptions(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", err.Error(), nil)
		return
	}

	reqNonce, err := randomNonce()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "server_error", "failed to generate request id", nil)
		return
	}
	requestID := "chatcmpl-" + reqNonce[:24]

	policyStart := time.Now()
	call, err := s.guard.Prepare(requestID, "/v1/chat/completions", s.backend.ModelName(), s.backend.ModelDigest(), msgs, req.Tools)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request_error", err.Error(), nil)
		return
	}
	toolChoice, err := narrowToolChoice(req.ToolChoice, call.Compiled)
	if err != nil {
		status := http.StatusBadRequest
		errType := "invalid_request_error"
		if errors.Is(err, constants.ErrEngineToolCallDenied) {
			status = http.StatusForbidden
			errType = "tool_call_denied"
		}
		writeError(w, status, errType, err.Error(), nil)
		return
	}
	var toolsJSON json.RawMessage
	if len(call.Compiled.Tools) > 0 {
		toolsJSON, err = json.Marshal(call.Compiled.Tools)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "server_error", "failed to encode compiled tools", nil)
			return
		}
	}
	policyDur := time.Since(policyStart)

	start := time.Now()
	st, err := s.backend.Start(r.Context(), s.buildGenParams(req, genOpts, toolsJSON, toolChoice))
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request_error", err.Error(), nil)
		return
	}
	defer st.Close()

	grammar := st.Grammar()
	call.GrammarSHA = GrammarDigest(grammar)
	s.logger.Debug("engine: compiled tool-call grammar",
		"request_id", requestID,
		"grammar_sha256", call.GrammarSHA,
		"grammar_bytes", len(grammar))

	info := ZTDInfo{
		PolicyDigest:  s.guard.Policy().Digest(),
		GrammarSHA256: call.GrammarSHA,
		Tainted:       call.Compiled.Tainted,
	}
	if len(call.Compiled.Removed) > 0 {
		info.RemovedTools = call.Compiled.Removed
	}

	var sse *sseWriter
	if req.Stream {
		sse = newSSE(w)
		if sse == nil {
			writeError(w, http.StatusInternalServerError, "server_error", "streaming unsupported", nil)
			return
		}
	}
	created := time.Now().Unix()
	makeChunk := func(delta ChatCompletionDelta, finish *string) ChatCompletionChunk {
		return ChatCompletionChunk{
			ID:      requestID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   s.backend.ModelName(),
			Choices: []ChatCompletionChunkChoice{{
				Index:        0,
				Delta:        delta,
				FinishReason: finish,
			}},
		}
	}
	if sse != nil {
		empty := ""
		sse.send(makeChunk(ChatCompletionDelta{Role: "assistant", Content: &empty}, nil))
	}

	var sentContent, sentReasoning string
	firstToken := time.Duration(0)
	decodeStart := time.Now()
	for {
		if r.Context().Err() != nil {
			return
		}
		piece, done, err := st.Step(r.Context())
		if err != nil {
			if r.Context().Err() != nil {
				return
			}
			s.logger.Warn("engine: decode step failed", slog.String("request_id", requestID), logging.ErrorKind(err))
			s.fail(w, sse, http.StatusInternalServerError, "server_error", "generation step failed", nil)
			return
		}
		if firstToken == 0 {
			firstToken = time.Since(start)
		}
		if done {
			break
		}
		if piece == "" {
			continue
		}
		pc := time.Now()
		msg, err := st.Message(false)
		if err != nil {
			s.logger.Warn("engine: partial parse failed", slog.String("request_id", requestID), logging.ErrorKind(err))
			s.fail(w, sse, http.StatusInternalServerError, "server_error", "partial output parse failed", nil)
			return
		}
		for _, tc := range msg.ToolCalls {
			if reason := s.guard.CheckPartial(call, tc); reason != "" {
				v, derr := s.guard.Decide(call, tc, "decode", reason)
				info.Decisions = append(info.Decisions, decisionRefFor(v, "decode", tc.Function.Name))
				s.deny(w, sse, requestID, "decode", tc.Function.Name, v, derr, info)
				return
			}
		}
		policyDur += time.Since(pc)
		if sse != nil {
			// Only append-only growth is streamed; tool calls are never
			// streamed before emission approval.
			if c := deref(msg.Content); len(c) > len(sentContent) && strings.HasPrefix(c, sentContent) {
				delta := c[len(sentContent):]
				sse.send(makeChunk(ChatCompletionDelta{Content: &delta}, nil))
				sentContent = c
			}
			if rc := msg.ReasoningContent; len(rc) > len(sentReasoning) && strings.HasPrefix(rc, sentReasoning) {
				sse.send(makeChunk(ChatCompletionDelta{ReasoningContent: rc[len(sentReasoning):]}, nil))
				sentReasoning = rc
			}
		}
	}
	decodeDur := time.Since(decodeStart)

	final, err := st.Message(true)
	if err != nil {
		s.logger.Warn("engine: final parse failed", slog.String("request_id", requestID), logging.ErrorKind(err))
		s.fail(w, sse, http.StatusInternalServerError, "server_error", "final output parse failed", nil)
		return
	}
	stats := st.Stats()
	info.ChatFormat = stats.ChatFormat
	info.GrammarLazy = stats.GrammarLazy

	// Emission gate: every tool call is decided, signed, and fsynced to the
	// ledger before any call leaves the process. A single denial or ledger
	// failure withholds the entire response.
	pc := time.Now()
	for i := range final.ToolCalls {
		tc := &final.ToolCalls[i]
		if tc.ID == "" {
			idNonce, nerr := randomNonce()
			if nerr != nil {
				s.fail(w, sse, http.StatusInternalServerError, "server_error", "failed to generate tool call id", nil)
				return
			}
			tc.ID = "call_" + idNonce[:24]
		}
		tc.Type = "function"
		tc.Index = i
		abort := ""
		if stats.FinishReason == "length" && !json.Valid([]byte(tc.Function.Arguments)) {
			abort = "tool call truncated by max_tokens before its arguments closed"
		}
		v, derr := s.guard.Decide(call, *tc, "emission", abort)
		info.Decisions = append(info.Decisions, decisionRefFor(v, "emission", tc.Function.Name))
		if derr != nil || !v.Allowed() {
			s.deny(w, sse, requestID, "emission", tc.Function.Name, v, derr, info)
			return
		}
	}
	policyDur += time.Since(pc)

	finish := stats.FinishReason
	if finish == "" {
		finish = "stop"
	}
	if len(final.ToolCalls) > 0 {
		finish = "tool_calls"
	}
	u := Usage{
		PromptTokens:     stats.PromptTokens,
		CompletionTokens: stats.CompletionTokens,
		TotalTokens:      stats.PromptTokens + stats.CompletionTokens,
	}
	tm := Timings{
		CacheN:          stats.CachedTokens,
		PromptN:         stats.PromptTokens - stats.CachedTokens,
		PromptMS:        stats.PrefillMS,
		PredictedN:      stats.CompletionTokens,
		ForcedN:         stats.ForcedTokens,
		Jumps:           stats.Jumps,
		RestoredN:       stats.RestoredTokens,
		CacheRestoreMS:  stats.CacheRestoreMS,
		CacheSnapshotMS: stats.CacheSnapshotMS,
		PredictedMS:     float64(decodeDur.Microseconds()) / 1000,
		PolicyMS:        float64(policyDur.Microseconds()) / 1000,
		SampleMS:        stats.SampleMS,
		ForwardMS:       stats.DecodeMS,
		ParseMS:         stats.ParseMS,
	}
	if decodeDur > 0 {
		tm.PredictedPerSecond = float64(stats.CompletionTokens) / decodeDur.Seconds()
	}
	s.logger.Info("engine: chat completion",
		"request_id", requestID,
		"prompt_tokens", u.PromptTokens,
		"completion_tokens", u.CompletionTokens,
		"tool_calls", len(final.ToolCalls),
		"ttft_ms", firstToken.Milliseconds(),
		"tok_per_s", fmt.Sprintf("%.1f", tm.PredictedPerSecond),
		"forced_tokens", stats.ForcedTokens,
		"restored_tokens", stats.RestoredTokens,
		"policy_ms", fmt.Sprintf("%.2f", tm.PolicyMS))

	if sse != nil {
		if rc := final.ReasoningContent; len(rc) > len(sentReasoning) && strings.HasPrefix(rc, sentReasoning) {
			sse.send(makeChunk(ChatCompletionDelta{ReasoningContent: rc[len(sentReasoning):]}, nil))
		}
		if c := deref(final.Content); len(c) > len(sentContent) && strings.HasPrefix(c, sentContent) {
			delta := c[len(sentContent):]
			sse.send(makeChunk(ChatCompletionDelta{Content: &delta}, nil))
		}
		if len(final.ToolCalls) > 0 {
			sse.send(makeChunk(ChatCompletionDelta{ToolCalls: final.ToolCalls}, nil))
		}
		last := makeChunk(ChatCompletionDelta{}, &finish)
		last.Timings = &tm
		last.ZTD = &info
		if req.StreamOptions != nil && req.StreamOptions.IncludeUsage {
			last.Usage = &u
		}
		sse.send(last)
		sse.done()
		return
	}

	final.Role = "assistant"
	if len(final.ToolCalls) > 0 && final.Content != nil && *final.Content == "" {
		final.Content = nil
	}
	writeJSON(w, http.StatusOK, ChatCompletionResponse{
		ID:      requestID,
		Object:  "chat.completion",
		Created: created,
		Model:   s.backend.ModelName(),
		Choices: []ChatCompletionChoice{{
			Index:        0,
			Message:      final,
			FinishReason: finish,
		}},
		Usage:   u,
		Timings: tm,
		ZTD:     info,
	})
}

type validatedSampling struct {
	maxTokens         int
	parallelToolCalls bool
	logitBias         map[int32]float32
}

func (s *Server) buildGenParams(req ChatCompletionRequest, genOpts validatedSampling, toolsJSON, toolChoice json.RawMessage) GenParams {
	jump := s.jumpForward
	if req.JumpForward != nil {
		jump = *req.JumpForward
	}
	gp := GenParams{
		Messages:          req.Messages,
		Tools:             toolsJSON,
		ToolChoice:        toolChoice,
		ParallelToolCalls: genOpts.parallelToolCalls,
		MaxTokens:         genOpts.maxTokens,
		Temperature:       req.Temperature,
		TopP:              req.TopP,
		TopK:              req.TopK,
		MinP:              req.MinP,
		Seed:              req.Seed,
		EnableThinking:    req.EnableThinking,
		LogitBias:         genOpts.logitBias,
		JumpForward:       jump,
	}
	if s.promptCache != nil && (req.PromptCache == nil || *req.PromptCache) {
		gp.Cache = s.promptCache.Scope(s.backend.ModelDigest(), s.guard.Policy().Digest())
	}
	canonical := jump
	if req.CanonicalGrammar != nil {
		canonical = *req.CanonicalGrammar
	}
	if len(toolsJSON) > 0 && (canonical || !genOpts.parallelToolCalls) {
		gp.RewriteGrammar = func(g string) string {
			if canonical {
				g = CanonicalizeGrammar(g)
			}
			if !genOpts.parallelToolCalls {
				g = SingleToolCall(g)
			}
			return g
		}
	}
	return gp
}

func validateSamplingOptions(req ChatCompletionRequest) (validatedSampling, error) {
	var out validatedSampling
	if req.MaxCompletionTokens != nil {
		if *req.MaxCompletionTokens < 0 {
			return out, fmt.Errorf("%w: max_completion_tokens must be non-negative", constants.ErrEngineRequestInvalid)
		}
		out.maxTokens = *req.MaxCompletionTokens
	} else if req.MaxTokens != nil {
		if *req.MaxTokens < 0 {
			return out, fmt.Errorf("%w: max_tokens must be non-negative", constants.ErrEngineRequestInvalid)
		}
		out.maxTokens = *req.MaxTokens
	}
	if req.ParallelToolCalls != nil {
		out.parallelToolCalls = *req.ParallelToolCalls
	}
	if req.Temperature != nil && (math.IsNaN(float64(*req.Temperature)) || math.IsInf(float64(*req.Temperature), 0) || *req.Temperature < 0 || *req.Temperature > 2) {
		return out, fmt.Errorf("%w: temperature must be in [0, 2]", constants.ErrEngineRequestInvalid)
	}
	if req.TopP != nil && (math.IsNaN(float64(*req.TopP)) || math.IsInf(float64(*req.TopP), 0) || *req.TopP < 0 || *req.TopP > 1) {
		return out, fmt.Errorf("%w: top_p must be in [0, 1]", constants.ErrEngineRequestInvalid)
	}
	if req.TopK != nil && *req.TopK < 1 {
		return out, fmt.Errorf("%w: top_k must be >= 1", constants.ErrEngineRequestInvalid)
	}
	if req.MinP != nil && (math.IsNaN(float64(*req.MinP)) || math.IsInf(float64(*req.MinP), 0) || *req.MinP < 0 || *req.MinP > 1) {
		return out, fmt.Errorf("%w: min_p must be in [0, 1]", constants.ErrEngineRequestInvalid)
	}
	if len(req.LogitBias) > 0 {
		out.logitBias = make(map[int32]float32, len(req.LogitBias))
		for k, v := range req.LogitBias {
			id, err := strconv.ParseInt(k, 10, 32)
			if err != nil || id < 0 {
				return out, fmt.Errorf("%w: logit_bias keys must be non-negative token IDs", constants.ErrEngineRequestInvalid)
			}
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v < -100 || v > 100 {
				return out, fmt.Errorf("%w: logit_bias values must be finite numbers in [-100, 100]", constants.ErrEngineRequestInvalid)
			}
			out.logitBias[int32(id)] = v
		}
	}
	return out, nil
}

func decisionRefFor(v Verdict, stage, tool string) DecisionRef {
	return DecisionRef{
		Seq:       v.Record.Seq,
		Hash:      v.Record.Hash,
		Decision:  v.Decision.Decision,
		Reason:    v.Decision.Reason,
		Signature: v.Decision.Signature,
		Stage:     stage,
		Tool:      tool,
	}
}

// deny ends the request without releasing the tool call. If recording the
// decision failed, the request still fails closed. Logs record only metadata,
// never tool arguments or content (INV-STOR-LOG-01).
func (s *Server) deny(w http.ResponseWriter, sse *sseWriter, requestID, stage, toolName string, v Verdict, derr error, info ZTDInfo) {
	reason := v.Decision.Reason
	if derr != nil {
		reason = "decision could not be recorded (fail-closed)"
		s.logger.Warn("engine: tool call blocked (ledger error)",
			slog.String("request_id", requestID),
			slog.String("stage", stage),
			slog.String("tool", toolName),
			logging.ErrorKind(derr))
	} else {
		s.logger.Warn("engine: tool call denied",
			"request_id", requestID,
			"stage", stage,
			"tool", toolName,
			"seq", v.Record.Seq)
	}
	s.fail(w, sse, http.StatusForbidden, "tool_call_denied", reason, &info)
}

func (s *Server) fail(w http.ResponseWriter, sse *sseWriter, status int, typ, msg string, info *ZTDInfo) {
	if sse != nil {
		sse.send(ErrorEnvelope{Error: ErrorDetail{Type: typ, Code: typ, Message: msg, ZTD: info}})
		sse.done()
		return
	}
	writeError(w, status, typ, msg, info)
}

// narrowToolChoice validates tool_choice and refuses any required or named
// tool choice that policy withheld. When no tools remain and tool_choice is
// auto/none/empty, it narrows to "none".
func narrowToolChoice(raw json.RawMessage, c *Compiled) (json.RawMessage, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		if len(c.Tools) == 0 {
			return json.RawMessage(`"none"`), nil
		}
		return json.RawMessage(`"auto"`), nil
	}

	var mode string
	if err := json.Unmarshal(raw, &mode); err == nil {
		switch mode {
		case "none":
			return json.RawMessage(`"none"`), nil
		case "auto":
			if len(c.Tools) == 0 {
				return json.RawMessage(`"none"`), nil
			}
			return json.RawMessage(`"auto"`), nil
		case "required":
			if len(c.Tools) == 0 {
				return nil, fmt.Errorf("%w: tool_choice is required but policy allows none of the offered tools", constants.ErrEngineToolCallDenied)
			}
			return json.RawMessage(`"required"`), nil
		default:
			return nil, fmt.Errorf("%w: unsupported tool_choice %q", constants.ErrEngineRequestInvalid, mode)
		}
	}

	var obj struct {
		Type     string `json:"type"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&obj); err != nil || obj.Type != "function" || strings.TrimSpace(obj.Function.Name) == "" {
		return nil, fmt.Errorf("%w: malformed tool_choice", constants.ErrEngineRequestInvalid)
	}
	if _, ok := c.Allowed[obj.Function.Name]; !ok {
		return nil, fmt.Errorf("%w: tool_choice names %q, which policy withholds", constants.ErrEngineToolCallDenied, obj.Function.Name)
	}
	canon, err := json.Marshal(obj)
	if err != nil {
		return nil, fmt.Errorf("%w: encode tool_choice: %w", constants.ErrEngineRequestInvalid, err)
	}
	return canon, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func writeError(w http.ResponseWriter, status int, typ, msg string, info *ZTDInfo) {
	writeJSON(w, status, ErrorEnvelope{
		Error: ErrorDetail{Type: typ, Code: typ, Message: msg, ZTD: info},
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"type":"server_error","code":"server_error","message":"failed to encode response"}}` + "\n"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(b, '\n'))
}

type sseWriter struct {
	w http.ResponseWriter
	f http.Flusher
}

func newSSE(w http.ResponseWriter) *sseWriter {
	f, ok := w.(http.Flusher)
	if !ok {
		return nil
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	return &sseWriter{w: w, f: f}
}

func (s *sseWriter) send(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(s.w, "data: %s\n\n", b)
	s.f.Flush()
}

func (s *sseWriter) done() {
	_, _ = fmt.Fprint(s.w, "data: [DONE]\n\n")
	s.f.Flush()
}

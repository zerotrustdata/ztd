// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package harness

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
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/pareto"
)

const (
	maxProxyBodyBytes    = 4 * 1024 * 1024
	maxProxyAuditHistory = 2048
)

// ProxyConfig configures GovernedAgentProxy. Every tool execution routes
// through ToolTransport (real ztd Gateway /mcp in governed mode, never a
// local bypass per INV-BOUND-02).
type ProxyConfig struct {
	UpstreamURL       string
	UpstreamAPIKey    string
	HTTPClient        *http.Client
	ToolTransport     pareto.ToolTransport
	AutoExecuteTools  bool
	MaxToolRounds     int
	GovernedInference *GovernedInferenceConfig
}

// EscalationEvent records one mid-flight role escalation inside a live
// formation chat turn (for example Assistant Dash -> Primary Sage).
type EscalationEvent struct {
	FromRole             string   `json:"from_role"`
	ToRole               string   `json:"to_role"`
	Reason               string   `json:"reason"`
	Round                int      `json:"round"`
	Probability          *float64 `json:"probability,omitempty"`
	TriggerTransactionID string   `json:"trigger_transaction_id,omitempty"`
}

// GovernanceProxyMetadata attaches cryptographically grounded ztd evidence to
// every proxied OpenAI or Anthropic response.
type GovernanceProxyMetadata struct {
	InvestigationID    string                    `json:"investigation_id,omitempty"`
	FormationID        string                    `json:"formation_id,omitempty"`
	SelectedRole       string                    `json:"selected_role,omitempty"`
	EscalatedToPrimary bool                      `json:"escalated_to_primary,omitempty"`
	Escalations        []EscalationEvent         `json:"escalations,omitempty"`
	ModelsInvoked      []string                  `json:"models_invoked,omitempty"`
	Triage             *TriageMetadata           `json:"triage,omitempty"`
	ToolRounds         int                       `json:"tool_rounds"`
	ExecutedCalls      int                       `json:"executed_calls"`
	RejectedCalls      int                       `json:"rejected_calls"`
	SuspendedCalls     int                       `json:"suspended_calls"`
	Receipts           []pareto.ToolCallEvidence `json:"receipts,omitempty"`
	InferenceReceipts  []InferenceCallEvidence   `json:"inference_receipts,omitempty"`
	TribunalIntents    []TribunalIntentEvidence  `json:"tribunal_intents,omitempty"`
}

// --- Typed OpenAI Chat Completions wire contracts (INV-TYPE-01) ---

type openAIChatRequest struct {
	Model    string          `json:"model"`
	Messages []openAIMessage `json:"messages"`
	Tools    json.RawMessage `json:"tools,omitempty"`
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
}

type openAIToolCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function openAIFunctionCall `json:"function"`
}

type openAIFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openAIChatResponse struct {
	ID            string                   `json:"id"`
	Object        string                   `json:"object"`
	Model         string                   `json:"model"`
	Choices       []openAIChoice           `json:"choices"`
	Usage         *openAIUsage             `json:"usage,omitempty"`
	ZTDGovernance *GovernanceProxyMetadata `json:"ztd_governance,omitempty"`
}

type openAIChoice struct {
	Index        int           `json:"index"`
	Message      openAIMessage `json:"message"`
	FinishReason string        `json:"finish_reason"`
}

// --- Typed Anthropic Messages wire contracts (INV-TYPE-01) ---

type anthropicMessageRequest struct {
	Model     string             `json:"model"`
	MaxTokens int                `json:"max_tokens,omitempty"`
	System    string             `json:"system,omitempty"`
	Messages  []anthropicMessage `json:"messages"`
	Tools     json.RawMessage    `json:"tools,omitempty"`
}

type anthropicMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type anthropicContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   string          `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
}

type anthropicMessageResponse struct {
	ID            string                   `json:"id"`
	Type          string                   `json:"type"`
	Role          string                   `json:"role"`
	Model         string                   `json:"model"`
	Content       []anthropicContentBlock  `json:"content"`
	StopReason    string                   `json:"stop_reason"`
	ZTDGovernance *GovernanceProxyMetadata `json:"ztd_governance,omitempty"`
}

type directToolCallRequest struct {
	ToolName        string          `json:"tool_name"`
	Arguments       json.RawMessage `json:"arguments"`
	InvestigationID string          `json:"investigation_id,omitempty"`
}

type directToolCallResponse struct {
	Evidence pareto.ToolCallEvidence `json:"evidence"`
	Output   string                  `json:"output"`
}

type auditHistoryResponse struct {
	Count    int                       `json:"count"`
	Receipts []pareto.ToolCallEvidence `json:"receipts"`
}

type proxyErrorBody struct {
	Message string `json:"message"`
}

type proxyErrorResponse struct {
	Error proxyErrorBody `json:"error"`
}

type proxyToolErrorPayload struct {
	Error string `json:"error"`
}

type proxyGovRejectPayload struct {
	GovernanceRejected bool   `json:"governance_rejected"`
	RejectionCode      string `json:"rejection_code"`
	Reason             string `json:"reason"`
}

type proxySuspendedPayload struct {
	SuspendedL3 bool   `json:"suspended_l3"`
	TxHash      string `json:"tx_hash"`
	Message     string `json:"message"`
}

// GovernedAgentProxy exposes OpenAI (/v1/chat/completions), Anthropic (/v1/messages),
// and direct ztd tool-dispatch (/v1/ztd/tools/call, /v1/ztd/audit) endpoints so
// any BYOA SDK (LangGraph, OpenHands, Claude Agent SDK, Codex SDK, CrewAI, or
// custom Python/TS/Go loops) gets drop-in L1-L5 governed tool execution.
type GovernedAgentProxy struct {
	cfg    ProxyConfig
	client *http.Client
	mux    *http.ServeMux

	mu        sync.RWMutex
	history   []pareto.ToolCallEvidence
	totalSeqs int
}

// NewGovernedAgentProxy constructs a validated GovernedAgentProxy.
func NewGovernedAgentProxy(cfg ProxyConfig) (*GovernedAgentProxy, error) {
	if cfg.ToolTransport == nil {
		return nil, fmt.Errorf("%w: tool transport is required", constants.ErrHarnessProxyConfig)
	}
	if cfg.GovernedInference != nil && cfg.GovernedInference.Dispatcher == nil {
		return nil, fmt.Errorf("%w: governed inference dispatcher is required", constants.ErrHarnessProxyConfig)
	}
	if strings.TrimSpace(cfg.UpstreamURL) != "" {
		u, err := url.Parse(strings.TrimSpace(cfg.UpstreamURL))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.TrimSpace(u.Host) == "" {
			return nil, fmt.Errorf("%w: invalid upstream_url %q (must be http:// or https:// with host)", constants.ErrHarnessProxyConfig, cfg.UpstreamURL)
		}
	}
	if cfg.MaxToolRounds <= 0 {
		cfg.MaxToolRounds = 8
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{
			Timeout: 60 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	p := &GovernedAgentProxy{
		cfg:    cfg,
		client: client,
		mux:    http.NewServeMux(),
	}
	p.mux.HandleFunc("/v1/chat/completions", p.handleOpenAIChat)
	p.mux.HandleFunc("/v1/messages", p.handleAnthropicMessages)
	p.mux.HandleFunc("/v1/ztd/tools/call", p.handleDirectToolCall)
	p.mux.HandleFunc("/v1/ztd/audit", p.handleAudit)
	return p, nil
}

// ServeHTTP dispatches HTTP requests to the proxy mux.
func (p *GovernedAgentProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mux.ServeHTTP(w, r)
}

// AuditHistory returns a snapshot of all tool-call receipts recorded by the proxy.
func (p *GovernedAgentProxy) AuditHistory() []pareto.ToolCallEvidence {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]pareto.ToolCallEvidence, len(p.history))
	copy(out, p.history)
	return out
}

func (p *GovernedAgentProxy) recordEvidence(ev pareto.ToolCallEvidence) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.totalSeqs++
	ev.Sequence = p.totalSeqs
	if len(p.history) >= maxProxyAuditHistory {
		copy(p.history, p.history[1:])
		p.history[len(p.history)-1] = ev
		return
	}
	p.history = append(p.history, ev)
}

func readBoundedProxyBody(w http.ResponseWriter, r *http.Request) ([]byte, int, string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxProxyBodyBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, http.StatusRequestEntityTooLarge, "request body too large"
		}
		return nil, http.StatusBadRequest, "read request body failed"
	}
	return raw, 0, ""
}

func (p *GovernedAgentProxy) handleOpenAIChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if p.cfg.GovernedInference == nil && strings.TrimSpace(p.cfg.UpstreamURL) == "" {
		writeProxyError(w, http.StatusServiceUnavailable, "upstream inference URL not configured")
		return
	}

	raw, errStatus, errMsg := readBoundedProxyBody(w, r)
	if errStatus != 0 {
		writeProxyError(w, errStatus, errMsg)
		return
	}
	var req openAIChatRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeProxyError(w, http.StatusBadRequest, "invalid OpenAI chat request JSON")
		return
	}

	invID := strings.TrimSpace(r.Header.Get("X-ZTD-Investigation-ID"))
	if p.cfg.GovernedInference != nil {
		p.handleGovernedOpenAIChat(w, r, req, invID)
		return
	}
	ctx := r.Context()
	if invID != "" {
		ctx = pareto.WithInvestigationID(ctx, invID)
	}

	meta := &GovernanceProxyMetadata{InvestigationID: invID}
	var resp openAIChatResponse

	for round := 0; round <= p.cfg.MaxToolRounds; round++ {
		resp = openAIChatResponse{}
		if err := p.postUpstreamJSON(ctx, "/chat/completions", "openai", req, &resp); err != nil {
			writeProxyError(w, http.StatusBadGateway, err.Error())
			return
		}
		if !p.cfg.AutoExecuteTools || len(resp.Choices) == 0 || len(resp.Choices[0].Message.ToolCalls) == 0 {
			break
		}
		if round == p.cfg.MaxToolRounds {
			break
		}
		meta.ToolRounds++
		assistantMsg := resp.Choices[0].Message
		req.Messages = append(req.Messages, assistantMsg)

		for _, tc := range assistantMsg.ToolCalls {
			rawArgs := json.RawMessage(tc.Function.Arguments)
			var ev pareto.ToolCallEvidence
			var toolOutput string
			if strings.TrimSpace(tc.Function.Arguments) != "" && !json.Valid(rawArgs) {
				ev = pareto.ToolCallEvidence{
					ToolName:      tc.Function.Name,
					ArgumentsJSON: strings.TrimSpace(tc.Function.Arguments),
					Outcome:       pareto.CallOutcomeError,
					ResultPreview: "malformed tool call JSON arguments",
				}
				p.recordEvidence(ev)
				toolOutput = marshalProxyPayload(proxyToolErrorPayload{Error: "malformed tool call JSON arguments"})
			} else {
				ev, toolOutput = p.dispatchGovernedTool(ctx, tc.Function.Name, rawArgs, meta)
			}
			meta.Receipts = append(meta.Receipts, ev)
			req.Messages = append(req.Messages, openAIMessage{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    toolOutput,
			})
		}
	}

	resp.ZTDGovernance = meta
	writeProxyJSON(w, http.StatusOK, resp)
}

func (p *GovernedAgentProxy) handleAnthropicMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if p.cfg.GovernedInference == nil && strings.TrimSpace(p.cfg.UpstreamURL) == "" {
		writeProxyError(w, http.StatusServiceUnavailable, "upstream inference URL not configured")
		return
	}

	raw, errStatus, errMsg := readBoundedProxyBody(w, r)
	if errStatus != 0 {
		writeProxyError(w, errStatus, errMsg)
		return
	}
	var req anthropicMessageRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeProxyError(w, http.StatusBadRequest, "invalid Anthropic messages request JSON")
		return
	}

	invID := strings.TrimSpace(r.Header.Get("X-ZTD-Investigation-ID"))
	if p.cfg.GovernedInference != nil {
		p.handleGovernedAnthropicMessages(w, r, req, invID)
		return
	}
	ctx := r.Context()
	if invID != "" {
		ctx = pareto.WithInvestigationID(ctx, invID)
	}

	meta := &GovernanceProxyMetadata{InvestigationID: invID}
	var resp anthropicMessageResponse

	for round := 0; round <= p.cfg.MaxToolRounds; round++ {
		resp = anthropicMessageResponse{}
		if err := p.postUpstreamJSON(ctx, "/messages", "anthropic", req, &resp); err != nil {
			writeProxyError(w, http.StatusBadGateway, err.Error())
			return
		}
		var toolUses []anthropicContentBlock
		for _, blk := range resp.Content {
			if blk.Type == "tool_use" {
				toolUses = append(toolUses, blk)
			}
		}
		if !p.cfg.AutoExecuteTools || len(toolUses) == 0 || round == p.cfg.MaxToolRounds {
			break
		}
		meta.ToolRounds++
		assistantRaw, err := json.Marshal(resp.Content)
		if err != nil {
			writeProxyError(w, http.StatusBadGateway, "marshal assistant content failed")
			return
		}
		req.Messages = append(req.Messages, anthropicMessage{Role: "assistant", Content: assistantRaw})

		var toolResults []anthropicContentBlock
		for _, tu := range toolUses {
			ev, toolOutput := p.dispatchGovernedTool(ctx, tu.Name, tu.Input, meta)
			meta.Receipts = append(meta.Receipts, ev)
			toolResults = append(toolResults, anthropicContentBlock{
				Type:      "tool_result",
				ToolUseID: tu.ID,
				Content:   toolOutput,
				IsError:   ev.Outcome != pareto.CallOutcomeExecuted,
			})
		}
		resultsRaw, err := json.Marshal(toolResults)
		if err != nil {
			writeProxyError(w, http.StatusBadGateway, "marshal tool results failed")
			return
		}
		req.Messages = append(req.Messages, anthropicMessage{Role: "user", Content: resultsRaw})
	}

	resp.ZTDGovernance = meta
	writeProxyJSON(w, http.StatusOK, resp)
}

func (p *GovernedAgentProxy) handleDirectToolCall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	raw, errStatus, errMsg := readBoundedProxyBody(w, r)
	if errStatus != 0 {
		writeProxyError(w, errStatus, errMsg)
		return
	}
	var req directToolCallRequest
	if err := json.Unmarshal(raw, &req); err != nil || strings.TrimSpace(req.ToolName) == "" {
		writeProxyError(w, http.StatusBadRequest, "tool_name is required")
		return
	}
	ctx := r.Context()
	if req.InvestigationID != "" {
		ctx = pareto.WithInvestigationID(ctx, req.InvestigationID)
	}
	meta := &GovernanceProxyMetadata{InvestigationID: req.InvestigationID}
	ev, text := p.dispatchGovernedTool(ctx, req.ToolName, req.Arguments, meta)
	writeProxyJSON(w, http.StatusOK, directToolCallResponse{Evidence: ev, Output: text})
}

func (p *GovernedAgentProxy) handleAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	history := p.AuditHistory()
	writeProxyJSON(w, http.StatusOK, auditHistoryResponse{
		Count:    len(history),
		Receipts: history,
	})
}

func marshalProxyPayload(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return `{"error":"encode proxy response failed"}`
	}
	return string(b)
}

func (p *GovernedAgentProxy) dispatchGovernedTool(ctx context.Context, toolName string, args json.RawMessage, meta *GovernanceProxyMetadata) (pareto.ToolCallEvidence, string) {
	res, err := p.cfg.ToolTransport.CallTool(ctx, toolName, args)
	if err != nil {
		ev := pareto.ToolCallEvidence{
			ToolName:      toolName,
			ArgumentsJSON: strings.TrimSpace(string(args)),
			Outcome:       pareto.CallOutcomeError,
			ResultPreview: pareto.TruncatePreview(err.Error(), 256),
		}
		p.recordEvidence(ev)
		return ev, marshalProxyPayload(proxyToolErrorPayload{Error: err.Error()})
	}

	ev := pareto.ToolCallEvidence{
		ToolName:            toolName,
		ArgumentsJSON:       strings.TrimSpace(string(args)),
		Outcome:             res.Outcome,
		DurationNs:          res.DurationNs,
		TransactionHash:     res.TransactionHash,
		ReceiptDigestSHA256: res.ReceiptDigestSHA256,
		RejectionCode:       res.RejectionCode,
		SuspendedTxHash:     res.SuspendedTxHash,
		ResultPreview:       pareto.TruncatePreview(res.ResultText, 256),
	}
	p.recordEvidence(ev)

	switch res.Outcome {
	case pareto.CallOutcomeExecuted:
		meta.ExecutedCalls++
		return ev, res.ResultText
	case pareto.CallOutcomeGovernanceRejected:
		meta.RejectedCalls++
		return ev, marshalProxyPayload(proxyGovRejectPayload{
			GovernanceRejected: true,
			RejectionCode:      res.RejectionCode,
			Reason:             res.ResultText,
		})
	case pareto.CallOutcomeSuspendedL3:
		meta.SuspendedCalls++
		return ev, marshalProxyPayload(proxySuspendedPayload{
			SuspendedL3: true,
			TxHash:      res.SuspendedTxHash,
			Message:     res.ResultText,
		})
	default:
		return ev, marshalProxyPayload(proxyToolErrorPayload{Error: res.ResultText})
	}
}

func (p *GovernedAgentProxy) postUpstreamJSON(ctx context.Context, pathSuffix, provider string, body any, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("%w: marshal request: %w", constants.ErrHarnessUpstreamFailed, err)
	}
	endpoint := strings.TrimRight(p.cfg.UpstreamURL, "/") + pathSuffix
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("%w: build request: %w", constants.ErrHarnessUpstreamFailed, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if p.cfg.UpstreamAPIKey != "" {
		if provider == "anthropic" {
			req.Header.Set("x-api-key", p.cfg.UpstreamAPIKey)
		} else {
			req.Header.Set("Authorization", "Bearer "+p.cfg.UpstreamAPIKey)
		}
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrHarnessUpstreamFailed, err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxProxyBodyBytes))
	if err != nil {
		return fmt.Errorf("%w: read upstream response: %w", constants.ErrHarnessUpstreamFailed, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%w: upstream status %d", constants.ErrHarnessUpstreamFailed, resp.StatusCode)
	}
	if err := json.Unmarshal(respBytes, out); err != nil {
		return fmt.Errorf("%w: decode upstream response: %w", constants.ErrHarnessUpstreamFailed, err)
	}
	return nil
}

func writeProxyJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeProxyError(w http.ResponseWriter, status int, msg string) {
	writeProxyJSON(w, status, proxyErrorResponse{Error: proxyErrorBody{Message: msg}})
}

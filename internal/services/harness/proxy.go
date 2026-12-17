// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/pareto"
)

const maxProxyBodyBytes = 4 * 1024 * 1024

// ProxyConfig configures GovernedAgentProxy. Every tool execution routes
// through ToolTransport (real ztd Gateway /mcp in governed mode, never a
// local bypass per INV-BOUND-02).
type ProxyConfig struct {
	UpstreamURL      string
	UpstreamAPIKey   string
	HTTPClient       *http.Client
	ToolTransport    pareto.ToolTransport
	AutoExecuteTools bool
	MaxToolRounds    int
}

// GovernanceProxyMetadata attaches cryptographically grounded ztd evidence to
// every proxied OpenAI or Anthropic response.
type GovernanceProxyMetadata struct {
	InvestigationID string                    `json:"investigation_id,omitempty"`
	ToolRounds      int                       `json:"tool_rounds"`
	ExecutedCalls   int                       `json:"executed_calls"`
	RejectedCalls   int                       `json:"rejected_calls"`
	SuspendedCalls  int                       `json:"suspended_calls"`
	Receipts        []pareto.ToolCallEvidence `json:"receipts,omitempty"`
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

// GovernedAgentProxy exposes OpenAI (/v1/chat/completions), Anthropic (/v1/messages),
// and direct ztd tool-dispatch (/v1/ztd/tools/call, /v1/ztd/audit) endpoints so
// any BYOA SDK (LangGraph, OpenHands, Claude Agent SDK, Codex SDK, CrewAI, or
// custom Python/TS/Go loops) gets drop-in L1-L5 governed tool execution.
type GovernedAgentProxy struct {
	cfg    ProxyConfig
	client *http.Client
	mux    *http.ServeMux

	mu      sync.RWMutex
	history []pareto.ToolCallEvidence
}

// NewGovernedAgentProxy constructs a validated GovernedAgentProxy.
func NewGovernedAgentProxy(cfg ProxyConfig) (*GovernedAgentProxy, error) {
	if cfg.ToolTransport == nil {
		return nil, fmt.Errorf("%w: tool transport is required", constants.ErrHarnessProxyConfig)
	}
	if cfg.MaxToolRounds <= 0 {
		cfg.MaxToolRounds = 8
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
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
	ev.Sequence = len(p.history) + 1
	p.history = append(p.history, ev)
}

func (p *GovernedAgentProxy) handleOpenAIChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if strings.TrimSpace(p.cfg.UpstreamURL) == "" {
		writeProxyError(w, http.StatusServiceUnavailable, "upstream inference URL not configured")
		return
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, maxProxyBodyBytes))
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, "read request body failed")
		return
	}
	var req openAIChatRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeProxyError(w, http.StatusBadRequest, "invalid OpenAI chat request JSON")
		return
	}

	invID := strings.TrimSpace(r.Header.Get("X-ZTD-Investigation-ID"))
	ctx := r.Context()
	if invID != "" {
		ctx = pareto.WithInvestigationID(ctx, invID)
	}

	meta := &GovernanceProxyMetadata{InvestigationID: invID}
	var resp openAIChatResponse

	for round := 0; round < p.cfg.MaxToolRounds; round++ {
		resp = openAIChatResponse{}
		if err := p.postUpstreamJSON(ctx, "/chat/completions", req, &resp); err != nil {
			writeProxyError(w, http.StatusBadGateway, err.Error())
			return
		}
		if !p.cfg.AutoExecuteTools || len(resp.Choices) == 0 || len(resp.Choices[0].Message.ToolCalls) == 0 {
			break
		}
		meta.ToolRounds++
		assistantMsg := resp.Choices[0].Message
		req.Messages = append(req.Messages, assistantMsg)

		for _, tc := range assistantMsg.ToolCalls {
			ev, toolOutput := p.dispatchGovernedTool(ctx, tc.Function.Name, json.RawMessage(tc.Function.Arguments), meta)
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
	if strings.TrimSpace(p.cfg.UpstreamURL) == "" {
		writeProxyError(w, http.StatusServiceUnavailable, "upstream inference URL not configured")
		return
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, maxProxyBodyBytes))
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, "read request body failed")
		return
	}
	var req anthropicMessageRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeProxyError(w, http.StatusBadRequest, "invalid Anthropic messages request JSON")
		return
	}

	invID := strings.TrimSpace(r.Header.Get("X-ZTD-Investigation-ID"))
	ctx := r.Context()
	if invID != "" {
		ctx = pareto.WithInvestigationID(ctx, invID)
	}

	meta := &GovernanceProxyMetadata{InvestigationID: invID}
	var resp anthropicMessageResponse

	for round := 0; round < p.cfg.MaxToolRounds; round++ {
		resp = anthropicMessageResponse{}
		if err := p.postUpstreamJSON(ctx, "/messages", req, &resp); err != nil {
			writeProxyError(w, http.StatusBadGateway, err.Error())
			return
		}
		var toolUses []anthropicContentBlock
		for _, blk := range resp.Content {
			if blk.Type == "tool_use" {
				toolUses = append(toolUses, blk)
			}
		}
		if !p.cfg.AutoExecuteTools || len(toolUses) == 0 {
			break
		}
		meta.ToolRounds++
		assistantRaw, _ := json.Marshal(resp.Content)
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
		resultsRaw, _ := json.Marshal(toolResults)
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
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxProxyBodyBytes))
	if err != nil {
		writeProxyError(w, http.StatusBadRequest, "read body failed")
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
	writeProxyJSON(w, http.StatusOK, struct {
		Evidence pareto.ToolCallEvidence `json:"evidence"`
		Output   string                  `json:"output"`
	}{Evidence: ev, Output: text})
}

func (p *GovernedAgentProxy) handleAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeProxyJSON(w, http.StatusOK, struct {
		Count    int                       `json:"count"`
		Receipts []pareto.ToolCallEvidence `json:"receipts"`
	}{
		Count:    len(p.AuditHistory()),
		Receipts: p.AuditHistory(),
	})
}

func (p *GovernedAgentProxy) dispatchGovernedTool(ctx context.Context, toolName string, args json.RawMessage, meta *GovernanceProxyMetadata) (pareto.ToolCallEvidence, string) {
	res, err := p.cfg.ToolTransport.CallTool(ctx, toolName, args)
	if err != nil {
		ev := pareto.ToolCallEvidence{
			ToolName:      toolName,
			ArgumentsJSON: strings.TrimSpace(string(args)),
			Outcome:       pareto.CallOutcomeError,
			ResultPreview: err.Error(),
		}
		p.recordEvidence(ev)
		return ev, fmt.Sprintf(`{"error":%q}`, err.Error())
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
		ResultPreview:       res.ResultText,
	}
	p.recordEvidence(ev)

	switch res.Outcome {
	case pareto.CallOutcomeExecuted:
		meta.ExecutedCalls++
		return ev, res.ResultText
	case pareto.CallOutcomeGovernanceRejected:
		meta.RejectedCalls++
		return ev, fmt.Sprintf(`{"governance_rejected":true,"rejection_code":%q,"reason":%q}`, res.RejectionCode, res.ResultText)
	case pareto.CallOutcomeSuspendedL3:
		meta.SuspendedCalls++
		return ev, fmt.Sprintf(`{"suspended_l3":true,"tx_hash":%q,"message":%q}`, res.SuspendedTxHash, res.ResultText)
	default:
		return ev, fmt.Sprintf(`{"error":%q}`, res.ResultText)
	}
}

func (p *GovernedAgentProxy) postUpstreamJSON(ctx context.Context, pathSuffix string, body any, out any) error {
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
		req.Header.Set("Authorization", "Bearer "+p.cfg.UpstreamAPIKey)
		req.Header.Set("x-api-key", p.cfg.UpstreamAPIKey)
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
	writeProxyJSON(w, status, struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}{
		Error: struct {
			Message string `json:"message"`
		}{Message: msg},
	})
}

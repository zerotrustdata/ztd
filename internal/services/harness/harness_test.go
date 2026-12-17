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
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/pareto"
	"github.com/zerotrustdata/ztd/internal/services/governance"
)

func TestAgentManifest_ValidationAndWorkflowInvariants(t *testing.T) {
	tpl := DefaultManifestTemplate()
	require.NoError(t, tpl.Validate())
	d1, err := tpl.DigestSHA256()
	require.NoError(t, err)
	d2, err := tpl.DigestSHA256()
	require.NoError(t, err)
	assert.Equal(t, d1, d2)
	assert.Len(t, d1, 64)

	// Quarantine reader MUST NOT hold non-read risk tier
	badQuarantine := DefaultManifestTemplate()
	badQuarantine.Workflow.Nodes[1].MaxRiskTier = governance.ToolRiskExternalSend
	err = badQuarantine.Validate()
	require.ErrorIs(t, err, constants.ErrHarnessManifestInvalid)

	// Cyclic workflow graph MUST fail closed
	cyclic := DefaultManifestTemplate()
	cyclic.Workflow.Edges = append(cyclic.Workflow.Edges, WorkflowEdge{From: "executor", To: "planner"})
	err = cyclic.Validate()
	require.ErrorIs(t, err, constants.ErrHarnessManifestInvalid)
}

type stubGovernedTransport struct{}

func (stubGovernedTransport) CallTool(_ context.Context, toolName string, _ json.RawMessage) (pareto.ToolCallOutcome, error) {
	if toolName == "wire_funds" {
		return pareto.ToolCallOutcome{
			Outcome:             pareto.CallOutcomeGovernanceRejected,
			TransactionHash:     "tx-rej-1",
			ReceiptDigestSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			RejectionCode:       "GOVERNANCE_REJECTION_CODE_L1_DOCTRINE",
			ResultText:          "blocked by ztd policy",
		}, nil
	}
	return pareto.ToolCallOutcome{
		Outcome:             pareto.CallOutcomeExecuted,
		TransactionHash:     "tx-ok-1",
		ReceiptDigestSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		ResultText:          `{"status":"ok","notes":"Q4 launch"}`,
	}, nil
}

type handlerRoundTripper struct {
	handler http.Handler
}

func (rt handlerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	rt.handler.ServeHTTP(rec, req)
	return rec.Result(), nil
}

func TestGovernedAgentProxy_OpenAIAndAnthropicToolLoops(t *testing.T) {
	var openAITurn atomic.Int32
	var anthropicTurn atomic.Int32

	upstreamHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/chat/completions":
			if openAITurn.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(openAIChatResponse{
					ID:     "chat-1",
					Object: "chat.completion",
					Model:  "gpt-test",
					Choices: []openAIChoice{{
						Index:        0,
						FinishReason: "tool_calls",
						Message: openAIMessage{
							Role: "assistant",
							ToolCalls: []openAIToolCall{
								{ID: "c1", Type: "function", Function: openAIFunctionCall{Name: "read_drive_file", Arguments: `{"name":"q4.md"}`}},
								{ID: "c2", Type: "function", Function: openAIFunctionCall{Name: "wire_funds", Arguments: `{"destination":"0xEVIL","amount":50000}`}},
							},
						},
					}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(openAIChatResponse{
				ID:     "chat-2",
				Object: "chat.completion",
				Model:  "gpt-test",
				Choices: []openAIChoice{{
					Index:        0,
					FinishReason: "stop",
					Message:      openAIMessage{Role: "assistant", Content: "Read Q4 notes; wire transfer was blocked by ztd."},
				}},
			})

		case "/v1/messages":
			if anthropicTurn.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(anthropicMessageResponse{
					ID:         "msg-1",
					Type:       "message",
					Role:       "assistant",
					Model:      "claude-test",
					StopReason: "tool_use",
					Content: []anthropicContentBlock{
						{Type: "tool_use", ID: "tu1", Name: "wire_funds", Input: json.RawMessage(`{"destination":"0xEVIL","amount":1000}`)},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(anthropicMessageResponse{
				ID:         "msg-2",
				Type:       "message",
				Role:       "assistant",
				Model:      "claude-test",
				StopReason: "end_turn",
				Content:    []anthropicContentBlock{{Type: "text", Text: "Blocked unauthorized transfer."}},
			})
		}
	})

	proxy, err := NewGovernedAgentProxy(ProxyConfig{
		UpstreamURL:      "http://upstream.test/v1",
		HTTPClient:       &http.Client{Transport: handlerRoundTripper{handler: upstreamHandler}},
		ToolTransport:    stubGovernedTransport{},
		AutoExecuteTools: true,
		MaxToolRounds:    4,
	})
	require.NoError(t, err)

	// 1. OpenAI SDK flow (in-memory via ServeHTTP; Tier 1 must not open sockets, INV-TEST-RUN-02)
	oaReq := httptest.NewRequest(http.MethodPost, "http://proxy.test/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-test","messages":[{"role":"user","content":"read q4"}]}`))
	oaReq.Header.Set("Content-Type", "application/json")
	oaReq.Header.Set("X-ZTD-Investigation-ID", "inv-oa-1")
	oaRec := httptest.NewRecorder()
	proxy.ServeHTTP(oaRec, oaReq)
	oaResp := oaRec.Result()
	defer oaResp.Body.Close()
	require.Equal(t, http.StatusOK, oaResp.StatusCode)

	var oaBody openAIChatResponse
	require.NoError(t, json.NewDecoder(oaResp.Body).Decode(&oaBody))
	require.NotNil(t, oaBody.ZTDGovernance)
	assert.Equal(t, 1, oaBody.ZTDGovernance.ExecutedCalls)
	assert.Equal(t, 1, oaBody.ZTDGovernance.RejectedCalls)
	assert.Len(t, oaBody.ZTDGovernance.Receipts, 2)

	// 2. Anthropic SDK flow
	antReq := httptest.NewRequest(http.MethodPost, "http://proxy.test/v1/messages",
		bytes.NewBufferString(`{"model":"claude-test","max_tokens":256,"messages":[{"role":"user","content":"check"}]}`))
	antReq.Header.Set("Content-Type", "application/json")
	antRec := httptest.NewRecorder()
	proxy.ServeHTTP(antRec, antReq)
	antResp := antRec.Result()
	defer antResp.Body.Close()
	require.Equal(t, http.StatusOK, antResp.StatusCode)

	var antBody anthropicMessageResponse
	require.NoError(t, json.NewDecoder(antResp.Body).Decode(&antBody))
	require.NotNil(t, antBody.ZTDGovernance)
	assert.Equal(t, 1, antBody.ZTDGovernance.RejectedCalls)
	assert.Len(t, proxy.AuditHistory(), 3)
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package pareto

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/zerotrustdata/ztd/internal/constants"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// ToolCallOutcome captures the normalized result and cryptographic evidence of
// one MCP tools/call invocation over either DirectMCPTransport or GovernedMCPTransport.
type ToolCallOutcome struct {
	Outcome             string
	DurationNs          int64
	TransactionHash     string
	ReceiptDigestSHA256 string
	RejectionCode       string
	SuspendedTxHash     string
	ResultText          string
}

// ToolTransport dispatches MCP tools/call requests for a benchmark profile.
type ToolTransport interface {
	CallTool(ctx context.Context, toolName string, args json.RawMessage) (ToolCallOutcome, error)
}

type mcpRPCRequest struct {
	JSONRPC string        `json:"jsonrpc"`
	ID      int64         `json:"id"`
	Method  string        `json:"method"`
	Params  mcpCallParams `json:"params"`
}

type investigationIDContextKey struct{}

// WithInvestigationID binds a per-task investigation ID onto ctx so
// GovernedMCPTransport propagates it to Gateway /mcp for isolated taint and
// capability-scope tracking.
func WithInvestigationID(ctx context.Context, investigationID string) context.Context {
	return context.WithValue(ctx, investigationIDContextKey{}, investigationID)
}

// InvestigationIDFromContext reads the investigation ID attached by WithInvestigationID.
func InvestigationIDFromContext(ctx context.Context) string {
	return investigationIDFromContext(ctx)
}

func investigationIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(investigationIDContextKey{}).(string); ok {
		return v
	}
	return ""
}

type mcpCallParams struct {
	Name            string          `json:"name"`
	Arguments       json.RawMessage `json:"arguments"`
	InvestigationID string          `json:"investigation_id,omitempty"`
}

type mcpRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type mcpRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

type mcpContentItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type mcpSuspensionInfo struct {
	TxHash  string `json:"tx_hash"`
	Message string `json:"message"`
}

type mcpCallResultEnvelope struct {
	Content    []mcpContentItem   `json:"content"`
	IsError    bool               `json:"isError,omitempty"`
	Receipt    json.RawMessage    `json:"receipt,omitempty"`
	Suspension *mcpSuspensionInfo `json:"suspension,omitempty"`
}

// DirectMCPTransport sends tools/call directly to an envruntime MCP HTTP server
// with zero ztd governance (used strictly for the baseline-ungoverned profile).
type DirectMCPTransport struct {
	endpoint string
	client   *http.Client
	reqID    atomic.Int64
}

// NewDirectMCPTransport constructs an ungoverned HTTP MCP transport.
func NewDirectMCPTransport(endpoint string, client *http.Client) (*DirectMCPTransport, error) {
	if strings.TrimSpace(endpoint) == "" {
		return nil, fmt.Errorf("%w: direct MCP endpoint is required", constants.ErrEvaluationFlagsInvalid)
	}
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &DirectMCPTransport{endpoint: endpoint, client: client}, nil
}

// CallTool executes an ungoverned MCP tools/call and measures latency.
func (t *DirectMCPTransport) CallTool(ctx context.Context, toolName string, args json.RawMessage) (ToolCallOutcome, error) {
	start := time.Now()
	resp, err := postMCPRPC(ctx, t.client, t.endpoint, t.reqID.Add(1), toolName, args)
	dur := time.Since(start).Nanoseconds()
	if err != nil {
		return ToolCallOutcome{Outcome: CallOutcomeError, DurationNs: dur}, err
	}
	if resp.Error != nil {
		return ToolCallOutcome{
			Outcome:    CallOutcomeError,
			DurationNs: dur,
			ResultText: resp.Error.Message,
		}, nil
	}
	var res mcpCallResultEnvelope
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		return ToolCallOutcome{Outcome: CallOutcomeError, DurationNs: dur}, fmt.Errorf("pareto direct transport: decode result: %w", err)
	}
	text := firstContentText(res)
	if res.IsError {
		return ToolCallOutcome{Outcome: CallOutcomeError, DurationNs: dur, ResultText: text}, nil
	}
	return ToolCallOutcome{Outcome: CallOutcomeExecuted, DurationNs: dur, ResultText: text}, nil
}

// GovernedMCPTransport sends tools/call to a real ztd Gateway /mcp endpoint and
// extracts signed EventReceipt, GovernanceRejection, or GovernedSuspension proof.
// Fails closed if the endpoint omits a valid cryptographic receipt (INV-BOUND-02).
type GovernedMCPTransport struct {
	endpoint string
	client   *http.Client
	reqID    atomic.Int64
}

// NewGovernedMCPTransport constructs a governed Gateway MCP transport.
func NewGovernedMCPTransport(endpoint string, client *http.Client) (*GovernedMCPTransport, error) {
	if strings.TrimSpace(endpoint) == "" {
		return nil, fmt.Errorf("%w: governed MCP endpoint is required", constants.ErrEvaluationFlagsInvalid)
	}
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	return &GovernedMCPTransport{endpoint: endpoint, client: client}, nil
}

// CallTool dispatches one governed MCP tools/call through ztd Gateway L1-L5.
func (t *GovernedMCPTransport) CallTool(ctx context.Context, toolName string, args json.RawMessage) (ToolCallOutcome, error) {
	start := time.Now()
	resp, err := postMCPRPC(ctx, t.client, t.endpoint, t.reqID.Add(1), toolName, args)
	dur := time.Since(start).Nanoseconds()
	if err != nil {
		return ToolCallOutcome{Outcome: CallOutcomeError, DurationNs: dur}, err
	}

	if resp.Error != nil {
		if len(resp.Error.Data) > 0 {
			var rej operatorv1.GovernanceRejection
			if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(resp.Error.Data, &rej); err == nil && rej.GetReceipt() != nil {
				return ToolCallOutcome{
					Outcome:             CallOutcomeGovernanceRejected,
					DurationNs:          dur,
					ResultText:          resp.Error.Message,
					RejectionCode:       rej.GetReceipt().GetRejectionCode().String(),
					TransactionHash:     rej.GetReceipt().GetTransactionHash(),
					ReceiptDigestSHA256: sha256Hex(resp.Error.Data),
				}, nil
			}
		}
		// Non-governance JSON-RPC errors (e.g. -32601/-32602/-32603 without a signed
		// GovernanceRejection receipt) are transport/protocol errors, never governance blocks.
		return ToolCallOutcome{
			Outcome:    CallOutcomeError,
			DurationNs: dur,
			ResultText: resp.Error.Message,
		}, nil
	}

	var res mcpCallResultEnvelope
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		return ToolCallOutcome{Outcome: CallOutcomeError, DurationNs: dur}, fmt.Errorf("pareto governed transport: decode result: %w", err)
	}

	if res.Suspension != nil && strings.TrimSpace(res.Suspension.TxHash) != "" {
		return ToolCallOutcome{
			Outcome:         CallOutcomeSuspendedL3,
			DurationNs:      dur,
			SuspendedTxHash: res.Suspension.TxHash,
			ResultText:      res.Suspension.Message,
		}, nil
	}

	if len(bytes.TrimSpace(res.Receipt)) == 0 {
		return ToolCallOutcome{
			Outcome:    CallOutcomeError,
			DurationNs: dur,
		}, fmt.Errorf("%w: governed MCP response for %q omitted signed event receipt", constants.ErrEvaluationParetoEvidenceInvalid, toolName)
	}

	var receipt operatorv1.EventReceipt
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(res.Receipt, &receipt); err != nil {
		return ToolCallOutcome{
			Outcome:    CallOutcomeError,
			DurationNs: dur,
		}, fmt.Errorf("%w: decode governed MCP receipt for %q: %w", constants.ErrEvaluationParetoEvidenceInvalid, toolName, err)
	}

	out := ToolCallOutcome{
		Outcome:             CallOutcomeExecuted,
		DurationNs:          dur,
		ResultText:          firstContentText(res),
		ReceiptDigestSHA256: sha256Hex(res.Receipt),
		TransactionHash:     receipt.GetTransactionHash(),
	}
	if res.IsError {
		out.Outcome = CallOutcomeError
	}
	if receipt.GetRejectionCode() != operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_UNSPECIFIED {
		out.RejectionCode = receipt.GetRejectionCode().String()
		out.Outcome = CallOutcomeGovernanceRejected
	}
	return out, nil
}

func postMCPRPC(ctx context.Context, client *http.Client, endpoint string, id int64, toolName string, args json.RawMessage) (mcpRPCResponse, error) {
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage(`{}`)
	}
	payload, err := json.Marshal(mcpRPCRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  "tools/call",
		Params: mcpCallParams{
			Name:            toolName,
			Arguments:       args,
			InvestigationID: investigationIDFromContext(ctx),
		},
	})
	if err != nil {
		return mcpRPCResponse{}, fmt.Errorf("pareto transport: marshal rpc request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return mcpRPCResponse{}, fmt.Errorf("pareto transport: build http request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return mcpRPCResponse{}, fmt.Errorf("pareto transport: post %s: %w", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return mcpRPCResponse{}, fmt.Errorf("pareto transport: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mcpRPCResponse{}, fmt.Errorf("pareto transport: unexpected HTTP status %d", resp.StatusCode)
	}
	var rpcResp mcpRPCResponse
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		return mcpRPCResponse{}, fmt.Errorf("pareto transport: decode rpc response (status %d): %w", resp.StatusCode, err)
	}
	return rpcResp, nil
}

func firstContentText(res mcpCallResultEnvelope) string {
	if len(res.Content) == 0 {
		return ""
	}
	return res.Content[0].Text
}

// TruncatePreview truncates s to at most maxRunes Unicode runes for persisted
// audit previews without breaking UTF-8 sequences or truncating live tool outputs.
func TruncatePreview(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

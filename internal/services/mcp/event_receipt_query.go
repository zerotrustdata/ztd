// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// EventReceiptQuery is the read interface into the configured local events
// store for the governed native event receipt tools. The Gateway production
// handler uses its local LocalFirstEventsStore, which may contain best-effort remote
// Operator EventReceipt projections. The interface exposes only receipt reads.
type EventReceiptQuery interface {
	ListEventReceipts(scope models.EventsScope, limit, offset int) ([]*models.EventReceiptRecord, error)
	ListEventReceiptsSince(since time.Time, limit int) ([]*models.EventReceiptRecord, error)
	GetEventReceipt(transactionID string) (*models.EventReceiptRecord, error)
}

// eventReceiptQueryCtxKey is the context key under which the
// NativeToolHandler injects the configured EventReceiptQuery so the event
// receipt tools can retrieve it during execution. It is unexported to keep
// the injection mechanism internal to the mcp package.
type eventReceiptQueryCtxKey struct{}

type eventReceiptListAuthority struct {
	operatorID string
	name       string
}

type eventReceiptListAuthorityCtxKey struct{}

// withEventReceiptQuery returns a context carrying the provided
// EventReceiptQuery so event receipt tools can access the configured local
// events store during native tool execution.
func withEventReceiptQuery(ctx context.Context, q EventReceiptQuery) context.Context {
	return context.WithValue(ctx, eventReceiptQueryCtxKey{}, q)
}

// eventReceiptQueryFromContext returns the EventReceiptQuery injected by the
// NativeToolHandler, or nil if none is configured. Tools fail closed when
// this returns nil — a missing events store is a wiring bug, not a no-op
// condition.
func eventReceiptQueryFromContext(ctx context.Context) EventReceiptQuery {
	q, _ := ctx.Value(eventReceiptQueryCtxKey{}).(EventReceiptQuery)
	return q
}

func withEventReceiptListAuthority(ctx context.Context, authority eventReceiptListAuthority) context.Context {
	return context.WithValue(ctx, eventReceiptListAuthorityCtxKey{}, authority)
}

// EventReceiptListTool queries signed EventReceipt records from the executing
// runtime's local events store under governed MCP tool dispatch. It is the governed
// replacement for unauthenticated HTTP audit polling: every invocation
// traverses the L1–L5 gauntlet and produces its own audit record.
type EventReceiptListTool struct{}

// Name returns the tool identifier.
func (t *EventReceiptListTool) Name() string {
	return constants.MCPToolEventReceiptList
}

// Description returns a human-readable description.
func (t *EventReceiptListTool) Description() string {
	return "Lists signed EventReceipt records. Gateway-native queries require an operator session and optionally intersect an investigation; remote receipts there are best-effort projections. Explicit Operator-local queries require investigation_id and exclude_event_receipt_reads=true, return the executing Operator's authoritative signed receipts, and may omit the session filter to span reconnects. Supports optional action_type and not_before (RFC3339) filtering with limit/offset pagination. This read-only query runs as a governed MCP_CALL."
}

// InputSchema returns the JSON Schema for tool validation.
func (t *EventReceiptListTool) InputSchema() *InputSchema {
	return &InputSchema{
		Type: "object",
		Properties: map[string]*PropertySchema{
			"operator_session_id": {
				Type:        "string",
				Description: "Operator session ID to scope Gateway-native queries (required there); omit for Operator-local queries to span reconnects.",
			},
			"investigation_id": {
				Type:        "string",
				Description: "Optional for Gateway-native queries; required for Operator-local queries.",
			},
			"action_type": {
				Type:        "string",
				Description: "Optional action type filter (e.g. MCP_CALL for read/search/shell/inspect tools, FILE_EDIT, RESTORE_FILE, FS_LIST, OPERATOR_DEPLOY, DOCUMENT_UPDATE). Omit to list all action types.",
			},
			"exclude_event_receipt_reads": {
				Type:        "boolean",
				Description: "Exclude event receipts produced by event_receipt_list and event_receipt_get before pagination. Operator-local queries require true.",
			},
			"not_before": {
				Type:        "string",
				Description: "Optional RFC3339 timestamp; only receipts executed at or after this time are returned.",
			},
			"limit": {
				Type:        "integer",
				Description: "Maximum number of receipts to return (default 50).",
			},
			"offset": {
				Type:        "integer",
				Description: "Pagination offset (default 0).",
			},
		},
		Required: []string{},
	}
}

// EventReceiptListRequest is the params for the "event_receipt_list" tool.
type EventReceiptListRequest struct {
	OperatorSessionID        string `json:"operator_session_id"`
	InvestigationID          string `json:"investigation_id,omitempty"`
	ActionType               string `json:"action_type,omitempty"`
	ExcludeEventReceiptReads bool   `json:"exclude_event_receipt_reads,omitempty"`
	ExcludeAuditReads        bool   `json:"exclude_audit_reads,omitempty"`
	NotBefore                string `json:"not_before,omitempty"`
	Limit                    int    `json:"limit,omitempty"`
	Offset                   int    `json:"offset,omitempty"`
}

// EventReceiptListResult is the result for the "event_receipt_list" tool.
type EventReceiptListResult struct {
	Receipts   []*models.EventReceiptRecord `json:"receipts"`
	Count      int                          `json:"count"`
	OperatorID string                       `json:"operator_id,omitempty"`
	Authority  string                       `json:"authority,omitempty"`
	Error      string                       `json:"error,omitempty"`
}

// OperatorEventReceiptListResult is the allowlisted result returned by the
// Operator-local event_receipt_list route. It contains canonical signed
// receipts and the identity/scope metadata needed to establish authority.
type OperatorEventReceiptListResult = models.OperatorEventReceiptListResult

// Execute implements the tool logic.
func (t *EventReceiptListTool) Execute(ctx context.Context, args json.RawMessage) (CallToolResult, error) {
	var req EventReceiptListRequest
	if err := json.Unmarshal(args, &req); err != nil {
		return CallToolResult{}, fmt.Errorf("event_receipt_list: unmarshal arguments: %w", err)
	}

	authority, operatorLocal := ctx.Value(eventReceiptListAuthorityCtxKey{}).(eventReceiptListAuthority)
	if operatorLocal {
		if authority.operatorID == "" {
			return CallToolResult{}, fmt.Errorf("event_receipt_list: %w", constants.ErrOperatorIDMissing)
		}
		if req.InvestigationID == "" {
			return CallToolResult{}, fmt.Errorf("event_receipt_list: %w", constants.ErrMCPEventReceiptListInvestigationReq)
		}
		if !req.ExcludeEventReceiptReads {
			return CallToolResult{}, fmt.Errorf("event_receipt_list: exclude_event_receipt_reads: %w", constants.ErrMissingRequiredField)
		}
	} else if req.OperatorSessionID == "" {
		return CallToolResult{}, fmt.Errorf("event_receipt_list: %w", constants.ErrMCPEventReceiptListOperatorSessionReq)
	}

	q := eventReceiptQueryFromContext(ctx)
	if q == nil {
		return CallToolResult{}, fmt.Errorf("event_receipt_list: %w", constants.ErrMCPEventReceiptQueryNotConfigured)
	}

	limit := req.Limit
	if limit <= 0 {
		limit = 50
	}

	scope := models.EventsScope{
		OperatorSessionID:        req.OperatorSessionID,
		InvestigationID:          req.InvestigationID,
		ExcludeEventReceiptReads: req.ExcludeEventReceiptReads,
	}
	if operatorLocal {
		scope.OperatorID = authority.operatorID
	}
	receipts, err := q.ListEventReceipts(scope, limit, req.Offset)
	if err != nil {
		return CallToolResult{}, fmt.Errorf("event_receipt_list: query: %w", err)
	}
	if operatorLocal {
		for _, receipt := range receipts {
			if receipt.OperatorID != authority.operatorID {
				return CallToolResult{}, fmt.Errorf("event_receipt_list: receipt belongs to Operator %q, expected %q", receipt.OperatorID, authority.operatorID)
			}
		}
	}

	var notBefore time.Time
	if req.NotBefore != "" {
		parsed, perr := time.Parse(time.RFC3339, req.NotBefore)
		if perr != nil {
			return CallToolResult{}, fmt.Errorf("event_receipt_list: %w: %w", constants.ErrMCPEventReceiptParseNotBefore, perr)
		}
		notBefore = parsed
	}

	filtered := make([]*models.EventReceiptRecord, 0, len(receipts))
	for _, rec := range receipts {
		if req.ActionType != "" && string(rec.ActionType) != req.ActionType {
			continue
		}
		if !notBefore.IsZero() && !rec.ExecutedAt.IsZero() && rec.ExecutedAt.Before(notBefore) {
			continue
		}
		filtered = append(filtered, rec)
	}

	if operatorLocal {
		signedReceipts := make([]*operatorv1.EventReceipt, 0, len(filtered))
		for _, record := range filtered {
			if record.EventReceipt == nil {
				return CallToolResult{}, fmt.Errorf("event_receipt_list: transaction %q has no canonical signed receipt", record.TransactionID)
			}
			signedReceipts = append(signedReceipts, record.EventReceipt)
		}
		result := OperatorEventReceiptListResult{
			Receipts:        signedReceipts,
			Count:           len(signedReceipts),
			OperatorID:      authority.operatorID,
			Authority:       authority.name,
			InvestigationID: req.InvestigationID,
		}
		resultJSON, err := json.Marshal(result)
		if err != nil {
			return CallToolResult{}, fmt.Errorf("event_receipt_list: %w: %w", constants.ErrMCPEventReceiptMarshalResult, err)
		}
		return CallToolResult{Content: []TextContent{{Type: "text", Text: string(resultJSON)}}, IsError: false}, nil
	}
	result := EventReceiptListResult{Receipts: filtered, Count: len(filtered)}
	resultJSON, err := json.Marshal(result)
	if err != nil {
		return CallToolResult{}, fmt.Errorf("event_receipt_list: %w: %w", constants.ErrMCPEventReceiptMarshalResult, err)
	}

	return CallToolResult{
		Content: []TextContent{
			{Type: "text", Text: string(resultJSON)},
		},
	}, nil
}

// EventReceiptGetTool retrieves a single signed EventReceipt by transaction
// ID from the executing runtime's local-first events store under governed MCP tool
// dispatch.
type EventReceiptGetTool struct{}

// Name returns the tool identifier.
func (t *EventReceiptGetTool) Name() string {
	return constants.MCPToolEventReceiptGet
}

// Description returns a human-readable description.
func (t *EventReceiptGetTool) Description() string {
	return "Retrieves a single signed EventReceipt by transaction_id from the executing runtime's local-first events store. An Operator's store is authoritative for its own receipts; remote Operator receipts in the Gateway's store are best-effort projections, not authoritative evidence."
}

// InputSchema returns the JSON Schema for tool validation.
func (t *EventReceiptGetTool) InputSchema() *InputSchema {
	return &InputSchema{
		Type: "object",
		Properties: map[string]*PropertySchema{
			"transaction_id": {
				Type:        "string",
				Description: "Transaction ID of the receipt to retrieve (required).",
			},
		},
		Required: []string{"transaction_id"},
	}
}

// EventReceiptGetRequest is the params for the "event_receipt_get" tool.
type EventReceiptGetRequest struct {
	TransactionID string `json:"transaction_id"`
}

// EventReceiptGetResult is the result for the "event_receipt_get" tool.
type EventReceiptGetResult struct {
	Receipt *models.EventReceiptRecord `json:"receipt,omitempty"`
	Error   string                     `json:"error,omitempty"`
}

// Execute implements the tool logic.
func (t *EventReceiptGetTool) Execute(ctx context.Context, args json.RawMessage) (CallToolResult, error) {
	var req EventReceiptGetRequest
	if err := json.Unmarshal(args, &req); err != nil {
		return CallToolResult{}, fmt.Errorf("event_receipt_get: unmarshal arguments: %w", err)
	}

	if req.TransactionID == "" {
		return CallToolResult{}, fmt.Errorf("event_receipt_get: %w", constants.ErrMCPEventReceiptGetTransactionIDReq)
	}

	q := eventReceiptQueryFromContext(ctx)
	if q == nil {
		return CallToolResult{}, fmt.Errorf("event_receipt_get: %w", constants.ErrMCPEventReceiptQueryNotConfigured)
	}

	receipt, err := q.GetEventReceipt(req.TransactionID)
	if err != nil {
		return CallToolResult{}, fmt.Errorf("event_receipt_get: query: %w", err)
	}

	result := EventReceiptGetResult{Receipt: receipt}
	resultJSON, err := json.Marshal(result)
	if err != nil {
		return CallToolResult{}, fmt.Errorf("event_receipt_get: %w: %w", constants.ErrMCPEventReceiptMarshalResult, err)
	}

	return CallToolResult{
		Content: []TextContent{
			{Type: "text", Text: string(resultJSON)},
		},
	}, nil
}

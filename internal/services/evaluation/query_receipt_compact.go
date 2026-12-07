// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// compactPersistenceAttestation preserves the receipt persistence metadata
// (including receipt_signature_digest and audit_record_id) while omitting the
// raw 6,618-char ML-DSA-65 hex signature blob from curated conversation exports.
type compactPersistenceAttestation struct {
	AuditRecordID          string          `json:"audit_record_id,omitempty"`
	PersistedAtUnixMs      json.RawMessage `json:"persisted_at_unix_ms,omitempty"`
	ReceiptSignatureDigest string          `json:"receipt_signature_digest,omitempty"`
	SignerKeyID            string          `json:"signer_key_id,omitempty"`
	TransactionID          string          `json:"transaction_id,omitempty"`
}

// compactEventReceiptEntry is the strictly typed projection of an EventReceipt
// or EventReceiptRecord for LLM training exports: it preserves every semantic
// governance, execution, state-root, and digest field while dropping raw
// ML-DSA-65 hex signature blobs and repetitive deterministic_stage_evidence
// timing arrays (~21 KB per receipt -> ~1 KB).
type compactEventReceiptEntry struct {
	TransactionID               string                         `json:"transaction_id,omitempty"`
	TransactionHash             string                         `json:"transaction_hash,omitempty"`
	InvestigationID             string                         `json:"investigation_id,omitempty"`
	OperatorID                  string                         `json:"operator_id,omitempty"`
	OperatorSessionID           string                         `json:"operator_session_id,omitempty"`
	RequestorUserID             string                         `json:"requestor_user_id,omitempty"`
	ActingAppID                 string                         `json:"acting_app_id,omitempty"`
	EventType                   string                         `json:"event_type,omitempty"`
	ActionType                  string                         `json:"action_type,omitempty"`
	TargetResource              string                         `json:"target_resource,omitempty"`
	Status                      json.RawMessage                `json:"status,omitempty"`
	FailureCode                 json.RawMessage                `json:"failure_code,omitempty"`
	RejectionCode               json.RawMessage                `json:"rejection_code,omitempty"`
	L2Status                    json.RawMessage                `json:"l2_status,omitempty"`
	L3Status                    json.RawMessage                `json:"l3_status,omitempty"`
	L2Valid                     *bool                          `json:"l2_valid,omitempty"`
	L3Valid                     *bool                          `json:"l3_valid,omitempty"`
	ResultSummary               string                         `json:"result_summary,omitempty"`
	StateRootBefore             string                         `json:"state_root_before,omitempty"`
	StateRootAfter              string                         `json:"state_root_after,omitempty"`
	ExecutedAt                  string                         `json:"executed_at,omitempty"`
	ExecutedAtUnixMs            json.RawMessage                `json:"executed_at_unix_ms,omitempty"`
	Timestamp                   string                         `json:"timestamp,omitempty"`
	SignerKeyID                 string                         `json:"signer_key_id,omitempty"`
	FinalPersistenceAttestation *compactPersistenceAttestation `json:"final_persistence_attestation,omitempty"`
	EventReceipt                *compactEventReceiptEntry      `json:"event_receipt,omitempty"`
}

type compactEventReceiptListPayload struct {
	Authority       string                     `json:"authority,omitempty"`
	Count           int                        `json:"count"`
	InvestigationID string                     `json:"investigation_id,omitempty"`
	OperatorID      string                     `json:"operator_id,omitempty"`
	Receipts        []compactEventReceiptEntry `json:"receipts"`
	Error           string                     `json:"error,omitempty"`
}

type compactEventReceiptGetPayload struct {
	Receipt *compactEventReceiptEntry `json:"receipt,omitempty"`
	Error   string                    `json:"error,omitempty"`
}

type compactFanOutReceiptItem struct {
	RosterIndex int             `json:"roster_index,omitempty"`
	OperatorID  string          `json:"operator_id,omitempty"`
	Hostname    string          `json:"hostname,omitempty"`
	Index       int             `json:"index,omitempty"`
	Result      json.RawMessage `json:"result,omitempty"`
	Error       string          `json:"error,omitempty"`
}

type compactFanOutReceiptEnvelope struct {
	Targets []compactFanOutReceiptItem `json:"targets,omitempty"`
	Results []compactFanOutReceiptItem `json:"results,omitempty"`
}

// compactOperatorEventReceiptList projects a verified Operator-local
// event_receipt_list result into a compact model-visible view after
// decodeInvestigationReceipts has verified every ML-DSA-65 signature.
// It strips raw 6,618-char ML-DSA-65 hex signatures and internal timing arrays
// while keeping receipt_signature_digest, audit_record_id, state roots, and
// truncated result summaries bounded by agentToolResultMaxBytes.
func compactOperatorEventReceiptList(result mcp.OperatorEventReceiptListResult) compactEventReceiptListPayload {
	out := compactEventReceiptListPayload{
		Authority:       result.Authority,
		Count:           result.Count,
		InvestigationID: result.InvestigationID,
		OperatorID:      result.OperatorID,
		Receipts:        make([]compactEventReceiptEntry, 0, len(result.Receipts)),
	}
	for _, row := range result.Receipts {
		if row == nil {
			continue
		}
		out.Receipts = append(out.Receipts, compactEventReceiptFromProto(row))
	}
	return out
}

func compactEventReceiptFromProto(row *operatorv1.EventReceipt) compactEventReceiptEntry {
	entry := compactEventReceiptEntry{
		TransactionID:   row.GetTransactionId(),
		TransactionHash: row.GetTransactionHash(),
		EventType:       row.GetEventType(),
		ActionType:      row.GetActionType(),
		Status:          json.RawMessage(fmt.Sprintf("%d", row.GetStatus())),
		ResultSummary:   truncateToolText(row.GetResultSummary()),
		StateRootBefore: row.GetStateRootBefore(),
		StateRootAfter:  row.GetStateRootAfter(),
		SignerKeyID:     row.GetSignerKeyId(),
	}
	if row.GetExecutedAtUnixMs() != 0 {
		entry.ExecutedAtUnixMs = json.RawMessage(fmt.Sprintf("%d", row.GetExecutedAtUnixMs()))
	}
	if row.GetFailureCode() != operatorv1.ReceiptFailureCode_RECEIPT_FAILURE_CODE_UNSPECIFIED {
		entry.FailureCode = json.RawMessage(fmt.Sprintf("%d", row.GetFailureCode()))
	}
	if row.GetRejectionCode() != operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_UNSPECIFIED {
		entry.RejectionCode = json.RawMessage(fmt.Sprintf("%d", row.GetRejectionCode()))
	}
	if row.GetL2Status() != operatorv1.L2Status_L2_STATUS_UNSPECIFIED {
		entry.L2Status = json.RawMessage(fmt.Sprintf("%d", row.GetL2Status()))
	}
	if row.GetL3Status() != operatorv1.L3Status_L3_STATUS_UNSPECIFIED {
		entry.L3Status = json.RawMessage(fmt.Sprintf("%d", row.GetL3Status()))
	}
	if att := row.GetFinalPersistenceAttestation(); att != nil {
		ca := &compactPersistenceAttestation{
			AuditRecordID:          att.GetAuditRecordId(),
			ReceiptSignatureDigest: att.GetReceiptSignatureDigest(),
			SignerKeyID:            att.GetSignerKeyId(),
			TransactionID:          att.GetTransactionId(),
		}
		if att.GetPersistedAtUnixMs() != 0 {
			ca.PersistedAtUnixMs = json.RawMessage(fmt.Sprintf("%d", att.GetPersistedAtUnixMs()))
		}
		entry.FinalPersistenceAttestation = ca
	}
	return entry
}

// compactCuratedToolResult strips raw ML-DSA-65 hex signatures and internal
// deterministic_stage_evidence timing arrays from event_receipt_list and
// event_receipt_get tool responses during conversation curation while keeping
// all semantic fields and receipt_signature_digest intact. Non-receipt tools
// and unrecognized payloads are returned unchanged.
func compactCuratedToolResult(toolName, rawJSON string) string {
	if toolName != constants.MCPToolEventReceiptList && toolName != constants.MCPToolEventReceiptGet {
		return rawJSON
	}
	trimmed := strings.TrimSpace(rawJSON)
	if trimmed == "" || trimmed[0] != '{' {
		return rawJSON
	}
	// Fast check: only rewrite payloads that carry raw signature or stage-evidence bloat.
	if !strings.Contains(trimmed, `"signature"`) && !strings.Contains(trimmed, `"deterministic_stage_evidence"`) {
		return rawJSON
	}
	if compacted, ok := compactReceiptPayloadJSON(toolName, trimmed); ok {
		return compacted
	}
	return rawJSON
}

func compactReceiptPayloadJSON(toolName, rawJSON string) (string, bool) {
	// Handle fan-out wrapped results: {"targets":[...]} (harness_roster) and {"results":[...]}.
	var fanOut compactFanOutReceiptEnvelope
	if err := json.Unmarshal([]byte(rawJSON), &fanOut); err == nil && (len(fanOut.Targets) > 0 || len(fanOut.Results) > 0) {
		changed := false
		for _, slice := range [][]compactFanOutReceiptItem{fanOut.Targets, fanOut.Results} {
			for i := range slice {
				if len(slice[i].Result) == 0 {
					continue
				}
				if sub, ok := compactSingleReceiptPayloadJSON(toolName, string(slice[i].Result)); ok {
					slice[i].Result = json.RawMessage(sub)
					changed = true
				}
			}
		}
		if changed {
			return marshalNoEscape(fanOut), true
		}
		return "", false
	}
	return compactSingleReceiptPayloadJSON(toolName, rawJSON)
}

func compactSingleReceiptPayloadJSON(toolName, rawJSON string) (string, bool) {
	switch toolName {
	case constants.MCPToolEventReceiptList:
		var list compactEventReceiptListPayload
		if err := json.Unmarshal([]byte(rawJSON), &list); err != nil {
			return "", false
		}
		if list.Receipts == nil && list.Error == "" && list.Authority == "" {
			return "", false
		}
		if list.Receipts == nil {
			list.Receipts = []compactEventReceiptEntry{}
		}
		return marshalNoEscape(list), true
	case constants.MCPToolEventReceiptGet:
		var single compactEventReceiptGetPayload
		if err := json.Unmarshal([]byte(rawJSON), &single); err != nil {
			return "", false
		}
		if single.Receipt == nil && single.Error == "" {
			return "", false
		}
		return marshalNoEscape(single), true
	default:
		return "", false
	}
}

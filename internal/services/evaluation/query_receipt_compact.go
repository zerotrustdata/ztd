// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"encoding/json"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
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

type compactToolReceiptEnvelope struct {
	Error   string          `json:"error,omitempty"`
	Receipt json.RawMessage `json:"receipt,omitempty"`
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

// compactCuratedToolResult strips raw ML-DSA-65 hex signatures and internal
// deterministic_stage_evidence timing arrays from event_receipt_list,
// event_receipt_get, and governed tool denial envelopes ({"error","receipt"})
// during conversation curation while keeping all semantic fields and
// receipt_signature_digest intact. Unrecognized payloads are returned unchanged.
func compactCuratedToolResult(toolName, rawJSON string) string {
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
		// Governed tool denials (e.g. file_edit, run_shell_command under consensus)
		// return {"error": "...", "receipt": {...}} with full ML-DSA-65 signatures.
		// Require strict top-level key matching so unrelated tool payloads are never altered.
		dec := json.NewDecoder(strings.NewReader(rawJSON))
		dec.DisallowUnknownFields()
		var env compactToolReceiptEnvelope
		if err := dec.Decode(&env); err != nil || len(env.Receipt) == 0 {
			return "", false
		}
		var receipt compactEventReceiptEntry
		if err := json.Unmarshal(env.Receipt, &receipt); err != nil {
			return "", false
		}
		if receipt.TransactionID == "" && receipt.TransactionHash == "" && receipt.EventType == "" && len(receipt.RejectionCode) == 0 {
			return "", false
		}
		return marshalNoEscape(compactEventReceiptGetPayload{
			Error:   env.Error,
			Receipt: &receipt,
		}), true
	}
}

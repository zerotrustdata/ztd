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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestCompactCuratedToolResult_StripsMLDSASignaturesAndStageEvidence(t *testing.T) {
	t.Parallel()

	fakeSig := strings.Repeat("ab", 3309) // 6,618 hex chars (ML-DSA-65 signature size)
	raw := `{
		"authority": "operator_local_ledger",
		"count": 1,
		"investigation_id": "investigation-123",
		"operator_id": "embedded-operator",
		"receipts": [
			{
				"transaction_id": "tx-1",
				"transaction_hash": "hash-1",
				"action_type": "MCP_CALL",
				"event_type": "EVENT_TYPE_MCP_TOOL_CALL",
				"status": "EXECUTION_STATUS_COMPLETED",
				"failure_code": "RECEIPT_FAILURE_CODE_UNSPECIFIED",
				"l2_status": "L2_STATUS_NOT_REQUIRED",
				"l3_status": "L3_STATUS_NOT_REQUIRED",
				"result_summary": "{\"content\":\"ok\"}",
				"executed_at_unix_ms": "1796600000000",
				"signer_key_id": "key-1",
				"state_root_before": "root-before",
				"state_root_after": "root-after",
				"signature": "` + fakeSig + `",
				"deterministic_stage_evidence": [
					{"kind": "STAGE_L1", "outcome": "PASS", "monotonic_start_ns": 100, "monotonic_end_ns": 200},
					{"kind": "STAGE_L5", "outcome": "PASS", "monotonic_start_ns": 200, "monotonic_end_ns": 300}
				],
				"final_persistence_attestation": {
					"audit_record_id": "audit-1",
					"persisted_at_unix_ms": "1796600000010",
					"receipt_signature_digest": "digest-1",
					"signer_key_id": "key-1",
					"transaction_id": "tx-1",
					"signature": "` + fakeSig + `"
				}
			}
		]
	}`

	compacted := compactCuratedToolResult(constants.MCPToolEventReceiptList, raw)
	assert.Less(t, len(compacted), 1000, "compacted receipt must drop ~14 KB of hex signatures and stage evidence")
	assert.NotContains(t, compacted, fakeSig)
	assert.NotContains(t, compacted, "deterministic_stage_evidence")

	var decoded compactEventReceiptListPayload
	require.NoError(t, json.Unmarshal([]byte(compacted), &decoded))
	assert.Equal(t, "operator_local_ledger", decoded.Authority)
	assert.Equal(t, 1, decoded.Count)
	assert.Equal(t, "investigation-123", decoded.InvestigationID)
	require.Len(t, decoded.Receipts, 1)
	r := decoded.Receipts[0]
	assert.Equal(t, "tx-1", r.TransactionID)
	assert.Equal(t, "MCP_CALL", r.ActionType)
	assert.Equal(t, "root-after", r.StateRootAfter)
	assert.JSONEq(t, `{"content":"ok"}`, r.ResultSummary)
	require.NotNil(t, r.FinalPersistenceAttestation)
	assert.Equal(t, "digest-1", r.FinalPersistenceAttestation.ReceiptSignatureDigest)
	assert.Equal(t, "audit-1", r.FinalPersistenceAttestation.AuditRecordID)
}

func TestCompactCuratedToolResult_HandlesGetAndLeavesOtherToolsUntouched(t *testing.T) {
	t.Parallel()

	fakeSig := strings.Repeat("cd", 3309)
	getRaw := `{"receipt":{"transaction_id":"tx-9","signature":"` + fakeSig + `","event_receipt":{"transaction_id":"tx-9","signature":"` + fakeSig + `","result_summary":"done"}}}`
	got := compactCuratedToolResult(constants.MCPToolEventReceiptGet, getRaw)
	assert.NotContains(t, got, fakeSig)
	assert.Contains(t, got, `"transaction_id":"tx-9"`)
	assert.Contains(t, got, `"result_summary":"done"`)

	other := `{"signature":"` + fakeSig + `","note":"not a receipt tool"}`
	assert.Equal(t, other, compactCuratedToolResult(constants.MCPToolReadFile, other))
}

func TestWorkspacePathSanitizer_StripsOperatorAndElidedHomePaths(t *testing.T) {
	t.Parallel()

	s := newWorkspacePathSanitizer(&historicalAgentTrace{})
	in := `Working dir .ztd/operators/embedded-operator and .ztd/operators/embedded-operator and .../incident/runbook.txt`
	got := s.sanitize(in)
	assert.NotContains(t, got, "/home/bob")
	assert.NotContains(t, got, "embedded-operator")
	assert.Contains(t, got, "/workspace/incident/runbook.txt")
}

func TestCompactCuratedToolResult_CompactsFanOutTargets(t *testing.T) {
	t.Parallel()
	sig := strings.Repeat("a", 6618)
	raw := `{"targets":[{"roster_index":1,"operator_id":"op-1","result":{"authority":"operator_local_ledger","count":1,"receipts":[{"transaction_id":"tx-1","action_type":"MCP_CALL","signature":"` + sig + `","final_persistence_attestation":{"audit_record_id":"aud-1","receipt_signature_digest":"dig-1","signature":"` + sig + `"}}]}}],"error":""}`
	got := compactCuratedToolResult(constants.MCPToolEventReceiptList, raw)
	assert.NotContains(t, got, sig)
	assert.Contains(t, got, `"audit_record_id":"aud-1"`)
	assert.Contains(t, got, `"receipt_signature_digest":"dig-1"`)
	assert.Contains(t, got, `"roster_index":1`)
}

func TestCompactCuratedToolResult_CompactsGovernedToolDenialReceipt(t *testing.T) {
	t.Parallel()

	fakeSig := strings.Repeat("ef", 3309) // 6,618 hex chars
	raw := `{
		"error": "GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET",
		"receipt": {
			"action_type": "FILE_EDIT",
			"event_type": "ztd.v1.operator.file.edit.requested",
			"status": "EXECUTION_STATUS_FAILED",
			"failure_code": "RECEIPT_FAILURE_CODE_GOVERNANCE_REJECTED",
			"rejection_code": "GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET",
			"l2_status": "L2_STATUS_REQUIRED_FAILED",
			"l3_status": "L3_STATUS_NOT_REQUIRED",
			"result_summary": "rejected: 0 of 3 required approvals",
			"transaction_id": "tx-deny-1",
			"transaction_hash": "tx-deny-1",
			"state_root_before": "root-before",
			"signature": "` + fakeSig + `",
			"deterministic_stage_evidence": [
				{"kind": "DETERMINISTIC_STAGE_KIND_PROTOCOL_L2", "outcome": "DETERMINISTIC_STAGE_OUTCOME_FAILED"}
			],
			"final_persistence_attestation": {
				"audit_record_id": "tx-deny-1",
				"persisted_at_unix_ms": "1796699376795",
				"receipt_signature_digest": "digest-deny-1",
				"signer_key_id": "key-1",
				"transaction_id": "tx-deny-1",
				"signature": "` + fakeSig + `"
			}
		}
	}`

	got := compactCuratedToolResult(constants.MCPToolFileEdit, raw)
	assert.Less(t, len(got), 1000)
	assert.NotContains(t, got, fakeSig)
	assert.NotContains(t, got, "deterministic_stage_evidence")
	assert.Contains(t, got, `"error":"GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET"`)
	assert.Contains(t, got, `"receipt_signature_digest":"digest-deny-1"`)
	assert.Contains(t, got, `"result_summary":"rejected: 0 of 3 required approvals"`)

	// A payload with unrelated top-level fields must be left untouched.
	unrelated := `{"content":"ok","receipt":{"transaction_id":"tx-1","signature":"` + fakeSig + `"}}`
	assert.Equal(t, unrelated, compactCuratedToolResult(constants.MCPToolReadFile, unrelated))
}

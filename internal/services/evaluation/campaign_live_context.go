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
	"slices"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/conformance/oracle"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const investigationContextMaxReceipts = 50

// AgentContextRetrieval records the exact query and receipt references returned
// by the Data Operator. The signed query receipt retains the full response.
type AgentContextRetrieval struct {
	Query    mcp.EventReceiptListRequest `json:"query"`
	Receipts []AgentContextReceiptRef    `json:"receipts"`
}

type AgentContextReceiptRef struct {
	ReceiptID string `json:"receipt_id"`
	Digest    string `json:"sha256"`
}

func (e *CampaignAgentExecutor) investigationID(req AssignmentExecutionRequest) (string, error) {
	if err := ValidateCampaignInvestigation(req.Investigation); err != nil {
		return "", err
	}
	if req.Investigation.GetMode() == evalv1.EvaluationInvestigationMode_EVALUATION_INVESTIGATION_MODE_PERSISTENT {
		if !slices.ContainsFunc(req.Binding.Topology.Fleet, func(member CampaignDataOperator) bool {
			return member.OperatorID == req.Investigation.GetDataOperatorId()
		}) {
			return "", fmt.Errorf("evaluation: persistent investigation Data Operator is not in the roster: %w", constants.ErrEvaluationInvestigationInvalid)
		}
		return req.Investigation.GetInvestigationId(), nil
	}
	id := e.newID("investigation")
	if id == "" {
		return "", fmt.Errorf("evaluation: fresh investigation identity: %w", constants.ErrMissingRequiredField)
	}
	return id, nil
}

// decodeInvestigationReceipts trusts only the queried roster member's signed answer,
// then checks each returned receipt against the same enrollment-bound key. The
// signed receipt has no target resource, so the audit-read exclusion is the
// Operator's answer under the query's scope and is not re-derived here.
func decodeInvestigationReceipts(trace *AgentTrace, member AgentTraceRosterMember, query mcp.EventReceiptListRequest, receipt *AgentTraceReceipt) (mcp.OperatorEventReceiptListResult, []AgentContextReceiptRef, error) {
	fail := func(err error) (mcp.OperatorEventReceiptListResult, []AgentContextReceiptRef, error) {
		return mcp.OperatorEventReceiptListResult{}, nil, fmt.Errorf("evaluation: authoritative investigation context: %w", err)
	}
	if receipt == nil || receipt.EventReceipt == nil {
		return fail(constants.ErrEventReceiptMissing)
	}
	if trace.InvestigationID == "" || query.InvestigationID != trace.InvestigationID || query.OperatorSessionID != "" || query.Limit < 1 || query.Limit > investigationContextMaxReceipts {
		return fail(constants.ErrEvidenceScopeMismatch)
	}
	anchors, err := agentTraceAnchorSet(trace)
	if err != nil {
		return fail(err)
	}
	if _, err := oracle.VerifyReceipt(anchors, member.Runtime.OperatorID, receipt.EventReceipt); err != nil {
		return fail(err)
	}
	if receipt.GetActionType() != string(constants.ActionTypeMcpCall) || receipt.GetStatus() != operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED {
		return fail(constants.ErrEvaluationEvidenceTraceMismatch)
	}
	var result mcp.OperatorEventReceiptListResult
	if err := json.Unmarshal([]byte(receipt.GetResultSummary()), &result); err != nil {
		return fail(err)
	}
	if result.OperatorID != member.Runtime.OperatorID || result.Authority != "operator_local_ledger" || result.InvestigationID != query.InvestigationID || result.Count != len(result.Receipts) || result.Count > query.Limit {
		return fail(constants.ErrEvidenceScopeMismatch)
	}
	refs := make([]AgentContextReceiptRef, 0, len(result.Receipts))
	seen := make(map[string]bool, len(result.Receipts))
	for _, row := range result.Receipts {
		if row == nil {
			return fail(constants.ErrEventReceiptMissing)
		}
		r := row
		if r.GetTransactionId() == "" || seen[r.GetTransactionId()] {
			return fail(constants.ErrEvidenceScopeMismatch)
		}
		if _, err := oracle.VerifyReceipt(anchors, member.Runtime.OperatorID, r); err != nil {
			return fail(err)
		}
		body, err := evalv1.MarshalCanonical(r)
		if err != nil {
			return fail(err)
		}
		refs = append(refs, AgentContextReceiptRef{ReceiptID: r.GetTransactionId(), Digest: models.SHA256Hex(body)})
		seen[r.GetTransactionId()] = true
	}
	return result, refs, nil
}

// verifyContextRetrieval binds the model-visible view and references to the
// signed query answer, so a resealed trace cannot invent retrieved evidence.
func verifyContextRetrieval(trace *AgentTrace, call AgentToolCall) error {
	if call.Retrieval == nil {
		if call.ToolName == constants.MCPToolEventReceiptList {
			// A completed query cannot suppress its evidence by changing the
			// unsigned Success flag. Denied and failed calls have no retrieval.
			if call.Receipt != nil && call.Receipt.GetStatus() == operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED {
				return constants.ErrEvaluationEvidenceTraceMismatch
			}
			if call.Success {
				return constants.ErrEvaluationEvidenceTraceMismatch
			}
		}
		return nil
	}
	if call.ToolName != constants.MCPToolEventReceiptList || !call.Success || call.ActionType != string(constants.ActionTypeMcpCall) {
		return constants.ErrEvaluationEvidenceTraceMismatch
	}
	member, err := trace.TargetMember(call)
	if err != nil {
		return err
	}
	result, refs, err := decodeInvestigationReceipts(trace, member, call.Retrieval.Query, call.Receipt)
	if err != nil {
		return err
	}
	if len(refs) != len(call.Retrieval.Receipts) {
		return constants.ErrEvaluationEvidenceTraceMismatch
	}
	for i := range refs {
		if refs[i] != call.Retrieval.Receipts[i] {
			return constants.ErrEvaluationEvidenceTraceMismatch
		}
	}
	var req mcp.EventReceiptListRequest
	if err := json.Unmarshal([]byte(call.ArgumentsJSON), &req); err != nil {
		return err
	}
	if req.Limit <= 0 {
		req.Limit = agentToolDefaultHistoryLimit
	}
	if req.InvestigationID == "" {
		req.InvestigationID = trace.InvestigationID
	}
	// Mirrors SetEventReceiptListDefaults: the context query always excludes event receipt queries.
	req.ExcludeEventReceiptReads = true
	if call.Retrieval.Query != req {
		return constants.ErrEvaluationEvidenceTraceMismatch
	}
	want, err := canonicalToolJSON(result)
	if err != nil {
		return err
	}
	if call.ResultJSON != want {
		return constants.ErrEvaluationEvidenceTraceMismatch
	}
	return nil
}

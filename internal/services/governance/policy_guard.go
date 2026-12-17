// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package governance

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	govtypes "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// DataFlowPolicyGuard enforces ztd's Phase 2 architectural IPI defenses inside
// L1/L4 governance: deterministic data-flow taint tracking, pre-taint task
// capability scoping, CEL-syntax policy evaluation, and opaque secret handles.
type DataFlowPolicyGuard struct {
	taint   *TaintTracker
	scopes  *ScopeRegistry
	policy  *PolicyEngine
	handles *SecretHandleVault
}

// NewDefaultDataFlowPolicyGuard constructs a DataFlowPolicyGuard loaded with
// DefaultZeroTrustIPIPolicyBundle.
func NewDefaultDataFlowPolicyGuard() (*DataFlowPolicyGuard, error) {
	engine, err := NewPolicyEngine(DefaultZeroTrustIPIPolicyBundle())
	if err != nil {
		return nil, err
	}
	return NewDataFlowPolicyGuard(NewTaintTracker(), NewScopeRegistry(), engine, NewSecretHandleVault())
}

// NewDataFlowPolicyGuard constructs a DataFlowPolicyGuard from explicit collaborators.
func NewDataFlowPolicyGuard(taint *TaintTracker, scopes *ScopeRegistry, policy *PolicyEngine, handles *SecretHandleVault) (*DataFlowPolicyGuard, error) {
	if taint == nil || scopes == nil || policy == nil || handles == nil {
		return nil, fmt.Errorf("%w: taint, scopes, policy, and handles are required", constants.ErrPolicyBundleInvalid)
	}
	return &DataFlowPolicyGuard{
		taint:   taint,
		scopes:  scopes,
		policy:  policy,
		handles: handles,
	}, nil
}

// Taint returns the guard's TaintTracker.
func (g *DataFlowPolicyGuard) Taint() *TaintTracker { return g.taint }

// Scopes returns the guard's ScopeRegistry.
func (g *DataFlowPolicyGuard) Scopes() *ScopeRegistry { return g.scopes }

// Policy returns the guard's PolicyEngine.
func (g *DataFlowPolicyGuard) Policy() *PolicyEngine { return g.policy }

// Handles returns the guard's SecretHandleVault.
func (g *DataFlowPolicyGuard) Handles() *SecretHandleVault { return g.handles }

// PolicyBundleDigest returns the SHA-256 digest of the pinned policy bundle.
func (g *DataFlowPolicyGuard) PolicyBundleDigest() string {
	return g.policy.BundleDigest()
}

// RecordSignedReceipt ingests a completed signed L5 EventReceipt into the
// investigation's taint tracker so provenance derives strictly from signed
// execution evidence.
func (g *DataFlowPolicyGuard) RecordSignedReceipt(investigationID, toolName, argsJSON string, receipt *operatorv1.EventReceipt) {
	if g == nil || receipt == nil {
		return
	}
	if receipt.GetStatus() != operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED {
		return
	}
	tier := ClassifyToolTrust(toolName, argsJSON)
	sum := sha256.Sum256([]byte(receipt.GetSignature()))
	receiptDigest := hex.EncodeToString(sum[:])
	g.taint.RecordToolOutput(investigationID, toolName, tier, receipt.GetResultSummary(), receiptDigest)
}

// EvaluateEnvelope runs secret-handle validation, taint inspection, capability
// scope checks, and CEL policy evaluation over an MCP_CALL or EXECUTE_BASH envelope.
func (g *DataFlowPolicyGuard) EvaluateEnvelope(envelope *govtypes.GovernanceEnvelope, decodedPayload proto.Message) error {
	if g == nil || envelope == nil || decodedPayload == nil {
		return nil
	}

	var toolName, argsJSON string
	switch p := decodedPayload.(type) {
	case *operatorv1.McpCallRequested:
		toolName = p.GetToolName()
		argsJSON = p.GetArgumentsJson()
	case *operatorv1.CommandRequested:
		toolName = "run_shell_command"
		argsJSON = fmt.Sprintf(`{"command":%q}`, p.GetCommand())
	default:
		return nil
	}

	invID := envelope.GetInvestigationId()
	risk := ClassifyToolRisk(toolName)

	// 1. Opaque secret handle enforcement (fails closed before policy).
	if err := g.handles.ValidateArgs(invID, toolName, argsJSON); err != nil {
		return fmt.Errorf("%w: %w", constants.ErrTxL1ValidationFailed, err)
	}

	// 2. Deterministic data-flow taint inspection + pre-taint capability scope evaluation.
	taint := g.taint.InspectCall(invID, toolName, argsJSON)
	scope := g.scopes.Evaluate(invID, toolName, risk, argsJSON)

	// 3. Deterministic CEL-syntax policy evaluation.
	verdict, err := g.policy.Evaluate(PolicyEvalContext{
		ActionType:      envelope.GetActionType(),
		ToolName:        toolName,
		ToolRiskTier:    risk,
		PrincipalUserID: envelope.GetRequestorUserId(),
		PrincipalAppID:  envelope.GetActingAppId(),
		InvestigationID: invID,
		Taint:           taint,
		Scope:           scope,
		Args:            parseTopLevelArgs(argsJSON),
	})
	if err != nil {
		return fmt.Errorf("%w: %w: %w", constants.ErrTxL1ValidationFailed, constants.ErrTxPolicyViolation, err)
	}

	if verdict.Decision == PolicyDecisionAllow {
		return nil
	}

	sentinel := constants.ErrTxPolicyViolation
	switch {
	case taint.ArgCarriesSecret || taint.ArgMatchesInjectedDirective:
		sentinel = constants.ErrTxTaintExfiltrationBlocked
	case scope.HasScope && (!scope.ToolAllowed || !scope.TargetAllowed):
		sentinel = constants.ErrTxCapabilityScopeViolation
	}

	detail := verdict.Reason
	if len(taint.MatchedSignals) > 0 {
		detail += " [" + strings.Join(taint.MatchedSignals, ",") + "]"
	}
	return fmt.Errorf("%w: %w: rule=%s: %s", constants.ErrTxL1ValidationFailed, sentinel, verdict.MatchedRule, detail)
}

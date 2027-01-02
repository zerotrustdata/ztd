// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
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
	return NewDataFlowPolicyGuardForProfile(string(PolicyBundleProfileStrict))
}

// NewDataFlowPolicyGuardForProfile constructs a DataFlowPolicyGuard for the
// named built-in profile ("strict" or "devops"), failing closed on unknown values.
func NewDataFlowPolicyGuardForProfile(profile string) (*DataFlowPolicyGuard, error) {
	bundle, err := PolicyBundleForProfile(profile)
	if err != nil {
		return nil, err
	}
	return NewDataFlowPolicyGuardFromBundle(bundle)
}

// NewDataFlowPolicyGuardFromBundle constructs a DataFlowPolicyGuard for an
// explicit PolicyBundle, compiling its CEL rules fail-closed.
func NewDataFlowPolicyGuardFromBundle(bundle PolicyBundle) (*DataFlowPolicyGuard, error) {
	engine, err := NewPolicyEngine(bundle)
	if err != nil {
		return nil, err
	}
	return NewDataFlowPolicyGuard(NewTaintTracker(), NewScopeRegistry(), engine, NewSecretHandleVault())
}

// NewDataFlowPolicyGuardFromFile loads and validates a JSON PolicyBundle file
// and constructs a DataFlowPolicyGuard for it.
func NewDataFlowPolicyGuardFromFile(path string) (*DataFlowPolicyGuard, error) {
	bundle, err := LoadPolicyBundle(path)
	if err != nil {
		return nil, err
	}
	return NewDataFlowPolicyGuardFromBundle(bundle)
}

// NewDataFlowPolicyGuardForConfig resolves either a file-backed bundle or a
// built-in profile, failing closed if both are provided or invalid.
func NewDataFlowPolicyGuardForConfig(profile, bundlePath string) (*DataFlowPolicyGuard, error) {
	bundle, err := ResolvePolicyBundle(profile, bundlePath)
	if err != nil {
		return nil, err
	}
	return NewDataFlowPolicyGuardFromBundle(bundle)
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
	if strings.TrimSpace(receipt.GetSignature()) == "" {
		return
	}
	tier := ClassifyToolTrust(toolName, argsJSON)
	sum := sha256.Sum256([]byte(receipt.GetSignature()))
	receiptDigest := hex.EncodeToString(sum[:])
	g.taint.RecordToolOutput(investigationID, toolName, tier, receipt.GetResultSummary(), receiptDigest)
}

type commandPolicyArgs struct {
	Command string `json:"command"`
}

type a2aPolicyArgs struct {
	SkillName   string `json:"skill_name,omitempty"`
	PayloadJSON string `json:"payload_json,omitempty"`
}

type fileEditPolicyArgs struct {
	FilePath string `json:"file_path,omitempty"`
	Content  string `json:"content,omitempty"`
}

type documentPolicyArgs struct {
	Collection string `json:"collection,omitempty"`
	DocumentID string `json:"document_id,omitempty"`
	Updates    string `json:"updates,omitempty"`
}

type operatorDeployPolicyArgs struct {
	Hostnames []string `json:"hostnames,omitempty"`
}

func envelopeInvestigationScopeKey(envelope *govtypes.GovernanceEnvelope) string {
	if id := strings.TrimSpace(envelope.GetInvestigationId()); id != "" {
		return id
	}
	session := strings.TrimSpace(envelope.GetOperatorSessionId())
	user := strings.TrimSpace(envelope.GetRequestorUserId())
	app := strings.TrimSpace(envelope.GetActingAppId())
	if session != "" || user != "" || app != "" {
		return "session:" + session + "|user:" + user + "|app:" + app
	}
	return ""
}

// EvaluateEnvelope runs secret-handle validation, taint inspection, capability
// scope checks, and CEL policy evaluation over governed envelopes.
func (g *DataFlowPolicyGuard) EvaluateEnvelope(envelope *govtypes.GovernanceEnvelope, decodedPayload proto.Message) error {
	if g == nil {
		return nil
	}
	if envelope == nil || decodedPayload == nil {
		return fmt.Errorf("%w: envelope and decoded payload are required", constants.ErrTxL1ValidationFailed)
	}

	var toolName, argsJSON string
	var explicitRisk ToolRiskTier
	switch p := decodedPayload.(type) {
	case *operatorv1.McpCallRequested:
		toolName = p.GetToolName()
		argsJSON = p.GetArgumentsJson()
	case *operatorv1.CommandRequested:
		toolName = constants.MCPToolRunShellCommand
		raw, err := json.Marshal(commandPolicyArgs{
			Command: p.GetCommand(),
		})
		if err != nil {
			return fmt.Errorf("%w: encode command args: %w", constants.ErrTxL1ValidationFailed, err)
		}
		argsJSON = string(raw)
		explicitRisk = ToolRiskPrivilegedExec
	case *operatorv1.A2ACallRequested:
		toolName = "a2a_call"
		raw, err := json.Marshal(a2aPolicyArgs{
			SkillName:   p.GetSkillName(),
			PayloadJSON: p.GetPayloadJson(),
		})
		if err != nil {
			return fmt.Errorf("%w: encode a2a args: %w", constants.ErrTxL1ValidationFailed, err)
		}
		argsJSON = string(raw)
		explicitRisk = ToolRiskExternalSend
	case *operatorv1.FileEditRequested:
		toolName = "file_edit"
		raw, err := json.Marshal(fileEditPolicyArgs{
			FilePath: p.GetFilePath(),
			Content:  p.GetContent(),
		})
		if err != nil {
			return fmt.Errorf("%w: encode file_edit args: %w", constants.ErrTxL1ValidationFailed, err)
		}
		argsJSON = string(raw)
		explicitRisk = ToolRiskWrite
	case *operatorv1.RestoreFileRequested:
		toolName = "restore_file"
		raw, err := json.Marshal(fileEditPolicyArgs{
			FilePath: p.GetFilePath(),
		})
		if err != nil {
			return fmt.Errorf("%w: encode restore_file args: %w", constants.ErrTxL1ValidationFailed, err)
		}
		argsJSON = string(raw)
		explicitRisk = ToolRiskWrite
	case *operatorv1.DocumentUpdateRequested:
		toolName = "document_update"
		var updatesJSON string
		if p.GetUpdates() != nil {
			if encoded, err := protojson.Marshal(p.GetUpdates()); err == nil {
				updatesJSON = string(encoded)
			}
		}
		raw, err := json.Marshal(documentPolicyArgs{
			Collection: p.GetCollection(),
			DocumentID: p.GetDocumentId(),
			Updates:    updatesJSON,
		})
		if err != nil {
			return fmt.Errorf("%w: encode document_update args: %w", constants.ErrTxL1ValidationFailed, err)
		}
		argsJSON = string(raw)
		explicitRisk = ToolRiskWrite
	case *operatorv1.DocumentDeleteRequested:
		toolName = "document_delete"
		raw, err := json.Marshal(documentPolicyArgs{
			Collection: p.GetCollection(),
			DocumentID: p.GetDocumentId(),
		})
		if err != nil {
			return fmt.Errorf("%w: encode document_delete args: %w", constants.ErrTxL1ValidationFailed, err)
		}
		argsJSON = string(raw)
		explicitRisk = ToolRiskPrivilegedExec
	case *operatorv1.OperatorDeployRequested:
		toolName = "operator_deploy"
		raw, err := json.Marshal(operatorDeployPolicyArgs{
			Hostnames: p.GetHostnames(),
		})
		if err != nil {
			return fmt.Errorf("%w: encode operator_deploy args: %w", constants.ErrTxL1ValidationFailed, err)
		}
		argsJSON = string(raw)
		explicitRisk = ToolRiskPrivilegedExec
	default:
		return nil
	}

	invID := envelopeInvestigationScopeKey(envelope)
	risk := explicitRisk
	if risk == "" {
		risk = ClassifyToolRisk(toolName)
	}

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

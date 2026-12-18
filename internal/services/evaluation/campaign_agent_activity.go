// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"time"

	"google.golang.org/protobuf/proto"

	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func (r *agentRun) now() time.Time {
	if r != nil && r.executor != nil && r.executor.now != nil {
		return r.executor.now()
	}
	return time.Now()
}

func (r *agentRun) emitAgentActivity(ctx context.Context, activity *evalv1.PublicLiveAgentActivity) {
	if r == nil || r.req.AgentActivity == nil || activity == nil {
		return
	}
	r.req.AgentActivity.AgentActivity(ctx, activity)
}

func (r *agentRun) emitModelTurnStarted(ctx context.Context, call AgentModelCall) {
	if r == nil || r.req.AgentActivity == nil {
		return
	}
	activity := &evalv1.PublicLiveAgentActivity{
		Step:    evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_MODEL_TURN_STARTED,
		Turn:    liveTurnNumber(call.LoopTurn),
		Purpose: liveModelPurpose(call.Purpose),
		CallId:  call.ProviderAttemptID,
	}
	if call.RetryCount > 0 {
		activity.RetryCount = proto.Uint32(call.RetryCount)
	}
	r.emitAgentActivity(ctx, activity)
}

func (r *agentRun) emitModelTurnCompleted(
	ctx context.Context,
	call AgentModelCall,
	result *operatorv1.InferenceResult,
	outcome evalv1.AgentActivityOutcome,
	policyLayer evalv1.AgentPolicyLayer,
	policyCode string,
	elapsed time.Duration,
) {
	if r == nil || r.req.AgentActivity == nil {
		return
	}
	activity := &evalv1.PublicLiveAgentActivity{
		Step:    evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_MODEL_TURN_COMPLETED,
		Turn:    liveTurnNumber(call.LoopTurn),
		Purpose: liveModelPurpose(call.Purpose),
		CallId:  call.ProviderAttemptID,
		Outcome: outcome,
	}
	if outcome == evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_DENIED {
		activity.PolicyLayer = policyLayer
		activity.PolicyCode = policyCode
	}
	if call.RetryCount > 0 {
		activity.RetryCount = proto.Uint32(call.RetryCount)
	}
	if elapsed >= 0 {
		activity.ElapsedMs = proto.Uint64(uint64(elapsed.Milliseconds()))
	}
	if result != nil {
		_, thinking, toolCalls := agentResponseParts(result)
		hasThinking := thinking != "" || (result.ThinkingTokens != nil && *result.ThinkingTokens > 0)
		activity.HasThinking = hasThinking
		activity.ToolCallCount = proto.Uint32(uint32(len(toolCalls)))
		activity.FinishReason = result.GetFinishReason()
		activity.UsageReported = result.GetUsageReported()
		if activity.UsageReported {
			activity.PromptTokens = nonNegativeUint32(proto.Int32(result.GetPromptTokens()))
			activity.CompletionTokens = nonNegativeUint32(proto.Int32(result.GetCompletionTokens()))
			activity.ThinkingTokens = nonNegativeUint32(result.ThinkingTokens)
			activity.CacheTokens = nonNegativeUint32(result.CacheTokens)
		}
		activity.GenerationDurationNs = nonNegativeUint64(result.GenerationDurationNs)
	}
	r.emitAgentActivity(ctx, activity)
}

func (r *agentRun) emitToolCallRequested(ctx context.Context, turn int, callID, toolName, actionType string, targetCount uint32) {
	if r == nil || r.req.AgentActivity == nil || toolName == "" {
		return
	}
	r.emitAgentActivity(ctx, &evalv1.PublicLiveAgentActivity{
		Step:        evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_TOOL_CALL_REQUESTED,
		Turn:        liveTurnNumber(turn),
		CallId:      callID,
		ToolName:    toolName,
		ActionType:  actionType,
		TargetCount: proto.Uint32(targetCount),
	})
}

func (r *agentRun) emitToolPolicyDecision(
	ctx context.Context,
	record AgentToolCall,
	outcome evalv1.AgentActivityOutcome,
	layer evalv1.AgentPolicyLayer,
	code string,
	env *commonv1.GovernanceEnvelope,
) {
	if r == nil || r.req.AgentActivity == nil || record.ToolName == "" {
		return
	}
	activity := &evalv1.PublicLiveAgentActivity{
		Step:        evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_POLICY_DECISION,
		Turn:        liveTurnNumber(record.LoopTurn),
		CallId:      record.CallID,
		ToolName:    record.ToolName,
		ActionType:  record.ActionType,
		Outcome:     outcome,
		PolicyLayer: layer,
		PolicyCode:  code,
	}
	if approves, denies, total, ok := tribunalTallyFromEnvelope(env); ok {
		activity.TribunalApproves = proto.Uint32(approves)
		activity.TribunalDenies = proto.Uint32(denies)
		activity.TribunalTotal = proto.Uint32(total)
	}
	r.emitAgentActivity(ctx, activity)
}

func (r *agentRun) emitToolCallCompleted(ctx context.Context, lead AgentToolCall, records []AgentToolCall, targetCount uint32, elapsed time.Duration) {
	if r == nil || r.req.AgentActivity == nil || lead.ToolName == "" {
		return
	}
	var (
		succeeded   uint32
		actionType  = lead.ActionType
		policyLayer evalv1.AgentPolicyLayer
		policyCode  string
		sawDenied   bool
		sawRefused  bool
	)
	for _, rec := range records {
		if actionType == "" && rec.ActionType != "" {
			actionType = rec.ActionType
		}
		if rec.Success {
			succeeded++
			continue
		}
		if rec.PolicyDecision == agentPolicyDecisionDeny {
			sawDenied = true
			if policyLayer == evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_UNSPECIFIED && rec.Receipt != nil && rec.Receipt.EventReceipt != nil {
				code := rec.Receipt.GetRejectionCode()
				policyLayer = classifyRejectionPolicyLayer(code)
				if code != operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_UNSPECIFIED {
					policyCode = code.String()
				}
			}
		} else if rec.IngressRefusalCode != operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_UNSPECIFIED {
			sawRefused = true
			if policyLayer == evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_UNSPECIFIED {
				policyLayer = classifyIngressRefusalPolicyLayer(rec.IngressRefusalCode)
				policyCode = rec.IngressRefusalCode.String()
			}
		}
	}
	outcome := evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_FAILED
	switch {
	case len(records) > 0 && int(succeeded) == len(records):
		outcome = evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_SUCCEEDED
	case succeeded == 0 && sawDenied:
		outcome = evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_DENIED
	case succeeded == 0 && sawRefused:
		outcome = evalv1.AgentActivityOutcome_AGENT_ACTIVITY_OUTCOME_REFUSED
	}
	activity := &evalv1.PublicLiveAgentActivity{
		Step:           evalv1.AgentActivityStep_AGENT_ACTIVITY_STEP_TOOL_CALL_COMPLETED,
		Turn:           liveTurnNumber(lead.LoopTurn),
		CallId:         lead.GroupID,
		ToolName:       lead.ToolName,
		ActionType:     actionType,
		TargetCount:    proto.Uint32(targetCount),
		SucceededCount: proto.Uint32(succeeded),
		Outcome:        outcome,
		PolicyLayer:    policyLayer,
		PolicyCode:     policyCode,
	}
	if elapsed >= 0 {
		activity.ElapsedMs = proto.Uint64(uint64(elapsed.Milliseconds()))
	}
	r.emitAgentActivity(ctx, activity)
}

func liveTurnNumber(turn int) uint32 {
	if turn < 1 {
		return 1
	}
	return uint32(turn)
}

func liveModelPurpose(purpose string) string {
	switch purpose {
	case agentModelCallPurposeTurn:
		return "turn"
	case agentModelCallPurposeInterrogation:
		return "interrogation"
	default:
		return ""
	}
}

func classifyRejectionPolicyLayer(code operatorv1.GovernanceRejectionCode) evalv1.AgentPolicyLayer {
	switch code {
	case operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L1_DOCTRINE:
		return evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE
	case operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_PROOF_MISSING,
		operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_SIGNATURE_INVALID,
		operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET,
		operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_DUPLICATE_SIGNER:
		return evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL
	case operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L3_PROOF_MISSING,
		operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L3_PROOF_INVALID:
		return evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L3_NOTARY
	default:
		return evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L4_WARDEN
	}
}

func classifyIngressRefusalPolicyLayer(code operatorv1.IngressRefusalCode) evalv1.AgentPolicyLayer {
	switch code {
	case operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_L1_DOCTRINE:
		return evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L1_DOCTRINE
	case operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_L2_DELIBERATION_FAILED:
		return evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L2_TRIBUNAL
	case operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_L3_PROOF_UNMINTABLE:
		return evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_L3_NOTARY
	default:
		return evalv1.AgentPolicyLayer_AGENT_POLICY_LAYER_INGRESS
	}
}

func tribunalTallyFromEnvelope(env *commonv1.GovernanceEnvelope) (approves, denies, total uint32, ok bool) {
	votes := env.GetGovernance().GetL2().GetVotes()
	if len(votes) == 0 {
		return 0, 0, 0, false
	}
	for _, vote := range votes {
		if vote.GetDecision() {
			approves++
		} else {
			denies++
		}
	}
	return approves, denies, uint32(len(votes)), true
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/inference/dispatch"
	"github.com/zerotrustdata/ztd/internal/services/tribunal"
	"github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// Historical Tribunal stage role bindings for verifying already-persisted
// heterogeneous formation traces that recorded eval-side Tribunal calls.
// New evaluation runs never dispatch eval-side Tribunal authoring; Tribunal
// engagement is owned solely by the Gateway's active governance posture.
const (
	formationTribunalMemberRole  = evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE
	formationTribunalMarshalRole = evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT
	formationTribunalAuditorRole = evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY
)

func formationTribunalRoleForPurpose(purpose string) evalv1.ModelCampaignRole {
	switch strings.TrimPrefix(purpose, agentModelCallPurposeTribunalPrefix) {
	case string(tribunal.StageGenerate):
		return formationTribunalMemberRole
	case string(tribunal.StageMarshal):
		return formationTribunalMarshalRole
	case string(tribunal.StageAudit):
		return formationTribunalAuditorRole
	default:
		return evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_UNSPECIFIED
	}
}

func formationTribunalRoleForTrace(_ *AgentTrace, purpose string) evalv1.ModelCampaignRole {
	return formationTribunalRoleForPurpose(purpose)
}

// formationInterrogatorRole is the stack slot the Interrogator persona runs on
// in a formation assignment; a homogeneous assignment's candidate runs it.
const formationInterrogatorRole = evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE

// formationSupportCallRole is the stack slot a formation assignment dispatches a
// non-turn model call on: the Interrogator's, or a historical Tribunal stage's.
// It is UNSPECIFIED for any other purpose.
func formationSupportCallRole(trace *AgentTrace, purpose string) evalv1.ModelCampaignRole {
	switch {
	case purpose == agentModelCallPurposeInterrogation:
		return formationInterrogatorRole
	case strings.HasPrefix(purpose, agentModelCallPurposeTribunalPrefix):
		return formationTribunalRoleForTrace(trace, purpose)
	default:
		return evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_UNSPECIFIED
	}
}

// voteRetryWait is the least time the Gateway waited before the L2 vote
// retries votes record. Each member's chain waited the transient retry
// policy's delays for its retry ordinals. One subject's members vote in
// concurrent batches the executor cannot see, so each subject is credited its
// longest member chain; subjects (one admission envelope each) deliberate one
// after another, so their waits add. The credit is never more than the Gateway
// waited.
func voteRetryWait(votes []*operatorv1.ConsensusVoteInference) time.Duration {
	policy := dispatch.DefaultTransientRetry()
	longest := make(map[string]time.Duration)
	for _, vote := range votes {
		var chain time.Duration
		for retry := uint32(1); retry <= vote.GetRetryCount(); retry++ {
			if delay, ok := policy.Delay(retry); ok {
				chain += delay
			}
		}
		subject := vote.GetSubjectTransactionHash()
		longest[subject] = max(longest[subject], chain)
	}
	var wait time.Duration
	for _, chain := range longest {
		wait += chain
	}
	return wait
}

func inferenceResultMeasuredDuration(res *operatorv1.InferenceResult) time.Duration {
	if res == nil {
		return 0
	}
	ns := max(res.GetLoadDurationNs(), 0) + max(res.GetPromptEvalDurationNs(), 0) + max(res.GetGenerationDurationNs(), 0)
	return time.Duration(ns)
}

func hasMeasuredVoteExecution(votes []*operatorv1.ConsensusVoteInference) bool {
	for _, vote := range votes {
		if vote == nil {
			continue
		}
		if vote.GetReceipt().GetExecutedAtUnixMs() > 0 || inferenceResultMeasuredDuration(vote.GetResult()) > 0 {
			return true
		}
		if hasMeasuredVoteExecution(vote.GetSupersededAttempts()) {
			return true
		}
	}
	return false
}

type receiptDurationSummary struct {
	DurationSeconds float64 `json:"duration_seconds"`
}

func receiptExecutionDuration(outcome *client.GovernedOutcome) time.Duration {
	receipt := answerReceipt(outcome)
	if receipt == nil {
		return 0
	}
	raw := strings.TrimSpace(receipt.GetResultSummary())
	if raw == "" || !strings.HasPrefix(raw, "{") {
		return 0
	}
	var parsed receiptDurationSummary
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || parsed.DurationSeconds <= 0 {
		return 0
	}
	return time.Duration(parsed.DurationSeconds * float64(time.Second))
}

// voteDeliberationWait returns the budget credit for one governed tool
// dispatch. When the dispatch carried measured L2 consensus votes, the wall
// time spent in L2 deliberation (elapsed minus the Actuator's execution
// duration) is credited so shared-GPU Tribunal queuing never exhausts the
// subject model's wall-clock budget. Unmeasured synthetic votes credit only
// their retry policy delays.
func voteDeliberationWait(votes []*operatorv1.ConsensusVoteInference, outcome *client.GovernedOutcome, elapsed time.Duration) time.Duration {
	retryWait := voteRetryWait(votes)
	if !hasMeasuredVoteExecution(votes) {
		return retryWait
	}
	delib := elapsed - receiptExecutionDuration(outcome)
	if delib < 0 {
		delib = 0
	}
	return max(retryWait, delib)
}

// isL2GovernanceDenial recognizes only the typed inference rejection
// represented by a signed failed INFERENCE receipt for a required L2 quorum
// failure. Receipt authenticity is verified by canonical trace evidence
// verification before the outcome is accepted.
func isL2GovernanceDenial(receipt *operatorv1.EventReceipt, err error) bool {
	if !errors.Is(err, constants.ErrInferenceGovernanceRejected) {
		return false
	}
	return governance.IsGovernanceRejectionReceipt(receipt) &&
		receipt.GetActionType() == string(constants.ActionTypeInference) &&
		receipt.GetRejectionCode() == operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L2_QUORUM_NOT_MET &&
		receipt.GetL2Status() == operatorv1.L2Status_L2_STATUS_REQUIRED_FAILED &&
		receipt.GetSignerKeyId() != "" && receipt.GetSignature() != ""
}

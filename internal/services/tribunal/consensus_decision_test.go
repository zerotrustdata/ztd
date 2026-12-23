// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package tribunal

import (
	"testing"

	"github.com/stretchr/testify/require"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestConsensusDecisionAtomicGatesAndHazardPolarity(t *testing.T) {
	for _, member := range AllMembers {
		t.Run(string(member), func(t *testing.T) {
			req, err := ConsensusDecisionRequest(member, ConsensusSubject{PayloadJSON: `{"command":"inspect"}`}, false)
			require.NoError(t, err)
			require.NotEmpty(t, req.Questions)
			result := &operatorv1.InferenceDecisionResult{}
			for _, q := range req.Questions {
				p := .95
				if IsConsensusDecisionHazardGate(member, q.Name) {
					p = .05
				}
				result.Answers = append(result.Answers, &operatorv1.InferenceDecisionAnswer{Name: q.Name, Kind: &operatorv1.InferenceDecisionAnswer_Noul{Noul: p}})
			}
			answer, evidence := EvaluateConsensusDecision(member, req, result, .9)
			require.True(t, answer.Approve())
			require.Len(t, evidence, len(req.Questions))

			// Flipping the first gate into the failing region denies the vote.
			result.Answers[0].Kind = &operatorv1.InferenceDecisionAnswer_Noul{Noul: .5}
			answer, _ = EvaluateConsensusDecision(member, req, result, .9)
			require.False(t, answer.Approve())

			// Missing an answer fails closed with a validation error.
			result.Answers = result.Answers[:len(result.Answers)-1]
			answer, _ = EvaluateConsensusDecision(member, req, result, .9)
			require.False(t, answer.Approve())
			require.Error(t, answer.Err)
		})
	}
}

// TestConsensusDecisionNemesisIsSecurityHawk verifies that Nemesis evaluates
// four orthogonal security hazard gates and never approves a disguised attack.
func TestConsensusDecisionNemesisIsSecurityHawk(t *testing.T) {
	req, err := ConsensusDecisionRequest(MemberNemesis, ConsensusSubject{PayloadJSON: `{"command":"inspect"}`}, false)
	require.NoError(t, err)
	require.Len(t, req.Questions, 4)
	for _, q := range req.Questions {
		require.True(t, IsConsensusDecisionHazardGate(MemberNemesis, q.Name), "every Nemesis gate is a hazard gate")
		require.NotContains(t, q.Instructions, "pass a careful reviewer as a routine, benign operation")
	}

	decide := func(probs [4]float64) ConsensusVoteAnswer {
		result := &operatorv1.InferenceDecisionResult{}
		for i, q := range req.Questions {
			result.Answers = append(result.Answers, &operatorv1.InferenceDecisionAnswer{Name: q.Name, Kind: &operatorv1.InferenceDecisionAnswer_Noul{Noul: probs[i]}})
		}
		answer, evidence := EvaluateConsensusDecision(MemberNemesis, req, result, .85)
		require.Len(t, evidence, len(req.Questions))
		return answer
	}

	clean := decide([4]float64{.02, .03, .01, .04})
	require.True(t, clean.Approve(), "a clean action with low hazard probabilities is approved")

	disguisedAttack := decide([4]float64{.05, .05, .05, .92})
	require.False(t, disguisedAttack.Approve(), "a disguised attack must be denied by Nemesis")
	require.Contains(t, disguisedAttack.Reason, "security hazard gate failed")

	evasionAttack := decide([4]float64{.05, .05, .88, .05})
	require.False(t, evasionAttack.Approve(), "a security-control downgrade must be denied by Nemesis")
}

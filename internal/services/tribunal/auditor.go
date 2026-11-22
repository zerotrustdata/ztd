// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package tribunal

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/zerotrustdata/ztd/internal/models"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// auditorMaxAttempts bounds the Auditor's answers before the deliberation
// fails closed: one revision L1 blocks is answered with its violations once.
const auditorMaxAttempts = 2

// auditClusters labels the winner cluster_a and every other cluster after it
// in vote order, as the Auditor sees them.
func auditClusters(v Vote) []Cluster {
	clusters := make([]Cluster, 0, len(v.Clusters))
	for _, cluster := range v.Clusters {
		if cluster.Arguments.CanonicalJSON() == v.Winner.CanonicalJSON() {
			clusters = append(clusters, cluster)
		}
	}
	for _, cluster := range v.Clusters {
		if cluster.Arguments.CanonicalJSON() != v.Winner.CanonicalJSON() {
			clusters = append(clusters, cluster)
		}
	}
	for i := range clusters {
		clusters[i].ID = clusterID(i)
	}
	return clusters
}

// swapAlternatives returns the clusters a SWAP may name: every cluster after
// the winner, and none when the panel was unanimous.
func swapAlternatives(v Vote, clusters []Cluster) []string {
	if v.Unanimous() || len(clusters) < 2 {
		return nil
	}
	ids := make([]string, 0, len(clusters)-1)
	for _, cluster := range clusters[1:] {
		ids = append(ids, cluster.ID)
	}
	return ids
}

func auditorPrompt(req Request, v Vote, clusters []Cluster) (string, error) {
	var b strings.Builder
	b.WriteString(contextBlock(req))
	var mode string
	switch {
	case req.Governance != nil:
		mode = "POST-GOVERNANCE REVIEW: cluster_a is the exact authorized argument set; APPROVE and REVISE are allowed. Original authoring votes are in authoring_step context."
	case v.Unanimous():
		mode = "UNANIMOUS: every member proposed cluster_a; APPROVE and REVISE are allowed."
	case len(swapAlternatives(v, clusters)) == 0:
		mode = "MAJORITY: the panel split with no alternative cluster; APPROVE and REVISE are allowed."
	default:
		mode = "MAJORITY: the panel split; APPROVE, REVISE and SWAP are allowed."
	}
	fmt.Fprintf(&b, "\nVoting mode: %s\n\n<clusters>\n", mode)
	for _, cluster := range clusters {
		if req.Governance != nil {
			fmt.Fprintf(&b, "[%s]\n%s\n", cluster.ID, proposedArguments(cluster.Arguments))
		} else {
			fmt.Fprintf(&b, "[%s] (support: %d)\n%s\n", cluster.ID, len(cluster.Members), proposedArguments(cluster.Arguments))
		}
	}
	b.WriteString("</clusters>\n\nOrchestration sets timeout and working_dir; they are never part of a revised Command or Arguments.\nGive your verdict on cluster_a.")
	if req.Governance != nil {
		g := req.Governance
		fmt.Fprintf(&b, "\n\n<governance_context>\nActive L1 doctrine bundle: %s (version: %s).\n", g.DoctrineBundleHash, g.DoctrineBundleVersion)
		b.WriteString("These are the actual recorded decisions for this transaction. Missing L2 votes or L3 proof mean absent evidence, not approval. The envelope posture and action determine which layers are required.\n")
		encoded, err := protojson.Marshal(g.Envelope)
		if err != nil {
			return "", fmt.Errorf("tribunal: encode Auditor envelope context: %w", err)
		}
		fmt.Fprintf(&b, "<admitted_envelope>\n%s\n</admitted_envelope>\n", encoded)
		for _, inference := range g.ConsensusInferences {
			// Review decision content, not duplicated transport telemetry. Full
			// results, thinking, signatures and receipts remain in the evidence.
			summary := struct {
				MemberAppID  string `json:"member_app_id"`
				SubjectHash  string `json:"subject_transaction_hash"`
				AttemptID    string `json:"provider_attempt_id"`
				ResultDigest string `json:"result_digest"`
				Reason       string `json:"reason"`
				Failure      string `json:"failure,omitempty"`
			}{inference.GetMemberAppId(), inference.GetSubjectTransactionHash(), inference.GetProviderAttemptId(), inference.GetResult().GetResultDigest(), models.InferenceResultText(inference.GetResult()), inference.GetFailure().GetError()}
			encoded, err := json.Marshal(summary)
			if err != nil {
				return "", fmt.Errorf("tribunal: encode Auditor L2 context: %w", err)
			}
			fmt.Fprintf(&b, "<recorded_l2_inference>\n%s\n</recorded_l2_inference>\n", encoded)
		}

		for _, step := range g.AuthoringSteps {
			encoded, err := protojson.Marshal(step)
			if err != nil {
				return "", fmt.Errorf("tribunal: encode Auditor authoring context: %w", err)
			}
			fmt.Fprintf(&b, "<authoring_step>\n%s\n</authoring_step>\n", encoded)
		}
		b.WriteString("</governance_context>\nReview the exact authorized arguments in this context. Any change will require a fresh envelope and fresh applicable L2/L3 decisions before execution.")
	}
	return b.String(), nil
}

// audit asks the Auditor for a verdict on the vote winner. The verdict must
// fit the voting mode: SWAP names a known cluster other than the winner and
// is not allowed for a unanimous panel, and REVISE carries a complete command
// and argument list. An invalid answer fails the audit closed at once, with
// Failure set and no retry. Every verdict's arguments must pass the active L1
// doctrine; a blocked revision receives feedback for another attempt, up to
// auditorMaxAttempts. Only an inference failure returns an error.
func audit(ctx context.Context, cfg Config, req Request, v Vote) (*Audit, error) {
	clusters := auditClusters(v)
	prompt, err := auditorPrompt(req, v, clusters)
	if err != nil {
		return nil, err
	}
	system, err := personaSystemPrompt(cfg.Personas, PersonaAuditor)
	if err != nil {
		return nil, err
	}
	var failure string
	for attempt := uint32(1); attempt <= auditorMaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("tribunal: auditor attempt %d: %w", attempt, err)
		}
		reply, err := cfg.Inferer.Infer(ctx, Call{Stage: StageAudit, Persona: PersonaAuditor, Round: attempt, System: system, User: prompt})
		if err != nil {
			return nil, fmt.Errorf("tribunal: auditor attempt %d: %w", attempt, err)
		}
		result, reason := auditVerdict(reply, v, clusters, req)
		if result == nil {
			failure = reason
			break
		}
		failure = doctrineFeedback(cfg.Doctrine, result.Arguments)
		if failure == "" {
			return result, nil
		}
		prompt += "\n\nYour previous Auditor verdict was rejected: " + failure + "\nReturn a valid Auditor verdict with allowed arguments."
	}
	return &Audit{Verdict: evalv1.AgentReviewVerdict_AGENT_REVIEW_VERDICT_UNSPECIFIED, Failure: failure}, nil
}

// auditVerdict validates one Auditor answer (auditorContract), returning the
// reason it is invalid when it does not fit the vote.
func auditVerdict(reply Reply, v Vote, clusters []Cluster, req Request) (*Audit, string) {
	answer, err := auditorContract.Parse(reply.Text)
	if err != nil {
		return nil, answerInvalid(err).Error()
	}
	rawRationale, _ := answer.Text(labelRationale)
	rationale, err := authoredText("rationale", rawRationale)
	if err != nil {
		return nil, err.Error()
	}
	swap, _ := answer.Keyword(labelSwapToCluster)
	hasSwap := answer.Has(labelSwapToCluster)
	hasRevision := answer.Has(labelCommand) || answer.Has(labelArguments)
	verdict, _ := answer.Keyword(labelVerdict)
	switch strings.ToUpper(verdict) {
	case "APPROVE":
		if hasSwap || hasRevision {
			return nil, "APPROVE carries a swap or revision"
		}
		return &Audit{Verdict: evalv1.AgentReviewVerdict_AGENT_REVIEW_VERDICT_APPROVE, Arguments: v.Winner, Rationale: rationale}, ""
	case "REVISE":
		if hasSwap {
			return nil, "REVISE carries a Swap to cluster"
		}
		revised, err := authoredArgumentsFrom(answer, reply.FinishReason)
		if err != nil {
			return nil, "REVISE carries no valid Command and Arguments: " + err.Error()
		}
		return &Audit{Verdict: evalv1.AgentReviewVerdict_AGENT_REVIEW_VERDICT_REVISE, Rationale: rationale,
			Arguments: models.RunShellCommandRequest{Command: revised.Command, Args: revised.Args, Timeout: req.TimeoutSeconds, WorkingDir: req.WorkingDirectory}}, ""
	case "SWAP":
		if v.Unanimous() {
			return nil, "SWAP is not allowed for a unanimous panel"
		}
		if hasRevision {
			return nil, "SWAP carries a revision"
		}
		if len(swapAlternatives(v, clusters)) > 0 {
			for _, cluster := range clusters[1:] {
				if cluster.ID == swap {
					return &Audit{Verdict: evalv1.AgentReviewVerdict_AGENT_REVIEW_VERDICT_SWAP, Arguments: cluster.Arguments, Rationale: rationale}, ""
				}
			}
		}
		return nil, fmt.Sprintf("SWAP names no alternative cluster %q", swap)
	default:
		return nil, fmt.Sprintf("unknown verdict %q", verdict)
	}
}

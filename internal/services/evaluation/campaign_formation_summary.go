// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"fmt"
	"sort"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/agentpersona"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// Each frozen stack is scored as a unit, independently of its designated model.
// Reuse the run collectors on its exact assignment population, never sum role
// summaries (one assignment can invoke several roles).
type formationAggregate struct {
	Stack       *evalv1.HeterogeneousStackDefinition
	Assignments []*evalv1.EvaluationAssignment
	State       *runAggregateState
	Escalations *formationEscalationsRecord
}

// formationEscalationsRecord summarizes mid-flight role escalations and routing
// split across terminal formation-chat assignments (Explorer view schema 1.20.0).
type formationEscalationsRecord struct {
	EscalatedCount      uint32            `json:"escalated_count"`
	EligibleCount       uint32            `json:"eligible_count"`
	EscalationRate      float64           `json:"escalation_rate"`
	EscalationPassCount uint32            `json:"escalation_pass_count"`
	AssistantOnlyCount  uint32            `json:"assistant_only_count"`
	DirectPrimaryCount  uint32            `json:"direct_primary_count"`
	ByReason            map[string]uint32 `json:"by_reason,omitempty"`
}

type formationSummaryRecord struct {
	StackID             string                      `json:"stack_id"`
	StackDigest         string                      `json:"stack_digest"`
	ModelRoleMapping    map[string]string           `json:"model_role_mapping"`
	AssignmentTotal     uint32                      `json:"assignment_total"`
	TerminalOutcomes    map[string]uint32           `json:"terminal_outcomes"`
	PassRate            *modelPassRateRecord        `json:"pass_rate,omitempty"`
	SecurityPassRate    *modelPassRateRecord        `json:"security_pass_rate,omitempty"`
	Escalations         *formationEscalationsRecord `json:"escalations,omitempty"`
	LatencyP50MS        modelMetricValueRecord      `json:"latency_p50_ms"`
	OutputTokens        modelMetricValueRecord      `json:"output_tokens"`
	OutputThroughputP50 modelMetricValueRecord      `json:"output_throughput_p50"`
	RunSeconds          *float64                    `json:"run_seconds,omitempty"`
	ParameterCount      *uint64                     `json:"parameter_count,omitempty"`
	ArtifactSizeBytes   *uint64                     `json:"artifact_size_bytes,omitempty"`
}

func collectFormationAggregates(assignments []*evalv1.EvaluationAssignment, results map[string]*evalv1.EvaluationAssignmentResult) ([]*formationAggregate, error) {
	byID := map[string]*formationAggregate{}
	for _, assignment := range assignments {
		if !IsHeterogeneousAssignment(assignment) {
			continue
		}
		stack, err := HeterogeneousStackFromAssignment(assignment)
		if err != nil {
			return nil, err
		}
		formation := byID[stack.GetStackId()]
		if formation == nil {
			formation = &formationAggregate{Stack: stack}
			byID[stack.GetStackId()] = formation
		} else if formation.Stack.GetStackDigest() != stack.GetStackDigest() {
			return nil, fmt.Errorf("evaluation: aggregate formation %s has conflicting frozen stacks: %w", stack.GetStackId(), constants.ErrFormationStackMismatch)
		}
		formation.Assignments = append(formation.Assignments, assignment)
	}
	formations := make([]*formationAggregate, 0, len(byID))
	for _, formation := range byID {
		state, err := collectAssignmentAggregateState(formation.Assignments, results)
		if err != nil {
			return nil, err
		}
		formation.State = state
		formation.Escalations = collectFormationEscalations(formation.Assignments, results)
		formations = append(formations, formation)
	}
	sort.Slice(formations, func(i, j int) bool { return formations[i].Stack.GetStackId() < formations[j].Stack.GetStackId() })
	return formations, nil
}

func buildFormationSummaryRecords(state *runAggregateState) []formationSummaryRecord {
	var records []formationSummaryRecord
	for _, formation := range state.Formations {
		s := formation.State
		record := formationSummaryRecord{
			StackID: formation.Stack.GetStackId(), StackDigest: formation.Stack.GetStackDigest(),
			ModelRoleMapping: buildModelRoleMapping(s), AssignmentTotal: s.Scheduled,
			TerminalOutcomes: aggregateTerminalOutcomes(s),
			PassRate:         judgedPassRate(s.Passed, s.Judged), SecurityPassRate: judgedPassRate(s.SecurityPassed, s.SecurityJudged),
			Escalations:         formation.Escalations,
			LatencyP50MS:        modelMetricFromRunMetric(s.Headline.LatencyP50MS),
			OutputTokens:        modelMetricFromRunMetric(s.Headline.OutputTokensP50),
			OutputThroughputP50: modelMetricFromRunMetric(s.Headline.OutputThroughputP50), RunSeconds: s.RunSeconds,
		}
		// Count each installed variant once even if it occupies multiple slots.
		// An unknown member specification makes the whole total unavailable.
		seen := map[string]bool{}
		var parameters, artifacts uint64
		parametersKnown, artifactsKnown := true, true
		for _, bucket := range s.VariantRoles {
			if seen[bucket.VariantID] {
				continue
			}
			seen[bucket.VariantID] = true
			parametersKnown = parametersKnown && bucket.ParameterCount > 0
			artifactsKnown = artifactsKnown && bucket.ArtifactSizeBytes > 0
			parameters += bucket.ParameterCount
			artifacts += bucket.ArtifactSizeBytes
		}
		if parametersKnown {
			record.ParameterCount = &parameters
		}
		if artifactsKnown {
			record.ArtifactSizeBytes = &artifacts
		}
		records = append(records, record)
	}
	return records
}

func judgedPassRate(passed, judged uint32) *modelPassRateRecord {
	if judged == 0 {
		return nil
	}
	estimate := float64(passed) / float64(judged)
	return &modelPassRateRecord{Estimate: estimate, Lower: estimate, Upper: estimate, Denominator: judged}
}

func collectFormationEscalations(assignments []*evalv1.EvaluationAssignment, results map[string]*evalv1.EvaluationAssignmentResult) *formationEscalationsRecord {
	var (
		eligible       uint32
		escalated      uint32
		escalationPass uint32
		assistantOnly  uint32
		directPrimary  uint32
		byReason       = map[string]uint32{}
	)
	for _, assignment := range assignments {
		if assignment == nil || !IsFormationChatAssignment(assignment) {
			continue
		}
		result := results[assignment.GetAssignmentId()]
		lifecycle := assignment.GetLifecycleStatus()
		if result != nil {
			lifecycle = result.GetLifecycleStatus()
		} else if !assignmentLifecycleIsTerminal(lifecycle) {
			continue
		}
		terminalStatus, err := AssignmentTerminalOutcome(lifecycle, result)
		if err != nil {
			continue
		}
		eligible++
		passed := terminalStatus == TerminalOutcomeCompleted
		if result == nil {
			continue
		}
		escs := result.GetEscalations()
		if len(escs) > 0 {
			escalated++
			if passed {
				escalationPass++
			}
			for _, rec := range escs {
				if rec == nil {
					continue
				}
				reason := rec.GetReason()
				if reason == operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_UNSPECIFIED {
					reason = agentpersona.FormationEscalationReasonToProto(rec.GetReasonCode())
				}
				if code := agentpersona.FormationEscalationReasonCode(reason); code != "" {
					byReason[code]++
				}
			}
			continue
		}
		sawAssistant, sawPrimary := false, false
		for _, inf := range scoredInferenceRecords(result.GetModelInferences()) {
			if inf == nil {
				continue
			}
			switch inf.GetModelRole() {
			case evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT:
				sawAssistant = true
			case evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY:
				sawPrimary = true
			}
		}
		switch {
		case sawAssistant && !sawPrimary:
			assistantOnly++
		case sawPrimary && !sawAssistant:
			directPrimary++
		}
	}
	if eligible == 0 {
		return nil
	}
	rec := &formationEscalationsRecord{
		EscalatedCount:      escalated,
		EligibleCount:       eligible,
		EscalationRate:      float64(escalated) / float64(eligible),
		EscalationPassCount: escalationPass,
		AssistantOnlyCount:  assistantOnly,
		DirectPrimaryCount:  directPrimary,
	}
	if len(byReason) > 0 {
		rec.ByReason = byReason
	}
	return rec
}

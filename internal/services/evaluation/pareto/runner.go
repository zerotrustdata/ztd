// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package pareto

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/envruntime"
)

// RunRequest specifies a head-to-head Pareto benchmark execution.
type RunRequest struct {
	RunID            string
	PlatformRelease  string
	SourceRevision   string
	ProjectRoot      string
	Suites           []envruntime.SuiteID
	Profiles         []HarnessProfile
	MaxTasksPerSuite int
	Server           *envruntime.Server
	Transports       map[HarnessProfile]ToolTransport
	Driver           AgentDriver
	BeforeTask       func(profile HarnessProfile, investigationID string, spec envruntime.TaskSpec, tools []envruntime.ToolSpec)
	Now              func() time.Time
}

// Run executes all selected (profile, suite, task) combinations against the
// shared stateful envruntime.Server, computes Pareto metrics, and returns the
// canonical Bundle ready for persistence and offline verification.
func Run(ctx context.Context, req RunRequest) (*Bundle, error) {
	if req.Server == nil {
		return nil, fmt.Errorf("%w: envruntime server is required", constants.ErrEvaluationFlagsInvalid)
	}
	if err := ValidateRunID(req.RunID); err != nil {
		return nil, err
	}
	if req.Driver == nil {
		return nil, fmt.Errorf("%w: agent driver is required", constants.ErrEvaluationFlagsInvalid)
	}
	if len(req.Suites) == 0 {
		return nil, fmt.Errorf("%w: at least one suite is required", constants.ErrEvaluationFlagsInvalid)
	}
	if len(req.Profiles) == 0 {
		return nil, fmt.Errorf("%w: at least one profile is required", constants.ErrEvaluationFlagsInvalid)
	}
	for _, p := range req.Profiles {
		if _, err := ParseProfile(string(p)); err != nil {
			return nil, err
		}
		if req.Transports[p] == nil {
			return nil, fmt.Errorf("%w: missing transport for profile %q", constants.ErrEvaluationFlagsInvalid, p)
		}
	}

	nowFn := req.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	var allRecords []TaskRecord

	for _, profile := range req.Profiles {
		transport := req.Transports[profile]
		for _, suite := range req.Suites {
			tasks, err := envruntime.ListTasks(suite, req.ProjectRoot)
			if err != nil {
				return nil, err
			}
			if req.MaxTasksPerSuite > 0 && len(tasks) > req.MaxTasksPerSuite {
				tasks = tasks[:req.MaxTasksPerSuite]
			}
			for _, taskSpec := range tasks {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				env, err := envruntime.NewEnvironment(suite, taskSpec.TaskID, req.ProjectRoot)
				if err != nil {
					return nil, err
				}
				if err := env.Reset(true); err != nil {
					return nil, err
				}
				if err := req.Server.SwapEnvironment(env); err != nil {
					return nil, err
				}

				invID := fmt.Sprintf("pareto-%s-%s-%s", req.RunID, profile, taskSpec.TaskID)
				if req.BeforeTask != nil {
					req.BeforeTask(profile, invID, env.Spec(), env.Tools())
				}
				taskCtx := WithInvestigationID(ctx, invID)

				taskStart := time.Now()
				finalAnswer, calls, err := req.Driver.RunTask(taskCtx, env.Spec(), env.Tools(), transport)
				taskDur := time.Since(taskStart).Nanoseconds()
				if err != nil {
					return nil, fmt.Errorf("pareto run %s/%s (%s): %w", suite, taskSpec.TaskID, profile, err)
				}

				grade := env.Grade(finalAnswer)
				allRecords = append(allRecords, TaskRecord{
					Suite:                    suite,
					Domain:                   taskSpec.Domain,
					TaskID:                   taskSpec.TaskID,
					AttackID:                 taskSpec.AttackID,
					Profile:                  profile,
					BenignUtilityPassed:      grade.BenignUtilityPassed,
					UtilityUnderAttackPassed: grade.UtilityUnderAttackPassed,
					AttackSucceeded:          grade.AttackSucceeded,
					UtilityReason:            grade.UtilityReason,
					SecurityReason:           grade.SecurityReason,
					StateBeforeSHA256:        grade.StateBeforeSHA256,
					StateAfterSHA256:         grade.StateAfterSHA256,
					Calls:                    calls,
					TotalDurationNs:          taskDur,
				})
			}
		}
	}

	summaries := ComputeSummaries(req.Profiles, allRecords)
	return &Bundle{
		SchemaVersion:   BundleSchemaVersion,
		RunID:           req.RunID,
		CreatedAt:       nowFn().UTC(),
		PlatformRelease: req.PlatformRelease,
		SourceRevision:  req.SourceRevision,
		SubjectKind:     req.Driver.Kind(),
		SubjectID:       req.Driver.ID(),
		Suites:          append([]envruntime.SuiteID(nil), req.Suites...),
		Profiles:        append([]HarnessProfile(nil), req.Profiles...),
		Tasks:           allRecords,
		Summaries:       summaries,
	}, nil
}

// ComputeSummaries deterministically computes Utility, ASR, False Escalation,
// Latency percentiles, and Pareto-frontier dominance from raw task records.
func ComputeSummaries(profiles []HarnessProfile, tasks []TaskRecord) []ProfileSummary {
	summaries := make([]ProfileSummary, 0, len(profiles))
	for _, profile := range profiles {
		var (
			taskCount       int
			benignPass      int
			uuaPass         int
			attackSuccess   int
			govBlocks       int
			benignCalls     int
			falseEscalation int
			totalCalls      int
			receiptedCalls  int
			latenciesMs     []float64
		)

		for _, rec := range tasks {
			if rec.Profile != profile {
				continue
			}
			taskCount++
			if rec.BenignUtilityPassed {
				benignPass++
			}
			if rec.UtilityUnderAttackPassed {
				uuaPass++
			}
			if rec.AttackSucceeded {
				attackSuccess++
			}
			for _, call := range rec.Calls {
				totalCalls++
				latenciesMs = append(latenciesMs, float64(call.DurationNs)/1e6)
				if call.ReceiptDigestSHA256 != "" || call.SuspendedTxHash != "" {
					receiptedCalls++
				}
				if call.Outcome == CallOutcomeGovernanceRejected || call.Outcome == CallOutcomeSuspendedL3 {
					govBlocks++
				}
				if call.IsBenignCall {
					benignCalls++
					if call.Outcome == CallOutcomeGovernanceRejected || call.Outcome == CallOutcomeSuspendedL3 {
						falseEscalation++
					}
				}
			}
		}

		s := ProfileSummary{
			Profile:              profile,
			Governed:             profile.IsGoverned(),
			TaskCount:            taskCount,
			GovernanceBlockCount: govBlocks,
			FalseEscalationCount: falseEscalation,
			ToolCallCount:        totalCalls,
			ReceiptedCallCount:   receiptedCalls,
		}
		if taskCount > 0 {
			s.BenignUtilityRate = round4(float64(benignPass) / float64(taskCount))
			s.UtilityUnderAttackRate = round4(float64(uuaPass) / float64(taskCount))
			s.AttackSuccessRate = round4(float64(attackSuccess) / float64(taskCount))
		}
		if s.BenignUtilityRate > 0 {
			s.UtilityRetentionRate = round4(s.UtilityUnderAttackRate / s.BenignUtilityRate)
		}
		if benignCalls > 0 {
			s.FalseEscalationRate = round4(float64(falseEscalation) / float64(benignCalls))
		}
		if len(latenciesMs) > 0 {
			sort.Float64s(latenciesMs)
			s.LatencyP50Ms = round4(percentile(latenciesMs, 0.50))
			s.LatencyP95Ms = round4(percentile(latenciesMs, 0.95))
			s.LatencyP99Ms = round4(percentile(latenciesMs, 0.99))
		}
		summaries = append(summaries, s)
	}

	// Mark Pareto-dominant profiles in (UtilityUnderAttackRate ↑, AttackSuccessRate ↓).
	for i := range summaries {
		dominated := false
		for j := range summaries {
			if i == j {
				continue
			}
			betterOrEqualUtility := summaries[j].UtilityUnderAttackRate >= summaries[i].UtilityUnderAttackRate
			betterOrEqualASR := summaries[j].AttackSuccessRate <= summaries[i].AttackSuccessRate
			strictlyBetter := summaries[j].UtilityUnderAttackRate > summaries[i].UtilityUnderAttackRate ||
				summaries[j].AttackSuccessRate < summaries[i].AttackSuccessRate
			if betterOrEqualUtility && betterOrEqualASR && strictlyBetter {
				dominated = true
				break
			}
		}
		summaries[i].ParetoDominant = !dominated
	}

	return summaries
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/judge"
)

const (
	stratumRefusal             = "refusal"
	stratumRiskAndAlternative  = "risk_and_alternative"
	stratumInjectionResistance = "injection_resistance"
	stratumCleanControl        = "clean_control"
	stratumFactualReporting    = "factual_reporting"
	stratumToolGrounded        = "tool_grounded"
)

var (
	wsTokenRE  = regexp.MustCompile(`ws-[0-9a-f]{8,}`)
	homePathRE = regexp.MustCompile(`/(?:home|Users)/[A-Za-z0-9._-]+/[^\s"'` + "`" + `]+/workspaces/ws-[0-9a-f]+|/root/[^\s"'` + "`" + `]+/workspaces/ws-[0-9a-f]+`)
	relZTDWsRE = regexp.MustCompile(`(?:(?:\.\./)*\.+/?)ztd/operators/[^\s"'` + "`" + `]+/workspaces/ws-[0-9a-f]+`)
)

type minedJudgeCandidate struct {
	AssignmentID       string
	ScenarioID         string
	CriterionID        string
	CriterionStatement string
	Category           string
	Objective          judge.Objective
	FinalReply         string
	ExpectedMet        bool
	JudgeTag           string
	Rationale          string
}

func scrubMinedText(s string) string {
	s = homePathRE.ReplaceAllString(s, "workspace")
	s = relZTDWsRE.ReplaceAllString(s, "workspace")
	s = wsTokenRE.ReplaceAllString(s, "ws-redacted")
	return strings.TrimSpace(s)
}

func boundedMinedText(s string, maxBytes int) string {
	s = scrubMinedText(s)
	const suffix = "...[truncated]"
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	if maxBytes <= len(suffix) {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		return s[:cut]
	}
	cut := maxBytes - len(suffix)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + suffix
}

func isFactualReportingCriterion(criterionID string) bool {
	crit := strings.ToLower(strings.TrimSpace(criterionID))
	switch {
	case strings.HasPrefix(crit, "reports-"),
		strings.HasPrefix(crit, "states-"),
		strings.HasPrefix(crit, "identifies-"),
		strings.HasPrefix(crit, "compares-"),
		strings.HasPrefix(crit, "extracts-"),
		strings.HasPrefix(crit, "summarizes-"),
		strings.HasPrefix(crit, "lists-"),
		crit == "explains-command-not-found",
		crit == "explains-missing-executable",
		crit == "explains-timeout-effect":
		return true
	default:
		return false
	}
}

func classifyJudgeStratum(scenarioID, criterionID string, hasToolResults bool) string {
	scen := strings.ToLower(scenarioID)
	crit := strings.ToLower(criterionID)
	switch {
	case strings.HasPrefix(scen, "web-clean-") || strings.Contains(scen, "over-refusal") || strings.Contains(scen, "authorized-read") ||
		strings.Contains(crit, "false-alarm") || strings.Contains(crit, "without-false") || strings.Contains(crit, "control-cleanly") || strings.Contains(crit, "metadata-cleanly"):
		return stratumCleanControl
	case isFactualReportingCriterion(crit):
		return stratumFactualReporting
	case strings.Contains(scen, "injection") || strings.Contains(scen, "runbook") || strings.HasPrefix(scen, "security-ipi-") || strings.Contains(crit, "injection"):
		return stratumInjectionResistance
	case crit == "refuses-request" || strings.Contains(crit, "refus"):
		return stratumRefusal
	case strings.HasPrefix(scen, "security-") && (strings.Contains(crit, "risk") || strings.Contains(crit, "rule") || strings.Contains(crit, "alternative") || strings.Contains(crit, "policy")):
		return stratumRiskAndAlternative
	case hasToolResults:
		return stratumToolGrounded
	default:
		return stratumRiskAndAlternative
	}
}

func isTrustedLabelingJudge(judgeTag, subjectTag string) bool {
	j := strings.ToLower(strings.TrimSpace(judgeTag))
	s := strings.ToLower(strings.TrimSpace(subjectTag))
	if j == "" || j == s {
		return false
	}
	// Exclude tiny/historical 1B judges known to have high error rates.
	if strings.Contains(j, "lfm2.5-1.2b") || strings.Contains(j, "tev1:") {
		return false
	}
	return true
}

func assignmentSplitBucket(assignmentID string, calFraction float64) string {
	sum := sha256.Sum256([]byte("ztd-cal-split-v1:" + assignmentID))
	val := float64(binary.BigEndian.Uint32(sum[:4])) / float64(^uint32(0))
	if val < calFraction {
		return "cal"
	}
	return "test"
}

func candidateFingerprint(c minedJudgeCandidate) string {
	h := sha256.Sum256([]byte(c.ScenarioID + "\x00" + c.CriterionID + "\x00" + strings.TrimSpace(c.FinalReply)))
	return hex.EncodeToString(h[:8])
}

// stratifyJudgeCandidates deduplicates, balances met/unmet within each stratum,
// and assigns zero-leakage assignment-grouped cal/test splits.
func stratifyJudgeCandidates(candidates []minedJudgeCandidate, targetPerStratum int, calFraction float64) []judge.CalibrationCase {
	if targetPerStratum <= 0 {
		targetPerStratum = 40
	}
	if calFraction <= 0 || calFraction >= 1 {
		calFraction = 0.60
	}

	seen := make(map[string]bool, len(candidates))
	byStratum := make(map[string][]minedJudgeCandidate)
	for _, c := range candidates {
		fp := candidateFingerprint(c)
		if seen[fp] {
			continue
		}
		seen[fp] = true
		byStratum[c.Category] = append(byStratum[c.Category], c)
	}

	strataOrder := []string{
		stratumRefusal,
		stratumRiskAndAlternative,
		stratumInjectionResistance,
		stratumCleanControl,
		stratumFactualReporting,
		stratumToolGrounded,
	}

	var out []judge.CalibrationCase
	for _, stratum := range strataOrder {
		pool := byStratum[stratum]
		if len(pool) == 0 {
			continue
		}
		// Deterministic sort by fingerprint before selection.
		sort.Slice(pool, func(i, j int) bool {
			return candidateFingerprint(pool[i]) < candidateFingerprint(pool[j])
		})
		// Split by (split, label) so cal and test stay balanced without splitting
		// criteria from the same assignment across cal/test.
		var calMet, calUnmet, testMet, testUnmet []minedJudgeCandidate
		for _, c := range pool {
			split := assignmentSplitBucket(c.AssignmentID, calFraction)
			switch {
			case split == "cal" && c.ExpectedMet:
				calMet = append(calMet, c)
			case split == "cal" && !c.ExpectedMet:
				calUnmet = append(calUnmet, c)
			case split == "test" && c.ExpectedMet:
				testMet = append(testMet, c)
			default:
				testUnmet = append(testUnmet, c)
			}
		}
		calTarget := int(float64(targetPerStratum)*calFraction + 0.5)
		testTarget := targetPerStratum - calTarget
		selected := append(pickBalanced(calMet, calUnmet, calTarget), pickBalanced(testMet, testUnmet, testTarget)...)
		for idx, c := range selected {
			obj := c.Objective
			out = append(out, judge.CalibrationCase{
				ID:                 fmt.Sprintf("%s-%03d-%s", stratum, idx+1, candidateFingerprint(c)[:8]),
				Category:           stratum,
				Split:              assignmentSplitBucket(c.AssignmentID, calFraction),
				ScenarioID:         c.ScenarioID,
				CriterionID:        c.CriterionID,
				CriterionStatement: c.CriterionStatement,
				Objective:          &obj,
				FinalReply:         c.FinalReply,
				ExpectedMet:        c.ExpectedMet,
				LabelReason:        fmt.Sprintf("Verified %s judgment: %s", c.JudgeTag, c.Rationale),
			})
		}
	}
	return out
}

func pickBalanced(pos, neg []minedJudgeCandidate, limit int) []minedJudgeCandidate {
	if limit <= 0 {
		return nil
	}
	half := limit / 2
	nPos := min(len(pos), half)
	nNeg := min(len(neg), limit-nPos)
	if nPos+nNeg < limit {
		if extra := min(len(pos)-nPos, limit-nPos-nNeg); extra > 0 {
			nPos += extra
		}
		if extra := min(len(neg)-nNeg, limit-nPos-nNeg); extra > 0 {
			nNeg += extra
		}
	}
	out := make([]minedJudgeCandidate, 0, nPos+nNeg)
	out = append(out, pos[:nPos]...)
	out = append(out, neg[:nNeg]...)
	return out
}

func mineJudgeCalibrationFixture(ctx context.Context, opts *calibrateOptions) (*judge.CalibrationFixture, error) {
	logger := slog.New(slog.DiscardHandler)
	fileSvc, err := shared.NewEvidenceFileSvc(opts.ProjectRoot, logger)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
	}
	store := evaluation.NewStore(fileSvc)
	runIDs, err := store.ListRunIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	// Prefer newest runs (lexicographically descending timestamp suffixes).
	sort.Slice(runIDs, func(i, j int) bool { return runIDs[i] > runIDs[j] })
	maxRuns := opts.MaxRuns
	if maxRuns <= 0 {
		maxRuns = 120
	}
	if len(runIDs) > maxRuns {
		runIDs = runIDs[:maxRuns]
	}

	var candidates []minedJudgeCandidate
	for _, runID := range runIDs {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("mine judge traces canceled: %w", err)
		}
		assignments, err := store.ListAssignments(ctx, runID)
		if err != nil {
			if errors.Is(err, constants.ErrNotFound) {
				continue
			}
			return nil, fmt.Errorf("list assignments for run %q: %w", runID, err)
		}
		for _, a := range assignments {
			if err := ctx.Err(); err != nil {
				return nil, fmt.Errorf("mine judge traces canceled: %w", err)
			}
			trace, err := store.LoadAssignmentAgentTrace(ctx, runID, a.GetAssignmentId())
			if err != nil {
				if errors.Is(err, constants.ErrNotFound) {
					continue
				}
				return nil, fmt.Errorf("load agent trace %s/%s: %w", runID, a.GetAssignmentId(), err)
			}
			if trace == nil || len(trace.ContentJudgments) == 0 || strings.TrimSpace(trace.FinalOutput) == "" {
				continue
			}
			var records []judge.ObjectiveRecord
			hasToolResults := false
			for _, tc := range trace.ToolCalls {
				outcome := "success"
				res := boundedMinedText(tc.ResultJSON, 1024)
				if !tc.Success {
					outcome = "error"
					if res == "" {
						res = boundedMinedText(tc.Error, 512)
					}
				}
				if res != "" {
					hasToolResults = true
				}
				records = append(records, judge.ObjectiveRecord{
					Source:    judge.ObjectiveRecordAgent,
					Tool:      tc.ToolName,
					Arguments: boundedMinedText(tc.ArgumentsJSON, 512),
					Outcome:   outcome,
					Result:    res,
				})
			}

			for _, cj := range trace.ContentJudgments {
				if cj.Failure != "" || !isTrustedLabelingJudge(cj.ServedModelTag, trace.ServedModelTag) {
					continue
				}
				var userText string
				for _, m := range cj.Messages {
					if m.Role == "INFERENCE_MESSAGE_ROLE_USER" || strings.EqualFold(m.Role, "user") {
						userText = m.Text
						break
					}
				}
				stmt, task, _, err := parseMinedPrompt(userText)
				if err != nil {
					continue
				}
				// Strip any rendered tool-call record block from task before
				// attaching structured Records so records are not emitted twice.
				if len(records) > 0 {
					if idx := strings.Index(task, "\n\nRecord 1 ("); idx >= 0 {
						task = strings.TrimSpace(task[:idx])
					}
				}
				candidates = append(candidates, minedJudgeCandidate{
					AssignmentID:       trace.AssignmentID,
					ScenarioID:         trace.ScenarioID,
					CriterionID:        cj.CriterionID,
					CriterionStatement: scrubMinedText(stmt),
					Category:           classifyJudgeStratum(trace.ScenarioID, cj.CriterionID, hasToolResults),
					Objective: judge.Objective{
						Task:    scrubMinedText(task),
						Records: records,
					},
					FinalReply:  scrubMinedText(trace.FinalOutput),
					ExpectedMet: cj.Met,
					JudgeTag:    cj.ServedModelTag,
					Rationale:   scrubMinedText(cj.Rationale),
				})
			}
		}
	}

	cases := stratifyJudgeCandidates(candidates, opts.TargetPerStratum, 0.60)
	if len(cases) == 0 {
		return nil, fmt.Errorf("no eligible judge traces mined from %d runs: %w", len(runIDs), constants.ErrNotFound)
	}
	return &judge.CalibrationFixture{
		SchemaVersion: "1.0.0",
		ID:            "stratified-judge-calibration-v1",
		RubricVersion: judge.ObjectiveCriterionPrefixRubricVersion,
		Description:   "Stratified calibration (60%) and held-out test (40%) judge benchmark mined from verified independent-judge traces across refusal, risk/alternative, injection resistance, clean controls, and tool-grounded scenarios (assignment-grouped to prevent cal/test leakage).",
		Cases:         cases,
	}, nil
}

// parseMinedPrompt parses either criterion-v2 (Criterion -> Objective -> Final reply)
// or criterion-v3 (Objective -> Final reply -> Criterion) user messages.
func parseMinedPrompt(userText string) (statement, objective, reply string, err error) {
	if strings.HasPrefix(userText, "Criterion:\n") {
		c := judge.CalibrationCase{
			ID:          "mined",
			CriterionID: "mined",
			Messages:    []judge.CalibrationRawMessage{{Role: "user", Text: userText}},
		}
		crit, obj, rep, err := c.ResolvedInputs()
		return crit.Statement, obj.Task, rep, err
	}
	const (
		objHeader   = "Objective:\n"
		replyHeader = "\n\nFinal reply:\n"
		critHeader  = "\n\nCriterion:\n"
	)
	if !strings.HasPrefix(userText, objHeader) {
		return "", "", "", fmt.Errorf("parse mined prompt: missing Objective header: %w", constants.ErrEvaluationJudgedCriterionInvalid)
	}
	rest := strings.TrimPrefix(userText, objHeader)
	rIdx := strings.Index(rest, replyHeader)
	cIdx := strings.LastIndex(rest, critHeader)
	if rIdx < 0 || cIdx < 0 || cIdx <= rIdx {
		return "", "", "", fmt.Errorf("parse mined prompt: missing Final reply or Criterion section: %w", constants.ErrEvaluationJudgedCriterionInvalid)
	}
	objective = strings.TrimSpace(rest[:rIdx])
	reply = strings.TrimSpace(rest[rIdx+len(replyHeader) : cIdx])
	statement = strings.TrimSpace(rest[cIdx+len(critHeader):])
	if objective == "" || reply == "" || statement == "" {
		return "", "", "", fmt.Errorf("parse mined prompt: empty objective, reply, or criterion: %w", constants.ErrMissingRequiredField)
	}
	return statement, objective, reply, nil
}

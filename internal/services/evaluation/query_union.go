// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"errors"
	"fmt"
	stdfs "io/fs"
	"runtime"
	"strings"
	"sync/atomic"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pkg/fanout"
)

const minQueryUnionBranches = 2

type queryUnionRunTarget struct {
	target        queryRunTarget
	branchIndices []int
}

type unionRunScanOutput struct {
	byBranch    [][]QueryTraceRecord
	tracesRead  int
	parseErrors int
	runErr      bool
	err         error
}

// ValidateQueryUnionOptions checks invariants across a union query and all of
// its branches before scanning begins.
func ValidateQueryUnionOptions(opts QueryUnionOptions) error {
	if len(opts.Branches) < minQueryUnionBranches {
		return fmt.Errorf("evaluation: query union requires at least %d branches (got %d): %w",
			minQueryUnionBranches, len(opts.Branches), constants.ErrEvaluationFlagsInvalid)
	}
	if opts.Limit < 0 {
		return fmt.Errorf("evaluation: query --limit must be non-negative: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if opts.Offset < 0 {
		return fmt.Errorf("evaluation: query --offset must be non-negative: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if opts.StripSystemInstructions && opts.SystemInstructions != "" {
		return fmt.Errorf("evaluation: query --strip-system-instructions cannot be combined with --alt-system: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if _, err := NormalizeConversationFormat(opts.ConversationFormat); err != nil {
		return err
	}
	if opts.SMPO.MaxPairsPerScenario < 0 || opts.SMPO.MaxChosenThinkChars < 0 || opts.SMPO.MaxPairs < 0 {
		return fmt.Errorf("evaluation: query SMPO bounds must be non-negative: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if opts.SMPO.AllowThinkingDivergence && !opts.SMPO.ThinkingHygiene {
		return fmt.Errorf("evaluation: query --allow-thinking-divergence requires --thinking-hygiene: %w", constants.ErrEvaluationFlagsInvalid)
	}
	for i, b := range opts.Branches {
		if len(b.Options.GroupBy) > 0 {
			return fmt.Errorf("evaluation: query union branch %d: --group-by cannot be set inside a branch (pass it on the outer query instead): %w",
				i+1, constants.ErrEvaluationFlagsInvalid)
		}
		if err := ValidateQueryOptions(b.Options); err != nil {
			return fmt.Errorf("evaluation: query union branch %d: %w", i+1, err)
		}
	}
	return nil
}

// ExecuteUnion runs two or more independent query branches in a single pass
// over the evaluation store, applies each branch's own deduplication,
// stratification, sorting, and limit window while preventing duplicate
// (run_id, assignment_id) overlap across branches, and combines the branch
// selections into one QueryResult (proportionally interleaved by default).
func (q *QueryService) ExecuteUnion(ctx context.Context, opts QueryUnionOptions) (*QueryResult, error) {
	if q == nil || q.files == nil {
		return nil, fmt.Errorf("evaluation: query union: file service: %w", constants.ErrMissingRequiredField)
	}
	if err := ValidateQueryUnionOptions(opts); err != nil {
		return nil, err
	}

	// Copy branches so excludedScenarioIDs and inherited settings do not mutate caller structs.
	branches := make([]QueryUnionBranch, len(opts.Branches))
	copy(branches, opts.Branches)

	excludedSuites, err := q.resolveUnionExcludedSuites(ctx, opts.ExcludeSuites, branches)
	if err != nil {
		return nil, err
	}

	targets, activeCount, archivedCount, err := q.discoverUnionRuns(ctx, branches)
	if err != nil {
		return nil, err
	}

	concurrency := opts.Concurrency
	if concurrency <= 0 {
		concurrency = min(runtime.NumCPU(), defaultQueryMaxConcurrency)
		if concurrency < 1 {
			concurrency = 1
		}
	}

	catalogs := newQueryCatalogCache(q.files)
	var (
		runsDone    atomic.Int64
		tracesRead  atomic.Int64
		matchedCnt  atomic.Int64
		parseErrors atomic.Int64
	)

	outputs := fanout.Run(len(targets), concurrency, func(i int) unionRunScanOutput {
		if ctx.Err() != nil {
			return unionRunScanOutput{err: ctx.Err()}
		}
		out := q.scanRunForBranches(ctx, targets[i], branches, opts.StrictTraceDecode, opts.StripSystemInstructions, catalogs)
		tracesRead.Add(int64(out.tracesRead))
		var runMatched int64
		for _, list := range out.byBranch {
			runMatched += int64(len(list))
		}
		matchedCnt.Add(runMatched)
		parseErrors.Add(int64(out.parseErrors))
		done := int(runsDone.Add(1))
		if opts.Progress != nil {
			opts.Progress(QueryProgress{
				RunsDone:    done,
				TotalRuns:   len(targets),
				TracesRead:  int(tracesRead.Load()),
				Matched:     int(matchedCnt.Load()),
				ParseErrors: int(parseErrors.Load()),
			})
		}
		return out
	})

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("evaluation: query union cancelled: %w", err)
	}

	stats := queryScanStats{
		ActiveRunsScanned:   activeCount,
		ArchivedRunsScanned: archivedCount,
	}
	rawByBranch := make([][]QueryTraceRecord, len(branches))
	for _, out := range outputs {
		if out.err != nil {
			return nil, out.err
		}
		stats.TotalTracesScanned += out.tracesRead
		stats.ParseErrors += out.parseErrors
		if out.runErr {
			stats.RunErrors++
		}
		for bi, recs := range out.byBranch {
			if len(recs) > 0 {
				rawByBranch[bi] = append(rawByBranch[bi], recs...)
			}
		}
	}

	claimed := make(map[string]bool)
	branchPicks := make([][]QueryTraceRecord, len(branches))
	branchSummaries := make([]QueryUnionBranchSummary, len(branches))
	branchMaxThinking := make(map[string]int, len(branches))
	branchIndexByLabel := make(map[string]int, len(branches))

	for i, branch := range branches {
		label := unionBranchLabel(i, branch)
		bopts := branch.Options
		recs := rawByBranch[i]
		matched := len(recs)
		stats.TotalMatched += matched

		if bopts.Dedup {
			dedupSort := []SortKey{{Field: SortFieldScore, Direction: SortDesc}}
			if len(bopts.Sort) > 0 && len(bopts.Stratify) == 0 {
				dedupSort = bopts.Sort
			}
			SortRecords(recs, dedupSort)
			recs = DeduplicateRecords(recs)
		}
		afterDedup := len(recs)
		stats.TotalAfterDedup += afterDedup

		// Drop traces already claimed by an earlier branch before stratification
		// and limit slicing so later branches still fill their target quota with
		// unique traces.
		overlapSkipped := 0
		if len(claimed) > 0 && len(recs) > 0 {
			unique := make([]QueryTraceRecord, 0, len(recs))
			for _, rec := range recs {
				if claimed[unionRecordIdentity(rec)] {
					overlapSkipped++
					continue
				}
				unique = append(unique, rec)
			}
			recs = unique
		}

		if len(bopts.Stratify) > 0 {
			recs = StratifyRecords(recs, bopts)
		}
		if len(bopts.Sort) > 0 {
			SortRecords(recs, bopts.Sort)
		} else {
			SortRecords(recs, []SortKey{
				{Field: SortFieldCompletedAt, Direction: SortDesc},
				{Field: SortFieldRun, Direction: SortAsc},
				{Field: SortFieldAssignment, Direction: SortAsc},
			})
		}
		recs = sliceWindow(recs, bopts.Offset, bopts.Limit)

		for idx := range recs {
			recs[idx].QueryBranch = label
			claimed[unionRecordIdentity(recs[idx])] = true
		}

		branchPicks[i] = recs
		branchMaxThinking[label] = bopts.Filter.MaxThinkingChars
		branchIndexByLabel[label] = i
		branchSummaries[i] = QueryUnionBranchSummary{
			Index:          i + 1,
			Label:          label,
			Query:          strings.TrimSpace(branch.Query),
			Matched:        matched,
			AfterDedup:     afterDedup,
			OverlapSkipped: overlapSkipped,
			Selected:       len(recs),
		}
	}

	// Grouped aggregation over the unioned selection.
	if len(opts.GroupBy) > 0 {
		combined := concatBranchRecords(branchPicks)
		groups, err := AggregateRecords(combined, opts.GroupBy, opts.Sort)
		if err != nil {
			return nil, err
		}
		groups = sliceWindow(groups, opts.Offset, opts.Limit)
		summary := BuildQuerySummary(combined, stats)
		summary.ExcludedSuites = excludedSuites
		summary.Branches = branchSummaries
		return &QueryResult{
			Summary: summary,
			Groups:  groups,
		}, nil
	}

	var records []QueryTraceRecord
	if opts.ConcatOrder {
		records = concatBranchRecords(branchPicks)
	} else {
		records = interleaveBranchRecords(branchPicks)
	}

	if len(opts.Sort) > 0 {
		SortRecords(records, opts.Sort)
	}
	records = sliceWindow(records, opts.Offset, opts.Limit)

	if opts.IncludeConversation || opts.IncludeSMPO {
		if err := q.attachConversations(ctx, records, CuratedConversationOptions{
			Format:                  opts.ConversationFormat,
			SanitizeWorkspacePaths:  opts.SanitizeWorkspacePaths,
			StripSystemInstructions: opts.StripSystemInstructions,
			SystemInstructions:      opts.SystemInstructions,
		}); err != nil {
			return nil, err
		}
		filtered := records[:0]
		for _, rec := range records {
			capChars := branchMaxThinking[rec.QueryBranch]
			if capChars > 0 && rec.Conversation != nil && conversationExceedsMaxThinking(rec.Conversation, capChars) {
				continue
			}
			filtered = append(filtered, rec)
		}
		records = filtered
	}

	// Recompute final per-branch Selected counts after outer windowing and
	// post-materialization thinking-cap filtering.
	for i := range branchSummaries {
		branchSummaries[i].Selected = 0
	}
	for _, rec := range records {
		if idx, ok := branchIndexByLabel[rec.QueryBranch]; ok {
			branchSummaries[idx].Selected++
		}
	}

	var smpoPairs []CuratedSMPOPair
	if opts.IncludeSMPO {
		smpoPairs = buildUnionSMPOPairs(branches, records, opts.SMPO)
	}

	summary := BuildQuerySummary(records, stats)
	summary.ExcludedSuites = excludedSuites
	summary.Branches = branchSummaries
	return &QueryResult{
		Summary:   summary,
		Records:   records,
		SMPOPairs: smpoPairs,
	}, nil
}

func unionRecordIdentity(rec QueryTraceRecord) string {
	return rec.RunID + "|" + rec.AssignmentID
}

func branchHasSMPOOverrides(smpo CuratedSMPOOptions) bool {
	return smpo.MaxPairs > 0 ||
		smpo.MaxPairsPerScenario > 0 ||
		smpo.MaxChosenThinkChars > 0 ||
		len(smpo.ChosenModels) > 0 ||
		len(smpo.RejectedModels) > 0
}

func mergeBranchSMPOOptions(outer, branch CuratedSMPOOptions) CuratedSMPOOptions {
	out := outer
	// Do not apply the outer total pair cap inside each individual branch;
	// outer.MaxPairs caps the combined union after per-branch selection.
	out.MaxPairs = branch.MaxPairs
	if len(branch.ChosenModels) > 0 {
		out.ChosenModels = branch.ChosenModels
	}
	if len(branch.RejectedModels) > 0 {
		out.RejectedModels = branch.RejectedModels
	}
	if branch.MaxPairsPerScenario > 0 {
		out.MaxPairsPerScenario = branch.MaxPairsPerScenario
	}
	if branch.MaxChosenThinkChars > 0 {
		out.MaxChosenThinkChars = branch.MaxChosenThinkChars
	}
	if branch.ThinkingHygiene {
		out.ThinkingHygiene = true
	}
	if branch.AllowThinkingDivergence {
		out.AllowThinkingDivergence = true
	}
	if branch.RequireBothThink {
		out.RequireBothThink = true
	}
	return out
}

func buildUnionSMPOPairs(branches []QueryUnionBranch, records []QueryTraceRecord, outerSMPO CuratedSMPOOptions) []CuratedSMPOPair {
	perBranch := false
	for _, b := range branches {
		if branchHasSMPOOverrides(b.Options.SMPO) {
			perBranch = true
			break
		}
	}
	if !perBranch {
		return BuildCuratedSMPOPairs(records, outerSMPO)
	}

	byBranch := make(map[string][]QueryTraceRecord, len(branches))
	for _, rec := range records {
		byBranch[rec.QueryBranch] = append(byBranch[rec.QueryBranch], rec)
	}

	seenPair := make(map[string]bool)
	var combined []CuratedSMPOPair
	for i, branch := range branches {
		label := unionBranchLabel(i, branch)
		branchRecs := byBranch[label]
		if len(branchRecs) == 0 {
			continue
		}
		bOpts := mergeBranchSMPOOptions(outerSMPO, branch.Options.SMPO)
		pairs := BuildCuratedSMPOPairs(branchRecs, bOpts)
		for _, pair := range pairs {
			key := pair.ChosenRunID + "|" + pair.ChosenAssignmentID + "|" + pair.RejectedRunID + "|" + pair.RejectedAssignmentID
			if seenPair[key] {
				continue
			}
			seenPair[key] = true
			combined = append(combined, pair)
		}
	}
	if outerSMPO.MaxPairs > 0 && len(combined) > outerSMPO.MaxPairs {
		combined = selectBalancedSMPOPairs(combined, outerSMPO.MaxPairs)
	}
	return combined
}

func unionBranchLabel(index int, branch QueryUnionBranch) string {
	if trimmed := strings.TrimSpace(branch.Label); trimmed != "" {
		return trimmed
	}
	if branch.Options.Preset != "" {
		return fmt.Sprintf("%d:%s", index+1, branch.Options.Preset)
	}
	return fmt.Sprintf("branch-%d", index+1)
}

func (q *QueryService) resolveUnionExcludedSuites(
	ctx context.Context,
	globalSuites []string,
	branches []QueryUnionBranch,
) ([]QueryExcludedSuite, error) {
	seenGlobal := make(map[string]QueryExcludedSuite)
	var allExcluded []QueryExcludedSuite
	for i := range branches {
		merged := make([]string, 0, len(globalSuites)+len(branches[i].Options.Filter.ExcludeSuites))
		merged = append(merged, globalSuites...)
		merged = append(merged, branches[i].Options.Filter.ExcludeSuites...)
		branches[i].Options.Filter.ExcludeSuites = merged
		resolved, err := q.resolveExcludedSuites(ctx, &branches[i].Options.Filter)
		if err != nil {
			return nil, fmt.Errorf("evaluation: query union branch %d: %w", i+1, err)
		}
		for _, es := range resolved {
			if _, ok := seenGlobal[es.SuiteID]; !ok {
				seenGlobal[es.SuiteID] = es
				allExcluded = append(allExcluded, es)
			}
		}
	}
	return allExcluded, nil
}

func (q *QueryService) discoverUnionRuns(
	ctx context.Context,
	branches []QueryUnionBranch,
) ([]queryUnionRunTarget, int, int, error) {
	type runKey struct {
		archived bool
		runID    string
	}
	indexByKey := make(map[runKey]int)
	var targets []queryUnionRunTarget
	activeCount := 0
	archivedCount := 0

	for bi, branch := range branches {
		branchTargets, _, _, err := q.discoverRuns(ctx, branch.Options.Filter)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("evaluation: query union branch %d: %w", bi+1, err)
		}
		for _, t := range branchTargets {
			key := runKey{archived: t.archived, runID: t.runID}
			pos, exists := indexByKey[key]
			if !exists {
				pos = len(targets)
				indexByKey[key] = pos
				targets = append(targets, queryUnionRunTarget{target: t})
				if t.archived {
					archivedCount++
				} else {
					activeCount++
				}
			}
			targets[pos].branchIndices = append(targets[pos].branchIndices, bi)
		}
	}
	return targets, activeCount, archivedCount, nil
}

func (q *QueryService) scanRunForBranches(
	ctx context.Context,
	unionTarget queryUnionRunTarget,
	branches []QueryUnionBranch,
	strictTraceDecode bool,
	stripSystemInstructions bool,
	catalogs *queryCatalogCache,
) unionRunScanOutput {
	target := unionTarget.target
	out := unionRunScanOutput{
		byBranch: make([][]QueryTraceRecord, len(branches)),
	}

	needConsensusCheck := false
	allNeedConsensus := true
	for _, bi := range unionTarget.branchIndices {
		if branches[bi].Options.Filter.ConsensusOnly {
			needConsensusCheck = true
		} else {
			allNeedConsensus = false
		}
	}

	hasConsensus := false
	if needConsensusCheck {
		run, err := target.store.LoadRun(ctx, target.runID)
		if err != nil {
			if errors.Is(err, constants.ErrNotFound) || errors.Is(err, stdfs.ErrNotExist) {
				if allNeedConsensus {
					return out
				}
			} else if isVaultFailure(err) {
				out.err = fmt.Errorf("evaluation: query read run %s: %w", target.runID, err)
				return out
			} else {
				out.runErr = true
				if allNeedConsensus {
					return out
				}
			}
		} else {
			hasConsensus = runHasConsensus(run)
			if !hasConsensus && allNeedConsensus {
				return out
			}
		}
	}

	assignDir := target.store.layout.assignmentsDir(target.runID)
	entries, err := target.store.files.ReadDir(ctx, assignDir)
	if err != nil {
		if errors.Is(err, constants.ErrNotFound) || errors.Is(err, stdfs.ErrNotExist) {
			return out
		}
		if isVaultFailure(err) {
			out.err = fmt.Errorf("evaluation: query read run %s: %w", target.runID, err)
			return out
		}
		out.runErr = true
		return out
	}

	listed, aids, unstamped := listQueryAssignments(target, entries)
	out.parseErrors = unstamped

	indexed, err := loadQueryIndex(ctx, target)
	if err != nil {
		out.err = err
		return out
	}
	current := make(map[string]queryIndexEntry, len(aids))
	dirty := false

	for _, aid := range aids {
		if ctx.Err() != nil {
			out.err = ctx.Err()
			return out
		}
		files := listed[aid]
		entry, ok := indexed[aid]
		if ok && indexedEntryCurrent(ctx, target, entry, files, catalogs) {
			current[aid] = entry
		} else {
			built, cacheable, err := buildQueryIndexEntry(ctx, target, aid, files, catalogs, QueryFilter{})
			if err != nil {
				out.err = err
				return out
			}
			if built == nil {
				out.parseErrors++
				continue
			}
			entry = *built
			if cacheable {
				current[aid] = entry
			}
			dirty = true
		}

		if entry.Unreadable || (strictTraceDecode && !entry.StrictValid) {
			out.parseErrors++
			continue
		}
		out.tracesRead++

		for _, bi := range unionTarget.branchIndices {
			bopts := branches[bi].Options
			if bopts.Filter.ConsensusOnly && !hasConsensus {
				continue
			}
			if bopts.StrictTraceDecode && !entry.StrictValid {
				continue
			}
			rec := entry.queryRecord(target, bopts.Filter)

			preFilter := bopts.Filter
			if bopts.Filter.CleanConversationOnly {
				preFilter.HasThinking = false
				preFilter.MinThinkingChars = 0
				preFilter.MaxThinkingChars = 0
			}
			if !MatchesFilter(&rec, preFilter) {
				continue
			}

			if bopts.Filter.CleanConversationOnly {
				strip := stripSystemInstructions || bopts.StripSystemInstructions
				conv := entry.conversation(strip)
				if !conv.Valid {
					continue
				}
				rec.TotalThinkingChars = conv.ThinkingChars
				rec.ThinkingTurns = conv.ThinkBlocks
				rec.NumMessages = conv.Messages
				rec.HasThinking = conv.ThinkingChars >= bopts.Filter.hasThinkingThreshold()
				rec.SignalScore = signalScore(&rec, conv.AssistantTurns)
				if !matchesThinkingBounds(&rec, bopts.Filter) {
					continue
				}
			}

			out.byBranch[bi] = append(out.byBranch[bi], rec)
		}
	}

	if dirty || len(current) != len(indexed) {
		if err := saveQueryIndex(ctx, target, current); err != nil {
			out.err = err
			return out
		}
	}
	return out
}

func concatBranchRecords(branches [][]QueryTraceRecord) []QueryTraceRecord {
	total := 0
	for _, b := range branches {
		total += len(b)
	}
	out := make([]QueryTraceRecord, 0, total)
	for _, b := range branches {
		out = append(out, b...)
	}
	return out
}

// interleaveBranchRecords merges branch selections using exact smooth
// proportional interleaving so every slice of the output (including small
// training batches and sequential splits) preserves the target branch ratio.
func interleaveBranchRecords(branches [][]QueryTraceRecord) []QueryTraceRecord {
	total := 0
	for _, b := range branches {
		total += len(b)
	}
	if total == 0 {
		return nil
	}
	out := make([]QueryTraceRecord, 0, total)
	pos := make([]int, len(branches))
	for step := 0; step < total; step++ {
		best := -1
		bestLen := 0
		bestPos := 0
		for i, b := range branches {
			if pos[i] >= len(b) {
				continue
			}
			if best == -1 {
				best = i
				bestLen = len(b)
				bestPos = pos[i]
				continue
			}
			// Compare (pos[i] + 0.5) / len(b) < (bestPos + 0.5) / bestLen
			// using exact integer arithmetic to avoid floating-point drift.
			lhs := (2*pos[i] + 1) * bestLen
			rhs := (2*bestPos + 1) * len(b)
			if lhs < rhs {
				best = i
				bestLen = len(b)
				bestPos = pos[i]
			}
		}
		if best < 0 || best >= len(branches) {
			break
		}
		out = append(out, branches[best][pos[best]])
		pos[best]++
	}
	return out
}

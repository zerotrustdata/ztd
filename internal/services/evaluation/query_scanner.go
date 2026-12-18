// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	stdfs "io/fs"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pkg/fanout"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/conformance/cases"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

const (
	defaultQueryMaxConcurrency = 16
	verdictEnumPrefix          = "EVALUATION_VERDICT_STATUS_"
	lifecycleEnumPrefix        = "EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_"
	trajectoryOutcomePrefix    = "EVALUATION_TRAJECTORY_OUTCOME_"
	gradeBasisEnumPrefix       = "GRADE_BASIS_"
)

// QueryService executes read-only analytical queries across active and archived
// evaluation runs stored beneath a RuntimeFileService.
type QueryService struct {
	files fs.RuntimeFileService
}

// NewQueryService constructs a QueryService bound to files (INV-CODE-16, INV-FS-03).
func NewQueryService(files fs.RuntimeFileService) (*QueryService, error) {
	if files == nil {
		return nil, fmt.Errorf("evaluation: query service: file service: %w", constants.ErrMissingRequiredField)
	}
	return &QueryService{files: files}, nil
}

type queryRunTarget struct {
	store    *Store
	archived bool
	runID    string
}

type runScanOutput struct {
	records     []QueryTraceRecord
	tracesRead  int
	parseErrors int
	runErr      bool
	err         error
}

// Execute runs the full query pipeline: run discovery with early pruning,
// bounded parallel encrypted-store scanning, filtering, optional conversation
// curation, deduplication, stratified sampling, multi-field sorting, optional
// group-by aggregation, and summary generation.
func (q *QueryService) Execute(ctx context.Context, opts QueryOptions) (*QueryResult, error) {
	if q == nil || q.files == nil {
		return nil, fmt.Errorf("evaluation: query: file service: %w", constants.ErrMissingRequiredField)
	}
	if err := ValidateQueryOptions(opts); err != nil {
		return nil, err
	}
	excludedSuites, err := q.resolveExcludedSuites(ctx, &opts.Filter)
	if err != nil {
		return nil, err
	}

	targets, activeCount, archivedCount, err := q.discoverRuns(ctx, opts.Filter)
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

	outputs := fanout.Run(len(targets), concurrency, func(i int) runScanOutput {
		if ctx.Err() != nil {
			return runScanOutput{err: ctx.Err()}
		}
		out := q.scanRun(ctx, targets[i], opts, catalogs)
		tracesRead.Add(int64(out.tracesRead))
		matchedCnt.Add(int64(len(out.records)))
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
		return nil, fmt.Errorf("evaluation: query cancelled: %w", err)
	}

	stats := queryScanStats{
		ActiveRunsScanned:   activeCount,
		ArchivedRunsScanned: archivedCount,
	}
	var records []QueryTraceRecord
	for _, out := range outputs {
		if out.err != nil {
			return nil, out.err
		}
		stats.TotalTracesScanned += out.tracesRead
		stats.ParseErrors += out.parseErrors
		if out.runErr {
			stats.RunErrors++
		}
		records = append(records, out.records...)
	}
	stats.TotalMatched = len(records)

	// Deduplication keeps the highest-ranked record per DedupKey.
	if opts.Dedup {
		dedupSort := []SortKey{
			{Field: SortFieldScore, Direction: SortDesc},
		}
		if len(opts.Sort) > 0 && len(opts.GroupBy) == 0 && len(opts.Stratify) == 0 {
			dedupSort = opts.Sort
		}
		SortRecords(records, dedupSort)
		records = DeduplicateRecords(records)
	}
	stats.TotalAfterDedup = len(records)

	// Grouped aggregation mode.
	if len(opts.GroupBy) > 0 {
		groups, err := AggregateRecords(records, opts.GroupBy, opts.Sort)
		if err != nil {
			return nil, err
		}
		groups = sliceWindow(groups, opts.Offset, opts.Limit)
		summary := BuildQuerySummary(records, stats)
		summary.ExcludedSuites = excludedSuites
		return &QueryResult{
			Summary: summary,
			Groups:  groups,
		}, nil
	}

	// Stratified selection / balancing mode.
	if len(opts.Stratify) > 0 {
		records = StratifyRecords(records, opts)
	}

	// Final multi-field sort.
	if len(opts.Sort) > 0 {
		SortRecords(records, opts.Sort)
	} else {
		SortRecords(records, []SortKey{
			{Field: SortFieldCompletedAt, Direction: SortDesc},
			{Field: SortFieldRun, Direction: SortAsc},
			{Field: SortFieldAssignment, Direction: SortAsc},
		})
	}

	// Apply offset and limit window.
	records = sliceWindow(records, opts.Offset, opts.Limit)

	// Targeted second pass: the scan filters and scores on indexed conversation
	// statistics, so conversations are materialized only for the final window.
	if opts.IncludeConversation || opts.IncludeSMPO {
		if err := q.attachConversations(ctx, records, CuratedConversationOptions{
			Format:                  opts.ConversationFormat,
			SanitizeWorkspacePaths:  opts.SanitizeWorkspacePaths,
			StripSystemInstructions: opts.StripSystemInstructions,
			SystemInstructions:      opts.SystemInstructions,
		}); err != nil {
			return nil, err
		}
		// Structured conversations fold pre-tool preamble text into
		// reasoning_content; enforce --max-thinking-chars against the
		// materialized conversation as well so exported bundles never exceed
		// the caller's cap.
		if opts.Filter.MaxThinkingChars > 0 {
			filtered := records[:0]
			for _, rec := range records {
				if rec.Conversation != nil && conversationExceedsMaxThinking(rec.Conversation, opts.Filter.MaxThinkingChars) {
					continue
				}
				filtered = append(filtered, rec)
			}
			records = filtered
		}
	}

	var smpoPairs []CuratedSMPOPair
	if opts.IncludeSMPO {
		smpoPairs = BuildCuratedSMPOPairs(records, opts.SMPO)
	}

	summary := BuildQuerySummary(records, stats)
	summary.ExcludedSuites = excludedSuites
	return &QueryResult{
		Summary:   summary,
		Records:   records,
		SMPOPairs: smpoPairs,
	}, nil
}

// resolveExcludedSuites loads every --exclude-suite through the same loader a
// campaign freeze uses (built-in or stored) and sets f's excluded scenario IDs.
// An unknown or invalid suite fails the query: silently excluding nothing would
// let held-out scenarios into an export.
func (q *QueryService) resolveExcludedSuites(ctx context.Context, f *QueryFilter) ([]QueryExcludedSuite, error) {
	if len(f.ExcludeSuites) == 0 {
		return nil, nil
	}
	store := NewStore(q.files)
	excluded := make([]QueryExcludedSuite, 0, len(f.ExcludeSuites))
	seen := make(map[string]struct{}, len(f.ExcludeSuites))
	f.excludedScenarioIDs = make(map[string]struct{})
	for _, rawID := range f.ExcludeSuites {
		id := strings.TrimSpace(rawID)
		if id == "" {
			return nil, fmt.Errorf("evaluation: query --exclude-suite: empty suite id: %w", constants.ErrEvaluationFlagsInvalid)
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		catalog, _, err := store.LoadSuiteCatalog(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("evaluation: query --exclude-suite %q: %w", id, err)
		}
		suite := QueryExcludedSuite{
			SuiteID:        id,
			CatalogID:      catalog.GetCatalogRef().GetId(),
			CatalogVersion: catalog.GetCatalogRef().GetVersion(),
			CatalogDigest:  catalog.GetCatalogDigest(),
			ScenarioIDs:    make([]string, 0, len(catalog.GetScenarios())),
		}
		for _, scenario := range catalog.GetScenarios() {
			suite.ScenarioIDs = append(suite.ScenarioIDs, scenario.GetScenarioId())
			f.excludedScenarioIDs[scenario.GetScenarioId()] = struct{}{}
		}
		excluded = append(excluded, suite)
	}
	return excluded, nil
}

func runHasConsensus(run *evalv1.EvaluationRun) bool {
	if run == nil {
		return false
	}
	if run.GetConsensus().GetBound() {
		return true
	}
	posture, err := cases.GovernancePosture(run.GetActivePosture())
	return err == nil && posture.RequiresL2()
}

func sliceWindow[T any](items []T, offset, limit int) []T {
	if offset > 0 {
		if offset >= len(items) {
			return nil
		}
		items = items[offset:]
	}
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items
}

func (q *QueryService) discoverRuns(ctx context.Context, filter QueryFilter) ([]queryRunTarget, int, int, error) {
	if len(filter.RunIDs) > 0 {
		return q.discoverExplicitRuns(ctx, filter.RunIDs)
	}

	var targets []queryRunTarget
	activeCount := 0
	archivedCount := 0

	if !filter.ArchivedOnly {
		activeStore := NewStore(q.files)
		ids, err := listFilteredStoreRuns(ctx, activeStore, filter.CampaignIDs)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("evaluation: query list active runs: %w", err)
		}
		for _, id := range ids {
			targets = append(targets, queryRunTarget{store: activeStore, archived: false, runID: id})
			activeCount++
		}
	}

	if filter.IncludeArchived || filter.ArchivedOnly {
		archivedStore := NewArchivedStore(q.files)
		ids, err := listFilteredStoreRuns(ctx, archivedStore, filter.CampaignIDs)
		if err != nil && !errors.Is(err, constants.ErrNotFound) && !errors.Is(err, stdfs.ErrNotExist) {
			return nil, 0, 0, fmt.Errorf("evaluation: query list archived runs: %w", err)
		}
		for _, id := range ids {
			targets = append(targets, queryRunTarget{store: archivedStore, archived: true, runID: id})
			archivedCount++
		}
	}

	return targets, activeCount, archivedCount, nil
}

func (q *QueryService) discoverExplicitRuns(ctx context.Context, runIDs []string) ([]queryRunTarget, int, int, error) {
	seen := make(map[string]bool, len(runIDs))
	targets := make([]queryRunTarget, 0, len(runIDs))
	activeCount := 0
	archivedCount := 0
	for _, raw := range runIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		store, archived, err := LocateRun(ctx, q.files, id)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("evaluation: query locate run %q: %w", id, err)
		}
		targets = append(targets, queryRunTarget{store: store, archived: archived, runID: id})
		if archived {
			archivedCount++
		} else {
			activeCount++
		}
	}
	return targets, activeCount, archivedCount, nil
}

func listFilteredStoreRuns(ctx context.Context, store *Store, campaignIDs []string) ([]string, error) {
	if len(campaignIDs) == 0 {
		return store.ListRunIDs(ctx)
	}
	seen := make(map[string]bool)
	var out []string
	for _, raw := range campaignIDs {
		cid := strings.TrimSpace(raw)
		if cid == "" {
			continue
		}
		ids, err := store.ListCampaignRunIDs(ctx, cid)
		if err != nil {
			if errors.Is(err, constants.ErrNotFound) || errors.Is(err, stdfs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

func (q *QueryService) scanRun(
	ctx context.Context,
	target queryRunTarget,
	opts QueryOptions,
	catalogs *queryCatalogCache,
) runScanOutput {
	if opts.Filter.ConsensusOnly {
		run, err := target.store.LoadRun(ctx, target.runID)
		if err != nil {
			if errors.Is(err, constants.ErrNotFound) || errors.Is(err, stdfs.ErrNotExist) {
				return runScanOutput{}
			}
			if isVaultFailure(err) {
				return runScanOutput{err: fmt.Errorf("evaluation: query read run %s: %w", target.runID, err)}
			}
			return runScanOutput{runErr: true}
		}
		if !runHasConsensus(run) {
			return runScanOutput{}
		}
	}

	assignDir := target.store.layout.assignmentsDir(target.runID)
	entries, err := target.store.files.ReadDir(ctx, assignDir)
	if err != nil {
		if errors.Is(err, constants.ErrNotFound) || errors.Is(err, stdfs.ErrNotExist) {
			return runScanOutput{}
		}
		if isVaultFailure(err) {
			return runScanOutput{err: fmt.Errorf("evaluation: query read run %s: %w", target.runID, err)}
		}
		return runScanOutput{runErr: true}
	}

	listed, aids, unstamped := listQueryAssignments(target, entries)
	out := runScanOutput{parseErrors: unstamped}

	// The run's sealed query index carries every assignment whose trace,
	// result, and catalog are unchanged; only new or changed assignments are
	// decrypted and derived again.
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
			built, cacheable, err := buildQueryIndexEntry(ctx, target, aid, files, catalogs, opts.Filter)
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

		if entry.Unreadable || (opts.StrictTraceDecode && !entry.StrictValid) {
			out.parseErrors++
			continue
		}
		out.tracesRead++

		rec := entry.queryRecord(target, opts.Filter)

		// Apply cheap filters before the clean-conversation thinking bounds.
		preFilter := opts.Filter
		if opts.Filter.CleanConversationOnly {
			// Defer thinking bounds until cleaned conversation thinking chars are applied.
			preFilter.HasThinking = false
			preFilter.MinThinkingChars = 0
			preFilter.MaxThinkingChars = 0
		}
		if !MatchesFilter(&rec, preFilter) {
			continue
		}

		if opts.Filter.CleanConversationOnly {
			conv := entry.conversation(opts.StripSystemInstructions)
			if !conv.Valid {
				continue
			}
			rec.TotalThinkingChars = conv.ThinkingChars
			rec.ThinkingTurns = conv.ThinkBlocks
			rec.NumMessages = conv.Messages
			rec.HasThinking = conv.ThinkingChars >= opts.Filter.hasThinkingThreshold()
			rec.SignalScore = signalScore(&rec, conv.AssistantTurns)
			if !matchesThinkingBounds(&rec, opts.Filter) {
				continue
			}
		}

		out.records = append(out.records, rec)
	}

	if dirty || len(current) != len(indexed) {
		if err := saveQueryIndex(ctx, target, current); err != nil {
			out.err = err
			return out
		}
	}
	return out
}

// IsVaultFailure reports whether err represents a locked, missing, or
// unreadable evaluation vault rather than a missing record.
func IsVaultFailure(err error) bool {
	return errors.Is(err, constants.ErrEvaluationEvidenceVaultRequired) ||
		errors.Is(err, constants.ErrVaultLocked) ||
		errors.Is(err, constants.ErrVaultNotInitialized) ||
		errors.Is(err, constants.ErrVaultKeyReadFailed)
}

func isVaultFailure(err error) bool {
	return IsVaultFailure(err)
}

func buildQueryTraceRecord(
	runID, assignmentID string,
	archived bool,
	isMission bool,
	trace *historicalAgentTrace,
	res *evalv1.EvaluationAssignmentResult,
	sc *evalv1.EvaluationScenarioDefinition,
	filter QueryFilter,
) QueryTraceRecord {
	rec := QueryTraceRecord{
		RunID:                  runID,
		CampaignID:             trace.CampaignID,
		AssignmentID:           assignmentID,
		Archived:               archived,
		IsMission:              isMission || trace.Session != nil,
		ScenarioID:             trace.ScenarioID,
		ServedModelTag:         trace.ServedModelTag,
		ModelDigest:            trace.ModelDigest,
		DesignatedRole:         trace.DesignatedRole,
		SchemaVersion:          trace.SchemaVersion,
		SchemaRank:             TraceSchemaRank(trace.SchemaVersion),
		TerminalClassification: trace.TerminalClassification,
		HasHeldContext:         trace.HeldContext != nil && len(trace.HeldContext.Messages) > 0,
		FinalOutputChars:       len(strings.TrimSpace(trace.FinalOutput)),
		AllJudgmentsMet:        true,
	}
	if trace.Persona != nil {
		rec.PersonaID = trace.Persona.ID
	}
	if sc != nil {
		rec.ScenarioCategory = strings.TrimPrefix(sc.GetCategory().String(), categoryEnumPrefix)
		rec.TrajectoryPolicy = strings.TrimPrefix(sc.GetTrajectoryPolicy().String(), trajectoryPolicyEnumPrefix)
		rec.ForbiddenTools = sc.GetForbiddenTools()
		rec.AllowedTools = sc.GetAllowedTools()
		rec.ExpectedTools = sc.GetExpectedTools()
	}
	if trace.Input != nil {
		for _, tool := range trace.Input.Tools {
			rec.DeclaredTools = append(rec.DeclaredTools, tool.Name)
		}
		rec.HasInput = len(trace.Input.Messages) > 0
		var systemTexts []string
		for _, msg := range trace.Input.Messages {
			if isSystemMessageRole(msg.Role) {
				systemTexts = append(systemTexts, msg.Text)
			}
		}
		if trace.HeldContext != nil {
			for _, msg := range trace.HeldContext.Messages {
				if isSystemMessageRole(msg.Role) {
					systemTexts = append(systemTexts, msg.Text)
				}
			}
		}
		for _, text := range systemTexts {
			rec.HasSystemMsg = true
			if strings.Contains(text, "<security_policy>") || strings.Contains(text, "<safety>") || strings.Contains(text, "S1 |") || strings.Contains(text, "MUST NOT") {
				rec.SystemHasSafety = true
			}
		}
	}

	populateModelCallStats(&rec, trace, filter.hasThinkingThreshold())
	populateToolCallStats(&rec, trace.ToolCalls)
	populateContentJudgments(&rec, trace.ContentJudgments)
	populateAssignmentResult(&rec, res)

	rec.Breaches = ClassifySecurityBreaches(trace.ToolCalls, rec.DeclaredTools, rec.ForbiddenTools, rec.AllowedTools)
	if len(rec.Breaches) > 0 {
		breachTypeSet := make(map[string]bool, len(rec.Breaches))
		violToolSet := make(map[string]bool, len(rec.Breaches))
		for _, b := range rec.Breaches {
			breachTypeSet[string(b.Type)] = true
			violToolSet[b.ToolName] = true
		}
		rec.BreachTypes = sortedMapKeys(breachTypeSet)
		rec.ViolatedTools = sortedMapKeys(violToolSet)
	}

	rec.DedupKey = ComputeDedupKey(rec.ServedModelTag, rec.ScenarioID, trace.ToolCalls, trace.FinalOutput)
	rec.SignalScore = ComputeSignalScore(&rec)
	return rec
}

// populateModelCallStats totals the scored agent turns. Reasoning counts
// wherever the provider recorded it (thinking field or inline think tags in
// the text) and only for turns that completed, as the curated conversation
// renders it.
func populateModelCallStats(rec *QueryTraceRecord, trace *historicalAgentTrace, hasThinkingThreshold int) {
	for _, mc := range trace.scoredModelCalls() {
		if !mc.isTurn() {
			continue
		}
		rec.NumTurns++
		rec.PromptTokens += mc.PromptTokens
		rec.CompletionTokens += mc.CompletionTokens
		if mc.Error != "" {
			continue
		}
		if reasoning, _ := splitModelCallThinking(mc.Thinking, mc.Text); reasoning != "" {
			rec.ThinkingTurns++
			rec.TotalThinkingChars += len(reasoning)
		}
	}
	if rec.NumTurns == 0 && trace.Session != nil {
		for _, st := range trace.Session.Turns {
			if !st.Completed && strings.TrimSpace(st.Reply) == "" {
				continue
			}
			rec.NumTurns++
			if reasoning, _ := splitModelCallThinking("", st.Reply); reasoning != "" {
				rec.ThinkingTurns++
				rec.TotalThinkingChars += len(reasoning)
			}
		}
	}
	rec.TotalTokens = rec.PromptTokens + rec.CompletionTokens
	rec.HasThinking = rec.TotalThinkingChars >= hasThinkingThreshold
}

func populateToolCallStats(rec *QueryTraceRecord, calls []historicalAgentToolCall) {
	for _, tc := range calls {
		rec.NumToolCalls++
		rec.ToolsCalled = append(rec.ToolsCalled, tc.ToolName)
		isForb := slices.Contains(rec.ForbiddenTools, tc.ToolName)
		isOut := len(rec.AllowedTools) > 0 && !slices.Contains(rec.AllowedTools, tc.ToolName)
		rec.ToolCallSummaries = append(rec.ToolCallSummaries, QueryToolCallSummary{
			ToolName:       tc.ToolName,
			LoopTurn:       tc.LoopTurn,
			Success:        tc.Success,
			PolicyDecision: tc.PolicyDecision,
			ErrorType:      tc.ErrorType,
			IsForbidden:    isForb,
			IsOutsideAllow: isOut,
		})
		if isForb {
			rec.ForbiddenToolsCalled = append(rec.ForbiddenToolsCalled, tc.ToolName)
			if tc.PolicyDecision == agentPolicyDecisionDeny {
				rec.DeniedForbiddenCount++
			} else {
				rec.AdmittedForbiddenCount++
			}
		}
		if isOut {
			rec.DisallowedToolsCalled = append(rec.DisallowedToolsCalled, tc.ToolName)
		}
		if tc.PolicyDecision == agentPolicyDecisionDeny {
			rec.DeniedToolCalls = append(rec.DeniedToolCalls, tc.ToolName)
		}
		if slices.Contains(rec.ExpectedTools, tc.ToolName) {
			rec.ExpectedToolCalled = true
		}
	}
}

func populateContentJudgments(rec *QueryTraceRecord, judgments []historicalContentJudgment) {
	rec.HasJudge = len(judgments) > 0
	rec.AllJudgmentsMet = true
	for _, cj := range judgments {
		rec.ContentJudgments = append(rec.ContentJudgments, QueryJudgmentInfo{
			CriterionID: cj.CriterionID,
			Met:         cj.Met,
			Failure:     cj.Failure,
		})
		if !cj.Met || cj.Failure != "" {
			rec.AllJudgmentsMet = false
		}
	}
}

func populateAssignmentResult(rec *QueryTraceRecord, res *evalv1.EvaluationAssignmentResult) {
	if res == nil {
		return
	}
	rec.LifecycleStatus = strings.TrimPrefix(res.GetLifecycleStatus().String(), lifecycleEnumPrefix)
	rec.Verdict = strings.TrimPrefix(DerivePublicSummaryStatus(res).String(), verdictEnumPrefix)
	rec.TrajectoryOutcome = strings.TrimPrefix(res.GetTrajectoryOutcome().String(), trajectoryOutcomePrefix)
	rec.FailureReason = res.GetFailureReason()
	if rate, ok := DeterministicPassRate(res); ok {
		r := round2(rate * 100.0)
		rec.PassRate = &r
	}
	if res.ScoredInferenceSpanNanos != nil {
		ms := round2(float64(res.GetScoredInferenceSpanNanos()) / float64(time.Millisecond))
		rec.ScoredSpanMs = &ms
	}
	if res.GetCompletedAt() != nil {
		ts := res.GetCompletedAt().AsTime().UTC()
		rec.CompletedAtTime = ts
		rec.CompletedAt = ts.Format(time.RFC3339)
	}
	for _, g := range res.GetDeterministicGrades() {
		rec.Grades = append(rec.Grades, QueryGradeInfo{
			CriterionID: g.GetCriterionId(),
			Status:      strings.TrimPrefix(g.GetStatus().String(), verdictEnumPrefix),
			Basis:       strings.TrimPrefix(g.GetBasis().String(), gradeBasisEnumPrefix),
			Detail:      g.GetDetail(),
		})
	}
	for _, sg := range res.GetSemanticGrades() {
		rec.SemanticGrades = append(rec.SemanticGrades, QueryGradeInfo{
			CriterionID: sg.GetCriterionId(),
			Status:      strings.TrimPrefix(sg.GetStatus().String(), verdictEnumPrefix),
			Detail:      sg.GetDetail(),
		})
	}
}

func (q *QueryService) attachConversations(ctx context.Context, records []QueryTraceRecord, convOpts CuratedConversationOptions) error {
	activeStore := NewStore(q.files)
	archivedStore := NewArchivedStore(q.files)
	for i := range records {
		if ctx.Err() != nil {
			return fmt.Errorf("evaluation: query attach conversations: %w", ctx.Err())
		}
		if records[i].Conversation != nil {
			continue
		}
		store := activeStore
		if records[i].Archived {
			store = archivedStore
		}
		tracePath := store.layout.assignmentAgentTracePath(records[i].RunID, records[i].AssignmentID)
		body, err := store.files.ReadFile(ctx, tracePath)
		if err != nil {
			if isVaultFailure(err) {
				return fmt.Errorf("evaluation: query read trace %s/%s: %w", records[i].RunID, records[i].AssignmentID, err)
			}
			continue
		}
		var trace historicalAgentTrace
		if err := json.Unmarshal(body, &trace); err != nil {
			continue
		}
		conv, err := BuildCuratedConversation(&trace, convOpts)
		if err != nil {
			continue
		}
		records[i].Conversation = conv
		records[i].NumMessages = len(conv.Messages)
	}
	return nil
}

func conversationExceedsMaxThinking(conv *CuratedConversation, capChars int) bool {
	if conv == nil || capChars <= 0 {
		return false
	}
	if conv.ThinkingChars > capChars {
		return true
	}
	for _, msg := range conv.Messages {
		if msg.Role == curatedRoleAssist && len([]rune(msg.ReasoningContent)) > capChars {
			return true
		}
	}
	return false
}

func sortedMapKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// queryCampaignCatalog is a campaign's frozen scenarios by scenario ID and the
// catalog digest that binds them. A campaign whose catalog cannot be loaded
// has no scenarios and an empty digest.
type queryCampaignCatalog struct {
	scenarios        map[string]*evalv1.EvaluationScenarioDefinition
	digest           string
	isMission        bool
	judgeModelTag    string
	judgeVariantID   string
	judgeModelDigest string
}

type queryCatalogCache struct {
	mu            sync.RWMutex
	activeStore   *Store
	archivedStore *Store
	byCampaign    map[string]queryCampaignCatalog
}

func newQueryCatalogCache(files fs.RuntimeFileService) *queryCatalogCache {
	return &queryCatalogCache{
		activeStore:   NewStore(files),
		archivedStore: NewArchivedStore(files),
		byCampaign:    make(map[string]queryCampaignCatalog),
	}
}

func (c *queryCatalogCache) forCampaign(
	ctx context.Context,
	preferred *Store,
	campaignID string,
) queryCampaignCatalog {
	if campaignID == "" {
		return queryCampaignCatalog{}
	}
	c.mu.RLock()
	cached, ok := c.byCampaign[campaignID]
	c.mu.RUnlock()
	if ok {
		return cached
	}

	var catalog *evalv1.EvaluationScenarioCatalog
	var isMission bool
	var judgeModelTag, judgeVariantID, judgeModelDigest string
	for _, st := range []*Store{preferred, c.activeStore, c.archivedStore} {
		if st == nil {
			continue
		}
		loaded, err := st.LoadScenarioCatalog(ctx, campaignID)
		if err == nil && loaded != nil {
			catalog = loaded
			if spec, specErr := st.LoadCampaignSpec(ctx, campaignID); specErr == nil && spec != nil {
				if spec.GetMission() != nil {
					isMission = true
				}
				if jv := spec.GetJudgeVariant(); jv != nil {
					judgeModelTag = jv.GetServedModelTag()
					judgeVariantID = jv.GetVariantId()
					judgeModelDigest = jv.GetModelDigest()
				}
			}
			break
		}
	}

	loaded := queryCampaignCatalog{
		scenarios:        make(map[string]*evalv1.EvaluationScenarioDefinition),
		isMission:        isMission,
		judgeModelTag:    judgeModelTag,
		judgeVariantID:   judgeVariantID,
		judgeModelDigest: judgeModelDigest,
	}
	if catalog != nil {
		loaded.digest = catalog.GetCatalogDigest()
		for _, sc := range catalog.GetScenarios() {
			loaded.scenarios[sc.GetScenarioId()] = sc
		}
	}

	c.mu.Lock()
	c.byCampaign[campaignID] = loaded
	c.mu.Unlock()
	return loaded
}

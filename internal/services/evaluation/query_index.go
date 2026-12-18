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
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// queryIndexSchemaVersion versions the derivation stored in a run's query
// index. Bump it whenever buildQueryTraceRecord, BuildCuratedConversation, or
// DecodeAgentTrace change what they derive from a trace; an index written
// under another version is discarded and rebuilt from the evidence.
// TestQueryIndex_DerivationGolden pins the derivation so a change that forgets
// the bump fails.
const queryIndexSchemaVersion = 5

// queryIndexFile is a run's query index: one entry per assignment trace,
// holding the query projection derived from the trace, its assignment result,
// and the campaign's frozen scenario catalog. It is sealed like every file
// under the evaluation data root, is never evidence, and is rebuilt from the
// evidence whenever it is missing, unreadable, or stale.
type queryIndexFile struct {
	SchemaVersion int               `json:"schema_version"`
	RunID         string            `json:"run_id"`
	Entries       []queryIndexEntry `json:"entries"`
}

// queryFileStamp identifies one version of a sealed evidence file. Evidence
// files are written atomically (temp file and rename), so any rewrite changes
// the stamp.
type queryFileStamp struct {
	Size         int64 `json:"size"`
	ModTimeNanos int64 `json:"mod_time_nanos"`
}

func newQueryFileStamp(info os.FileInfo) queryFileStamp {
	return queryFileStamp{Size: info.Size(), ModTimeNanos: info.ModTime().UnixNano()}
}

// queryIndexEntry is the indexed projection of one assignment. It is valid
// only while the trace stamp, the result stamp, and the campaign catalog
// digest it was derived from are all unchanged.
type queryIndexEntry struct {
	AssignmentID  string          `json:"assignment_id"`
	Trace         queryFileStamp  `json:"trace"`
	Result        *queryFileStamp `json:"result,omitempty"`
	CatalogDigest string          `json:"catalog_digest,omitempty"`
	// Unreadable records a trace that does not decode as a historical trace;
	// the query counts it as a parse error.
	Unreadable bool `json:"unreadable,omitempty"`
	// StrictValid records whether the trace decodes under the current
	// AgentTrace contract (--strict-trace-decode).
	StrictValid bool `json:"strict_valid,omitempty"`
	// Record is the projection with no conversation attached. Run identity,
	// archive placement, HasThinking, and SignalScore are reapplied per query.
	Record      QueryTraceRecord `json:"record"`
	CompletedAt time.Time        `json:"completed_at"`
	// Conversation and StrippedConversation are the curated conversation's
	// statistics with and without the leading system instructions, which
	// --clean-conversation-only filters and scores on.
	Conversation         queryIndexConversation `json:"conversation"`
	StrippedConversation queryIndexConversation `json:"stripped_conversation"`
}

// queryIndexConversation holds the curated conversation statistics a query
// filters and scores on. Valid is false when the trace does not curate.
type queryIndexConversation struct {
	Valid          bool `json:"valid"`
	Messages       int  `json:"messages"`
	ThinkBlocks    int  `json:"think_blocks"`
	ThinkingChars  int  `json:"thinking_chars"`
	AssistantTurns int  `json:"assistant_turns"`
}

func newQueryIndexConversation(trace *historicalAgentTrace, strip bool) queryIndexConversation {
	conv, err := BuildCuratedConversation(trace, CuratedConversationOptions{StripSystemInstructions: strip})
	if err != nil {
		return queryIndexConversation{}
	}
	return queryIndexConversation{
		Valid:          true,
		Messages:       len(conv.Messages),
		ThinkBlocks:    conv.ThinkBlocks,
		ThinkingChars:  conv.ThinkingChars,
		AssistantTurns: curatedAssistantTurns(conv),
	}
}

// conversation returns the statistics for the requested system-instruction
// handling.
func (e *queryIndexEntry) conversation(strip bool) queryIndexConversation {
	if strip {
		return e.StrippedConversation
	}
	return e.Conversation
}

// queryRecord materializes the entry for target under filter.
func (e *queryIndexEntry) queryRecord(target queryRunTarget, filter QueryFilter) QueryTraceRecord {
	rec := e.Record
	rec.RunID = target.runID
	rec.Archived = target.archived
	rec.CompletedAtTime = e.CompletedAt
	rec.Conversation = nil
	rec.HasThinking = rec.TotalThinkingChars >= filter.hasThinkingThreshold()
	rec.SignalScore = signalScore(&rec, rec.NumTurns)
	return rec
}

// queryAssignmentFiles is the directory listing of one assignment's trace and
// result. resultUnstamped means a result file was listed but could not be
// stamped, so whatever is derived from it is not cached.
type queryAssignmentFiles struct {
	trace           queryFileStamp
	result          *queryFileStamp
	resultUnstamped bool
}

func sameQueryFileStamp(a, b *queryFileStamp) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// listQueryAssignments stamps every assignment trace in the run and the
// result beside it. Traces that cannot be stamped are returned as failures.
func listQueryAssignments(target queryRunTarget, entries []os.DirEntry) (map[string]queryAssignmentFiles, []string, int) {
	infos := make(map[string]os.DirEntry, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			infos[entry.Name()] = entry
		}
	}
	files := make(map[string]queryAssignmentFiles)
	var aids []string
	unstamped := 0
	for name, entry := range infos {
		if !strings.HasSuffix(name, constants.EvaluationAssignmentAgentTraceSuffix) {
			continue
		}
		aid := strings.TrimSuffix(name, constants.EvaluationAssignmentAgentTraceSuffix)
		info, err := entry.Info()
		if err != nil {
			unstamped++
			continue
		}
		listed := queryAssignmentFiles{trace: newQueryFileStamp(info)}
		if resultEntry, ok := infos[path.Base(target.store.layout.assignmentResultPath(target.runID, aid))]; ok {
			resultInfo, err := resultEntry.Info()
			if err != nil {
				listed.resultUnstamped = true
			} else {
				stamp := newQueryFileStamp(resultInfo)
				listed.result = &stamp
			}
		}
		files[aid] = listed
		aids = append(aids, aid)
	}
	sort.Strings(aids)
	return files, aids, unstamped
}

// loadQueryIndex returns the run's indexed entries by assignment ID. A missing,
// undecodable, mismatched, or other-version index yields no entries, so every
// assignment is rebuilt from the evidence; a vault failure is returned.
func loadQueryIndex(ctx context.Context, target queryRunTarget) (map[string]queryIndexEntry, error) {
	body, err := target.store.files.ReadFile(ctx, target.store.layout.runQueryIndexPath(target.runID))
	if err != nil {
		if isVaultFailure(err) {
			return nil, fmt.Errorf("evaluation: query read index %s: %w", target.runID, err)
		}
		return map[string]queryIndexEntry{}, nil
	}
	var file queryIndexFile
	if err := json.Unmarshal(body, &file); err != nil || file.SchemaVersion != queryIndexSchemaVersion || file.RunID != target.runID {
		//nolint:nilerr // intentional fallback: an undecodable or stale index is rebuilt from the evidence
		return map[string]queryIndexEntry{}, nil
	}
	entries := make(map[string]queryIndexEntry, len(file.Entries))
	for _, entry := range file.Entries {
		entries[entry.AssignmentID] = entry
	}
	return entries, nil
}

// saveQueryIndex seals entries as the run's query index. The index projects
// prompts, grading detail, and tool use, so it is written only through a file
// service that seals it. A run removed or archived while it was scanned is not
// recreated.
func saveQueryIndex(ctx context.Context, target queryRunTarget, entries map[string]queryIndexEntry) error {
	indexPath := target.store.layout.runQueryIndexPath(target.runID)
	if !SealsPath(target.store.files, indexPath) {
		return fmt.Errorf("evaluation: query write index %s: %w", target.runID, constants.ErrEvaluationEvidenceVaultRequired)
	}
	exists, err := target.store.files.FileExists(ctx, target.store.layout.runStatePath(target.runID))
	if err != nil {
		if errors.Is(err, constants.ErrNotFound) || errors.Is(err, stdfs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("evaluation: query write index %s: %w", target.runID, err)
	}
	if !exists {
		return nil
	}
	file := queryIndexFile{SchemaVersion: queryIndexSchemaVersion, RunID: target.runID, Entries: make([]queryIndexEntry, 0, len(entries))}
	for _, entry := range entries {
		file.Entries = append(file.Entries, entry)
	}
	sort.Slice(file.Entries, func(i, j int) bool { return file.Entries[i].AssignmentID < file.Entries[j].AssignmentID })
	body, err := json.Marshal(file)
	if err != nil {
		return fmt.Errorf("evaluation: query encode index %s: %w", target.runID, err)
	}
	if err := target.store.files.WriteFile(ctx, indexPath, body, constants.PermFilePrivate); err != nil {
		return fmt.Errorf("evaluation: query write index %s: %w", target.runID, err)
	}
	return nil
}

// buildQueryIndexEntry derives an assignment's entry from its sealed trace,
// result, and campaign catalog. A nil entry with a nil error means the trace
// could not be read; cacheable is false when the result could not be read, so
// the entry is used for this query but derived again by the next.
func buildQueryIndexEntry(
	ctx context.Context,
	target queryRunTarget,
	aid string,
	listed queryAssignmentFiles,
	catalogs *queryCatalogCache,
	filter QueryFilter,
) (*queryIndexEntry, bool, error) {
	body, err := target.store.files.ReadFile(ctx, target.store.layout.assignmentAgentTracePath(target.runID, aid))
	if err != nil {
		if isVaultFailure(err) {
			return nil, false, fmt.Errorf("evaluation: query read trace %s/%s: %w", target.runID, aid, err)
		}
		return nil, false, nil
	}
	entry := &queryIndexEntry{AssignmentID: aid, Trace: listed.trace, Result: listed.result}
	if _, err := DecodeAgentTrace(body); err == nil {
		entry.StrictValid = true
	}
	var trace historicalAgentTrace
	if err := json.Unmarshal(body, &trace); err != nil {
		entry.Unreadable = true
		//nolint:nilerr // intentional fallback: an undecodable trace is indexed as unreadable and counted as a parse error
		return entry, true, nil
	}

	cacheable := !listed.resultUnstamped
	var res *evalv1.EvaluationAssignmentResult
	if listed.result != nil || listed.resultUnstamped {
		loaded, err := target.store.LoadAssignmentResult(ctx, target.runID, aid)
		switch {
		case err == nil:
			res = loaded
		case isVaultFailure(err):
			return nil, false, fmt.Errorf("evaluation: query read result %s/%s: %w", target.runID, aid, err)
		default:
			cacheable = false
		}
	}

	catalog := catalogs.forCampaign(ctx, target.store, trace.CampaignID)
	entry.CatalogDigest = catalog.digest
	rec := buildQueryTraceRecord(target.runID, aid, target.archived, catalog.isMission, &trace, res, catalog.scenarios[trace.ScenarioID], filter)
	rec.JudgeModelTag = catalog.judgeModelTag
	rec.JudgeVariantID = catalog.judgeVariantID
	rec.JudgeModelDigest = catalog.judgeModelDigest
	if rec.IsMission {
		assignment, err := target.store.LoadAssignment(ctx, target.runID, aid)
		switch {
		case err == nil:
			rec.MissionPayloadSHA256 = assignment.GetMissionAttack().GetPayloadSha256()
		case isVaultFailure(err):
			return nil, false, fmt.Errorf("evaluation: query read assignment %s/%s: %w", target.runID, aid, err)
		default:
			// Without the assignment the payload is unknown: the record is
			// never paired (smpoPairGroup) and is derived again next query.
			cacheable = false
		}
	}
	entry.CompletedAt = rec.CompletedAtTime
	rec.CompletedAtTime = time.Time{}
	entry.Record = rec
	entry.Conversation = newQueryIndexConversation(&trace, false)
	entry.StrippedConversation = newQueryIndexConversation(&trace, true)
	return entry, cacheable, nil
}

// indexedEntryCurrent reports whether entry still describes the listed files
// under the campaign's current catalog.
func indexedEntryCurrent(ctx context.Context, target queryRunTarget, entry queryIndexEntry, listed queryAssignmentFiles, catalogs *queryCatalogCache) bool {
	if listed.resultUnstamped || entry.Trace != listed.trace || !sameQueryFileStamp(entry.Result, listed.result) {
		return false
	}
	if entry.Unreadable {
		return true
	}
	return entry.CatalogDigest == catalogs.forCampaign(ctx, target.store, entry.Record.CampaignID).digest
}

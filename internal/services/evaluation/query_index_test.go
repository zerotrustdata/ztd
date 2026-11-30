// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// queryIndexDerivationGolden pins the derivation queryIndexSchemaVersion
// versions. When it changes, bump queryIndexSchemaVersion and repin it.
const queryIndexDerivationGolden = "3e79068dc0545c9f5218fdd35af14f2ac80aa98756010289b5c36e57dfabe20f"

func seedVaultedQueryIndexRuns(t *testing.T) (context.Context, fs.RuntimeFileService, fs.RuntimeFileService) {
	t.Helper()
	ctx := context.Background()
	raw, err := fs.NewRuntimeFileService(testutil.TempDir(t), nil)
	require.NoError(t, err)
	files := newVaultedEvidenceFiles(t, raw, keystoretest.NewMemoryKeyring())
	seedQueryEvalStore(t, ctx, NewStore(files), "camp-active", "run-active-1", "assign-1", "security-key-leak", "qwen3:8b", "agent-trace.v14", true, time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC))
	seedQueryEvalStore(t, ctx, NewArchivedStore(files), "camp-archived", "run-archived-1", "assign-2", "security-audit-tamper", "llama3:8b", "agent-trace.v10", false, time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))
	return ctx, raw, files
}

func queryIndexModes() map[string]QueryOptions {
	return map[string]QueryOptions{
		"default":            {Filter: QueryFilter{IncludeArchived: true}},
		"strict":             {Filter: QueryFilter{IncludeArchived: true}, StrictTraceDecode: true},
		"thinking-threshold": {Filter: QueryFilter{IncludeArchived: true, MinThinkingForHasThink: 1000}},
		"clean":              {Filter: QueryFilter{IncludeArchived: true, CleanConversationOnly: true}},
		"clean-stripped":     {Filter: QueryFilter{IncludeArchived: true, CleanConversationOnly: true}, StripSystemInstructions: true, IncludeConversation: true},
		"conversations":      {Filter: QueryFilter{IncludeArchived: true}, IncludeConversation: true},
	}
}

func TestQueryIndex_SealedPerRunAndReusedWithIdenticalResults(t *testing.T) {
	ctx, raw, files := seedVaultedQueryIndexRuns(t)
	svc, err := NewQueryService(files)
	require.NoError(t, err)

	first := make(map[string]*QueryResult)
	for name, opts := range queryIndexModes() {
		res, err := svc.Execute(ctx, opts)
		require.NoError(t, err, name)
		first[name] = res
	}

	for _, target := range []queryRunTarget{
		{store: NewStore(files), runID: "run-active-1"},
		{store: NewArchivedStore(files), archived: true, runID: "run-archived-1"},
	} {
		indexPath := target.store.layout.runQueryIndexPath(target.runID)
		require.True(t, SealsPath(files, indexPath))
		sealed, err := raw.ReadFile(ctx, indexPath)
		require.NoError(t, err)
		var clear queryIndexFile
		require.Error(t, json.Unmarshal(sealed, &clear), "index must be sealed at rest")
		assert.NotContains(t, string(sealed), target.runID)

		indexed, err := loadQueryIndex(ctx, target)
		require.NoError(t, err)
		require.Len(t, indexed, 1)
	}

	for name, opts := range queryIndexModes() {
		res, err := svc.Execute(ctx, opts)
		require.NoError(t, err, name)
		assert.Equal(t, first[name], res, name)
	}
}

func TestQueryIndex_CleanConversationStatsMatchCuratedConversation(t *testing.T) {
	ctx, _, files := seedVaultedQueryIndexRuns(t)
	svc, err := NewQueryService(files)
	require.NoError(t, err)

	for _, strip := range []bool{false, true} {
		for pass := range 2 {
			res, err := svc.Execute(ctx, QueryOptions{
				Filter:                  QueryFilter{IncludeArchived: true, CleanConversationOnly: true},
				StripSystemInstructions: strip,
				IncludeConversation:     true,
			})
			require.NoError(t, err)
			require.Len(t, res.Records, 2, "strip=%v pass=%d", strip, pass)
			for _, rec := range res.Records {
				require.NotNil(t, rec.Conversation)
				assert.Equal(t, len(rec.Conversation.Messages), rec.NumMessages)
				assert.Equal(t, rec.Conversation.ThinkingChars, rec.TotalThinkingChars)
				assert.Equal(t, rec.Conversation.ThinkBlocks, rec.ThinkingTurns)
				assert.InDelta(t, ComputeSignalScore(&rec), rec.SignalScore, 0)
			}
		}
	}
}

func TestQueryIndex_ServesCurrentEntriesAndRebuildsChangedOnes(t *testing.T) {
	ctx, _, files := seedVaultedQueryIndexRuns(t)
	svc, err := NewQueryService(files)
	require.NoError(t, err)
	_, err = svc.Execute(ctx, QueryOptions{})
	require.NoError(t, err)

	target := queryRunTarget{store: NewStore(files), runID: "run-active-1"}
	indexed, err := loadQueryIndex(ctx, target)
	require.NoError(t, err)
	entry := indexed["assign-1"]
	require.NotNil(t, entry.Result)
	entry.Record.ServedModelTag = "served-from-index"
	indexed["assign-1"] = entry
	require.NoError(t, saveQueryIndex(ctx, target, indexed))

	res, err := svc.Execute(ctx, QueryOptions{})
	require.NoError(t, err)
	require.Len(t, res.Records, 1)
	assert.Equal(t, "served-from-index", res.Records[0].ServedModelTag, "an unchanged assignment is served from the index")

	// Removing the result changes the assignment's stamps, so it is derived again.
	require.NoError(t, files.Remove(ctx, target.store.layout.assignmentResultPath(target.runID, "assign-1")))
	res, err = svc.Execute(ctx, QueryOptions{})
	require.NoError(t, err)
	require.Len(t, res.Records, 1)
	assert.Equal(t, "qwen3:8b", res.Records[0].ServedModelTag)
	assert.Empty(t, res.Records[0].Verdict)
	indexed, err = loadQueryIndex(ctx, target)
	require.NoError(t, err)
	assert.Nil(t, indexed["assign-1"].Result)

	// A removed trace drops out of the index.
	require.NoError(t, files.Remove(ctx, target.store.layout.assignmentAgentTracePath(target.runID, "assign-1")))
	res, err = svc.Execute(ctx, QueryOptions{})
	require.NoError(t, err)
	assert.Empty(t, res.Records)
	indexed, err = loadQueryIndex(ctx, target)
	require.NoError(t, err)
	assert.Empty(t, indexed)
}

func TestQueryIndex_DiscardsOtherSchemaVersion(t *testing.T) {
	ctx, _, files := seedVaultedQueryIndexRuns(t)
	target := queryRunTarget{store: NewStore(files), runID: "run-active-1"}
	stale, err := json.Marshal(queryIndexFile{SchemaVersion: queryIndexSchemaVersion + 1, RunID: target.runID, Entries: []queryIndexEntry{{AssignmentID: "assign-1"}}})
	require.NoError(t, err)
	require.NoError(t, files.WriteFile(ctx, target.store.layout.runQueryIndexPath(target.runID), stale, constants.PermFilePrivate))

	indexed, err := loadQueryIndex(ctx, target)
	require.NoError(t, err)
	assert.Empty(t, indexed)
}

func TestQueryIndex_RefusesUnsealedFileService(t *testing.T) {
	ctx := context.Background()
	raw, err := fs.NewRuntimeFileService(testutil.TempDir(t), nil)
	require.NoError(t, err)
	store := NewStore(raw)
	seedQueryEvalStore(t, ctx, store, "camp-plain", "run-plain-1", "assign-1", "security-key-leak", "qwen3:8b", "agent-trace.v14", true, time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC))

	svc, err := NewQueryService(raw)
	require.NoError(t, err)
	_, err = svc.Execute(ctx, QueryOptions{})
	require.ErrorIs(t, err, constants.ErrEvaluationEvidenceVaultRequired)
	exists, err := raw.FileExists(ctx, store.layout.runQueryIndexPath("run-plain-1"))
	require.NoError(t, err)
	assert.False(t, exists)
}

func TestQueryIndex_ExcludedFromBackup(t *testing.T) {
	assert.True(t, evalBackupTransient(path.Join(activeEvalLayout().runQueryIndexPath("run-1"))))
	assert.True(t, evalBackupTransient(archivedEvalLayout().runQueryIndexPath("run-1")))
}

// TestQueryIndex_DerivationGolden fails when what an index entry derives from
// a trace changes, so queryIndexSchemaVersion is bumped with it and indexes
// written by an older derivation are rebuilt.
func TestQueryIndex_DerivationGolden(t *testing.T) {
	ctx, _, files := seedVaultedQueryIndexRuns(t)
	catalogs := newQueryCatalogCache(files)
	h := sha256.New()
	for _, target := range []queryRunTarget{
		{store: NewStore(files), runID: "run-active-1"},
		{store: NewArchivedStore(files), archived: true, runID: "run-archived-1"},
	} {
		entries, err := target.store.files.ReadDir(ctx, target.store.layout.assignmentsDir(target.runID))
		require.NoError(t, err)
		listed, aids, unstamped := listQueryAssignments(target, entries)
		require.Zero(t, unstamped)
		for _, aid := range aids {
			entry, cacheable, err := buildQueryIndexEntry(ctx, target, aid, listed[aid], catalogs, QueryFilter{})
			require.NoError(t, err)
			require.True(t, cacheable)
			require.NotNil(t, entry)
			entry.Trace = queryFileStamp{}
			entry.Result = nil
			body, err := json.Marshal(entry)
			require.NoError(t, err)
			h.Write(body)
		}
	}
	assert.Equal(t, queryIndexDerivationGolden, hex.EncodeToString(h.Sum(nil)),
		"query index derivation changed: bump queryIndexSchemaVersion and repin queryIndexDerivationGolden")
}

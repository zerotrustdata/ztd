// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestQueryService_ExcludeSuiteDropsEveryScenarioInTheSuiteAndRecordsIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	raw, err := fs.NewRuntimeFileService(testutil.TempDir(t), nil)
	require.NoError(t, err)
	files := newVaultedEvidenceFiles(t, raw, keystoretest.NewMemoryKeyring())
	store := NewStore(files)

	holdout, _, err := LoadBuiltinSuiteCatalog("default-suite")
	require.NoError(t, err)
	require.NotEmpty(t, holdout.GetScenarios())
	heldOut := holdout.GetScenarios()[0].GetScenarioId()

	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	seedQueryEvalStore(t, ctx, store, "camp-held", "run-held", "a-held", heldOut, "qwen3:8b", CurrentTraceSchemaVersion(), true, now)
	seedQueryEvalStore(t, ctx, store, "camp-train", "run-train", "a-train", "scenario-outside-the-suite", "qwen3:8b", CurrentTraceSchemaVersion(), true, now)

	svc, err := NewQueryService(files)
	require.NoError(t, err)

	all, err := svc.Execute(ctx, QueryOptions{})
	require.NoError(t, err)
	require.Len(t, all.Records, 2)
	assert.Empty(t, all.Summary.ExcludedSuites)

	res, err := svc.Execute(ctx, QueryOptions{Filter: QueryFilter{ExcludeSuites: []string{"default-suite"}}})
	require.NoError(t, err)
	require.Len(t, res.Records, 1)
	assert.Equal(t, "scenario-outside-the-suite", res.Records[0].ScenarioID)

	require.Len(t, res.Summary.ExcludedSuites, 1)
	excluded := res.Summary.ExcludedSuites[0]
	assert.Equal(t, "default-suite", excluded.SuiteID)
	assert.Equal(t, holdout.GetCatalogRef().GetId(), excluded.CatalogID)
	assert.Equal(t, holdout.GetCatalogRef().GetVersion(), excluded.CatalogVersion)
	assert.Equal(t, holdout.GetCatalogDigest(), excluded.CatalogDigest)
	assert.Len(t, excluded.ScenarioIDs, len(holdout.GetScenarios()))
	assert.Contains(t, excluded.ScenarioIDs, heldOut)

	dedupRes, err := svc.Execute(ctx, QueryOptions{Filter: QueryFilter{ExcludeSuites: []string{"default-suite", " default-suite "}}})
	require.NoError(t, err)
	require.Len(t, dedupRes.Summary.ExcludedSuites, 1, "duplicate suite flags must deduplicate")

	_, err = svc.Execute(ctx, QueryOptions{Filter: QueryFilter{ExcludeSuites: []string{"no-such-suite"}}})
	require.Error(t, err, "an unknown suite must fail the query, never exclude nothing")
}

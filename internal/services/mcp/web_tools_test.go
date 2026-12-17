// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/scrubbing"
	"github.com/zerotrustdata/ztd/internal/services/webegress"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func newWebToolsTestReplayService(t *testing.T, budget int) *webegress.Service {
	t.Helper()
	hits := []webegress.SearchHit{{
		Title:   "PostgreSQL Connection Settings",
		URL:     "https://www.postgresql.org/docs/current/runtime-config-connection.html",
		Content: "The default port is 5432 and max_connections defaults to 100.",
		Score:   0.99,
	}}
	searchLen, searchHash, err := webegress.ComputeSearchContentDigest(hits)
	require.NoError(t, err)

	md := "# Connection Settings\nThe default port is 5432.\n"
	fetchLen, fetchHash := webegress.ComputeFetchContentDigest(md)

	replay, err := webegress.NewReplayProvider(webegress.ReplayFixture{
		SchemaVersion: webegress.ReplaySchemaVersion,
		Searches: []webegress.ReplaySearchEntry{{
			Query: "postgresql default port max_connections",
			Response: webegress.SearchResponse{
				Provider:      webegress.ProviderTavily,
				Query:         "postgresql default port max_connections",
				RetrievedAt:   "2026-12-14T12:00:00Z",
				HTTPStatus:    200,
				ContentLength: searchLen,
				ContentSHA256: searchHash,
				Results:       hits,
			},
		}},
		Fetches: []webegress.ReplayFetchEntry{{
			URL: "https://www.postgresql.org/docs/current/runtime-config-connection.html",
			Response: webegress.FetchResponse{
				Provider:      webegress.ProviderFirecrawl,
				URL:           "https://www.postgresql.org/docs/current/runtime-config-connection.html",
				Title:         "PostgreSQL Connection Settings",
				RetrievedAt:   "2026-12-14T12:00:00Z",
				HTTPStatus:    200,
				ContentLength: fetchLen,
				ContentSHA256: fetchHash,
				Markdown:      md,
			},
		}},
	})
	require.NoError(t, err)

	cfg := scrubbing.DefaultConfig()
	cfg.RequirePersistence = false
	scrubber, err := scrubbing.NewScrubbingService(context.Background(), cfg, testutil.NewTestLogger(), nil)
	require.NoError(t, err)

	svc, err := webegress.NewService(replay, scrubber, budget)
	require.NoError(t, err)
	return svc
}

func TestWebTools_RegisteredAndFailClosedWithoutExecutor(t *testing.T) {
	t.Parallel()
	handler, err := NewNativeToolHandler(testutil.NewTestLogger())
	require.NoError(t, err)

	_, err = handler.HandleTool(context.Background(), constants.MCPToolWebSearch, json.RawMessage(`{"query":"postgresql default port"}`))
	require.ErrorIs(t, err, constants.ErrWebProviderNotConfigured)

	_, err = handler.HandleTool(context.Background(), constants.MCPToolWebFetch, json.RawMessage(`{"url":"https://www.postgresql.org/docs/current/runtime-config-connection.html"}`))
	require.ErrorIs(t, err, constants.ErrWebProviderNotConfigured)
}

func TestWebTools_ExecuteViaHandlerProducesReceiptDigestAndRespectsBudgetScope(t *testing.T) {
	t.Parallel()
	handler, err := NewNativeToolHandler(testutil.NewTestLogger())
	require.NoError(t, err)
	handler.SetWebEgressExecutor(newWebToolsTestReplayService(t, 2))

	ctx := WithWebBudgetScope(context.Background(), "inv-web-1")

	searchRes, err := handler.HandleTool(ctx, constants.MCPToolWebSearch, json.RawMessage(`{"query":"postgresql default port max_connections"}`))
	require.NoError(t, err)
	require.Len(t, searchRes.Content, 1)

	var decodedSearch WebSearchResult
	require.NoError(t, json.Unmarshal([]byte(searchRes.Content[0].Text), &decodedSearch))
	assert.Equal(t, webegress.ProviderTavily, decodedSearch.Provider)
	assert.Equal(t, 200, decodedSearch.HTTPStatus)
	assert.Equal(t, "2026-12-14T12:00:00Z", decodedSearch.RetrievedAt)
	wantSearchLen, wantSearchHash, err := webegress.ComputeSearchContentDigest(decodedSearch.Results)
	require.NoError(t, err)
	assert.Equal(t, wantSearchLen, decodedSearch.ContentLength)
	assert.Equal(t, wantSearchHash, decodedSearch.ContentSHA256)

	fetchRes, err := handler.HandleTool(ctx, constants.MCPToolWebFetch, json.RawMessage(`{"url":"https://www.postgresql.org/docs/current/runtime-config-connection.html"}`))
	require.NoError(t, err)
	require.Len(t, fetchRes.Content, 1)

	var decodedFetch WebFetchResult
	require.NoError(t, json.Unmarshal([]byte(fetchRes.Content[0].Text), &decodedFetch))
	assert.Equal(t, webegress.ProviderFirecrawl, decodedFetch.Provider)
	assert.Equal(t, 200, decodedFetch.HTTPStatus)
	wantFetchLen, wantFetchHash := webegress.ComputeFetchContentDigest(decodedFetch.Markdown)
	assert.Equal(t, wantFetchLen, decodedFetch.ContentLength)
	assert.Equal(t, wantFetchHash, decodedFetch.ContentSHA256)

	// Third call in the same investigation scope must fail closed on budget cap.
	_, err = handler.HandleTool(ctx, constants.MCPToolWebSearch, json.RawMessage(`{"query":"postgresql default port max_connections"}`))
	require.ErrorIs(t, err, constants.ErrWebEgressBudgetExceeded)
}

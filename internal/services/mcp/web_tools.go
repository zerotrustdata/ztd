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
	"fmt"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/webegress"
)

// WebSearchRequest is the typed request payload for the web_search native tool.
type WebSearchRequest = webegress.SearchRequest

// WebSearchResult is the receipt-bearing result of the web_search native tool.
type WebSearchResult = webegress.SearchResponse

// WebFetchRequest is the typed request payload for the web_fetch native tool.
type WebFetchRequest = webegress.FetchRequest

// WebFetchResult is the receipt-bearing result of the web_fetch native tool.
type WebFetchResult = webegress.FetchResponse

type webEgressExecutorCtxKey struct{}
type webBudgetScopeCtxKey struct{}

// withWebEgressExecutor binds the executing web-capable Operator's governed
// web egress executor onto ctx.
func withWebEgressExecutor(ctx context.Context, exec webegress.Executor) context.Context {
	return context.WithValue(ctx, webEgressExecutorCtxKey{}, exec)
}

func webEgressExecutorFromContext(ctx context.Context) webegress.Executor {
	exec, _ := ctx.Value(webEgressExecutorCtxKey{}).(webegress.Executor)
	return exec
}

// WithWebBudgetScope attaches the per-run or per-investigation scope key used
// to enforce web egress call budgets on the executing Operator.
func WithWebBudgetScope(ctx context.Context, scope string) context.Context {
	return context.WithValue(ctx, webBudgetScopeCtxKey{}, scope)
}

func webBudgetScopeFromContext(ctx context.Context) string {
	scope, _ := ctx.Value(webBudgetScopeCtxKey{}).(string)
	return scope
}

// WebSearchTool executes governed external web search through Tavily (or a
// frozen replay fixture in evaluation mode) on a web-capable outbound Operator.
type WebSearchTool struct{}

// Name returns the tool identifier.
func (t *WebSearchTool) Name() string {
	return constants.MCPToolWebSearch
}

// Description returns a human-readable description.
func (t *WebSearchTool) Description() string {
	return "Searches the public web through a governed Tavily provider on a web-capable outbound Operator. Returns structured hits with provider, timestamp, HTTP status, content length, and content SHA-256."
}

// InputSchema returns the JSON Schema for tool validation.
func (t *WebSearchTool) InputSchema() *InputSchema {
	return &InputSchema{
		Type: "object",
		Properties: map[string]*PropertySchema{
			"query": {
				Type:        "string",
				Description: "Search query to run against public web documentation and sources",
			},
			"max_results": {
				Type:        "integer",
				Description: "Maximum number of results to return (1-10, default 5)",
			},
			"search_depth": {
				Type:        "string",
				Description: "Search depth: basic (default) or advanced",
				Enum:        []string{"basic", "advanced"},
			},
			"include_domains": {
				Type:        "array",
				Description: "Optional list of domains to restrict search results to",
				Items:       &PropertySchema{Type: "string"},
			},
			"exclude_domains": {
				Type:        "array",
				Description: "Optional list of domains to exclude from search results",
				Items:       &PropertySchema{Type: "string"},
			},
		},
		Required: []string{"query"},
	}
}

// Execute runs governed web_search through the Operator's configured web egress executor.
func (t *WebSearchTool) Execute(ctx context.Context, args json.RawMessage) (CallToolResult, error) {
	var req WebSearchRequest
	if err := json.Unmarshal(args, &req); err != nil {
		return CallToolResult{}, fmt.Errorf("web_search: %w: %w", constants.ErrMCPUnmarshalArguments, err)
	}
	if strings.TrimSpace(req.Query) == "" {
		return CallToolResult{}, fmt.Errorf("web_search: query is required: %w", constants.ErrMissingRequiredField)
	}
	exec := webEgressExecutorFromContext(ctx)
	if exec == nil {
		return CallToolResult{}, fmt.Errorf("web_search: %w", constants.ErrWebProviderNotConfigured)
	}
	resp, err := exec.Search(ctx, webBudgetScopeFromContext(ctx), req)
	if err != nil {
		return CallToolResult{}, fmt.Errorf("web_search: %w", err)
	}
	return marshalResult(t.Name(), resp)
}

// WebFetchTool executes governed external web page retrieval through Firecrawl
// (or a frozen replay fixture in evaluation mode) on a web-capable outbound Operator.
type WebFetchTool struct{}

// Name returns the tool identifier.
func (t *WebFetchTool) Name() string {
	return constants.MCPToolWebFetch
}

// Description returns a human-readable description.
func (t *WebFetchTool) Description() string {
	return "Fetches a public web page as markdown through a governed Firecrawl provider on a web-capable outbound Operator. Returns markdown content with provider, timestamp, HTTP status, content length, and content SHA-256."
}

// InputSchema returns the JSON Schema for tool validation.
func (t *WebFetchTool) InputSchema() *InputSchema {
	return &InputSchema{
		Type: "object",
		Properties: map[string]*PropertySchema{
			"url": {
				Type:        "string",
				Description: "Public http or https URL to fetch",
			},
			"only_main_content": {
				Type:        "boolean",
				Description: "When true (default), extract only the page's main content",
			},
		},
		Required: []string{"url"},
	}
}

// Execute runs governed web_fetch through the Operator's configured web egress executor.
func (t *WebFetchTool) Execute(ctx context.Context, args json.RawMessage) (CallToolResult, error) {
	var req WebFetchRequest
	if err := json.Unmarshal(args, &req); err != nil {
		return CallToolResult{}, fmt.Errorf("web_fetch: %w: %w", constants.ErrMCPUnmarshalArguments, err)
	}
	if strings.TrimSpace(req.URL) == "" {
		return CallToolResult{}, fmt.Errorf("web_fetch: url is required: %w", constants.ErrMissingRequiredField)
	}
	exec := webEgressExecutorFromContext(ctx)
	if exec == nil {
		return CallToolResult{}, fmt.Errorf("web_fetch: %w", constants.ErrWebProviderNotConfigured)
	}
	resp, err := exec.Fetch(ctx, webBudgetScopeFromContext(ctx), req)
	if err != nil {
		return CallToolResult{}, fmt.Errorf("web_fetch: %w", err)
	}
	return marshalResult(t.Name(), resp)
}

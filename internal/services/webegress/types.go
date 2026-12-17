// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package webegress implements governed external web search (Tavily) and
// web fetch (Firecrawl) execution for web-capable outbound Operators.
//
// Every outbound query or URL is screened by the runtime egress scrubber and
// URL validator before dispatch, gated by a hard per-run budget cap, and
// authenticated strictly from the Operator's sealed vault (never environment
// variables or plaintext files). Responses carry provider, target, timestamp,
// HTTP status, content length, and a SHA-256 digest over the returned content.
package webegress

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	// ProviderTavily identifies responses served by the Tavily Search API.
	ProviderTavily = "tavily"
	// ProviderFirecrawl identifies responses served by the Firecrawl Scrape API.
	ProviderFirecrawl = "firecrawl"

	// ReplaySchemaVersion is the schema version required by frozen replay files.
	ReplaySchemaVersion = "web-replay.v1"

	defaultSearchMaxResults = 5
	maxSearchMaxResults     = 10
	maxQueryLength          = 2000
	defaultSearchDepth      = "basic"
	defaultBudgetScope      = "default"
)

// CredentialVault retrieves sealed API keys from the Operator's runtime vault.
// No key is accepted through requests, environment variables, or CLI flags.
type CredentialVault interface {
	DecryptSecret(name string) (string, error)
}

// EgressScrubber scrubs sensitive material before outbound transmission and
// before receipt hashing. Satisfied by *scrubbing.ScrubbingService.
type EgressScrubber interface {
	IsEnabled() bool
	ScrubText(ctx context.Context, text string) string
}

// Provider executes a single validated web search or fetch against either a
// live upstream API (Tavily/Firecrawl) or a frozen replay fixture.
type Provider interface {
	Search(ctx context.Context, req SearchRequest) (SearchResponse, error)
	Fetch(ctx context.Context, req FetchRequest) (FetchResponse, error)
}

// Executor is the governed web egress entry point invoked by native MCP tools.
type Executor interface {
	Search(ctx context.Context, scope string, req SearchRequest) (SearchResponse, error)
	Fetch(ctx context.Context, scope string, req FetchRequest) (FetchResponse, error)
}

// SearchRequest is the typed input to governed web_search.
type SearchRequest struct {
	Query          string   `json:"query"`
	MaxResults     int      `json:"max_results,omitempty"`
	SearchDepth    string   `json:"search_depth,omitempty"`
	IncludeDomains []string `json:"include_domains,omitempty"`
	ExcludeDomains []string `json:"exclude_domains,omitempty"`
}

// SearchHit is one structured result returned by web_search.
type SearchHit struct {
	Title   string  `json:"title"`
	URL     string  `json:"url"`
	Content string  `json:"content"`
	Score   float64 `json:"score,omitempty"`
}

// SearchResponse is the receipt-bearing output of governed web_search.
type SearchResponse struct {
	Provider      string      `json:"provider"`
	Query         string      `json:"query"`
	RetrievedAt   string      `json:"retrieved_at"`
	HTTPStatus    int         `json:"http_status"`
	ContentLength int         `json:"content_length"`
	ContentSHA256 string      `json:"content_sha256"`
	Results       []SearchHit `json:"results"`
}

// FetchRequest is the typed input to governed web_fetch.
type FetchRequest struct {
	URL             string `json:"url"`
	OnlyMainContent *bool  `json:"only_main_content,omitempty"`
}

// FetchResponse is the receipt-bearing output of governed web_fetch.
type FetchResponse struct {
	Provider      string `json:"provider"`
	URL           string `json:"url"`
	Title         string `json:"title,omitempty"`
	RetrievedAt   string `json:"retrieved_at"`
	HTTPStatus    int    `json:"http_status"`
	ContentLength int    `json:"content_length"`
	ContentSHA256 string `json:"content_sha256"`
	Markdown      string `json:"markdown"`
}

// ComputeSearchContentDigest returns the byte length and lowercase hex SHA-256
// digest of the canonical JSON encoding of results.
func ComputeSearchContentDigest(results []SearchHit) (int, string, error) {
	if results == nil {
		results = []SearchHit{}
	}
	raw, err := json.Marshal(results)
	if err != nil {
		return 0, "", fmt.Errorf("webegress: marshal search results for digest: %w", err)
	}
	sum := sha256.Sum256(raw)
	return len(raw), hex.EncodeToString(sum[:]), nil
}

// ComputeFetchContentDigest returns the byte length and lowercase hex SHA-256
// digest of markdown.
func ComputeFetchContentDigest(markdown string) (int, string) {
	sum := sha256.Sum256([]byte(markdown))
	return len(markdown), hex.EncodeToString(sum[:])
}

func normalizeQuery(q string) string {
	return strings.TrimSpace(q)
}

func normalizeURLKey(u string) string {
	return strings.TrimSpace(u)
}

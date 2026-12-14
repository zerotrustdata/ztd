// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package webegress

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/scrubbing"
)

// Service enforces outbound egress scrubbing, URL validation, per-run budget
// caps, and deterministic content digesting around a Provider.
type Service struct {
	provider Provider
	scrubber EgressScrubber
	budget   int
	now      func() time.Time

	mu     sync.Mutex
	counts map[string]int
}

// NewService constructs a governed web egress service. It fails closed when
// any required dependency is nil, the scrubber is disabled, or budget <= 0.
func NewService(provider Provider, scrubber EgressScrubber, budget int) (*Service, error) {
	if provider == nil {
		return nil, fmt.Errorf("webegress: %w", constants.ErrWebProviderNotConfigured)
	}
	if scrubber == nil || !scrubber.IsEnabled() {
		return nil, fmt.Errorf("webegress: %w", constants.ErrEgressScrubberUnavailable)
	}
	if budget <= 0 {
		return nil, fmt.Errorf("webegress: budget %d: %w", budget, constants.ErrWebEgressBudgetInvalid)
	}
	return &Service{
		provider: provider,
		scrubber: scrubber,
		budget:   budget,
		now:      func() time.Time { return time.Now().UTC() },
		counts:   make(map[string]int),
	}, nil
}

// Budget returns the configured per-run call cap.
func (s *Service) Budget() int {
	return s.budget
}

// Usage returns the number of calls consumed in scope so far.
func (s *Service) Usage(scope string) int {
	key := budgetScopeKey(scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts[key]
}

// Search validates and screens the outbound query, enforces the per-run budget,
// invokes the configured Provider, scrubs returned snippets, and computes the
// content length and SHA-256 digest over the exact returned results.
func (s *Service) Search(ctx context.Context, scope string, req SearchRequest) (SearchResponse, error) {
	if !s.scrubber.IsEnabled() {
		return SearchResponse{}, fmt.Errorf("webegress: search: %w", constants.ErrEgressScrubberUnavailable)
	}
	normalized, err := validateSearchRequest(req)
	if err != nil {
		return SearchResponse{}, err
	}
	if err := s.screenOutboundText(ctx, "query", normalized.Query); err != nil {
		return SearchResponse{}, err
	}
	for _, domain := range normalized.IncludeDomains {
		if err := s.screenOutboundText(ctx, "include_domains", domain); err != nil {
			return SearchResponse{}, err
		}
	}
	for _, domain := range normalized.ExcludeDomains {
		if err := s.screenOutboundText(ctx, "exclude_domains", domain); err != nil {
			return SearchResponse{}, err
		}
	}
	if err := s.reserveBudget(scope); err != nil {
		return SearchResponse{}, err
	}

	resp, err := s.provider.Search(ctx, normalized)
	if err != nil {
		return SearchResponse{}, err
	}
	if resp.Provider == "" {
		resp.Provider = ProviderTavily
	}
	if resp.Query == "" {
		resp.Query = normalized.Query
	}
	if resp.RetrievedAt == "" {
		resp.RetrievedAt = s.now().UTC().Format(time.RFC3339Nano)
	}
	if resp.Results == nil {
		resp.Results = []SearchHit{}
	}
	for i := range resp.Results {
		resp.Results[i].Title = s.scrubber.ScrubText(ctx, resp.Results[i].Title)
		resp.Results[i].Content = s.scrubber.ScrubText(ctx, resp.Results[i].Content)
	}
	contentLen, digest, err := ComputeSearchContentDigest(resp.Results)
	if err != nil {
		return SearchResponse{}, err
	}
	resp.ContentLength = contentLen
	resp.ContentSHA256 = digest
	return resp, nil
}

// Fetch validates and screens the outbound URL, enforces the per-run budget,
// invokes the configured Provider, scrubs returned markdown, and computes the
// content length and SHA-256 digest over the exact returned markdown.
func (s *Service) Fetch(ctx context.Context, scope string, req FetchRequest) (FetchResponse, error) {
	if !s.scrubber.IsEnabled() {
		return FetchResponse{}, fmt.Errorf("webegress: fetch: %w", constants.ErrEgressScrubberUnavailable)
	}
	parsedURL, err := ValidatePublicURL(req.URL)
	if err != nil {
		return FetchResponse{}, err
	}
	cleanURL := parsedURL.String()
	if err := s.screenOutboundText(ctx, "url", cleanURL); err != nil {
		return FetchResponse{}, err
	}
	if err := s.reserveBudget(scope); err != nil {
		return FetchResponse{}, err
	}

	normalized := FetchRequest{
		URL:             cleanURL,
		OnlyMainContent: req.OnlyMainContent,
	}
	resp, err := s.provider.Fetch(ctx, normalized)
	if err != nil {
		return FetchResponse{}, err
	}
	if resp.Provider == "" {
		resp.Provider = ProviderFirecrawl
	}
	if resp.URL == "" {
		resp.URL = cleanURL
	}
	if resp.RetrievedAt == "" {
		resp.RetrievedAt = s.now().UTC().Format(time.RFC3339Nano)
	}
	resp.Title = s.scrubber.ScrubText(ctx, resp.Title)
	resp.Markdown = s.scrubber.ScrubText(ctx, resp.Markdown)
	resp.ContentLength, resp.ContentSHA256 = ComputeFetchContentDigest(resp.Markdown)
	return resp, nil
}

func (s *Service) screenOutboundText(ctx context.Context, field, value string) error {
	if scrubbing.ContainsToken([]byte(value)) {
		return fmt.Errorf("webegress: %s contains tokenized sensitive reference: %w", field, constants.ErrWebEgressBlocked)
	}
	if scrubbed := s.scrubber.ScrubText(ctx, value); scrubbed != value {
		return fmt.Errorf("webegress: %s matched egress scrubber pattern: %w", field, constants.ErrWebEgressBlocked)
	}
	return nil
}

func (s *Service) reserveBudget(scope string) error {
	key := budgetScopeKey(scope)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.counts[key] >= s.budget {
		return fmt.Errorf("webegress: scope %q reached cap %d: %w", key, s.budget, constants.ErrWebEgressBudgetExceeded)
	}
	s.counts[key]++
	return nil
}

func budgetScopeKey(scope string) string {
	trimmed := strings.TrimSpace(scope)
	if trimmed == "" {
		return defaultBudgetScope
	}
	return trimmed
}

func validateSearchRequest(req SearchRequest) (SearchRequest, error) {
	query := normalizeQuery(req.Query)
	if query == "" {
		return SearchRequest{}, fmt.Errorf("webegress: search query is required: %w", constants.ErrMissingRequiredField)
	}
	if len(query) > maxQueryLength {
		return SearchRequest{}, fmt.Errorf("webegress: search query exceeds %d bytes: %w", maxQueryLength, constants.ErrValidationFailed)
	}
	maxResults := req.MaxResults
	if maxResults == 0 {
		maxResults = defaultSearchMaxResults
	}
	if maxResults < 1 || maxResults > maxSearchMaxResults {
		return SearchRequest{}, fmt.Errorf("webegress: max_results %d must be between 1 and %d: %w", maxResults, maxSearchMaxResults, constants.ErrValidationFailed)
	}
	depth := strings.TrimSpace(req.SearchDepth)
	if depth == "" {
		depth = defaultSearchDepth
	}
	if depth != "basic" && depth != "advanced" {
		return SearchRequest{}, fmt.Errorf("webegress: search_depth %q must be basic or advanced: %w", depth, constants.ErrValidationFailed)
	}
	return SearchRequest{
		Query:          query,
		MaxResults:     maxResults,
		SearchDepth:    depth,
		IncludeDomains: cleanDomains(req.IncludeDomains),
		ExcludeDomains: cleanDomains(req.ExcludeDomains),
	}, nil
}

func cleanDomains(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, d := range in {
		if trimmed := strings.TrimSpace(d); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// ValidatePublicURL enforces that rawURL is a public http/https URL with no
// embedded credentials and no loopback, private, link-local, or cloud metadata
// host.
func ValidatePublicURL(rawURL string) (*url.URL, error) {
	trimmed := normalizeURLKey(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("webegress: url is required: %w", constants.ErrMissingRequiredField)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("webegress: parse url: %w: %w", constants.ErrValidationFailed, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("webegress: scheme %q: %w", parsed.Scheme, constants.ErrMCPValidateURLInvalidScheme)
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return nil, fmt.Errorf("webegress: %w", constants.ErrMCPValidateURLMissingHost)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("webegress: embedded credentials rejected: %w", constants.ErrWebEgressBlocked)
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return nil, fmt.Errorf("webegress: host %q: %w", host, constants.ErrMCPValidateURLLoopbackAddress)
	}
	if host == "metadata.google.internal" || host == "metadata" || strings.HasSuffix(host, ".internal") {
		return nil, fmt.Errorf("webegress: host %q: %w", host, constants.ErrMCPValidateURLPrivateAddress)
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() {
			return nil, fmt.Errorf("webegress: ip %q: %w", host, constants.ErrMCPValidateURLLoopbackAddress)
		}
		if ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
			return nil, fmt.Errorf("webegress: ip %q: %w", host, constants.ErrMCPValidateURLPrivateAddress)
		}
	}
	return parsed, nil
}

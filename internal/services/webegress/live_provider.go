// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package webegress

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
)

const (
	// DefaultTavilySearchEndpoint is the canonical Tavily Search API endpoint.
	DefaultTavilySearchEndpoint = "https://api.tavily.com/search"
	// DefaultFirecrawlScrapeEndpoint is the canonical Firecrawl v2 Scrape API endpoint.
	DefaultFirecrawlScrapeEndpoint = "https://api.firecrawl.dev/v2/scrape"

	webProviderRequestTimeout = 30 * time.Second
	maxSearchResponseBytes    = 2 << 20 // 2 MiB
	maxFetchResponseBytes     = 4 << 20 // 4 MiB
)

// LiveProvider calls Tavily (web_search) and Firecrawl (web_fetch) using API
// keys decrypted from the Operator's sealed vault on each call. It never reads
// environment variables or plaintext files, and never follows HTTP redirects.
type LiveProvider struct {
	vault             CredentialVault
	client            *http.Client
	tavilyEndpoint    string
	firecrawlEndpoint string
	now               func() time.Time
}

// NewLiveProvider constructs a LiveProvider backed by vault. Fails closed if
// vault is nil.
func NewLiveProvider(vault CredentialVault) (*LiveProvider, error) {
	if vault == nil {
		return nil, fmt.Errorf("webegress: live provider: %w", constants.ErrVaultNotInitialized)
	}
	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: webProviderRequestTimeout,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}
	baseClient := &http.Client{
		Timeout:   webProviderRequestTimeout,
		Transport: transport,
	}
	return &LiveProvider{
		vault:             vault,
		client:            httpclient.WithoutRedirects(baseClient, http.ErrUseLastResponse),
		tavilyEndpoint:    DefaultTavilySearchEndpoint,
		firecrawlEndpoint: DefaultFirecrawlScrapeEndpoint,
		now:               func() time.Time { return time.Now().UTC() },
	}, nil
}

type tavilySearchPayload struct {
	Query          string   `json:"query"`
	MaxResults     int      `json:"max_results,omitempty"`
	SearchDepth    string   `json:"search_depth,omitempty"`
	IncludeDomains []string `json:"include_domains,omitempty"`
	ExcludeDomains []string `json:"exclude_domains,omitempty"`
}

type tavilySearchReply struct {
	Query   string            `json:"query"`
	Results []tavilySearchHit `json:"results"`
}

type tavilySearchHit struct {
	Title   string  `json:"title"`
	URL     string  `json:"url"`
	Content string  `json:"content"`
	Score   float64 `json:"score"`
}

type firecrawlScrapePayload struct {
	URL             string   `json:"url"`
	Formats         []string `json:"formats"`
	OnlyMainContent bool     `json:"onlyMainContent"`
}

type firecrawlScrapeReply struct {
	Success bool                `json:"success"`
	Data    firecrawlScrapeData `json:"data"`
	Error   string              `json:"error,omitempty"`
}

type firecrawlScrapeData struct {
	Markdown string                  `json:"markdown"`
	Metadata firecrawlScrapeMetadata `json:"metadata"`
}

type firecrawlScrapeMetadata struct {
	Title      string `json:"title"`
	SourceURL  string `json:"sourceURL"`
	StatusCode int    `json:"statusCode"`
}

// Search executes a governed Tavily search request using the vault-stored key.
func (p *LiveProvider) Search(ctx context.Context, req SearchRequest) (SearchResponse, error) {
	apiKey, err := p.loadCredential(constants.WebCredentialTavily)
	if err != nil {
		return SearchResponse{}, err
	}
	bodyBytes, err := json.Marshal(tavilySearchPayload(req))
	if err != nil {
		return SearchResponse{}, fmt.Errorf("webegress: tavily: marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.tavilyEndpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return SearchResponse{}, fmt.Errorf("webegress: tavily: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)

	status, respBytes, err := p.doRequest(httpReq, maxSearchResponseBytes, ProviderTavily)
	if err != nil {
		return SearchResponse{}, err
	}

	var reply tavilySearchReply
	if err := json.Unmarshal(respBytes, &reply); err != nil {
		return SearchResponse{}, fmt.Errorf("webegress: tavily: decode response: %w: %w", constants.ErrWebProviderResponseInvalid, err)
	}

	hits := make([]SearchHit, 0, len(reply.Results))
	for _, r := range reply.Results {
		hits = append(hits, SearchHit(r))
	}
	contentLen, digest, err := ComputeSearchContentDigest(hits)
	if err != nil {
		return SearchResponse{}, err
	}
	query := req.Query
	if reply.Query != "" {
		query = reply.Query
	}
	return SearchResponse{
		Provider:      ProviderTavily,
		Query:         query,
		RetrievedAt:   p.now().UTC().Format(time.RFC3339Nano),
		HTTPStatus:    status,
		ContentLength: contentLen,
		ContentSHA256: digest,
		Results:       hits,
	}, nil
}

// Fetch executes a governed Firecrawl scrape request using the vault-stored key.
func (p *LiveProvider) Fetch(ctx context.Context, req FetchRequest) (FetchResponse, error) {
	apiKey, err := p.loadCredential(constants.WebCredentialFirecrawl)
	if err != nil {
		return FetchResponse{}, err
	}
	onlyMain := true
	if req.OnlyMainContent != nil {
		onlyMain = *req.OnlyMainContent
	}
	bodyBytes, err := json.Marshal(firecrawlScrapePayload{
		URL:             req.URL,
		Formats:         []string{"markdown"},
		OnlyMainContent: onlyMain,
	})
	if err != nil {
		return FetchResponse{}, fmt.Errorf("webegress: firecrawl: marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.firecrawlEndpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return FetchResponse{}, fmt.Errorf("webegress: firecrawl: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)

	status, respBytes, err := p.doRequest(httpReq, maxFetchResponseBytes, ProviderFirecrawl)
	if err != nil {
		return FetchResponse{}, err
	}

	var reply firecrawlScrapeReply
	if err := json.Unmarshal(respBytes, &reply); err != nil {
		return FetchResponse{}, fmt.Errorf("webegress: firecrawl: decode response: %w: %w", constants.ErrWebProviderResponseInvalid, err)
	}
	if !reply.Success {
		return FetchResponse{}, fmt.Errorf("webegress: firecrawl: unsuccessful scrape: %w", constants.ErrWebProviderRequestFailed)
	}
	targetStatus := status
	if reply.Data.Metadata.StatusCode > 0 {
		targetStatus = reply.Data.Metadata.StatusCode
	}
	contentLen, digest := ComputeFetchContentDigest(reply.Data.Markdown)
	return FetchResponse{
		Provider:      ProviderFirecrawl,
		URL:           req.URL,
		Title:         reply.Data.Metadata.Title,
		RetrievedAt:   p.now().UTC().Format(time.RFC3339Nano),
		HTTPStatus:    targetStatus,
		ContentLength: contentLen,
		ContentSHA256: digest,
		Markdown:      reply.Data.Markdown,
	}, nil
}

func (p *LiveProvider) loadCredential(name string) (string, error) {
	key, err := p.vault.DecryptSecret(name)
	if err != nil {
		if errors.Is(err, constants.ErrNotFound) || errors.Is(err, constants.ErrKeyStoreReadFailed) {
			return "", fmt.Errorf("webegress: vault secret %q: %w: %w", name, constants.ErrWebCredentialMissing, err)
		}
		return "", fmt.Errorf("webegress: read vault secret %q: %w", name, err)
	}
	trimmed := strings.TrimSpace(key)
	if trimmed == "" || strings.ContainsAny(key, "\r\n") {
		return "", fmt.Errorf("webegress: vault secret %q: %w", name, constants.ErrWebCredentialInvalid)
	}
	return trimmed, nil
}

func (p *LiveProvider) doRequest(httpReq *http.Request, maxBytes int64, provider string) (int, []byte, error) {
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return 0, nil, fmt.Errorf("webegress: %s: %w: %w", provider, constants.ErrWebProviderRequestFailed, err)
	}
	defer resp.Body.Close()

	limited := io.LimitReader(resp.Body, maxBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("webegress: %s: read response: %w: %w", provider, constants.ErrWebProviderRequestFailed, err)
	}
	if int64(len(body)) > maxBytes {
		return resp.StatusCode, nil, fmt.Errorf("webegress: %s: response exceeds %d bytes: %w", provider, maxBytes, constants.ErrWebProviderResponseInvalid)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, nil, fmt.Errorf("webegress: %s: HTTP %d: %w", provider, resp.StatusCode, constants.ErrWebProviderRequestFailed)
	}
	return resp.StatusCode, body, nil
}

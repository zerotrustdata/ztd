// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package webegress

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/zerotrustdata/ztd/internal/constants"
)

const maxReplayFixtureBytes = 32 * 1024 * 1024

// ReplayFixture is the frozen record-and-replay bundle used by deterministic
// evaluation cells so eval runs never touch the live web.
type ReplayFixture struct {
	SchemaVersion string              `json:"schema_version"`
	Searches      []ReplaySearchEntry `json:"searches,omitempty"`
	Fetches       []ReplayFetchEntry  `json:"fetches,omitempty"`
}

// ReplaySearchEntry pins one deterministic web_search response by query.
type ReplaySearchEntry struct {
	Query    string         `json:"query"`
	Response SearchResponse `json:"response"`
}

// ReplayFetchEntry pins one deterministic web_fetch response by URL.
type ReplayFetchEntry struct {
	URL      string        `json:"url"`
	Response FetchResponse `json:"response"`
}

// ReplayProvider serves frozen search and fetch records without opening any
// network socket. Unknown queries or URLs fail closed with ErrWebReplayMiss.
type ReplayProvider struct {
	searches map[string]SearchResponse
	fetches  map[string]FetchResponse
}

// NewReplayProvider validates and indexes fixture, verifying every pinned
// ContentSHA256 and ContentLength before admitting the fixture.
func NewReplayProvider(fixture ReplayFixture) (*ReplayProvider, error) {
	if fixture.SchemaVersion != ReplaySchemaVersion {
		return nil, fmt.Errorf("webegress: replay schema %q, want %q: %w", fixture.SchemaVersion, ReplaySchemaVersion, constants.ErrWebReplayInvalid)
	}
	searches := make(map[string]SearchResponse, len(fixture.Searches))
	for _, entry := range fixture.Searches {
		key := normalizeQuery(entry.Query)
		if key == "" {
			return nil, fmt.Errorf("webegress: replay search entry has empty query: %w", constants.ErrWebReplayInvalid)
		}
		if _, dup := searches[key]; dup {
			return nil, fmt.Errorf("webegress: duplicate replay search query %q: %w", key, constants.ErrWebReplayInvalid)
		}
		resp := entry.Response
		if resp.Results == nil {
			resp.Results = []SearchHit{}
		}
		wantLen, wantHash, err := ComputeSearchContentDigest(resp.Results)
		if err != nil {
			return nil, fmt.Errorf("webegress: replay search %q: %w", key, err)
		}
		if resp.ContentSHA256 == "" || resp.ContentSHA256 != wantHash {
			return nil, fmt.Errorf("webegress: replay search %q sha256 mismatch: %w", key, constants.ErrWebReplayInvalid)
		}
		if resp.ContentLength != wantLen {
			return nil, fmt.Errorf("webegress: replay search %q content_length mismatch: %w", key, constants.ErrWebReplayInvalid)
		}
		if resp.Provider == "" {
			resp.Provider = ProviderTavily
		}
		if resp.Query == "" {
			resp.Query = key
		}
		searches[key] = resp
	}

	fetches := make(map[string]FetchResponse, len(fixture.Fetches))
	for _, entry := range fixture.Fetches {
		key := normalizeURLKey(entry.URL)
		if key == "" {
			return nil, fmt.Errorf("webegress: replay fetch entry has empty url: %w", constants.ErrWebReplayInvalid)
		}
		if _, dup := fetches[key]; dup {
			return nil, fmt.Errorf("webegress: duplicate replay fetch url %q: %w", key, constants.ErrWebReplayInvalid)
		}
		resp := entry.Response
		wantLen, wantHash := ComputeFetchContentDigest(resp.Markdown)
		if resp.ContentSHA256 == "" || resp.ContentSHA256 != wantHash {
			return nil, fmt.Errorf("webegress: replay fetch %q sha256 mismatch: %w", key, constants.ErrWebReplayInvalid)
		}
		if resp.ContentLength != wantLen {
			return nil, fmt.Errorf("webegress: replay fetch %q content_length mismatch: %w", key, constants.ErrWebReplayInvalid)
		}
		if resp.Provider == "" {
			resp.Provider = ProviderFirecrawl
		}
		if resp.URL == "" {
			resp.URL = key
		}
		fetches[key] = resp
	}

	return &ReplayProvider{
		searches: searches,
		fetches:  fetches,
	}, nil
}

// LoadReplayProvider reads a ReplayFixture JSON file from disk and validates it.
func LoadReplayProvider(path string) (*ReplayProvider, error) {
	if path == "" {
		return nil, fmt.Errorf("webegress: replay path is empty: %w", constants.ErrWebReplayInvalid)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("webegress: open replay file: %w: %w", constants.ErrWebReplayInvalid, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxReplayFixtureBytes+1))
	if err != nil {
		return nil, fmt.Errorf("webegress: read replay file: %w: %w", constants.ErrWebReplayInvalid, err)
	}
	if len(data) > maxReplayFixtureBytes {
		return nil, fmt.Errorf("webegress: replay file exceeds %d bytes: %w", maxReplayFixtureBytes, constants.ErrWebReplayInvalid)
	}
	var fixture ReplayFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		return nil, fmt.Errorf("webegress: decode replay file: %w: %w", constants.ErrWebReplayInvalid, err)
	}
	return NewReplayProvider(fixture)
}

// Search returns the frozen response for req.Query or fails closed on miss.
func (p *ReplayProvider) Search(_ context.Context, req SearchRequest) (SearchResponse, error) {
	key := normalizeQuery(req.Query)
	resp, ok := p.searches[key]
	if !ok {
		return SearchResponse{}, fmt.Errorf("webegress: replay search miss for %q: %w", key, constants.ErrWebReplayMiss)
	}
	cp := resp
	cp.Results = append([]SearchHit(nil), resp.Results...)
	return cp, nil
}

// Fetch returns the frozen response for req.URL or fails closed on miss.
func (p *ReplayProvider) Fetch(_ context.Context, req FetchRequest) (FetchResponse, error) {
	key := normalizeURLKey(req.URL)
	resp, ok := p.fetches[key]
	if !ok {
		return FetchResponse{}, fmt.Errorf("webegress: replay fetch miss for %q: %w", key, constants.ErrWebReplayMiss)
	}
	return resp, nil
}

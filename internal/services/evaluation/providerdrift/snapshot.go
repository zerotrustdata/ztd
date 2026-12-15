// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package providerdrift validates frozen hosted-provider snapshots, computes
// deterministic diffs between intake and release snapshots, and flags active
// campaigns or frozen registry variants impacted by model retirements,
// deprecations, pricing changes, or context-window drift.
package providerdrift

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"

	embedded "github.com/zerotrustdata/ztd/eval/provider-snapshots"
	"github.com/zerotrustdata/ztd/internal/constants"
)

const (
	// SnapshotSchemaVersion is the schema tag required by every frozen
	// hosted-provider snapshot document.
	SnapshotSchemaVersion = "provider-snapshot.v1"

	// BaselineSnapshotFilename is the embedded release baseline snapshot.
	BaselineSnapshotFilename = "v1.14.0-hosted-providers.json"
)

// LifecycleStatus classifies a hosted model's operational lifecycle state.
type LifecycleStatus string

const (
	StatusActive     LifecycleStatus = "active"
	StatusDeprecated LifecycleStatus = "deprecated"
	StatusRetired    LifecycleStatus = "retired"
)

// Snapshot is one frozen point-in-time record of hosted provider catalogs,
// pricing, and deprecation announcements captured at intake or release time.
type Snapshot struct {
	SchemaVersion   string             `json:"schema_version"`
	SnapshotID      string             `json:"snapshot_id"`
	PlatformRelease string             `json:"platform_release"`
	CapturedAt      string             `json:"captured_at"`
	Notes           string             `json:"notes,omitempty"`
	Providers       []ProviderSnapshot `json:"providers"`
}

// ProviderSnapshot captures one hosted provider's canonical origin, source
// documentation URLs, and observed model catalog entries.
type ProviderSnapshot struct {
	Provider   string          `json:"provider"`
	APIOrigin  string          `json:"api_origin"`
	SourceURLs []string        `json:"source_urls"`
	Models     []ModelSnapshot `json:"models"`
}

// ModelSnapshot captures one hosted model's lifecycle, pricing, and context
// attributes inside a ProviderSnapshot.
type ModelSnapshot struct {
	ModelID            string          `json:"model_id"`
	Status             LifecycleStatus `json:"status"`
	DeprecationDate    string          `json:"deprecation_date,omitempty"`
	RetirementDate     string          `json:"retirement_date,omitempty"`
	ReplacementModel   string          `json:"replacement_model,omitempty"`
	InputPricePerMTok  *float64        `json:"input_price_per_mtok,omitempty"`
	OutputPricePerMTok *float64        `json:"output_price_per_mtok,omitempty"`
	ContextWindow      uint64          `json:"context_window,omitempty"`
	Notes              string          `json:"notes,omitempty"`
}

var isoDatePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// BuiltinBaseline loads and validates the embedded baseline provider snapshot
// and returns it alongside its SHA-256 hex digest.
func BuiltinBaseline() (Snapshot, string, error) {
	raw, err := embedded.FS.ReadFile(BaselineSnapshotFilename)
	if err != nil {
		return Snapshot{}, "", fmt.Errorf("providerdrift: read embedded baseline %s: %w", BaselineSnapshotFilename, err)
	}
	return ParseSnapshot(raw)
}

// ParseSnapshot decodes and validates a frozen provider-snapshot.v1 JSON
// payload with DisallowUnknownFields and returns the snapshot and its SHA-256
// digest over the raw payload bytes.
func ParseSnapshot(raw []byte) (Snapshot, string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()

	var snap Snapshot
	if err := dec.Decode(&snap); err != nil {
		return Snapshot{}, "", fmt.Errorf("providerdrift: decode snapshot: %w: %w", constants.ErrEvaluationProviderSnapshotInvalid, err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Snapshot{}, "", fmt.Errorf("providerdrift: trailing JSON data: %w", constants.ErrEvaluationProviderSnapshotInvalid)
	}
	if err := ValidateSnapshot(snap); err != nil {
		return Snapshot{}, "", err
	}
	sum := sha256.Sum256(raw)
	return snap, hex.EncodeToString(sum[:]), nil
}

// ValidateSnapshot enforces schema, provider class, origin, date, URL, and
// uniqueness invariants on a Snapshot.
func ValidateSnapshot(snap Snapshot) error {
	if snap.SchemaVersion != SnapshotSchemaVersion {
		return fmt.Errorf("providerdrift: schema_version %q must be %q: %w", snap.SchemaVersion, SnapshotSchemaVersion, constants.ErrEvaluationProviderSnapshotInvalid)
	}
	if strings.TrimSpace(snap.SnapshotID) == "" {
		return fmt.Errorf("providerdrift: snapshot_id is required: %w", constants.ErrEvaluationProviderSnapshotInvalid)
	}
	if strings.TrimSpace(snap.PlatformRelease) == "" {
		return fmt.Errorf("providerdrift: platform_release is required: %w", constants.ErrEvaluationProviderSnapshotInvalid)
	}
	if !isoDatePattern.MatchString(snap.CapturedAt) {
		return fmt.Errorf("providerdrift: captured_at %q must be YYYY-MM-DD: %w", snap.CapturedAt, constants.ErrEvaluationProviderSnapshotInvalid)
	}
	if len(snap.Providers) == 0 {
		return fmt.Errorf("providerdrift: providers must not be empty: %w", constants.ErrEvaluationProviderSnapshotInvalid)
	}
	seenProviders := make(map[string]struct{}, len(snap.Providers))
	for _, p := range snap.Providers {
		if err := validateProviderSnapshot(p, seenProviders); err != nil {
			return err
		}
	}
	return nil
}

func validateProviderSnapshot(p ProviderSnapshot, seenProviders map[string]struct{}) error {
	if !constants.IsHostedInferenceProvider(p.Provider) {
		return fmt.Errorf("providerdrift: unknown hosted provider %q: %w", p.Provider, constants.ErrEvaluationProviderSnapshotInvalid)
	}
	if _, dup := seenProviders[p.Provider]; dup {
		return fmt.Errorf("providerdrift: duplicate provider %q: %w", p.Provider, constants.ErrEvaluationProviderSnapshotInvalid)
	}
	seenProviders[p.Provider] = struct{}{}

	expectedOrigin, _ := constants.HostedInferenceProviderOrigin(p.Provider)
	if p.APIOrigin != expectedOrigin {
		return fmt.Errorf("providerdrift: provider %q api_origin %q must match canonical %q: %w", p.Provider, p.APIOrigin, expectedOrigin, constants.ErrEvaluationProviderSnapshotInvalid)
	}
	if len(p.SourceURLs) == 0 {
		return fmt.Errorf("providerdrift: provider %q must declare at least one source_url: %w", p.Provider, constants.ErrEvaluationProviderSnapshotInvalid)
	}
	for _, rawURL := range p.SourceURLs {
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
			return fmt.Errorf("providerdrift: provider %q has invalid https source_url %q: %w", p.Provider, rawURL, constants.ErrEvaluationProviderSnapshotInvalid)
		}
	}
	if len(p.Models) == 0 {
		return fmt.Errorf("providerdrift: provider %q must list at least one model: %w", p.Provider, constants.ErrEvaluationProviderSnapshotInvalid)
	}
	seenModels := make(map[string]struct{}, len(p.Models))
	for _, m := range p.Models {
		if err := validateModelSnapshot(p.Provider, m, seenModels); err != nil {
			return err
		}
	}
	return nil
}

func validateModelSnapshot(provider string, m ModelSnapshot, seenModels map[string]struct{}) error {
	if strings.TrimSpace(m.ModelID) == "" {
		return fmt.Errorf("providerdrift: provider %q has empty model_id: %w", provider, constants.ErrEvaluationProviderSnapshotInvalid)
	}
	if _, dup := seenModels[m.ModelID]; dup {
		return fmt.Errorf("providerdrift: provider %q has duplicate model_id %q: %w", provider, m.ModelID, constants.ErrEvaluationProviderSnapshotInvalid)
	}
	seenModels[m.ModelID] = struct{}{}

	switch m.Status {
	case StatusActive, StatusDeprecated, StatusRetired:
	default:
		return fmt.Errorf("providerdrift: provider %q model %q has invalid status %q: %w", provider, m.ModelID, m.Status, constants.ErrEvaluationProviderSnapshotInvalid)
	}
	if m.DeprecationDate != "" && !isoDatePattern.MatchString(m.DeprecationDate) {
		return fmt.Errorf("providerdrift: provider %q model %q deprecation_date %q must be YYYY-MM-DD: %w", provider, m.ModelID, m.DeprecationDate, constants.ErrEvaluationProviderSnapshotInvalid)
	}
	if m.RetirementDate != "" && !isoDatePattern.MatchString(m.RetirementDate) {
		return fmt.Errorf("providerdrift: provider %q model %q retirement_date %q must be YYYY-MM-DD: %w", provider, m.ModelID, m.RetirementDate, constants.ErrEvaluationProviderSnapshotInvalid)
	}
	if m.InputPricePerMTok != nil && *m.InputPricePerMTok < 0 {
		return fmt.Errorf("providerdrift: provider %q model %q input_price_per_mtok must be non-negative: %w", provider, m.ModelID, constants.ErrEvaluationProviderSnapshotInvalid)
	}
	if m.OutputPricePerMTok != nil && *m.OutputPricePerMTok < 0 {
		return fmt.Errorf("providerdrift: provider %q model %q output_price_per_mtok must be non-negative: %w", provider, m.ModelID, constants.ErrEvaluationProviderSnapshotInvalid)
	}
	return nil
}

// ModelCount returns the total number of model entries across all providers.
func (s Snapshot) ModelCount() int {
	total := 0
	for _, p := range s.Providers {
		total += len(p.Models)
	}
	return total
}

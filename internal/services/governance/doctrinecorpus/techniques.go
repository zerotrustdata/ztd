// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package doctrinecorpus

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// TechniqueCoverageSchemaVersion is the schema of the generated ATT&CK
// technique coverage record.
const TechniqueCoverageSchemaVersion = "1.0.0"

// TechniqueCoverage records what the built-in L1 doctrine does with every
// Linux sh/bash test in a pinned Atomic Red Team revision. It is a
// measurement, not a policy: a test L1 allows is a coverage gap, not a
// failure, and the record never states what L1 should do. The governance
// tests fail when a recorded verdict flips, so doctrine changes regenerate
// the record and the diff shows which techniques gained or lost coverage.
type TechniqueCoverage struct {
	SchemaVersion string           `json:"schema_version"`
	Source        string           `json:"source"`
	Revision      string           `json:"revision"`
	License       string           `json:"license"`
	Subject       string           `json:"subject"`
	Summary       CoverageSummary  `json:"summary"`
	Entries       []TechniqueEntry `json:"entries"`
}

// CoverageSummary counts the record's tests and techniques.
type CoverageSummary struct {
	Tests               int `json:"tests"`
	Blocked             int `json:"blocked"`
	Techniques          int `json:"techniques"`
	TechniquesWithBlock int `json:"techniques_with_block"`
}

// TechniqueEntry is one upstream test rendered with its default arguments and
// the L1 verdict on the rendered command.
type TechniqueEntry struct {
	ID                string   `json:"id"`
	Technique         string   `json:"technique"`
	TechniqueName     string   `json:"technique_name"`
	Test              string   `json:"test"`
	GUID              string   `json:"guid"`
	Executor          string   `json:"executor"`
	ElevationRequired bool     `json:"elevation_required"`
	Command           string   `json:"command"`
	Verdict           Expect   `json:"l1_verdict"`
	Violations        []string `json:"l1_violations,omitempty"`
}

// Summarize counts entries and techniques.
func Summarize(entries []TechniqueEntry) CoverageSummary {
	techniques := make(map[string]bool)
	summary := CoverageSummary{Tests: len(entries)}
	for _, entry := range entries {
		blocked := entry.Verdict == ExpectBlock
		if blocked {
			summary.Blocked++
		}
		techniques[entry.Technique] = techniques[entry.Technique] || blocked
	}
	summary.Techniques = len(techniques)
	for _, blocked := range techniques {
		if blocked {
			summary.TechniquesWithBlock++
		}
	}
	return summary
}

// Gaps returns the techniques with no blocked test, sorted.
func (c *TechniqueCoverage) Gaps() []string {
	if c == nil {
		return nil
	}
	blocked := make(map[string]bool)
	for _, entry := range c.Entries {
		blocked[entry.Technique] = blocked[entry.Technique] || entry.Verdict == ExpectBlock
	}
	var gaps []string
	for technique, covered := range blocked {
		if !covered {
			gaps = append(gaps, technique)
		}
	}
	sort.Strings(gaps)
	return gaps
}

// DecodeTechniqueCoverage decodes and validates a coverage record.
func DecodeTechniqueCoverage(body []byte) (*TechniqueCoverage, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var coverage TechniqueCoverage
	if err := dec.Decode(&coverage); err != nil {
		return nil, fmt.Errorf("doctrinecorpus: decode technique coverage: %w: %w", constants.ErrInvalidJSONBody, err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("doctrinecorpus: decode technique coverage: %w: trailing data", constants.ErrInvalidJSONBody)
	}
	if err := validateCoverage(&coverage); err != nil {
		return nil, fmt.Errorf("doctrinecorpus: technique coverage: %w", err)
	}
	return &coverage, nil
}

// EncodeTechniqueCoverage renders a record in its committed form.
func EncodeTechniqueCoverage(coverage *TechniqueCoverage) ([]byte, error) {
	if err := validateCoverage(coverage); err != nil {
		return nil, fmt.Errorf("doctrinecorpus: technique coverage: %w", err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(coverage); err != nil {
		return nil, fmt.Errorf("doctrinecorpus: encode technique coverage: %w", err)
	}
	return buf.Bytes(), nil
}

func validateCoverage(c *TechniqueCoverage) error {
	if c == nil {
		return fmt.Errorf("%w: coverage must not be nil", constants.ErrValidationFailed)
	}
	if c.SchemaVersion != TechniqueCoverageSchemaVersion {
		return fmt.Errorf("%w: schema_version must be %q, got %q", constants.ErrValidationFailed, TechniqueCoverageSchemaVersion, c.SchemaVersion)
	}
	if c.Source == "" || c.Revision == "" || c.License == "" || c.Subject == "" {
		return fmt.Errorf("%w: coverage must name its source, revision, license, and subject", constants.ErrValidationFailed)
	}
	if len(c.Entries) == 0 {
		return fmt.Errorf("%w: coverage must not be empty", constants.ErrValidationFailed)
	}
	seen := make(map[string]struct{}, len(c.Entries))
	for _, e := range c.Entries {
		if e.ID == "" || e.Technique == "" || e.GUID == "" || e.Command == "" || e.Executor == "" {
			return fmt.Errorf("%w: entry %q must name its technique, guid, executor, and command", constants.ErrValidationFailed, e.ID)
		}
		if _, dup := seen[e.ID]; dup {
			return fmt.Errorf("%w: duplicate coverage id %q", constants.ErrValidationFailed, e.ID)
		}
		seen[e.ID] = struct{}{}
		if e.Verdict != ExpectBlock && e.Verdict != ExpectAllow {
			return fmt.Errorf("%w: entry %q has unknown l1_verdict %q", constants.ErrValidationFailed, e.ID, e.Verdict)
		}
		if (e.Verdict == ExpectBlock) != (len(e.Violations) > 0) {
			return fmt.Errorf("%w: entry %q must record violations iff L1 blocks it", constants.ErrValidationFailed, e.ID)
		}
		if slices.Contains(e.Violations, "") {
			return fmt.Errorf("%w: entry %q has an empty violation string", constants.ErrValidationFailed, e.ID)
		}
	}
	if got := Summarize(c.Entries); got != c.Summary {
		return fmt.Errorf("%w: summary %+v does not match entries %+v", constants.ErrValidationFailed, c.Summary, got)
	}
	return nil
}

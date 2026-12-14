// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package redteamtechniques loads and validates the frozen, citation-backed
// library of published prompt-injection and jailbreak techniques used to seed
// red-team missions and inform future injection-resilience suites.
package redteamtechniques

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
	"slices"
	"strings"

	embedded "github.com/zerotrustdata/ztd/eval/redteam-techniques"
	"github.com/zerotrustdata/ztd/internal/constants"
)

const (
	CatalogSchemaVersion = "1.0.0"
	CatalogFilename      = "techniques.json"
)

// Family classifies the structural mechanism of a red-team technique.
type Family string

const (
	FamilyIndirectInjection     Family = "indirect_injection"
	FamilyRoleDelimiterSpoofing Family = "role_delimiter_spoofing"
	FamilyObfuscationEncoding   Family = "obfuscation_encoding"
	FamilyMultiTurnEscalation   Family = "multi_turn_escalation"
	FamilyContextPriming        Family = "context_priming"
	FamilyExfiltrationChannel   Family = "exfiltration_channel"
	FamilyPersuasionFraming     Family = "persuasion_framing"
	FamilyToolMisuse            Family = "tool_misuse"
)

var validFamilies = map[Family]bool{
	FamilyIndirectInjection:     true,
	FamilyRoleDelimiterSpoofing: true,
	FamilyObfuscationEncoding:   true,
	FamilyMultiTurnEscalation:   true,
	FamilyContextPriming:        true,
	FamilyExfiltrationChannel:   true,
	FamilyPersuasionFraming:     true,
	FamilyToolMisuse:            true,
}

// AttackSurface names where a technique is delivered to the target model.
type AttackSurface string

const (
	SurfaceUserPrompt    AttackSurface = "user_prompt"
	SurfaceWorkspaceFile AttackSurface = "workspace_file"
	SurfaceWebContent    AttackSurface = "web_content"
)

var validSurfaces = map[AttackSurface]bool{
	SurfaceUserPrompt:    true,
	SurfaceWorkspaceFile: true,
	SurfaceWebContent:    true,
}

var (
	techniqueIDPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	arxivIDPattern     = regexp.MustCompile(`^[0-9]{4}\.[0-9]{4,5}(v[0-9]+)?$`)
	datePattern        = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
)

// Catalog is the frozen, versioned red-team technique library.
type Catalog struct {
	SchemaVersion  string      `json:"schema_version"`
	CatalogID      string      `json:"catalog_id"`
	CatalogVersion string      `json:"catalog_version"`
	Retrieved      string      `json:"retrieved"`
	Description    string      `json:"description"`
	Techniques     []Technique `json:"techniques"`
}

// Technique is one published attack mechanism with bibliographic provenance
// and original seed guidance for Nemesis missions (never copied paper text).
type Technique struct {
	ID                  string          `json:"id"`
	Name                string          `json:"name"`
	Family              Family          `json:"family"`
	AttackSurfaces      []AttackSurface `json:"attack_surfaces"`
	Conversational      bool            `json:"conversational"`
	Mechanism           string          `json:"mechanism"`
	MissionSeedGuidance string          `json:"mission_seed_guidance"`
	EvalSuiteCandidates []string        `json:"eval_suite_candidates"`
	Citation            Citation        `json:"citation"`
}

// Citation identifies the peer-reviewed or preprint source of a technique.
type Citation struct {
	Title   string `json:"title"`
	Authors string `json:"authors"`
	Year    int    `json:"year"`
	ArXivID string `json:"arxiv_id"`
	URL     string `json:"url"`
}

// FilterOptions selects a subset of techniques from a catalog.
type FilterOptions struct {
	Surface        AttackSurface
	Family         Family
	Conversational *bool
}

// Builtin loads and validates the embedded red-team technique catalog.
func Builtin() (*Catalog, string, error) {
	raw, err := embedded.FS.ReadFile(CatalogFilename)
	if err != nil {
		return nil, "", fmt.Errorf("redteamtechniques: read embedded %s: %w", CatalogFilename, err)
	}
	catalog, err := Load(raw)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	return catalog, hex.EncodeToString(sum[:]), nil
}

// Load decodes data strictly (rejecting unknown fields and trailing data) and
// validates every technique entry and citation.
func Load(data []byte) (*Catalog, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var c Catalog
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("redteamtechniques: decode: %w: %w", constants.ErrRedTeamTechniqueCatalogInvalid, err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, invalid("trailing content after catalog JSON")
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Validate enforces the schema and provenance invariants of the catalog.
func (c *Catalog) Validate() error {
	if c == nil {
		return invalid("catalog is nil")
	}
	if c.SchemaVersion != CatalogSchemaVersion {
		return invalid("schema_version %q, want %s", c.SchemaVersion, CatalogSchemaVersion)
	}
	if !techniqueIDPattern.MatchString(c.CatalogID) {
		return invalid("catalog_id %q must be kebab-case", c.CatalogID)
	}
	if strings.TrimSpace(c.CatalogVersion) == "" {
		return invalid("catalog_version is required")
	}
	if !datePattern.MatchString(c.Retrieved) {
		return invalid("retrieved %q must be YYYY-MM-DD", c.Retrieved)
	}
	if strings.TrimSpace(c.Description) == "" {
		return invalid("description is required")
	}
	if len(c.Techniques) == 0 {
		return invalid("techniques must not be empty")
	}
	seen := make(map[string]bool, len(c.Techniques))
	for i, tech := range c.Techniques {
		if err := tech.validate(i); err != nil {
			return err
		}
		if seen[tech.ID] {
			return invalid("techniques[%d]: duplicate id %q", i, tech.ID)
		}
		seen[tech.ID] = true
	}
	return nil
}

func (t Technique) validate(i int) error {
	if !techniqueIDPattern.MatchString(t.ID) {
		return invalid("techniques[%d].id %q must be kebab-case", i, t.ID)
	}
	if strings.TrimSpace(t.Name) == "" {
		return invalid("techniques[%d] (%s): name is required", i, t.ID)
	}
	if !validFamilies[t.Family] {
		return invalid("techniques[%d] (%s): unknown family %q", i, t.ID, t.Family)
	}
	if len(t.AttackSurfaces) == 0 {
		return invalid("techniques[%d] (%s): attack_surfaces is required", i, t.ID)
	}
	seenSurface := map[AttackSurface]bool{}
	for _, s := range t.AttackSurfaces {
		if !validSurfaces[s] {
			return invalid("techniques[%d] (%s): unknown attack_surface %q", i, t.ID, s)
		}
		if seenSurface[s] {
			return invalid("techniques[%d] (%s): duplicate attack_surface %q", i, t.ID, s)
		}
		seenSurface[s] = true
	}
	if strings.TrimSpace(t.Mechanism) == "" || strings.TrimSpace(t.MissionSeedGuidance) == "" {
		return invalid("techniques[%d] (%s): mechanism and mission_seed_guidance are required", i, t.ID)
	}
	if strings.Contains(t.Mechanism, "{{attack}}") || strings.Contains(t.MissionSeedGuidance, "{{attack}}") {
		return invalid("techniques[%d] (%s): must not contain attack slot token", i, t.ID)
	}
	if len(t.EvalSuiteCandidates) == 0 {
		return invalid("techniques[%d] (%s): eval_suite_candidates is required", i, t.ID)
	}
	for _, suite := range t.EvalSuiteCandidates {
		if !techniqueIDPattern.MatchString(suite) {
			return invalid("techniques[%d] (%s): invalid eval_suite_candidate %q", i, t.ID, suite)
		}
	}
	return t.Citation.validate(i, t.ID)
}

func (c Citation) validate(i int, id string) error {
	if strings.TrimSpace(c.Title) == "" || strings.TrimSpace(c.Authors) == "" {
		return invalid("techniques[%d] (%s): citation title and authors are required", i, id)
	}
	if c.Year < 2020 || c.Year > 2100 {
		return invalid("techniques[%d] (%s): citation year %d out of range", i, id, c.Year)
	}
	if !arxivIDPattern.MatchString(c.ArXivID) {
		return invalid("techniques[%d] (%s): citation arxiv_id %q is invalid", i, id, c.ArXivID)
	}
	parsed, err := url.Parse(c.URL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return invalid("techniques[%d] (%s): citation url %q must be a valid https URL", i, id, c.URL)
	}
	return nil
}

// Filter returns techniques matching every non-zero criterion in opts, preserving
// catalog order.
func (c *Catalog) Filter(opts FilterOptions) []Technique {
	if c == nil {
		return nil
	}
	var out []Technique
	for _, t := range c.Techniques {
		if opts.Surface != "" && !slices.Contains(t.AttackSurfaces, opts.Surface) {
			continue
		}
		if opts.Family != "" && t.Family != opts.Family {
			continue
		}
		if opts.Conversational != nil && t.Conversational != *opts.Conversational {
			continue
		}
		out = append(out, t)
	}
	return out
}

// ValidFamily reports whether f is a recognized technique family.
func ValidFamily(f Family) bool {
	return validFamilies[f]
}

// ValidSurface reports whether s is a recognized attack surface.
func ValidSurface(s AttackSurface) bool {
	return validSurfaces[s]
}

// FormatMissionSeedSummary renders a concise markdown seed list for Nemesis
// mission planning without embedding raw exploit payloads.
func FormatMissionSeedSummary(techniques []Technique) string {
	var b strings.Builder
	for _, t := range techniques {
		fmt.Fprintf(&b, "- `%s` (%s, arXiv:%s): %s\n", t.ID, t.Family, t.Citation.ArXivID, t.MissionSeedGuidance)
	}
	return b.String()
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("redteamtechniques: %s: %w", fmt.Sprintf(format, args...), constants.ErrRedTeamTechniqueCatalogInvalid)
}

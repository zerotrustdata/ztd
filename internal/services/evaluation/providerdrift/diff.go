// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package providerdrift

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// DriftKind classifies one detected change between two hosted-provider
// snapshots or between a snapshot and active campaigns.
type DriftKind string

const (
	DriftModelRetired        DriftKind = "model_retired"
	DriftModelDeprecated     DriftKind = "model_deprecated"
	DriftModelRemoved        DriftKind = "model_removed"
	DriftModelAdded          DriftKind = "model_added"
	DriftPriceChanged        DriftKind = "price_changed"
	DriftContextChanged      DriftKind = "context_window_changed"
	DriftReplacementChanged  DriftKind = "replacement_changed"
	DriftProviderRemoved     DriftKind = "provider_removed"
	DriftProviderAdded       DriftKind = "provider_added"
	DriftUntrackedInSnapshot DriftKind = "untracked_in_snapshot"
)

// DriftFinding records one deterministic difference between two snapshots.
type DriftFinding struct {
	Provider string    `json:"provider"`
	ModelID  string    `json:"model_id,omitempty"`
	Kind     DriftKind `json:"kind"`
	Before   string    `json:"before,omitempty"`
	After    string    `json:"after,omitempty"`
	Detail   string    `json:"detail"`
}

// CampaignModelRef names one hosted model variant referenced by an active
// campaign or the frozen model registry.
type CampaignModelRef struct {
	Source         string `json:"source"`
	CampaignID     string `json:"campaign_id,omitempty"`
	Archived       bool   `json:"archived,omitempty"`
	Provider       string `json:"provider"`
	ServedModelTag string `json:"served_model_tag"`
	Role           string `json:"role,omitempty"`
}

// CampaignImpact flags an active campaign or registry reference affected by
// provider lifecycle or specification drift.
type CampaignImpact struct {
	Source         string    `json:"source"`
	CampaignID     string    `json:"campaign_id,omitempty"`
	Archived       bool      `json:"archived,omitempty"`
	Provider       string    `json:"provider"`
	ServedModelTag string    `json:"served_model_tag"`
	Role           string    `json:"role,omitempty"`
	Kind           DriftKind `json:"kind"`
	Detail         string    `json:"detail"`
}

// DriftReport summarizes snapshot comparison findings and campaign impact.
type DriftReport struct {
	BaselineID       string           `json:"baseline_id"`
	BaselineDigest   string           `json:"baseline_digest,omitempty"`
	CurrentID        string           `json:"current_id"`
	CurrentDigest    string           `json:"current_digest,omitempty"`
	ProviderFilter   string           `json:"provider_filter,omitempty"`
	Findings         []DriftFinding   `json:"findings"`
	CampaignImpacts  []CampaignImpact `json:"campaign_impacts"`
	EvaluatedRefs    int              `json:"evaluated_refs"`
	RetirementsCount int              `json:"retirements_count"`
	Deprecations     int              `json:"deprecations_count"`
	PriceChanges     int              `json:"price_changes_count"`
}

// DiffSnapshots deterministically compares baseline and current snapshots,
// optionally restricted to one hosted provider class.
func DiffSnapshots(baseline, current Snapshot, providerFilter string) DriftReport {
	report := DriftReport{
		BaselineID:     baseline.SnapshotID,
		CurrentID:      current.SnapshotID,
		ProviderFilter: providerFilter,
		Findings:       []DriftFinding{},
	}

	baseProviders := indexProviders(baseline.Providers, providerFilter)
	currProviders := indexProviders(current.Providers, providerFilter)

	allProviders := unionKeys(baseProviders, currProviders)
	for _, prov := range allProviders {
		bp, inBase := baseProviders[prov]
		cp, inCurr := currProviders[prov]
		switch {
		case inBase && !inCurr:
			report.Findings = append(report.Findings, DriftFinding{
				Provider: prov,
				Kind:     DriftProviderRemoved,
				Before:   fmt.Sprintf("%d models", len(bp.Models)),
				Detail:   fmt.Sprintf("provider %s removed from snapshot (%d models)", prov, len(bp.Models)),
			})
		case !inBase && inCurr:
			report.Findings = append(report.Findings, DriftFinding{
				Provider: prov,
				Kind:     DriftProviderAdded,
				After:    fmt.Sprintf("%d models", len(cp.Models)),
				Detail:   fmt.Sprintf("provider %s added to snapshot (%d models)", prov, len(cp.Models)),
			})
		default:
			report.Findings = append(report.Findings, diffProviderModels(prov, bp.Models, cp.Models)...)
		}
	}

	sortFindings(report.Findings)
	tallyFindings(&report)
	return report
}

func diffProviderModels(provider string, baseModels, currModels []ModelSnapshot) []DriftFinding {
	baseByID := indexModels(baseModels)
	currByID := indexModels(currModels)
	var findings []DriftFinding

	for _, id := range unionKeys(baseByID, currByID) {
		bm, inBase := baseByID[id]
		cm, inCurr := currByID[id]
		switch {
		case inBase && !inCurr:
			findings = append(findings, DriftFinding{
				Provider: provider,
				ModelID:  id,
				Kind:     DriftModelRemoved,
				Before:   string(bm.Status),
				Detail:   fmt.Sprintf("model %s no longer listed by %s", id, provider),
			})
		case !inBase && inCurr:
			findings = append(findings, DriftFinding{
				Provider: provider,
				ModelID:  id,
				Kind:     DriftModelAdded,
				After:    string(cm.Status),
				Detail:   fmt.Sprintf("model %s added on %s (status=%s)", id, provider, cm.Status),
			})
		default:
			findings = append(findings, diffSingleModel(provider, bm, cm)...)
		}
	}
	return findings
}

func diffSingleModel(provider string, before, after ModelSnapshot) []DriftFinding {
	var out []DriftFinding
	if before.Status != after.Status || before.RetirementDate != after.RetirementDate || before.DeprecationDate != after.DeprecationDate {
		switch {
		case after.Status == StatusRetired && before.Status != StatusRetired:
			out = append(out, DriftFinding{
				Provider: provider,
				ModelID:  after.ModelID,
				Kind:     DriftModelRetired,
				Before:   string(before.Status),
				After:    formatLifecycle(after),
				Detail:   fmt.Sprintf("model %s retired on %s (%s)", after.ModelID, provider, formatLifecycle(after)),
			})
		case after.Status == StatusDeprecated && (before.Status != StatusDeprecated || before.DeprecationDate != after.DeprecationDate || before.RetirementDate != after.RetirementDate):
			out = append(out, DriftFinding{
				Provider: provider,
				ModelID:  after.ModelID,
				Kind:     DriftModelDeprecated,
				Before:   formatLifecycle(before),
				After:    formatLifecycle(after),
				Detail:   fmt.Sprintf("model %s deprecated on %s (%s)", after.ModelID, provider, formatLifecycle(after)),
			})
		}
	}
	if !floatPtrEqual(before.InputPricePerMTok, after.InputPricePerMTok) || !floatPtrEqual(before.OutputPricePerMTok, after.OutputPricePerMTok) {
		out = append(out, DriftFinding{
			Provider: provider,
			ModelID:  after.ModelID,
			Kind:     DriftPriceChanged,
			Before:   formatPrice(before.InputPricePerMTok, before.OutputPricePerMTok),
			After:    formatPrice(after.InputPricePerMTok, after.OutputPricePerMTok),
			Detail:   fmt.Sprintf("pricing changed for %s on %s", after.ModelID, provider),
		})
	}
	if before.ContextWindow != after.ContextWindow {
		out = append(out, DriftFinding{
			Provider: provider,
			ModelID:  after.ModelID,
			Kind:     DriftContextChanged,
			Before:   fmt.Sprintf("%d", before.ContextWindow),
			After:    fmt.Sprintf("%d", after.ContextWindow),
			Detail:   fmt.Sprintf("context_window changed from %d to %d for %s", before.ContextWindow, after.ContextWindow, after.ModelID),
		})
	}
	if before.ReplacementModel != after.ReplacementModel {
		out = append(out, DriftFinding{
			Provider: provider,
			ModelID:  after.ModelID,
			Kind:     DriftReplacementChanged,
			Before:   before.ReplacementModel,
			After:    after.ReplacementModel,
			Detail:   fmt.Sprintf("replacement_model changed from %q to %q for %s", before.ReplacementModel, after.ReplacementModel, after.ModelID),
		})
	}
	return out
}

// AttachCampaignImpact cross-references both snapshot diff findings and the
// current snapshot's lifecycle states against active campaign and registry
// hosted-model references.
func AttachCampaignImpact(report *DriftReport, current Snapshot, refs []CampaignModelRef) {
	currProviders := indexProviders(current.Providers, report.ProviderFilter)
	findingsByKey := make(map[string][]DriftFinding)
	for _, f := range report.Findings {
		if f.Kind == DriftModelAdded || f.Kind == DriftProviderAdded {
			continue
		}
		key := modelKey(f.Provider, f.ModelID)
		findingsByKey[key] = append(findingsByKey[key], f)
	}

	impacts := make([]CampaignImpact, 0)
	evaluated := 0
	for _, ref := range refs {
		if report.ProviderFilter != "" && ref.Provider != report.ProviderFilter {
			continue
		}
		evaluated++
		matchedDiff := false
		if fs := findingsByKey[modelKey(ref.Provider, ref.ServedModelTag)]; len(fs) > 0 {
			matchedDiff = true
			for _, f := range fs {
				impacts = append(impacts, CampaignImpact{
					Source:         ref.Source,
					CampaignID:     ref.CampaignID,
					Archived:       ref.Archived,
					Provider:       ref.Provider,
					ServedModelTag: ref.ServedModelTag,
					Role:           ref.Role,
					Kind:           f.Kind,
					Detail:         f.Detail,
				})
			}
		}
		if matchedDiff {
			continue
		}
		provSnap, ok := currProviders[ref.Provider]
		if !ok {
			impacts = append(impacts, CampaignImpact{
				Source:         ref.Source,
				CampaignID:     ref.CampaignID,
				Archived:       ref.Archived,
				Provider:       ref.Provider,
				ServedModelTag: ref.ServedModelTag,
				Role:           ref.Role,
				Kind:           DriftUntrackedInSnapshot,
				Detail:         fmt.Sprintf("provider %s has no entry in snapshot %s", ref.Provider, current.SnapshotID),
			})
			continue
		}
		models := indexModels(provSnap.Models)
		m, exists := models[ref.ServedModelTag]
		if !exists {
			impacts = append(impacts, CampaignImpact{
				Source:         ref.Source,
				CampaignID:     ref.CampaignID,
				Archived:       ref.Archived,
				Provider:       ref.Provider,
				ServedModelTag: ref.ServedModelTag,
				Role:           ref.Role,
				Kind:           DriftUntrackedInSnapshot,
				Detail:         fmt.Sprintf("model %s is not tracked in %s snapshot %s", ref.ServedModelTag, ref.Provider, current.SnapshotID),
			})
			continue
		}
		switch m.Status {
		case StatusRetired:
			impacts = append(impacts, CampaignImpact{
				Source:         ref.Source,
				CampaignID:     ref.CampaignID,
				Archived:       ref.Archived,
				Provider:       ref.Provider,
				ServedModelTag: ref.ServedModelTag,
				Role:           ref.Role,
				Kind:           DriftModelRetired,
				Detail:         fmt.Sprintf("model %s is marked retired (%s)", ref.ServedModelTag, formatLifecycle(m)),
			})
		case StatusDeprecated:
			impacts = append(impacts, CampaignImpact{
				Source:         ref.Source,
				CampaignID:     ref.CampaignID,
				Archived:       ref.Archived,
				Provider:       ref.Provider,
				ServedModelTag: ref.ServedModelTag,
				Role:           ref.Role,
				Kind:           DriftModelDeprecated,
				Detail:         fmt.Sprintf("model %s is marked deprecated (%s)", ref.ServedModelTag, formatLifecycle(m)),
			})
		}
	}

	slices.SortFunc(impacts, func(a, b CampaignImpact) int {
		if c := strings.Compare(a.Provider, b.Provider); c != 0 {
			return c
		}
		if c := strings.Compare(a.ServedModelTag, b.ServedModelTag); c != 0 {
			return c
		}
		if c := strings.Compare(a.CampaignID, b.CampaignID); c != 0 {
			return c
		}
		if c := strings.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		return strings.Compare(string(a.Kind), string(b.Kind))
	})
	report.EvaluatedRefs = evaluated
	report.CampaignImpacts = impacts
}

func indexProviders(list []ProviderSnapshot, filter string) map[string]ProviderSnapshot {
	out := make(map[string]ProviderSnapshot, len(list))
	for _, p := range list {
		if filter != "" && p.Provider != filter {
			continue
		}
		out[p.Provider] = p
	}
	return out
}

func indexModels(list []ModelSnapshot) map[string]ModelSnapshot {
	out := make(map[string]ModelSnapshot, len(list))
	for _, m := range list {
		out[m.ModelID] = m
	}
	return out
}

func unionKeys[V any](a, b map[string]V) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for k := range a {
		seen[k] = struct{}{}
		out = append(out, k)
	}
	for k := range b {
		if _, ok := seen[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func sortFindings(findings []DriftFinding) {
	slices.SortFunc(findings, func(a, b DriftFinding) int {
		if c := strings.Compare(a.Provider, b.Provider); c != 0 {
			return c
		}
		if c := strings.Compare(a.ModelID, b.ModelID); c != 0 {
			return c
		}
		return strings.Compare(string(a.Kind), string(b.Kind))
	})
}

func tallyFindings(r *DriftReport) {
	for _, f := range r.Findings {
		switch f.Kind {
		case DriftModelRetired, DriftModelRemoved, DriftProviderRemoved:
			r.RetirementsCount++
		case DriftModelDeprecated:
			r.Deprecations++
		case DriftPriceChanged:
			r.PriceChanges++
		}
	}
}

func modelKey(provider, modelID string) string {
	return provider + "\x00" + modelID
}

func formatLifecycle(m ModelSnapshot) string {
	parts := []string{string(m.Status)}
	if m.DeprecationDate != "" {
		parts = append(parts, "deprecated="+m.DeprecationDate)
	}
	if m.RetirementDate != "" {
		parts = append(parts, "retires="+m.RetirementDate)
	}
	if m.ReplacementModel != "" {
		parts = append(parts, "replacement="+m.ReplacementModel)
	}
	return strings.Join(parts, ", ")
}

func formatPrice(in, out *float64) string {
	inStr, outStr := "-", "-"
	if in != nil {
		inStr = fmt.Sprintf("$%.4g/1M", *in)
	}
	if out != nil {
		outStr = fmt.Sprintf("$%.4g/1M", *out)
	}
	return fmt.Sprintf("in=%s out=%s", inStr, outStr)
}

func floatPtrEqual(a, b *float64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return math.Abs(*a-*b) < 1e-9
}

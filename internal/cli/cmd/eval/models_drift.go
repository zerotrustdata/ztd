// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"context"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/providerdrift"
)

func modelsDriftCmd(deps nativeEvalDeps) *cobra.Command {
	var (
		baselinePath    string
		currentPath     string
		providerFilter  string
		includeArchived bool
		noCampaigns     bool
	)
	cmd := &cobra.Command{
		Use:   "drift",
		Short: "Check hosted-provider snapshot drift and flag impacted campaigns",
		Long: `Compare frozen hosted-provider snapshots (provider-snapshot.v1) and flag
model retirements, deprecations, pricing changes, or context-window changes
that affect frozen model variants in active campaigns or the local registry.

Intended for on-demand use at model intake and release time; never polls
providers in the background.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			providerFilter = strings.TrimSpace(strings.ToLower(providerFilter))
			if providerFilter != "" && !constants.IsHostedInferenceProvider(providerFilter) {
				return fmt.Errorf("evaluation: models drift: provider %q: %w", providerFilter, constants.ErrInferenceHostedProviderInvalid)
			}

			baseline, baseDigest, err := loadDriftSnapshot(baselinePath)
			if err != nil {
				return fmt.Errorf("evaluation: models drift: baseline: %w", err)
			}
			current, currDigest := baseline, baseDigest
			if strings.TrimSpace(currentPath) != "" {
				current, currDigest, err = loadDriftSnapshot(currentPath)
				if err != nil {
					return fmt.Errorf("evaluation: models drift: current: %w", err)
				}
			}

			report := providerdrift.DiffSnapshots(baseline, current, providerFilter)
			report.BaselineDigest = baseDigest
			report.CurrentDigest = currDigest

			if !noCampaigns {
				refs, err := collectHostedCampaignRefs(cmd, deps, includeArchived)
				if err != nil {
					return fmt.Errorf("evaluation: models drift: %w", err)
				}
				providerdrift.AttachCampaignImpact(&report, current, refs)
			}

			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), report)
			}
			return writeDriftReportTable(cmd, report)
		},
	}
	cmd.Flags().StringVar(&baselinePath, "baseline", "", "Path to a frozen provider-snapshot.v1 JSON baseline (defaults to embedded release baseline)")
	cmd.Flags().StringVar(&currentPath, "current", "", "Path to a newer frozen provider-snapshot.v1 JSON snapshot to diff against baseline")
	cmd.Flags().StringVar(&providerFilter, "provider", "", "Filter to one hosted provider class (gemini, anthropic, openai, baseten, nebius, openrouter, mistral, meta)")
	cmd.Flags().BoolVar(&includeArchived, "include-archived", false, "Also inspect archived campaigns for affected frozen model variants")
	cmd.Flags().BoolVar(&noCampaigns, "no-campaigns", false, "Diff snapshots only without reading local campaigns or the model registry")
	return cmd
}

func loadDriftSnapshot(path string) (providerdrift.Snapshot, string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return providerdrift.BuiltinBaseline()
	}
	raw, err := os.ReadFile(trimmed)
	if err != nil {
		return providerdrift.Snapshot{}, "", fmt.Errorf("read %s: %w", trimmed, err)
	}
	return providerdrift.ParseSnapshot(raw)
}

func collectHostedCampaignRefs(cmd *cobra.Command, deps nativeEvalDeps, includeArchived bool) ([]providerdrift.CampaignModelRef, error) {
	cfg, fileSvc, err := nativeEvalEnvironment(cmd, deps)
	if err != nil {
		return nil, err
	}
	ctx := cmd.Context()
	refs := make([]providerdrift.CampaignModelRef, 0)

	inventories := newModelInventories(fileSvc, cfg.ProjectRoot)
	if regVariants, err := inventories.variants(ctx, modelScopeRegistry); err == nil {
		for _, v := range regVariants {
			if v == nil || !constants.IsHostedInferenceProvider(v.GetProviderClass()) {
				continue
			}
			refs = append(refs, providerdrift.CampaignModelRef{
				Source:         "registry",
				Provider:       v.GetProviderClass(),
				ServedModelTag: v.GetServedModelTag(),
				Role:           "registry",
			})
		}
	}

	type storeSource struct {
		store    *evaluation.Store
		archived bool
	}
	sources := []storeSource{{store: evaluation.NewStore(fileSvc)}}
	if includeArchived {
		sources = append(sources, storeSource{store: evaluation.NewArchivedStore(fileSvc), archived: true})
	}
	for _, src := range sources {
		if err := appendStoreHostedRefs(ctx, src.store, src.archived, &refs); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

func appendStoreHostedRefs(ctx context.Context, store *evaluation.Store, archived bool, refs *[]providerdrift.CampaignModelRef) error {
	entries, err := store.ListCampaigns(ctx)
	if err != nil {
		return fmt.Errorf("list campaigns: %w", err)
	}
	for _, entry := range entries {
		spec, err := store.LoadCampaignSpec(ctx, entry.CampaignID)
		if err != nil || spec == nil {
			continue
		}
		for _, v := range spec.GetModelRegistry() {
			if v == nil || !constants.IsHostedInferenceProvider(v.GetProviderClass()) {
				continue
			}
			*refs = append(*refs, providerdrift.CampaignModelRef{
				Source:         "campaign",
				CampaignID:     entry.CampaignID,
				Archived:       archived,
				Provider:       v.GetProviderClass(),
				ServedModelTag: v.GetServedModelTag(),
				Role:           "subject",
			})
		}
		if jv := spec.GetJudgeVariant(); jv != nil && constants.IsHostedInferenceProvider(jv.GetProviderClass()) {
			*refs = append(*refs, providerdrift.CampaignModelRef{
				Source:         "campaign",
				CampaignID:     entry.CampaignID,
				Archived:       archived,
				Provider:       jv.GetProviderClass(),
				ServedModelTag: jv.GetServedModelTag(),
				Role:           "judge",
			})
		}
	}
	return nil
}

func writeDriftReportTable(cmd *cobra.Command, report providerdrift.DriftReport) error {
	cmd.Printf("Hosted provider drift report\n")
	cmd.Printf("Baseline: %s (%s)\n", report.BaselineID, shortDigest(report.BaselineDigest))
	cmd.Printf("Current:  %s (%s)\n", report.CurrentID, shortDigest(report.CurrentDigest))
	if report.ProviderFilter != "" {
		cmd.Printf("Provider: %s\n", report.ProviderFilter)
	}
	cmd.Printf("Findings: %d (retirements/removals=%d, deprecations=%d, price_changes=%d)\n",
		len(report.Findings), report.RetirementsCount, report.Deprecations, report.PriceChanges)
	cmd.Printf("Evaluated refs: %d | Campaign/registry impacts: %d\n", report.EvaluatedRefs, len(report.CampaignImpacts))

	if len(report.Findings) > 0 {
		cmd.Println("\nSnapshot changes:")
		w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(w, "PROVIDER\tMODEL\tKIND\tDETAIL")
		for _, f := range report.Findings {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", f.Provider, f.ModelID, f.Kind, f.Detail)
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	if len(report.CampaignImpacts) > 0 {
		cmd.Println("\nImpacted campaigns / registry refs:")
		w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(w, "SOURCE\tCAMPAIGN\tPROVIDER\tMODEL\tROLE\tKIND\tDETAIL")
		for _, imp := range report.CampaignImpacts {
			camp := imp.CampaignID
			if camp == "" {
				camp = "-"
			}
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				imp.Source, camp, imp.Provider, imp.ServedModelTag, imp.Role, imp.Kind, imp.Detail)
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	return nil
}

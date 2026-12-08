// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

type formationSummaryJSON struct {
	ID                  string `json:"id"`
	DisplayName         string `json:"display_name"`
	Description         string `json:"description"`
	EstimatedVRAMMiB    uint64 `json:"estimated_vram_mib"`
	MaxVRAMMiB          uint64 `json:"max_vram_mib"`
	DelegatedPrimary    bool   `json:"delegated_primary"`
	SovereignModelCount int    `json:"sovereign_model_count"`
}

type formationListJSON struct {
	Formations []formationSummaryJSON `json:"formations"`
}

type formationShowRoleJSON struct {
	Role             string `json:"role"`
	VariantID        string `json:"variant_id"`
	DisplayName      string `json:"display_name"`
	Provider         string `json:"provider"`
	Family           string `json:"family"`
	ServedModelTag   string `json:"served_model_tag"`
	Trust            string `json:"trust"`
	EstimatedVRAMMiB uint64 `json:"estimated_vram_mib"`
}

type formationShowJSON struct {
	ID               string                  `json:"id"`
	DisplayName      string                  `json:"display_name"`
	Description      string                  `json:"description"`
	EstimatedVRAMMiB uint64                  `json:"estimated_vram_mib"`
	MaxVRAMMiB       uint64                  `json:"max_vram_mib"`
	Roles            []formationShowRoleJSON `json:"roles"`
}

func extractModelName(tag string) string {
	parts := strings.Split(tag, ":")
	if len(parts) > 0 {
		base := parts[0]
		base = strings.TrimPrefix(base, "hf.co/")
		base = strings.TrimPrefix(base, "milkey/")
		base = strings.TrimPrefix(base, "kitsonk/")
		base = strings.TrimPrefix(base, "Impulse2000/")
		base = strings.TrimPrefix(base, "Randomblock1/")
		if idx := strings.LastIndex(base, "/"); idx != -1 {
			base = base[idx+1:]
		}
		return base
	}
	return tag
}

func formationsListEvalCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the checked-in execution-topology formation catalog",
		RunE: func(cmd *cobra.Command, args []string) error {
			projectRoot, err := resolveProjectRoot(cmd)
			if err != nil {
				return err
			}
			topologies, err := newFormationCatalog(projectRoot).topologies()
			if err != nil {
				return fmt.Errorf("evaluation: formations list: %w", err)
			}
			summaries := make([]formationSummaryJSON, 0)
			for _, formation := range topologies.Formations() {
				sovereignCount := 0
				if formation.Primary.Trust == evaluation.FormationTrustSovereign {
					sovereignCount++
				}
				if formation.Assistant.Trust == evaluation.FormationTrustSovereign {
					sovereignCount++
				}
				if formation.Lite.Trust == evaluation.FormationTrustSovereign {
					sovereignCount++
				}
				summaries = append(summaries, formationSummaryJSON{
					ID:                  formation.ID,
					DisplayName:         formation.DisplayName,
					Description:         formation.Description,
					EstimatedVRAMMiB:    formation.EstimatedVRAMMiB(),
					MaxVRAMMiB:          formation.MaxVRAMMiB,
					DelegatedPrimary:    formation.Primary.Trust == evaluation.FormationTrustDelegated,
					SovereignModelCount: sovereignCount,
				})
			}
			if output.JSONEnabled(cmd) {
				payload, err := json.MarshalIndent(formationListJSON{Formations: summaries}, "", "  ")
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(cmd.OutOrStdout(), string(payload))
				return err
			}
			type tableRow struct {
				id          string
				displayName string
				primary     string
				assistant   string
				lite        string
				vram        string
			}
			var rows []tableRow
			for i, formation := range topologies.Formations() {
				summary := summaries[i]
				primary, _ := formation.Model(evaluation.FormationRolePrimary)
				assistant, _ := formation.Model(evaluation.FormationRoleAssistant)
				lite, _ := formation.Model(evaluation.FormationRoleLite)
				primaryStr := fmt.Sprintf("%s (%s)", primary.ServedModelTag, primary.Provider)
				assistantStr := fmt.Sprintf("%s (%s)", assistant.ServedModelTag, assistant.Provider)
				liteStr := fmt.Sprintf("%s (%s)", lite.ServedModelTag, lite.Provider)
				vramStr := fmt.Sprintf("%d/%d", summary.EstimatedVRAMMiB, summary.MaxVRAMMiB)
				displayName := summary.DisplayName
				if strings.HasPrefix(summary.ID, "heterogeneous-") {
					displayName = fmt.Sprintf("%s / %s / %s",
						extractModelName(primary.ServedModelTag),
						extractModelName(assistant.ServedModelTag),
						extractModelName(lite.ServedModelTag))
				}
				rows = append(rows, tableRow{
					id:          summary.ID,
					displayName: displayName,
					primary:     primaryStr,
					assistant:   assistantStr,
					lite:        liteStr,
					vram:        vramStr,
				})
			}
			widths := [6]int{
				len("Formation ID"),
				len("Display Name"),
				len("Primary"),
				len("Assistant"),
				len("Lite"),
				len("VRAM"),
			}
			for _, row := range rows {
				if len(row.id) > widths[0] {
					widths[0] = len(row.id)
				}
				if len(row.displayName) > widths[1] {
					widths[1] = len(row.displayName)
				}
				if len(row.primary) > widths[2] {
					widths[2] = len(row.primary)
				}
				if len(row.assistant) > widths[3] {
					widths[3] = len(row.assistant)
				}
				if len(row.lite) > widths[4] {
					widths[4] = len(row.lite)
				}
				if len(row.vram) > widths[5] {
					widths[5] = len(row.vram)
				}
			}
			headerFmt := fmt.Sprintf("%%-%ds  %%-%ds  %%-%ds  %%-%ds  %%-%ds  %%-%ds\n",
				widths[0], widths[1], widths[2], widths[3], widths[4], widths[5])
			separatorFmt := fmt.Sprintf("%%-%ds  %%-%ds  %%-%ds  %%-%ds  %%-%ds  %%-%ds\n",
				widths[0], widths[1], widths[2], widths[3], widths[4], widths[5])
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), headerFmt,
				"Formation ID", "Display Name", "Primary", "Assistant", "Lite", "VRAM")
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), separatorFmt,
				strings.Repeat("-", widths[0]), strings.Repeat("-", widths[1]),
				strings.Repeat("-", widths[2]), strings.Repeat("-", widths[3]),
				strings.Repeat("-", widths[4]), strings.Repeat("-", widths[5]))
			for _, row := range rows {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), headerFmt,
					row.id, row.displayName, row.primary, row.assistant, row.lite, row.vram)
			}
			return nil
		},
	}
	return jsonLeaf(cmd)
}

func formationsShowEvalCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show <formation-id>",
		Short: "Show one catalog formation and its role bindings",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			projectRoot, err := resolveProjectRoot(cmd)
			if err != nil {
				return err
			}
			topologies, err := newFormationCatalog(projectRoot).topologies()
			if err != nil {
				return fmt.Errorf("evaluation: formations show: %w", err)
			}
			formation, err := topologies.Formation(args[0])
			if err != nil {
				return fmt.Errorf("evaluation: formations show: %w", err)
			}
			roles := make([]formationShowRoleJSON, 0, 3)
			for _, role := range []evaluation.FormationRole{
				evaluation.FormationRolePrimary,
				evaluation.FormationRoleAssistant,
				evaluation.FormationRoleLite,
			} {
				model, err := formation.Model(role)
				if err != nil {
					return fmt.Errorf("evaluation: formations show: %w", err)
				}
				roles = append(roles, formationShowRoleJSON{
					Role:             string(role),
					VariantID:        model.VariantID,
					DisplayName:      model.DisplayName,
					Provider:         model.Provider,
					Family:           model.Family,
					ServedModelTag:   model.ServedModelTag,
					Trust:            string(model.Trust),
					EstimatedVRAMMiB: model.EstimatedModelVRAMMiB + model.EstimatedKVCacheMiB,
				})
			}
			payload := formationShowJSON{
				ID:               formation.ID,
				DisplayName:      formation.DisplayName,
				Description:      formation.Description,
				EstimatedVRAMMiB: formation.EstimatedVRAMMiB(),
				MaxVRAMMiB:       formation.MaxVRAMMiB,
				Roles:            roles,
			}
			if output.JSONEnabled(cmd) {
				body, err := json.MarshalIndent(payload, "", "  ")
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(cmd.OutOrStdout(), string(body))
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s — %s\n%s\nEstimated VRAM: %d MiB (budget %d MiB)\n",
				payload.DisplayName, payload.ID, payload.Description, payload.EstimatedVRAMMiB, payload.MaxVRAMMiB)
			if err != nil {
				return err
			}
			for _, role := range roles {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "  %s: %s (%s) trust=%s est=%d MiB\n",
					role.Role, role.ServedModelTag, role.VariantID, role.Trust, role.EstimatedVRAMMiB)
				if err != nil {
					return err
				}
			}
			return nil
		},
	}
	return jsonLeaf(cmd)
}

// formationRoleFlagSet binds the CLI flags for one formation role (primary,
// assistant, or lite) to an evaluation.FormationModel.
type formationRoleFlagSet struct {
	prefix        string
	displayName   string
	provider      string
	family        string
	providerClass string
	servedTag     string
	trust         string
	quant         string
	parameters    string
	modelVRAM     uint64
	kvCacheVRAM   uint64
	modelDigest   string
}

func bindFormationRoleFlags(cmd *cobra.Command, prefix, label string) *formationRoleFlagSet {
	f := &formationRoleFlagSet{prefix: prefix}
	cmd.Flags().StringVar(&f.displayName, prefix+"-display-name", "", label+" display name (defaults to the served tag)")
	cmd.Flags().StringVar(&f.provider, prefix+"-provider", "", label+" provider, for example Alibaba (defaults to the model family)")
	cmd.Flags().StringVar(&f.family, prefix+"-family", "", label+" model family, for example \"Qwen 3.5\"")
	cmd.Flags().StringVar(&f.providerClass, prefix+"-provider-class", constants.InferenceProviderOllama, label+" inference provider class: ollama or llamacpp (local), or gemini, anthropic or openai (hosted); a registry tag supplies its own")
	cmd.Flags().StringVar(&f.servedTag, prefix+"-tag", "", label+" served model tag, for example qwen3.5:9b (required)")
	cmd.Flags().StringVar(&f.trust, prefix+"-trust", "sovereign", label+" trust class: sovereign or delegated (defaults to the provider class's: sovereign for local, delegated for hosted)")
	cmd.Flags().StringVar(&f.quant, prefix+"-quant", "", label+" quantization format, required for sovereign roles (e.g. Q4_K_M)")
	cmd.Flags().StringVar(&f.parameters, prefix+"-parameters", "", label+" parameter count, for example 9b")
	cmd.Flags().Uint64Var(&f.modelVRAM, prefix+"-model-vram", 0, label+" model VRAM MiB (sovereign only; estimated from parameters and quantization when omitted)")
	cmd.Flags().Uint64Var(&f.kvCacheVRAM, prefix+"-kv-cache-vram", 0, label+" KV-cache VRAM MiB (sovereign only; estimated from parameters when omitted)")
	cmd.Flags().StringVar(&f.modelDigest, prefix+"-digest", "", label+" model digest (resolved against the frozen registry at run time when omitted)")
	return f
}

// resolve builds the role binding for the served tag. The model registry (or
// catalog) entry for the tag supplies family, quantization, parameter count,
// and digest; any flag the operator set overrides the resolved value, and
// unset VRAM is estimated from the final parameter count and quantization.
// The returned bool reports whether the tag was found in a model inventory.
func (f *formationRoleFlagSet) resolve(flags *pflag.FlagSet, variants []*evalv1.ModelVariant) (evaluation.FormationModel, bool, error) {
	tag := strings.TrimSpace(f.servedTag)
	if tag == "" {
		return evaluation.FormationModel{}, false, fmt.Errorf("--%s-tag is required: %w", f.prefix, constants.ErrMissingRequiredField)
	}
	model := evaluation.FormationModel{
		VariantID:      inference.NormalizeProviderModelVariantID(tag),
		DisplayName:    tag,
		ProviderClass:  f.providerClass,
		ServedModelTag: tag,
		Trust:          evaluation.FormationTrustSovereign,
	}
	matched, err := selectVariantsByID(variants, []string{tag})
	resolved := err == nil && len(matched) == 1
	if resolved {
		model = evaluation.FormationModelFromVariant(matched[0])
	}
	changed := func(name string) bool { return flags.Changed(f.prefix + "-" + name) }
	if changed("provider-class") {
		model.ProviderClass = f.providerClass
	}
	model.Trust = evaluation.FormationTrustForProviderClass(model.ProviderClass)
	if changed("trust") {
		model.Trust = evaluation.FormationTrust(strings.ToLower(strings.TrimSpace(f.trust)))
	}
	for _, override := range []struct {
		value  string
		target *string
	}{
		{f.displayName, &model.DisplayName},
		{f.family, &model.Family},
		{f.provider, &model.Provider},
		{f.quant, &model.Quantization},
		{f.modelDigest, &model.ModelDigest},
	} {
		if value := strings.TrimSpace(override.value); value != "" {
			*override.target = value
		}
	}
	if model.Provider == "" {
		model.Provider = model.Family
	}
	if strings.TrimSpace(f.parameters) != "" {
		count, err := evaluation.ParseParameterCount(f.parameters)
		if err != nil {
			return evaluation.FormationModel{}, resolved, err
		}
		model.ParameterCount = count
	}
	switch model.Trust {
	case evaluation.FormationTrustSovereign:
		model.EstimatedModelVRAMMiB = evaluation.EstimateFormationModelVRAMMiB(model.ParameterCount, model.Quantization)
		model.EstimatedKVCacheMiB = evaluation.EstimateFormationKVCacheMiB(model.ParameterCount)
	default:
		if !changed("quant") {
			model.Quantization = ""
		}
		model.EstimatedModelVRAMMiB, model.EstimatedKVCacheMiB = 0, 0
	}
	if changed("model-vram") {
		model.EstimatedModelVRAMMiB = f.modelVRAM
	}
	if changed("kv-cache-vram") {
		model.EstimatedKVCacheMiB = f.kvCacheVRAM
	}
	return model, resolved, nil
}

// formationModelSources returns registry variants ahead of catalog variants,
// so a served tag resolves to its frozen registry entry when one exists.
func formationModelSources(ctx context.Context, inventories modelInventories) ([]*evalv1.ModelVariant, error) {
	var variants []*evalv1.ModelVariant
	for _, scope := range []modelScope{modelScopeRegistry, modelScopeCatalog} {
		scoped, err := inventories.variants(ctx, scope)
		if err != nil {
			return nil, fmt.Errorf("read model %s: %w", scope, err)
		}
		variants = append(variants, scoped...)
	}
	return variants, nil
}

func formationsCreateEvalCmd(deps nativeEvalDeps) *cobra.Command {
	var displayName, description, maxVRAMRaw string
	var relaxedValidation bool
	var primaryFlags, assistantFlags, liteFlags *formationRoleFlagSet
	cmd := &cobra.Command{
		Use:   "create <formation-id>",
		Short: "Create or update one formation in the checked-in catalog overlay",
		Long: `Create a new formation in the catalog, or replace an existing entry with the same
ID, writing the change to the project's eval/formation-catalog-overlay.json.

Only the three served tags are required. Each role resolves from the model
registry (or the model catalog): family, quantization, parameter count, and
digest, plus a VRAM estimate from parameter count and quantization. Provider
defaults to the family and display names to the served tag. Any role flag
overrides the resolved value; a tag in neither inventory needs its family,
quantization, and parameter count passed explicitly.

Any role can be local or hosted. A role's trust follows its provider class:
sovereign for a local model (ollama, llamacpp), which counts against the VRAM
budget, and delegated for a hosted model (gemini, anthropic, openai, baseten, nebius, openrouter, mistral, meta), which
does not. A hosted tag resolves from the registry entry that
'ztd eval models add <tag> --provider <class>' wrote.

Examples:
  ztd eval formations create my-formation --max-vram 12gb \
    --primary-tag qwen3.5:9b --assistant-tag ministral-3:3b --lite-tag gemma3:1b
  ztd eval formations create my-mixed-formation --max-vram 12gb \
    --primary-tag gemini-3.6-flash --assistant-tag ministral-3:3b --lite-tag gemma3:1b`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimSpace(args[0])
			if id == "" {
				return fmt.Errorf("evaluation: formations create: %w", constants.ErrMissingRequiredField)
			}
			maxVRAM := evaluation.FormationMaxVRAMMiB
			if strings.TrimSpace(maxVRAMRaw) != "" {
				parsed, err := evaluation.ParseVRAMBudgetMiB(maxVRAMRaw)
				if err != nil {
					return fmt.Errorf("evaluation: formations create: --max-vram: %w", err)
				}
				maxVRAM = parsed
			}
			cfg, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			variants, err := formationModelSources(cmd.Context(), newModelInventories(fileSvc, cfg.ProjectRoot))
			if err != nil {
				return fmt.Errorf("evaluation: formations create: %w", err)
			}
			roles := make(map[evaluation.FormationRole]evaluation.FormationModel, 3)
			var unresolved []string
			for _, role := range []struct {
				role  evaluation.FormationRole
				flags *formationRoleFlagSet
			}{
				{evaluation.FormationRolePrimary, primaryFlags},
				{evaluation.FormationRoleAssistant, assistantFlags},
				{evaluation.FormationRoleLite, liteFlags},
			} {
				model, resolved, err := role.flags.resolve(cmd.Flags(), variants)
				if err != nil {
					return fmt.Errorf("evaluation: formations create: %s role: %w", role.role, err)
				}
				if !resolved {
					unresolved = append(unresolved, model.ServedModelTag)
				}
				roles[role.role] = model
			}
			primary, assistant, lite := roles[evaluation.FormationRolePrimary], roles[evaluation.FormationRoleAssistant], roles[evaluation.FormationRoleLite]
			if strings.TrimSpace(displayName) == "" {
				displayName = id
			}
			if strings.TrimSpace(description) == "" {
				description = fmt.Sprintf("%s primary, %s assistant, %s lite", primary.ServedModelTag, assistant.ServedModelTag, lite.ServedModelTag)
			}
			formation := evaluation.Formation{
				ID:                id,
				DisplayName:       displayName,
				Description:       description,
				MaxVRAMMiB:        maxVRAM,
				RelaxedValidation: relaxedValidation,
				Primary:           primary,
				Assistant:         assistant,
				Lite:              lite,
			}
			if err := formation.Validate(); err != nil {
				if len(unresolved) > 0 {
					return fmt.Errorf("evaluation: formations create: %w (not in the model registry or catalog: %s)", err, strings.Join(unresolved, ", "))
				}
				return fmt.Errorf("evaluation: formations create: %w", err)
			}

			projectRoot, err := resolveProjectRoot(cmd)
			if err != nil {
				return err
			}
			catalog := newFormationCatalog(projectRoot)
			topologies, err := catalog.topologies()
			if err != nil {
				return fmt.Errorf("evaluation: formations create: %w", err)
			}
			_, existErr := topologies.Formation(id)
			existed := existErr == nil

			updated, err := evaluation.AddOrUpdateFormation(topologies, formation)
			if err != nil {
				return fmt.Errorf("evaluation: formations create: %w", err)
			}
			overlay, err := catalog.overlay()
			if err != nil {
				return fmt.Errorf("evaluation: formations create: %w", err)
			}
			upsertOverlayFormation(overlay, formation)
			if err := catalog.save(overlay); err != nil {
				return fmt.Errorf("evaluation: formations create: %w", err)
			}

			verb := "Created"
			if existed {
				verb = "Updated"
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), struct {
					ID               string `json:"id"`
					Action           string `json:"action"`
					FormationCount   int    `json:"formation_count"`
					EstimatedVRAMMiB uint64 `json:"estimated_vram_mib"`
					MaxVRAMMiB       uint64 `json:"max_vram_mib"`
				}{id, strings.ToLower(verb), len(updated.Formations()), formation.EstimatedVRAMMiB(), formation.MaxVRAMMiB})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s formation %s: %s / %s / %s, estimated %d of %d MiB (catalog now has %d formations)\n",
				verb, id, primary.ServedModelTag, assistant.ServedModelTag, lite.ServedModelTag,
				formation.EstimatedVRAMMiB(), formation.MaxVRAMMiB, len(updated.Formations()))
			return err
		},
	}
	cmd.Flags().StringVar(&displayName, "display-name", "", "Formation display name (defaults to the formation ID)")
	cmd.Flags().StringVar(&description, "description", "", "Formation description (defaults to the three served tags)")
	cmd.Flags().StringVar(&maxVRAMRaw, "max-vram", "", "VRAM budget, for example 8gb, 12GiB, or 8192mib; a bare number is GiB (defaults to 12gb)")
	cmd.Flags().BoolVar(&relaxedValidation, "relaxed-validation", false, "Skip the provider/family overlap and VRAM budget gates")
	primaryFlags = bindFormationRoleFlags(cmd, "primary", "Primary")
	assistantFlags = bindFormationRoleFlags(cmd, "assistant", "Assistant")
	liteFlags = bindFormationRoleFlags(cmd, "lite", "Lite")
	return jsonLeaf(cmd)
}

func formationsRemoveEvalCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "remove <formation-id>",
		Aliases: []string{"rm"},
		Short:   "Remove one formation from the catalog",
		Long: `Remove a formation the project overlay added, or record a checked-in default
formation ID as removed. The catalog can never be left empty.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimSpace(args[0])
			if id == "" {
				return fmt.Errorf("evaluation: formations remove: %w", constants.ErrMissingRequiredField)
			}
			defaults, err := evaluation.NewExecutionTopologies()
			if err != nil {
				return fmt.Errorf("evaluation: formations remove: %w", err)
			}

			projectRoot, err := resolveProjectRoot(cmd)
			if err != nil {
				return err
			}
			catalog := newFormationCatalog(projectRoot)
			topologies, err := catalog.topologies()
			if err != nil {
				return fmt.Errorf("evaluation: formations remove: %w", err)
			}
			updated, _, err := evaluation.RemoveFormation(topologies, id)
			if err != nil {
				return fmt.Errorf("evaluation: formations remove: %w", err)
			}
			overlay, err := catalog.overlay()
			if err != nil {
				return fmt.Errorf("evaluation: formations remove: %w", err)
			}
			removeOverlayFormation(defaults, overlay, id)
			if err := catalog.save(overlay); err != nil {
				return fmt.Errorf("evaluation: formations remove: %w", err)
			}

			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), struct {
					ID             string `json:"id"`
					FormationCount int    `json:"formation_count"`
				}{id, len(updated.Formations())})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Removed formation %s (catalog now has %d formations)\n", id, len(updated.Formations()))
			return err
		},
	}
	return jsonLeaf(cmd)
}

// upsertOverlayFormation replaces the overlay entry matching formation.ID, or
// appends one, and un-removes that ID if a prior removal recorded it.
func upsertOverlayFormation(overlay *evaluation.FormationCatalogOverlay, formation evaluation.Formation) {
	replaced := false
	for i, existing := range overlay.Formations {
		if existing.ID == formation.ID {
			overlay.Formations[i] = formation
			replaced = true
			break
		}
	}
	if !replaced {
		overlay.Formations = append(overlay.Formations, formation)
	}
	remaining := make([]string, 0, len(overlay.RemovedFormationIDs))
	for _, removedID := range overlay.RemovedFormationIDs {
		if removedID != formation.ID {
			remaining = append(remaining, removedID)
		}
	}
	overlay.RemovedFormationIDs = remaining
}

// removeOverlayFormation drops id from the overlay's own formations and, when
// id also names a checked-in default, records it as removed so the default
// does not resurface once the overlay entry is gone.
func removeOverlayFormation(defaults *evaluation.ExecutionTopologies, overlay *evaluation.FormationCatalogOverlay, id string) {
	formations := make([]evaluation.Formation, 0, len(overlay.Formations))
	for _, existing := range overlay.Formations {
		if existing.ID != id {
			formations = append(formations, existing)
		}
	}
	overlay.Formations = formations
	if _, err := defaults.Formation(id); err == nil {
		for _, removedID := range overlay.RemovedFormationIDs {
			if removedID == id {
				return
			}
		}
		overlay.RemovedFormationIDs = append(overlay.RemovedFormationIDs, id)
	}
}

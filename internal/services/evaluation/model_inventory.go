// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const StandardScenarioCount = DefaultSuiteScenarioCount

// ModelInventoryFreeze is the immutable model registry derived from
// a complete provider inventory query and optional capability probes.
type ModelInventoryFreeze struct {
	CampaignID           string
	RegistryDigest       string
	Variants             []*evalv1.ModelVariant
	InferenceVariants    []*operatorv1.InferenceModelVariant
	HomogeneousCellCount uint64
}

// ModelInventoryOptions controls optional inventory freeze behavior.
type ModelInventoryOptions struct {
	RunCapabilityProbes   bool
	CapabilityProbeRunner GovernedCapabilityProbeRunner
	// HostedVariants are the hosted models the registry already holds. A
	// freeze keeps each one, re-resolved against the live inventory so it
	// binds the provider's current model version (or preserved verbatim when
	// LocalOnly is true).
	HostedVariants []*evalv1.ModelVariant
	// LocalOnly freezes only the local provider inventory, keeping
	// HostedVariants in the registry as-is without querying their hosted
	// providers. When LocalProviderClass is set, the inventory request is
	// scoped to that local provider class alone.
	LocalOnly          bool
	LocalProviderClass string
}

// GovernedCapabilityProbeRunner executes bounded non-scored capability probes
// through the exact Inference Operator session.
type GovernedCapabilityProbeRunner interface {
	RunCapabilityProbes(context.Context, *evalv1.ModelVariant) ([]*evalv1.ModelCapabilityObservation, error)
}

// FreezeModelInventoryFromProvider discovers the complete local provider
// inventory through the governed Inference Operator session, optionally runs
// bounded capability probes, and freezes the eval model registry digest for
// campaignID. A hosted provider's inventory is the vendor's whole catalog, so
// hosted models are never frozen in bulk: each joins the registry by name
// (HostedModelVariant), and a freeze keeps opts.HostedVariants, failing when
// the provider no longer lists one.
func FreezeModelInventoryFromProvider(
	ctx context.Context,
	dispatcher OllamaModelCommandDispatcher,
	maintenance OllamaModelMaintenanceContext,
	campaignID string,
	opts ModelInventoryOptions,
) (*ModelInventoryFreeze, error) {
	if campaignID == "" {
		return nil, fmt.Errorf("evaluation: freeze model inventory: %w", constants.ErrMissingRequiredField)
	}
	var providerClasses []string
	if opts.LocalOnly && opts.LocalProviderClass != "" {
		providerClasses = []string{opts.LocalProviderClass}
	}
	listed, err := ListOllamaProviderInventory(ctx, dispatcher, maintenance, providerClasses)
	if err != nil {
		return nil, fmt.Errorf("evaluation: freeze model inventory: %w", err)
	}
	entries := make([]inference.ProviderModelInventoryEntry, 0, len(listed))
	for _, entry := range listed {
		if !constants.IsHostedInferenceProvider(entry.ProviderClass) {
			entries = append(entries, entry)
		}
	}
	if !opts.LocalOnly {
		for _, hosted := range opts.HostedVariants {
			entry, err := hostedInventoryEntry(listed, hosted.GetProviderClass(), hosted.GetServedModelTag())
			if err != nil {
				return nil, fmt.Errorf("evaluation: freeze model inventory: %w", err)
			}
			entries = append(entries, entry)
		}
	}
	variants, err := BuildModelVariantsFromProviderInventory(ctx, entries, opts)
	if err != nil {
		return nil, err
	}
	if opts.LocalOnly && len(opts.HostedVariants) > 0 {
		variants = append(variants, opts.HostedVariants...)
		sort.Slice(variants, func(i, j int) bool {
			return variants[i].GetServedModelTag() < variants[j].GetServedModelTag()
		})
	}
	registry, err := MaterializeModelRegistry(campaignID, variants)
	if err != nil {
		return nil, err
	}
	if err := ValidateModelRegistry(registry); err != nil {
		return nil, err
	}
	return registry, nil
}

// BuildModelVariantsFromProviderInventory converts discovered provider entries
// into typed eval ModelVariant records without deduplicating served tags.
func BuildModelVariantsFromProviderInventory(ctx context.Context, entries []inference.ProviderModelInventoryEntry, opts ModelInventoryOptions) ([]*evalv1.ModelVariant, error) {
	if len(entries) == 0 {
		return nil, fmt.Errorf("evaluation: build model variants: %w", constants.ErrMissingRequiredField)
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].ServedModelTag < entries[j].ServedModelTag
	})
	variants := make([]*evalv1.ModelVariant, 0, len(entries))
	seenTags := make(map[string]struct{}, len(entries))
	seenIDs := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if entry.ServedModelTag == "" || entry.ModelDigest == "" {
			return nil, fmt.Errorf("evaluation: build model variants: %w", constants.ErrMissingRequiredField)
		}
		if _, exists := seenTags[entry.ServedModelTag]; exists {
			return nil, fmt.Errorf("evaluation: build model variants: duplicate served tag %q: %w", entry.ServedModelTag, constants.ErrInferenceModelRegistryInvalid)
		}
		seenTags[entry.ServedModelTag] = struct{}{}
		variant := modelVariantFromProviderEntry(entry)
		if _, exists := seenIDs[variant.GetVariantId()]; exists {
			return nil, fmt.Errorf("evaluation: build model variants: duplicate variant_id %q: %w", variant.GetVariantId(), constants.ErrInferenceModelRegistryInvalid)
		}
		seenIDs[variant.GetVariantId()] = struct{}{}
		if opts.RunCapabilityProbes {
			if opts.CapabilityProbeRunner == nil {
				return nil, fmt.Errorf("evaluation: build model variants: governed capability probe runner: %w", constants.ErrMissingRequiredField)
			}
			observations, err := opts.CapabilityProbeRunner.RunCapabilityProbes(ctx, variant)
			if err != nil {
				return nil, err
			}
			variant.CapabilityObservations = observations
		}
		variants = append(variants, variant)
	}
	return variants, nil
}

func modelVariantFromProviderEntry(entry inference.ProviderModelInventoryEntry) *evalv1.ModelVariant {
	providerClass := entry.ProviderClass
	if providerClass == "" {
		providerClass = constants.InferenceProviderOllama
	}
	return &evalv1.ModelVariant{
		VariantId:            inference.NormalizeProviderModelVariantID(entry.ServedModelTag),
		ProviderClass:        providerClass,
		ServedModelTag:       entry.ServedModelTag,
		ModelDigest:          entry.ModelDigest,
		ModelFamily:          entry.ModelFamily,
		ParameterCount:       entry.ParameterCount,
		Quantization:         entry.Quantization,
		ContextLimit:         entry.ContextLimit,
		ModelFormat:          entry.Format,
		ArtifactSizeBytes:    entry.ArtifactSizeBytes,
		ParameterCountSource: entry.ParameterCountSource,
	}
}

// HostedModelVariant resolves one hosted model from a live provider inventory
// into a registry variant bound to the hosted model identity digest the
// Inference Operator reported for it. A non-empty expectedDigest must equal
// that live identity: a caller's digest never overrides the provider's.
func HostedModelVariant(entries []inference.ProviderModelInventoryEntry, providerClass, servedModelTag, expectedDigest string) (*evalv1.ModelVariant, error) {
	entry, err := hostedInventoryEntry(entries, providerClass, servedModelTag)
	if err != nil {
		return nil, fmt.Errorf("evaluation: hosted model variant: %w", err)
	}
	if expectedDigest != "" && expectedDigest != entry.ModelDigest {
		return nil, fmt.Errorf("evaluation: hosted model variant: %s model %q: %w", providerClass, servedModelTag, constants.ErrInferenceModelDigestMismatch)
	}
	return modelVariantFromProviderEntry(entry), nil
}

// hostedInventoryEntry finds one hosted model in a live provider inventory.
func hostedInventoryEntry(entries []inference.ProviderModelInventoryEntry, providerClass, servedModelTag string) (inference.ProviderModelInventoryEntry, error) {
	if !constants.IsHostedInferenceProvider(providerClass) {
		return inference.ProviderModelInventoryEntry{}, fmt.Errorf("provider class %q: %w", providerClass, constants.ErrInferenceHostedNotAllowed)
	}
	for _, entry := range entries {
		if entry.ProviderClass != providerClass || entry.ServedModelTag != servedModelTag {
			continue
		}
		if entry.ModelDigest == "" {
			return inference.ProviderModelInventoryEntry{}, fmt.Errorf("%s model %q: %w", providerClass, servedModelTag, constants.ErrMissingRequiredField)
		}
		return entry, nil
	}
	return inference.ProviderModelInventoryEntry{}, fmt.Errorf("%s model %q is not in the Inference Operator's inventory: %w", providerClass, servedModelTag, constants.ErrInferenceModelNotFound)
}

// MaterializeModelRegistry binds the discovered variants to one campaign registry digest.
func MaterializeModelRegistry(campaignID string, variants []*evalv1.ModelVariant) (*ModelInventoryFreeze, error) {
	if campaignID == "" || len(variants) == 0 {
		return nil, fmt.Errorf("evaluation: materialize model registry: %w", constants.ErrMissingRequiredField)
	}
	registryDigest, err := ComputeModelVariantRegistryDigest(campaignID, variants)
	if err != nil {
		return nil, fmt.Errorf("evaluation: materialize model registry: %w", err)
	}
	inferenceVariants := make([]*operatorv1.InferenceModelVariant, 0, len(variants))
	for _, variant := range variants {
		inferenceVariants = append(inferenceVariants, &operatorv1.InferenceModelVariant{
			Model:  variant.GetServedModelTag(),
			Digest: variant.GetModelDigest(),
		})
	}
	return &ModelInventoryFreeze{
		CampaignID:           campaignID,
		RegistryDigest:       registryDigest,
		Variants:             append([]*evalv1.ModelVariant(nil), variants...),
		InferenceVariants:    inferenceVariants,
		HomogeneousCellCount: ComputeHomogeneousMatrixSize(uint64(len(variants))),
	}, nil
}

// ValidateModelRegistry verifies the Phase 3 inventory gate.
func ValidateModelRegistry(freeze *ModelInventoryFreeze) error {
	if freeze == nil || freeze.CampaignID == "" || freeze.RegistryDigest == "" || len(freeze.Variants) == 0 {
		return fmt.Errorf("evaluation: validate model registry: %w", constants.ErrMissingRequiredField)
	}
	expectedDigest, err := ComputeModelVariantRegistryDigest(freeze.CampaignID, freeze.Variants)
	if err != nil {
		return err
	}
	if freeze.RegistryDigest != expectedDigest {
		return fmt.Errorf("evaluation: validate model registry: registry digest: %w", constants.ErrChecksumMismatch)
	}
	seenTags := make(map[string]struct{}, len(freeze.Variants))
	seenIDs := make(map[string]struct{}, len(freeze.Variants))
	for _, variant := range freeze.Variants {
		if variant == nil || variant.GetVariantId() == "" || variant.GetServedModelTag() == "" || variant.GetModelDigest() == "" || variant.GetProviderClass() == "" {
			return fmt.Errorf("evaluation: validate model registry: %w", constants.ErrMissingRequiredField)
		}
		if _, exists := seenTags[variant.GetServedModelTag()]; exists {
			return fmt.Errorf("evaluation: validate model registry: duplicate served tag %q: %w", variant.GetServedModelTag(), constants.ErrInferenceModelRegistryInvalid)
		}
		if _, exists := seenIDs[variant.GetVariantId()]; exists {
			return fmt.Errorf("evaluation: validate model registry: duplicate variant_id %q: %w", variant.GetVariantId(), constants.ErrInferenceModelRegistryInvalid)
		}
		seenTags[variant.GetServedModelTag()] = struct{}{}
		seenIDs[variant.GetVariantId()] = struct{}{}
	}
	return nil
}

// ComputeHomogeneousMatrixSize returns model variants × the standard catalog's
// (scenario, role) cells, counting each scenario once per role it declares
// eligible.
func ComputeHomogeneousMatrixSize(variantCount uint64) uint64 {
	return ComputeHomogeneousMatrixSizeForPosture(variantCount, evalv1.EvaluationGovernancePosture_EVALUATION_GOVERNANCE_POSTURE_DOCTRINE)
}

// ComputeHomogeneousMatrixSizeForPosture returns the built-in default suite
// width for a governance posture. The default posture-neutral inventory width
// remains doctrine; rollout manifests also record the L2-enforced width.
func ComputeHomogeneousMatrixSizeForPosture(variantCount uint64, posture evalv1.EvaluationGovernancePosture) uint64 {
	var cellsPerVariant uint64
	for _, blueprint := range scenarioBlueprints() {
		if scenarioExcludedWhenL2Enforced(scenarioRequiresL2(blueprint), posture) {
			continue
		}
		cellsPerVariant += uint64(len(blueprint.EligibleRoles))
	}
	return variantCount * cellsPerVariant
}

// LoadModelInventoryFreezeFromRuntime reads a freeze through RuntimeFileService.
func LoadModelInventoryFreezeFromRuntime(ctx context.Context, fileSvc fs.RuntimeFileService, relPath string) (*ModelInventoryFreeze, error) {
	if fileSvc == nil || relPath == "" {
		return nil, fmt.Errorf("evaluation: load model inventory freeze file: %w", constants.ErrMissingRequiredField)
	}
	data, err := fileSvc.ReadFile(ctx, relPath)
	if err != nil {
		return nil, fmt.Errorf("evaluation: load model inventory freeze file: %w", err)
	}
	return parseModelInventoryFreeze(data)
}

// LoadModelInventoryFreezeFile reads a Phase 3 inventory freeze JSON export.
func LoadModelInventoryFreezeFile(path string) (*ModelInventoryFreeze, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("evaluation: load model inventory freeze file: %w", err)
	}
	return parseModelInventoryFreeze(data)
}

func parseModelInventoryFreeze(data []byte) (*ModelInventoryFreeze, error) {
	var payload struct {
		CampaignID          string            `json:"campaign_id"`
		ModelRegistryDigest string            `json:"model_registry_digest"`
		Variants            []json.RawMessage `json:"variants"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("evaluation: load model inventory freeze file: decode: %w", err)
	}
	if payload.ModelRegistryDigest == "" || len(payload.Variants) == 0 {
		return nil, fmt.Errorf("evaluation: load model inventory freeze file: %w", constants.ErrMissingRequiredField)
	}
	variants := make([]*evalv1.ModelVariant, 0, len(payload.Variants))
	for _, raw := range payload.Variants {
		variant := &evalv1.ModelVariant{}
		if err := protojson.Unmarshal(raw, variant); err != nil {
			return nil, fmt.Errorf("evaluation: load model inventory freeze file: decode variant: %w", err)
		}
		variants = append(variants, variant)
	}
	return MaterializeModelRegistry(payload.CampaignID, variants)
}

// ParseParameterCount parses human parameter count strings such as "12b", "8B", "3.8b", "700m", "135M", or raw integers.
func ParseParameterCount(raw string) (uint64, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return 0, nil
	}
	multiplier := float64(1)
	switch {
	case strings.HasSuffix(s, "b"):
		multiplier = 1_000_000_000
		s = strings.TrimSuffix(s, "b")
	case strings.HasSuffix(s, "m"):
		multiplier = 1_000_000
		s = strings.TrimSuffix(s, "m")
	case strings.HasSuffix(s, "k"):
		multiplier = 1_000
		s = strings.TrimSuffix(s, "k")
	}
	s = strings.TrimSpace(s)
	val, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("evaluation: parse parameter count %q: %w", raw, err)
	}
	if val < 0 {
		return 0, fmt.Errorf("evaluation: parse parameter count %q: %w", raw, constants.ErrEvaluationParameterCountNegative)
	}
	return uint64(math.Round(val * multiplier)), nil
}

// FormatParameterCount formats a parameter count into human readable shorthand (e.g. 12B, 3.8B, 700M).
func FormatParameterCount(count uint64) string {
	if count == 0 {
		return "-"
	}
	switch {
	case count >= 1_000_000_000:
		val := float64(count) / 1_000_000_000
		if val == math.Floor(val) {
			return fmt.Sprintf("%.0fB", val)
		}
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", val), "0"), ".") + "B"
	case count >= 1_000_000:
		val := float64(count) / 1_000_000
		if val == math.Floor(val) {
			return fmt.Sprintf("%.0fM", val)
		}
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", val), "0"), ".") + "M"
	case count >= 1_000:
		val := float64(count) / 1_000
		if val == math.Floor(val) {
			return fmt.Sprintf("%.0fK", val)
		}
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", val), "0"), ".") + "K"
	default:
		return fmt.Sprintf("%d", count)
	}
}

// FilterVariantsByMaxParameters returns variants with parameterCount <= maxParams.
// If maxParams is 0, all variants are returned.
func FilterVariantsByMaxParameters(variants []*evalv1.ModelVariant, maxParams uint64) []*evalv1.ModelVariant {
	if maxParams == 0 {
		return variants
	}
	filtered := make([]*evalv1.ModelVariant, 0, len(variants))
	for _, v := range variants {
		if v == nil {
			continue
		}
		if v.GetParameterCount() > 0 && v.GetParameterCount() > maxParams {
			continue
		}
		filtered = append(filtered, v)
	}
	return filtered
}

// FilterVariantsByProviderClass returns variants whose provider class is
// exactly one of classes. If classes is empty, all variants are returned.
func FilterVariantsByProviderClass(variants []*evalv1.ModelVariant, classes []string) []*evalv1.ModelVariant {
	if len(classes) == 0 {
		return variants
	}
	filtered := make([]*evalv1.ModelVariant, 0, len(variants))
	for _, v := range variants {
		if v != nil && slices.Contains(classes, v.GetProviderClass()) {
			filtered = append(filtered, v)
		}
	}
	return filtered
}

// FilterVariantsByFamily returns variants matching modelFamily (case-insensitive substring).
func FilterVariantsByFamily(variants []*evalv1.ModelVariant, family string) []*evalv1.ModelVariant {
	family = strings.TrimSpace(strings.ToLower(family))
	if family == "" {
		return variants
	}
	filtered := make([]*evalv1.ModelVariant, 0, len(variants))
	for _, v := range variants {
		if v == nil {
			continue
		}
		if strings.EqualFold(v.GetModelFamily(), family) || strings.Contains(strings.ToLower(v.GetModelFamily()), family) {
			filtered = append(filtered, v)
		}
	}
	return filtered
}

// AddOrUpdateModelVariant adds a new model variant or replaces an existing one matching
// the served model tag or variant ID, preserving canonical tag sorting and valid registry digest.
func AddOrUpdateModelVariant(freeze *ModelInventoryFreeze, variant *evalv1.ModelVariant) (*ModelInventoryFreeze, error) {
	if freeze == nil || variant == nil {
		return nil, fmt.Errorf("evaluation: add model variant: %w", constants.ErrMissingRequiredField)
	}
	if variant.GetServedModelTag() == "" || variant.GetModelDigest() == "" {
		return nil, fmt.Errorf("evaluation: add model variant: served model tag and digest required: %w", constants.ErrMissingRequiredField)
	}
	if variant.GetVariantId() == "" {
		variant.VariantId = inference.NormalizeProviderModelVariantID(variant.GetServedModelTag())
	}
	if variant.GetProviderClass() == "" {
		variant.ProviderClass = constants.InferenceProviderOllama
	}

	variants := make([]*evalv1.ModelVariant, 0, len(freeze.Variants)+1)
	replaced := false
	for _, existing := range freeze.Variants {
		if existing == nil {
			continue
		}
		if existing.GetServedModelTag() == variant.GetServedModelTag() || existing.GetVariantId() == variant.GetVariantId() {
			variants = append(variants, variant)
			replaced = true
		} else {
			variants = append(variants, existing)
		}
	}
	if !replaced {
		variants = append(variants, variant)
	}
	sort.Slice(variants, func(i, j int) bool {
		return variants[i].GetServedModelTag() < variants[j].GetServedModelTag()
	})

	updatedFreeze, err := MaterializeModelRegistry(freeze.CampaignID, variants)
	if err != nil {
		return nil, err
	}
	if err := ValidateModelRegistry(updatedFreeze); err != nil {
		return nil, err
	}
	return updatedFreeze, nil
}

// MergeModelVariants merges source variants into target freeze, replacing duplicates by served tag.
func MergeModelVariants(targetFreeze *ModelInventoryFreeze, sourceVariants []*evalv1.ModelVariant) (*ModelInventoryFreeze, error) {
	if targetFreeze == nil {
		return nil, fmt.Errorf("evaluation: merge model variants: %w", constants.ErrMissingRequiredField)
	}
	if len(sourceVariants) == 0 {
		return targetFreeze, nil
	}
	byTag := make(map[string]*evalv1.ModelVariant, len(targetFreeze.Variants))
	for _, v := range targetFreeze.Variants {
		if v != nil {
			byTag[v.GetServedModelTag()] = v
		}
	}
	for _, v := range sourceVariants {
		if v == nil || v.GetServedModelTag() == "" {
			continue
		}
		if v.GetVariantId() == "" {
			v.VariantId = inference.NormalizeProviderModelVariantID(v.GetServedModelTag())
		}
		if v.GetProviderClass() == "" {
			v.ProviderClass = constants.InferenceProviderOllama
		}
		byTag[v.GetServedModelTag()] = v
	}
	merged := make([]*evalv1.ModelVariant, 0, len(byTag))
	for _, v := range byTag {
		merged = append(merged, v)
	}
	sort.Slice(merged, func(i, j int) bool {
		return merged[i].GetServedModelTag() < merged[j].GetServedModelTag()
	})
	newFreeze, err := MaterializeModelRegistry(targetFreeze.CampaignID, merged)
	if err != nil {
		return nil, err
	}
	if err := ValidateModelRegistry(newFreeze); err != nil {
		return nil, err
	}
	return newFreeze, nil
}

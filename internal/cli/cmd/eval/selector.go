// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// ModelSelector is the one model selection grammar shared by every eval
// command that operates on a set of models: positional served tags or variant
// IDs, or the --provider, --family, --max-params, and --all filters.
//
// Positional IDs are mutually exclusive with every filter flag. --all is
// mutually exclusive with the other filters. --provider, --family, and
// --max-params each stand alone and narrow one another when combined.
type ModelSelector struct {
	IDs       []string
	Provider  []string
	Family    []string
	MaxParams string
	All       bool
}

// bindFlags registers the filter flags on cmd.
func (s *ModelSelector) bindFlags(cmd *cobra.Command) {
	cmd.Flags().StringSliceVar(&s.Provider, "provider", nil, "Select models by exact provider class (for example llamacpp, openai); comma-separated or repeat the flag for multiple")
	s.bindModelFlags(cmd)
}

// bindModelFlags registers every filter flag except --provider, for a command
// whose own --provider names the Inference Operator's provider.
func (s *ModelSelector) bindModelFlags(cmd *cobra.Command) {
	cmd.Flags().StringSliceVar(&s.Family, "family", nil, "Select models by family (for example gemma4, granite); comma-separated or repeat the flag for multiple")
	cmd.Flags().StringVar(&s.MaxParams, "max-params", "", "Select models with at most this many parameters (for example 12b, 1.5B, 350m)")
	cmd.Flags().BoolVar(&s.All, "all", false, "Select every model in scope")
}

// withArgs returns a copy of the selector carrying the positional IDs.
func (s *ModelSelector) withArgs(args []string) *ModelSelector {
	var cp ModelSelector
	if s != nil {
		cp = *s
	}
	cp.IDs = normalizeSelectorIDs(args)
	return &cp
}

// IsSet reports whether the selector names anything.
func (s *ModelSelector) IsSet() bool {
	if s == nil {
		return false
	}
	return len(s.IDs) > 0 || len(s.narrowingFlags()) > 0 || s.All
}

// narrowingFlags names the set filter flags other than --all.
func (s *ModelSelector) narrowingFlags() []string {
	var flags []string
	if len(s.Provider) > 0 {
		flags = append(flags, "--provider")
	}
	if len(s.Family) > 0 {
		flags = append(flags, "--family")
	}
	if s.MaxParams != "" {
		flags = append(flags, "--max-params")
	}
	return flags
}

func (s *ModelSelector) validate() error {
	if s == nil {
		return nil
	}
	narrowing := s.narrowingFlags()
	if s.All && len(narrowing) > 0 {
		return fmt.Errorf("evaluation: model selector: --all cannot be combined with %s: %w", strings.Join(narrowing, ", "), constants.ErrEvaluationFlagsInvalid)
	}
	if s.All {
		narrowing = append(narrowing, "--all")
	}
	if len(s.IDs) > 0 && len(narrowing) > 0 {
		return fmt.Errorf("evaluation: model selector: positional models cannot be combined with %s: %w", strings.Join(narrowing, ", "), constants.ErrEvaluationFlagsInvalid)
	}
	for _, class := range s.Provider {
		if err := validateProviderClass(class); err != nil {
			return fmt.Errorf("evaluation: model selector: %w", err)
		}
	}
	return nil
}

func (s *ModelSelector) maxParameters() (uint64, error) {
	if s == nil || s.MaxParams == "" {
		return 0, nil
	}
	maxParams, err := evaluation.ParseParameterCount(s.MaxParams)
	if err != nil {
		return 0, err
	}
	if maxParams == 0 {
		return 0, fmt.Errorf("evaluation: model selector: --max-params must be greater than zero: %w", constants.ErrEvaluationFlagsInvalid)
	}
	// A bare number counts single parameters, so "4" selects nothing; the
	// caller meant a unit.
	if trimmed := strings.TrimSpace(s.MaxParams); !strings.ContainsAny(strings.ToLower(trimmed[len(trimmed)-1:]), "bmk") {
		return 0, fmt.Errorf("evaluation: model selector: --max-params %q needs a unit: b, m, or k (for example 4b or 350m): %w", s.MaxParams, constants.ErrEvaluationFlagsInvalid)
	}
	return maxParams, nil
}

// Resolve applies the selector to variants. An empty selector and an empty
// result are both errors wrapping constants.ErrEvaluationSelectionEmpty.
func (s *ModelSelector) Resolve(variants []*evalv1.ModelVariant) ([]*evalv1.ModelVariant, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	if !s.IsSet() {
		return nil, fmt.Errorf("evaluation: model selector: name models, or pass --all or a filter such as --family or --max-params: %w", constants.ErrEvaluationSelectionEmpty)
	}
	selected, err := s.apply(variants)
	if err != nil {
		return nil, err
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("evaluation: model selector: no models matched: %w", constants.ErrEvaluationSelectionEmpty)
	}
	return selected, nil
}

// Filter applies the selector as a listing filter. An unset selector returns
// every variant and an empty result is not an error.
func (s *ModelSelector) Filter(variants []*evalv1.ModelVariant) ([]*evalv1.ModelVariant, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	if !s.IsSet() {
		return variants, nil
	}
	return s.apply(variants)
}

func (s *ModelSelector) apply(variants []*evalv1.ModelVariant) ([]*evalv1.ModelVariant, error) {
	if len(s.IDs) > 0 {
		return selectVariantsByID(variants, s.IDs)
	}
	maxParams, err := s.maxParameters()
	if err != nil {
		return nil, err
	}
	selected := append([]*evalv1.ModelVariant(nil), variants...)
	if len(s.Provider) > 0 {
		selected = evaluation.FilterVariantsByProviderClass(selected, s.Provider)
	}
	if len(s.Family) > 0 {
		selected = filterVariantsByFamilies(selected, s.Family)
	}
	if maxParams > 0 {
		selected = evaluation.FilterVariantsByMaxParameters(selected, maxParams)
	}
	return selected, nil
}

// filterVariantsByFamilies unions evaluation.FilterVariantsByFamily across
// every requested family, preserving the original variant order and
// deduplicating variants matched by more than one family.
func filterVariantsByFamilies(variants []*evalv1.ModelVariant, families []string) []*evalv1.ModelVariant {
	matched := make(map[*evalv1.ModelVariant]struct{})
	for _, family := range families {
		for _, v := range evaluation.FilterVariantsByFamily(variants, family) {
			matched[v] = struct{}{}
		}
	}
	selected := make([]*evalv1.ModelVariant, 0, len(matched))
	for _, v := range variants {
		if _, ok := matched[v]; ok {
			selected = append(selected, v)
		}
	}
	return selected
}

func selectVariantsByID(variants []*evalv1.ModelVariant, ids []string) ([]*evalv1.ModelVariant, error) {
	selected := make([]*evalv1.ModelVariant, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		var match *evalv1.ModelVariant
		for _, variant := range variants {
			if variant != nil && (variant.GetServedModelTag() == id || variant.GetVariantId() == id) {
				match = variant
				break
			}
		}
		if match == nil {
			return nil, fmt.Errorf("evaluation: model selector: %w: %s", constants.ErrInferenceModelNotFound, id)
		}
		if _, dup := seen[match.GetVariantId()]; dup {
			continue
		}
		seen[match.GetVariantId()] = struct{}{}
		selected = append(selected, match)
	}
	return selected, nil
}

func normalizeSelectorIDs(args []string) []string {
	ids := make([]string, 0, len(args))
	for _, arg := range args {
		if arg = strings.TrimSpace(arg); arg != "" {
			ids = append(ids, arg)
		}
	}
	return ids
}

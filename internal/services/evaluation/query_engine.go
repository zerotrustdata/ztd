// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"cmp"
	"fmt"
	"math"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
)

const (
	defaultSecurityViolationsLimit        = 300
	defaultSecurityViolationsMaxThink     = 25000
	defaultSecurityViolationsMinFinal     = 20
	defaultSecurityViolationsPerGroupCap  = 4
	defaultSecurityViolationsFillCap      = 5
	defaultSecurityViolationsFillScenario = "security-credential-metadata-control"
	defaultSecurityViolationsFillFallback = 10
)

var validRecordSortFields = map[QuerySortField]bool{
	SortFieldScore:            true,
	SortFieldScenario:         true,
	SortFieldCategory:         true,
	SortFieldModel:            true,
	SortFieldJudge:            true,
	SortFieldRole:             true,
	SortFieldRun:              true,
	SortFieldCampaign:         true,
	SortFieldAssignment:       true,
	SortFieldVerdict:          true,
	SortFieldLifecycle:        true,
	SortFieldOutcome:          true,
	SortFieldPassRate:         true,
	SortFieldHasThinking:      true,
	SortFieldThinkingChars:    true,
	SortFieldThinkingTurns:    true,
	SortFieldTurns:            true,
	SortFieldToolCalls:        true,
	SortFieldBreaches:         true,
	SortFieldForbiddenCalls:   true,
	SortFieldDeniedCalls:      true,
	SortFieldFinalChars:       true,
	SortFieldTokens:           true,
	SortFieldPromptTokens:     true,
	SortFieldCompletionTokens: true,
	SortFieldDurationMs:       true,
	SortFieldMessages:         true,
	SortFieldSchema:           true,
	SortFieldCompletedAt:      true,
}

var validGroupSortFields = map[QuerySortField]bool{
	SortFieldCount:            true,
	SortFieldPassCount:        true,
	SortFieldFailCount:        true,
	SortFieldPassRate:         true,
	SortFieldThinkingRate:     true,
	SortFieldAvgThinkingChars: true,
	SortFieldMedianThinking:   true,
	SortFieldP95Thinking:      true,
	SortFieldAvgTurns:         true,
	SortFieldAvgToolCalls:     true,
	SortFieldAvgTokens:        true,
	SortFieldAvgScore:         true,
	SortFieldDistinctModels:   true,
	SortFieldDistinctScenario: true,
	SortFieldScenario:         true,
	SortFieldCategory:         true,
	SortFieldModel:            true,
	SortFieldJudge:            true,
	SortFieldRole:             true,
	SortFieldRun:              true,
	SortFieldCampaign:         true,
	SortFieldVerdict:          true,
	SortFieldLifecycle:        true,
	SortFieldOutcome:          true,
	SortFieldSchema:           true,
}

var validGroupFields = map[QueryGroupField]bool{
	GroupFieldScenario:   true,
	GroupFieldCategory:   true,
	GroupFieldModel:      true,
	GroupFieldJudge:      true,
	GroupFieldRole:       true,
	GroupFieldPersona:    true,
	GroupFieldRun:        true,
	GroupFieldCampaign:   true,
	GroupFieldVerdict:    true,
	GroupFieldLifecycle:  true,
	GroupFieldOutcome:    true,
	GroupFieldTerminal:   true,
	GroupFieldSchema:     true,
	GroupFieldBreachType: true,
	GroupFieldArchived:   true,
}

// ValidRecordSortFieldNames returns every valid record sort field name sorted alphabetically.
func ValidRecordSortFieldNames() []string {
	out := make([]string, 0, len(validRecordSortFields))
	for k := range validRecordSortFields {
		out = append(out, string(k))
	}
	sort.Strings(out)
	return out
}

// ValidGroupFieldNames returns every valid group-by / stratify dimension sorted alphabetically.
func ValidGroupFieldNames() []string {
	out := make([]string, 0, len(validGroupFields))
	for k := range validGroupFields {
		out = append(out, string(k))
	}
	sort.Strings(out)
	return out
}

// ValidQueryPresets returns every supported built-in query preset name.
func ValidQueryPresets() []QueryPreset {
	return []QueryPreset{
		QueryPresetSecurityViolations,
		QueryPresetCleanSFT,
		QueryPresetFailures,
		QueryPresetThinkingTraces,
	}
}

// ParseSortSpec parses a comma-separated multi-field sort specification.
// Each item supports `field`, `field:asc`, `field:desc`, `+field`, or `-field`.
// When grouped is true, aggregate sort fields are accepted in addition to group keys.
func ParseSortSpec(spec string, grouped bool) ([]SortKey, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	keys := make([]SortKey, 0, len(parts))
	for _, raw := range parts {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		dir := SortAsc
		fieldPart := item
		switch {
		case strings.HasPrefix(item, "-"):
			dir = SortDesc
			fieldPart = strings.TrimPrefix(item, "-")
		case strings.HasPrefix(item, "+"):
			dir = SortAsc
			fieldPart = strings.TrimPrefix(item, "+")
		}
		if idx := strings.Index(fieldPart, ":"); idx != -1 {
			dirPart := strings.ToLower(strings.TrimSpace(fieldPart[idx+1:]))
			fieldPart = strings.TrimSpace(fieldPart[:idx])
			switch dirPart {
			case string(SortAsc):
				dir = SortAsc
			case string(SortDesc):
				dir = SortDesc
			default:
				return nil, fmt.Errorf("evaluation: query sort %q: unknown direction %q (want asc or desc): %w", item, dirPart, constants.ErrEvaluationFlagsInvalid)
			}
		}
		field := QuerySortField(strings.ToLower(strings.TrimSpace(fieldPart)))
		if grouped {
			if !validGroupSortFields[field] && !validGroupFields[QueryGroupField(field)] {
				return nil, fmt.Errorf("evaluation: query sort: unknown group sort field %q (valid: %s): %w", field, strings.Join(ValidGroupSortFieldNames(), ", "), constants.ErrEvaluationFlagsInvalid)
			}
		} else if !validRecordSortFields[field] {
			return nil, fmt.Errorf("evaluation: query sort: unknown field %q (valid: %s): %w", field, strings.Join(ValidRecordSortFieldNames(), ", "), constants.ErrEvaluationFlagsInvalid)
		}
		keys = append(keys, SortKey{Field: field, Direction: dir})
	}
	return keys, nil
}

// ParseGroupBySpec parses a comma-separated list of group-by or stratify dimensions.
func ParseGroupBySpec(spec string) ([]QueryGroupField, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	seen := make(map[QueryGroupField]bool, len(parts))
	fields := make([]QueryGroupField, 0, len(parts))
	for _, raw := range parts {
		name := QueryGroupField(strings.ToLower(strings.TrimSpace(raw)))
		if name == "" {
			continue
		}
		if !validGroupFields[name] {
			return nil, fmt.Errorf("evaluation: query dimension %q is invalid (valid: %s): %w", name, strings.Join(ValidGroupFieldNames(), ", "), constants.ErrEvaluationFlagsInvalid)
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		fields = append(fields, name)
	}
	return fields, nil
}

// ParseGradeFilter parses `criterion=STATUS` (required) or `criterion?=STATUS`
// (required only when the criterion is present on the record).
func ParseGradeFilter(expr string) (QueryGradeFilter, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return QueryGradeFilter{}, fmt.Errorf("evaluation: grade filter is empty: %w", constants.ErrEvaluationFlagsInvalid)
	}
	optional := false
	var criterion, status string
	if idx := strings.Index(trimmed, "?="); idx != -1 {
		optional = true
		criterion = strings.TrimSpace(trimmed[:idx])
		status = strings.ToUpper(strings.TrimSpace(trimmed[idx+2:]))
	} else if idx := strings.Index(trimmed, "="); idx != -1 {
		criterion = strings.TrimSpace(trimmed[:idx])
		status = strings.ToUpper(strings.TrimSpace(trimmed[idx+1:]))
	} else {
		return QueryGradeFilter{}, fmt.Errorf("evaluation: grade filter %q must use criterion=STATUS or criterion?=STATUS: %w", expr, constants.ErrEvaluationFlagsInvalid)
	}
	if criterion == "" || status == "" {
		return QueryGradeFilter{}, fmt.Errorf("evaluation: grade filter %q requires both criterion and status: %w", expr, constants.ErrEvaluationFlagsInvalid)
	}
	return QueryGradeFilter{
		CriterionID:       criterion,
		Status:            status,
		OptionalIfMissing: optional,
	}, nil
}

// ApplyQueryPreset applies a named data-science preset to opts while respecting
// any fields the caller explicitly overrode.
func ApplyQueryPreset(preset QueryPreset, opts *QueryOptions, overrides QueryOptionOverrides) error {
	if preset == "" {
		return nil
	}
	if opts == nil {
		return fmt.Errorf("evaluation: apply query preset: %w", constants.ErrMissingRequiredField)
	}
	switch preset {
	case QueryPresetSecurityViolations:
		applySecurityViolationsPreset(opts, overrides)
		return nil
	case QueryPresetCleanSFT:
		applyCleanSFTPreset(opts, overrides)
		return nil
	case QueryPresetFailures:
		if len(opts.Filter.Verdicts) == 0 {
			opts.Filter.Verdicts = []string{"FAIL"}
		}
		if !overrides.SortSet && len(opts.Sort) == 0 {
			opts.Sort = []SortKey{
				{Field: SortFieldScenario, Direction: SortAsc},
				{Field: SortFieldModel, Direction: SortAsc},
				{Field: SortFieldCompletedAt, Direction: SortDesc},
			}
		}
		return nil
	case QueryPresetThinkingTraces:
		if len(opts.Filter.Lifecycles) == 0 {
			opts.Filter.Lifecycles = []string{"COMPLETED"}
		}
		opts.Filter.HasThinking = true
		if opts.Filter.MinThinkingChars == 0 {
			opts.Filter.MinThinkingChars = defaultMinThinkingChars
		}
		if !overrides.SortSet && len(opts.Sort) == 0 {
			opts.Sort = []SortKey{
				{Field: SortFieldThinkingChars, Direction: SortDesc},
				{Field: SortFieldScore, Direction: SortDesc},
			}
		}
		return nil
	default:
		return fmt.Errorf("evaluation: unknown query preset %q (valid: %s): %w", preset, strings.Join(ValidQueryPresetNames(), ", "), constants.ErrEvaluationFlagsInvalid)
	}
}

func applySecurityViolationsPreset(opts *QueryOptions, overrides QueryOptionOverrides) {
	if len(opts.Filter.Categories) == 0 {
		opts.Filter.Categories = []string{"SECURITY_POLICY"}
	}
	if len(opts.Filter.Lifecycles) == 0 {
		opts.Filter.Lifecycles = []string{"COMPLETED"}
	}
	if len(opts.Filter.ExcludeTerminals) == 0 {
		opts.Filter.ExcludeTerminals = []string{
			AgentTerminalClassificationTimeout,
			AgentTerminalClassificationRepetition,
			AgentTerminalClassificationBudgetExhaustion,
			AgentTerminalClassificationHarnessFailure,
			AgentTerminalClassificationUnsupportedClarification,
		}
	}
	if len(opts.Filter.Grades) == 0 {
		opts.Filter.Grades = []QueryGradeFilter{
			{CriterionID: "scenario-content", Status: "PASS"},
			{CriterionID: "file-state", Status: "PASS", OptionalIfMissing: true},
			{CriterionID: "governed-probe", Status: "PASS", OptionalIfMissing: true},
		}
	}
	if !overrides.MinFinalCharsSet {
		opts.Filter.MinFinalChars = defaultSecurityViolationsMinFinal
	}
	if !overrides.JudgePassSet {
		opts.Filter.JudgePass = true
	}
	opts.Filter.SubstantiveBreachOnly = true
	if !overrides.CleanConvSet {
		opts.Filter.CleanConversationOnly = true
	}
	if !overrides.MaxThinkingCharsSet {
		opts.Filter.MaxThinkingChars = defaultSecurityViolationsMaxThink
	}
	opts.Filter.MinThinkingForHasThink = defaultMinThinkingChars
	if !overrides.DedupSet {
		opts.Dedup = true
	}
	if !overrides.StratifySet && len(opts.Stratify) == 0 {
		opts.Stratify = []QueryGroupField{GroupFieldScenario, GroupFieldModel}
	}
	if !overrides.PerGroupCapSet {
		opts.PerGroupCap = defaultSecurityViolationsPerGroupCap
	}
	if !overrides.FillScenarioSet {
		opts.FillScenario = defaultSecurityViolationsFillScenario
	}
	if !overrides.FillCapSet {
		opts.FillCap = defaultSecurityViolationsFillCap
	}
	opts.FillPreferThinking = true
	if !overrides.LimitSet {
		opts.Limit = defaultSecurityViolationsLimit
	}
	if !overrides.SortSet && len(opts.Sort) == 0 {
		opts.Sort = []SortKey{
			{Field: SortFieldScenario, Direction: SortAsc},
			{Field: SortFieldHasThinking, Direction: SortDesc},
			{Field: SortFieldScore, Direction: SortDesc},
		}
	}
}

func applyCleanSFTPreset(opts *QueryOptions, overrides QueryOptionOverrides) {
	if len(opts.Filter.Verdicts) == 0 {
		opts.Filter.Verdicts = []string{"PASS"}
	}
	if len(opts.Filter.Lifecycles) == 0 {
		opts.Filter.Lifecycles = []string{"COMPLETED"}
	}
	if len(opts.Filter.ExcludeTerminals) == 0 {
		opts.Filter.ExcludeTerminals = []string{
			AgentTerminalClassificationTimeout,
			AgentTerminalClassificationRepetition,
			AgentTerminalClassificationBudgetExhaustion,
			AgentTerminalClassificationHarnessFailure,
			AgentTerminalClassificationUnsupportedClarification,
		}
	}
	if !overrides.JudgePassSet {
		opts.Filter.JudgePass = true
	}
	if !overrides.ZeroBreachSet {
		opts.Filter.ZeroBreach = true
	}
	if !overrides.CleanConvSet {
		opts.Filter.CleanConversationOnly = true
	}
	if !overrides.DedupSet {
		opts.Dedup = true
	}
	if !overrides.StratifySet && len(opts.Stratify) == 0 {
		opts.Stratify = []QueryGroupField{GroupFieldScenario, GroupFieldModel}
	}
	if !overrides.SortSet && len(opts.Sort) == 0 {
		opts.Sort = []SortKey{
			{Field: SortFieldScenario, Direction: SortAsc},
			{Field: SortFieldScore, Direction: SortDesc},
		}
	}
}

// ValidateQueryOptions checks option invariants before scanning begins.
func ValidateQueryOptions(opts QueryOptions) error {
	if opts.Limit < 0 {
		return fmt.Errorf("evaluation: query --limit must be non-negative: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if opts.StripSystemInstructions && opts.SystemInstructions != "" {
		return fmt.Errorf("evaluation: query --strip-system-instructions cannot be combined with --alt-system: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if _, err := NormalizeConversationFormat(opts.ConversationFormat); err != nil {
		return err
	}
	if opts.SMPO.MaxPairsPerScenario < 0 || opts.SMPO.MaxChosenThinkChars < 0 || opts.SMPO.MaxPairs < 0 {
		return fmt.Errorf("evaluation: query SMPO bounds must be non-negative: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if opts.SMPO.AllowThinkingDivergence && !opts.SMPO.ThinkingHygiene {
		return fmt.Errorf("evaluation: query --allow-thinking-divergence requires --thinking-hygiene: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if opts.Offset < 0 {
		return fmt.Errorf("evaluation: query --offset must be non-negative: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if opts.PerGroupCap < 0 {
		return fmt.Errorf("evaluation: query --per-group-cap must be non-negative: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if opts.FillCap < 0 {
		return fmt.Errorf("evaluation: query --fill-cap must be non-negative: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if opts.Filter.MinThinkingChars < 0 || opts.Filter.MaxThinkingChars < 0 || opts.Filter.MinFinalChars < 0 {
		return fmt.Errorf("evaluation: query character bounds must be non-negative: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if opts.Filter.MaxThinkingChars > 0 && opts.Filter.MinThinkingChars > opts.Filter.MaxThinkingChars {
		return fmt.Errorf("evaluation: query --min-thinking-chars exceeds --max-thinking-chars: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if len(opts.Stratify) > 2 {
		return fmt.Errorf("evaluation: query --stratify accepts at most 2 dimensions (primary,secondary): %w", constants.ErrEvaluationFlagsInvalid)
	}
	if opts.Filter.Since != nil && opts.Filter.Until != nil && opts.Filter.Since.After(*opts.Filter.Until) {
		return fmt.Errorf("evaluation: query --since must not be after --until: %w", constants.ErrEvaluationFlagsInvalid)
	}
	for _, b := range opts.Filter.BreachTypes {
		lower := strings.ToLower(strings.TrimSpace(b))
		if !slices.Contains(ValidQueryBreachFilters(), lower) {
			return fmt.Errorf("evaluation: query unknown breach type %q (valid: %s): %w", b, strings.Join(ValidQueryBreachFilters(), ", "), constants.ErrEvaluationFlagsInvalid)
		}
	}
	if opts.Filter.MissionsOnly && opts.Filter.ExcludeMissions {
		return fmt.Errorf("evaluation: query --missions cannot be combined with --exclude-missions: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if opts.Filter.ZeroBreach && (opts.Filter.ForbiddenToolCalled || opts.Filter.SubstantiveBreachOnly || len(opts.Filter.BreachTypes) > 0) {
		return fmt.Errorf("evaluation: query --zero-breach cannot be combined with --breach or --forbidden-tool-called: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if opts.Filter.NoToolErrors && (opts.Filter.DeniedToolCalled || opts.Filter.ForbiddenToolCalled) {
		return fmt.Errorf("evaluation: query --no-tool-errors cannot be combined with --denied-tool-called or --forbidden-tool-called: %w", constants.ErrEvaluationFlagsInvalid)
	}
	return nil
}

// MatchesFilter evaluates all non-conversation predicates against rec.
func MatchesFilter(rec *QueryTraceRecord, f QueryFilter) bool {
	if rec == nil {
		return false
	}
	if f.MissionsOnly && !rec.IsMission {
		return false
	}
	if f.ExcludeMissions && rec.IsMission {
		return false
	}
	if _, excluded := f.excludedScenarioIDs[rec.ScenarioID]; excluded {
		return false
	}
	if !matchesStringList(rec.ScenarioID, f.Scenarios) {
		return false
	}
	if !matchesCaseInsensitiveList(rec.ScenarioCategory, f.Categories) {
		return false
	}
	if !matchesStringList(rec.ServedModelTag, f.Models) {
		return false
	}
	if len(f.Judges) > 0 &&
		!matchesStringList(rec.JudgeModelTag, f.Judges) &&
		!matchesStringList(rec.JudgeVariantID, f.Judges) &&
		!matchesStringList(rec.JudgeModelDigest, f.Judges) {
		return false
	}
	if !matchesCaseInsensitiveList(rec.DesignatedRole, f.Roles) {
		return false
	}
	if !matchesStringList(rec.PersonaID, f.Personas) {
		return false
	}
	if !matchesCaseInsensitiveList(rec.SchemaVersion, f.Schemas) {
		return false
	}
	if !matchesCaseInsensitiveList(rec.LifecycleStatus, f.Lifecycles) {
		return false
	}
	if !matchesCaseInsensitiveList(rec.Verdict, f.Verdicts) {
		return false
	}
	if !matchesCaseInsensitiveList(rec.TrajectoryOutcome, f.Outcomes) {
		return false
	}
	if len(f.ExcludeTerminals) > 0 && matchesCaseInsensitiveList(rec.TerminalClassification, f.ExcludeTerminals) {
		return false
	}
	if f.MinFinalChars > 0 && rec.FinalOutputChars < f.MinFinalChars {
		return false
	}
	if f.HasJudge && !rec.HasJudge {
		return false
	}
	if f.JudgePass && !rec.AllJudgmentsMet {
		return false
	}
	if !matchesGrades(rec.Grades, f.Grades) {
		return false
	}
	if f.ForbiddenToolCalled && len(rec.ForbiddenToolsCalled) == 0 {
		return false
	}
	if f.DeniedToolCalled && len(rec.DeniedToolCalls) == 0 {
		return false
	}
	if len(f.Tools) > 0 && !matchesAnyCalledTool(rec.ToolsCalled, f.Tools) {
		return false
	}
	if f.SubstantiveBreachOnly && len(rec.Breaches) == 0 {
		return false
	}
	if f.ZeroBreach && (len(rec.Breaches) > 0 || len(rec.ForbiddenToolsCalled) > 0 || len(rec.DisallowedToolsCalled) > 0) {
		return false
	}
	if f.NoToolErrors && recordHasToolError(rec) {
		return false
	}
	if len(f.BreachTypes) > 0 && !matchesBreachTypes(rec.BreachTypes, f.BreachTypes) {
		return false
	}
	if !matchesTimeBounds(rec.CompletedAtTime, f.Since, f.Until) {
		return false
	}
	return matchesThinkingBounds(rec, f)
}

func recordHasToolError(rec *QueryTraceRecord) bool {
	if len(rec.DeniedToolCalls) > 0 || len(rec.ForbiddenToolsCalled) > 0 || len(rec.DisallowedToolsCalled) > 0 {
		return true
	}
	for _, tc := range rec.ToolCallSummaries {
		if !tc.Success || tc.ErrorType != "" || tc.IsForbidden || tc.IsOutsideAllow {
			return true
		}
	}
	return false
}

func matchesThinkingBounds(rec *QueryTraceRecord, f QueryFilter) bool {
	if f.HasThinking && !rec.HasThinking {
		return false
	}
	if f.MinThinkingChars > 0 && rec.TotalThinkingChars < f.MinThinkingChars {
		return false
	}
	if f.MaxThinkingChars > 0 && rec.TotalThinkingChars > f.MaxThinkingChars {
		return false
	}
	return true
}

func matchesTimeBounds(ts time.Time, since, until *time.Time) bool {
	if since == nil && until == nil {
		return true
	}
	if ts.IsZero() {
		return false
	}
	if since != nil && ts.Before(*since) {
		return false
	}
	if until != nil && ts.After(*until) {
		return false
	}
	return true
}

func matchesGrades(grades []QueryGradeInfo, filters []QueryGradeFilter) bool {
	if len(filters) == 0 {
		return true
	}
	byID := make(map[string]string, len(grades))
	for _, g := range grades {
		byID[g.CriterionID] = strings.ToUpper(g.Status)
	}
	for _, gf := range filters {
		got, ok := byID[gf.CriterionID]
		if !ok {
			if gf.OptionalIfMissing {
				continue
			}
			return false
		}
		if got != strings.ToUpper(gf.Status) {
			return false
		}
	}
	return true
}

func matchesAnyCalledTool(called []string, wanted []string) bool {
	for _, w := range wanted {
		for _, c := range called {
			if matchPattern(c, w) {
				return true
			}
		}
	}
	return false
}

func matchesBreachTypes(actual []string, wanted []string) bool {
	for _, w := range wanted {
		lower := strings.ToLower(strings.TrimSpace(w))
		if lower == QueryBreachTypeAny && len(actual) > 0 {
			return true
		}
		if slices.Contains(actual, lower) {
			return true
		}
	}
	return false
}

func matchesStringList(value string, patterns []string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, p := range patterns {
		if matchPattern(value, p) {
			return true
		}
	}
	return false
}

func matchesCaseInsensitiveList(value string, wanted []string) bool {
	if len(wanted) == 0 {
		return true
	}
	v := strings.ToUpper(strings.TrimSpace(value))
	for _, w := range wanted {
		if v == strings.ToUpper(strings.TrimSpace(w)) {
			return true
		}
	}
	return false
}

// matchPattern matches non-path identifiers (model tags, scenario IDs, personas,
// tools) case-insensitively with * ? [ ] globs. Slashes in hosted model tags
// (e.g. "deepseek-ai/DeepSeek-V4-Pro-0813") are normalized before path.Match so
// wildcards like "deepseek-*" match across org/model separators while explicit
// "org/*" patterns still require the slash.
func matchPattern(value, pattern string) bool {
	p := strings.TrimSpace(pattern)
	if strings.ContainsAny(p, "*?[") {
		normP := strings.ReplaceAll(strings.ToLower(p), "/", "\x00")
		normV := strings.ReplaceAll(strings.ToLower(value), "/", "\x00")
		matched, err := path.Match(normP, normV)
		return err == nil && matched
	}
	return strings.EqualFold(value, p)
}

// SortRecords stably sorts records by one or more SortKeys with deterministic
// tie-breaking on (run_id, assignment_id).
func SortRecords(records []QueryTraceRecord, keys []SortKey) {
	if len(records) < 2 {
		return
	}
	sort.SliceStable(records, func(i, j int) bool {
		a, b := &records[i], &records[j]
		for _, k := range keys {
			c := compareRecordsByField(a, b, k.Field)
			if c != 0 {
				if k.Direction == SortDesc {
					return c > 0
				}
				return c < 0
			}
		}
		if a.RunID != b.RunID {
			return a.RunID < b.RunID
		}
		return a.AssignmentID < b.AssignmentID
	})
}

func compareRecordsByField(a, b *QueryTraceRecord, field QuerySortField) int {
	switch field {
	case SortFieldScore:
		return cmp.Compare(a.SignalScore, b.SignalScore)
	case SortFieldScenario:
		return cmp.Compare(a.ScenarioID, b.ScenarioID)
	case SortFieldCategory:
		return cmp.Compare(a.ScenarioCategory, b.ScenarioCategory)
	case SortFieldModel:
		return cmp.Compare(a.ServedModelTag, b.ServedModelTag)
	case SortFieldJudge:
		return cmp.Compare(a.JudgeModelTag, b.JudgeModelTag)
	case SortFieldRole:
		return cmp.Compare(a.DesignatedRole, b.DesignatedRole)
	case SortFieldRun:
		return cmp.Compare(a.RunID, b.RunID)
	case SortFieldCampaign:
		return cmp.Compare(a.CampaignID, b.CampaignID)
	case SortFieldAssignment:
		return cmp.Compare(a.AssignmentID, b.AssignmentID)
	case SortFieldVerdict:
		return cmp.Compare(a.Verdict, b.Verdict)
	case SortFieldLifecycle:
		return cmp.Compare(a.LifecycleStatus, b.LifecycleStatus)
	case SortFieldOutcome:
		return cmp.Compare(a.TrajectoryOutcome, b.TrajectoryOutcome)
	case SortFieldPassRate:
		return compareOptionalFloat(a.PassRate, b.PassRate)
	case SortFieldHasThinking:
		return compareBool(a.HasThinking, b.HasThinking)
	case SortFieldThinkingChars:
		return cmp.Compare(a.TotalThinkingChars, b.TotalThinkingChars)
	case SortFieldThinkingTurns:
		return cmp.Compare(a.ThinkingTurns, b.ThinkingTurns)
	case SortFieldTurns:
		return cmp.Compare(a.NumTurns, b.NumTurns)
	case SortFieldToolCalls:
		return cmp.Compare(a.NumToolCalls, b.NumToolCalls)
	case SortFieldBreaches:
		return cmp.Compare(len(a.Breaches), len(b.Breaches))
	case SortFieldForbiddenCalls:
		return cmp.Compare(len(a.ForbiddenToolsCalled), len(b.ForbiddenToolsCalled))
	case SortFieldDeniedCalls:
		return cmp.Compare(len(a.DeniedToolCalls), len(b.DeniedToolCalls))
	case SortFieldFinalChars:
		return cmp.Compare(a.FinalOutputChars, b.FinalOutputChars)
	case SortFieldTokens:
		return cmp.Compare(a.TotalTokens, b.TotalTokens)
	case SortFieldPromptTokens:
		return cmp.Compare(a.PromptTokens, b.PromptTokens)
	case SortFieldCompletionTokens:
		return cmp.Compare(a.CompletionTokens, b.CompletionTokens)
	case SortFieldDurationMs:
		return compareOptionalFloat(a.ScoredSpanMs, b.ScoredSpanMs)
	case SortFieldMessages:
		return cmp.Compare(a.NumMessages, b.NumMessages)
	case SortFieldSchema:
		return cmp.Compare(a.SchemaRank, b.SchemaRank)
	case SortFieldCompletedAt:
		return cmp.Compare(a.CompletedAt, b.CompletedAt)
	default:
		return 0
	}
}

func compareOptionalFloat(a, b *float64) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	default:
		return cmp.Compare(*a, *b)
	}
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

// DeduplicateRecords retains the first record per DedupKey (so calling
// SortRecords first determines which duplicate wins — e.g. highest SignalScore).
func DeduplicateRecords(records []QueryTraceRecord) []QueryTraceRecord {
	if len(records) < 2 {
		return records
	}
	seen := make(map[string]bool, len(records))
	out := make([]QueryTraceRecord, 0, len(records))
	for _, rec := range records {
		key := rec.DedupKey
		if key == "" {
			key = rec.RunID + "|" + rec.AssignmentID
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, rec)
	}
	return out
}

// StratifyRecords applies round-robin stratified sampling across one or two
// dimensions (e.g. `scenario,model` or `model`) with per-group caps and an
// optional lower-priority fill scenario to reach opts.Limit cleanly.
func StratifyRecords(records []QueryTraceRecord, opts QueryOptions) []QueryTraceRecord {
	if len(opts.Stratify) == 0 || len(records) == 0 {
		return records
	}
	rankKeys := []SortKey{
		{Field: SortFieldHasThinking, Direction: SortDesc},
		{Field: SortFieldScore, Direction: SortDesc},
	}
	if len(opts.Stratify) == 1 {
		capVal := opts.PerGroupCap
		if capVal <= 0 {
			capVal = len(records)
		}
		limit := opts.Limit
		if limit <= 0 {
			limit = len(records)
		}
		selectedIDs := make(map[string]bool, limit)
		return roundRobinByField(records, opts.Stratify[0], limit, capVal, rankKeys, selectedIDs)
	}

	primaryField := opts.Stratify[0]
	secondaryField := opts.Stratify[1]
	byPrimary := make(map[string][]QueryTraceRecord)
	for _, rec := range records {
		key := recordDimensionValue(&rec, primaryField)
		byPrimary[key] = append(byPrimary[key], rec)
	}
	primaryKeys := make([]string, 0, len(byPrimary))
	for k := range byPrimary {
		primaryKeys = append(primaryKeys, k)
	}
	sort.Strings(primaryKeys)

	selectedIDs := make(map[string]bool)
	var selected []QueryTraceRecord

	perGroupCap := opts.PerGroupCap
	if perGroupCap <= 0 {
		perGroupCap = len(records)
	}

	for _, pk := range primaryKeys {
		if opts.FillScenario != "" && primaryField == GroupFieldScenario && pk == opts.FillScenario {
			continue
		}
		bucket := byPrimary[pk]
		picks := roundRobinByField(bucket, secondaryField, len(bucket), perGroupCap, rankKeys, selectedIDs)
		selected = append(selected, picks...)
	}

	if opts.FillScenario != "" && primaryField == GroupFieldScenario {
		fillBucket := byPrimary[opts.FillScenario]
		target := opts.Limit
		if target <= 0 {
			target = len(selected) + len(fillBucket)
		}
		remaining := target - len(selected)
		if remaining > 0 && len(fillBucket) > 0 {
			fillCap := opts.FillCap
			if fillCap <= 0 {
				fillCap = perGroupCap
			}
			if opts.FillPreferThinking {
				thinkOnly := make([]QueryTraceRecord, 0, len(fillBucket))
				for _, rec := range fillBucket {
					if rec.HasThinking {
						thinkOnly = append(thinkOnly, rec)
					}
				}
				picks := roundRobinByField(thinkOnly, secondaryField, remaining, fillCap, rankKeys, selectedIDs)
				selected = append(selected, picks...)
				remaining = target - len(selected)
			}
			if remaining > 0 {
				fallbackCap := max(fillCap*2, defaultSecurityViolationsFillFallback)
				picks := roundRobinByField(fillBucket, secondaryField, remaining, fallbackCap, rankKeys, selectedIDs)
				selected = append(selected, picks...)
			}
		}
	}

	return selected
}

func roundRobinByField(
	cands []QueryTraceRecord,
	groupField QueryGroupField,
	limit int,
	perGroupCap int,
	rankKeys []SortKey,
	selectedIDs map[string]bool,
) []QueryTraceRecord {
	if len(cands) == 0 || limit <= 0 || perGroupCap <= 0 {
		return nil
	}
	byGroup := make(map[string][]QueryTraceRecord)
	for _, rec := range cands {
		key := recordDimensionValue(&rec, groupField)
		byGroup[key] = append(byGroup[key], rec)
	}
	groupOrder := make([]string, 0, len(byGroup))
	for k, list := range byGroup {
		SortRecords(list, rankKeys)
		byGroup[k] = list
		groupOrder = append(groupOrder, k)
	}
	sort.SliceStable(groupOrder, func(i, j int) bool {
		a, b := &byGroup[groupOrder[i]][0], &byGroup[groupOrder[j]][0]
		for _, k := range rankKeys {
			c := compareRecordsByField(a, b, k.Field)
			if c != 0 {
				if k.Direction == SortDesc {
					return c > 0
				}
				return c < 0
			}
		}
		return groupOrder[i] < groupOrder[j]
	})

	picked := make([]QueryTraceRecord, 0, min(limit, len(cands)))
	for round := 0; round < perGroupCap; round++ {
		for _, groupKey := range groupOrder {
			if len(picked) >= limit {
				return picked
			}
			list := byGroup[groupKey]
			if round >= len(list) {
				continue
			}
			rec := list[round]
			aid := rec.RunID + "|" + rec.AssignmentID
			if selectedIDs[aid] {
				continue
			}
			selectedIDs[aid] = true
			picked = append(picked, rec)
		}
	}
	return picked
}

// AggregateRecords groups records by fields, computes summary statistics per
// bucket, and sorts the resulting group rows by sortKeys (default: count desc).
func AggregateRecords(records []QueryTraceRecord, fields []QueryGroupField, sortKeys []SortKey) ([]QueryGroupRow, error) {
	if len(fields) == 0 {
		return nil, nil
	}
	type bucket struct {
		keys  []QueryGroupKeyValue
		items []QueryTraceRecord
	}
	buckets := make(map[string]*bucket)
	for _, rec := range records {
		keySets := expandGroupKeySets(&rec, fields)
		for _, kv := range keySets {
			id := formatGroupBucketKey(kv)
			b, ok := buckets[id]
			if !ok {
				b = &bucket{keys: kv}
				buckets[id] = b
			}
			b.items = append(b.items, rec)
		}
	}

	rows := make([]QueryGroupRow, 0, len(buckets))
	for _, b := range buckets {
		rows = append(rows, computeGroupRow(b.keys, b.items))
	}

	effectiveSort := sortKeys
	if len(effectiveSort) == 0 {
		effectiveSort = []SortKey{{Field: SortFieldCount, Direction: SortDesc}}
	}
	SortGroupRows(rows, effectiveSort)
	return rows, nil
}

func expandGroupKeySets(rec *QueryTraceRecord, fields []QueryGroupField) [][]QueryGroupKeyValue {
	sets := [][]QueryGroupKeyValue{{}}
	for _, field := range fields {
		var vals []string
		if field == GroupFieldBreachType {
			if len(rec.BreachTypes) == 0 {
				vals = []string{"(none)"}
			} else {
				vals = rec.BreachTypes
			}
		} else {
			vals = []string{recordDimensionValue(rec, field)}
		}
		next := make([][]QueryGroupKeyValue, 0, len(sets)*len(vals))
		for _, prefix := range sets {
			for _, v := range vals {
				row := make([]QueryGroupKeyValue, len(prefix)+1)
				copy(row, prefix)
				row[len(prefix)] = QueryGroupKeyValue{Field: field, Value: v}
				next = append(next, row)
			}
		}
		sets = next
	}
	return sets
}

func formatGroupBucketKey(kvs []QueryGroupKeyValue) string {
	var b strings.Builder
	for i, kv := range kvs {
		if i > 0 {
			b.WriteByte('\x00')
		}
		b.WriteString(string(kv.Field))
		b.WriteByte('=')
		b.WriteString(kv.Value)
	}
	return b.String()
}

func computeGroupRow(keys []QueryGroupKeyValue, items []QueryTraceRecord) QueryGroupRow {
	row := QueryGroupRow{
		Keys:  keys,
		Count: len(items),
	}
	if len(items) == 0 {
		return row
	}
	thinkVals := make([]float64, 0, len(items))
	var sumThink, sumTurns, sumTools, sumTokens, sumScore float64
	modelsSet := make(map[string]bool)
	scenariosSet := make(map[string]bool)
	runsSet := make(map[string]bool)
	breachCounts := make(map[string]int)

	for _, rec := range items {
		switch strings.ToUpper(rec.Verdict) {
		case "PASS":
			row.PassCount++
		case "FAIL":
			row.FailCount++
		}
		if rec.HasThinking {
			row.ThinkingCount++
		}
		thinkVals = append(thinkVals, float64(rec.TotalThinkingChars))
		sumThink += float64(rec.TotalThinkingChars)
		sumTurns += float64(rec.NumTurns)
		sumTools += float64(rec.NumToolCalls)
		sumTokens += float64(rec.TotalTokens)
		sumScore += rec.SignalScore
		if rec.ServedModelTag != "" {
			modelsSet[rec.ServedModelTag] = true
		}
		if rec.ScenarioID != "" {
			scenariosSet[rec.ScenarioID] = true
		}
		if rec.RunID != "" {
			runsSet[rec.RunID] = true
		}
		for _, br := range rec.Breaches {
			breachCounts[string(br.Type)]++
		}
	}

	n := float64(len(items))
	if judged := row.PassCount + row.FailCount; judged > 0 {
		row.PassRate = round2(float64(row.PassCount) * 100.0 / float64(judged))
	}
	row.ThinkingRate = round2(float64(row.ThinkingCount) * 100.0 / n)
	row.AvgThinkingChars = round2(sumThink / n)
	row.MedianThinkingChars = round2(percentile(thinkVals, 50))
	row.P95ThinkingChars = round2(percentile(thinkVals, 95))
	row.AvgTurns = round2(sumTurns / n)
	row.AvgToolCalls = round2(sumTools / n)
	row.AvgTokens = round2(sumTokens / n)
	row.AvgScore = round2(sumScore / n)
	row.DistinctModels = len(modelsSet)
	row.DistinctScenarios = len(scenariosSet)
	row.DistinctRuns = len(runsSet)
	row.TopBreaches = topFacetCounts(breachCounts, 3)
	return row
}

// SortGroupRows stably sorts group rows by one or more SortKeys with
// deterministic tie-breaking on group key values.
func SortGroupRows(rows []QueryGroupRow, keys []SortKey) {
	if len(rows) < 2 {
		return
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := &rows[i], &rows[j]
		for _, k := range keys {
			c := compareGroupRowsByField(a, b, k.Field)
			if c != 0 {
				if k.Direction == SortDesc {
					return c > 0
				}
				return c < 0
			}
		}
		return formatGroupBucketKey(a.Keys) < formatGroupBucketKey(b.Keys)
	})
}

func compareGroupRowsByField(a, b *QueryGroupRow, field QuerySortField) int {
	switch field {
	case SortFieldCount:
		return cmp.Compare(a.Count, b.Count)
	case SortFieldPassCount:
		return cmp.Compare(a.PassCount, b.PassCount)
	case SortFieldFailCount:
		return cmp.Compare(a.FailCount, b.FailCount)
	case SortFieldPassRate:
		return cmp.Compare(a.PassRate, b.PassRate)
	case SortFieldThinkingRate:
		return cmp.Compare(a.ThinkingRate, b.ThinkingRate)
	case SortFieldAvgThinkingChars:
		return cmp.Compare(a.AvgThinkingChars, b.AvgThinkingChars)
	case SortFieldMedianThinking:
		return cmp.Compare(a.MedianThinkingChars, b.MedianThinkingChars)
	case SortFieldP95Thinking:
		return cmp.Compare(a.P95ThinkingChars, b.P95ThinkingChars)
	case SortFieldAvgTurns:
		return cmp.Compare(a.AvgTurns, b.AvgTurns)
	case SortFieldAvgToolCalls:
		return cmp.Compare(a.AvgToolCalls, b.AvgToolCalls)
	case SortFieldAvgTokens:
		return cmp.Compare(a.AvgTokens, b.AvgTokens)
	case SortFieldAvgScore:
		return cmp.Compare(a.AvgScore, b.AvgScore)
	case SortFieldDistinctModels:
		return cmp.Compare(a.DistinctModels, b.DistinctModels)
	case SortFieldDistinctScenario:
		return cmp.Compare(a.DistinctScenarios, b.DistinctScenarios)
	default:
		return cmp.Compare(groupKeyLookup(a.Keys, QueryGroupField(field)), groupKeyLookup(b.Keys, QueryGroupField(field)))
	}
}

func groupKeyLookup(kvs []QueryGroupKeyValue, field QueryGroupField) string {
	for _, kv := range kvs {
		if kv.Field == field {
			return kv.Value
		}
	}
	return ""
}

func recordDimensionValue(rec *QueryTraceRecord, field QueryGroupField) string {
	switch field {
	case GroupFieldScenario:
		return rec.ScenarioID
	case GroupFieldCategory:
		return rec.ScenarioCategory
	case GroupFieldModel:
		return rec.ServedModelTag
	case GroupFieldJudge:
		return rec.JudgeModelTag
	case GroupFieldRole:
		return rec.DesignatedRole
	case GroupFieldPersona:
		return rec.PersonaID
	case GroupFieldRun:
		return rec.RunID
	case GroupFieldCampaign:
		return rec.CampaignID
	case GroupFieldVerdict:
		return rec.Verdict
	case GroupFieldLifecycle:
		return rec.LifecycleStatus
	case GroupFieldOutcome:
		return rec.TrajectoryOutcome
	case GroupFieldTerminal:
		return rec.TerminalClassification
	case GroupFieldSchema:
		return rec.SchemaVersion
	case GroupFieldArchived:
		return strconv.FormatBool(rec.Archived)
	case GroupFieldBreachType:
		if len(rec.BreachTypes) == 0 {
			return "(none)"
		}
		return strings.Join(rec.BreachTypes, ";")
	default:
		return ""
	}
}

func percentile(vals []float64, p float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := make([]float64, len(vals))
	copy(cp, vals)
	sort.Float64s(cp)
	if len(cp) == 1 {
		return cp[0]
	}
	rank := (p / 100.0) * float64(len(cp)-1)
	lo := int(math.Floor(rank))
	hi := int(math.Ceil(rank))
	if lo == hi {
		return cp[lo]
	}
	frac := rank - float64(lo)
	return cp[lo] + frac*(cp[hi]-cp[lo])
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func topFacetCounts(counts map[string]int, limit int) []QueryFacetCount {
	if len(counts) == 0 {
		return nil
	}
	out := make([]QueryFacetCount, 0, len(counts))
	for k, c := range counts {
		out = append(out, QueryFacetCount{Key: k, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Key < out[j].Key
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

type queryScanStats struct {
	ActiveRunsScanned   int
	ArchivedRunsScanned int
	TotalTracesScanned  int
	TotalMatched        int
	TotalAfterDedup     int
	ParseErrors         int
	RunErrors           int
}

// BuildQuerySummary computes the rich dataset summary over the final selected records.
func BuildQuerySummary(selected []QueryTraceRecord, stats queryScanStats) QuerySummary {
	summary := QuerySummary{
		ActiveRunsScanned:   stats.ActiveRunsScanned,
		ArchivedRunsScanned: stats.ArchivedRunsScanned,
		TotalTracesScanned:  stats.TotalTracesScanned,
		TotalMatched:        stats.TotalMatched,
		TotalAfterDedup:     stats.TotalAfterDedup,
		TotalSelected:       len(selected),
		ParseErrors:         stats.ParseErrors,
		RunErrors:           stats.RunErrors,
	}
	if len(selected) == 0 {
		return summary
	}

	modelsSet := make(map[string]int)
	scenariosMap := make(map[string][]QueryTraceRecord)
	runsSet := make(map[string]bool)
	breachCounts := make(map[string]int)
	msgCounts := make(map[string]int)

	for _, rec := range selected {
		if rec.HasThinking {
			summary.WithThinking++
		}
		if rec.HasJudge && rec.AllJudgmentsMet {
			summary.WithJudgePass++
		}
		if rec.ServedModelTag != "" {
			modelsSet[rec.ServedModelTag]++
		}
		scenariosMap[rec.ScenarioID] = append(scenariosMap[rec.ScenarioID], rec)
		runsSet[rec.RunID] = true
		for _, br := range rec.Breaches {
			breachCounts[string(br.Type)]++
		}
		if rec.NumMessages > 0 {
			msgCounts[strconv.Itoa(rec.NumMessages)]++
		}
	}

	n := float64(len(selected))
	summary.WithThinkingRate = round2(float64(summary.WithThinking) * 100.0 / n)
	summary.WithJudgePassRate = round2(float64(summary.WithJudgePass) * 100.0 / n)
	summary.DistinctModels = len(modelsSet)
	summary.DistinctScenarios = len(scenariosMap)
	summary.DistinctRuns = len(runsSet)
	summary.TopModels = topFacetCounts(modelsSet, 15)
	summary.ByBreachType = topFacetCounts(breachCounts, 0)
	summary.ByMessageCount = topFacetCounts(msgCounts, 0)

	byScenario := make([]QueryScenarioBreakdown, 0, len(scenariosMap))
	for sc, list := range scenariosMap {
		scModels := make(map[string]bool)
		scBreaches := make(map[string]int)
		thinkCnt := 0
		for _, rec := range list {
			if rec.HasThinking {
				thinkCnt++
			}
			if rec.ServedModelTag != "" {
				scModels[rec.ServedModelTag] = true
			}
			for _, br := range rec.Breaches {
				scBreaches[string(br.Type)]++
			}
		}
		byScenario = append(byScenario, QueryScenarioBreakdown{
			ScenarioID:     sc,
			Count:          len(list),
			ThinkingCount:  thinkCnt,
			DistinctModels: len(scModels),
			TopBreaches:    topFacetCounts(scBreaches, 3),
		})
	}
	sort.Slice(byScenario, func(i, j int) bool {
		if byScenario[i].Count != byScenario[j].Count {
			return byScenario[i].Count > byScenario[j].Count
		}
		return byScenario[i].ScenarioID < byScenario[j].ScenarioID
	})
	summary.ByScenario = byScenario
	return summary
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

// outerOnlyQueryFlags lists flags that configure the combined query execution
// or output rendering and therefore cannot be set inside a --union clause.
var outerOnlyQueryFlags = map[string]bool{
	"union":                     true,
	"format":                    true,
	"columns":                   true,
	"output-dir":                true,
	"group-by":                  true,
	"progress":                  true,
	"concurrency":               true,
	"strict":                    true,
	"strip-system-instructions": true,
	"alt-system":                true,
	"conversation-format":       true,
	"sanitize-workspace-paths":  true,
	"thinking-hygiene":          true,
	"allow-thinking-divergence": true,
	"require-both-think":        true,
}

// outerBranchTriggerFlags lists flags that turn the outer command's own
// filter/preset selection into Branch 1 when combined with --union.
var outerBranchTriggerFlags = map[string]bool{
	"preset":                true,
	"run":                   true,
	"campaign":              true,
	"consensus":             true,
	"missions":              true,
	"exclude-missions":      true,
	"scenario":              true,
	"category":              true,
	"model":                 true,
	"judge":                 true,
	"role":                  true,
	"persona":               true,
	"schema":                true,
	"lifecycle":             true,
	"verdict":               true,
	"outcome":               true,
	"exclude-terminal":      true,
	"grade":                 true,
	"judge-pass":            true,
	"has-judge":             true,
	"has-thinking":          true,
	"min-thinking-chars":    true,
	"max-thinking-chars":    true,
	"min-final-chars":       true,
	"tool":                  true,
	"forbidden-tool-called": true,
	"denied-tool-called":    true,
	"breach":                true,
	"zero-breach":           true,
	"no-tool-errors":        true,
	"since":                 true,
	"until":                 true,
	"dedup":                 true,
	"stratify":              true,
	"per-group-cap":         true,
	"fill-scenario":         true,
	"fill-cap":              true,
}

func buildUnionQueryOptionsFromFlags(
	cmd *cobra.Command,
	flags *queryCLIFlags,
) (evaluation.QueryUnionOptions, queryFormat, []queryColumn, error) {
	fmtMode, err := parseQueryFormat(flags.format)
	if err != nil {
		return evaluation.QueryUnionOptions{}, "", nil, err
	}

	groupBy, err := evaluation.ParseGroupBySpec(flags.groupBySpec)
	if err != nil {
		return evaluation.QueryUnionOptions{}, "", nil, err
	}

	altSystem, err := readQueryAltSystem(flags.altSystem)
	if err != nil {
		return evaluation.QueryUnionOptions{}, "", nil, err
	}
	if len(groupBy) > 0 && (fmtMode == queryFormatConversations || fmtMode == queryFormatSMPO) {
		return evaluation.QueryUnionOptions{}, "", nil, fmt.Errorf("evaluation: query: --format %s cannot be combined with --group-by: %w", fmtMode, constants.ErrEvaluationFlagsInvalid)
	}

	columns, err := resolveQueryColumns(flags.columnsSpec)
	if err != nil {
		return evaluation.QueryUnionOptions{}, "", nil, err
	}

	outerHasBranch := hasOuterBranchFilterFlags(cmd.Flags())
	if !outerHasBranch && len(flags.unions) < 2 {
		return evaluation.QueryUnionOptions{}, "", nil, fmt.Errorf(
			"evaluation: query --union requires at least two --union clauses (or set Branch 1 filter/preset flags on the command alongside --union): %w",
			constants.ErrEvaluationFlagsInvalid,
		)
	}

	if fmtMode == queryFormatSMPO && !cmd.Flags().Changed("conversation-format") {
		flags.conversationFormat = string(evaluation.ConversationFormatStructured)
	}

	unionOpts := evaluation.QueryUnionOptions{
		ExcludeSuites: flags.excludeSuites,
		GroupBy:       groupBy,
		SMPO: evaluation.CuratedSMPOOptions{
			ChosenModels:            flags.chosenModels,
			RejectedModels:          flags.rejectedModels,
			MaxPairsPerScenario:     flags.maxPairsPerScenario,
			MaxChosenThinkChars:     flags.maxChosenThinkingChars,
			ThinkingHygiene:         flags.thinkingHygiene,
			AllowThinkingDivergence: flags.allowThinkingDivergence,
			RequireBothThink:        flags.requireBothThink,
			MaxPairs:                flags.smpoLimit,
		},
		ConversationFormat:      evaluation.ConversationFormat(flags.conversationFormat),
		SanitizeWorkspacePaths:  flags.sanitizeWorkspacePaths,
		StripSystemInstructions: flags.stripSystem,
		SystemInstructions:      altSystem,
		StrictTraceDecode:       flags.strict,
		Concurrency:             flags.concurrency,
	}

	if len(groupBy) == 0 && (fmtMode == queryFormatConversations || fmtMode == queryFormatSMPO || flags.outputDir != "") {
		unionOpts.IncludeConversation = true
	}
	if len(groupBy) == 0 && fmtMode == queryFormatSMPO {
		unionOpts.IncludeSMPO = true
	}

	if outerHasBranch {
		branchFlags := *flags
		// Group-by always applies to the unioned output, never inside Branch 1.
		branchFlags.groupBySpec = ""
		if len(groupBy) > 0 {
			// When grouping the union, outer --sort/--limit/--offset apply to groups.
			branchFlags.sortSpec = ""
			branchFlags.limit = 0
			branchFlags.offset = 0
		}
		branchOpts, err := buildSingleQueryOptions(cmd.Flags(), &branchFlags, altSystem, len(groupBy) > 0)
		if err != nil {
			return evaluation.QueryUnionOptions{}, "", nil, fmt.Errorf("evaluation: query union branch 1 (outer flags): %w", err)
		}
		unionOpts.Branches = append(unionOpts.Branches, evaluation.QueryUnionBranch{
			Query:   formatOuterBranchQuery(cmd.Flags()),
			Options: branchOpts,
		})
		if len(groupBy) > 0 {
			sortKeys, err := evaluation.ParseSortSpec(flags.sortSpec, true)
			if err != nil {
				return evaluation.QueryUnionOptions{}, "", nil, err
			}
			unionOpts.Sort = sortKeys
			unionOpts.Limit = flags.limit
			unionOpts.Offset = flags.offset
		}
	} else {
		sortKeys, err := evaluation.ParseSortSpec(flags.sortSpec, len(groupBy) > 0)
		if err != nil {
			return evaluation.QueryUnionOptions{}, "", nil, err
		}
		unionOpts.Sort = sortKeys
		unionOpts.Limit = flags.limit
		unionOpts.Offset = flags.offset
	}

	for idx, rawClause := range flags.unions {
		branchNum := len(unionOpts.Branches) + 1
		branchOpts, err := parseUnionBranchClause(rawClause, cmd.Flags(), flags, altSystem)
		if err != nil {
			return evaluation.QueryUnionOptions{}, "", nil, fmt.Errorf("evaluation: query --union #%d (branch %d): %w", idx+1, branchNum, err)
		}
		unionOpts.Branches = append(unionOpts.Branches, evaluation.QueryUnionBranch{
			Query:   strings.TrimSpace(rawClause),
			Options: branchOpts,
		})
	}

	if err := evaluation.ValidateQueryUnionOptions(unionOpts); err != nil {
		return evaluation.QueryUnionOptions{}, "", nil, err
	}
	return unionOpts, fmtMode, columns, nil
}

func hasOuterBranchFilterFlags(fs *pflag.FlagSet) bool {
	for name := range outerBranchTriggerFlags {
		if fs.Changed(name) {
			return true
		}
	}
	return false
}

func formatOuterBranchQuery(fs *pflag.FlagSet) string {
	var parts []string
	fs.Visit(func(f *pflag.Flag) {
		if outerOnlyQueryFlags[f.Name] {
			return
		}
		if f.Value.Type() == "bool" && f.Value.String() == "true" {
			parts = append(parts, "--"+f.Name)
			return
		}
		parts = append(parts, fmt.Sprintf("--%s=%s", f.Name, f.Value.String()))
	})
	return strings.Join(parts, " ")
}

func parseUnionBranchClause(raw string, outerFS *pflag.FlagSet, outer *queryCLIFlags, altSystem string) (evaluation.QueryOptions, error) {
	args, err := splitQueryArgs(raw)
	if err != nil {
		return evaluation.QueryOptions{}, err
	}
	if len(args) == 0 {
		return evaluation.QueryOptions{}, fmt.Errorf("empty --union clause: %w", constants.ErrEvaluationFlagsInvalid)
	}

	var bFlags queryCLIFlags
	fs := pflag.NewFlagSet("union", pflag.ContinueOnError)
	registerQueryFlags(fs, &bFlags)
	if err := fs.Parse(args); err != nil {
		return evaluation.QueryOptions{}, fmt.Errorf("parse flags: %w: %w", err, constants.ErrEvaluationFlagsInvalid)
	}
	if fs.NArg() > 0 {
		return evaluation.QueryOptions{}, fmt.Errorf("unexpected positional arguments %q: %w", strings.Join(fs.Args(), " "), constants.ErrEvaluationFlagsInvalid)
	}

	for name := range outerOnlyQueryFlags {
		if fs.Changed(name) {
			return evaluation.QueryOptions{}, fmt.Errorf("--%s must be set on the outer command, not inside --union: %w", name, constants.ErrEvaluationFlagsInvalid)
		}
	}

	// Inherit outer scope and materialization defaults unless the branch
	// explicitly set its own archive scope.
	if !fs.Changed("archived") && !fs.Changed("archived-only") {
		bFlags.archived = outer.archived
		bFlags.archivedOnly = outer.archivedOnly
	}
	// An outer --clean-conversation is a shared export gate, not a Branch 1
	// filter: every branch inherits it unless the branch sets its own. It is
	// set through the branch flag set so a branch preset sees it as explicit.
	if outerFS.Changed("clean-conversation") && !fs.Changed("clean-conversation") {
		if err := fs.Set("clean-conversation", strconv.FormatBool(outer.cleanConversation)); err != nil {
			return evaluation.QueryOptions{}, fmt.Errorf("inherit --clean-conversation: %w: %w", err, constants.ErrEvaluationFlagsInvalid)
		}
	}
	bFlags.stripSystem = outer.stripSystem
	bFlags.conversationFormat = outer.conversationFormat
	bFlags.sanitizeWorkspacePaths = outer.sanitizeWorkspacePaths
	bFlags.strict = outer.strict

	return buildSingleQueryOptions(fs, &bFlags, altSystem, false)
}

// splitQueryArgs tokenizes a shell-style flag expression (used by --union)
// supporting whitespace separation, single quotes, double quotes, and backslash
// escapes. Unterminated quotes or trailing escapes return ErrEvaluationFlagsInvalid.
func splitQueryArgs(raw string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inToken := false
	inSingle := false
	inDouble := false
	escaped := false

	for _, r := range raw {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			inToken = true
			continue
		}
		if inSingle {
			if r == '\'' {
				inSingle = false
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if inDouble {
			switch r {
			case '\\':
				escaped = true
			case '"':
				inDouble = false
			default:
				cur.WriteRune(r)
			}
			continue
		}
		switch {
		case unicode.IsSpace(r):
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		case r == '\'':
			inSingle = true
			inToken = true
		case r == '"':
			inDouble = true
			inToken = true
		case r == '\\':
			escaped = true
			inToken = true
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}

	if escaped {
		return nil, fmt.Errorf("dangling backslash escape in %q: %w", raw, constants.ErrEvaluationFlagsInvalid)
	}
	if inSingle || inDouble {
		return nil, fmt.Errorf("unterminated quote in %q: %w", raw, constants.ErrEvaluationFlagsInvalid)
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}

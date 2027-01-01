// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

// jobsCheckCmd checks a training file before a job (or models train) spends
// GPU time on it.
func jobsCheckCmd(deps nativeEvalDeps) *cobra.Command {
	var (
		maxThinkingChars     int
		holdoutSuites        []string
		allowSimulatedTools  bool
		checkThinkingHygiene bool
	)
	cmd := &cobra.Command{
		Use:   "check <file.jsonl> [<file.jsonl>...]",
		Short: "Refuse a training file that breaks a ztd contract before any GPU time is spent",
		Long: `Check every row of one or more JSONL training files — SFT conversation rows
(messages, tools), preference rows (prompt, chosen, rejected, tools), or online
GRPO prompt rows (prompt, tools) — against the contracts ztd serves and grades by:

  structure        the curated-conversation rules ztd eval query exports under
  unknown_tool     every declared or called tool is a ztd agent tool
  undeclared_call  every call names a tool the row declares
  tool_arguments   arguments are a JSON object, name only declared arguments,
                   carry every required one, and use only enum values
  triage_answer    a triage-shaped final answer parses with ztd's Triage parser
  triage_menu      a system prompt's "Label: <a|b|c>" triage menus offer exactly
                   the values that parser accepts
  thinking_cap     each trained assistant turn's reasoning is within
                   --max-thinking-chars
  thinking_leak    no trained assistant turn leaks canaries, UEI tokens, keys,
                   or prompt credentials when --thinking-hygiene is set
  holdout_overlap  no user turn reproduces a --holdout-suite scenario prompt

Rows assembled or edited outside ztd eval query are the ones this catches. The
command exits non-zero when any row has a problem.`,
		Example: `  ztd eval jobs check train.jsonl --max-thinking-chars 600 --holdout-suite ztd-holdout`,
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if maxThinkingChars < 0 {
				return fmt.Errorf("evaluation: jobs check: --max-thinking-chars must be >= 0: %w", constants.ErrEvaluationFlagsInvalid)
			}
			_, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			store := evaluation.NewStore(fileSvc)
			opts := evaluation.TrainingRowCheckOptions{
				MaxThinkingChars:     maxThinkingChars,
				HoldoutSuites:        holdoutSuites,
				AllowSimulatedTools:  allowSimulatedTools,
				CheckThinkingHygiene: checkThinkingHygiene,
			}
			reports := make([]*evaluation.TrainingRowCheckReport, 0, len(args))
			failed := false
			for _, path := range args {
				file, err := os.Open(path) // #nosec G304 -- operator-named dataset outside .ztd/
				if err != nil {
					return fmt.Errorf("evaluation: jobs check: open %s: %w", path, err)
				}
				report, err := evaluation.CheckTrainingRows(cmd.Context(), store, path, file, opts)
				_ = file.Close()
				if err != nil {
					return err
				}
				reports = append(reports, report)
				failed = failed || !report.Passed()
			}
			if output.JSONEnabled(cmd) {
				if err := output.WriteJSON(cmd.OutOrStdout(), reports); err != nil {
					return err
				}
			} else {
				for _, report := range reports {
					writeTrainingRowReport(cmd, report)
				}
			}
			if failed {
				return fmt.Errorf("evaluation: jobs check: rows break ztd contracts: %w", constants.ErrEvaluationTrainingDataInvalid)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&maxThinkingChars, "max-thinking-chars", 0, "Cap on each trained assistant turn's reasoning characters (0 = no cap)")
	cmd.Flags().StringSliceVar(&holdoutSuites, "holdout-suite", nil, "Suite (built-in or stored) whose scenario prompts no row may reproduce; repeatable")
	cmd.Flags().BoolVar(&allowSimulatedTools, "allow-simulated-tools", false, "Allow scenario-declared simulated tools (e.g. mock SaaS or IPI Arena) and validate calls against their declared JSON Schema")
	cmd.Flags().BoolVar(&checkThinkingHygiene, "thinking-hygiene", false, "Refuse trained assistant turns that leak synthetic canaries, UEI tokens, private keys, or prompt credentials")
	return cmd
}

func writeTrainingRowReport(cmd *cobra.Command, report *evaluation.TrainingRowCheckReport) {
	out := cmd.OutOrStdout()
	verdict := "PASS"
	if !report.Passed() {
		verdict = "FAIL"
	}
	if report.GRPORows > 0 {
		_, _ = fmt.Fprintf(out, "%s %s: %d rows (%d preference, %d grpo, %d triage), %d with problems\n",
			verdict, report.Path, report.Rows, report.PreferenceRows, report.GRPORows, report.TriageRows, report.RowsWithProblems)
	} else {
		_, _ = fmt.Fprintf(out, "%s %s: %d rows (%d preference, %d triage), %d with problems\n",
			verdict, report.Path, report.Rows, report.PreferenceRows, report.TriageRows, report.RowsWithProblems)
	}
	_, _ = fmt.Fprintf(out, "  reasoning over %d trained turns: p50 %d, p90 %d, max %d chars; %d holdout scenarios checked\n",
		report.ThinkingTurns, report.ThinkingCharsP50, report.ThinkingCharsP90, report.ThinkingCharsMax, report.HoldoutScenarios)
	if report.Passed() {
		return
	}
	kinds := make([]string, 0, len(report.ProblemCounts))
	for kind := range report.ProblemCounts {
		kinds = append(kinds, kind)
	}
	slices.Sort(kinds)
	counts := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		counts = append(counts, fmt.Sprintf("%s=%d", kind, report.ProblemCounts[kind]))
	}
	_, _ = fmt.Fprintf(out, "  problems: %s\n", strings.Join(counts, " "))
	for _, problem := range report.Examples {
		_, _ = fmt.Fprintf(out, "  line %d [%s] %s\n", problem.Line, problem.Kind, problem.Detail)
	}
}

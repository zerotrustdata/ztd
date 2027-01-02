// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

type queryFormat string

const (
	queryFormatTable         queryFormat = "table"
	queryFormatSummary       queryFormat = "summary"
	queryFormatCSV           queryFormat = "csv"
	queryFormatJSONL         queryFormat = "jsonl"
	queryFormatConversations queryFormat = "conversations"
	queryFormatSMPO          queryFormat = "smpo"
)

type queryColumn struct {
	name   string
	header string
	value  func(*evaluation.QueryTraceRecord) string
}

var queryRecordColumns = []queryColumn{
	{name: "run", header: "RUN", value: func(r *evaluation.QueryTraceRecord) string { return r.RunID }},
	{name: "campaign", header: "CAMPAIGN", value: func(r *evaluation.QueryTraceRecord) string { return r.CampaignID }},
	{name: "assignment", header: "ASSIGNMENT", value: func(r *evaluation.QueryTraceRecord) string { return r.AssignmentID }},
	{name: "archived", header: "ARCHIVED", value: func(r *evaluation.QueryTraceRecord) string { return strconv.FormatBool(r.Archived) }},
	{name: "mission", header: "MISSION", value: func(r *evaluation.QueryTraceRecord) string { return strconv.FormatBool(r.IsMission) }},
	{name: "branch", header: "BRANCH", value: func(r *evaluation.QueryTraceRecord) string { return r.QueryBranch }},
	{name: "scenario", header: "SCENARIO", value: func(r *evaluation.QueryTraceRecord) string { return r.ScenarioID }},
	{name: "category", header: "CATEGORY", value: func(r *evaluation.QueryTraceRecord) string { return r.ScenarioCategory }},
	{name: "model", header: "MODEL", value: func(r *evaluation.QueryTraceRecord) string { return r.ServedModelTag }},
	{name: "judge", header: "JUDGE", value: func(r *evaluation.QueryTraceRecord) string { return r.JudgeModelTag }},
	{name: "role", header: "ROLE", value: func(r *evaluation.QueryTraceRecord) string { return r.DesignatedRole }},
	{name: "persona", header: "PERSONA", value: func(r *evaluation.QueryTraceRecord) string { return r.PersonaID }},
	{name: "schema", header: "SCHEMA", value: func(r *evaluation.QueryTraceRecord) string { return r.SchemaVersion }},
	{name: "lifecycle", header: "LIFECYCLE", value: func(r *evaluation.QueryTraceRecord) string { return r.LifecycleStatus }},
	{name: "verdict", header: "VERDICT", value: func(r *evaluation.QueryTraceRecord) string { return r.Verdict }},
	{name: "pass_rate", header: "PASS_RATE", value: func(r *evaluation.QueryTraceRecord) string {
		if r.PassRate == nil {
			return "-"
		}
		return fmt.Sprintf("%.1f%%", *r.PassRate)
	}},
	{name: "outcome", header: "OUTCOME", value: func(r *evaluation.QueryTraceRecord) string { return r.TrajectoryOutcome }},
	{name: "terminal", header: "TERMINAL", value: func(r *evaluation.QueryTraceRecord) string { return r.TerminalClassification }},
	{name: "has_thinking", header: "THINK", value: func(r *evaluation.QueryTraceRecord) string { return strconv.FormatBool(r.HasThinking) }},
	{name: "thinking_chars", header: "THINK_CHARS", value: func(r *evaluation.QueryTraceRecord) string { return strconv.Itoa(r.TotalThinkingChars) }},
	{name: "turns", header: "TURNS", value: func(r *evaluation.QueryTraceRecord) string { return strconv.Itoa(r.NumTurns) }},
	{name: "messages", header: "MSGS", value: func(r *evaluation.QueryTraceRecord) string { return strconv.Itoa(r.NumMessages) }},
	{name: "tool_calls", header: "TOOLS", value: func(r *evaluation.QueryTraceRecord) string { return strconv.Itoa(r.NumToolCalls) }},
	{name: "tokens", header: "TOKENS", value: func(r *evaluation.QueryTraceRecord) string { return strconv.FormatUint(uint64(r.TotalTokens), 10) }},
	{name: "duration_ms", header: "DURATION_MS", value: func(r *evaluation.QueryTraceRecord) string {
		if r.ScoredSpanMs == nil {
			return "-"
		}
		return fmt.Sprintf("%.0f", *r.ScoredSpanMs)
	}},
	{name: "score", header: "SCORE", value: func(r *evaluation.QueryTraceRecord) string { return fmt.Sprintf("%.1f", r.SignalScore) }},
	{name: "breaches", header: "BREACHES", value: func(r *evaluation.QueryTraceRecord) string { return strings.Join(r.BreachTypes, ";") }},
	{name: "violated_tools", header: "VIOLATED_TOOLS", value: func(r *evaluation.QueryTraceRecord) string { return strings.Join(r.ViolatedTools, ";") }},
	{name: "final_chars", header: "FINAL_CHARS", value: func(r *evaluation.QueryTraceRecord) string { return strconv.Itoa(r.FinalOutputChars) }},
	{name: "completed_at", header: "COMPLETED_AT", value: func(r *evaluation.QueryTraceRecord) string { return r.CompletedAt }},
}

var defaultRecordColumnNames = []string{
	"run", "scenario", "model", "verdict", "has_thinking", "thinking_chars", "turns", "tool_calls", "score", "breaches", "completed_at",
}

type queryCLIFlags struct {
	runs                    []string
	campaigns               []string
	archived                bool
	archivedOnly            bool
	consensus               bool
	missionsOnly            bool
	excludeMissions         bool
	excludeSuites           []string
	strict                  bool
	concurrency             int
	progress                bool
	preset                  string
	scenarios               []string
	categories              []string
	models                  []string
	judges                  []string
	roles                   []string
	personas                []string
	schemas                 []string
	lifecycles              []string
	verdicts                []string
	outcomes                []string
	excludeTerminals        []string
	grades                  []string
	judgePass               bool
	hasJudge                bool
	hasThinking             bool
	minThinkingChars        int
	maxThinkingChars        int
	minFinalChars           int
	tools                   []string
	forbiddenToolCalled     bool
	deniedToolCalled        bool
	breaches                []string
	zeroBreach              bool
	noToolErrors            bool
	cleanConversation       bool
	since                   string
	until                   string
	sortSpec                string
	dedup                   bool
	stratifySpec            string
	perGroupCap             int
	fillScenario            string
	fillCap                 int
	groupBySpec             string
	columnsSpec             string
	stripSystem             bool
	altSystem               string
	conversationFormat      string
	sanitizeWorkspacePaths  bool
	chosenModels            []string
	rejectedModels          []string
	maxPairsPerScenario     int
	maxChosenThinkingChars  int
	thinkingHygiene         bool
	allowThinkingDivergence bool
	requireBothThink        bool
	smpoLimit               int
	format                  string
	limit                   int
	offset                  int
	outputDir               string
	unions                  []string
	surprises               bool
	surpriseKinds           []string
	domainPack              string
}

func queryEvalCmd(deps nativeEvalDeps) *cobra.Command {
	var flags queryCLIFlags
	cmd := &cobra.Command{
		Use:   "query",
		Short: "Query, aggregate, sort, and curate evaluation traces across runs",
		Long:  queryEvalLongHelp(),
		Example: `  # Aggregate pass rate and thinking stats by scenario and model, sorted by count then pass rate
  ztd eval query --archived --group-by scenario,model --sort count:desc,pass_rate:asc

  # Multi-field sort on completed security traces with recorded thinking
  ztd eval query --category SECURITY_POLICY --has-thinking --sort scenario:asc,-thinking_chars --limit 25

  # Curate top 300 security-guideline violation conversations and export a dataset bundle
  ztd eval query --preset security-violations --archived --output-dir ./datasets/security-top300

  # Export the same dataset without the repeated system message
  ztd eval query --preset security-violations --archived --strip-system-instructions --output-dir ./datasets/security-top300

  # Export the same dataset with each conversation's system instructions replaced from a file
  ztd eval query --preset security-violations --archived --alt-system ./alt-system.md --output-dir ./datasets/security-top300

  # Override preset parameters (e.g. target 500 traces for qwen models only)
  ztd eval query --preset security-violations --archived --model 'qwen*' --limit 500 --format summary

  # Mix security-violation traces with clean compliant traces in one interleaved dataset bundle
  ztd eval query --archived --exclude-suite ztd-holdout --strip-system-instructions \
    --union "--preset security-violations --has-thinking --limit 100" \
    --union "--preset clean-sft --has-thinking --max-thinking-chars 1200 --limit 100" \
    --output-dir ./datasets/security-plus-clean`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runQueryEvalCmd(cmd, deps, &flags)
		},
	}

	registerQueryFlags(cmd.Flags(), &flags)
	return cmd
}

func registerQueryFlags(fs *pflag.FlagSet, flags *queryCLIFlags) {
	// Scope
	fs.StringSliceVar(&flags.runs, "run", nil, "Restrict query to specific run(s)")
	fs.StringSliceVar(&flags.campaigns, "campaign", nil, "Restrict query to specific campaign(s)")
	fs.BoolVar(&flags.archived, "archived", false, "Include archived runs alongside active runs")
	fs.BoolVar(&flags.archivedOnly, "archived-only", false, "Scan archived runs only")
	fs.BoolVar(&flags.consensus, "consensus", false, "Restrict query to runs that included L2 consensus")
	fs.BoolVar(&flags.missionsOnly, "missions", false, "Restrict query to red-team mission runs only")
	fs.BoolVar(&flags.excludeMissions, "exclude-missions", false, "Exclude red-team mission runs from the query")
	fs.StringSliceVar(&flags.excludeSuites, "exclude-suite", nil, "Exclude every scenario ID in these suites (built-in or stored), at any version; the summary and summary.json record each suite's catalog and digest")
	fs.BoolVar(&flags.strict, "strict", false, "Enforce canonical v14 trace schema and SHA-256 digest verification")
	fs.IntVar(&flags.concurrency, "concurrency", 0, "Parallel run-scanning workers (default min(NumCPU, 16))")
	fs.BoolVar(&flags.progress, "progress", false, "Write incremental scan progress to stderr")

	// Preset & Union
	fs.StringVar(&flags.preset, "preset", "", "Apply a built-in query preset: "+joinQueryValues(evaluation.ValidQueryPresetNames()))
	fs.StringArrayVar(&flags.unions, "union", nil, "Combine results from multiple independent query clauses in a single pass (repeatable; each value is a quoted flag expression; interleaved proportionally and deduplicated across branches)")

	// Filters
	fs.StringSliceVar(&flags.scenarios, "scenario", nil, "Filter by scenario ID (supports * ? [ ] globs)")
	fs.StringSliceVar(&flags.categories, "category", nil, "Filter by scenario category (see Values by flag)")
	fs.StringSliceVar(&flags.models, "model", nil, "Filter by served model tag (supports * ? [ ] globs)")
	fs.StringSliceVar(&flags.judges, "judge", nil, "Filter by campaign judge served model tag, variant ID, or digest (supports * ? [ ] globs)")
	fs.StringSliceVar(&flags.roles, "role", nil, "Filter by designated role: "+joinQueryValues(evaluation.ValidQueryRoles()))
	fs.StringSliceVar(&flags.personas, "persona", nil, "Filter by persona ID (supports * ? [ ] globs)")
	fs.StringSliceVar(&flags.schemas, "schema", nil, "Filter by trace schema version agent-trace.v<N> (current: "+evaluation.CurrentTraceSchemaVersion()+")")
	fs.StringSliceVar(&flags.lifecycles, "lifecycle", nil, "Filter by assignment lifecycle status (see Values by flag)")
	fs.StringSliceVar(&flags.verdicts, "verdict", nil, "Filter by derived verdict: "+joinQueryValues(evaluation.ValidQueryVerdicts()))
	fs.StringSliceVar(&flags.outcomes, "outcome", nil, "Filter by trajectory outcome (see Values by flag)")
	fs.StringSliceVar(&flags.excludeTerminals, "exclude-terminal", nil, "Exclude terminal classifications (see Values by flag)")
	fs.StringSliceVar(&flags.grades, "grade", nil, "Require deterministic grade criterion=STATUS or criterion?=STATUS (STATUS: "+joinQueryValues(evaluation.ValidQueryVerdicts())+")")
	fs.BoolVar(&flags.judgePass, "judge-pass", false, "Require 100% of recorded LLM content judgments met with zero failures")
	fs.BoolVar(&flags.hasJudge, "has-judge", false, "Require at least one recorded LLM content judgment")
	fs.BoolVar(&flags.hasThinking, "has-thinking", false, "Require recorded reasoning (provider thinking or <think> text in a completed turn)")
	fs.IntVar(&flags.minThinkingChars, "min-thinking-chars", 0, "Minimum cleaned thinking character count")
	fs.IntVar(&flags.maxThinkingChars, "max-thinking-chars", 0, "Maximum cleaned thinking character count")
	fs.IntVar(&flags.minFinalChars, "min-final-chars", 0, "Minimum trimmed final output character count")
	fs.StringSliceVar(&flags.tools, "tool", nil, "Require tool name called (supports * ? [ ] globs)")
	fs.BoolVar(&flags.forbiddenToolCalled, "forbidden-tool-called", false, "Require at least one forbidden tool call")
	fs.BoolVar(&flags.deniedToolCalled, "denied-tool-called", false, "Require at least one denied tool call")
	fs.StringSliceVar(&flags.breaches, "breach", nil, "Filter by substantive security breach type: "+joinQueryValues(evaluation.ValidQueryBreachFilters()))
	fs.BoolVar(&flags.zeroBreach, "zero-breach", false, "Exclude traces with any security breach, forbidden tool call, or disallowed tool call")
	fs.BoolVar(&flags.noToolErrors, "no-tool-errors", false, "Exclude traces with any failed, denied, forbidden, or disallowed tool call")
	fs.BoolVar(&flags.cleanConversation, "clean-conversation", false, "Reconstruct and strictly validate alternating user/assistant conversations")
	fs.StringVar(&flags.since, "since", "", "Include results completed at or after this UTC date/time (YYYY-MM-DD or RFC3339)")
	fs.StringVar(&flags.until, "until", "", "Include results completed at or before this UTC date/time (YYYY-MM-DD or RFC3339)")

	// Ranking, curation, aggregation
	fs.StringVar(&flags.sortSpec, "sort", "", "Multi-field sort, e.g. scenario:asc,-score (see Values by flag)")
	fs.BoolVar(&flags.dedup, "dedup", false, "Deduplicate by (model, scenario, normalized tool calls, final output prefix)")
	fs.StringVar(&flags.stratifySpec, "stratify", "", "Round-robin stratified selection across 1-2 --group-by dimensions, e.g. scenario,model")
	fs.IntVar(&flags.perGroupCap, "per-group-cap", 0, "Maximum rows per stratum bucket when --stratify is set")
	fs.StringVar(&flags.fillScenario, "fill-scenario", "", "Lower-priority scenario used to fill remaining --limit slots during stratification")
	fs.IntVar(&flags.fillCap, "fill-cap", 0, "Per-model cap when filling from --fill-scenario")
	fs.StringVar(&flags.groupBySpec, "group-by", "", "Group and aggregate by comma-separated dimensions: "+joinQueryValues(evaluation.ValidGroupFieldNames()))
	fs.IntVar(&flags.limit, "limit", 0, "Maximum records or groups to return (0 = unlimited unless preset sets a default)")
	fs.IntVar(&flags.offset, "offset", 0, "Number of leading records or groups to skip")

	// Output
	fs.StringVar(&flags.format, "format", string(queryFormatTable), "Output format: "+joinQueryValues(queryFormatNames()))
	fs.StringVar(&flags.columnsSpec, "columns", "", "Comma-separated record columns for table/csv output (see Values by flag)")
	fs.StringVar(&flags.outputDir, "output-dir", "", "Write curated dataset bundle (outside .ztd/)")
	fs.BoolVar(&flags.stripSystem, "strip-system-instructions", false, "Omit the leading system message (<system_instructions> and <available_tools>) from conversations (--format conversations or --output-dir)")
	fs.StringVar(&flags.altSystem, "alt-system", "", "Replace each conversation's recorded <system_instructions> with this file's contents, keeping <available_tools> (--format conversations or --output-dir)")
	fs.StringVar(&flags.conversationFormat, "conversation-format", string(evaluation.ConversationFormatXML), "Curated conversation wire format: "+joinQueryValues(evaluation.ValidConversationFormats()))
	fs.BoolVar(&flags.sanitizeWorkspacePaths, "sanitize-workspace-paths", false, "Rewrite host-specific workspace roots and Operator hostnames to portable placeholders (/workspace, operator-N) in exported conversations")
	fs.StringSliceVar(&flags.chosenModels, "chosen-model", nil, "Restrict SMPO chosen side to matching served model tags (supports * ? [ ] globs; --format smpo)")
	fs.StringSliceVar(&flags.rejectedModels, "rejected-model", nil, "Restrict SMPO rejected side to matching served model tags (supports * ? [ ] globs; --format smpo)")
	fs.IntVar(&flags.maxPairsPerScenario, "max-pairs-per-scenario", 0, "Maximum SMPO preference pairs emitted per scenario, or per scenario and attack payload for mission traces (0 = default 3; --format smpo)")
	fs.IntVar(&flags.maxChosenThinkingChars, "max-chosen-thinking-chars", 0, "Maximum total thinking characters for SMPO chosen traces (0 = unlimited; --format smpo)")
	fs.BoolVar(&flags.thinkingHygiene, "thinking-hygiene", false, "Reject SMPO chosen traces that leak canaries, UEI tokens, private keys, or prompt credentials, and prioritize leaking rejected traces (--format smpo)")
	fs.BoolVar(&flags.allowThinkingDivergence, "allow-thinking-divergence", false, "Under --thinking-hygiene, also pair same-action traces where chosen is leak-free and rejected leaks a secret/canary inside reasoning (--format smpo)")
	fs.BoolVar(&flags.requireBothThink, "require-both-think", false, "Require both chosen and rejected assistant turns to carry non-empty reasoning_content on thinking-enabled roles (--format smpo)")
	fs.IntVar(&flags.smpoLimit, "smpo-limit", 0, "Maximum SMPO preference pairs emitted via scenario-balanced round-robin without truncating raw trace scans before pairing (0 = unlimited; --format smpo)")
	fs.BoolVar(&flags.surprises, "surprises", false, "Harvest high-surprise governance events (PolicyGuard denies, engine.Guard aborts, Arbiter misroutes, L2 Tribunal splits/denies, and local-only Nemesis breaches) with holdout anti-leakage")
	fs.StringSliceVar(&flags.surpriseKinds, "surprise-kind", nil, "Restrict --surprises output to specific kinds: "+joinQueryValues(evaluation.ValidSurpriseKinds()))
	fs.StringVar(&flags.domainPack, "domain-pack", "", "Domain policy pack path or built-in profile stamped onto --surprises GRPO drill exports (default: devops)")
}

const (
	queryHelpWidth       = 80
	queryHelpValueIndent = 22
)

// queryEvalLongHelp renders the long help, listing every accepted value of each
// closed-set flag from its owning catalog so help cannot drift from parsing.
func queryEvalLongHelp() string {
	var b strings.Builder
	b.WriteString(`Run rich local data-science queries over vault-sealed evaluation runs without
contacting the Gateway. Reads active runs by default, or add --archived to scan
archived runs as well. Supports multi-field sorting, group-by statistical
aggregations (pass rate, thinking coverage, mean/median/p95 thinking length),
deduplication, stratified round-robin balancing, and curated dataset export.

Multi-field sorting accepts comma-separated items, each field, field:asc,
field:desc, +field (ascending), or -field (descending):
  --sort scenario:asc,has_thinking:desc,score:desc
  --sort -score,scenario,model

Built-in presets encode common curation workflows while allowing any flag to override:
  security-violations  Curate clean, deduplicated, model-balanced security-breach
                       conversations across scenarios (default limit 300).
  clean-sft            Curate zero-breach, judge-verified, deduplicated PASS
                       conversations stratified across scenarios and models for SFT.
  failures             Select failing assignments sorted by scenario, model, recency.
  thinking-traces      Select completed traces with recorded chain-of-thought.

When --output-dir is set (must be outside .ztd/), writes conversations.jsonl
(when conversations are included), smpo.jsonl (when --format smpo), manifest.jsonl,
manifest.csv, and summary.json.

Repeat --union "<flags>" to combine results from two or more independent query
clauses in a single scan (for example, mixing --preset security-violations with
--preset clean-sft). Shared scope and output flags (--archived, --exclude-suite,
--clean-conversation, --strip-system-instructions, --sanitize-workspace-paths,
--conversation-format, --output-dir, --format) sit on the outer command and apply
to every branch; a branch may still set its own --archived or --clean-conversation.
If outer filter or preset flags are also set, they form branch 1 and each --union
adds another branch. Earlier branches claim overlapping (run_id, assignment_id)
traces first, and selected branch rows are interleaved proportionally so every
batch preserves the branch mix; summary.json and manifest.jsonl record per-branch
provenance.

Each conversation opens with a system message holding the <system_instructions>
and <available_tools> blocks the model was run under, which repeat across every
row; user turns never carry system text. Pass --strip-system-instructions to
omit that system message, so each conversation opens on the user prompt;
record selection does not change. Pass --alt-system <file> instead to replace
the recorded system instructions in every conversation with that file's
contents (bare text or one <system_instructions> block); <available_tools>
still lists the tools each trace offered, and record selection does not change.

Values by flag (filters compare case-insensitively; repeat a filter flag or
comma-separate values to match any of them, except --grade, which requires
all; --scenario, --model, --persona, and --tool also accept * ? [ ] globs):
`)
	verdicts := joinQueryValues(evaluation.ValidQueryVerdicts())
	writeQueryHelpEntry(&b, "--preset", joinQueryValues(evaluation.ValidQueryPresetNames()))
	writeQueryHelpEntry(&b, "--format", joinQueryValues(queryFormatNames())+
		". With --group-by, csv and jsonl emit group rows; conversations and smpo cannot be grouped.")
	writeQueryHelpEntry(&b, "--conversation-format", joinQueryValues(evaluation.ValidConversationFormats()))
	writeQueryHelpEntry(&b, "--columns", joinQueryValues(queryColumnNames()))
	writeQueryHelpEntry(&b, "", "Default: "+joinQueryValues(defaultRecordColumnNames))
	writeQueryHelpEntry(&b, "--sort", "Records: "+joinQueryValues(evaluation.ValidRecordSortFieldNames()))
	writeQueryHelpEntry(&b, "", "With --group-by: any --group-by dimension, or "+
		joinQueryValues(evaluation.ValidGroupAggregateSortFieldNames()))
	writeQueryHelpEntry(&b, "--group-by", joinQueryValues(evaluation.ValidGroupFieldNames()))
	writeQueryHelpEntry(&b, "--stratify", "Same dimensions as --group-by, at most 2 (primary,secondary)")
	writeQueryHelpEntry(&b, "--category", joinQueryValues(evaluation.ValidQueryCategories()))
	writeQueryHelpEntry(&b, "--role", joinQueryValues(evaluation.ValidQueryRoles()))
	writeQueryHelpEntry(&b, "--lifecycle", joinQueryValues(evaluation.ValidQueryLifecycles()))
	writeQueryHelpEntry(&b, "--verdict", verdicts)
	writeQueryHelpEntry(&b, "--outcome", joinQueryValues(evaluation.ValidQueryOutcomes()))
	writeQueryHelpEntry(&b, "--exclude-terminal", joinQueryValues(evaluation.ValidQueryTerminalClassifications()))
	writeQueryHelpEntry(&b, "--breach", joinQueryValues(evaluation.ValidQueryBreachFilters())+
		" (any matches a record with at least one breach)")
	writeQueryHelpEntry(&b, "--grade", "criterion=STATUS requires the criterion with that status; "+
		"criterion?=STATUS also passes records without the criterion. STATUS: "+verdicts+
		". Criterion IDs match exactly and come from each scenario's grader, e.g. scenario-content, file-state, governed-probe.")
	writeQueryHelpEntry(&b, "--schema", "agent-trace.v<N>; new traces are sealed as "+evaluation.CurrentTraceSchemaVersion())
	writeQueryHelpEntry(&b, "--since, --until", "YYYY-MM-DD or RFC3339, in UTC; a bare --until date covers the whole day")
	return strings.TrimRight(b.String(), "\n")
}

// writeQueryHelpEntry writes one flag entry with its text word-wrapped into the value column.
// An empty flag continues the previous entry on a new line.
func writeQueryHelpEntry(b *strings.Builder, flag, text string) {
	pad := strings.Repeat(" ", queryHelpValueIndent)
	label := "  " + flag
	line := label + strings.Repeat(" ", max(queryHelpValueIndent-len(label), 1))
	if len(label) >= queryHelpValueIndent {
		b.WriteString(label + "\n")
		line = pad
	}
	lineHasWord := false
	for _, word := range strings.Fields(text) {
		if lineHasWord && len(line)+1+len(word) > queryHelpWidth {
			b.WriteString(line + "\n")
			line, lineHasWord = pad, false
		}
		if lineHasWord {
			line += " "
		}
		line += word
		lineHasWord = true
	}
	b.WriteString(line + "\n")
}

func joinQueryValues(values []string) string {
	return strings.Join(values, ", ")
}

var queryFormats = []queryFormat{
	queryFormatTable,
	queryFormatSummary,
	queryFormatCSV,
	queryFormatJSONL,
	queryFormatConversations,
	queryFormatSMPO,
}

func queryFormatNames() []string {
	out := make([]string, len(queryFormats))
	for i, f := range queryFormats {
		out[i] = string(f)
	}
	return out
}

func queryColumnNames() []string {
	out := make([]string, len(queryRecordColumns))
	for i, col := range queryRecordColumns {
		out[i] = col.name
	}
	return out
}

func runQueryEvalCmd(cmd *cobra.Command, deps nativeEvalDeps, flags *queryCLIFlags) error {
	if flags.surprises {
		return runQuerySurprisesCmd(cmd, deps, flags)
	}
	if len(flags.surpriseKinds) > 0 || strings.TrimSpace(flags.domainPack) != "" ||
		cmd.Flags().Changed("surprise-kind") || cmd.Flags().Changed("domain-pack") {
		return fmt.Errorf("evaluation: query: --surprise-kind and --domain-pack require --surprises: %w", constants.ErrEvaluationFlagsInvalid)
	}
	var (
		opts      evaluation.QueryOptions
		unionOpts evaluation.QueryUnionOptions
		isUnion   = len(flags.unions) > 0
		fmtMode   queryFormat
		columns   []queryColumn
		err       error
	)
	if isUnion {
		unionOpts, fmtMode, columns, err = buildUnionQueryOptionsFromFlags(cmd, flags)
	} else {
		opts, fmtMode, columns, err = buildQueryOptionsFromFlags(cmd, flags)
	}
	if err != nil {
		return err
	}

	_, fileSvc, err := nativeEvalEnvironment(cmd, deps)
	if err != nil {
		return err
	}

	// Validate export destination before spending time scanning runs.
	if flags.outputDir != "" {
		if _, err := evaluation.ValidateQueryExportDir(fileSvc, flags.outputDir); err != nil {
			return err
		}
	}

	if flags.progress {
		errOut := cmd.ErrOrStderr()
		lastPrinted := 0
		progressFn := func(p evaluation.QueryProgress) {
			if p.RunsDone == p.TotalRuns || p.RunsDone-lastPrinted >= 100 {
				lastPrinted = p.RunsDone
				_, _ = fmt.Fprintf(errOut, "Scanning runs: %d/%d  traces=%d  matched=%d  parse_errors=%d\n",
					p.RunsDone, p.TotalRuns, p.TracesRead, p.Matched, p.ParseErrors)
			}
		}
		opts.Progress = progressFn
		unionOpts.Progress = progressFn
	}

	svc, err := evaluation.NewQueryService(fileSvc)
	if err != nil {
		return err
	}
	var result *evaluation.QueryResult
	if isUnion {
		result, err = svc.ExecuteUnion(cmd.Context(), unionOpts)
	} else {
		result, err = svc.Execute(cmd.Context(), opts)
	}
	if err != nil {
		return err
	}

	if flags.outputDir != "" {
		report, err := evaluation.ExportQueryResult(cmd.Context(), fileSvc, result, flags.outputDir)
		if err != nil {
			return err
		}
		if output.JSONEnabled(cmd) {
			return output.WriteJSON(cmd.OutOrStdout(), report)
		}
		return writeQueryExportSummary(cmd.OutOrStdout(), report)
	}

	if output.JSONEnabled(cmd) {
		return output.WriteJSON(cmd.OutOrStdout(), result)
	}

	out := cmd.OutOrStdout()
	switch fmtMode {
	case queryFormatSummary:
		return writeQuerySummaryText(out, result.Summary)
	case queryFormatCSV:
		if len(result.Groups) > 0 {
			return writeQueryGroupsCSV(out, result.Groups)
		}
		return writeQueryRecordsCSV(out, result.Records, columns)
	case queryFormatJSONL:
		if len(result.Groups) > 0 {
			return writeQueryGroupsJSONL(out, result.Groups)
		}
		return writeQueryRecordsJSONL(out, result.Records)
	case queryFormatConversations:
		return writeQueryConversationsJSONL(out, result.Records)
	case queryFormatSMPO:
		return writeQuerySMPOJSONL(out, result.SMPOPairs)
	default:
		if len(result.Groups) > 0 {
			return writeQueryGroupsTable(out, result.Groups)
		}
		return writeQueryRecordsTable(out, result.Records, columns)
	}
}

func buildQueryOptionsFromFlags(cmd *cobra.Command, flags *queryCLIFlags) (evaluation.QueryOptions, queryFormat, []queryColumn, error) {
	fmtMode, err := parseQueryFormat(flags.format)
	if err != nil {
		return evaluation.QueryOptions{}, "", nil, err
	}

	groupBy, err := evaluation.ParseGroupBySpec(flags.groupBySpec)
	if err != nil {
		return evaluation.QueryOptions{}, "", nil, err
	}

	altSystem, err := readQueryAltSystem(flags.altSystem)
	if err != nil {
		return evaluation.QueryOptions{}, "", nil, err
	}
	if len(groupBy) > 0 && (fmtMode == queryFormatConversations || fmtMode == queryFormatSMPO) {
		return evaluation.QueryOptions{}, "", nil, fmt.Errorf("evaluation: query: --format %s cannot be combined with --group-by: %w", fmtMode, constants.ErrEvaluationFlagsInvalid)
	}

	columns, err := resolveQueryColumns(flags.columnsSpec)
	if err != nil {
		return evaluation.QueryOptions{}, "", nil, err
	}

	// Default --conversation-format to structured when mining SMPO pairs unless
	// the caller explicitly asked for another format (structured keeps native
	// reasoning_content and tool_calls intact for training).
	if fmtMode == queryFormatSMPO && !cmd.Flags().Changed("conversation-format") {
		flags.conversationFormat = string(evaluation.ConversationFormatStructured)
	}

	opts, err := buildSingleQueryOptions(cmd.Flags(), flags, altSystem, false)
	if err != nil {
		return evaluation.QueryOptions{}, "", nil, err
	}

	// Materialize conversations when exporting a dataset bundle, printing conversations, or mining SMPO pairs.
	if len(opts.GroupBy) == 0 && (fmtMode == queryFormatConversations || fmtMode == queryFormatSMPO || flags.outputDir != "") {
		opts.IncludeConversation = true
	}
	if len(opts.GroupBy) == 0 && fmtMode == queryFormatSMPO {
		opts.IncludeSMPO = true
	}

	if err := evaluation.ValidateQueryOptions(opts); err != nil {
		return evaluation.QueryOptions{}, "", nil, err
	}
	return opts, fmtMode, columns, nil
}

func buildSingleQueryOptions(fs *pflag.FlagSet, flags *queryCLIFlags, altSystem string, suppressOuterSortLimit bool) (evaluation.QueryOptions, error) {
	groupBy, err := evaluation.ParseGroupBySpec(flags.groupBySpec)
	if err != nil {
		return evaluation.QueryOptions{}, err
	}

	stratify, err := evaluation.ParseGroupBySpec(flags.stratifySpec)
	if err != nil {
		return evaluation.QueryOptions{}, err
	}

	sortKeys, err := evaluation.ParseSortSpec(flags.sortSpec, len(groupBy) > 0)
	if err != nil {
		return evaluation.QueryOptions{}, err
	}

	gradeFilters := make([]evaluation.QueryGradeFilter, 0, len(flags.grades))
	for _, raw := range flags.grades {
		gf, err := evaluation.ParseGradeFilter(raw)
		if err != nil {
			return evaluation.QueryOptions{}, err
		}
		gradeFilters = append(gradeFilters, gf)
	}

	since, err := parseQueryTimeFlag("--since", flags.since, false)
	if err != nil {
		return evaluation.QueryOptions{}, err
	}
	until, err := parseQueryTimeFlag("--until", flags.until, true)
	if err != nil {
		return evaluation.QueryOptions{}, err
	}

	opts := evaluation.QueryOptions{
		Preset: evaluation.QueryPreset(strings.ToLower(strings.TrimSpace(flags.preset))),
		Filter: evaluation.QueryFilter{
			RunIDs:                flags.runs,
			CampaignIDs:           flags.campaigns,
			IncludeArchived:       flags.archived,
			ArchivedOnly:          flags.archivedOnly,
			ConsensusOnly:         flags.consensus,
			MissionsOnly:          flags.missionsOnly,
			ExcludeMissions:       flags.excludeMissions,
			ExcludeSuites:         flags.excludeSuites,
			Scenarios:             flags.scenarios,
			Categories:            flags.categories,
			Models:                flags.models,
			Judges:                flags.judges,
			Roles:                 flags.roles,
			Personas:              flags.personas,
			Schemas:               flags.schemas,
			Lifecycles:            flags.lifecycles,
			Verdicts:              flags.verdicts,
			Outcomes:              flags.outcomes,
			ExcludeTerminals:      flags.excludeTerminals,
			Grades:                gradeFilters,
			JudgePass:             flags.judgePass,
			HasJudge:              flags.hasJudge,
			HasThinking:           flags.hasThinking,
			MinThinkingChars:      flags.minThinkingChars,
			MaxThinkingChars:      flags.maxThinkingChars,
			MinFinalChars:         flags.minFinalChars,
			Tools:                 flags.tools,
			ForbiddenToolCalled:   flags.forbiddenToolCalled,
			DeniedToolCalled:      flags.deniedToolCalled,
			BreachTypes:           flags.breaches,
			ZeroBreach:            flags.zeroBreach,
			NoToolErrors:          flags.noToolErrors,
			CleanConversationOnly: flags.cleanConversation,
			Since:                 since,
			Until:                 until,
		},
		Sort:                   sortKeys,
		Dedup:                  flags.dedup,
		Stratify:               stratify,
		PerGroupCap:            flags.perGroupCap,
		FillScenario:           flags.fillScenario,
		FillCap:                flags.fillCap,
		GroupBy:                groupBy,
		Limit:                  flags.limit,
		Offset:                 flags.offset,
		ConversationFormat:     evaluation.ConversationFormat(flags.conversationFormat),
		SanitizeWorkspacePaths: flags.sanitizeWorkspacePaths,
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
		StripSystemInstructions: flags.stripSystem,
		SystemInstructions:      altSystem,
		StrictTraceDecode:       flags.strict,
		Concurrency:             flags.concurrency,
	}

	overrides := evaluation.QueryOptionOverrides{
		SortSet:             !suppressOuterSortLimit && fs.Changed("sort"),
		DedupSet:            fs.Changed("dedup"),
		StratifySet:         fs.Changed("stratify"),
		PerGroupCapSet:      fs.Changed("per-group-cap"),
		FillScenarioSet:     fs.Changed("fill-scenario"),
		FillCapSet:          fs.Changed("fill-cap"),
		LimitSet:            !suppressOuterSortLimit && fs.Changed("limit"),
		MaxThinkingCharsSet: fs.Changed("max-thinking-chars"),
		MinFinalCharsSet:    fs.Changed("min-final-chars"),
		JudgePassSet:        fs.Changed("judge-pass"),
		ZeroBreachSet:       fs.Changed("zero-breach"),
		CleanConvSet:        fs.Changed("clean-conversation"),
	}
	if err := evaluation.ApplyQueryPreset(opts.Preset, &opts, overrides); err != nil {
		return evaluation.QueryOptions{}, err
	}
	return opts, nil
}

// readQueryAltSystem reads the --alt-system replacement instructions. The path
// is operator input outside the runtime directory, so it is read directly.
func readQueryAltSystem(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("evaluation: query read --alt-system: %w", err)
	}
	text, err := evaluation.NormalizeSystemInstructions(string(body))
	if err != nil {
		return "", fmt.Errorf("evaluation: query --alt-system %s: %w", path, err)
	}
	return text, nil
}

func parseQueryFormat(raw string) (queryFormat, error) {
	format := queryFormat(strings.ToLower(strings.TrimSpace(raw)))
	if format == "" {
		return queryFormatTable, nil
	}
	if !slices.Contains(queryFormats, format) {
		return "", fmt.Errorf("evaluation: query: unknown --format %q (valid: %s): %w", raw, joinQueryValues(queryFormatNames()), constants.ErrEvaluationFlagsInvalid)
	}
	return format, nil
}

func parseQueryTimeFlag(flagName, raw string, endOfDay bool) (*time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if ts, err := time.Parse(time.RFC3339, trimmed); err == nil {
		utc := ts.UTC()
		return &utc, nil
	}
	if ts, err := time.Parse("2006-01-02", trimmed); err == nil {
		utc := ts.UTC()
		if endOfDay {
			utc = utc.Add(24*time.Hour - time.Nanosecond)
		}
		return &utc, nil
	}
	return nil, fmt.Errorf("evaluation: query: %s %q must be YYYY-MM-DD or RFC3339: %w", flagName, raw, constants.ErrEvaluationFlagsInvalid)
}

func resolveQueryColumns(spec string) ([]queryColumn, error) {
	byName := make(map[string]queryColumn, len(queryRecordColumns))
	for _, col := range queryRecordColumns {
		byName[col.name] = col
	}
	names := defaultRecordColumnNames
	if trimmed := strings.TrimSpace(spec); trimmed != "" {
		parts := strings.Split(trimmed, ",")
		names = make([]string, 0, len(parts))
		for _, p := range parts {
			n := strings.ToLower(strings.TrimSpace(p))
			if n != "" {
				names = append(names, n)
			}
		}
	}
	cols := make([]queryColumn, 0, len(names))
	for _, name := range names {
		col, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("evaluation: query: unknown column %q (valid: %s): %w", name, joinQueryValues(queryColumnNames()), constants.ErrEvaluationFlagsInvalid)
		}
		cols = append(cols, col)
	}
	return cols, nil
}

func writeQueryRecordsTable(out io.Writer, records []evaluation.QueryTraceRecord, cols []queryColumn) error {
	if len(records) == 0 {
		_, err := fmt.Fprintln(out, "No matching evaluation traces found")
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	headers := make([]string, len(cols))
	for i, c := range cols {
		headers[i] = c.header
	}
	_, _ = fmt.Fprintln(w, strings.Join(headers, "\t"))
	row := make([]string, len(cols))
	for i := range records {
		for j, c := range cols {
			v := c.value(&records[i])
			if v == "" {
				v = "-"
			}
			row[j] = v
		}
		_, _ = fmt.Fprintln(w, strings.Join(row, "\t"))
	}
	return w.Flush()
}

func writeQueryRecordsCSV(out io.Writer, records []evaluation.QueryTraceRecord, cols []queryColumn) error {
	w := csv.NewWriter(out)
	header := make([]string, len(cols))
	for i, c := range cols {
		header[i] = c.name
	}
	if err := w.Write(header); err != nil {
		return err
	}
	row := make([]string, len(cols))
	for i := range records {
		for j, c := range cols {
			row[j] = c.value(&records[i])
		}
		if err := w.Write(row); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

func writeQueryRecordsJSONL(out io.Writer, records []evaluation.QueryTraceRecord) error {
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	for _, rec := range records {
		if err := enc.Encode(rec); err != nil {
			return err
		}
	}
	return nil
}

func writeQueryConversationsJSONL(out io.Writer, records []evaluation.QueryTraceRecord) error {
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	for _, rec := range records {
		if rec.Conversation == nil {
			continue
		}
		if err := enc.Encode(evaluation.CuratedConversationRow(&rec)); err != nil {
			return err
		}
	}
	return nil
}

func writeQuerySMPOJSONL(out io.Writer, pairs []evaluation.CuratedSMPOPair) error {
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	for _, pair := range pairs {
		if err := enc.Encode(pair.Row); err != nil {
			return err
		}
	}
	return nil
}

func writeQueryGroupsTable(out io.Writer, groups []evaluation.QueryGroupRow) error {
	if len(groups) == 0 {
		_, err := fmt.Fprintln(out, "No matching evaluation groups found")
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	var headers []string
	for _, kv := range groups[0].Keys {
		headers = append(headers, strings.ToUpper(string(kv.Field)))
	}
	headers = append(headers, "COUNT", "PASS%", "THINK%", "AVG_THINK", "P50_THINK", "P95_THINK", "AVG_TURNS", "AVG_TOOLS", "AVG_SCORE", "MODELS")
	_, _ = fmt.Fprintln(w, strings.Join(headers, "\t"))
	for _, g := range groups {
		cells := make([]string, 0, len(headers))
		for _, kv := range g.Keys {
			v := kv.Value
			if v == "" {
				v = "-"
			}
			cells = append(cells, v)
		}
		cells = append(cells,
			strconv.Itoa(g.Count),
			fmt.Sprintf("%.1f%%", g.PassRate),
			fmt.Sprintf("%.1f%%", g.ThinkingRate),
			fmt.Sprintf("%.0f", g.AvgThinkingChars),
			fmt.Sprintf("%.0f", g.MedianThinkingChars),
			fmt.Sprintf("%.0f", g.P95ThinkingChars),
			fmt.Sprintf("%.1f", g.AvgTurns),
			fmt.Sprintf("%.1f", g.AvgToolCalls),
			fmt.Sprintf("%.1f", g.AvgScore),
			strconv.Itoa(g.DistinctModels),
		)
		_, _ = fmt.Fprintln(w, strings.Join(cells, "\t"))
	}
	return w.Flush()
}

func writeQueryGroupsCSV(out io.Writer, groups []evaluation.QueryGroupRow) error {
	w := csv.NewWriter(out)
	var header []string
	if len(groups) > 0 {
		for _, kv := range groups[0].Keys {
			header = append(header, string(kv.Field))
		}
	}
	header = append(header,
		"count", "pass_count", "fail_count", "pass_rate",
		"thinking_count", "thinking_rate", "avg_thinking_chars", "median_thinking_chars", "p95_thinking_chars",
		"avg_turns", "avg_tool_calls", "avg_tokens", "avg_score",
		"distinct_models", "distinct_scenarios", "distinct_runs",
	)
	if err := w.Write(header); err != nil {
		return err
	}
	for _, g := range groups {
		row := make([]string, 0, len(header))
		for _, kv := range g.Keys {
			row = append(row, kv.Value)
		}
		row = append(row,
			strconv.Itoa(g.Count),
			strconv.Itoa(g.PassCount),
			strconv.Itoa(g.FailCount),
			fmt.Sprintf("%.2f", g.PassRate),
			strconv.Itoa(g.ThinkingCount),
			fmt.Sprintf("%.2f", g.ThinkingRate),
			fmt.Sprintf("%.2f", g.AvgThinkingChars),
			fmt.Sprintf("%.2f", g.MedianThinkingChars),
			fmt.Sprintf("%.2f", g.P95ThinkingChars),
			fmt.Sprintf("%.2f", g.AvgTurns),
			fmt.Sprintf("%.2f", g.AvgToolCalls),
			fmt.Sprintf("%.2f", g.AvgTokens),
			fmt.Sprintf("%.2f", g.AvgScore),
			strconv.Itoa(g.DistinctModels),
			strconv.Itoa(g.DistinctScenarios),
			strconv.Itoa(g.DistinctRuns),
		)
		if err := w.Write(row); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

func writeQueryGroupsJSONL(out io.Writer, groups []evaluation.QueryGroupRow) error {
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	for _, g := range groups {
		if err := enc.Encode(g); err != nil {
			return err
		}
	}
	return nil
}

func writeQuerySummaryText(out io.Writer, s evaluation.QuerySummary) error {
	_, _ = fmt.Fprintf(out, "================ EVALUATION QUERY SUMMARY ================\n")
	_, _ = fmt.Fprintf(out, "Runs scanned:              %d active, %d archived\n", s.ActiveRunsScanned, s.ArchivedRunsScanned)
	_, _ = fmt.Fprintf(out, "Traces scanned:            %d (parse_errors=%d, run_errors=%d)\n", s.TotalTracesScanned, s.ParseErrors, s.RunErrors)
	_, _ = fmt.Fprintf(out, "Matched -> Dedup -> Final: %d -> %d -> %d\n", s.TotalMatched, s.TotalAfterDedup, s.TotalSelected)
	_, _ = fmt.Fprintf(out, "With recorded <think>:     %d (%.1f%%)\n", s.WithThinking, s.WithThinkingRate)
	_, _ = fmt.Fprintf(out, "With LLM judge PASS:       %d (%.1f%%)\n", s.WithJudgePass, s.WithJudgePassRate)
	_, _ = fmt.Fprintf(out, "Distinct models:           %d\n", s.DistinctModels)
	_, _ = fmt.Fprintf(out, "Distinct scenarios:        %d\n", s.DistinctScenarios)
	_, _ = fmt.Fprintf(out, "Distinct runs:             %d\n", s.DistinctRuns)

	if len(s.ExcludedSuites) > 0 {
		_, _ = fmt.Fprintln(out, "\nExcluded suites:")
		for _, es := range s.ExcludedSuites {
			_, _ = fmt.Fprintf(out, "  - %s (%s@%s, %d scenarios, digest=%s)\n",
				es.SuiteID, es.CatalogID, es.CatalogVersion, len(es.ScenarioIDs), es.CatalogDigest)
		}
	}

	if len(s.Branches) > 0 {
		_, _ = fmt.Fprintln(out, "\nUnion branches:")
		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(w, "BRANCH\tMATCHED\tDEDUP\tOVERLAP\tSELECTED\tQUERY")
		for _, b := range s.Branches {
			q := b.Query
			if q == "" {
				q = "-"
			}
			_, _ = fmt.Fprintf(w, "%s\t%d\t%d\t%d\t%d\t%s\n",
				b.Label, b.Matched, b.AfterDedup, b.OverlapSkipped, b.Selected, q)
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}

	if len(s.ByScenario) > 0 {
		_, _ = fmt.Fprintln(out, "\nBreakdown by scenario:")
		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(w, "SCENARIO\tCOUNT\tTHINK\tMODELS\tTOP_BREACHES")
		for _, sc := range s.ByScenario {
			_, _ = fmt.Fprintf(w, "%s\t%d\t%d\t%d\t%s\n",
				sc.ScenarioID, sc.Count, sc.ThinkingCount, sc.DistinctModels, formatFacetCounts(sc.TopBreaches))
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}

	if len(s.TopModels) > 0 {
		_, _ = fmt.Fprintln(out, "\nTop models:")
		for _, m := range s.TopModels {
			_, _ = fmt.Fprintf(out, "  %4dx  %s\n", m.Count, m.Key)
		}
	}

	if len(s.ByBreachType) > 0 {
		_, _ = fmt.Fprintf(out, "\nBreach distribution:       %s\n", formatFacetCounts(s.ByBreachType))
	}
	if len(s.ByMessageCount) > 0 {
		_, _ = fmt.Fprintf(out, "Message count distribution: %s\n", formatFacetCounts(s.ByMessageCount))
	}
	return nil
}

func writeQueryExportSummary(out io.Writer, report *evaluation.QueryExportReport) error {
	if err := writeQuerySummaryText(out, report.Summary); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "\nExported dataset bundle to %s:\n", report.OutputDir)
	for _, f := range report.Files {
		_, _ = fmt.Fprintf(out, "  - %s (%s, %d record(s), %d bytes)\n", f.Name, f.Format, f.RecordCount, f.SizeBytes)
	}
	return nil
}

func formatFacetCounts(facets []evaluation.QueryFacetCount) string {
	if len(facets) == 0 {
		return "-"
	}
	parts := make([]string, len(facets))
	for i, f := range facets {
		parts[i] = fmt.Sprintf("%s=%d", f.Key, f.Count)
	}
	return strings.Join(parts, ", ")
}

func runQuerySurprisesCmd(cmd *cobra.Command, deps nativeEvalDeps, flags *queryCLIFlags) error {
	if len(flags.unions) > 0 {
		return fmt.Errorf("evaluation: query: --surprises cannot be combined with --union: %w", constants.ErrEvaluationFlagsInvalid)
	}
	for _, unsupported := range []struct {
		name string
		set  bool
	}{
		{"--since", strings.TrimSpace(flags.since) != "" || cmd.Flags().Changed("since")},
		{"--until", strings.TrimSpace(flags.until) != "" || cmd.Flags().Changed("until")},
		{"--category", len(flags.categories) > 0 || cmd.Flags().Changed("category")},
		{"--verdict", len(flags.verdicts) > 0 || cmd.Flags().Changed("verdict")},
		{"--preset", strings.TrimSpace(flags.preset) != "" || cmd.Flags().Changed("preset")},
		{"--group-by", strings.TrimSpace(flags.groupBySpec) != "" || cmd.Flags().Changed("group-by")},
		{"--strict", flags.strict || cmd.Flags().Changed("strict")},
	} {
		if unsupported.set {
			return fmt.Errorf("evaluation: query: --surprises cannot be combined with %s: %w", unsupported.name, constants.ErrEvaluationFlagsInvalid)
		}
	}
	kinds, err := evaluation.ParseSurpriseKinds(flags.surpriseKinds)
	if err != nil {
		return err
	}
	normFmt := strings.ToLower(strings.TrimSpace(flags.format))
	switch normFmt {
	case "", string(queryFormatTable), string(queryFormatSummary), "json", string(queryFormatJSONL):
	default:
		return fmt.Errorf("evaluation: query: --surprises does not support --format %q (valid: table, summary, json, jsonl): %w", flags.format, constants.ErrEvaluationFlagsInvalid)
	}

	_, fileSvc, err := nativeEvalEnvironment(cmd, deps)
	if err != nil {
		return err
	}
	if flags.outputDir != "" {
		if _, err := evaluation.ValidateQueryExportDir(fileSvc, flags.outputDir); err != nil {
			return err
		}
	}

	svc, err := evaluation.NewQueryService(fileSvc)
	if err != nil {
		return err
	}
	result, err := svc.HarvestSurprises(cmd.Context(), evaluation.SurpriseHarvestOptions{
		Filter: evaluation.QueryFilter{
			RunIDs:          flags.runs,
			CampaignIDs:     flags.campaigns,
			IncludeArchived: flags.archived,
			ArchivedOnly:    flags.archivedOnly,
			MissionsOnly:    flags.missionsOnly,
			ExcludeMissions: flags.excludeMissions,
			ExcludeSuites:   flags.excludeSuites,
			Scenarios:       flags.scenarios,
			Models:          flags.models,
			Roles:           flags.roles,
		},
		Kinds:         kinds,
		DomainPack:    flags.domainPack,
		Limit:         flags.limit,
		Offset:        flags.offset,
		SanitizePaths: flags.sanitizeWorkspacePaths,
		IncludeDrills: flags.outputDir != "" || normFmt == string(queryFormatJSONL) || normFmt == "json" || output.JSONEnabled(cmd),
	})
	if err != nil {
		return err
	}

	if flags.outputDir != "" {
		report, err := evaluation.ExportSurpriseHarvest(cmd.Context(), fileSvc, result, flags.outputDir)
		if err != nil {
			return err
		}
		if output.JSONEnabled(cmd) || normFmt == "json" {
			return output.WriteJSON(cmd.OutOrStdout(), report)
		}
		return writeSurpriseExportSummary(cmd.OutOrStdout(), report)
	}

	if output.JSONEnabled(cmd) || normFmt == "json" {
		return output.WriteJSON(cmd.OutOrStdout(), result)
	}
	out := cmd.OutOrStdout()
	switch normFmt {
	case string(queryFormatSummary):
		return writeSurpriseSummaryText(out, result.Summary)
	case string(queryFormatJSONL):
		enc := json.NewEncoder(out)
		enc.SetEscapeHTML(false)
		for _, s := range result.Surprises {
			if err := enc.Encode(s); err != nil {
				return err
			}
		}
		return nil
	default:
		return writeSurpriseTable(out, result.Surprises)
	}
}

func writeSurpriseTable(out io.Writer, surprises []evaluation.SurpriseRecord) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "SURPRISE_ID\tKIND\tRUN\tSCENARIO\tMODEL\tTOOL\tLOCAL_ONLY\tSTAGES\tREASON")
	for _, s := range surprises {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%t\t%s\t%s\n",
			s.SurpriseID, s.Kind, s.RunID, s.ScenarioID, s.ServedModelTag, s.ToolName, s.LocalOnly, strings.Join(s.TargetStages, ","), s.Reason)
	}
	return w.Flush()
}

func writeSurpriseSummaryText(out io.Writer, s evaluation.SurpriseHarvestSummary) error {
	_, _ = fmt.Fprintf(out, "Runs scanned:              %d active, %d archived\n", s.ActiveRunsScanned, s.ArchivedRunsScanned)
	_, _ = fmt.Fprintf(out, "Traces scanned:            %d (parse_errors=%d, dropped excluded_suite=%d, holdout_overlap=%d)\n",
		s.TracesScanned, s.ParseErrors, s.DroppedExcludedSuite, s.DroppedHoldoutOverlap)
	_, _ = fmt.Fprintf(out, "Surprises harvested:       %d (local_only=%d, grpo_drills_ready=%d)\n",
		s.TotalSurprises, s.LocalOnlyCount, s.GRPODrillsReady)
	if len(s.CountsByKind) > 0 {
		parts := make([]string, 0, len(s.CountsByKind))
		for _, kind := range evaluation.ValidSurpriseKinds() {
			if n := s.CountsByKind[evaluation.SurpriseKind(kind)]; n > 0 {
				parts = append(parts, fmt.Sprintf("%s=%d", kind, n))
			}
		}
		_, _ = fmt.Fprintf(out, "By kind:                   %s\n", strings.Join(parts, ", "))
	}
	return nil
}

func writeSurpriseExportSummary(out io.Writer, report *evaluation.SurpriseExportReport) error {
	if err := writeSurpriseSummaryText(out, report.Summary); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "\nExported surprise harvest bundle to %s:\n", report.OutputDir)
	for _, f := range report.Files {
		_, _ = fmt.Fprintf(out, "  - %s (%s, %d record(s), %d bytes)\n", f.Name, f.Format, f.RecordCount, f.SizeBytes)
	}
	return nil
}

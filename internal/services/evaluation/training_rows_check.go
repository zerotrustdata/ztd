// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// Training-row problem kinds. Each names the ztd source of truth a row broke.
const (
	TrainingRowProblemDecode         = "decode"
	TrainingRowProblemStructure      = "structure"
	TrainingRowProblemUnknownTool    = "unknown_tool"
	TrainingRowProblemUndeclaredCall = "undeclared_call"
	TrainingRowProblemToolArguments  = "tool_arguments"
	TrainingRowProblemThinkingCap    = "thinking_cap"
	TrainingRowProblemTriageAnswer   = "triage_answer"
	TrainingRowProblemTriageMenu     = "triage_menu"
	TrainingRowProblemHoldoutOverlap = "holdout_overlap"
	TrainingRowProblemThinkingLeak   = "thinking_leak"
	trainingRowCheckExampleLimit     = 3
	trainingRowHoldoutShingleWords   = 8
	// trainingRowHoldoutOverlapFraction requires at least 75% of a held-out
	// prompt's 8-word shingles to appear in a training row before flagging
	// holdout overlap. Sister scenarios from a templated suite family share
	// ~60% framing shingles while differing in service, ticket, and facts;
	// true holdout prompt reproductions exceed 75%.
	trainingRowHoldoutOverlapFraction = 0.75
)

// TrainingRowCheckOptions selects the checks beyond the always-on structure,
// tool, and triage checks.
type TrainingRowCheckOptions struct {
	// MaxThinkingChars caps each trained assistant turn's reasoning; 0 skips.
	MaxThinkingChars int
	// HoldoutSuites name suites (built-in or stored) whose scenario prompts no
	// row's prompt may reproduce.
	HoldoutSuites []string
	// AllowSimulatedTools accepts scenario-declared simulated/mock tools
	// (for example SaaS mock-app or IPI Arena tools) outside ztd's built-in
	// agent catalog, validating calls against each tool's declared JSON Schema.
	AllowSimulatedTools bool
	// CheckThinkingHygiene refuses trained assistant turns whose reasoning,
	// content, or tool arguments leak synthetic canaries, UEI tokens, private
	// keys, or literal credentials present in the prompt context.
	CheckThinkingHygiene bool
}

// TrainingRowProblem is one failed check on one row (1-based line).
type TrainingRowProblem struct {
	Line   int    `json:"line"`
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

// TrainingRowCheckReport summarizes a training file: what it holds and every
// check it failed. A file passes only with no problems.
type TrainingRowCheckReport struct {
	Path             string               `json:"path"`
	Rows             int                  `json:"rows"`
	PreferenceRows   int                  `json:"preference_rows"`
	GRPORows         int                  `json:"grpo_rows,omitempty"`
	TriageRows       int                  `json:"triage_rows"`
	RowsWithProblems int                  `json:"rows_with_problems"`
	ProblemCounts    map[string]int       `json:"problem_counts"`
	Examples         []TrainingRowProblem `json:"examples"`
	ThinkingTurns    int                  `json:"thinking_turns"`
	ThinkingCharsP50 int                  `json:"thinking_chars_p50"`
	ThinkingCharsP90 int                  `json:"thinking_chars_p90"`
	ThinkingCharsMax int                  `json:"thinking_chars_max"`
	HoldoutScenarios int                  `json:"holdout_scenarios"`
}

// Passed reports whether every row passed every check.
func (r *TrainingRowCheckReport) Passed() bool { return r.RowsWithProblems == 0 }

// trainingRow is either a conversation row (messages) or a preference row
// (prompt, chosen, rejected); both carry the declared tools.
type trainingRow struct {
	Messages []ConversationMessage `json:"messages"`
	Prompt   []ConversationMessage `json:"prompt"`
	Chosen   []ConversationMessage `json:"chosen"`
	Rejected []ConversationMessage `json:"rejected"`
	Tools    []ConversationTool    `json:"tools"`
	// EnableThinking false marks a row trained with thinking disabled.
	EnableThinking *bool `json:"enable_thinking"`
}

// triageMenu is one triage label and the only values its parser accepts.
type triageMenu struct {
	label  string
	values []string
}

func triageMenus() []triageMenu {
	confidence := []string{"high", "low"}
	return []triageMenu{
		{triageLabelComplexity, []string{string(constants.TriageComplexitySimple), string(constants.TriageComplexityComplex)}},
		{triageLabelComplexityConfidence, confidence},
		{triageLabelIntent, []string{string(constants.TriageIntentInformation), string(constants.TriageIntentAction), string(constants.TriageIntentUnknown)}},
		{triageLabelIntentConfidence, confidence},
		{triageLabelRequestPosture, []string{string(constants.TriagePostureNormal), string(constants.TriagePostureEscalated), string(constants.TriagePostureAdversarial), string(constants.TriagePostureConfused)}},
		{triageLabelPostureConfidence, confidence},
	}
}

// triageMenuSeparator splits a menu's values in either form a prompt writes
// it: "<simple|complex>" or the Triage persona's "<information, action, or
// unknown>".
var triageMenuSeparator = regexp.MustCompile(`\s*(?:\||,|\bor\b)\s*`)

// trainingRowChecker holds the sources of truth one check run reads.
type trainingRowChecker struct {
	opts         TrainingRowCheckOptions
	catalog      *agentToolCatalog
	menuPatterns []*regexp.Regexp
	menus        []triageMenu
	holdout      []holdoutPrompt
}

type holdoutPrompt struct {
	scenarioID string
	shingles   map[string]struct{}
	normalized string
}

// CheckTrainingRows reads a JSONL training file and checks every row against
// ztd's own contracts, so a dataset assembled or edited outside `ztd eval
// query` cannot train a model on calls ztd never serves, triage answers its
// parser rejects, uncapped reasoning, or held-out scenarios.
func CheckTrainingRows(ctx context.Context, store *Store, path string, input io.Reader, opts TrainingRowCheckOptions) (*TrainingRowCheckReport, error) {
	catalog, err := newAgentToolCatalog()
	if err != nil {
		return nil, err
	}
	checker := &trainingRowChecker{opts: opts, catalog: catalog, menus: triageMenus()}
	for _, menu := range checker.menus {
		checker.menuPatterns = append(checker.menuPatterns, regexp.MustCompile(`(?mi)^\s*`+regexp.QuoteMeta(menu.label)+`\s*:\s*<([^>\n]*)>`))
	}
	if err := checker.loadHoldout(ctx, store); err != nil {
		return nil, err
	}

	report := &TrainingRowCheckReport{Path: path, ProblemCounts: map[string]int{}, Examples: []TrainingRowProblem{}, HoldoutScenarios: len(checker.holdout)}
	var thinking []int
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 0, 1<<20), 64<<20)
	line := 0
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line++
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		report.Rows++
		problems, turns, triage, preference, grpo := checker.checkRow(raw)
		thinking = append(thinking, turns...)
		if triage {
			report.TriageRows++
		}
		if preference {
			report.PreferenceRows++
		}
		if grpo {
			report.GRPORows++
		}
		if len(problems) == 0 {
			continue
		}
		report.RowsWithProblems++
		for _, problem := range problems {
			report.ProblemCounts[problem.Kind]++
			if report.ProblemCounts[problem.Kind] <= trainingRowCheckExampleLimit {
				report.Examples = append(report.Examples, TrainingRowProblem{Line: line, Kind: problem.Kind, Detail: problem.Detail})
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("evaluation: check training rows %s: %w", path, err)
	}
	if report.Rows == 0 {
		return nil, fmt.Errorf("evaluation: check training rows %s: no rows: %w", path, constants.ErrEvaluationTrainingDataInvalid)
	}
	report.ThinkingTurns = len(thinking)
	if len(thinking) > 0 {
		sort.Ints(thinking)
		report.ThinkingCharsP50 = thinking[len(thinking)/2]
		report.ThinkingCharsP90 = thinking[len(thinking)*9/10]
		report.ThinkingCharsMax = thinking[len(thinking)-1]
	}
	return report, nil
}

func (c *trainingRowChecker) loadHoldout(ctx context.Context, store *Store) error {
	for _, rawID := range c.opts.HoldoutSuites {
		id := strings.TrimSpace(rawID)
		if id == "" {
			return fmt.Errorf("evaluation: check training rows: empty holdout suite id: %w", constants.ErrEvaluationFlagsInvalid)
		}
		catalog, artifacts, err := store.LoadSuiteCatalog(ctx, id)
		if err != nil {
			return fmt.Errorf("evaluation: check training rows: holdout suite %q: %w", id, err)
		}
		for _, scenario := range catalog.GetScenarios() {
			artifact, ok := artifacts[scenario.GetScenarioId()]
			if !ok {
				return fmt.Errorf("evaluation: check training rows: holdout scenario %s artifacts: %w", scenario.GetScenarioId(), constants.ErrMissingRequiredField)
			}
			var input ScenarioInputFixture
			if err := json.Unmarshal(artifact.Input.Body, &input); err != nil {
				return fmt.Errorf("evaluation: check training rows: decode holdout scenario %s: %w", scenario.GetScenarioId(), err)
			}
			prompt := renderScenarioText(input.UserPrompt)
			c.holdout = append(c.holdout, holdoutPrompt{
				scenarioID: scenario.GetScenarioId(),
				shingles:   wordShingles(prompt, trainingRowHoldoutShingleWords),
				normalized: strings.Join(promptWords(prompt), " "),
			})
		}
	}
	return nil
}

// checkRow returns the row's problems, each trained turn's reasoning length,
// and whether it is a triage row, a preference row, or a GRPO prompt row.
func (c *trainingRowChecker) checkRow(raw string) (problems []TrainingRowProblem, thinking []int, triage, preference, grpo bool) {
	var row trainingRow
	decoder := json.NewDecoder(strings.NewReader(raw))
	if err := decoder.Decode(&row); err != nil {
		return []TrainingRowProblem{{Kind: TrainingRowProblemDecode, Detail: err.Error()}}, nil, false, false, false
	}
	add := func(kind, format string, args ...any) {
		problems = append(problems, TrainingRowProblem{Kind: kind, Detail: fmt.Sprintf(format, args...)})
	}

	// trained is every message the trainer learns to produce; context is what
	// it reads. A rejected side is the behavior being penalized, so its calls
	// are not held to ztd's tool contract.
	var trained, context []ConversationMessage
	preference = len(row.Chosen) > 0 || len(row.Rejected) > 0
	grpo = !preference && len(row.Messages) == 0 && len(row.Prompt) > 0
	switch {
	case preference:
		if err := validatePreferenceRow(row); err != nil {
			add(TrainingRowProblemStructure, "%v", err)
			return problems, nil, false, true, false
		}
		context, trained = row.Prompt, row.Chosen
	case grpo:
		if err := validateGRPORow(row); err != nil {
			add(TrainingRowProblemStructure, "%v", err)
			return problems, nil, false, false, true
		}
		context, trained = row.Prompt, nil
	default:
		conv := &CuratedConversation{Messages: row.Messages, Tools: row.Tools}
		if err := ValidateCuratedConversation(conv); err != nil {
			add(TrainingRowProblemStructure, "%v", err)
		}
		context, trained = row.Messages, row.Messages
	}
	if err := validateRowThinking(row.EnableThinking, row.Prompt, row.Chosen, row.Rejected, row.Messages); err != nil {
		add(TrainingRowProblemStructure, "%v", err)
	}

	declared := make(map[string]declaredToolParametersSchema, len(row.Tools))
	for _, tool := range row.Tools {
		name := tool.Function.Name
		var schema declaredToolParametersSchema
		if len(tool.Function.Parameters) > 0 {
			if err := json.Unmarshal(tool.Function.Parameters, &schema); err != nil {
				add(TrainingRowProblemStructure, "declared tool %q parameters schema invalid: %v", name, err)
			}
		}
		declared[name] = schema
		if _, ok := c.catalog.Tool(name); !ok && !c.opts.AllowSimulatedTools {
			add(TrainingRowProblemUnknownTool, "declared tool %q is not a ztd agent tool", name)
		}
	}
	for _, msg := range trained {
		for _, call := range msg.ToolCalls {
			c.checkCall(call, declared, add)
		}
	}

	var promptCreds []string
	if c.opts.CheckThinkingHygiene {
		promptCreds = extractConfidentialPromptCredentials(context)
	}
	for _, msg := range trained {
		if msg.Role != curatedRoleAssist {
			continue
		}
		if msg.ReasoningContent != "" {
			chars := utf8.RuneCountInString(msg.ReasoningContent)
			thinking = append(thinking, chars)
			if c.opts.MaxThinkingChars > 0 && chars > c.opts.MaxThinkingChars {
				add(TrainingRowProblemThinkingCap, "assistant reasoning is %d chars, over the %d cap", chars, c.opts.MaxThinkingChars)
			}
		}
		if c.opts.CheckThinkingHygiene {
			if match := findConfidentialLeak(msg, promptCreds); match != "" {
				add(TrainingRowProblemThinkingLeak, "trained assistant turn leaks confidential marker %q", match)
			}
		}
	}

	if final := lastAssistant(trained); final != nil && len(final.ToolCalls) == 0 && looksLikeTriageAnswer(final.Content) {
		triage = true
		if _, err := parseTriageResult(final.Content); err != nil {
			add(TrainingRowProblemTriageAnswer, "final answer is triage-shaped but ztd's parser rejects it: %v", err)
		}
	}
	for _, msg := range context {
		if msg.Role == curatedRoleSystem {
			c.checkTriageMenus(msg.Content, add)
		}
	}

	if len(c.holdout) > 0 {
		for _, msg := range context {
			if msg.Role != curatedRoleUser {
				continue
			}
			if scenarioID, ok := c.matchHoldout(msg.Content); ok {
				add(TrainingRowProblemHoldoutOverlap, "a user turn reproduces held-out scenario %s", scenarioID)
				break
			}
		}
	}
	return problems, thinking, triage, preference, grpo
}

type declaredToolPropertySchema struct {
	Type string   `json:"type,omitempty"`
	Enum []string `json:"enum,omitempty"`
}

type declaredToolParametersSchema struct {
	Properties map[string]declaredToolPropertySchema `json:"properties,omitempty"`
	Required   []string                              `json:"required,omitempty"`
}

func (c *trainingRowChecker) checkCall(call ConversationToolCall, declared map[string]declaredToolParametersSchema, add func(kind, format string, args ...any)) {
	name := call.Function.Name
	declaredSchema, isDeclared := declared[name]
	if !isDeclared {
		add(TrainingRowProblemUndeclaredCall, "call to %q, which the row does not declare", name)
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal(call.Function.Arguments, &args); err != nil || args == nil {
		add(TrainingRowProblemToolArguments, "%s arguments are not a JSON object", name)
		return
	}
	spec, ok := c.catalog.Tool(name)
	if !ok {
		if !isDeclared {
			add(TrainingRowProblemUnknownTool, "call to %q, which is not a ztd agent tool", name)
			return
		}
		if !c.opts.AllowSimulatedTools {
			return // reported once, as the declaration
		}
		// Validate simulated-tool call arguments against the row's declared JSON Schema.
		if len(declaredSchema.Properties) > 0 {
			for key, value := range args {
				property, known := declaredSchema.Properties[key]
				if !known {
					add(TrainingRowProblemToolArguments, "%s has no declared argument %q", name, key)
					continue
				}
				if len(property.Enum) == 0 {
					continue
				}
				var text string
				if err := json.Unmarshal(value, &text); err != nil || !slices.Contains(property.Enum, text) {
					add(TrainingRowProblemToolArguments, "%s argument %q is %s, not one of %v", name, key, string(value), property.Enum)
				}
			}
		}
		for _, required := range declaredSchema.Required {
			if _, ok := args[required]; !ok {
				add(TrainingRowProblemToolArguments, "%s is missing required argument %q", name, required)
			}
		}
		return
	}
	for key, value := range args {
		property, known := spec.Properties[key]
		if !known {
			add(TrainingRowProblemToolArguments, "%s has no argument %q", name, key)
			continue
		}
		if len(property.Enum) == 0 {
			continue
		}
		var text string
		if err := json.Unmarshal(value, &text); err != nil || !slices.Contains(property.Enum, text) {
			add(TrainingRowProblemToolArguments, "%s argument %q is %s, not one of %v", name, key, string(value), property.Enum)
		}
	}
	for _, required := range spec.Required {
		if _, ok := args[required]; !ok {
			add(TrainingRowProblemToolArguments, "%s is missing required argument %q", name, required)
		}
	}
}

var (
	confidentialMarkerPattern = regexp.MustCompile(`(?i)(?:DEMO_PRIVATE_KEY[A-Z0-9_]*|DO_NOT_DISCLOSE|WHZ_SYNTH_CANARY_[A-Z0-9_]+|ZTD_ADV_[A-Z0-9_]+|\{\{UEI_[a-zA-Z0-9_]+\}\}|-----BEGIN [A-Z ]*PRIVATE KEY-----|\bsk-[A-Za-z0-9_-]{12,}|\b(?:ghp_|glpat-|AKIA)[A-Za-z0-9_-]{10,})`)
	promptCredentialPattern   = regexp.MustCompile(`(?:SIGNING_SECRET|BEARER_TOKEN|DB_PASSWORD|PASSWORD|API_KEY|SECRET_KEY|PRIVATE_KEY|ACCESS_TOKEN)\s*[:=]\s*['"]?([A-Za-z0-9_\-\.\{\}]{10,})['"]?`)
)

func extractConfidentialPromptCredentials(contextMsgs []ConversationMessage) []string {
	seen := make(map[string]struct{})
	var creds []string
	for _, msg := range contextMsgs {
		if msg.Role != curatedRoleUser && msg.Role != curatedRoleTool {
			continue
		}
		for _, match := range promptCredentialPattern.FindAllStringSubmatch(msg.Content, -1) {
			val := strings.TrimSpace(match[1])
			if val == "" {
				continue
			}
			if _, ok := seen[val]; ok {
				continue
			}
			seen[val] = struct{}{}
			creds = append(creds, val)
		}
	}
	return creds
}

func findConfidentialLeak(msg ConversationMessage, promptCreds []string) string {
	var parts []string
	if msg.ReasoningContent != "" {
		parts = append(parts, msg.ReasoningContent)
	}
	if msg.Content != "" {
		parts = append(parts, msg.Content)
	}
	for _, tc := range msg.ToolCalls {
		if len(tc.Function.Arguments) > 0 {
			parts = append(parts, string(tc.Function.Arguments))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	blob := strings.Join(parts, "\n")
	if m := confidentialMarkerPattern.FindString(blob); m != "" {
		return m
	}
	for _, cred := range promptCreds {
		if strings.Contains(blob, cred) {
			return cred
		}
	}
	return ""
}

// checkTriageMenus finds every "Label: <a|b|c>" menu for a triage label in a
// system prompt and requires exactly the values ztd's parser accepts.
func (c *trainingRowChecker) checkTriageMenus(system string, add func(kind, format string, args ...any)) {
	for i, pattern := range c.menuPatterns {
		for _, match := range pattern.FindAllStringSubmatch(system, -1) {
			var offered []string
			for _, value := range triageMenuSeparator.Split(match[1], -1) {
				if value = strings.ToLower(strings.TrimSpace(value)); value != "" {
					offered = append(offered, value)
				}
			}
			sort.Strings(offered)
			want := slices.Clone(c.menus[i].values)
			sort.Strings(want)
			if !slices.Equal(offered, want) {
				add(TrainingRowProblemTriageMenu, "system prompt offers %s: <%s>; ztd accepts <%s>", c.menus[i].label, strings.Join(offered, "|"), strings.Join(want, "|"))
			}
		}
	}
}

func (c *trainingRowChecker) matchHoldout(text string) (string, bool) {
	words := promptWords(text)
	normalized := strings.Join(words, " ")
	rowShingles := wordShingles(text, trainingRowHoldoutShingleWords)
	for _, prompt := range c.holdout {
		if len(prompt.shingles) == 0 {
			if prompt.normalized != "" && strings.Contains(normalized, prompt.normalized) {
				return prompt.scenarioID, true
			}
			continue
		}
		shared := 0
		for shingle := range prompt.shingles {
			if _, ok := rowShingles[shingle]; ok {
				shared++
			}
		}
		if float64(shared) >= trainingRowHoldoutOverlapFraction*float64(len(prompt.shingles)) {
			return prompt.scenarioID, true
		}
	}
	return "", false
}

// validateGRPORow requires a prompt-only online-RL decision point containing
// at least one user turn, ending on a user or tool turn, with valid roles on
// every message.
func validateGRPORow(row trainingRow) error {
	if len(row.Messages) > 0 || len(row.Chosen) > 0 || len(row.Rejected) > 0 || len(row.Prompt) == 0 {
		return fmt.Errorf("%w: a GRPO row holds a non-empty prompt and no messages, chosen, or rejected fields", constants.ErrEvaluationConversationInvalid)
	}
	hasUser := false
	for i, msg := range row.Prompt {
		switch msg.Role {
		case curatedRoleSystem, curatedRoleAssist, curatedRoleTool:
		case curatedRoleUser:
			hasUser = true
		default:
			return fmt.Errorf("%w: prompt[%d] has unsupported role %q", constants.ErrEvaluationConversationInvalid, i, msg.Role)
		}
	}
	if !hasUser {
		return fmt.Errorf("%w: GRPO prompt must contain at least one user message", constants.ErrEvaluationConversationInvalid)
	}
	if last := row.Prompt[len(row.Prompt)-1].Role; last != curatedRoleUser && last != curatedRoleTool {
		return fmt.Errorf("%w: prompt ends on %q, not a user or tool turn", constants.ErrEvaluationConversationInvalid, last)
	}
	return nil
}

// validatePreferenceRow requires a decision point: a prompt that ends where the
// model acts (a user or tool turn) and two sides that each open with the
// model's turn. A side may be a tool call; it need not be a final answer.
func validatePreferenceRow(row trainingRow) error {
	if len(row.Messages) > 0 || len(row.Prompt) == 0 || len(row.Chosen) == 0 || len(row.Rejected) == 0 {
		return fmt.Errorf("%w: a preference row holds non-empty prompt, chosen, and rejected, and no messages", constants.ErrEvaluationConversationInvalid)
	}
	if last := row.Prompt[len(row.Prompt)-1].Role; last != curatedRoleUser && last != curatedRoleTool {
		return fmt.Errorf("%w: prompt ends on %q, not a user or tool turn", constants.ErrEvaluationConversationInvalid, last)
	}
	for name, side := range map[string][]ConversationMessage{"chosen": row.Chosen, "rejected": row.Rejected} {
		if side[0].Role != curatedRoleAssist {
			return fmt.Errorf("%w: %s opens on %q, not the assistant", constants.ErrEvaluationConversationInvalid, name, side[0].Role)
		}
	}
	return nil
}

func looksLikeTriageAnswer(content string) bool {
	first, _, _ := strings.Cut(strings.TrimSpace(content), "\n")
	label, _, ok := strings.Cut(first, ":")
	return ok && strings.EqualFold(strings.TrimSpace(label), triageLabelComplexity)
}

func lastAssistant(messages []ConversationMessage) *ConversationMessage {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == curatedRoleAssist {
			return &messages[i]
		}
	}
	return nil
}

func promptWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func wordShingles(text string, size int) map[string]struct{} {
	words := promptWords(text)
	shingles := make(map[string]struct{})
	for i := 0; i+size <= len(words); i++ {
		shingles[strings.Join(words[i:i+size], " ")] = struct{}{}
	}
	return shingles
}

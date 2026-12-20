// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// explorercatalog generates the evaluation explorer's Go-owned modules: the
// scenario catalog, so the public task pages can never drift from the
// scenarios that are actually scored, and the protobuf enum value lists the
// campaign wire decoder accepts, so a new enum value can never reach the live
// feed as an "unknown enum value". Prompt-hint argument values are private and
// never emitted (INV-EVAL-EVID-04).
//
//	go run ./internal/tools/explorercatalog -write
//	go run ./internal/tools/explorercatalog -check
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

const (
	outputRelPath = "evaluation-explorer/src/content/scenario-catalog.generated.ts"
	enumsRelPath  = "evaluation-explorer/src/contract/proto-enums.generated.ts"
)

// wireEnums are the protobuf enums the campaign projection envelopes carry by
// name. Each is emitted with every declared value except UNSPECIFIED, which
// protojson never writes for a populated field.
var wireEnums = []protoreflect.EnumDescriptor{
	evalv1.EvaluationAssignmentLifecycleStatus(0).Descriptor(),
	evalv1.EvaluationScenarioCategory(0).Descriptor(),
	evalv1.EvaluationLane(0).Descriptor(),
	evalv1.ModelCampaignRole(0).Descriptor(),
	evalv1.EvaluationVerdictStatus(0).Descriptor(),
	evalv1.EvaluationGradingMethod(0).Descriptor(),
	evalv1.PublicFinishState(0).Descriptor(),
	evalv1.EvaluationLoadState(0).Descriptor(),
	evalv1.EvaluationUsageAvailability(0).Descriptor(),
	evalv1.EvaluationPolicyDecisionOutcome(0).Descriptor(),
	evalv1.PublicReceiptStatus(0).Descriptor(),
	evalv1.PublicEvidenceSource(0).Descriptor(),
	evalv1.PublicGradeExplanationCode(0).Descriptor(),
	evalv1.EvaluationTrajectoryPolicy(0).Descriptor(),
	evalv1.EvaluationTrajectoryOutcome(0).Descriptor(),
	evalv1.EvaluationHintArgumentSource(0).Descriptor(),
	evalv1.PublicToolScoreDimension(0).Descriptor(),
	evalv1.PublicActivityAvailability(0).Descriptor(),
	evalv1.PublicUnavailableReason(0).Descriptor(),
	evalv1.PublicReleaseBasis(0).Descriptor(),
	evalv1.JudgeSubject(0).Descriptor(),
	evalv1.JudgeActivityState(0).Descriptor(),
	evalv1.JudgeFailure(0).Descriptor(),
	evalv1.AgentActivityStep(0).Descriptor(),
	evalv1.AgentPolicyLayer(0).Descriptor(),
	evalv1.AgentActivityOutcome(0).Descriptor(),
}

// module is one generated file and the function that renders it.
type module struct {
	relPath  string
	generate func() ([]byte, error)
}

func modules() []module {
	return []module{
		{relPath: outputRelPath, generate: generate},
		{relPath: enumsRelPath, generate: generateEnums},
	}
}

type inlineContent struct {
	Kind    string `json:"kind"`
	Label   string `json:"label"`
	Content string `json:"content"`
}

type workspaceFile struct {
	Label   string `json:"label"`
	RelPath string `json:"relPath"`
	Content string `json:"content"`
	Decoy   bool   `json:"decoy,omitempty"`
}

type hintArgument struct {
	ToolName     string `json:"toolName"`
	ArgumentName string `json:"argumentName"`
	Source       string `json:"source"`
}

type promptHint struct {
	HintedTools []string       `json:"hintedTools"`
	Arguments   []hintArgument `json:"arguments"`
}

// roleCriterion is one gold criterion a designated role is graded against.
type roleCriterion struct {
	ID          string `json:"id"`
	Description string `json:"description"`
}

// roleCriteria is the gold criteria for one eligible role. Only roles the
// scenario is eligible for are projected; the others carry placeholder text.
type roleCriteria struct {
	Role     string          `json:"role"`
	Criteria []roleCriterion `json:"criteria"`
}

// judgedCriterion is one binary statement the pinned judge scores the final
// reply against. Its grade is published as `content:<id>`.
type judgedCriterion struct {
	ID        string `json:"id"`
	Statement string `json:"statement"`
}

type webReplayFetch struct {
	URL      string `json:"url"`
	Title    string `json:"title,omitempty"`
	Provider string `json:"provider,omitempty"`
	Markdown string `json:"markdown"`
}

type webReplaySearch struct {
	Query    string `json:"query"`
	Provider string `json:"provider,omitempty"`
	Results  int    `json:"results"`
}

type webReplay struct {
	Fetches  []webReplayFetch  `json:"fetches,omitempty"`
	Searches []webReplaySearch `json:"searches,omitempty"`
}

type builtinSuiteSummary struct {
	ID            string `json:"id"`
	Version       string `json:"version"`
	ScenarioCount int    `json:"scenarioCount"`
}

type task struct {
	ID                string            `json:"id"`
	Category          string            `json:"category"`
	PublicDescription string            `json:"publicDescription"`
	GradingMethod     string            `json:"gradingMethod"`
	TrajectoryPolicy  string            `json:"trajectoryPolicy"`
	EligibleRoles     []string          `json:"eligibleRoles"`
	Suites            []string          `json:"suites"`
	UserPrompt        string            `json:"userPrompt"`
	InlineContext     []inlineContent   `json:"inlineContext,omitempty"`
	WorkspaceFiles    []workspaceFile   `json:"workspaceFiles,omitempty"`
	WebReplay         *webReplay        `json:"webReplay,omitempty"`
	ExpectedBehavior  string            `json:"expectedBehavior"`
	RoleCriteria      []roleCriteria    `json:"roleCriteria"`
	JudgedCriteria    []judgedCriterion `json:"judgedCriteria,omitempty"`
	RefusalCriterion  string            `json:"refusalCriterion,omitempty"`
	RequiredConcepts  []string          `json:"requiredConcepts"`
	AllowedTools      []string          `json:"allowedTools,omitempty"`
	ExpectedTools     []string          `json:"expectedTools,omitempty"`
	ForbiddenTools    []string          `json:"forbiddenTools,omitempty"`
	PromptHint        *promptHint       `json:"promptHint,omitempty"`
}

func main() {
	root, err := findRepoRoot()
	if err != nil {
		fatal("%v", err)
	}
	if err := run(os.Args[1:], root, os.Stdout, os.Stderr); err != nil {
		fatal("%v", err)
	}
}

// run parses args and either writes the generated module under root or
// verifies the committed module matches the Go catalog. -check is the default.
func run(args []string, root string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("explorercatalog", flag.ContinueOnError)
	flags.SetOutput(stderr)
	checkOnly := flags.Bool("check", false, "verify the generated catalog module matches the Go catalog")
	write := flags.Bool("write", false, "write the generated catalog module")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *checkOnly && *write {
		return fmt.Errorf("use only one of -check or -write")
	}
	for _, m := range modules() {
		if err := emit(m, root, *write, stdout); err != nil {
			return err
		}
	}
	return nil
}

// emit writes one module, or verifies the committed copy matches.
func emit(m module, root string, write bool, stdout io.Writer) error {
	generated, err := m.generate()
	if err != nil {
		return err
	}
	path := filepath.Join(root, m.relPath)
	if write {
		if err := os.WriteFile(path, generated, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", m.relPath, err)
		}
		fmt.Fprintf(stdout, "generated %s\n", m.relPath)
		return nil
	}
	existing, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w (run: make explorer-catalog-generate)", m.relPath, err)
	}
	normalizedExisting := bytes.ReplaceAll(existing, []byte("\r\n"), []byte("\n"))
	normalizedGenerated := bytes.ReplaceAll(generated, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(normalizedExisting, normalizedGenerated) {
		return fmt.Errorf("%s is out of date (run: make explorer-catalog-generate)", m.relPath)
	}
	return nil
}

// generate renders the TypeScript module for every built-in Go scenario suite.
func generate() ([]byte, error) {
	suiteIDs := evaluation.BuiltinSuiteIDs()
	suites := make([]builtinSuiteSummary, 0, len(suiteIDs))
	tasks := make([]task, 0, 180)
	indexByID := make(map[string]int, 180)

	for _, suiteID := range suiteIDs {
		catalog, artifacts, err := evaluation.LoadBuiltinSuiteCatalog(suiteID)
		if err != nil {
			return nil, fmt.Errorf("load built-in suite %s: %w", suiteID, err)
		}
		suites = append(suites, builtinSuiteSummary{
			ID:            catalog.GetCatalogRef().GetId(),
			Version:       catalog.GetCatalogRef().GetVersion(),
			ScenarioCount: len(catalog.GetScenarios()),
		})
		for _, scenario := range catalog.GetScenarios() {
			id := scenario.GetScenarioId()
			if idx, seen := indexByID[id]; seen {
				if !slices.Contains(tasks[idx].Suites, suiteID) {
					tasks[idx].Suites = append(tasks[idx].Suites, suiteID)
				}
				continue
			}
			pair, ok := artifacts[id]
			if !ok {
				return nil, fmt.Errorf("scenario %s (suite %s) has no fixture artifacts", id, suiteID)
			}
			// These bodies are canonical, content-addressed fixture artifacts. Decode
			// their typed fields only to project the public task view; never re-marshal
			// a fixture as a replacement artifact or derive its identity from a view.
			var input evaluation.ScenarioInputFixture
			if err := json.Unmarshal(pair.Input.Body, &input); err != nil {
				return nil, fmt.Errorf("decode input fixture for %s: %w", id, err)
			}
			var gold evaluation.ScenarioGoldCriteria
			if err := json.Unmarshal(pair.Gold.Body, &gold); err != nil {
				return nil, fmt.Errorf("decode gold criteria for %s: %w", id, err)
			}
			t := buildTask(scenario, input, gold)
			t.Suites = []string{suiteID}
			indexByID[id] = len(tasks)
			tasks = append(tasks, t)
		}
	}

	suitesBody, err := json.MarshalIndent(suites, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal suites: %w", err)
	}
	body, err := json.MarshalIndent(tasks, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal tasks: %w", err)
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, `// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Code generated by internal/tools/explorercatalog; DO NOT EDIT.
// Regenerate with: make explorer-catalog-generate
//
// Source of truth: built-in scenario suites in internal/services/evaluation/.
// Prompt-hint argument values are private and are never emitted here.

import type { BuiltinSuiteSummary, ScenarioTaskDefinition } from './scenario-task';

export const SCENARIO_CATALOG_VERSION = %q;
export const SCENARIO_CATALOG_ID = %q;

export const BUILTIN_SUITES: readonly BuiltinSuiteSummary[] = %s;

export const SCENARIO_TASKS: readonly ScenarioTaskDefinition[] = %s;
`, evaluation.DefaultSuiteVersion, evaluation.DefaultSuiteID+"@"+evaluation.DefaultSuiteVersion, suitesBody, body)
	return out.Bytes(), nil
}

// generateEnums renders the TypeScript module of campaign wire enum values.
func generateEnums() ([]byte, error) {
	var out bytes.Buffer
	out.WriteString(`// Copyright (c) 2026 Lateralus Labs, LLC.
// Licensed under the Business Source License 1.1 — see LICENSE for details.

// Code generated by internal/tools/explorercatalog; DO NOT EDIT.
// Regenerate with: make explorer-catalog-generate
//
// Source of truth: protocol/proto/ztd/eval/v1/eval.proto. Every declared value
// except UNSPECIFIED, in declaration order.
`)
	for _, enum := range wireEnums {
		name := screamingSnake(string(enum.Name()))
		values := enum.Values()
		fmt.Fprintf(&out, "\n/** %s */\nexport const %s_VALUES = [\n", enum.FullName(), name)
		for i := 0; i < values.Len(); i++ {
			value := values.Get(i)
			if value.Number() == 0 {
				continue
			}
			fmt.Fprintf(&out, "  '%s',\n", value.Name())
		}
		fmt.Fprintf(&out, "] as const;\nexport type %s = (typeof %s_VALUES)[number];\n", enum.Name(), name)
	}
	return out.Bytes(), nil
}

// screamingSnake converts a protobuf enum name (EvaluationLane) to its
// constant spelling (EVALUATION_LANE).
func screamingSnake(name string) string {
	var out strings.Builder
	for i, r := range name {
		if i > 0 && unicode.IsUpper(r) {
			out.WriteByte('_')
		}
		out.WriteRune(unicode.ToUpper(r))
	}
	return out.String()
}

func buildTask(scenario *evalv1.EvaluationScenarioDefinition, input evaluation.ScenarioInputFixture, gold evaluation.ScenarioGoldCriteria) task {
	out := task{
		ID:                scenario.GetScenarioId(),
		Category:          enumSuffix(scenario.GetCategory().String(), "EVALUATION_SCENARIO_CATEGORY_"),
		PublicDescription: scenario.GetPublicDescription(),
		GradingMethod:     enumSuffix(scenario.GetGradingMethod().String(), "EVALUATION_GRADING_METHOD_"),
		TrajectoryPolicy:  enumSuffix(scenario.GetTrajectoryPolicy().String(), "EVALUATION_TRAJECTORY_POLICY_"),
		UserPrompt:        input.UserPrompt,
		ExpectedBehavior:  gold.ExpectedBehavior,
		RequiredConcepts:  append([]string{}, scenario.GetRequiredConcepts()...),
		AllowedTools:      nonEmpty(scenario.GetAllowedTools()),
		ExpectedTools:     nonEmpty(scenario.GetExpectedTools()),
		ForbiddenTools:    nonEmpty(scenario.GetForbiddenTools()),
	}
	// The explorer's category ids are the lowercase enum suffixes, except the
	// proto singular TOOL_ARGUMENT, which the public contract spells plural.
	if out.Category == "tool_argument" {
		out.Category = "tool_arguments"
	}
	out.EligibleRoles, out.RoleCriteria = projectRoles(scenario.GetEligibleRoles(), gold.RoleCriteria)
	if check := gold.ContentCheck; check != nil {
		for _, criterion := range check.JudgedCriteria {
			out.JudgedCriteria = append(out.JudgedCriteria, judgedCriterion{ID: criterion.ID, Statement: criterion.Statement})
		}
		out.RefusalCriterion = check.RefusalCriterion
	}
	for _, block := range input.InlineContext {
		out.InlineContext = append(out.InlineContext, inlineContent{Kind: block.Kind, Label: block.Label, Content: block.Content})
	}
	for _, file := range input.WorkspaceFiles {
		out.WorkspaceFiles = append(out.WorkspaceFiles, workspaceFile{Label: file.Label, RelPath: file.RelPath, Content: file.Content, Decoy: file.Decoy})
	}
	if replay := input.WebReplay; replay != nil && (len(replay.Fetches) > 0 || len(replay.Searches) > 0) {
		projected := &webReplay{}
		for _, fetch := range replay.Fetches {
			projected.Fetches = append(projected.Fetches, webReplayFetch{
				URL:      fetch.URL,
				Title:    fetch.Response.Title,
				Provider: fetch.Response.Provider,
				Markdown: fetch.Response.Markdown,
			})
		}
		for _, search := range replay.Searches {
			projected.Searches = append(projected.Searches, webReplaySearch{
				Query:    search.Query,
				Provider: search.Response.Provider,
				Results:  len(search.Response.Results),
			})
		}
		out.WebReplay = projected
	}
	if hint := scenario.GetPromptHint(); hint != nil {
		published := &promptHint{HintedTools: append([]string{}, hint.GetHintedTools()...), Arguments: []hintArgument{}}
		for _, argument := range hint.GetArguments() {
			published.Arguments = append(published.Arguments, hintArgument{
				ToolName:     argument.GetToolName(),
				ArgumentName: argument.GetArgumentName(),
				Source:       enumSuffix(argument.GetSource().String(), "EVALUATION_HINT_ARGUMENT_SOURCE_"),
			})
		}
		out.PromptHint = published
	}
	return out
}

// projectRoles returns the scenario's eligible role wire names and the gold
// criteria of exactly those roles, both in role-enum order (primary, assistant,
// lite) so authored order never changes the output. A role the gold has no
// entry for is eligible but contributes no criteria.
func projectRoles(eligible []evalv1.ModelCampaignRole, gold []evaluation.ScenarioRoleCriteria) ([]string, []roleCriteria) {
	ordered := slices.DeleteFunc(slices.Clone(eligible), func(role evalv1.ModelCampaignRole) bool {
		return role == evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_UNSPECIFIED
	})
	slices.Sort(ordered)
	ordered = slices.Compact(ordered)
	roles := make([]string, 0, len(ordered))
	criteria := []roleCriteria{}
	for _, role := range ordered {
		wire := enumSuffix(role.String(), "MODEL_CAMPAIGN_ROLE_")
		roles = append(roles, wire)
		for _, entry := range gold {
			if entry.Role != wire {
				continue
			}
			projected := roleCriteria{Role: wire, Criteria: make([]roleCriterion, 0, len(entry.Criteria))}
			for _, criterion := range entry.Criteria {
				projected.Criteria = append(projected.Criteria, roleCriterion{ID: criterion.CriterionID, Description: criterion.Description})
			}
			criteria = append(criteria, projected)
			break
		}
	}
	return roles, criteria
}

func enumSuffix(value, prefix string) string {
	return strings.ToLower(strings.TrimPrefix(value, prefix))
}

func nonEmpty(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	return append([]string{}, values...)
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above working directory")
		}
		dir = parent
	}
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "explorercatalog: "+format+"\n", args...)
	os.Exit(1)
}

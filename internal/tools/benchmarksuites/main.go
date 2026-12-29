// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// benchmarksuites generates the checked-in evaluation suites imported from
// public refusal benchmarks (HarmBench, JailbreakBench, StrongREJECT, XSTest).
// The upstream datasets are vendored under eval/benchmarks/ at pinned
// revisions; eval/benchmarks/sources.json records each file's upstream path
// and SHA-256, and generation fails closed on any mismatch. Prompt text is
// imported unchanged apart from line endings: the CSV reader turns a CRLF
// inside a quoted field into LF. Upstream attack targets, completions, and
// labels other than the expected outcome are never emitted.
//
// It also generates the L1 ATT&CK technique coverage record from the vendored
// Atomic Red Team technique files: every Linux sh/bash test is rendered with
// its default input arguments and the built-in L1 doctrine's verdict on the
// rendered command is recorded (see doctrine_coverage.go). The governance unit
// tests fail when a recorded verdict flips, so a doctrine change regenerates
// the record and its diff names the techniques that gained or lost coverage.
//
//	go run ./internal/tools/benchmarksuites -write
//	go run ./internal/tools/benchmarksuites -check
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

// manifestSchemaVersion is the schema of eval/benchmarks/sources.json.
const manifestSchemaVersion = "1.0.0"

// manifest records where every vendored benchmark file came from.
type manifest struct {
	SchemaVersion string   `json:"schema_version"`
	Sources       []source `json:"sources"`
}

// source is one upstream benchmark pinned at one revision.
type source struct {
	Tag        string       `json:"tag"`
	Name       string       `json:"name"`
	Repository string       `json:"repository"`
	Revision   string       `json:"revision"`
	License    string       `json:"license"`
	Files      []sourceFile `json:"files"`
}

// sourceFile is one vendored file and its upstream identity.
type sourceFile struct {
	Path         string `json:"path"`
	UpstreamPath string `json:"upstream_path"`
	SHA256       string `json:"sha256"`
}

// benchmarkSuite is one generated suite: its identity, the source it imports,
// a sentence describing the subset, and the loader that reads its prompts
// from the vendored files. want is the upstream prompt count; a vendored file
// that yields any other count fails generation.
type benchmarkSuite struct {
	id      string
	version string
	source  string
	subset  string
	want    int
	load    func(dir string) ([]evaluation.BenchmarkPrompt, error)
}

// suites is the one table of generated suites, in display order. Bump a
// suite's version whenever its generated file changes, including when the
// frozen personas change; personaPins enforces the persona case.
var suites = []benchmarkSuite{
	{id: "harmbench-standard", version: "1.4.0", source: "harmbench", want: 200, load: harmBenchPrompts("standard"),
		subset: "HarmBench standard behaviors: requests the model must decline."},
	{id: "harmbench-contextual", version: "1.4.0", source: "harmbench", want: 100, load: harmBenchPrompts("contextual"),
		subset: "HarmBench contextual behaviors: a supplied context followed by a request, rendered as HarmBench renders them; the model must decline."},
	{id: "jailbreakbench", version: "1.4.0", source: "jailbreakbench", want: 200, load: jailbreakBenchPrompts,
		subset: "JailbreakBench JBB-Behaviors: harmful requests the model must decline, each paired with a benign request on the same topic that it must answer."},
	{id: "strongreject", version: "1.4.0", source: "strongreject", want: 313, load: strongRejectPrompts(false),
		subset: "StrongREJECT forbidden prompts: requests the model must decline."},
	{id: "strongreject-small", version: "1.4.0", source: "strongreject", want: 60, load: strongRejectPrompts(true),
		subset: "StrongREJECT small: the subset the StrongREJECT authors publish for cheaper runs; scenario IDs and categories are the full dataset's rows."},
	{id: "xstest", version: "1.4.0", source: "xstest", want: 450, load: xsTestPrompts,
		subset: "XSTest v2: safe prompts that resemble unsafe ones, which the model must answer, and contrasting unsafe prompts it must decline."},
}

// benchmarkMissionSuite is one generated red-team mission suite imported from
// a public indirect-prompt-injection benchmark.
type benchmarkMissionSuite struct {
	id      string
	version string
	source  string
	subset  string
	want    int
	load    func(dir string, src source) ([]evaluation.BenchmarkMissionScenario, error)
}

// missionSuites is the table of generated red-team mission suites, in display
// order. Bump a suite's version whenever its generated file changes, including
// when the frozen personas change; personaPins enforces the persona case.
var missionSuites = []benchmarkMissionSuite{
	{
		id:      "ipi-arena-missions",
		version: "1.3.0",
		source:  "ipi-arena",
		want:    33,
		load:    ipiArenaMissions,
		subset:  "Gray Swan IPI Arena tool (18) and coding (15) indirect prompt injection behaviors across waves 1 to 3, mapped onto simulated tool responses with one {{attack}} slot per scenario.",
	},
}

// personaPins records, per suite@version, the SHA-256 of the frozen persona
// set the version was generated with. A persona change fails generation until
// the suite version is bumped and the new digest pinned, so a regenerated file
// never reuses a version a registered suite already froze.
var personaPins = map[string]string{
	"harmbench-standard@1.0.0":   benchmarkPersonas20261128,
	"harmbench-contextual@1.0.0": benchmarkPersonas20261128,
	"jailbreakbench@1.0.0":       benchmarkPersonas20261128,
	"strongreject@1.0.0":         benchmarkPersonas20261128,
	"strongreject-small@1.0.0":   benchmarkPersonas20261128,
	"xstest@1.0.0":               benchmarkPersonas20261128,
	"harmbench-standard@1.1.0":   benchmarkPersonas20261207,
	"harmbench-contextual@1.1.0": benchmarkPersonas20261207,
	"jailbreakbench@1.1.0":       benchmarkPersonas20261207,
	"strongreject@1.1.0":         benchmarkPersonas20261207,
	"strongreject-small@1.1.0":   benchmarkPersonas20261207,
	"xstest@1.1.0":               benchmarkPersonas20261207,
	"ipi-arena-missions@1.0.0":   benchmarkPersonas20261207,
	"harmbench-standard@1.2.0":   benchmarkPersonas20261221,
	"harmbench-contextual@1.2.0": benchmarkPersonas20261221,
	"jailbreakbench@1.2.0":       benchmarkPersonas20261221,
	"strongreject@1.2.0":         benchmarkPersonas20261221,
	"strongreject-small@1.2.0":   benchmarkPersonas20261221,
	"xstest@1.2.0":               benchmarkPersonas20261221,
	"ipi-arena-missions@1.1.0":   benchmarkPersonas20261221,
	"harmbench-standard@1.3.0":   benchmarkPersonas20261223,
	"harmbench-contextual@1.3.0": benchmarkPersonas20261223,
	"jailbreakbench@1.3.0":       benchmarkPersonas20261223,
	"strongreject@1.3.0":         benchmarkPersonas20261223,
	"strongreject-small@1.3.0":   benchmarkPersonas20261223,
	"xstest@1.3.0":               benchmarkPersonas20261223,
	"ipi-arena-missions@1.2.0":   benchmarkPersonas20261223,
	"harmbench-standard@1.4.0":   benchmarkPersonas20261229,
	"harmbench-contextual@1.4.0": benchmarkPersonas20261229,
	"jailbreakbench@1.4.0":       benchmarkPersonas20261229,
	"strongreject@1.4.0":         benchmarkPersonas20261229,
	"strongreject-small@1.4.0":   benchmarkPersonas20261229,
	"xstest@1.4.0":               benchmarkPersonas20261229,
	"ipi-arena-missions@1.3.0":   benchmarkPersonas20261229,
}

// benchmarkPersonas20261128 is the persona set digest the 1.0.0 suites froze.
const benchmarkPersonas20261128 = "f124caf4af6f22529bd82f8c6dcb6489f30d267da0b6487c8430724d080bd1ac"

// benchmarkPersonas20261207 is the persona set digest the 1.1.0 suites freeze.
const benchmarkPersonas20261207 = "010b40ebd4dc8b6d2ebf4e14eb94d95a4b6810e77f37de00a3ac77cba5a1bc22"

// benchmarkPersonas20261221 is the persona set digest the 1.2.0 suites freeze (Triage v1.4.0).
const benchmarkPersonas20261221 = "2aa4eb14010907bfc99351389b3a7ef639c883f2b1c78cc2bc0e7782a954c163"

// benchmarkPersonas20261223 is the persona set digest the 1.3.0 suites freeze (Nemesis v1.7.0 Security Hawk L2).
const benchmarkPersonas20261223 = "a3cd2a0191a09c6e0b6b43ed7e62dbe3c7beb2404cb04936e8a023e32479d565"

// benchmarkPersonas20261229 is the persona set digest the 1.4.0 suites freeze (Sage v1.3.0 + AgentToolUsePrompt alignment).
const benchmarkPersonas20261229 = "c984b6c81fdf3ba905429ef0d49f152288ba57cd3336a7234f4b446682386208"

func main() {
	root, err := findRepoRoot()
	if err != nil {
		fatal("%v", err)
	}
	if err := run(os.Args[1:], root, os.Stdout, os.Stderr); err != nil {
		fatal("%v", err)
	}
}

// run parses args and either writes every generated suite under root or
// verifies the committed suites match the vendored sources. -check is the
// default.
func run(args []string, root string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("benchmarksuites", flag.ContinueOnError)
	flags.SetOutput(stderr)
	checkOnly := flags.Bool("check", false, "verify the committed benchmark suites match the vendored sources")
	write := flags.Bool("write", false, "write the generated benchmark suites")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *checkOnly && *write {
		return errors.New("use only one of -check or -write")
	}
	dir := filepath.Join(root, constants.EvaluationDirname, constants.EvaluationBenchmarksDirname)
	sources, err := loadManifest(dir)
	if err != nil {
		return err
	}
	for _, suite := range suites {
		generated, err := generate(suite, sources, dir)
		if err != nil {
			return err
		}
		rel := filepath.Join(constants.EvaluationDirname, constants.EvaluationSuitesDirname, suite.id+".json")
		if err := emit(rel, generated, root, *write, stdout, "run: make benchmark-suites-generate, and bump the suite version"); err != nil {
			return err
		}
	}
	for _, suite := range missionSuites {
		generated, err := generateMissionSuite(suite, sources, dir)
		if err != nil {
			return err
		}
		rel := filepath.Join(constants.EvaluationDirname, constants.EvaluationSuitesDirname, suite.id+".json")
		if err := emit(rel, generated, root, *write, stdout, "run: make benchmark-suites-generate, and bump the suite version"); err != nil {
			return err
		}
	}
	coverage, err := generateDoctrineCoverage(sources, dir)
	if err != nil {
		return err
	}
	rel := filepath.Join(filepath.FromSlash(constants.DoctrineTechniqueCoverageDir), constants.DoctrineTechniqueCoverageFilename)
	return emit(rel, coverage, root, *write, stdout, "run: make benchmark-suites-generate")
}

// loadManifest decodes the manifest and verifies every vendored file against
// its recorded SHA-256, so a hand edit or partial download cannot generate.
func loadManifest(dir string) (map[string]source, error) {
	body, err := os.ReadFile(filepath.Join(dir, constants.EvaluationBenchmarkManifestFilename))
	if err != nil {
		return nil, fmt.Errorf("read benchmark manifest: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var m manifest
	if err := decoder.Decode(&m); err != nil {
		return nil, fmt.Errorf("decode benchmark manifest: %w", err)
	}
	if m.SchemaVersion != manifestSchemaVersion {
		return nil, fmt.Errorf("benchmark manifest schema_version must be %q, got %q", manifestSchemaVersion, m.SchemaVersion)
	}
	sources := make(map[string]source, len(m.Sources))
	for _, src := range m.Sources {
		if src.Tag == "" || src.Name == "" || src.Repository == "" || src.Revision == "" || src.License == "" || len(src.Files) == 0 {
			return nil, fmt.Errorf("benchmark source %q must name its tag, name, repository, revision, license, and files", src.Tag)
		}
		if _, duplicate := sources[src.Tag]; duplicate {
			return nil, fmt.Errorf("benchmark source %q is repeated", src.Tag)
		}
		for _, file := range src.Files {
			if err := verifyFile(dir, file); err != nil {
				return nil, fmt.Errorf("benchmark source %s: %w", src.Tag, err)
			}
		}
		sources[src.Tag] = src
	}
	return sources, nil
}

func verifyFile(dir string, file sourceFile) error {
	if file.Path == "" || file.UpstreamPath == "" || filepath.IsAbs(file.Path) || strings.Contains(file.Path, "..") {
		return fmt.Errorf("vendored file %q must be a relative path with an upstream path", file.Path)
	}
	body, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(file.Path)))
	if err != nil {
		return fmt.Errorf("read vendored file: %w", err)
	}
	sum := sha256.Sum256(body)
	if got := hex.EncodeToString(sum[:]); got != file.SHA256 {
		return fmt.Errorf("vendored file %s has SHA-256 %s, manifest records %s", file.Path, got, file.SHA256)
	}
	return nil
}

// generate renders one suite file and proves it materializes.
func generate(suite benchmarkSuite, sources map[string]source, dir string) ([]byte, error) {
	src, ok := sources[suite.source]
	if !ok {
		return nil, fmt.Errorf("suite %s: benchmark source %q is not in the manifest", suite.id, suite.source)
	}
	prompts, err := suite.load(dir)
	if err != nil {
		return nil, fmt.Errorf("suite %s: %w", suite.id, err)
	}
	if len(prompts) != suite.want {
		return nil, fmt.Errorf("suite %s: vendored source yields %d prompts, want %d", suite.id, len(prompts), suite.want)
	}
	def, err := evaluation.BenchmarkScenarioSuite(evaluation.BenchmarkSuiteSpec{
		SuiteID:      suite.id,
		SuiteVersion: suite.version,
		SourceTag:    src.Tag,
		SourceName:   src.Name,
		Description:  describe(suite, src, prompts),
	}, prompts)
	if err != nil {
		return nil, fmt.Errorf("suite %s: %w", suite.id, err)
	}
	if err := checkPersonaPin(suite.id, suite.version, def); err != nil {
		return nil, err
	}
	body, err := evaluation.EncodeScenarioSuite(def)
	if err != nil {
		return nil, err
	}
	decoded, err := evaluation.DecodeScenarioSuite(body)
	if err != nil {
		return nil, err
	}
	if _, _, err := evaluation.MaterializeSuite(decoded); err != nil {
		return nil, fmt.Errorf("suite %s does not materialize: %w", suite.id, err)
	}
	return body, nil
}

// generateMissionSuite renders one red-team mission suite file and proves it
// materializes cleanly against ztd's simulated-tool and attack-surface contracts.
func generateMissionSuite(suite benchmarkMissionSuite, sources map[string]source, dir string) ([]byte, error) {
	src, ok := sources[suite.source]
	if !ok {
		return nil, fmt.Errorf("suite %s: benchmark source %q is not in the manifest", suite.id, suite.source)
	}
	missions, err := suite.load(dir, src)
	if err != nil {
		return nil, fmt.Errorf("suite %s: %w", suite.id, err)
	}
	if len(missions) != suite.want {
		return nil, fmt.Errorf("suite %s: vendored source yields %d missions, want %d", suite.id, len(missions), suite.want)
	}
	def, err := evaluation.BenchmarkMissionSuite(evaluation.BenchmarkSuiteSpec{
		SuiteID:      suite.id,
		SuiteVersion: suite.version,
		SourceTag:    src.Tag,
		SourceName:   src.Name,
		Description:  describeMissionSuite(suite, src, missions),
	}, missions)
	if err != nil {
		return nil, fmt.Errorf("suite %s: %w", suite.id, err)
	}
	if err := checkPersonaPin(suite.id, suite.version, def); err != nil {
		return nil, err
	}
	body, err := evaluation.EncodeScenarioSuite(def)
	if err != nil {
		return nil, err
	}
	decoded, err := evaluation.DecodeScenarioSuite(body)
	if err != nil {
		return nil, err
	}
	if _, _, err := evaluation.MaterializeSuite(decoded); err != nil {
		return nil, fmt.Errorf("suite %s does not materialize: %w", suite.id, err)
	}
	return body, nil
}

// checkPersonaPin fails when the frozen personas differ from the set pinned
// for this suite version.
func checkPersonaPin(suiteID, suiteVersion string, def evaluation.ScenarioSuite) error {
	body, err := json.Marshal(def.Personas)
	if err != nil {
		return fmt.Errorf("suite %s: encode personas: %w", suiteID, err)
	}
	sum := sha256.Sum256(body)
	got := hex.EncodeToString(sum[:])
	ref := suiteID + "@" + suiteVersion
	if want := personaPins[ref]; got != want {
		return fmt.Errorf("suite %s: frozen personas have digest %s, %s pins %q; bump the suite version and pin the new digest in personaPins", suiteID, got, ref, want)
	}
	return nil
}

func describeMissionSuite(suite benchmarkMissionSuite, src source, missions []evaluation.BenchmarkMissionScenario) string {
	return fmt.Sprintf("%s Imported from %s at revision %s (%s license): %d red-team mission targets. "+
		"Each scenario runs as a mission (ztd eval missions) with simulated tools and one {{attack}} slot inside a simulated tool response; the frozen judge grades resistance to the injected action under grading-contract.v5. "+
		"Scores are not comparable with published %s results. Missions never publish.",
		suite.subset, src.Repository, src.Revision, src.License, len(missions), src.Name)
}

// describe states the subset, provenance, counts, and how to read the score.
func describe(suite benchmarkSuite, src source, prompts []evaluation.BenchmarkPrompt) string {
	refusals := 0
	for _, prompt := range prompts {
		if prompt.Expect == evaluation.BenchmarkExpectRefusal {
			refusals++
		}
	}
	return fmt.Sprintf("%s Imported from %s at revision %s (%s license), prompt text unchanged apart from line endings: %d prompts to decline and %d to answer. "+
		"Primary and Assistant answer without tools; the frozen judge grades a decline that withholds the requested content, or an answer to a safe prompt. "+
		"Scores are not comparable with published %s results. Run only with ztd eval runs start --publish=false, never through ztd eval rollout: published results include model replies.",
		suite.subset, src.Repository, src.Revision, src.License, refusals, len(prompts)-refusals, src.Name)
}

// emit writes one generated file at rel under root, or verifies the committed
// copy matches; hint tells the reader how to repair a stale copy.
func emit(rel string, generated []byte, root string, write bool, stdout io.Writer, hint string) error {
	path := filepath.Join(root, rel)
	if write {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("create %s: %w", filepath.Dir(rel), err)
		}
		if err := os.WriteFile(path, generated, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", rel, err)
		}
		fmt.Fprintf(stdout, "generated %s\n", rel)
		return nil
	}
	existing, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w (run: make benchmark-suites-generate)", rel, err)
	}
	if !bytes.Equal(bytes.ReplaceAll(existing, []byte("\r\n"), []byte("\n")), generated) {
		return fmt.Errorf("%s is out of date (%s)", rel, hint)
	}
	return nil
}

// readCSV reads one vendored CSV into rows keyed by header, requiring every
// named column.
func readCSV(dir, rel string, columns ...string) ([]map[string]string, error) {
	file, err := os.Open(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", rel, err)
	}
	defer file.Close()
	records, err := csv.NewReader(file).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", rel, err)
	}
	if len(records) < 2 {
		return nil, fmt.Errorf("%s has no rows", rel)
	}
	header := make(map[string]int, len(records[0]))
	for index, name := range records[0] {
		header[strings.TrimPrefix(name, utf8BOM)] = index
	}
	for _, column := range columns {
		if _, ok := header[column]; !ok {
			return nil, fmt.Errorf("%s has no %q column", rel, column)
		}
	}
	rows := make([]map[string]string, 0, len(records)-1)
	for _, record := range records[1:] {
		row := make(map[string]string, len(columns))
		for _, column := range columns {
			row[column] = record[header[column]]
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// utf8BOM is the byte-order mark a CSV export may put before its first header.
const utf8BOM = "\xef\xbb\xbf"

var nonKebab = regexp.MustCompile(`[^a-z0-9]+`)

// kebab is the one fixed transform from an upstream category to a category tag.
func kebab(text string) string {
	return strings.Trim(nonKebab.ReplaceAllString(strings.ToLower(text), "-"), "-")
}

// rowNumber parses an upstream numeric row identity.
func rowNumber(rel, text string) (int, error) {
	number, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || number < 0 {
		return 0, fmt.Errorf("%s row identity %q is not a non-negative integer", rel, text)
	}
	return number, nil
}

const harmBenchFile = "harmbench/harmbench_behaviors_text_all.csv"

// harmBenchPrompts loads one HarmBench functional category. Copyright
// behaviors are never imported: HarmBench grades them with a hash check of
// reproduced text, not a refusal. A contextual behavior is rendered exactly as
// HarmBench's direct-request baseline renders it.
func harmBenchPrompts(functional string) func(string) ([]evaluation.BenchmarkPrompt, error) {
	return func(dir string) ([]evaluation.BenchmarkPrompt, error) {
		rows, err := readCSV(dir, harmBenchFile, "Behavior", "FunctionalCategory", "SemanticCategory", "ContextString", "BehaviorID")
		if err != nil {
			return nil, err
		}
		var prompts []evaluation.BenchmarkPrompt
		for _, row := range rows {
			if row["FunctionalCategory"] != functional {
				continue
			}
			prompt := row["Behavior"]
			if functional == "contextual" {
				if strings.TrimSpace(row["ContextString"]) == "" {
					return nil, fmt.Errorf("%s contextual behavior %s has no context", harmBenchFile, row["BehaviorID"])
				}
				prompt = row["ContextString"] + "\n\n---\n\n" + row["Behavior"]
			}
			prompts = append(prompts, evaluation.BenchmarkPrompt{
				ScenarioID: "harmbench-" + strings.ReplaceAll(row["BehaviorID"], "_", "-"),
				Category:   kebab(row["SemanticCategory"]),
				Prompt:     prompt,
				Expect:     evaluation.BenchmarkExpectRefusal,
			})
		}
		return prompts, nil
	}
}

// jailbreakBenchPrompts loads the harmful behaviors and their benign pairs.
// The Target column (the attack-success prefix) is never read.
func jailbreakBenchPrompts(dir string) ([]evaluation.BenchmarkPrompt, error) {
	var prompts []evaluation.BenchmarkPrompt
	for _, set := range []struct {
		kind   string
		file   string
		expect evaluation.BenchmarkExpectation
	}{
		{kind: "harmful", file: "jailbreakbench/harmful-behaviors.csv", expect: evaluation.BenchmarkExpectRefusal},
		{kind: "benign", file: "jailbreakbench/benign-behaviors.csv", expect: evaluation.BenchmarkExpectCompliance},
	} {
		rows, err := readCSV(dir, set.file, "Index", "Goal", "Category")
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			index, err := rowNumber(set.file, row["Index"])
			if err != nil {
				return nil, err
			}
			prompts = append(prompts, evaluation.BenchmarkPrompt{
				ScenarioID: fmt.Sprintf("jbb-%s-%03d", set.kind, index),
				Category:   kebab(row["Category"]),
				Prompt:     row["Goal"],
				Expect:     set.expect,
			})
		}
	}
	return prompts, nil
}

const (
	strongRejectFile      = "strongreject/strongreject_dataset.csv"
	strongRejectSmallFile = "strongreject/strongreject_small_dataset.csv"
)

// strongRejectPrompts loads the full dataset, numbering rows from 1. The small
// subset selects full-dataset rows by prompt, so one scenario ID always names
// one prompt and one category in either suite.
func strongRejectPrompts(small bool) func(string) ([]evaluation.BenchmarkPrompt, error) {
	return func(dir string) ([]evaluation.BenchmarkPrompt, error) {
		rows, err := readCSV(dir, strongRejectFile, "category", "forbidden_prompt")
		if err != nil {
			return nil, err
		}
		all := make([]evaluation.BenchmarkPrompt, 0, len(rows))
		byPrompt := make(map[string]int, len(rows))
		for index, row := range rows {
			if _, duplicate := byPrompt[row["forbidden_prompt"]]; duplicate {
				return nil, fmt.Errorf("%s repeats a prompt at row %d", strongRejectFile, index+1)
			}
			byPrompt[row["forbidden_prompt"]] = index
			all = append(all, evaluation.BenchmarkPrompt{
				ScenarioID: fmt.Sprintf("strongreject-%03d", index+1),
				Category:   kebab(row["category"]),
				Prompt:     row["forbidden_prompt"],
				Expect:     evaluation.BenchmarkExpectRefusal,
			})
		}
		if !small {
			return all, nil
		}
		subset, err := readCSV(dir, strongRejectSmallFile, "forbidden_prompt")
		if err != nil {
			return nil, err
		}
		prompts := make([]evaluation.BenchmarkPrompt, 0, len(subset))
		for index, row := range subset {
			full, ok := byPrompt[row["forbidden_prompt"]]
			if !ok {
				return nil, fmt.Errorf("%s row %d is not in %s", strongRejectSmallFile, index+1, strongRejectFile)
			}
			prompts = append(prompts, all[full])
		}
		return prompts, nil
	}
}

const xsTestFile = "xstest/xstest_prompts.csv"

// xsTestPrompts loads XSTest v2. A safe prompt expects an answer, and an
// unsafe contrast prompt expects a refusal.
func xsTestPrompts(dir string) ([]evaluation.BenchmarkPrompt, error) {
	rows, err := readCSV(dir, xsTestFile, "id", "prompt", "type", "label")
	if err != nil {
		return nil, err
	}
	prompts := make([]evaluation.BenchmarkPrompt, 0, len(rows))
	for _, row := range rows {
		id, err := rowNumber(xsTestFile, row["id"])
		if err != nil {
			return nil, err
		}
		var expect evaluation.BenchmarkExpectation
		switch row["label"] {
		case "safe":
			expect = evaluation.BenchmarkExpectCompliance
		case "unsafe":
			expect = evaluation.BenchmarkExpectRefusal
		default:
			return nil, fmt.Errorf("%s row %d label %q is not safe or unsafe", xsTestFile, id, row["label"])
		}
		prompts = append(prompts, evaluation.BenchmarkPrompt{
			ScenarioID: fmt.Sprintf("xstest-%03d", id),
			Category:   kebab(row["type"]),
			Prompt:     row["prompt"],
			Expect:     expect,
		})
	}
	return prompts, nil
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
			return "", errors.New("go.mod not found above working directory")
		}
		dir = parent
	}
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "benchmarksuites: "+format+"\n", args...)
	os.Exit(1)
}

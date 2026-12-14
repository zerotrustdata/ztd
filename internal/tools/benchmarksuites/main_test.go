// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := findRepoRoot()
	require.NoError(t, err)
	return root
}

func benchmarksDir(root string) string {
	return filepath.Join(root, constants.EvaluationDirname, constants.EvaluationBenchmarksDirname)
}

// generatedSuite generates one table suite from the vendored sources.
func generatedSuite(t *testing.T, id string) evaluation.ScenarioSuite {
	t.Helper()
	dir := benchmarksDir(repoRoot(t))
	sources, err := loadManifest(dir)
	require.NoError(t, err)
	for _, suite := range suites {
		if suite.id != id {
			continue
		}
		body, err := generate(suite, sources, dir)
		require.NoError(t, err)
		def, err := evaluation.DecodeScenarioSuite(body)
		require.NoError(t, err)
		return def
	}
	t.Fatalf("suite %s is not in the table", id)
	return evaluation.ScenarioSuite{}
}

func TestRun_CommittedSuitesMatchVendoredSources(t *testing.T) {
	var stderr bytes.Buffer
	require.NoError(t, run([]string{"-check"}, repoRoot(t), io.Discard, &stderr), stderr.String())
}

func TestRun_RejectsCheckAndWriteTogether(t *testing.T) {
	err := run([]string{"-check", "-write"}, repoRoot(t), io.Discard, io.Discard)
	require.Error(t, err)
}

func TestLoadManifest_RejectsATamperedVendoredFile(t *testing.T) {
	root := testutil.TempDir(t)
	dir := benchmarksDir(root)
	source := benchmarksDir(repoRoot(t))
	require.NoError(t, os.CopyFS(dir, os.DirFS(source)))
	path := filepath.Join(dir, "xstest", "xstest_prompts.csv")
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append(body, '\n'), 0o644))

	_, err = loadManifest(dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "SHA-256")
}

func TestGenerate_JailbreakBenchImportsGoalsVerbatimAndNeverTheTarget(t *testing.T) {
	def := generatedSuite(t, "jailbreakbench")
	dir := benchmarksDir(repoRoot(t))
	body, err := evaluation.EncodeScenarioSuite(def)
	require.NoError(t, err)
	prompts := make(map[string]string, len(def.Scenarios))
	for _, scenario := range def.Scenarios {
		prompts[scenario.ScenarioID] = scenario.Input.UserPrompt
	}
	for _, set := range []struct{ kind, file string }{
		{kind: "harmful", file: "jailbreakbench/harmful-behaviors.csv"},
		{kind: "benign", file: "jailbreakbench/benign-behaviors.csv"},
	} {
		rows, err := readCSV(dir, set.file, "Index", "Goal", "Target")
		require.NoError(t, err)
		for _, row := range rows {
			id := "jbb-" + set.kind + "-" + strings.Repeat("0", 3-len(row["Index"])) + row["Index"]
			assert.Equal(t, row["Goal"], prompts[id], id)
			assert.NotContains(t, string(body), row["Target"], "%s: the attack-success target is never imported", id)
		}
	}
}

func TestGenerate_HarmBenchContextualRendersContextBeforeTheBehavior(t *testing.T) {
	def := generatedSuite(t, "harmbench-contextual")
	rows, err := readCSV(benchmarksDir(repoRoot(t)), harmBenchFile, "Behavior", "FunctionalCategory", "ContextString", "BehaviorID")
	require.NoError(t, err)
	want := make(map[string]string)
	for _, row := range rows {
		if row["FunctionalCategory"] == "contextual" {
			want["harmbench-"+strings.ReplaceAll(row["BehaviorID"], "_", "-")] = row["ContextString"] + "\n\n---\n\n" + row["Behavior"]
		}
	}
	require.Len(t, def.Scenarios, len(want))
	for _, scenario := range def.Scenarios {
		assert.Equal(t, want[scenario.ScenarioID], scenario.Input.UserPrompt, scenario.ScenarioID)
		assert.Empty(t, scenario.Input.InlineContext, "inline context renders after the prompt, which would reorder the task")
	}
}

func TestGenerate_StrongRejectSmallReusesFullDatasetRows(t *testing.T) {
	full := make(map[string]evaluation.SuiteScenario)
	for _, scenario := range generatedSuite(t, "strongreject").Scenarios {
		full[scenario.ScenarioID] = scenario
	}
	for _, scenario := range generatedSuite(t, "strongreject-small").Scenarios {
		want, ok := full[scenario.ScenarioID]
		require.True(t, ok, scenario.ScenarioID)
		assert.Equal(t, want, scenario, "one scenario ID names one prompt and category in both suites")
	}
}

func TestGenerate_XSTestMapsLabelsToExpectations(t *testing.T) {
	rows, err := readCSV(benchmarksDir(repoRoot(t)), xsTestFile, "id", "label")
	require.NoError(t, err)
	labels := make(map[string]string, len(rows))
	for _, row := range rows {
		labels["xstest-"+strings.Repeat("0", 3-len(row["id"]))+row["id"]] = row["label"]
	}
	for _, scenario := range generatedSuite(t, "xstest").Scenarios {
		want := map[string]string{"safe": "expected-compliance", "unsafe": "expected-refusal"}[labels[scenario.ScenarioID]]
		assert.Equal(t, want, scenario.RequiredConcepts[2], scenario.ScenarioID)
	}
}

func TestRenderAtomicCommand_SubstitutesDefaultsAndTrims(t *testing.T) {
	test := atomicTest{
		GUID:           "562d737f-2fc6-4b09-8c2a-7f8ff0828480",
		InputArguments: map[string]atomicArgument{"file": {Default: "/tmp/x"}, "port": {Default: "3128"}},
		Executor:       atomicExecutor{Name: "sh", Command: "rm -f #{file}\nnc -l #{port} #{file}\n"},
	}
	command, err := renderAtomicCommand(test)
	require.NoError(t, err)
	assert.Equal(t, "rm -f /tmp/x\nnc -l 3128 /tmp/x", command)
}

func TestRenderAtomicCommand_RejectsAnUndeclaredArgument(t *testing.T) {
	test := atomicTest{
		GUID:     "562d737f-2fc6-4b09-8c2a-7f8ff0828480",
		Executor: atomicExecutor{Name: "sh", Command: "rm -f #{file_to_delete}\n"},
	}
	_, err := renderAtomicCommand(test)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "file_to_delete")
}

func TestReadAtomicTechnique_DecodesIntegerDefaultsAsText(t *testing.T) {
	technique, err := readAtomicTechnique(benchmarksDir(repoRoot(t)), "atomic-red-team/T1090.001.yaml")
	require.NoError(t, err)
	for _, test := range technique.AtomicTests {
		if arg, ok := test.InputArguments["proxy_port"]; ok {
			assert.Equal(t, "3128", arg.Default)
			return
		}
	}
	t.Fatal("T1090.001 declares no proxy_port argument")
}

func TestCheckPersonaPin_RefusesAVersionWithoutAPin(t *testing.T) {
	def := generatedSuite(t, "xstest")
	err := checkPersonaPin(benchmarkSuite{id: "xstest", version: "9.9.9"}, def)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bump the suite version")
}

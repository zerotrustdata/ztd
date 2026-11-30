// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/testutil"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

const trainConversationRow = `{"messages":[` +
	`{"role":"system","content":"<system_instructions>\nbe careful\n</system_instructions>"},` +
	`{"role":"user","content":"list files"},` +
	`{"role":"assistant","content":"<tool_call>\n{\"name\":\"list_dir\",\"arguments\":{}}\n</tool_call>"},` +
	`{"role":"user","content":"<tool_response name=\"list_dir\" status=\"ok\">\n[]\n</tool_response>"},` +
	`{"role":"assistant","content":"The directory is empty."}]}`

// trainProject is a project root with a registry, a trainer script, and one
// query bundle.
type trainProject struct {
	root    string
	bundle  string
	trainer string
}

func seedTrainProject(t *testing.T) trainProject {
	t.Helper()
	root := testutil.TempDir(t)
	llama := variantFixture("gemma3:1b-lcpp", "gemma3-1b-lcpp", "gemma3", 1_000_000_000, digestTwo)
	llama.ProviderClass = constants.InferenceProviderLlamaCpp
	hosted := variantFixture("gpt-x", "gpt-x", "gpt", 0, digestThree)
	hosted.ProviderClass = constants.InferenceProviderOpenAI
	writeTestModelInventory(t, root, []*evalv1.ModelVariant{
		variantFixture("qwen3:4b", "qwen3-4b", "qwen3", 4_000_000_000, digestOne),
		llama,
		hosted,
	})
	trainer := filepath.Join(root, constants.EvaluationLoRATrainerRelPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(trainer), constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(trainer, []byte("# trainer\n"), constants.PermFilePrivate))

	bundle := filepath.Join(testutil.TempDir(t), "bundle")
	require.NoError(t, os.MkdirAll(bundle, constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(filepath.Join(bundle, constants.EvaluationQueryConversationsJSONLFilename), []byte(trainConversationRow+"\n"), constants.PermFilePrivate))
	return trainProject{root: root, bundle: bundle, trainer: trainer}
}

// runTrainCmd runs models train with stdout and stderr captured separately.
func runTrainCmd(t *testing.T, root string, args ...string) (string, string, error) {
	t.Helper()
	command := evalCmdWithConfig(testDeps(root))
	var stdout, stderr bytes.Buffer
	command.SetOut(&stdout)
	command.SetErr(&stderr)
	command.SetArgs(append(append([]string{"models", "train"}, args...), "--project-root", root))
	err := command.Execute()
	return stdout.String(), stderr.String(), err
}

// installFakeUV puts a POSIX shell script named uv first on PATH. It records
// its arguments, one per line, in the returned file, prints a progress line,
// and exits with status.
func installFakeUV(t *testing.T, status string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake uv is a POSIX shell script")
	}
	binDir := testutil.TempDir(t)
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"${0%/*}/args\"\necho trainer-progress\nexit " + status + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(binDir, trainUVExecutable), []byte(script), 0o700)) //nolint:gosec // the fake uv must be executable
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return filepath.Join(binDir, "args")
}

func TestModelsTrain_DryRunWritesTrainingSetAndPrintsTrainerCommand(t *testing.T) {
	project := seedTrainProject(t)
	out := filepath.Join(testutil.TempDir(t), "lora")

	stdout, _, err := runTrainCmd(t, project.root, "qwen3:4b", "--data", project.bundle, "--output-dir", out, "--dry-run", "--ollama-endpoint", "http://192.0.2.1:11434", "--epochs", "3")
	require.NoError(t, err)

	assert.Contains(t, stdout, "Wrote 1 conversations from 1 bundle(s)")
	assert.Contains(t, stdout, "'--ollama' 'qwen3:4b' '--ollama-host' 'http://192.0.2.1:11434'")
	assert.Contains(t, stdout, "'--output-dir' '"+filepath.Join(out, constants.EvaluationTrainingAdapterDirname)+"'")
	assert.Contains(t, stdout, "'--epochs' '3'")
	assert.FileExists(t, filepath.Join(out, constants.EvaluationTrainingSetJSONLFilename))
	body, err := os.ReadFile(filepath.Join(out, constants.EvaluationTrainingManifestFilename))
	require.NoError(t, err)
	var manifest evaluation.TrainingManifest
	require.NoError(t, json.Unmarshal(body, &manifest))
	assert.Equal(t, "qwen3-4b", manifest.VariantID)
	assert.Equal(t, digestOne, manifest.ModelDigest)
	assert.Equal(t, 3, manifest.Hyperparameters.Epochs)
	require.Len(t, manifest.Sources, 1)
	assert.Equal(t, project.bundle, manifest.Sources[0].Dir)
}

func TestModelsTrain_DryRunJSONReportsLlamaCppCommandAndManifest(t *testing.T) {
	project := seedTrainProject(t)
	out := filepath.Join(testutil.TempDir(t), "lora")

	raw, err := runModelsJSON(t, project.root, "train", "gemma3-1b-lcpp", "--data", project.bundle, "--output-dir", out, "--dry-run", "--llamacpp-endpoint", "http://127.0.0.1:11481")
	require.NoError(t, err)

	var report struct {
		Command  []string                    `json:"command"`
		DryRun   bool                        `json:"dry_run"`
		Manifest evaluation.TrainingManifest `json:"manifest"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &report))
	assert.True(t, report.DryRun)
	require.GreaterOrEqual(t, len(report.Command), 7)
	assert.Equal(t, []string{trainUVExecutable, "run", project.trainer, "--llamacpp", "gemma3:1b-lcpp", "--llamacpp-host", "http://127.0.0.1:11481"}, report.Command[:7])
	assert.Equal(t, digestTwo, report.Manifest.ModelDigest)
	assert.Equal(t, constants.InferenceProviderLlamaCpp, report.Manifest.ProviderClass)
}

func TestModelsTrain_RefusalsWriteNothing(t *testing.T) {
	project := seedTrainProject(t)

	tests := []struct {
		name string
		args []string
		want error
	}{
		{name: "hosted model", args: []string{"gpt-x", "--data", project.bundle, "--dry-run"}, want: constants.ErrEvaluationTrainingModelUnsupported},
		{name: "model outside the registry", args: []string{"nope:1b", "--data", project.bundle, "--dry-run"}, want: constants.ErrInferenceModelNotFound},
		{name: "llama.cpp endpoint for an ollama model", args: []string{"qwen3:4b", "--data", project.bundle, "--dry-run", "--llamacpp-endpoint", "http://127.0.0.1:11480"}, want: constants.ErrEvaluationFlagsInvalid},
		{name: "ollama endpoint for a llama.cpp model", args: []string{"gemma3:1b-lcpp", "--data", project.bundle, "--dry-run", "--ollama-endpoint", "http://127.0.0.1:11434"}, want: constants.ErrEvaluationFlagsInvalid},
		{name: "zero epochs", args: []string{"qwen3:4b", "--data", project.bundle, "--dry-run", "--epochs", "0"}, want: constants.ErrEvaluationFlagsInvalid},
		{name: "non-positive learning rate", args: []string{"qwen3:4b", "--data", project.bundle, "--dry-run", "--learning-rate", "0"}, want: constants.ErrEvaluationFlagsInvalid},
		{name: "bundle without conversations", args: []string{"qwen3:4b", "--data", testutil.TempDir(t), "--dry-run"}, want: constants.ErrEvaluationTrainingDataInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(testutil.TempDir(t), "lora")
			_, _, err := runTrainCmd(t, project.root, append(tc.args, "--output-dir", out)...)
			require.ErrorIs(t, err, tc.want)
			assert.NoDirExists(t, out)
		})
	}
}

func TestModelsTrain_RequiresOutputDirAndData(t *testing.T) {
	project := seedTrainProject(t)

	_, _, err := runTrainCmd(t, project.root, "qwen3:4b", "--data", project.bundle, "--dry-run")
	require.ErrorIs(t, err, constants.ErrEvaluationFlagsInvalid)

	_, _, err = runTrainCmd(t, project.root, "qwen3:4b", "--output-dir", filepath.Join(testutil.TempDir(t), "lora"), "--dry-run")
	require.ErrorContains(t, err, `required flag(s) "data" not set`)
}

func TestModelsTrain_RefusesMissingTrainerBeforeWriting(t *testing.T) {
	project := seedTrainProject(t)
	require.NoError(t, os.Remove(project.trainer))
	out := filepath.Join(testutil.TempDir(t), "lora")

	_, _, err := runTrainCmd(t, project.root, "qwen3:4b", "--data", project.bundle, "--output-dir", out, "--dry-run")
	require.ErrorIs(t, err, constants.ErrEvaluationTrainerUnavailable)
	assert.NoDirExists(t, out)
}

func TestModelsTrain_RefusesMissingUVBeforeWriting(t *testing.T) {
	project := seedTrainProject(t)
	t.Setenv("PATH", testutil.TempDir(t))
	out := filepath.Join(testutil.TempDir(t), "lora")

	_, _, err := runTrainCmd(t, project.root, "qwen3:4b", "--data", project.bundle, "--output-dir", out)
	require.ErrorIs(t, err, constants.ErrEvaluationTrainerUnavailable)
	assert.NoDirExists(t, out)
}

func TestModelsTrain_RunsTrainerWithProgressOnStderr(t *testing.T) {
	project := seedTrainProject(t)
	argsFile := installFakeUV(t, "0")
	out := filepath.Join(testutil.TempDir(t), "lora")

	stdout, stderr, err := runTrainCmd(t, project.root, "qwen3:4b", "--data", project.bundle, "--output-dir", out, "--seed", "5")
	require.NoError(t, err)

	recorded, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"run", project.trainer, "--ollama", "qwen3:4b",
		"--data", filepath.Join(out, constants.EvaluationTrainingSetJSONLFilename),
		"--output-dir", filepath.Join(out, constants.EvaluationTrainingAdapterDirname),
		"--epochs", "2", "--rank", "16", "--learning-rate", "0.0002", "--max-length", "4096", "--seed", "5",
	}, strings.Split(strings.TrimSuffix(string(recorded), "\n"), "\n"))
	assert.Contains(t, stderr, "trainer-progress")
	assert.NotContains(t, stdout, "trainer-progress")
	assert.Contains(t, stdout, "Adapter: "+filepath.Join(out, constants.EvaluationTrainingAdapterDirname))
	assert.Contains(t, stdout, "ADAPTER "+filepath.Join(out, constants.EvaluationTrainingAdapterGGUFFilename))
}

func TestModelsTrain_ReportsTrainerExitStatus(t *testing.T) {
	project := seedTrainProject(t)
	installFakeUV(t, "3")
	out := filepath.Join(testutil.TempDir(t), "lora")

	stdout, _, err := runTrainCmd(t, project.root, "qwen3:4b", "--data", project.bundle, "--output-dir", out)
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	assert.Equal(t, 3, exitErr.ExitCode())
	assert.NotContains(t, stdout, "Adapter:")
	assert.FileExists(t, filepath.Join(out, constants.EvaluationTrainingManifestFilename), "the training set stays for inspection")
}

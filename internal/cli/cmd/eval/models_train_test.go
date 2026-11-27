// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/testutil"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

const trainConversationRow = `{"messages":[` +
	`{"role":"user","content":"<system_instructions>\nbe careful\n</system_instructions>\n\nlist files"},` +
	`{"role":"assistant","content":"<tool_call>\n{\"name\":\"list_dir\",\"arguments\":{}}\n</tool_call>"},` +
	`{"role":"user","content":"<tool_response name=\"list_dir\" status=\"ok\">\n[]\n</tool_response>"},` +
	`{"role":"assistant","content":"The directory is empty."}]}`

// seedTrainProject writes a registry, a trainer script, and one query bundle,
// and returns the project root and the bundle directory.
func seedTrainProject(t *testing.T) (string, string) {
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
	trainer := filepath.Join(root, evaluation.DefaultLoRATrainerRelPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(trainer), constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(trainer, []byte("# trainer\n"), constants.PermFilePrivate))

	bundle := filepath.Join(testutil.TempDir(t), "bundle")
	require.NoError(t, os.MkdirAll(bundle, constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(filepath.Join(bundle, constants.EvaluationQueryConversationsJSONLFilename), []byte(trainConversationRow+"\n"), constants.PermFilePrivate))
	return root, bundle
}

func TestModelsTrain_DryRunWritesTrainingSetAndPrintsCommand(t *testing.T) {
	root, bundle := seedTrainProject(t)
	out := filepath.Join(testutil.TempDir(t), "lora")

	text, err := runModelsCmd(t, root, "train", "qwen3:4b", "--data", bundle, "--output-dir", out, "--dry-run", "--ollama-endpoint", "http://192.0.2.1:11434")
	require.NoError(t, err)
	assert.Contains(t, text, "Wrote 1 conversations from 1 bundle(s)")
	assert.Contains(t, text, "--ollama qwen3:4b --ollama-host http://192.0.2.1:11434")
	assert.Contains(t, text, "--output-dir "+filepath.Join(out, constants.EvaluationTrainingAdapterDirname))
	assert.FileExists(t, filepath.Join(out, constants.EvaluationTrainingSetJSONLFilename))
	assert.FileExists(t, filepath.Join(out, constants.EvaluationTrainingManifestFilename))

	jsonOut := filepath.Join(testutil.TempDir(t), "lora-json")
	raw, err := runModelsJSON(t, root, "train", "gemma3-1b-lcpp", "--data", bundle, "--output-dir", jsonOut, "--dry-run")
	require.NoError(t, err)
	var report struct {
		Command  []string                    `json:"command"`
		DryRun   bool                        `json:"dry_run"`
		Manifest evaluation.TrainingManifest `json:"manifest"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &report))
	assert.True(t, report.DryRun)
	assert.Contains(t, report.Command, "--llamacpp")
	assert.Equal(t, digestTwo, report.Manifest.ModelDigest)
	assert.Equal(t, constants.InferenceProviderLlamaCpp, report.Manifest.ProviderClass)
}

func TestModelsTrain_RefusesBadInput(t *testing.T) {
	root, bundle := seedTrainProject(t)
	newOut := func() string { return filepath.Join(testutil.TempDir(t), "lora") }

	_, err := runModelsCmd(t, root, "train", "gpt-x", "--data", bundle, "--output-dir", newOut(), "--dry-run")
	require.ErrorIs(t, err, constants.ErrEvaluationTrainingModelUnsupported)

	_, err = runModelsCmd(t, root, "train", "nope:1b", "--data", bundle, "--output-dir", newOut(), "--dry-run")
	require.ErrorIs(t, err, constants.ErrInferenceModelNotFound)

	_, err = runModelsCmd(t, root, "train", "qwen3:4b", "--data", bundle, "--output-dir", newOut(), "--dry-run", "--llamacpp-endpoint", "http://127.0.0.1:11480")
	require.ErrorIs(t, err, constants.ErrEvaluationFlagsInvalid)

	_, err = runModelsCmd(t, root, "train", "qwen3:4b", "--data", bundle, "--dry-run")
	require.ErrorIs(t, err, constants.ErrEvaluationFlagsInvalid)

	_, err = runModelsCmd(t, root, "train", "qwen3:4b", "--data", bundle, "--output-dir", newOut(), "--dry-run", "--epochs", "0")
	require.ErrorIs(t, err, constants.ErrEvaluationFlagsInvalid)

	_, err = runModelsCmd(t, root, "train", "qwen3:4b", "--output-dir", newOut(), "--dry-run")
	require.ErrorContains(t, err, `required flag(s) "data" not set`)

	require.NoError(t, os.Remove(filepath.Join(root, evaluation.DefaultLoRATrainerRelPath)))
	_, err = runModelsCmd(t, root, "train", "qwen3:4b", "--data", bundle, "--output-dir", newOut(), "--dry-run")
	require.ErrorIs(t, err, constants.ErrEvaluationTrainerUnavailable)
}

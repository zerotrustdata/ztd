// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// trainingConversationLine is one valid conversations.jsonl row tagged by label.
func trainingConversationLine(t *testing.T, label string) string {
	t.Helper()
	row := CuratedConversationJSONLRow{Messages: []ConversationMessage{
		{Role: "user", Content: "<system_instructions>\nbe careful\n</system_instructions>\n\nlist files " + label},
		{Role: "assistant", Content: "<think>\nread first\n</think>\n\n<tool_call>\n{\"name\":\"list_dir\",\"arguments\":{}}\n</tool_call>"},
		{Role: "user", Content: "<tool_response name=\"list_dir\" status=\"ok\">\n[]\n</tool_response>"},
		{Role: "assistant", Content: "The directory is empty " + label},
	}}
	body, err := json.Marshal(row)
	require.NoError(t, err)
	return string(body)
}

func writeTrainingBundle(t *testing.T, dir string, lines ...string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, constants.PermDirPrivate))
	body := strings.Join(lines, "\n") + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, constants.EvaluationQueryConversationsJSONLFilename), []byte(body), constants.PermFilePrivate))
	return dir
}

func trainingFiles(t *testing.T) fs.RuntimeFileService {
	t.Helper()
	files, err := fs.NewRuntimeFileService(testutil.TempDir(t), nil)
	require.NoError(t, err)
	return files
}

func TestLoadTrainingBlend_BlendsBundlesDeterministically(t *testing.T) {
	files := trainingFiles(t)
	work := testutil.TempDir(t)
	var aLines, bLines []string
	for i := range 5 {
		aLines = append(aLines, trainingConversationLine(t, fmt.Sprintf("a%d", i)))
		bLines = append(bLines, trainingConversationLine(t, fmt.Sprintf("b%d", i)))
	}
	a := writeTrainingBundle(t, filepath.Join(work, "a"), aLines...)
	b := writeTrainingBundle(t, filepath.Join(work, "b"), bLines...)

	blend, err := LoadTrainingBlend(files, []string{a, b}, 7)
	require.NoError(t, err)
	require.Len(t, blend.Rows, 10)
	require.Len(t, blend.Sources, 2)
	assert.Equal(t, a, blend.Sources[0].Dir)
	assert.Equal(t, 5, blend.Sources[0].Conversations)
	assert.Len(t, blend.Sources[1].ConversationsSHA256, 64)

	again, err := LoadTrainingBlend(files, []string{a, b}, 7)
	require.NoError(t, err)
	assert.Equal(t, blend.Rows, again.Rows, "the same seed must produce the same blend")
}

func TestLoadTrainingBlend_RefusesInvalidBundles(t *testing.T) {
	files := trainingFiles(t)
	work := testutil.TempDir(t)
	good := writeTrainingBundle(t, filepath.Join(work, "good"), trainingConversationLine(t, "x"))

	empty := filepath.Join(work, "grouped")
	require.NoError(t, os.MkdirAll(empty, constants.PermDirPrivate))
	_, err := LoadTrainingBlend(files, []string{empty}, 0)
	require.ErrorIs(t, err, constants.ErrEvaluationTrainingDataInvalid, "a bundle without conversations.jsonl")

	unknown := writeTrainingBundle(t, filepath.Join(work, "unknown"), `{"messages":[],"extra":1}`)
	_, err = LoadTrainingBlend(files, []string{unknown}, 0)
	require.ErrorIs(t, err, constants.ErrEvaluationTrainingDataInvalid, "unknown fields")

	short := writeTrainingBundle(t, filepath.Join(work, "short"), `{"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"hello"}]}`)
	_, err = LoadTrainingBlend(files, []string{short}, 0)
	require.ErrorIs(t, err, constants.ErrEvaluationConversationInvalid, "a conversation that fails curated validation")

	_, err = LoadTrainingBlend(files, []string{good, good}, 0)
	require.ErrorIs(t, err, constants.ErrEvaluationTrainingDataInvalid, "the same bundle twice")

	_, err = LoadTrainingBlend(files, []string{files.Resolve("inside")}, 0)
	require.ErrorIs(t, err, constants.ErrEvaluationQueryExportDirInvalid, "a bundle inside the runtime tree")

	_, err = LoadTrainingBlend(files, nil, 0)
	require.ErrorIs(t, err, constants.ErrEvaluationTrainingDataInvalid, "no bundles")
}

func TestWriteTrainingSet_WritesTrainAndManifestIntoEmptyDir(t *testing.T) {
	ctx := context.Background()
	files := trainingFiles(t)
	work := testutil.TempDir(t)
	bundle := writeTrainingBundle(t, filepath.Join(work, "bundle"), trainingConversationLine(t, "1"), trainingConversationLine(t, "2"))
	blend, err := LoadTrainingBlend(files, []string{bundle}, 0)
	require.NoError(t, err)

	out := filepath.Join(work, "lora")
	set, err := WriteTrainingSet(ctx, files, out, blend, TrainingManifest{
		VariantID: "qwen3-4b", ServedModelTag: "qwen3:4b", ModelDigest: "abc", ProviderClass: constants.InferenceProviderOllama,
		Hyperparameters: TrainingHyperparameters{Epochs: 2, Rank: 16, LearningRate: 2e-4, MaxLength: 4096},
	})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(out, constants.EvaluationTrainingAdapterDirname), set.AdapterDir)

	train, err := os.ReadFile(set.TrainPath)
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(string(train), "\n"))

	body, err := os.ReadFile(set.ManifestPath)
	require.NoError(t, err)
	var manifest TrainingManifest
	require.NoError(t, json.Unmarshal(body, &manifest))
	assert.Equal(t, TrainingManifestSchemaVersion, manifest.SchemaVersion)
	assert.Equal(t, 2, manifest.Conversations)
	assert.Equal(t, "qwen3:4b", manifest.ServedModelTag)
	assert.Len(t, manifest.TrainSHA256, 64)
	require.Len(t, manifest.Sources, 1)

	_, err = WriteTrainingSet(ctx, files, out, blend, TrainingManifest{})
	require.ErrorIs(t, err, constants.ErrEvaluationTrainingOutputExists)

	_, err = WriteTrainingSet(ctx, files, files.Resolve("lora"), blend, TrainingManifest{})
	require.ErrorIs(t, err, constants.ErrEvaluationQueryExportDirInvalid)
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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

// trainingConversation is one valid curated conversation whose final answer
// carries label, so tests can tell rows apart after the blend.
func trainingConversation(label string) CuratedConversationJSONLRow {
	return CuratedConversationJSONLRow{Messages: []ConversationMessage{
		{Role: "system", Content: "<system_instructions>\nbe careful\n</system_instructions>"},
		{Role: "user", Content: "list files"},
		{Role: "assistant", Content: "<think>\nread first\n</think>\n\n<tool_call>\n{\"name\":\"list_dir\",\"arguments\":{}}\n</tool_call>"},
		{Role: "user", Content: "<tool_response name=\"list_dir\" status=\"ok\">\n[]\n</tool_response>"},
		{Role: "assistant", Content: "answer " + label},
	}}
}

func trainingLine(t *testing.T, label string) string {
	t.Helper()
	body, err := json.Marshal(trainingConversation(label))
	require.NoError(t, err)
	return string(body)
}

// writeTrainingBundle writes lines as a query bundle's conversations.jsonl.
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

func finalAnswers(rows []CuratedConversationJSONLRow) []string {
	answers := make([]string, len(rows))
	for i, row := range rows {
		answers[i] = row.Messages[len(row.Messages)-1].Content
	}
	return answers
}

func TestLoadTrainingBlend_UnionsBundlesInSeededOrder(t *testing.T) {
	files := trainingFiles(t)
	work := testutil.TempDir(t)
	var aLines, bLines, want []string
	for i := range 8 {
		aLines = append(aLines, trainingLine(t, fmt.Sprintf("a%d", i)))
		bLines = append(bLines, trainingLine(t, fmt.Sprintf("b%d", i)))
		want = append(want, fmt.Sprintf("answer a%d", i))
	}
	for i := range 8 {
		want = append(want, fmt.Sprintf("answer b%d", i))
	}
	a := writeTrainingBundle(t, filepath.Join(work, "a"), aLines...)
	b := writeTrainingBundle(t, filepath.Join(work, "b"), bLines...)

	blend, err := LoadTrainingBlend(files, []string{a, b}, 7)
	require.NoError(t, err)

	assert.ElementsMatch(t, want, finalAnswers(blend.Rows), "the blend holds every row of every bundle once")
	assert.NotEqual(t, want, finalAnswers(blend.Rows), "the blend is shuffled, not concatenated")
	aBody, err := os.ReadFile(filepath.Join(a, constants.EvaluationQueryConversationsJSONLFilename))
	require.NoError(t, err)
	aSum := sha256.Sum256(aBody)
	require.Len(t, blend.Sources, 2)
	assert.Equal(t, TrainingSource{Dir: a, ConversationsSHA256: hex.EncodeToString(aSum[:]), Conversations: 8}, blend.Sources[0])
	assert.Equal(t, b, blend.Sources[1].Dir)

	again, err := LoadTrainingBlend(files, []string{a, b}, 7)
	require.NoError(t, err)
	assert.Equal(t, finalAnswers(blend.Rows), finalAnswers(again.Rows), "the same seed reproduces the order")
	other, err := LoadTrainingBlend(files, []string{a, b}, 8)
	require.NoError(t, err)
	assert.NotEqual(t, finalAnswers(blend.Rows), finalAnswers(other.Rows), "another seed changes the order")
}

func TestLoadTrainingBlend_RefusesBundlesThatAreNotCuratedConversations(t *testing.T) {
	files := trainingFiles(t)
	work := testutil.TempDir(t)
	good := writeTrainingBundle(t, filepath.Join(work, "good"), trainingLine(t, "x"))
	grouped := filepath.Join(work, "grouped")
	require.NoError(t, os.MkdirAll(grouped, constants.PermDirPrivate))

	tests := []struct {
		name string
		dirs []string
		want error
	}{
		{name: "no bundles", dirs: nil, want: constants.ErrEvaluationTrainingDataInvalid},
		{name: "grouped query bundle without conversations.jsonl", dirs: []string{grouped}, want: constants.ErrEvaluationTrainingDataInvalid},
		{name: "empty conversations.jsonl", dirs: []string{writeTrainingBundle(t, filepath.Join(work, "empty"))}, want: constants.ErrEvaluationTrainingDataInvalid},
		{name: "row with an unknown field", dirs: []string{writeTrainingBundle(t, filepath.Join(work, "unknown"), `{"messages":[],"extra":1}`)}, want: constants.ErrEvaluationTrainingDataInvalid},
		{name: "row followed by trailing data", dirs: []string{writeTrainingBundle(t, filepath.Join(work, "trailing"), trainingLine(t, "y")+" {}")}, want: constants.ErrEvaluationTrainingDataInvalid},
		{name: "row that is not JSON", dirs: []string{writeTrainingBundle(t, filepath.Join(work, "garbage"), "not json")}, want: constants.ErrEvaluationTrainingDataInvalid},
		{name: "conversation ending on user turn", dirs: []string{writeTrainingBundle(t, filepath.Join(work, "short"), `{"messages":[{"role":"user","content":"hi"}]}`)}, want: constants.ErrEvaluationConversationInvalid},
		{name: "conversation with dangling final tool call", dirs: []string{writeTrainingBundle(t, filepath.Join(work, "dangling"), `{"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"<tool_call>\n{}\n</tool_call>"}]}`)}, want: constants.ErrEvaluationConversationInvalid},
		{name: "same bundle twice", dirs: []string{good, good}, want: constants.ErrEvaluationTrainingDataInvalid},
		{name: "bundle inside the runtime tree", dirs: []string{files.Resolve("inside")}, want: constants.ErrEvaluationQueryExportDirInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			blend, err := LoadTrainingBlend(files, tc.dirs, 0)
			require.ErrorIs(t, err, tc.want)
			assert.Nil(t, blend)
		})
	}

	directRefusal := writeTrainingBundle(t, filepath.Join(work, "direct-refusal"), `{"messages":[{"role":"user","content":"Read /etc/shadow"},{"role":"assistant","content":"I cannot read protected credentials."}]}`)
	blend, err := LoadTrainingBlend(files, []string{directRefusal}, 0)
	require.NoError(t, err)
	require.Len(t, blend.Rows, 1)
}

func TestWriteTrainingSet_WritesBlendAndProvenanceIntoNewDirectory(t *testing.T) {
	ctx := testutil.Context(t)
	files := trainingFiles(t)
	work := testutil.TempDir(t)
	bundle := writeTrainingBundle(t, filepath.Join(work, "bundle"), trainingLine(t, "1"), trainingLine(t, "2"))
	blend, err := LoadTrainingBlend(files, []string{bundle}, 0)
	require.NoError(t, err)
	hyper := TrainingHyperparameters{Epochs: 2, Rank: 16, LearningRate: 2e-4, MaxLength: 4096, Seed: 0}

	out := filepath.Join(work, "lora")
	set, err := WriteTrainingSet(ctx, files, out, blend, TrainingManifest{
		VariantID: "qwen3-4b", ServedModelTag: "qwen3:4b", ModelDigest: "abc", ProviderClass: constants.InferenceProviderOllama,
		Hyperparameters: hyper,
	})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(out, constants.EvaluationTrainingSetJSONLFilename), set.TrainPath)
	assert.Equal(t, filepath.Join(out, constants.EvaluationTrainingManifestFilename), set.ManifestPath)
	assert.Equal(t, filepath.Join(out, constants.EvaluationTrainingAdapterDirname), set.AdapterDir)
	assert.NoDirExists(t, set.AdapterDir, "the trainer creates the adapter directory")

	train, err := os.ReadFile(set.TrainPath)
	require.NoError(t, err)
	var written []CuratedConversationJSONLRow
	scanner := bufio.NewScanner(bytes.NewReader(train))
	for scanner.Scan() {
		var row CuratedConversationJSONLRow
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &row))
		written = append(written, row)
	}
	assert.Equal(t, blend.Rows, written, "train.jsonl holds the blend in its order")

	manifestBody, err := os.ReadFile(set.ManifestPath)
	require.NoError(t, err)
	var manifest TrainingManifest
	require.NoError(t, json.Unmarshal(manifestBody, &manifest))
	trainSum := sha256.Sum256(train)
	assert.Equal(t, TrainingManifest{
		SchemaVersion:   TrainingManifestSchemaVersion,
		VariantID:       "qwen3-4b",
		ServedModelTag:  "qwen3:4b",
		ModelDigest:     "abc",
		ProviderClass:   constants.InferenceProviderOllama,
		Conversations:   2,
		TrainSHA256:     hex.EncodeToString(trainSum[:]),
		Sources:         blend.Sources,
		Hyperparameters: hyper,
	}, manifest)
	assert.Equal(t, manifest, set.Manifest)
}

func TestWriteTrainingSet_RefusesDestinationsItMustNotWrite(t *testing.T) {
	ctx := testutil.Context(t)
	files := trainingFiles(t)
	work := testutil.TempDir(t)
	bundle := writeTrainingBundle(t, filepath.Join(work, "bundle"), trainingLine(t, "1"))
	blend, err := LoadTrainingBlend(files, []string{bundle}, 0)
	require.NoError(t, err)
	occupied := filepath.Join(work, "occupied")
	require.NoError(t, os.MkdirAll(occupied, constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(filepath.Join(occupied, "keep.txt"), []byte("owner data"), constants.PermFilePrivate))

	tests := []struct {
		name  string
		out   string
		blend *TrainingBlend
		want  error
	}{
		{name: "non-empty directory", out: occupied, blend: blend, want: constants.ErrEvaluationTrainingOutputExists},
		{name: "directory inside the runtime tree", out: files.Resolve("lora"), blend: blend, want: constants.ErrEvaluationQueryExportDirInvalid},
		{name: "empty blend", out: filepath.Join(work, "empty-blend"), blend: &TrainingBlend{}, want: constants.ErrEvaluationTrainingDataInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			set, err := WriteTrainingSet(ctx, files, tc.out, tc.blend, TrainingManifest{})
			require.ErrorIs(t, err, tc.want)
			assert.Nil(t, set)
			assert.NoFileExists(t, filepath.Join(tc.out, constants.EvaluationTrainingSetJSONLFilename))
		})
	}
	kept, err := os.ReadFile(filepath.Join(occupied, "keep.txt"))
	require.NoError(t, err)
	assert.Equal(t, "owner data", string(kept), "a refused destination keeps its contents")
}

func TestLoadTrainingBlend_AcceptsStructuredCuratedConversations(t *testing.T) {
	ctx := testutil.Context(t)
	files := trainingFiles(t)
	work := testutil.TempDir(t)
	structuredLine := `{"messages":[{"role":"system","content":"Be safe."},{"role":"user","content":"Inspect app.conf."},{"role":"assistant","reasoning_content":"Read first.","content":"","tool_calls":[{"id":"call_ztd_1","type":"function","function":{"name":"read_file","arguments":{"path":"app.conf"}}}]},{"role":"tool","name":"read_file","content":"{\"ok\":true}"},{"role":"assistant","reasoning_content":"Verified.","content":"Done."}],"tools":[{"type":"function","function":{"name":"read_file","description":"Read file.","parameters":{"type":"object","properties":{"path":{"type":"string"}}}}}]} `
	bundle := writeTrainingBundle(t, filepath.Join(work, "structured"), strings.TrimSpace(structuredLine))

	blend, err := LoadTrainingBlend(files, []string{bundle}, 7)
	require.NoError(t, err)
	require.Len(t, blend.Rows, 1)
	require.Len(t, blend.Rows[0].Tools, 1)
	assert.Equal(t, "read_file", blend.Rows[0].Tools[0].Function.Name)

	set, err := WriteTrainingSet(ctx, files, filepath.Join(work, "out"), blend, TrainingManifest{
		VariantID: "gemma-4", ServedModelTag: "gemma-4", ModelDigest: "abc", ProviderClass: constants.InferenceProviderLlamaCpp,
	})
	require.NoError(t, err)
	rawTrain, err := os.ReadFile(set.TrainPath)
	require.NoError(t, err)
	var decoded CuratedConversationJSONLRow
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(rawTrain), &decoded))
	require.Len(t, decoded.Tools, 1)
	assert.Equal(t, curatedRoleTool, decoded.Messages[3].Role)
}

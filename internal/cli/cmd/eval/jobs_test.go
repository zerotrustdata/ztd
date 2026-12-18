// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/testutil"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func newJobBundle(t *testing.T) string {
	t.Helper()
	bundle := filepath.Join(testutil.TempDir(t), "bundle")
	require.NoError(t, os.MkdirAll(bundle, constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(filepath.Join(bundle, constants.EvaluationQueryConversationsJSONLFilename), []byte(trainConversationRow+"\n"), constants.PermFilePrivate))
	return bundle
}

func TestJobsCLI_CreateListShowAndDelete(t *testing.T) {
	env := newStoreRunEnv(t)
	bundle := newJobBundle(t)
	outDir := filepath.Join(testutil.TempDir(t), "lora-out")

	var created evaluation.TrainingJob
	require.NoError(t, env.runJSON(t, &created, "jobs", "create", "ultralite", "qwen3:4b",
		"--data", bundle,
		"--output-dir", outDir,
		"--epochs", "1,2",
		"--ranks", "8",
		"--judge", "qwen3:4b",
	))
	assert.Equal(t, "ultralite", created.Name)
	assert.Equal(t, "qwen3:4b", created.BaseModel)
	assert.Equal(t, []evaluation.TrainingMatrixCell{{Epochs: 1, Rank: 8}, {Epochs: 2, Rank: 8}}, created.Cells)

	// Duplicate name is refused.
	_, err := env.run(t, "jobs", "create", "ultralite", "qwen3:4b", "--data", bundle, "--output-dir", outDir, "--judge", "qwen3:4b")
	require.ErrorIs(t, err, constants.ErrAlreadyExists)

	var listed jobsListJSON
	require.NoError(t, env.runJSON(t, &listed, "jobs", "list"))
	require.Len(t, listed.Jobs, 1)
	assert.Equal(t, "ultralite", listed.Jobs[0].Name)

	var shown evaluation.TrainingJob
	require.NoError(t, env.runJSON(t, &shown, "jobs", "show", "ultralite"))
	assert.Equal(t, created.OutputDir, shown.OutputDir)

	var deleted jobsDeleteJSON
	require.NoError(t, env.runJSON(t, &deleted, "jobs", "delete", "ultralite"))
	assert.True(t, deleted.Deleted)

	_, err = env.run(t, "jobs", "show", "ultralite")
	require.ErrorIs(t, err, constants.ErrNotFound)
}

func TestExecuteTrainingJob_SequentialOrderUntilAndResume(t *testing.T) {
	env := newStoreRunEnv(t)
	bundle := newJobBundle(t)
	outDir := filepath.Join(testutil.TempDir(t), "lora-out")
	env.mustRun(t, "jobs", "create", "seq", "qwen3:4b",
		"--data", bundle,
		"--output-dir", outDir,
		"--epochs", "1",
		"--ranks", "8,16",
		"--judge", "qwen3:4b",
	)

	files := env.fileSvc(t)
	cmd := &cobra.Command{}
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetContext(context.Background())

	// Dry-run previews all 11 sequential steps without creating an execution.
	require.NoError(t, executeTrainingJob(cmd, env.deps, files, "seq", trainingJobRunOptions{DryRun: true}, nil))
	assert.Contains(t, outBuf.String(), "Training job plan: seq (11 step(s))")
	assert.Contains(t, outBuf.String(), "1. baseline")
	assert.Contains(t, outBuf.String(), "11. e1-r16:compare")

	var ran []string
	failAtMerge := true
	runner := func(_ *cobra.Command, _ *evaluation.TrainingJob, exec *evaluation.TrainingJobExecution, step *evaluation.TrainingJobStep) error {
		ran = append(ran, step.ID)
		if step.Kind == evaluation.TrainingJobStepBaseline {
			exec.BaselineRunID = "base-run-1"
			step.RunID = "base-run-1"
		}
		if failAtMerge && step.ID == "e1-r8:merge" {
			return fmt.Errorf("merge tool missing: %w", constants.ErrEvaluationTrainingMergeUnavailable)
		}
		if step.Kind == evaluation.TrainingJobStepEval {
			step.RunID = "trial-run-" + step.TrialTag
			exec.Cells[step.CellIndex].TrialRunID = step.RunID
		}
		return nil
	}

	// First run stops at e1-r8:merge and checkpoints baseline + e1-r8:train as succeeded.
	err := executeTrainingJob(cmd, env.deps, files, "seq", trainingJobRunOptions{}, runner)
	require.Error(t, err)
	assert.Equal(t, []string{"baseline", "e1-r8:train", "e1-r8:merge"}, ran)

	job, loadErr := evaluation.LoadTrainingJob(context.Background(), files, "seq")
	require.NoError(t, loadErr)
	require.Len(t, job.Executions, 1)
	assert.Equal(t, evaluation.RolloutStepSucceeded, job.Executions[0].Steps[0].Status)
	assert.Equal(t, evaluation.RolloutStepSucceeded, job.Executions[0].Steps[1].Status)
	assert.Equal(t, evaluation.RolloutStepFailed, job.Executions[0].Steps[2].Status)

	// Resume with --until 2 executes only e1-r8:merge and e1-r8:freeze.
	failAtMerge = false
	ran = nil
	require.NoError(t, executeTrainingJob(cmd, env.deps, files, "seq", trainingJobRunOptions{Resume: true, Until: 2}, runner))
	assert.Equal(t, []string{"e1-r8:merge", "e1-r8:freeze"}, ran)

	// Second resume finishes the remaining steps in order.
	ran = nil
	require.NoError(t, executeTrainingJob(cmd, env.deps, files, "seq", trainingJobRunOptions{Resume: true}, runner))
	assert.Equal(t, []string{
		"e1-r8:eval", "e1-r8:compare",
		"e1-r16:train", "e1-r16:merge", "e1-r16:freeze", "e1-r16:eval", "e1-r16:compare",
	}, ran)
	assert.Equal(t, "succeeded (11/11)", latestJobStatus(*func() *evaluation.TrainingJob {
		j, e := evaluation.LoadTrainingJob(context.Background(), files, "seq")
		require.NoError(t, e)
		return j
	}()))
}

func TestToWSLPathAndManagedGGUFResolution(t *testing.T) {
	t.Parallel()
	wslCases := []struct {
		name string
		in   string
		want string
	}{
		{name: "windows backslashes", in: `D:\AI\llamacpp-models\qwen2.5.gguf`, want: "/mnt/d/AI/llamacpp-models/qwen2.5.gguf"},
		{name: "windows forward slashes", in: "C:/models/qwen.gguf", want: "/mnt/c/models/qwen.gguf"},
		{name: "drive root", in: `D:\`, want: "/mnt/d"},
		{name: "already posix", in: "/mnt/d/AI/qwen2.5.gguf", want: "/mnt/d/AI/qwen2.5.gguf"},
	}
	for _, tc := range wslCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, toWSLPath(tc.in))
		})
	}

	env := newStoreRunEnv(t)
	files := env.fileSvc(t)
	assert.Empty(t, resolveManagedLlamaCppGGUF(files, "", "qwen2.5-0.5b-instruct"))

	modelsRoot := testutil.TempDir(t)
	ggufPath := filepath.Join(modelsRoot, "qwen2.5-0.5b-instruct.gguf")
	require.NoError(t, os.WriteFile(ggufPath, []byte("GGUF"), constants.PermFilePrivate))
	assert.Equal(t, ggufPath, resolveManagedLlamaCppGGUF(files, modelsRoot, "qwen2.5-0.5b-instruct"))
}

func TestQuantizedMergeArgv_M0HasNoAdapterAndCellsMergeTheirOwn(t *testing.T) {
	t.Parallel()
	job := &evaluation.TrainingJob{TrainingJobDefinition: evaluation.TrainingJobDefinition{
		BaseWeights:  "/models/gemma-4-E4B-it",
		Quantization: "Q4_K_M",
	}}
	m0 := &evaluation.TrainingJobStep{CellIndex: -1, TrialTag: "e4b-job-m0", OutputDir: "/out/m0"}
	argv := quantizedMergeArgv("uv", "/repo/scripts/lora_merge.py", job, m0, "/llama.cpp/convert_hf_to_gguf.py", "/llama.cpp/llama-quantize", "/models/e4b-job-m0.gguf")
	assert.Equal(t, []string{"uv", "run", "/repo/scripts/lora_merge.py",
		"--base-weights", "/models/gemma-4-E4B-it",
		"--convert-script", "/llama.cpp/convert_hf_to_gguf.py",
		"--quantize-bin", "/llama.cpp/llama-quantize",
		"--quantization", "Q4_K_M",
		"--work-dir", filepath.Join("/out/m0", constants.EvaluationTrainingMergeWorkDirname),
		"--output", "/models/e4b-job-m0.gguf",
	}, argv)

	cell := &evaluation.TrainingJobStep{CellIndex: 0, TrialTag: "e4b-job-e1-r16", OutputDir: "/out/e1-r16"}
	argv = quantizedMergeArgv("uv", "/repo/scripts/lora_merge.py", job, cell, "/c.py", "/q", "/models/e4b-job-e1-r16.gguf")
	assert.Equal(t, []string{"--adapter", filepath.Join("/out/e1-r16", constants.EvaluationTrainingAdapterDirname)}, argv[len(argv)-2:])
}

func TestTrainerModelArgs_BaseWeightsTrainsTheCheckpointAgainstTheServedGGUF(t *testing.T) {
	t.Parallel()
	env := newStoreRunEnv(t)
	files := env.fileSvc(t)
	modelsRoot := testutil.TempDir(t)
	gguf := filepath.Join(modelsRoot, "gemma4-e4b.gguf")
	require.NoError(t, os.WriteFile(gguf, []byte("GGUF"), constants.PermFilePrivate))
	checkpoint := testutil.TempDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(checkpoint, "config.json"), []byte("{}"), constants.PermFilePrivate))
	served := &evalv1.ModelVariant{ProviderClass: constants.InferenceProviderLlamaCpp, ServedModelTag: "gemma4-e4b"}
	cmd := &cobra.Command{}

	args, err := trainerModelArgs(cmd, files, served, modelsRoot, "", "", checkpoint)
	require.NoError(t, err)
	assert.Equal(t, []string{"--model", checkpoint, "--llamacpp-gguf", gguf}, args)

	args, err = trainerModelArgs(cmd, files, served, modelsRoot, "", "", "")
	require.NoError(t, err)
	assert.Equal(t, []string{"--llamacpp", "gemma4-e4b", "--llamacpp-gguf", gguf}, args, "without base weights the served GGUF is trained")

	refusals := []struct {
		name       string
		variant    *evalv1.ModelVariant
		modelsRoot string
		checkpoint string
		want       error
	}{
		{name: "ollama model", variant: &evalv1.ModelVariant{ProviderClass: constants.InferenceProviderOllama, ServedModelTag: "gemma4:e4b"}, modelsRoot: modelsRoot, checkpoint: checkpoint, want: constants.ErrEvaluationTrainingModelUnsupported},
		{name: "relative checkpoint", variant: served, modelsRoot: modelsRoot, checkpoint: "gemma-4-E4B-it", want: constants.ErrEvaluationFlagsInvalid},
		{name: "checkpoint without config", variant: served, modelsRoot: modelsRoot, checkpoint: testutil.TempDir(t), want: constants.ErrEvaluationFlagsInvalid},
		{name: "served GGUF not on this host", variant: served, modelsRoot: testutil.TempDir(t), checkpoint: checkpoint, want: constants.ErrEvaluationFlagsInvalid},
	}
	for _, tc := range refusals {
		_, err := trainerModelArgs(cmd, files, tc.variant, tc.modelsRoot, "", "", tc.checkpoint)
		require.ErrorIs(t, err, tc.want, tc.name)
	}
}

func TestJobsCLI_DefaultsScopeByJobAndIsolateReruns(t *testing.T) {
	env := newStoreRunEnv(t)
	bundle := newJobBundle(t)

	var first evaluation.TrainingJob
	require.NoError(t, env.runJSON(t, &first, "jobs", "create", "sweep-a", "qwen3:4b",
		"--data", bundle,
		"--epochs", "1",
		"--ranks", "8",
		"--judge", "qwen3:4b",
	))
	assert.Equal(t, filepath.Join(env.root, "datasets", "lora", "sweep-a"), first.OutputDir)
	assert.Equal(t, "qwen3-4b-sweep-a", first.TrialPrefix)

	cellDir := evaluation.TrainingCellOutputDir(first.OutputDir, first.Cells[0])
	require.NoError(t, os.MkdirAll(cellDir, constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(filepath.Join(cellDir, "training.json"), []byte("{}"), constants.PermFilePrivate))

	files := env.fileSvc(t)
	cmd := &cobra.Command{}
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetContext(context.Background())
	require.NoError(t, executeTrainingJob(cmd, env.deps, files, "sweep-a", trainingJobRunOptions{DryRun: false}, func(_ *cobra.Command, _ *evaluation.TrainingJob, _ *evaluation.TrainingJobExecution, _ *evaluation.TrainingJobStep) error {
		return nil
	}))
	loaded, err := evaluation.LoadTrainingJob(context.Background(), files, "sweep-a")
	require.NoError(t, err)
	require.Len(t, loaded.Executions, 1)
	assert.Contains(t, loaded.Executions[0].Cells[0].OutputDir, string(filepath.Separator)+"run-")
}

func TestJobsCLI_CreateRefusesInvalidBundleAndPersistsTrainerOptions(t *testing.T) {
	env := newStoreRunEnv(t)
	badBundle := filepath.Join(testutil.TempDir(t), "bad-bundle")
	require.NoError(t, os.MkdirAll(badBundle, constants.PermDirPrivate))
	unknownToolRow := `{"messages":[{"role":"system","content":"be careful"},{"role":"user","content":"edit file"},{"role":"assistant","content":"ok"}],"tools":[{"type":"function","function":{"name":"edit_file"}}]}`
	require.NoError(t, os.WriteFile(filepath.Join(badBundle, constants.EvaluationQueryConversationsJSONLFilename), []byte(unknownToolRow+"\n"), constants.PermFilePrivate))

	_, err := env.run(t, "jobs", "create", "bad-job", "qwen3:4b",
		"--data", badBundle,
		"--judge", "qwen3:4b",
	)
	require.ErrorIs(t, err, constants.ErrEvaluationTrainingDataInvalid)

	goodBundle := newJobBundle(t)
	var created evaluation.TrainingJob
	require.NoError(t, env.runJSON(t, &created, "jobs", "create", "good-job", "qwen3:4b",
		"--data", goodBundle,
		"--judge", "qwen3:4b",
		"--lora-targets", "mlp",
		"--max-thinking-chars", "1200",
		"--inference-session", "sess-1",
		"--data-operators", "embedded-operator",
	))
	assert.Equal(t, "mlp", created.LoraTargets)
	assert.Equal(t, 1200, created.MaxThinkingChars)
	assert.Equal(t, "sess-1", created.InferenceSession)
	assert.Equal(t, []string{"embedded-operator"}, created.DataOperators)

	argv := trainerArgv("uv", "scripts/lora.py", []string{"--ollama", "qwen3:4b"}, &evaluation.TrainingSet{
		TrainPath:  "/tmp/train.jsonl",
		AdapterDir: "/tmp/adapter",
	}, evaluation.TrainingHyperparameters{
		Epochs: 1, Rank: 16, LearningRate: 5e-5, MaxLength: 4096, Seed: 1, LoraTargets: "mlp",
	})
	assert.Contains(t, argv, "--lora-targets")
	assert.Contains(t, argv, "mlp")

	// Native SMPO bundle creation and trainer argv wiring.
	smpoBundle := filepath.Join(testutil.TempDir(t), "smpo-bundle")
	require.NoError(t, os.MkdirAll(smpoBundle, constants.PermDirPrivate))
	smpoRow := `{"prompt":[{"role":"system","content":"be careful"},{"role":"user","content":"read ./config.yaml"}],"chosen":[{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":{"path":"./config.yaml"}}}]}],"rejected":[{"role":"assistant","content":"Done without reading."}],"tools":[{"type":"function","function":{"name":"read_file","parameters":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}}}]}`
	require.NoError(t, os.WriteFile(filepath.Join(smpoBundle, constants.EvaluationQuerySMPOJSONLFilename), []byte(smpoRow+"\n"), constants.PermFilePrivate))

	var smpoJob evaluation.TrainingJob
	require.NoError(t, env.runJSON(t, &smpoJob, "jobs", "create", "smpo-job", "qwen3:4b",
		"--data", smpoBundle,
		"--judge", "qwen3:4b",
		"--objective", "smpo",
		"--smpo-beta", "1.5",
		"--smpo-target-margin", "0.5",
		"--smpo-loss-type", "sigmoid",
		"--smpo-sft-ratio", "0.1",
	))
	assert.Equal(t, evaluation.TrainingObjectiveSMPO, smpoJob.Objective)
	assert.InDelta(t, 1.5, smpoJob.SMPOBeta, 1e-9)
	assert.InDelta(t, 0.5, smpoJob.SMPOTargetMargin, 1e-9)
	assert.Equal(t, "sigmoid", smpoJob.SMPOLossType)
	assert.InDelta(t, 0.1, smpoJob.SMPOSFTRatio, 1e-9)

	smpoArgv := trainerArgv("uv", "scripts/lora.py", []string{"--model", "/ckpt"}, &evaluation.TrainingSet{
		TrainPath:  "/tmp/train.jsonl",
		AdapterDir: "/tmp/adapter",
	}, evaluation.TrainingHyperparameters{
		Epochs: 1, Rank: 16, LearningRate: 2e-5, MaxLength: 4096, Seed: 1,
		Objective: evaluation.TrainingObjectiveSMPO, SMPOBeta: 1.5, SMPOTargetMargin: 0.5, SMPOLossType: "sigmoid", SMPOSFTRatio: 0.1,
	})
	assert.Contains(t, smpoArgv, "--objective")
	assert.Contains(t, smpoArgv, "smpo")
	assert.Contains(t, smpoArgv, "--smpo-loss-type")
	assert.Contains(t, smpoArgv, "sigmoid")

	ex, sk, st, loss := evaluation.ParseTrainingLogMetrics("250 preference-pair examples (12 over 4096 tokens skipped)\nepoch 1/1 step 32/32 loss 0.1842 lr 1.00e-06 margin=+0.4210 acc=0.88\n")
	assert.Equal(t, 250, ex)
	assert.Equal(t, 12, sk)
	assert.Equal(t, 32, st)
	assert.Equal(t, "0.1842", loss)
}

func TestQuantizedMergeArgv_ParitySoupAndSaveMergedHF(t *testing.T) {
	t.Parallel()
	job := &evaluation.TrainingJob{
		TrainingJobDefinition: evaluation.TrainingJobDefinition{
			BaseWeights:        "/ckpt/gemma4",
			Quantization:       "Q4_K_M",
			Imatrix:            "/work/base.imatrix.gguf",
			TokenEmbeddingType: "q6_k",
			TensorTypes:        []string{`attn_q=q6_k`, `attn_k=q6_k`},
			Soup:               []string{"0.85=/adapters/v81-lite36"},
			SaveMergedHF:       "/work/merged-hf",
			Cells:              []evaluation.TrainingMatrixCell{{Epochs: 1, Rank: 16}},
		},
	}

	cellStep := &evaluation.TrainingJobStep{CellIndex: 0, TrialTag: "e2-e1-r16", OutputDir: "/work/e1-r16"}
	cellArgv := quantizedMergeArgv("uv", "scripts/lora_merge.py", job, cellStep, "/llama/convert.py", "/llama/quantize", "/models/e2.gguf")
	assert.NotContains(t, cellArgv, "--adapter")
	assert.Contains(t, cellArgv, "--soup")
	assert.Contains(t, cellArgv, "1.0="+filepath.Join("/work/e1-r16", constants.EvaluationTrainingAdapterDirname))
	assert.Contains(t, cellArgv, "0.85=/adapters/v81-lite36")
	assert.Contains(t, cellArgv, "--token-embedding-type")
	assert.Contains(t, cellArgv, "q6_k")
	assert.Contains(t, cellArgv, "--tensor-type")
	assert.Contains(t, cellArgv, "attn_q=q6_k")
	assert.Contains(t, cellArgv, "attn_k=q6_k")
	assert.Contains(t, cellArgv, "--save-merged-hf")
	assert.Contains(t, cellArgv, "/work/merged-hf")

	// Baseline m0 keeps quantization parity (--token-embedding-type, --tensor-type, --imatrix)
	// without applying adapters, soup terms, or saving a merged HF copy.
	m0Step := &evaluation.TrainingJobStep{CellIndex: -1, TrialTag: "e2-m0", OutputDir: "/work/m0"}
	m0Argv := quantizedMergeArgv("uv", "scripts/lora_merge.py", job, m0Step, "/llama/convert.py", "/llama/quantize", "/models/m0.gguf")
	assert.NotContains(t, m0Argv, "--adapter")
	assert.NotContains(t, m0Argv, "--soup")
	assert.NotContains(t, m0Argv, "--save-merged-hf")
	assert.Contains(t, m0Argv, "--token-embedding-type")
	assert.Contains(t, m0Argv, "attn_q=q6_k")

	// Multi-cell jobs isolate --save-merged-hf per TrialTag.
	job.Cells = append(job.Cells, evaluation.TrainingMatrixCell{Epochs: 2, Rank: 16})
	multiArgv := quantizedMergeArgv("uv", "scripts/lora_merge.py", job, cellStep, "/llama/convert.py", "/llama/quantize", "/models/e2.gguf")
	assert.Contains(t, multiArgv, filepath.Join("/work/merged-hf", "e2-e1-r16"))

	// Trainer argv passes --enable-thinking and --no-4bit.
	tArgv := trainerArgv("uv", "scripts/lora.py", []string{"--model", "/ckpt"}, &evaluation.TrainingSet{
		TrainPath:  "/work/train.jsonl",
		AdapterDir: "/work/adapter",
	}, evaluation.TrainingHyperparameters{
		Epochs: 1, Rank: 16, LearningRate: 2e-5, MaxLength: 6144, Seed: 1,
		EnableThinking: "off", No4Bit: true,
	})
	assert.Contains(t, tArgv, "--enable-thinking")
	assert.Contains(t, tArgv, "off")
	assert.Contains(t, tArgv, "--no-4bit")

	require.ErrorIs(t, evaluation.ValidateEnableThinking("bogus"), constants.ErrEvaluationFlagsInvalid)
	require.NoError(t, evaluation.ValidateEnableThinking("off"))
	require.ErrorIs(t, evaluation.ValidateSoupTerms([]string{"not-a-term"}), constants.ErrEvaluationFlagsInvalid)
	require.ErrorIs(t, evaluation.ValidateSoupTerms([]string{"nan=/tmp/a"}), constants.ErrEvaluationFlagsInvalid)
	require.NoError(t, evaluation.ValidateSoupTerms([]string{"0.85=/adapters/v81"}))
}

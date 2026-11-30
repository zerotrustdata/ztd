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
	"errors"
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

func TestToWSLPathAndAPIKeyDiscovery(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "/mnt/d/AI/llamacpp-models/qwen2.5.gguf", toWSLPath(`D:\AI\llamacpp-models\qwen2.5.gguf`))

	env := newStoreRunEnv(t)
	files := env.fileSvc(t)
	assert.Empty(t, resolveManagedLlamaCppAPIKeyFile(context.Background(), files))

	scratch, err := files.MkdirTemp(context.Background(), constants.LlamaCppServerScratchPattern)
	require.NoError(t, err)
	keyRel := filepath.Join(scratch, constants.LlamaCppServerKeyFilename)
	require.NoError(t, files.WriteFile(context.Background(), keyRel, []byte("secret-key\n"), constants.PermFilePrivate))
	assert.Equal(t, files.Resolve(keyRel), resolveManagedLlamaCppAPIKeyFile(context.Background(), files))
	_ = errors.New // keep unused import away
}

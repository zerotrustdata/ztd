// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cliconfig "github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func repoRootForPipelineTest(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
}

func TestJobsPipelineManifests_CheckedInReferencePipelinesValidate(t *testing.T) {
	t.Parallel()
	root := repoRootForPipelineTest(t)
	manifests := []string{
		filepath.Join(root, "posttrain-kit", "configs", "pipelines", "devops-functiongemma-270m-smoke.yaml"),
		filepath.Join(root, "posttrain-kit", "configs", "pipelines", "devops-sage-sovereign-flywheel.yaml"),
		filepath.Join(root, "posttrain-kit", "configs", "pipelines", "finance-approval-functiongemma-270m.yaml"),
	}
	for _, p := range manifests {
		m, digest, err := evaluation.LoadTrainingPipelineManifest(p)
		require.NoError(t, err, "manifest %s must validate", p)
		assert.Len(t, digest, 64)
		assert.Equal(t, evaluation.TrainingBackendPosttrainKit, m.Backend)
		assert.NotEmpty(t, m.Stages)
	}
}

func TestJobsPipelineCLI_ValidateAndDryRunPersistsState(t *testing.T) {
	t.Parallel()
	root := repoRootForPipelineTest(t)
	manifestPath := filepath.Join(root, "posttrain-kit", "configs", "pipelines", "devops-functiongemma-270m-smoke.yaml")
	financeManifestPath := filepath.Join(root, "posttrain-kit", "configs", "pipelines", "finance-approval-functiongemma-270m.yaml")
	baseDir := testutil.TempDir(t)

	deps := nativeEvalDeps{
		configLoader: func(string) (*cliconfig.Config, error) {
			return &cliconfig.Config{ProjectRoot: root}, nil
		},
		fileSvcFactory: func(_ string, logger *slog.Logger) (fs.RuntimeFileService, error) {
			return fs.NewRuntimeFileService(baseDir, logger)
		},
		createRuntimeTree: func(ctx context.Context, files fs.RuntimeFileService) error {
			return files.CreateRuntimeTree(ctx)
		},
	}

	execPipelineCmdErr := func(args ...string) (string, string, error) {
		t.Helper()
		parent := &cobra.Command{Use: "ztd"}
		parent.PersistentFlags().String("project-root", "", "")
		parent.PersistentFlags().Bool("json", false, "")
		parent.AddCommand(jobsPipelineCmd(deps))
		var outBuf, errBuf bytes.Buffer
		parent.SetOut(&outBuf)
		parent.SetErr(&errBuf)
		parent.SetArgs(args)
		err := parent.ExecuteContext(testutil.Context(t))
		return outBuf.String(), errBuf.String(), err
	}

	// Validate checked-in reference manifests in text and JSON mode (including finance-approval pack).
	valOut, _, err := execPipelineCmdErr("pipelines", "validate", manifestPath)
	require.NoError(t, err)
	assert.Contains(t, valOut, "VALID pipeline devops-functiongemma-270m-smoke (posttrain-kit)")
	assert.Contains(t, valOut, "domain_pack:")

	finJSON, _, err := execPipelineCmdErr("--json", "pipelines", "validate", financeManifestPath)
	require.NoError(t, err)
	var decodedVal pipelineValidateJSON
	require.NoError(t, json.Unmarshal([]byte(finJSON), &decodedVal))
	assert.True(t, decodedVal.Valid)
	assert.Equal(t, "finance-approval-functiongemma-270m", decodedVal.Name)
	assert.Len(t, decodedVal.PackDigest, 64)

	// Invalid domain pack (missing or bad engine_policy_sha256) fails closed during validate.
	badDir := testutil.TempDir(t)
	badPackPath := filepath.Join(badDir, "bad-pack.yaml")
	require.NoError(t, os.WriteFile(badPackPath, []byte(`
version: ztd-domain-pack-v1
name: bad-pack
policy_profile: devops
engine_policy: bad-engine.yaml
engine_policy_sha256: 0000000000000000000000000000000000000000000000000000000000000000
`), constants.PermFilePrivate))
	require.NoError(t, os.WriteFile(filepath.Join(badDir, "bad-engine.yaml"), []byte(`
version: ztd-engine-policy-v1
tools:
  read_file: {}
`), constants.PermFilePrivate))
	badManifestPath := filepath.Join(badDir, "bad-pipeline.yaml")
	require.NoError(t, os.WriteFile(badManifestPath, []byte(`
version: ztd-training-pipeline-v1
name: bad-domain-pack-pipeline
backend: posttrain-kit
domain_pack: bad-pack.yaml
base_model: functiongemma-270m
stages:
  - id: base
    kind: baseline
`), constants.PermFilePrivate))
	_, _, err = execPipelineCmdErr("pipelines", "validate", badManifestPath)
	require.ErrorIs(t, err, constants.ErrEnginePolicyInvalid)
	assert.Contains(t, err.Error(), "jobs pipelines validate")

	// Dry-run executes and persists pipeline state cleanly.
	out, errOut, err := execPipelineCmdErr("pipelines", "run", manifestPath, "--dry-run")
	require.NoError(t, err)
	assert.Contains(t, out, "devops-functiongemma-270m-smoke (completed)")
	assert.Contains(t, errOut, "[pipeline dry-run]")
	assert.Contains(t, errOut, "--config")

	statusOut, _, err := execPipelineCmdErr("pipelines", "status", "devops-functiongemma-270m-smoke")
	require.NoError(t, err)
	assert.Contains(t, statusOut, "Standing floor:")

	listOut, _, err := execPipelineCmdErr("pipelines", "list")
	require.NoError(t, err)
	assert.Contains(t, listOut, "devops-functiongemma-270m-smoke")
}

func TestCLIPipelineStageExecutor_FailsClosedOnUnimplementedNonDryRunStages(t *testing.T) {
	t.Parallel()
	baseDir := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(baseDir, slog.Default())
	require.NoError(t, err)

	exec := &cliPipelineStageExecutor{
		files:  fileSvc,
		dryRun: false,
		stderr: &bytes.Buffer{},
	}
	for _, kind := range []evaluation.TrainingPipelineStageKind{
		evaluation.PipelineStageBaseline,
		evaluation.PipelineStageMerge,
		evaluation.PipelineStageFreeze,
		evaluation.PipelineStageEval,
		evaluation.PipelineStageCompare,
	} {
		t.Run(string(kind), func(t *testing.T) {
			t.Parallel()
			_, err := exec.ExecuteStage(testutil.Context(t), evaluation.PipelineStageExecutionInput{
				Manifest: &evaluation.TrainingPipelineManifest{Name: "p"},
				Stage:    evaluation.TrainingPipelineStageSpec{ID: "st-" + string(kind), Kind: kind},
			})
			require.ErrorIs(t, err, constants.ErrEvaluationTrainingPipelineInvalid)
		})
	}
}

func TestFileOrLabelDigest_StreamingDeterministicAndFailsClosed(t *testing.T) {
	t.Parallel()
	runtimeRoot := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(runtimeRoot, slog.Default())
	require.NoError(t, err)

	// Reject paths inside .ztd/.
	insideZTD := fileSvc.Resolve("artifact.jsonl")
	_, err = fileOrLabelDigest(fileSvc, insideZTD, "stage-1")
	require.ErrorIs(t, err, constants.ErrEvaluationQueryExportDirInvalid)

	// Missing artifact fails closed instead of fabricating a digest.
	outsideDir := testutil.TempDir(t)
	_, err = fileOrLabelDigest(fileSvc, filepath.Join(outsideDir, "missing.jsonl"), "stage-1")
	require.Error(t, err)

	// Regular file hashes deterministically.
	filePath := filepath.Join(outsideDir, "drills.jsonl")
	require.NoError(t, os.WriteFile(filePath, []byte(`{"prompt":[{"role":"user","content":"hi"}]}`+"\n"), constants.PermFilePrivate))
	d1, err := fileOrLabelDigest(fileSvc, filePath, "synth")
	require.NoError(t, err)
	assert.Len(t, d1, 64)
	d2, err := fileOrLabelDigest(fileSvc, filePath, "synth")
	require.NoError(t, err)
	assert.Equal(t, d1, d2)

	// Directory hashes deterministically across nested files and changes when content changes.
	adapterDir := filepath.Join(outsideDir, "adapter-final")
	require.NoError(t, os.MkdirAll(filepath.Join(adapterDir, "sub"), constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(filepath.Join(adapterDir, "b.json"), []byte(`{"b":2}`), constants.PermFilePrivate))
	require.NoError(t, os.WriteFile(filepath.Join(adapterDir, "sub", "a.bin"), []byte("weights"), constants.PermFilePrivate))
	dirDigest1, err := fileOrLabelDigest(fileSvc, adapterDir, "sft")
	require.NoError(t, err)
	assert.Len(t, dirDigest1, 64)
	dirDigest2, err := fileOrLabelDigest(fileSvc, adapterDir, "sft")
	require.NoError(t, err)
	assert.Equal(t, dirDigest1, dirDigest2)

	require.NoError(t, os.WriteFile(filepath.Join(adapterDir, "sub", "a.bin"), []byte("weights-v2"), constants.PermFilePrivate))
	dirDigest3, err := fileOrLabelDigest(fileSvc, adapterDir, "sft")
	require.NoError(t, err)
	assert.NotEqual(t, dirDigest1, dirDigest3)
}

func TestSanitizedPipelineEnv_StripsSecretsAndDeduplicatesOverrides(t *testing.T) {
	t.Parallel()
	base := []string{
		"PATH=/usr/bin",
		string(constants.EnvVar.OpenAIAPIKey) + "=sk-secret",
		string(constants.EnvVar.AnthropicAPIKey) + "=sk-ant-secret",
		string(constants.EnvVar.ZTDBin) + "=/old/ztd",
	}
	got := sanitizedPipelineEnv(base, map[string]string{
		string(constants.EnvVar.ZTDBin): "/new/ztd",
	})
	assert.Contains(t, got, "PATH=/usr/bin")
	assert.Contains(t, got, string(constants.EnvVar.ZTDBin)+"=/new/ztd")
	assert.NotContains(t, got, string(constants.EnvVar.ZTDBin)+"=/old/ztd")
	for _, kv := range got {
		assert.NotContains(t, kv, "sk-secret")
		assert.NotContains(t, kv, "sk-ant-secret")
	}
}

func TestRunTrainingTrainStep_PosttrainKitBackendFailsClosed(t *testing.T) {
	t.Parallel()
	job := &evaluation.TrainingJob{
		TrainingJobDefinition: evaluation.TrainingJobDefinition{
			Name:    "ptk-job",
			Backend: evaluation.TrainingBackendPosttrainKit,
		},
	}
	err := runTrainingTrainStep(&cobra.Command{}, nativeEvalDeps{}, nil, "/repo", job, &evaluation.TrainingJobExecution{}, &evaluation.TrainingJobStep{})
	require.ErrorIs(t, err, constants.ErrEvaluationTrainingPipelineInvalid)
}

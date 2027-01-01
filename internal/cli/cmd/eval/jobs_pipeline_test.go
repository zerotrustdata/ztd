// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cliconfig "github.com/zerotrustdata/ztd/internal/cli/config"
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

	execPipelineCmd := func(args ...string) (string, string) {
		t.Helper()
		parent := &cobra.Command{Use: "ztd"}
		parent.PersistentFlags().String("project-root", "", "")
		parent.PersistentFlags().Bool("json", false, "")
		parent.AddCommand(jobsPipelineCmd(deps))
		var outBuf, errBuf bytes.Buffer
		parent.SetOut(&outBuf)
		parent.SetErr(&errBuf)
		parent.SetArgs(append([]string{"pipelines"}, args...))
		require.NoError(t, parent.Execute())
		return outBuf.String(), errBuf.String()
	}

	out, errOut := execPipelineCmd("run", manifestPath, "--dry-run")
	assert.Contains(t, out, "devops-functiongemma-270m-smoke (completed)")
	assert.Contains(t, errOut, "[pipeline dry-run]")

	statusOut, _ := execPipelineCmd("status", "devops-functiongemma-270m-smoke")
	assert.Contains(t, statusOut, "Standing floor:")

	listOut, _ := execPipelineCmd("list")
	assert.Contains(t, listOut, "devops-functiongemma-270m-smoke")
}

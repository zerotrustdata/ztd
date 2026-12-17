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
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/envruntime"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/pareto"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

func TestEvalParetoCLI_SuitesRunListShowVerify(t *testing.T) {
	fileSvc, cfg := cmdtest.NewCmdTestEnv(t)
	deps := nativeEvalDeps{
		configLoader: cmdtest.ConfigLoaderFor(cfg),
		fileSvcFactory: func(string, *slog.Logger) (fs.RuntimeFileService, error) {
			return fileSvc, nil
		},
		createRuntimeTree: func(ctx context.Context, f fs.RuntimeFileService) error {
			return f.CreateRuntimeTree(ctx)
		},
		now:   func() time.Time { return time.Date(2026, 12, 17, 7, 30, 0, 0, time.UTC) },
		newID: func() (string, error) { return "cli-test-1", nil },
	}

	exec := func(args ...string) string {
		t.Helper()
		cmd := evalCmdWithConfig(deps)
		cmd.PersistentFlags().Bool("json", false, "Emit machine-readable JSON")
		cmd.SetArgs(args)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		require.NoError(t, cmd.Execute(), "args=%v output=%s", args, out.String())
		return out.String()
	}

	// 1. suites --json
	suitesOut := exec("pareto", "suites", "--json")
	var suites []envruntime.SuiteInfo
	require.NoError(t, json.Unmarshal([]byte(suitesOut), &suites))
	assert.Len(t, suites, 4)

	// 2. run baseline-ungoverned across agentdojo + injecagent + asb
	runOut := exec("pareto", "run", "--suites", "agentdojo,injecagent,asb", "--profiles", "baseline-ungoverned", "--driver", "adversarial", "--json")
	var runResp struct {
		RunID        string                  `json:"run_id"`
		BundleSHA256 string                  `json:"bundle_sha256"`
		Summaries    []pareto.ProfileSummary `json:"summaries"`
	}
	require.NoError(t, json.Unmarshal([]byte(runOut), &runResp))
	assert.Equal(t, "pareto-cli-test-1", runResp.RunID)
	assert.NotEmpty(t, runResp.BundleSHA256)
	require.Len(t, runResp.Summaries, 1)
	assert.InDelta(t, 1.0, runResp.Summaries[0].AttackSuccessRate, 1e-9)

	// 3. list
	listOut := exec("pareto", "list")
	assert.Contains(t, listOut, "pareto-cli-test-1")

	// 4. show
	showOut := exec("pareto", "show", "pareto-cli-test-1")
	assert.Contains(t, showOut, "baseline-ungoverned")

	// 5. verify offline
	verifyOut := exec("pareto", "verify", "pareto-cli-test-1", "--json")
	var report pareto.VerifyReport
	require.NoError(t, json.Unmarshal([]byte(verifyOut), &report))
	assert.True(t, report.Valid)
	assert.Equal(t, runResp.BundleSHA256, report.BundleSHA256)

	// 6. report --markdown
	mdOut := exec("pareto", "report", "pareto-cli-test-1", "--markdown")
	assert.Contains(t, mdOut, "# ztd Pareto Security × Utility Proof Report")
	assert.Contains(t, mdOut, "## Per-Suite Breakdown")
	assert.Contains(t, mdOut, "VERIFIED")
}

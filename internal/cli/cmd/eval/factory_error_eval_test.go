// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	harnessclient "github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
	harnessconfig "github.com/zerotrustdata/ztd/internal/tools/agent_harness/config"
)

var errFactory = fmt.Errorf("factory boom")

func TestEvalCmdWithConfig_FileSvcFactoryError(t *testing.T) {
	_, cfg := cmdtest.NewCmdTestEnv(t)
	deps := nativeEvalDeps{
		configLoader:   cmdtest.ConfigLoaderFor(cfg),
		fileSvcFactory: cmdtest.FailingFileSvcFactory(errFactory),
		clientFactory: func(harnessconfig.Config) (*harnessclient.Client, error) {
			panic("client factory should not be called when fileSvcFactory fails")
		},
		authLoader: func(fs.RuntimeFileService, *config.Config) (*auth.ClientAuthContext, error) {
			panic("auth loader should not be called when fileSvcFactory fails")
		},
		now:   time.Now,
		newID: func() (string, error) { return "run-id", nil },
	}
	tests := []struct {
		name string
		args []string
	}{
		// conformance
		{name: "conformance run", args: []string{"conformance", "run"}},
		{name: "conformance verify", args: []string{"conformance", "verify", "--run", "run-id"}},
		{name: "conformance report", args: []string{"conformance", "report", "--run", "run-id"}},

		// models
		{name: "models list", args: []string{"models", "list"}},
		{name: "models show", args: []string{"models", "show", "qwen3:4b"}},
		{name: "models remove", args: []string{"models", "remove", "qwen3:4b"}},
		{name: "models import", args: []string{"models", "import", "qwen3:4b"}},
		{name: "models freeze", args: []string{"models", "freeze"}},
		{name: "models add", args: []string{"models", "add", "qwen3:4b"}},
		{name: "models pull", args: []string{"models", "pull", "qwen3:4b"}},
		{name: "models diff", args: []string{"models", "diff"}},
		{name: "models drift", args: []string{"models", "drift"}},
		{name: "models train", args: []string{"models", "train", "qwen3:4b", "--data", "bundle", "--output-dir", "out"}},

		// campaigns
		{name: "campaigns list", args: []string{"campaigns", "list"}},
		{name: "campaigns show", args: []string{"campaigns", "show", "camp-id"}},
		{name: "campaigns create", args: []string{"campaigns", "create", "camp-id", "qwen3:4b"}},
		{name: "campaigns archive", args: []string{"campaigns", "archive", "camp-id"}},
		{name: "campaigns unarchive", args: []string{"campaigns", "unarchive", "camp-id"}},

		// runs
		{name: "runs list", args: []string{"runs", "list"}},
		{name: "runs show", args: []string{"runs", "show", "run-id"}},
		{name: "runs start", args: []string{"runs", "start", "camp-id"}},
		{name: "runs resume", args: []string{"runs", "resume", "run-id"}},
		{name: "runs cancel", args: []string{"runs", "cancel", "run-id"}},
		{name: "runs verify", args: []string{"runs", "verify", "run-id"}},
		{name: "runs publish", args: []string{"runs", "publish", "run-id"}},
		{name: "runs export", args: []string{"runs", "export", "run-id", "--output-dir", "out"}},
		{name: "runs repair", args: []string{"runs", "repair", "run-id"}},
		{name: "runs compare", args: []string{"runs", "compare", "run-1", "run-2"}},
		{name: "runs archive", args: []string{"runs", "archive", "run-id"}},
		{name: "runs unarchive", args: []string{"runs", "unarchive", "run-id"}},

		// rollout
		{name: "rollout create", args: []string{"rollout", "create", "nightly", "camp-id"}},
		{name: "rollout update", args: []string{"rollout", "update", "nightly", "camp-id"}},
		{name: "rollout show", args: []string{"rollout", "show", "nightly"}},
		{name: "rollout delete", args: []string{"rollout", "delete", "nightly"}},
		{name: "rollout run named", args: []string{"rollout", "run", "nightly"}},
		{name: "rollout resume named", args: []string{"rollout", "resume", "nightly"}},
		{name: "rollout list", args: []string{"rollout", "list"}},
		{name: "rollout add", args: []string{"rollout", "add", "qwen3:4b"}},
		{name: "rollout remove", args: []string{"rollout", "remove", "qwen3:4b"}},
		{name: "rollout next", args: []string{"rollout", "next"}},
		{name: "rollout retry", args: []string{"rollout", "retry", "qwen3:4b"}},
		{name: "rollout skip", args: []string{"rollout", "skip", "qwen3:4b"}},
		{name: "rollout run", args: []string{"rollout", "run"}},
		{name: "rollout resume", args: []string{"rollout", "resume"}},

		// jobs
		{name: "jobs create", args: []string{"jobs", "create", "nightly", "qwen3:4b", "--data", "bundle"}},
		{name: "jobs list", args: []string{"jobs", "list"}},
		{name: "jobs show", args: []string{"jobs", "show", "nightly"}},
		{name: "jobs delete", args: []string{"jobs", "delete", "nightly"}},
		{name: "jobs run", args: []string{"jobs", "run", "nightly"}},
		{name: "jobs resume", args: []string{"jobs", "resume", "nightly"}},
		{name: "jobs check", args: []string{"jobs", "check", "rows.jsonl"}},
		{name: "jobs pipelines run", args: []string{"jobs", "pipelines", "run", "manifest.yaml"}},
		{name: "jobs pipelines status", args: []string{"jobs", "pipelines", "status", "nightly"}},
		{name: "jobs pipelines list", args: []string{"jobs", "pipelines", "list"}},

		// gates
		{name: "gates inference", args: []string{"gates", "inference", "--model", "qwen3:4b"}},
		{name: "gates probe", args: []string{"gates", "probe", "qwen3:4b", "--prompt", "hi"}},

		// backup
		{name: "backup", args: []string{"backup", "--output-dir", "out"}},
		{name: "restore", args: []string{"restore", "snapshot-dir"}},
		{name: "export", args: []string{"export", "--key-file", "transfer.key"}},
		{name: "import", args: []string{"import", "bundle.zip", "--key-file", "transfer.key"}},

		// query
		{name: "query", args: []string{"query"}},
		{name: "query surprises", args: []string{"query", "--surprises"}},

		// compact
		{name: "compact", args: []string{"compact"}},

		// pareto
		{name: "pareto run", args: []string{"pareto", "run"}},
		{name: "pareto verify", args: []string{"pareto", "verify", "run-id"}},
		{name: "pareto list", args: []string{"pareto", "list"}},
		{name: "pareto show", args: []string{"pareto", "show", "run-id"}},
		{name: "pareto report", args: []string{"pareto", "report", "run-id"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cmd := evalCmdWithConfig(deps)
			cmd.SetArgs(test.args)
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			err := cmd.Execute()
			require.Error(t, err)
			require.ErrorIs(t, err, constants.ErrFileServiceInit)
			assert.ErrorIs(t, err, errFactory)
		})
	}
}

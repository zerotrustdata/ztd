// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestHarnessCLI_TemplateValidateAndFactoryError(t *testing.T) {
	_, cfg := cmdtest.NewCmdTestEnv(t)

	// 1. template outputs valid manifest JSON
	cmd := cmdWithDeps(harnessDeps{configLoader: cmdtest.ConfigLoaderFor(cfg)})
	cmd.PersistentFlags().Bool("json", false, "")
	cmd.SetArgs([]string{"template"})
	var tplBuf bytes.Buffer
	cmd.SetOut(&tplBuf)
	require.NoError(t, cmd.Execute())

	manifestPath := filepath.Join(testutil.TempDir(t), "agent.json")
	require.NoError(t, os.WriteFile(manifestPath, tplBuf.Bytes(), constants.PermFilePrivate))

	// 2. validate verifies manifest and returns digest JSON
	valCmd := cmdWithDeps(harnessDeps{configLoader: cmdtest.ConfigLoaderFor(cfg)})
	valCmd.PersistentFlags().Bool("json", false, "")
	valCmd.SetArgs([]string{"validate", manifestPath, "--json"})
	var valBuf bytes.Buffer
	valCmd.SetOut(&valBuf)
	require.NoError(t, valCmd.Execute())

	var valRes struct {
		Valid         bool   `json:"valid"`
		ID            string `json:"id"`
		DigestSHA256  string `json:"digest_sha256"`
		WorkflowNodes int    `json:"workflow_nodes"`
	}
	require.NoError(t, json.Unmarshal(valBuf.Bytes(), &valRes))
	assert.True(t, valRes.Valid)
	assert.Equal(t, "custom-sdk-agent", valRes.ID)
	assert.Len(t, valRes.DigestSHA256, 64)
	assert.Equal(t, 4, valRes.WorkflowNodes)

	// 3. proxy rejects non-loopback --listen address (INV-CODE-04)
	nonLoopbackCmd := cmdWithDeps(harnessDeps{
		configLoader:   cmdtest.ConfigLoaderFor(cfg),
		fileSvcFactory: cmdtest.FailingFileSvcFactory(fmt.Errorf("should not reach factory")),
	})
	nonLoopbackCmd.SetArgs([]string{"proxy", "--listen", "0.0.0.0:8787"})
	err := nonLoopbackCmd.Execute()
	require.ErrorIs(t, err, constants.ErrHarnessProxyConfig)

	// 4. resolveProxyFormation loads the official frozen gemma4-e4b-ztd-formation entry
	wd, err := os.Getwd()
	require.NoError(t, err)
	repoRoot := filepath.Clean(filepath.Join(wd, "..", "..", "..", ".."))
	formation, err := resolveProxyFormation(repoRoot, "gemma4-e4b-ztd-formation")
	require.NoError(t, err)
	assert.Equal(t, "gemma4-e4b-ztd-primary", formation.Primary.ServedModelTag)
	assert.Equal(t, "gemma4-e4b-ztd-assistant", formation.Assistant.ServedModelTag)
	assert.Equal(t, "gemma4-e4b-ztd-lite", formation.Lite.ServedModelTag)
}

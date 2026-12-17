// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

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

	// 3. proxy factory error wraps constants.ErrFileServiceInit (INV-FS-08)
	errBoom := fmt.Errorf("factory boom")
	proxyCmd := cmdWithDeps(harnessDeps{
		configLoader:   cmdtest.ConfigLoaderFor(cfg),
		fileSvcFactory: cmdtest.FailingFileSvcFactory(errBoom),
	})
	proxyCmd.SetArgs([]string{"proxy"})
	err := proxyCmd.Execute()
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrFileServiceInit)
	assert.ErrorIs(t, err, errBoom)
}

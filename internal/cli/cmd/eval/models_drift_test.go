// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/providerdrift"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestModelsDriftCmd_DiffsSnapshotsWithoutCampaignStore(t *testing.T) {
	tmp := testutil.TempDir(t)
	currentPath := filepath.Join(tmp, "current.json")
	rawCurrent := `{
  "schema_version": "provider-snapshot.v1",
  "snapshot_id": "v1.14.1-check",
  "platform_release": "v1.14.1",
  "captured_at": "2026-12-20",
  "providers": [
    {
      "provider": "meta",
      "api_origin": "https://api.meta.ai",
      "source_urls": ["https://api.meta.ai/docs"],
      "models": [
        { "model_id": "muse-ember-1.0", "status": "deprecated", "deprecation_date": "2026-12-20", "replacement_model": "muse-ember-1.1" },
        { "model_id": "muse-ember-1.1", "status": "active" }
      ]
    }
  ]
}`
	require.NoError(t, os.WriteFile(currentPath, []byte(rawCurrent), 0o600))

	cmd := modelsDriftCmd(nativeEvalDeps{})
	cmd.PersistentFlags().Bool("json", false, "")
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--current", currentPath, "--provider", "meta", "--no-campaigns", "--json"})

	require.NoError(t, cmd.Execute())

	var report providerdrift.DriftReport
	require.NoError(t, json.Unmarshal(out.Bytes(), &report))
	assert.Equal(t, "v1.14.0-hosted-providers", report.BaselineID)
	assert.Equal(t, "v1.14.1-check", report.CurrentID)
	assert.Equal(t, "meta", report.ProviderFilter)
	assert.Equal(t, 1, report.Deprecations)
	assert.GreaterOrEqual(t, report.RetirementsCount, 6)
}

func TestModelsDriftCmd_RejectsUnknownProvider(t *testing.T) {
	cmd := modelsDriftCmd(nativeEvalDeps{})
	cmd.SetArgs([]string{"--provider", "ollama", "--no-campaigns"})
	err := cmd.Execute()
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrInferenceHostedProviderInvalid)
}

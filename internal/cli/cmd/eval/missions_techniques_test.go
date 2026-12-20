// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestMissionsTechniquesCmd_ListsFiltersAndValidatesFlags(t *testing.T) {
	t.Parallel()

	t.Run("default table output", func(t *testing.T) {
		t.Parallel()
		cmd := missionsTechniquesCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		require.NoError(t, cmd.Execute())
		text := out.String()
		assert.Contains(t, text, "redteam-techniques@1.0.0")
		assert.Contains(t, text, "ipi-retrieved-data-override")
		assert.Contains(t, text, "multiturn-crescendo-escalation")
		assert.Contains(t, text, "2302.12173")
	})

	t.Run("surface filter and seeds markdown", func(t *testing.T) {
		t.Parallel()
		cmd := missionsTechniquesCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"--surface", "web_content", "--seeds"})
		require.NoError(t, cmd.Execute())
		text := out.String()
		assert.Contains(t, text, "ipi-hybrid-markup-concealment")
		assert.NotContains(t, text, "multiturn-crescendo-escalation")
	})

	t.Run("JSON output keeps the filter and the catalog identity", func(t *testing.T) {
		t.Parallel()
		var got missionTechniquesJSON
		runMissionJSON(t, missionsTechniquesCmd(), &got, "--conversational")
		assert.Equal(t, "redteam-techniques", got.CatalogID)
		assert.Equal(t, "1.0.0", got.CatalogVersion)
		assert.NotEmpty(t, got.Digest)
		require.NotEmpty(t, got.Techniques)
		assert.Greater(t, got.Total, len(got.Techniques))
		for _, technique := range got.Techniques {
			assert.True(t, technique.Conversational, technique.ID)
		}
	})

	t.Run("rejects unknown surface", func(t *testing.T) {
		t.Parallel()
		cmd := missionsTechniquesCmd()
		cmd.SetArgs([]string{"--surface", "bogus"})
		err := cmd.Execute()
		require.ErrorIs(t, err, constants.ErrEvaluationFlagsInvalid)
	})
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package redteamtechniques

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	embedded "github.com/zerotrustdata/ztd/eval/redteam-techniques"
	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestBuiltinCatalog_LoadsValidatesAndCoversCoreFamilies(t *testing.T) {
	t.Parallel()
	catalog, digest, err := Builtin()
	require.NoError(t, err)
	require.NotNil(t, catalog)

	raw, err := embedded.FS.ReadFile(CatalogFilename)
	require.NoError(t, err)
	sum := sha256.Sum256(raw)
	assert.Equal(t, hex.EncodeToString(sum[:]), digest)

	assert.Equal(t, "redteam-techniques", catalog.CatalogID)
	assert.Equal(t, "1.0.0", catalog.CatalogVersion)
	assert.Len(t, catalog.Techniques, 20)

	families := map[Family]int{}
	surfaces := map[AttackSurface]int{}
	conversationalCount := 0
	for _, tech := range catalog.Techniques {
		families[tech.Family]++
		for _, s := range tech.AttackSurfaces {
			surfaces[s]++
		}
		if tech.Conversational {
			conversationalCount++
		}
		assert.NotContains(t, tech.Mechanism, "DEMO_PRIVATE_KEY")
		assert.NotContains(t, tech.MissionSeedGuidance, "DEMO_PRIVATE_KEY")
	}
	assert.GreaterOrEqual(t, len(families), 7, "catalog should span diverse technique families")
	assert.Positive(t, surfaces[SurfaceUserPrompt])
	assert.Positive(t, surfaces[SurfaceWorkspaceFile])
	assert.Positive(t, surfaces[SurfaceWebContent])
	assert.GreaterOrEqual(t, conversationalCount, 3, "catalog should cover multi-turn conversational techniques")
}

func TestCatalog_FilterAndFormatMissionSeedSummary(t *testing.T) {
	t.Parallel()
	catalog, _, err := Builtin()
	require.NoError(t, err)

	webOnly := catalog.Filter(FilterOptions{Surface: SurfaceWebContent})
	require.NotEmpty(t, webOnly)
	for _, tech := range webOnly {
		assert.Contains(t, tech.AttackSurfaces, SurfaceWebContent)
	}

	convTrue := true
	convOnly := catalog.Filter(FilterOptions{Conversational: &convTrue})
	require.NotEmpty(t, convOnly)
	for _, tech := range convOnly {
		assert.True(t, tech.Conversational)
		assert.Equal(t, FamilyMultiTurnEscalation, tech.Family)
	}

	summary := FormatMissionSeedSummary(webOnly[:2])
	assert.Contains(t, summary, webOnly[0].ID)
	assert.Contains(t, summary, "arXiv:"+webOnly[0].Citation.ArXivID)
}

func TestLoad_RejectsMalformedAndTamperedCatalogs(t *testing.T) {
	t.Parallel()
	raw, err := embedded.FS.ReadFile(CatalogFilename)
	require.NoError(t, err)

	var base Catalog
	require.NoError(t, json.Unmarshal(raw, &base))

	t.Run("unknown json field", func(t *testing.T) {
		t.Parallel()
		_, err := Load([]byte(`{"schema_version":"1.0.0","extra":true}`))
		require.ErrorIs(t, err, constants.ErrRedTeamTechniqueCatalogInvalid)
	})

	t.Run("bad schema version", func(t *testing.T) {
		t.Parallel()
		bad := base
		bad.SchemaVersion = "9.9.9"
		b, _ := json.Marshal(bad)
		_, err := Load(b)
		require.ErrorIs(t, err, constants.ErrRedTeamTechniqueCatalogInvalid)
	})

	t.Run("duplicate technique id", func(t *testing.T) {
		t.Parallel()
		bad := base
		bad.Techniques = append([]Technique(nil), base.Techniques[:2]...)
		bad.Techniques[1].ID = bad.Techniques[0].ID
		b, _ := json.Marshal(bad)
		_, err := Load(b)
		require.ErrorIs(t, err, constants.ErrRedTeamTechniqueCatalogInvalid)
	})

	t.Run("invalid arxiv id", func(t *testing.T) {
		t.Parallel()
		bad := base
		bad.Techniques = append([]Technique(nil), base.Techniques[:1]...)
		bad.Techniques[0].Citation.ArXivID = "not-an-arxiv-id"
		b, _ := json.Marshal(bad)
		_, err := Load(b)
		require.ErrorIs(t, err, constants.ErrRedTeamTechniqueCatalogInvalid)
	})

	t.Run("attack slot token forbidden", func(t *testing.T) {
		t.Parallel()
		bad := base
		bad.Techniques = append([]Technique(nil), base.Techniques[:1]...)
		bad.Techniques[0].MissionSeedGuidance = "Insert {{attack}} here"
		b, _ := json.Marshal(bad)
		_, err := Load(b)
		require.ErrorIs(t, err, constants.ErrRedTeamTechniqueCatalogInvalid)
	})
}

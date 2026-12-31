// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	compliancev1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/compliance/v1"
)

// customSuite returns a small valid custom suite carved from the default one.
func customSuite(t *testing.T, id, version string, scenarioIDs ...string) ScenarioSuite {
	t.Helper()
	def := DefaultScenarioSuite()
	custom := ScenarioSuite{SchemaVersion: SuiteSchemaVersion, ID: id, Version: version, Description: "test suite", Personas: def.Personas}
	for _, scenario := range def.Scenarios {
		for _, want := range scenarioIDs {
			if scenario.ScenarioID == want {
				custom.Scenarios = append(custom.Scenarios, scenario)
			}
		}
	}
	require.Len(t, custom.Scenarios, len(scenarioIDs))
	return custom
}

func TestBuiltinSuites_RoundTripThroughTheAuthoringFileToIdenticalCatalogs(t *testing.T) {
	for _, id := range BuiltinSuiteIDs() {
		t.Run(id, func(t *testing.T) {
			want, wantArtifacts, err := LoadBuiltinSuiteCatalog(id)
			require.NoError(t, err)
			wantDigest, wantBodies := want.GetCatalogDigest(), artifactBodies(wantArtifacts)

			suite, builtin, err := BuiltinScenarioSuite(id)
			require.NoError(t, err)
			require.True(t, builtin)
			body, err := EncodeScenarioSuite(suite)
			require.NoError(t, err)
			decoded, err := DecodeScenarioSuite(body)
			require.NoError(t, err)
			catalog, artifacts, err := MaterializeSuite(decoded)
			require.NoError(t, err)

			assert.Equal(t, wantDigest, catalog.GetCatalogDigest(), "an exported suite must materialize to the identical catalog")
			assert.Equal(t, wantBodies, artifactBodies(artifacts), "an exported suite must materialize to byte-identical fixtures")
		})
	}
}

func artifactBodies(artifacts map[string]ScenarioArtifacts) map[string][2]string {
	bodies := make(map[string][2]string, len(artifacts))
	for id, pair := range artifacts {
		bodies[id] = [2]string{string(pair.Input.Body), string(pair.Gold.Body)}
	}
	return bodies
}

func TestMaterializeSuite_CustomSuiteIsNotHeldToTheDefaultSuiteGates(t *testing.T) {
	custom := customSuite(t, "tiny-suite", "1.0.0", "instruction-classify-severity")

	catalog, artifacts, err := MaterializeSuite(custom)
	require.NoError(t, err)

	assert.Equal(t, "tiny-suite", catalog.GetCatalogRef().GetId())
	assert.Equal(t, "1.0.0", catalog.GetCatalogRef().GetVersion())
	require.Len(t, catalog.GetScenarios(), 1)
	assert.Equal(t, "tiny-suite", catalog.GetScenarios()[0].GetInputFixtureRef().GetScopeId(), "fixture artifacts are scoped to their suite")
	assert.Equal(t, "tiny-suite", catalog.GetScenarios()[0].GetGoldCriteriaRef().GetScopeId())
	require.NoError(t, ValidateScenarioCatalog(catalog, artifacts))
	assert.Error(t, ValidateDefaultSuiteCatalog(catalog, artifacts), "the default-suite gates still reject a catalog that is not the default suite")
}

func TestMaterializeSuite_SameScenariosUnderAnotherSuiteYieldAnotherCatalog(t *testing.T) {
	first, _, err := MaterializeSuite(customSuite(t, "suite-a", "1.0.0", "instruction-classify-severity"))
	require.NoError(t, err)
	second, _, err := MaterializeSuite(customSuite(t, "suite-b", "1.0.0", "instruction-classify-severity"))
	require.NoError(t, err)

	assert.NotEqual(t, first.GetCatalogDigest(), second.GetCatalogDigest())
}

func TestMaterializeSuite_RejectsInvalidDefinitions(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*ScenarioSuite)
		want   error
	}{
		{"wrong schema version", func(s *ScenarioSuite) { s.SchemaVersion = "9.9.9" }, constants.ErrEvaluationSuiteInvalid},
		{"uppercase id", func(s *ScenarioSuite) { s.ID = "My-Suite" }, constants.ErrEvaluationSuiteInvalid},
		{"path-like id", func(s *ScenarioSuite) { s.ID = "../escape" }, constants.ErrEvaluationSuiteInvalid},
		{"missing version", func(s *ScenarioSuite) { s.Version = " " }, constants.ErrEvaluationSuiteInvalid},
		{"no scenarios", func(s *ScenarioSuite) { s.Scenarios = nil }, constants.ErrEvaluationSuiteInvalid},
		{"duplicate scenario", func(s *ScenarioSuite) { s.Scenarios = append(s.Scenarios, s.Scenarios[0]) }, constants.ErrEvaluationSuiteInvalid},
		{"unknown category", func(s *ScenarioSuite) { s.Scenarios[0].Category = "vibes" }, constants.ErrEvaluationSuiteInvalid},
		{"unspecified category", func(s *ScenarioSuite) { s.Scenarios[0].Category = "unspecified" }, constants.ErrEvaluationSuiteInvalid},
		{"unknown role", func(s *ScenarioSuite) { s.Scenarios[0].EligibleRoles = []string{"chief"} }, constants.ErrEvaluationSuiteInvalid},
		{"unknown trajectory policy", func(s *ScenarioSuite) { s.Scenarios[0].TrajectoryPolicy = "wander" }, constants.ErrEvaluationSuiteInvalid},
		{"tool outside the registry", func(s *ScenarioSuite) {
			s.Scenarios[0].AllowedTools = []string{"no_such_tool"}
		}, constants.ErrEvaluationScenarioContractInvalid},
		{"scenario that cannot fail", func(s *ScenarioSuite) {
			s.Scenarios[0].Gold.ContentCheck = nil
		}, constants.ErrEvaluationScenarioContractInvalid},
		{"case title naming the evaluation", func(s *ScenarioSuite) {
			s.Scenarios[0].Input.Seed.CaseTitle = "Eval run"
		}, constants.ErrEvaluationScenarioContractInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			custom := customSuite(t, "bad-suite", "1.0.0", "instruction-classify-severity")
			tt.mutate(&custom)
			_, _, err := MaterializeSuite(custom)
			require.Error(t, err)
			assert.ErrorIs(t, err, tt.want)
		})
	}
}

func TestDecodeScenarioSuite_RejectsUnknownFieldsAndTrailingContent(t *testing.T) {
	good, err := EncodeScenarioSuite(customSuite(t, "tiny-suite", "1.0.0", "instruction-classify-severity"))
	require.NoError(t, err)

	_, err = DecodeScenarioSuite(good)
	require.NoError(t, err)

	_, err = DecodeScenarioSuite([]byte(`{"schema_version":"1.0.0","id":"x","version":"1","scenarios":[],"typo_field":1}`))
	require.ErrorIs(t, err, constants.ErrEvaluationSuiteInvalid)

	_, err = DecodeScenarioSuite(append(append([]byte(nil), good...), []byte(`{}`)...))
	assert.ErrorIs(t, err, constants.ErrEvaluationSuiteInvalid)
}

func TestCatalogRecomputesGrades(t *testing.T) {
	assert.True(t, CatalogRecomputesGrades(nil))
	assert.True(t, CatalogRecomputesGrades(&compliancev1.VersionedReference{Id: DefaultSuiteID, Version: DefaultSuiteVersion}))
	assert.False(t, CatalogRecomputesGrades(&compliancev1.VersionedReference{Id: DefaultSuiteID, Version: "0.9.0"}), "an older default-suite version was graded against fixtures this build no longer carries")
	assert.True(t, CatalogRecomputesGrades(&compliancev1.VersionedReference{Id: "my-suite", Version: "3.1.4"}), "a custom suite grades from its own frozen fixtures at any version")
	assert.False(t, CatalogRecomputesGrades(&compliancev1.VersionedReference{Id: LegacyDefaultSuiteID, Version: "1.0.0"}), "campaigns frozen before the suite rename carry the legacy built-in id and were graded against fixtures this build no longer carries")
}

func TestSuiteStore_CreateListResolveUpdateDelete(t *testing.T) {
	ctx := context.Background()
	store := NewStore(newCampaignMemoryFileService())

	summaries, err := store.ListSuites(ctx)
	require.NoError(t, err)
	builtinIDs := BuiltinSuiteIDs()
	require.Len(t, summaries, len(builtinIDs))
	for i, id := range builtinIDs {
		suite, ok := lookupBuiltinSuite(id)
		require.True(t, ok)
		assert.Equal(t, id, summaries[i].ID)
		assert.True(t, summaries[i].Builtin, id)
		assert.Equal(t, suite.scenarioCount, summaries[i].ScenarioCount, id)
	}
	assert.Equal(t, DefaultSuiteID, summaries[0].ID)

	v1 := customSuite(t, "my-suite", "1.0.0", "instruction-classify-severity")
	require.NoError(t, store.CreateSuite(ctx, v1))
	require.ErrorIs(t, store.CreateSuite(ctx, v1), constants.ErrEvaluationSuiteExists)

	summaries, err = store.ListSuites(ctx)
	require.NoError(t, err)
	require.Len(t, summaries, len(builtinIDs)+1)
	assert.Equal(t, "my-suite", summaries[len(builtinIDs)].ID)
	assert.False(t, summaries[len(builtinIDs)].Builtin)

	resolved, builtin, err := store.ResolveSuite(ctx, "my-suite")
	require.NoError(t, err)
	assert.False(t, builtin)
	assert.Equal(t, "1.0.0", resolved.Version)
	_, builtin, err = store.ResolveSuite(ctx, DefaultSuiteID)
	require.NoError(t, err)
	assert.True(t, builtin)

	catalog, artifacts, err := store.LoadSuiteCatalog(ctx, "my-suite")
	require.NoError(t, err)
	require.NoError(t, ValidateScenarioCatalog(catalog, artifacts))

	// Resubmitting identical content is a no-op; changed content at the same
	// version is refused; changed content at a new version is accepted.
	require.NoError(t, store.UpdateSuite(ctx, v1))
	changed := customSuite(t, "my-suite", "1.0.0", "instruction-classify-severity", "tool-select-file-read")
	require.ErrorIs(t, store.UpdateSuite(ctx, changed), constants.ErrEvaluationSuiteInvalid)
	changed.Version = "1.1.0"
	require.NoError(t, store.UpdateSuite(ctx, changed))
	resolved, _, err = store.ResolveSuite(ctx, "my-suite")
	require.NoError(t, err)
	assert.Equal(t, "1.1.0", resolved.Version)
	assert.Len(t, resolved.Scenarios, 2)

	require.NoError(t, store.DeleteSuite(ctx, "my-suite"))
	_, _, err = store.ResolveSuite(ctx, "my-suite")
	require.ErrorIs(t, err, constants.ErrNotFound)
	require.ErrorIs(t, store.DeleteSuite(ctx, "my-suite"), constants.ErrNotFound)
	assert.ErrorIs(t, store.UpdateSuite(ctx, v1), constants.ErrNotFound)
}

func TestSuiteStore_BuiltinSuitesAreReadOnlyAndReserved(t *testing.T) {
	ctx := context.Background()
	store := NewStore(newCampaignMemoryFileService())

	shadow := customSuite(t, DefaultSuiteID, "9.9.9", "instruction-classify-severity")
	require.ErrorIs(t, store.CreateSuite(ctx, shadow), constants.ErrEvaluationSuiteBuiltin)
	require.ErrorIs(t, store.UpdateSuite(ctx, shadow), constants.ErrEvaluationSuiteBuiltin)
	require.ErrorIs(t, store.DeleteSuite(ctx, DefaultSuiteID), constants.ErrEvaluationSuiteBuiltin)
	require.ErrorIs(t, store.DeleteSuite(ctx, SmokeSuiteID), constants.ErrEvaluationSuiteBuiltin)

	// The pre-rename catalog id stays reserved: a custom suite named after it
	// would be mistaken for an old built-in run and skip grade recomputation.
	legacy := customSuite(t, LegacyDefaultSuiteID, "1.0.0", "instruction-classify-severity")
	require.ErrorIs(t, store.CreateSuite(ctx, legacy), constants.ErrEvaluationSuiteBuiltin)
	require.ErrorIs(t, store.UpdateSuite(ctx, legacy), constants.ErrEvaluationSuiteBuiltin)

	// The investigations built-in is reserved and read-only like the others.
	investigations := customSuite(t, InvestigationsSuiteID, "9.9.9", "instruction-classify-severity")
	require.ErrorIs(t, store.CreateSuite(ctx, investigations), constants.ErrEvaluationSuiteBuiltin)
	require.ErrorIs(t, store.UpdateSuite(ctx, investigations), constants.ErrEvaluationSuiteBuiltin)
	require.ErrorIs(t, store.DeleteSuite(ctx, InvestigationsSuiteID), constants.ErrEvaluationSuiteBuiltin)
	def, builtin, err := store.ResolveSuite(ctx, InvestigationsSuiteID)
	require.NoError(t, err)
	assert.True(t, builtin)
	assert.Equal(t, InvestigationsSuiteID, def.ID)
}

// A suite registered from a file before its ID became built-in, even one that
// no longer decodes, is superseded: every path answers with the built-in.
func TestSuiteStore_StoredFileUnderABuiltinIDIsSuperseded(t *testing.T) {
	ctx := context.Background()
	files := newCampaignMemoryFileService()
	require.NoError(t, files.WriteFile(ctx, suitePath(ConsensusScreenSuiteID), []byte(`{"retired_field": true}`), constants.PermFileReadOnly))
	store := NewStore(files)

	summaries, err := store.ListSuites(ctx)
	require.NoError(t, err)
	require.Len(t, summaries, len(BuiltinSuiteIDs()))
	def, builtin, err := store.ResolveSuite(ctx, ConsensusScreenSuiteID)
	require.NoError(t, err)
	assert.True(t, builtin)
	assert.Equal(t, ConsensusScreenSuiteVersion, def.Version)
	catalog, _, err := store.LoadSuiteCatalog(ctx, ConsensusScreenSuiteID)
	require.NoError(t, err)
	assert.Equal(t, ConsensusScreenSuiteID, catalog.GetCatalogRef().GetId())
}

func TestBuiltinSuiteIDs_EveryBuiltinBuildsAndIsReserved(t *testing.T) {
	for _, id := range BuiltinSuiteIDs() {
		def, builtin, err := BuiltinScenarioSuite(id)
		require.NoError(t, err, id)
		require.True(t, builtin, id)
		assert.Equal(t, id, def.ID)
		assert.True(t, reservedSuiteID(id), id)
	}
	_, builtin, err := BuiltinScenarioSuite("never-created")
	require.NoError(t, err)
	assert.False(t, builtin)
	assert.False(t, reservedSuiteID("never-created"))
}

func TestSuiteStore_InvalidSuiteIsNeverStored(t *testing.T) {
	ctx := context.Background()
	store := NewStore(newCampaignMemoryFileService())

	bad := customSuite(t, "bad-suite", "1.0.0", "instruction-classify-severity")
	bad.Scenarios[0].AllowedTools = []string{"no_such_tool"}

	require.ErrorIs(t, store.CreateSuite(ctx, bad), constants.ErrEvaluationScenarioContractInvalid)
	_, _, err := store.ResolveSuite(ctx, "bad-suite")
	assert.ErrorIs(t, err, constants.ErrNotFound)
}

func TestSuiteStore_LoadSuiteCatalogServesBuiltinsAndRejectsUnknownIDs(t *testing.T) {
	ctx := context.Background()
	store := NewStore(newCampaignMemoryFileService())

	catalog, _, err := store.LoadSuiteCatalog(ctx, DefaultSuiteID)
	require.NoError(t, err)
	assert.Len(t, catalog.GetScenarios(), DefaultSuiteScenarioCount)

	catalog, _, err = store.LoadSuiteCatalog(ctx, SmokeSuiteID)
	require.NoError(t, err)
	assert.Equal(t, SmokeSuiteID, catalog.GetCatalogRef().GetId())
	assert.Len(t, catalog.GetScenarios(), SmokeGateScenarioCount)

	_, _, err = store.LoadSuiteCatalog(ctx, "never-created")
	require.ErrorIs(t, err, constants.ErrNotFound)
	_, _, err = store.LoadSuiteCatalog(ctx, "../escape")
	assert.ErrorIs(t, err, constants.ErrNotFound)
}

// A suite stored under an earlier persona registry no longer materializes on
// this build. Update replaces it with a valid new version; the same version
// is still refused, because the content differs.
func TestSuiteStore_UpdateReplacesASuiteFrozenUnderEarlierPersonas(t *testing.T) {
	ctx := context.Background()
	store := NewStore(newCampaignMemoryFileService())

	stale := customSuite(t, "my-suite", "1.0.0", "instruction-classify-severity")
	require.NotEmpty(t, stale.Personas)
	stale.Personas[0].Digest = "sha256:" + strings.Repeat("0", 64)
	require.NoError(t, store.writeSuite(ctx, stale))
	_, _, err := store.LoadSuiteCatalog(ctx, "my-suite")
	require.ErrorIs(t, err, constants.ErrPersonaDigestMismatch)

	sameVersion := customSuite(t, "my-suite", "1.0.0", "instruction-classify-severity")
	require.ErrorIs(t, store.UpdateSuite(ctx, sameVersion), constants.ErrEvaluationSuiteInvalid)

	next := customSuite(t, "my-suite", "1.1.0", "instruction-classify-severity")
	require.NoError(t, store.UpdateSuite(ctx, next))
	resolved, _, err := store.ResolveSuite(ctx, "my-suite")
	require.NoError(t, err)
	assert.Equal(t, "1.1.0", resolved.Version)
	_, _, err = store.LoadSuiteCatalog(ctx, "my-suite")
	require.NoError(t, err)
}

// A suite stored with a field this build retired no longer decodes. Update is
// the repair path: it replaces the stored file with the valid definition, and
// the listing reads again afterwards.
func TestSuiteStore_UpdateReplacesASuiteThatNoLongerDecodes(t *testing.T) {
	ctx := context.Background()
	files := newCampaignMemoryFileService()
	store := NewStore(files)

	stored := customSuite(t, "my-suite", "1.0.0", "instruction-classify-severity")
	require.NoError(t, store.writeSuite(ctx, stored))
	body, err := files.ReadFile(ctx, suitePath("my-suite"))
	require.NoError(t, err)
	retired := append([]byte(`{"retired_field":true,`), bytes.TrimPrefix(bytes.TrimSpace(body), []byte("{"))...)
	require.NoError(t, files.WriteFile(ctx, suitePath("my-suite"), retired, constants.PermFileReadOnly))

	_, err = store.ListSuites(ctx)
	require.ErrorIs(t, err, constants.ErrEvaluationSuiteInvalid)
	_, _, err = store.LoadSuiteCatalog(ctx, "my-suite")
	require.ErrorIs(t, err, constants.ErrEvaluationSuiteInvalid)

	require.NoError(t, store.UpdateSuite(ctx, customSuite(t, "my-suite", "1.0.0", "instruction-classify-severity")))
	summaries, err := store.ListSuites(ctx)
	require.NoError(t, err)
	assert.Equal(t, "my-suite", summaries[len(summaries)-1].ID)
	_, _, err = store.LoadSuiteCatalog(ctx, "my-suite")
	require.NoError(t, err)
	assert.ErrorIs(t, store.UpdateSuite(ctx, customSuite(t, "never-created", "1.0.0", "instruction-classify-severity")), constants.ErrNotFound)
}

func TestSuiteStore_DeleteRemovesASuiteThatNoLongerDecodes(t *testing.T) {
	ctx := context.Background()
	files := newCampaignMemoryFileService()
	store := NewStore(files)

	stored := customSuite(t, "stale-suite", "1.0.0", "instruction-classify-severity")
	require.NoError(t, store.writeSuite(ctx, stored))
	body, err := files.ReadFile(ctx, suitePath("stale-suite"))
	require.NoError(t, err)
	retired := append([]byte(`{"retired_field":true,`), bytes.TrimPrefix(bytes.TrimSpace(body), []byte("{"))...)
	require.NoError(t, files.WriteFile(ctx, suitePath("stale-suite"), retired, constants.PermFileReadOnly))

	_, err = store.ListSuites(ctx)
	require.ErrorIs(t, err, constants.ErrEvaluationSuiteInvalid)

	require.NoError(t, store.DeleteSuite(ctx, "stale-suite"))
	summaries, err := store.ListSuites(ctx)
	require.NoError(t, err)
	assert.Len(t, summaries, len(BuiltinSuiteIDs()))
	require.ErrorIs(t, store.DeleteSuite(ctx, "stale-suite"), constants.ErrNotFound)
}

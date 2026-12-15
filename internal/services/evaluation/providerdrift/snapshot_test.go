// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package providerdrift

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestBuiltinBaseline_ValidatesAndPinsActiveProviders(t *testing.T) {
	snap, digest, err := BuiltinBaseline()
	require.NoError(t, err)
	assert.Len(t, digest, 64)
	assert.Equal(t, SnapshotSchemaVersion, snap.SchemaVersion)
	assert.Equal(t, "v1.14.0-hosted-providers", snap.SnapshotID)
	assert.GreaterOrEqual(t, len(snap.Providers), 6)
	assert.GreaterOrEqual(t, snap.ModelCount(), 70)

	seen := map[string]bool{}
	for _, p := range snap.Providers {
		seen[p.Provider] = true
	}
	for _, want := range []string{"nebius", "meta", "mistral", "openai", "gemini", "baseten"} {
		assert.True(t, seen[want], "expected provider %s in baseline", want)
	}
}

func TestParseSnapshot_RejectsInvalidInputs(t *testing.T) {
	cases := map[string]string{
		"unknown field": `{"schema_version":"provider-snapshot.v1","snapshot_id":"s","platform_release":"v1.14.0","captured_at":"2026-12-14","extra":1,"providers":[]}`,
		"bad schema":    `{"schema_version":"provider-snapshot.v99","snapshot_id":"s","platform_release":"v1.14.0","captured_at":"2026-12-14","providers":[]}`,
		"bad provider":  `{"schema_version":"provider-snapshot.v1","snapshot_id":"s","platform_release":"v1.14.0","captured_at":"2026-12-14","providers":[{"provider":"ollama","api_origin":"https://example.com","source_urls":["https://example.com"],"models":[{"model_id":"m","status":"active"}]}]}`,
		"wrong origin":  `{"schema_version":"provider-snapshot.v1","snapshot_id":"s","platform_release":"v1.14.0","captured_at":"2026-12-14","providers":[{"provider":"meta","api_origin":"https://evil.example","source_urls":["https://api.meta.ai/docs"],"models":[{"model_id":"muse-ember-1.1","status":"active"}]}]}`,
		"http url":      `{"schema_version":"provider-snapshot.v1","snapshot_id":"s","platform_release":"v1.14.0","captured_at":"2026-12-14","providers":[{"provider":"meta","api_origin":"https://api.meta.ai","source_urls":["http://api.meta.ai/docs"],"models":[{"model_id":"muse-ember-1.1","status":"active"}]}]}`,
		"dup model":     `{"schema_version":"provider-snapshot.v1","snapshot_id":"s","platform_release":"v1.14.0","captured_at":"2026-12-14","providers":[{"provider":"meta","api_origin":"https://api.meta.ai","source_urls":["https://api.meta.ai/docs"],"models":[{"model_id":"muse-ember-1.1","status":"active"},{"model_id":"muse-ember-1.1","status":"active"}]}]}`,
		"neg price":     `{"schema_version":"provider-snapshot.v1","snapshot_id":"s","platform_release":"v1.14.0","captured_at":"2026-12-14","providers":[{"provider":"meta","api_origin":"https://api.meta.ai","source_urls":["https://api.meta.ai/docs"],"models":[{"model_id":"muse-ember-1.1","status":"active","input_price_per_mtok":-1}]}]}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := ParseSnapshot([]byte(body))
			require.Error(t, err)
			assert.ErrorIs(t, err, constants.ErrEvaluationProviderSnapshotInvalid)
		})
	}
}

func TestDiffSnapshotsAndCampaignImpact(t *testing.T) {
	p1 := 1.0
	p2 := 1.5
	baseline := Snapshot{
		SchemaVersion:   SnapshotSchemaVersion,
		SnapshotID:      "base",
		PlatformRelease: "v1.14.0",
		CapturedAt:      "2026-12-14",
		Providers: []ProviderSnapshot{{
			Provider:   "meta",
			APIOrigin:  "https://api.meta.ai",
			SourceURLs: []string{"https://api.meta.ai/docs"},
			Models: []ModelSnapshot{
				{ModelID: "muse-ember-1.0", Status: StatusActive, InputPricePerMTok: &p1, ContextWindow: 131072},
				{ModelID: "muse-ember-1.1", Status: StatusActive, InputPricePerMTok: &p1, ContextWindow: 131072},
				{ModelID: "muse-spark-1.1", Status: StatusActive},
			},
		}},
	}
	current := Snapshot{
		SchemaVersion:   SnapshotSchemaVersion,
		SnapshotID:      "curr",
		PlatformRelease: "v1.14.1",
		CapturedAt:      "2026-12-20",
		Providers: []ProviderSnapshot{{
			Provider:   "meta",
			APIOrigin:  "https://api.meta.ai",
			SourceURLs: []string{"https://api.meta.ai/docs"},
			Models: []ModelSnapshot{
				{ModelID: "muse-ember-1.0", Status: StatusDeprecated, DeprecationDate: "2026-12-20", RetirementDate: "2027-03-01", ReplacementModel: "muse-ember-1.1", InputPricePerMTok: &p1, ContextWindow: 131072},
				{ModelID: "muse-ember-1.1", Status: StatusActive, InputPricePerMTok: &p2, ContextWindow: 262144},
				{ModelID: "muse-ember-1.2", Status: StatusActive},
			},
		}},
	}

	require.NoError(t, ValidateSnapshot(baseline))
	require.NoError(t, ValidateSnapshot(current))

	report := DiffSnapshots(baseline, current, "")
	assert.Equal(t, 1, report.RetirementsCount)
	assert.Equal(t, 1, report.Deprecations)
	assert.Equal(t, 1, report.PriceChanges)

	kinds := map[DriftKind]bool{}
	for _, f := range report.Findings {
		kinds[f.Kind] = true
	}
	assert.True(t, kinds[DriftModelDeprecated])
	assert.True(t, kinds[DriftModelRemoved])
	assert.True(t, kinds[DriftModelAdded])
	assert.True(t, kinds[DriftPriceChanged])
	assert.True(t, kinds[DriftContextChanged])
	assert.True(t, kinds[DriftReplacementChanged])

	refs := []CampaignModelRef{
		{Source: "campaign", CampaignID: "c1", Provider: "meta", ServedModelTag: "muse-ember-1.0", Role: "subject"},
		{Source: "campaign", CampaignID: "c2", Provider: "meta", ServedModelTag: "muse-spark-1.1", Role: "subject"},
		{Source: "registry", Provider: "meta", ServedModelTag: "muse-untracked-9.9", Role: "registry"},
	}
	AttachCampaignImpact(&report, current, refs)
	assert.Equal(t, 3, report.EvaluatedRefs)
	require.GreaterOrEqual(t, len(report.CampaignImpacts), 3)

	impactKinds := map[string]DriftKind{}
	for _, imp := range report.CampaignImpacts {
		impactKinds[imp.ServedModelTag] = imp.Kind
	}
	assert.Equal(t, DriftModelRemoved, impactKinds["muse-spark-1.1"])
	assert.Equal(t, DriftUntrackedInSnapshot, impactKinds["muse-untracked-9.9"])
}

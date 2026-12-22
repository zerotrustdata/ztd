// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

// createLegacyCampaign persists a campaign spec as v2.2.7 froze it: no
// platform release in the spec or its digest.
func (e *runEnv) createLegacyCampaign(t *testing.T, campaignID string) {
	t.Helper()
	e.createCampaign(t, campaignID)
	spec, err := e.store(t).LoadCampaignSpec(context.Background(), campaignID)
	require.NoError(t, err)
	spec.PlatformRelease, spec.SourceRevision = "", ""
	spec.CampaignDigest, err = evaluation.ComputeCampaignSpecDigest(spec)
	require.NoError(t, err)
	require.NoError(t, e.store(t).SaveCampaignSpec(context.Background(), spec))
}

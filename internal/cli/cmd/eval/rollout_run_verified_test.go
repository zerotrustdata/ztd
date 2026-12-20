// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

// markVerifiedOn queues qwen3:4b as verified by a prepared run of a model
// campaign over the given suite.
func markVerifiedOn(t *testing.T, env *runEnv, suiteID string) {
	t.Helper()
	env.mustRun(t, "rollout", "add", "qwen3:4b")
	campaignID := "verified-on-" + suiteID
	env.createSuiteCampaign(t, campaignID, suiteID)
	runID := env.startStoredRun(t, campaignID, "run-verified")
	_, err := evaluation.MarkCampaignQueueEntry(evaluation.MarkCampaignQueueEntryRequest{
		FileService:   env.fileSvc(t),
		VariantID:     "qwen3-4b",
		Status:        evaluation.QueueStatusVerified,
		VerifiedRunID: runID,
	})
	require.NoError(t, err)
}

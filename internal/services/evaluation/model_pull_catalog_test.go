// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/llamacpp"
)

// TestModelPullCatalog_EveryGGUFEntryIsPinned requires every checked-in
// catalog entry that names a Hugging Face GGUF repository to pin a commit,
// a router model ID, and every file's SHA-256 and size, so a llama.cpp stage
// of it is content-addressed and passes the Operator's payload validation.
func TestModelPullCatalog_EveryGGUFEntryIsPinned(t *testing.T) {
	t.Parallel()

	catalog, err := LoadModelPullCatalog(filepath.Join("..", "..", "..", DefaultModelPullCatalogRelPath))
	require.NoError(t, err)
	pinned := 0
	modelIDs := map[string]string{}
	for _, entry := range catalog.Models {
		if entry.Staging.HFGGUFRepo == "" {
			continue
		}
		pinned++
		t.Run(entry.VariantID, func(t *testing.T) {
			t.Parallel()
			request, err := entry.LlamaCppStageRequest("exec-catalog-check", 0)
			require.NoError(t, err)
			require.NoError(t, llamacpp.ValidateStageRequest(request))
		})
		if previous, taken := modelIDs[entry.Staging.LlamaCppModelID]; taken {
			assert.Failf(t, "duplicate llamacpp_model_id", "%s and %s both stage as %q", previous, entry.VariantID, entry.Staging.LlamaCppModelID)
		}
		modelIDs[entry.Staging.LlamaCppModelID] = entry.VariantID
	}
	require.NotZero(t, pinned, "the catalog must name at least one Hugging Face GGUF repository")
}

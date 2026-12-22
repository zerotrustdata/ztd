// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var _ L2ConsensusPolicyStore = NoopConsensusPolicyStore{}

func TestNoopConsensusPolicyStore_GetConsensusPolicy_ReturnsNilNoError(t *testing.T) {
	t.Parallel()
	store := NoopConsensusPolicyStore{}
	policy, err := store.GetConsensusPolicy(context.Background(), "any-consensus-id")
	require.NoError(t, err, "NoopConsensusPolicyStore must never return an error")
	assert.Nil(t, policy, "NoopConsensusPolicyStore must return nil policy")
}

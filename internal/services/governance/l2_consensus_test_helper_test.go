// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"context"

	"github.com/zerotrustdata/ztd/internal/services/governance/governancetest"
)

// consensusStoreTestAdapter wraps a governancetest.SimpleConsensusStore and adapts
// it to satisfy L2ConsensusPolicyStore for test code within the governance package.
// This is the test-only replacement for the removed production ConsensusStoreAdapter.
type consensusStoreTestAdapter struct {
	Inner *governancetest.SimpleConsensusStore
}

func (a *consensusStoreTestAdapter) GetConsensusPolicy(ctx context.Context, id string) (*L2ConsensusPolicy, error) {
	policy, err := a.Inner.GetConsensus(ctx, id)
	if err != nil {
		return nil, err
	}
	if policy == nil {
		return nil, nil
	}
	return &L2ConsensusPolicy{
		MemberKeyIDs:    policy.MemberAppIDs,
		Quorum:          policy.Quorum,
		RequireDistinct: policy.RequireDistinct,
		Enabled:         policy.Enabled,
	}, nil
}

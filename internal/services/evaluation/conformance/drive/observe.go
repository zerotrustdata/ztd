// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package drive

import (
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// Observe converts one typed harness outcome into a conformance observation.
// It copies the typed message; it never inspects body text. The receipt of a
// dispatch success is filled from the dispatch result when the observation has
// none. Every driver calls Observe, so no driver converts outcomes itself.
// o must come from a call that returned no error.
func Observe(o *client.GovernedOutcome) *evalv1.ConformanceObservation {
	obs := proto.Clone(o.Observation).(*evalv1.ConformanceObservation)
	if obs.GetReceipt() == nil && o.Dispatch.GetReceipt() != nil {
		obs.Receipt = proto.Clone(o.Dispatch.GetReceipt()).(*operatorv1.EventReceipt)
	}
	for _, inference := range o.ConsensusInferences {
		obs.ConsensusInferences = append(obs.ConsensusInferences, proto.Clone(inference).(*operatorv1.ConsensusVoteInference))
	}
	return obs
}

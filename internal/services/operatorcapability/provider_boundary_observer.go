// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package operatorcapability

import (
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// ProviderBoundaryObserverStatus summarizes one active provider-boundary
// observer operator session discovered through the operator registry.
type ProviderBoundaryObserverStatus struct {
	OperatorID        string
	OperatorSessionID string
	UserID            string
	Status            string
	ObserverEnabled   bool
	Platform          string
}

// ActiveProviderBoundaryObservers returns every active operator whose
// resolved capabilities include Observer.
func ActiveProviderBoundaryObservers(operators []*operatorv1.OperatorDocument) []ProviderBoundaryObserverStatus {
	matches := make([]ProviderBoundaryObserverStatus, 0)
	for _, op := range ActiveOperatorsWithCapability(operators, constants.OperatorCapabilityObserver) {
		matches = append(matches, providerBoundaryObserverStatus(op))
	}
	return matches
}

// SelectProviderBoundaryObserverForInference resolves the provider-boundary
// observer for a local inference attempt executed by inferenceSessionID: the
// inference Operator itself when it holds observer, otherwise the single
// active dedicated observer (one without inference). No observer fails with
// constants.ErrProviderBoundaryObserverNotFound and more than one dedicated
// observer with constants.ErrProviderBoundaryObserverAmbiguous.
func SelectProviderBoundaryObserverForInference(operators []*operatorv1.OperatorDocument, inferenceSessionID string) (*ProviderBoundaryObserverStatus, error) {
	op, err := witnessForInference(operators, constants.OperatorCapabilityObserver, inferenceSessionID,
		constants.ErrProviderBoundaryObserverNotFound, constants.ErrProviderBoundaryObserverAmbiguous)
	if err != nil {
		return nil, err
	}
	selected := providerBoundaryObserverStatus(op)
	return &selected, nil
}

func providerBoundaryObserverStatus(op *operatorv1.OperatorDocument) ProviderBoundaryObserverStatus {
	return ProviderBoundaryObserverStatus{
		OperatorID:        op.GetId(),
		OperatorSessionID: op.GetOperatorSessionId(),
		UserID:            op.GetUserId(),
		Status:            op.GetStatus(),
		ObserverEnabled:   true,
		Platform:          op.GetRuntimeConfig().GetPlatform(),
	}
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package operatorcapability

import (
	"fmt"
	"strings"

	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// witnessForInference resolves the Operator that witnesses, for capability
// (observer or provenance), a local inference attempt executed by the
// Operator session inferenceSessionID:
//
//  1. An active inference Operator that also holds capability witnesses its
//     own attempts, so any number of Operators that each run their own
//     inference and models can each witness their own host concurrently.
//  2. Otherwise the witness is the single active Operator that holds
//     capability without inference (a dedicated witness on the provider host),
//     the Gateway's embedded Operator first. None fails with notFound; more
//     than one fails with ambiguous, because nothing binds a dedicated witness
//     to one provider host.
//
// An Operator that runs its own inference never witnesses another Operator's
// attempt: its provider and model store are not the ones that attempt used.
func witnessForInference(
	operators []*operatorv1.OperatorDocument,
	capability constants.OperatorCapability,
	inferenceSessionID string,
	notFound error,
	ambiguous error,
) (*operatorv1.OperatorDocument, error) {
	if inferenceSessionID == "" {
		return nil, fmt.Errorf("%s witness: inference operator session: %w", capability, constants.ErrMissingRequiredField)
	}
	capable := ActiveOperatorsWithCapability(operators, capability)
	for _, op := range capable {
		if op.GetOperatorSessionId() == inferenceSessionID {
			return op, nil
		}
	}
	dedicated := make([]*operatorv1.OperatorDocument, 0, len(capable))
	for _, op := range capable {
		if !GetOperatorCapabilities(op).Has(constants.OperatorCapabilityInference) {
			dedicated = append(dedicated, op)
		}
	}
	dedicated = PreferEmbedded(dedicated)
	switch len(dedicated) {
	case 0:
		return nil, fmt.Errorf("%w: inference operator session %s holds no %s capability and no dedicated %s Operator is active",
			notFound, inferenceSessionID, capability, capability)
	case 1:
		return dedicated[0], nil
	default:
		ids := make([]string, 0, len(dedicated))
		for _, op := range dedicated {
			ids = append(ids, op.GetId())
		}
		return nil, fmt.Errorf("%w: inference operator session %s holds no %s capability and %d dedicated %s Operators are active (%s); add %s to the inference Operator's --capabilities",
			ambiguous, inferenceSessionID, capability, len(dedicated), capability, strings.Join(ids, ", "), capability)
	}
}

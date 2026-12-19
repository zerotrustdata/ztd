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

// ProvenanceOperatorStatus summarizes one active remote provenance operator
// session discovered through the operator registry.
type ProvenanceOperatorStatus struct {
	OperatorID         string
	OperatorSessionID  string
	UserID             string
	Status             string
	ProvenanceEnabled  bool
	ModelStorageRoot   string
	ModelStorageFormat string
	Platform           string
}

// ActiveProvenanceOperators returns every active operator whose
// resolved capabilities include Provenance.
func ActiveProvenanceOperators(operators []*operatorv1.OperatorDocument) []ProvenanceOperatorStatus {
	matches := make([]ProvenanceOperatorStatus, 0)
	for _, op := range ActiveOperatorsWithCapability(operators, constants.OperatorCapabilityProvenance) {
		matches = append(matches, provenanceOperatorStatus(op))
	}
	return matches
}

// SelectProvenanceOperatorForInference resolves the provenance Operator for a
// local inference attempt executed by inferenceSessionID: the inference
// Operator itself when it holds provenance, otherwise the single active
// dedicated provenance Operator (one without inference). No provenance
// Operator fails with constants.ErrProvenanceOperatorNotFound and more than one
// dedicated provenance Operator with constants.ErrProvenanceOperatorAmbiguous.
func SelectProvenanceOperatorForInference(operators []*operatorv1.OperatorDocument, inferenceSessionID string) (*ProvenanceOperatorStatus, error) {
	op, err := witnessForInference(operators, constants.OperatorCapabilityProvenance, inferenceSessionID,
		constants.ErrProvenanceOperatorNotFound, constants.ErrProvenanceOperatorAmbiguous)
	if err != nil {
		return nil, err
	}
	selected := provenanceOperatorStatus(op)
	return &selected, nil
}

func provenanceOperatorStatus(op *operatorv1.OperatorDocument) ProvenanceOperatorStatus {
	return ProvenanceOperatorStatus{
		OperatorID:         op.GetId(),
		OperatorSessionID:  op.GetOperatorSessionId(),
		UserID:             op.GetUserId(),
		Status:             op.GetStatus(),
		ProvenanceEnabled:  true,
		ModelStorageRoot:   op.GetRuntimeConfig().GetProvenanceOperatorModelStorageRoot(),
		ModelStorageFormat: op.GetRuntimeConfig().GetProvenanceOperatorModelStorageFormat(),
		Platform:           op.GetRuntimeConfig().GetPlatform(),
	}
}

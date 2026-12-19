// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"fmt"

	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// preflightModelProvenanceOperators resolves, for each Inference Operator
// session a run dispatches local models to, the provenance Operator the Gateway
// will route that session's attempts to: the inference Operator itself when it
// holds provenance, otherwise the single dedicated provenance Operator. A
// session with no provenance Operator, with several dedicated candidates, or
// a blank session refuses the run before any assignment executes. No session
// means no local attempt, so nothing needs attesting.
func preflightModelProvenanceOperators(operators []*operatorv1.OperatorDocument, inferenceSessionIDs []string) error {
	for _, sessionID := range inferenceSessionIDs {
		if _, err := operatorcapability.SelectProvenanceOperatorForInference(operators, sessionID); err != nil {
			return fmt.Errorf("model provenance required for inference session %q (start the inference Operator with --capabilities ...,provenance and --model-storage-root): %w", sessionID, err)
		}
	}
	return nil
}

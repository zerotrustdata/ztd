// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package operatorcapability

import (
	"testing"

	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestSelectProvenanceOperatorForInferenceProjectsSelfWitness(t *testing.T) {
	t.Parallel()

	operators := []*operatorv1.OperatorDocument{{
		Id:                "host-a",
		OperatorSessionId: "sess-a",
		UserId:            "owner-1",
		Status:            string(constants.OperatorStatusActive),
		OperatorType:      string(constants.OperatorTypeRemote),
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
			Capabilities:                         []string{string(constants.OperatorCapabilityInference), string(constants.OperatorCapabilityProvenance)},
			ProvenanceOperatorModelStorageRoot:   `D:\AI\llamacpp-models`,
			ProvenanceOperatorModelStorageFormat: "llamacpp",
			Platform:                             "windows",
		},
	}}

	selected, err := SelectProvenanceOperatorForInference(operators, "sess-a")
	require.NoError(t, err)
	assert.Equal(t, &ProvenanceOperatorStatus{
		OperatorID:         "host-a",
		OperatorSessionID:  "sess-a",
		UserID:             "owner-1",
		Status:             string(constants.OperatorStatusActive),
		ProvenanceEnabled:  true,
		ModelStorageRoot:   `D:\AI\llamacpp-models`,
		ModelStorageFormat: "llamacpp",
		Platform:           "windows",
	}, selected)
}

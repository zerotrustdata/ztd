// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// provenanceTestOperator is an active remote Operator session holding caps.
func provenanceTestOperator(id string, caps ...constants.OperatorCapability) *operatorv1.OperatorDocument {
	names := make([]string, 0, len(caps))
	for _, capability := range caps {
		names = append(names, string(capability))
	}
	return &operatorv1.OperatorDocument{
		Id:                id,
		OperatorSessionId: "sess-" + id,
		Status:            string(constants.OperatorStatusActive),
		OperatorType:      string(constants.OperatorTypeRemote),
		RuntimeConfig:     &operatorv1.OperatorRuntimeConfig{Capabilities: names},
	}
}

func TestPreflightModelProvenanceOperators_ResolvesEachInferenceSession(t *testing.T) {
	inference, provenance := constants.OperatorCapabilityInference, constants.OperatorCapabilityProvenance
	fleet := []*operatorv1.OperatorDocument{
		provenanceTestOperator("gpu-a", inference, provenance),
		provenanceTestOperator("gpu-b", inference, provenance),
		provenanceTestOperator("gpu-c", inference, provenance),
	}
	require.NoError(t, preflightModelProvenanceOperators(fleet, []string{"sess-gpu-a", "sess-gpu-c"}), "every self-attesting host passes however many share the Gateway")
	require.NoError(t, preflightModelProvenanceOperators(fleet, nil), "a hosted-only run has nothing to attest")

	withDedicated := []*operatorv1.OperatorDocument{
		provenanceTestOperator("gpu-a", inference),
		provenanceTestOperator("witness", provenance),
	}
	require.NoError(t, preflightModelProvenanceOperators(withDedicated, []string{"sess-gpu-a"}), "one dedicated provenance Operator serves an inference-only host")

	ambiguous := []*operatorv1.OperatorDocument{
		provenanceTestOperator("gpu-a", inference),
		provenanceTestOperator("witness", provenance),
		provenanceTestOperator("witness-2", provenance),
	}
	err := preflightModelProvenanceOperators(ambiguous, []string{"sess-gpu-a"})
	require.ErrorIs(t, err, constants.ErrProvenanceOperatorAmbiguous)
	assert.Contains(t, err.Error(), `"sess-gpu-a"`)

	err = preflightModelProvenanceOperators([]*operatorv1.OperatorDocument{provenanceTestOperator("gpu-a", inference), provenanceTestOperator("gpu-b", inference, provenance)}, []string{"sess-gpu-a"})
	require.ErrorIs(t, err, constants.ErrProvenanceOperatorNotFound, "a host that attests its own inference never attests another host's")

	require.ErrorIs(t, preflightModelProvenanceOperators(fleet, []string{"sess-gpu-a", ""}), constants.ErrMissingRequiredField, "an unresolved session fails closed")
}

func TestEvalGroupHasNoSessionFlags(t *testing.T) {
	group := evalCmdWithConfig(nativeEvalDeps{})
	assert.Nil(t, group.PersistentFlags().Lookup("data-session"))
	assert.Nil(t, group.PersistentFlags().Lookup("inference-session"))
}

func TestRunDispatchCommandsPinInferenceSession(t *testing.T) {
	group := evalCmdWithConfig(nativeEvalDeps{})
	for _, path := range [][]string{{"runs", "start"}, {"runs", "resume"}, {"quickstart"}} {
		cmd, _, err := group.Find(path)
		require.NoError(t, err, "%v", path)
		assert.NotNil(t, cmd.Flags().Lookup("inference-session"), "%v", path)
	}
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestValidateWitnessDispatch_WebToolsRequireOutboundWebOperator(t *testing.T) {
	t.Parallel()
	webSearchPayload, err := proto.Marshal(&operatorv1.McpCallRequested{
		ToolName:      constants.MCPToolWebSearch,
		ArgumentsJson: `{"query":"postgresql docs"}`,
		ExecutionId:   "exec-web-1",
	})
	require.NoError(t, err)

	embeddedOp := &operatorv1.OperatorDocument{
		Id:           string(constants.DocIDEmbeddedOperator),
		OperatorType: string(constants.OperatorTypeEmbedded),
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
			Capabilities: []string{string(constants.OperatorCapabilityData), string(constants.OperatorCapabilityWeb)},
		},
	}
	require.ErrorIs(t, validateWitnessDispatch(embeddedOp, string(constants.ActionTypeMcpCall), webSearchPayload), constants.ErrWebCapabilityOutboundOnly)

	remoteDataOnly := &operatorv1.OperatorDocument{
		Id:           "op-data-1",
		OperatorType: string(constants.OperatorTypeRemote),
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
			Capabilities: []string{string(constants.OperatorCapabilityData)},
		},
	}
	require.ErrorIs(t, validateWitnessDispatch(remoteDataOnly, string(constants.ActionTypeMcpCall), webSearchPayload), constants.ErrWitnessCommandNotCapable)

	remoteWeb := &operatorv1.OperatorDocument{
		Id:           "op-web-1",
		OperatorType: string(constants.OperatorTypeRemote),
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
			Capabilities: []string{string(constants.OperatorCapabilityWeb)},
		},
	}
	require.NoError(t, validateWitnessDispatch(remoteWeb, string(constants.ActionTypeMcpCall), webSearchPayload))
}

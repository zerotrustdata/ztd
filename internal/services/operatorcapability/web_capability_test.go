// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package operatorcapability

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestValidateWitnessNativeTool_WebCapabilityIsolation(t *testing.T) {
	t.Parallel()
	dataOnly := constants.OperatorCapabilities{constants.OperatorCapabilityData}
	webOnly := constants.OperatorCapabilities{constants.OperatorCapabilityWeb}
	dataAndWeb := constants.OperatorCapabilities{constants.OperatorCapabilityData, constants.OperatorCapabilityWeb}

	// Data-only Operators cannot run governed web egress tools.
	require.ErrorIs(t, ValidateWitnessNativeTool(dataOnly, constants.MCPToolWebSearch), constants.ErrWitnessCommandNotCapable)
	require.ErrorIs(t, ValidateWitnessNativeTool(dataOnly, constants.MCPToolWebFetch), constants.ErrWitnessCommandNotCapable)

	// Web-only Operators run web tools and their own ledger reads, never host/shell tools.
	require.NoError(t, ValidateWitnessNativeTool(webOnly, constants.MCPToolWebSearch))
	require.NoError(t, ValidateWitnessNativeTool(webOnly, constants.MCPToolWebFetch))
	require.NoError(t, ValidateWitnessNativeTool(webOnly, constants.MCPToolEventReceiptList))
	require.NoError(t, ValidateWitnessNativeTool(webOnly, constants.MCPToolEventReceiptGet))
	require.ErrorIs(t, ValidateWitnessNativeTool(webOnly, constants.MCPToolReadFile), constants.ErrWitnessCommandNotCapable)
	require.ErrorIs(t, ValidateWitnessNativeTool(webOnly, constants.MCPToolRunShellCommand), constants.ErrWitnessCommandNotCapable)

	// Blended data+web Operators can run both.
	require.NoError(t, ValidateWitnessNativeTool(dataAndWeb, constants.MCPToolWebSearch))
	require.NoError(t, ValidateWitnessNativeTool(dataAndWeb, constants.MCPToolWebFetch))
	require.NoError(t, ValidateWitnessNativeTool(dataAndWeb, constants.MCPToolReadFile))
}

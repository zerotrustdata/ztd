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

func TestValidateWitnessDispatch_WorkspaceOnlyProfile(t *testing.T) {
	workspaceOp := &operatorv1.OperatorDocument{
		Id:           "op-mobile-1",
		OperatorType: string(constants.OperatorTypeRemote),
		RuntimeConfig: &operatorv1.OperatorRuntimeConfig{
			Capabilities:     []string{string(constants.OperatorCapabilityData), string(constants.OperatorCapabilityInference)},
			ExecutionProfile: operatorv1.OperatorExecutionProfile_OPERATOR_EXECUTION_PROFILE_WORKSPACE_ONLY,
		},
	}

	cmdPayload, err := proto.Marshal(&operatorv1.CommandRequested{Command: "echo hi"})
	require.NoError(t, err)
	require.ErrorIs(t, validateWitnessDispatch(workspaceOp, string(constants.ActionTypeExecuteBash), cmdPayload), constants.ErrOperatorWorkspaceOnlyActionDenied)

	portPayload, err := proto.Marshal(&operatorv1.CheckPortRequested{Host: "127.0.0.1", Port: 80})
	require.NoError(t, err)
	require.ErrorIs(t, validateWitnessDispatch(workspaceOp, string(constants.ActionTypePortCheck), portPayload), constants.ErrOperatorWorkspaceOnlyActionDenied)

	shellToolPayload, err := proto.Marshal(&operatorv1.McpCallRequested{ToolName: constants.MCPToolRunShellCommand})
	require.NoError(t, err)
	require.ErrorIs(t, validateWitnessDispatch(workspaceOp, string(constants.ActionTypeMcpCall), shellToolPayload), constants.ErrOperatorWorkspaceOnlyActionDenied)

	sysToolPayload, err := proto.Marshal(&operatorv1.McpCallRequested{ToolName: constants.MCPToolSysServiceStatus})
	require.NoError(t, err)
	require.ErrorIs(t, validateWitnessDispatch(workspaceOp, string(constants.ActionTypeMcpCall), sysToolPayload), constants.ErrOperatorWorkspaceOnlyActionDenied)

	readFilePayload, err := proto.Marshal(&operatorv1.McpCallRequested{ToolName: constants.MCPToolReadFile})
	require.NoError(t, err)
	require.NoError(t, validateWitnessDispatch(workspaceOp, string(constants.ActionTypeMcpCall), readFilePayload))

	editPayload, err := proto.Marshal(&operatorv1.FileEditRequested{FilePath: "notes.txt", Operation: string(constants.FileOperationWrite)})
	require.NoError(t, err)
	require.NoError(t, validateWitnessDispatch(workspaceOp, string(constants.ActionTypeFileEdit), editPayload))
}

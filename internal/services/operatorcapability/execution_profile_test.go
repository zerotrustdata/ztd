// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package operatorcapability

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestResolveExecutionProfile(t *testing.T) {
	assert.Equal(t, constants.OperatorExecutionProfileHost, ResolveExecutionProfile(nil))
	assert.Equal(t, constants.OperatorExecutionProfileHost, ResolveExecutionProfile(&operatorv1.OperatorRuntimeConfig{}))
	assert.Equal(t, constants.OperatorExecutionProfileHost, ResolveExecutionProfile(&operatorv1.OperatorRuntimeConfig{
		ExecutionProfile: operatorv1.OperatorExecutionProfile_OPERATOR_EXECUTION_PROFILE_HOST,
	}))
	assert.Equal(t, constants.OperatorExecutionProfileWorkspaceOnly, ResolveExecutionProfile(&operatorv1.OperatorRuntimeConfig{
		ExecutionProfile: operatorv1.OperatorExecutionProfile_OPERATOR_EXECUTION_PROFILE_WORKSPACE_ONLY,
	}))
	// Unknown proto enum values must NOT fail open to HOST.
	unknown := ResolveExecutionProfile(&operatorv1.OperatorRuntimeConfig{
		ExecutionProfile: operatorv1.OperatorExecutionProfile(99),
	})
	assert.Empty(t, unknown)
	require.ErrorIs(t, ValidateExecutionProfileAction(unknown, constants.ActionTypeFsRead), constants.ErrOperatorExecutionProfileInvalid)
	require.ErrorIs(t, ValidateExecutionProfileNativeTool(unknown, constants.MCPToolReadFile), constants.ErrOperatorExecutionProfileInvalid)
	require.ErrorIs(t, ValidateExecutionProfileAction(constants.OperatorExecutionProfile("future_profile"), constants.ActionTypeFsRead), constants.ErrOperatorExecutionProfileInvalid)
	require.ErrorIs(t, ValidateExecutionProfileNativeTool(constants.OperatorExecutionProfile("future_profile"), constants.MCPToolReadFile), constants.ErrOperatorExecutionProfileInvalid)
}

func TestValidateExecutionProfile(t *testing.T) {
	require.NoError(t, ValidateExecutionProfile(operatorv1.OperatorExecutionProfile_OPERATOR_EXECUTION_PROFILE_UNSPECIFIED))
	require.NoError(t, ValidateExecutionProfile(operatorv1.OperatorExecutionProfile_OPERATOR_EXECUTION_PROFILE_HOST))
	require.NoError(t, ValidateExecutionProfile(operatorv1.OperatorExecutionProfile_OPERATOR_EXECUTION_PROFILE_WORKSPACE_ONLY))
	require.ErrorIs(t, ValidateExecutionProfile(operatorv1.OperatorExecutionProfile(99)), constants.ErrOperatorExecutionProfileInvalid)
}

func TestValidateExecutionProfileAction(t *testing.T) {
	allowedWorkspaceActions := []constants.ActionType{
		constants.ActionTypeHeartbeat,
		constants.ActionTypeShutdown,
		constants.ActionTypeFileEdit,
		constants.ActionTypeFsList,
		constants.ActionTypeFsRead,
		constants.ActionTypeFsGrep,
		constants.ActionTypeFetchFileHistory,
		constants.ActionTypeFetchFileDiff,
		constants.ActionTypeRestoreFile,
		constants.ActionTypeInference,
		constants.ActionTypeLlamaCppModelStage,
		constants.ActionTypeMcpCall,
	}
	for _, action := range allowedWorkspaceActions {
		require.NoError(t, ValidateExecutionProfileAction(constants.OperatorExecutionProfileWorkspaceOnly, action), "action=%s", action)
		require.NoError(t, ValidateExecutionProfileAction(constants.OperatorExecutionProfileHost, action), "action=%s", action)
	}

	deniedWorkspaceActions := []constants.ActionType{
		constants.ActionTypeExecuteBash,
		constants.ActionTypeOperatorDeploy,
		constants.ActionTypePortCheck,
	}
	for _, action := range deniedWorkspaceActions {
		require.ErrorIs(t, ValidateExecutionProfileAction(constants.OperatorExecutionProfileWorkspaceOnly, action), constants.ErrOperatorWorkspaceOnlyActionDenied, "action=%s", action)
		require.NoError(t, ValidateExecutionProfileAction(constants.OperatorExecutionProfileHost, action), "action=%s", action)
	}
}

func TestValidateExecutionProfileNativeTool(t *testing.T) {
	allowedTools := []string{
		constants.MCPToolReadFile,
		constants.MCPToolListDirectory,
		constants.MCPToolSearchFile,
		constants.MCPToolSearchDirectory,
		constants.MCPToolFileEdit,
		constants.MCPToolFileHistory,
		constants.MCPToolFileDiff,
		constants.MCPToolRestoreFile,
		constants.MCPToolFsFileChecksum,
		constants.MCPToolFsFileMatch,
		constants.MCPToolFsDiskUsage,
		constants.MCPToolEventReceiptList,
		constants.MCPToolEventReceiptGet,
	}
	for _, tool := range allowedTools {
		require.NoError(t, ValidateExecutionProfileNativeTool(constants.OperatorExecutionProfileWorkspaceOnly, tool), "tool=%s", tool)
	}

	deniedTools := []string{
		constants.MCPToolRunShellCommand,
		constants.MCPToolOperatorDeploy,
		constants.MCPToolSysServiceStatus,
		constants.MCPToolProcSignalSafe,
		constants.MCPToolNetHTTPProbe,
		constants.MCPToolWebSearch,
		constants.MCPToolWebFetch,
	}
	for _, tool := range deniedTools {
		require.ErrorIs(t, ValidateExecutionProfileNativeTool(constants.OperatorExecutionProfileWorkspaceOnly, tool), constants.ErrOperatorWorkspaceOnlyActionDenied, "tool=%s", tool)
		require.NoError(t, ValidateExecutionProfileNativeTool(constants.OperatorExecutionProfileHost, tool), "tool=%s", tool)
	}
}

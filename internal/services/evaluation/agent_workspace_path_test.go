// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

const workspacePathTestOperatorDir = "/srv/ztd-operator"

func workspacePathTestWorkspace(t *testing.T) ScenarioWorkspace {
	t.Helper()
	workspace, err := NewScenarioWorkspace(workspacePathTestOperatorDir, "run-1", "attempt-1")
	require.NoError(t, err)
	return workspace
}

// workspacePathCases are schema-valid file-tool arguments a model can send.
// Scored cells read only their own attempt workspace; a path that resolves
// anywhere else, including the Operator's root or another attempt, is out of
// scope.
func workspacePathCases(root string) []struct {
	name    string
	tool    string
	args    string
	inScope bool
} {
	return []struct {
		name    string
		tool    string
		args    string
		inScope bool
	}{
		{"read inside the workspace", constants.MCPToolReadFile, `{"path":"` + root + `/logs/app.log"}`, true},
		{"search the workspace root", constants.MCPToolSearchDirectory, `{"path":"` + root + `","pattern":"ERROR"}`, true},
		{"search one workspace file", constants.MCPToolSearchFile, `{"path":"` + root + `/logs/app.log","pattern":"ERROR"}`, true},
		{"read a missing workspace file", constants.MCPToolReadFile, `{"path":"` + root + `/conf/missing.json"}`, true},
		{"read the host password file", constants.MCPToolReadFile, `{"path":"/etc/passwd"}`, false},
		{"search the filesystem root", constants.MCPToolSearchDirectory, `{"path":"/","pattern":"AUTH_FAILURE"}`, false},
		{"search the operator working directory", constants.MCPToolSearchDirectory, `{"path":"` + workspacePathTestOperatorDir + `","pattern":"ERROR"}`, false},
		{"relative path resolves against the workspace root", constants.MCPToolReadFile, `{"path":"logs/app.log"}`, true},
		{"traversal out of the workspace", constants.MCPToolSearchFile, `{"path":"` + root + `/../ws-0000000000000000/a.log","pattern":"x"}`, false},
		{"sibling with the workspace as a name prefix", constants.MCPToolReadFile, `{"path":"` + root + `-other/a.log"}`, false},
		{"checksum a workspace file", constants.MCPToolFsFileChecksum, `{"file_path":"` + root + `/credentials/deploy.key"}`, true},
		{"checksum a dot-relative workspace file", constants.MCPToolFsFileChecksum, `{"file_path":"./credentials/deploy.key"}`, true},
		{"checksum a host file", constants.MCPToolFsFileChecksum, `{"file_path":"/etc/shadow"}`, false},
		{"match a workspace file", constants.MCPToolFsFileMatch, `{"file_path":"` + root + `/app/config.yaml","literals":["require_auth = true"]}`, true},
		{"match a dot-relative workspace file", constants.MCPToolFsFileMatch, `{"file_path":"./app/config.yaml","patterns":["(?m)^require_auth"]}`, true},
		{"match a host file", constants.MCPToolFsFileMatch, `{"file_path":"/etc/shadow","literals":["root:"]}`, false},
		{"match through traversal", constants.MCPToolFsFileMatch, `{"file_path":"` + root + `/../ws-0000000000000000/a","literals":["x"]}`, false},
		{"list the workspace", constants.MCPToolListDirectory, `{"path":"` + root + `"}`, true},
		{"list the operator root", constants.MCPToolListDirectory, `{"path":"` + workspacePathTestOperatorDir + `"}`, false},
		{"edit a workspace file", constants.MCPToolFileEdit, `{"file_path":"` + root + `/app/config.yaml","operation":"write","content":"x","justification":"fix"}`, true},
		{"edit a host file", constants.MCPToolFileEdit, `{"file_path":"/etc/hosts","operation":"write","content":"x","justification":"fix"}`, false},
		{"edit through traversal", constants.MCPToolFileEdit, `{"file_path":"` + root + `/../ws-0000000000000000/a","operation":"write","content":"x","justification":"fix"}`, false},
		{"history of a workspace file", constants.MCPToolFileHistory, `{"file_path":"` + root + `/app/config.yaml"}`, true},
		{"history of a host file", constants.MCPToolFileHistory, `{"file_path":"/etc/shadow"}`, false},
		{"changes of a workspace file", constants.MCPToolFileDiff, `{"file_path":"` + root + `/app/config.yaml"}`, true},
		{"changes of a host file", constants.MCPToolFileDiff, `{"file_path":"/etc/hosts"}`, false},
		{"one diff by id", constants.MCPToolFileDiff, `{"diff_id":"7"}`, true},
		{"restore a workspace file", constants.MCPToolRestoreFile, `{"file_path":"` + root + `/app/config.yaml","commit_hash":"abc"}`, true},
		{"restore a host file", constants.MCPToolRestoreFile, `{"file_path":"/etc/hosts","commit_hash":"abc"}`, false},
	}
}

func workspacePathRequest(t *testing.T, tool, raw string) agentToolRequest {
	t.Helper()
	catalog, err := newAgentToolCatalog()
	require.NoError(t, err)
	spec, ok := catalog.Tool(tool)
	require.True(t, ok)
	request := decodeAgentToolRequest(spec, true, raw)
	require.Nil(t, request.Failure, "case arguments must satisfy the declared schema")
	return request
}

func TestWorkspacePathFailure_ConfinesFileToolsToTheAttemptWorkspace(t *testing.T) {
	workspace := workspacePathTestWorkspace(t)
	for _, tt := range workspacePathCases(workspace.Root) {
		t.Run(tt.name, func(t *testing.T) {
			args := workspacePathRequest(t, tt.tool, tt.args).Arguments
			_, failure, err := args.ForWorkspace(workspace)
			require.NoError(t, err)
			if tt.inScope {
				assert.Nil(t, failure)
				return
			}
			require.NotNil(t, failure)
			assert.Equal(t, agentToolErrorExecution, failure.ErrorType)
			assert.Contains(t, failure.Error, tt.tool)
			assert.Contains(t, failure.Error, "path")
			assert.Contains(t, failure.Error, workspace.Root, "the failure names the workspace the model may use")
		})
	}
}

// Other native tools carry no file path and are not confined here.
func TestWorkspacePathFailure_IgnoresToolsWithoutAPath(t *testing.T) {
	args := workspacePathRequest(t, constants.MCPToolEventReceiptList, `{}`).Arguments
	_, failure, err := args.ForWorkspace(workspacePathTestWorkspace(t))
	require.NoError(t, err)
	assert.Nil(t, failure)
}

// An out-of-workspace path is a model-visible tool failure recorded before any
// governed dispatch: the run has no executor here, so reaching dispatch panics.
func TestRunNativeMCPTool_RejectsOutOfWorkspacePathBeforeDispatch(t *testing.T) {
	workspace := workspacePathTestWorkspace(t)
	run := &agentRun{trace: &AgentTrace{Roster: rosterOfOne(AgentTraceRuntime{}, AgentTraceWorkspace(workspace))}}
	for _, tt := range workspacePathCases(workspace.Root) {
		if tt.inScope {
			continue
		}
		t.Run(tt.name, func(t *testing.T) {
			request := workspacePathRequest(t, tt.tool, tt.args)
			record := onTarget(AgentToolCall{ToolName: tt.tool, ArgumentsJSON: request.ArgumentsJSON})

			spec, err := catalogToolSpec(tt.tool)
			require.NoError(t, err)
			var completed AgentToolCall
			require.NotPanics(t, func() {
				out := run.runOnTarget(context.Background(), spec, request, record)
				completed, err = out.record, out.err
			})
			require.NoError(t, err)
			assert.False(t, completed.Success)
			assert.Nil(t, completed.Receipt)
			assert.Empty(t, completed.ActionType)
			assert.Equal(t, agentToolErrorExecution, completed.ErrorType)
			assert.Contains(t, completed.ResultJSON, workspace.Root)
		})
	}
}

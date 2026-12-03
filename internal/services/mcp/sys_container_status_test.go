// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

type mockCommandExecutor struct {
	output []byte
	err    error
}

func (m *mockCommandExecutor) CombinedOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	return m.output, m.err
}

func TestSysContainerStatusTool_Name(t *testing.T) {
	tool := &SysContainerStatusTool{}
	require.Equal(t, "sys_container_status", tool.Name())
}

func TestSysContainerStatusTool_Description(t *testing.T) {
	tool := &SysContainerStatusTool{}
	require.NotEmpty(t, tool.Description())
	require.Contains(t, tool.Description(), "container")
	require.Contains(t, tool.Description(), "podman")
}

func TestSysContainerStatusTool_InputSchema(t *testing.T) {
	tool := &SysContainerStatusTool{}
	schema := tool.InputSchema()

	require.Equal(t, "object", schema.Type)
	require.Contains(t, schema.Required, "container_name")

	properties := schema.Properties
	require.Contains(t, properties, "container_name")
	require.Equal(t, "string", properties["container_name"].Type)
	require.Equal(t, "Name or ID of the container to check", properties["container_name"].Description)
}

func TestSysContainerStatusTool_Execute_InvalidJSON(t *testing.T) {
	tool := &SysContainerStatusTool{}
	ctx := context.Background()

	_, err := tool.Execute(ctx, json.RawMessage(`{invalid json}`))
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrMCPUnmarshalArguments)
}

func TestSysContainerStatusTool_Execute_EmptyContainerName(t *testing.T) {
	tool := &SysContainerStatusTool{}
	ctx := context.Background()

	args := json.RawMessage(`{"container_name": ""}`)
	_, err := tool.Execute(ctx, args)
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrMCPContainerNameRequired)
}

func TestSysContainerStatusTool_Execute_MissingContainerName(t *testing.T) {
	tool := &SysContainerStatusTool{}
	ctx := context.Background()

	args := json.RawMessage(`{}`)
	_, err := tool.Execute(ctx, args)
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrMCPContainerNameRequired)
}

func TestSysContainerStatusTool_Execute_PodmanCommandFailure(t *testing.T) {
	mock := &mockCommandExecutor{
		output: []byte("podman not found"),
		err:    errors.New("podman not found"),
	}
	tool := &SysContainerStatusTool{executor: mock}
	ctx := context.Background()

	args := json.RawMessage(`{"container_name": "test-container"}`)
	result, err := tool.Execute(ctx, args)
	require.NoError(t, err)
	require.Len(t, result.Content, 1)

	var res map[string]interface{}
	err = json.Unmarshal([]byte(result.Content[0].Text), &res)
	require.NoError(t, err)

	require.Equal(t, "test-container", res["container_name"])
	require.Contains(t, res["error"], "podman not found")
}

func TestSysContainerStatusTool_Execute_PodmanMissingIsUnsupportedPlatform(t *testing.T) {
	tool := &SysContainerStatusTool{executor: &mockCommandExecutor{err: fmt.Errorf("exec: %w", exec.ErrNotFound)}}

	_, err := tool.Execute(context.Background(), json.RawMessage(`{"container_name": "test-container"}`))
	require.ErrorIs(t, err, constants.ErrMCPToolUnsupportedPlatform)
}

func TestSysContainerStatusTool_Execute_InvalidInspectOutput(t *testing.T) {
	mock := &mockCommandExecutor{
		output: []byte("command failed"),
		err:    errors.New("command failed"),
	}
	tool := &SysContainerStatusTool{executor: mock}
	ctx := context.Background()

	args := json.RawMessage(`{"container_name": "test-container"}`)
	result, err := tool.Execute(ctx, args)
	require.NoError(t, err)
	require.Len(t, result.Content, 1)

	var res map[string]interface{}
	err = json.Unmarshal([]byte(result.Content[0].Text), &res)
	require.NoError(t, err)

	require.Equal(t, "test-container", res["container_name"])
	require.Contains(t, res["error"], "command failed")
}

func TestSysContainerStatusTool_Execute_InvalidJSONInInspectOutput(t *testing.T) {
	mock := &mockCommandExecutor{
		output: []byte("not valid json"),
	}
	tool := &SysContainerStatusTool{executor: mock}
	ctx := context.Background()

	args := json.RawMessage(`{"container_name": "test-container"}`)
	result, err := tool.Execute(ctx, args)
	require.NoError(t, err)
	require.Len(t, result.Content, 1)

	var res map[string]interface{}
	err = json.Unmarshal([]byte(result.Content[0].Text), &res)
	require.NoError(t, err)

	require.Equal(t, "test-container", res["container_name"])
	require.Contains(t, res["error"], "failed to parse inspect output")
}

func TestSysContainerStatusTool_Execute_EmptyInspectData(t *testing.T) {
	mock := &mockCommandExecutor{
		output: []byte("[]"),
	}
	tool := &SysContainerStatusTool{executor: mock}
	ctx := context.Background()

	args := json.RawMessage(`{"container_name": "test-container"}`)
	result, err := tool.Execute(ctx, args)
	require.NoError(t, err)
	require.Len(t, result.Content, 1)

	var res map[string]interface{}
	err = json.Unmarshal([]byte(result.Content[0].Text), &res)
	require.NoError(t, err)

	require.Equal(t, "test-container", res["container_name"])
	require.Contains(t, res["error"], "container not found")
}

func TestSysContainerStatusTool_Execute_Success(t *testing.T) {
	inspectOutput := `[{
		"State": {
			"Status": "running",
			"Running": true,
			"Paused": false,
			"Restarting": false,
			"Pid": 12345,
			"StartedAt": "2024-01-01T00:00:00Z",
			"FinishedAt": "0001-01-01T00:00:00Z",
			"ExitCode": 0
		},
		"Image": "docker.io/library/nginx:latest",
		"Created": "2024-01-01T00:00:00Z"
	}]`

	mock := &mockCommandExecutor{
		output: []byte(inspectOutput),
	}
	tool := &SysContainerStatusTool{executor: mock}
	ctx := context.Background()

	args := json.RawMessage(`{"container_name": "nginx"}`)
	result, err := tool.Execute(ctx, args)
	require.NoError(t, err)
	require.Len(t, result.Content, 1)

	var res map[string]interface{}
	err = json.Unmarshal([]byte(result.Content[0].Text), &res)
	require.NoError(t, err)

	require.Equal(t, "nginx", res["container_name"])
	require.Equal(t, "running", res["status"])
	require.Equal(t, true, res["running"])
	require.Equal(t, false, res["paused"])
	require.Equal(t, false, res["restarting"])
	require.InDelta(t, float64(12345), res["pid"], 0)
	require.Equal(t, "2024-01-01T00:00:00Z", res["started_at"])
	require.Equal(t, "0001-01-01T00:00:00Z", res["finished_at"])
	require.InDelta(t, float64(0), res["exit_code"], 0)
	require.Equal(t, "docker.io/library/nginx:latest", res["image"])
	require.Equal(t, "2024-01-01T00:00:00Z", res["created"])
}

func TestSysContainerStatusTool_Execute_StoppedContainer(t *testing.T) {
	inspectOutput := `[{
		"State": {
			"Status": "exited",
			"Running": false,
			"Paused": false,
			"Restarting": false,
			"Pid": 0,
			"StartedAt": "2024-01-01T00:00:00Z",
			"FinishedAt": "2024-01-01T01:00:00Z",
			"ExitCode": 1
		},
		"Image": "docker.io/library/alpine:latest",
		"Created": "2024-01-01T00:00:00Z"
	}]`

	mock := &mockCommandExecutor{
		output: []byte(inspectOutput),
	}
	tool := &SysContainerStatusTool{executor: mock}
	ctx := context.Background()

	args := json.RawMessage(`{"container_name": "alpine"}`)
	result, err := tool.Execute(ctx, args)
	require.NoError(t, err)

	var res map[string]interface{}
	err = json.Unmarshal([]byte(result.Content[0].Text), &res)
	require.NoError(t, err)

	require.Equal(t, "exited", res["status"])
	require.Equal(t, false, res["running"])
	require.InDelta(t, float64(1), res["exit_code"], 0)
}

func TestSysContainerStatusTool_Execute_PausedContainer(t *testing.T) {
	inspectOutput := `[{
		"State": {
			"Status": "paused",
			"Running": true,
			"Paused": true,
			"Restarting": false,
			"Pid": 12345,
			"StartedAt": "2024-01-01T00:00:00Z",
			"FinishedAt": "0001-01-01T00:00:00Z",
			"ExitCode": 0
		},
		"Image": "docker.io/library/ubuntu:latest",
		"Created": "2024-01-01T00:00:00Z"
	}]`

	mock := &mockCommandExecutor{
		output: []byte(inspectOutput),
	}
	tool := &SysContainerStatusTool{executor: mock}
	ctx := context.Background()

	args := json.RawMessage(`{"container_name": "ubuntu"}`)
	result, err := tool.Execute(ctx, args)
	require.NoError(t, err)

	var res map[string]interface{}
	err = json.Unmarshal([]byte(result.Content[0].Text), &res)
	require.NoError(t, err)

	require.Equal(t, "paused", res["status"])
	require.Equal(t, true, res["running"])
	require.Equal(t, true, res["paused"])
}

func TestSysContainerStatusTool_Execute_RestartingContainer(t *testing.T) {
	inspectOutput := `[{
		"State": {
			"Status": "restarting",
			"Running": false,
			"Paused": false,
			"Restarting": true,
			"Pid": 0,
			"StartedAt": "2024-01-01T00:00:00Z",
			"FinishedAt": "2024-01-01T00:05:00Z",
			"ExitCode": 137
		},
		"Image": "docker.io/library/redis:latest",
		"Created": "2024-01-01T00:00:00Z"
	}]`

	mock := &mockCommandExecutor{
		output: []byte(inspectOutput),
	}
	tool := &SysContainerStatusTool{executor: mock}
	ctx := context.Background()

	args := json.RawMessage(`{"container_name": "redis"}`)
	result, err := tool.Execute(ctx, args)
	require.NoError(t, err)

	var res map[string]interface{}
	err = json.Unmarshal([]byte(result.Content[0].Text), &res)
	require.NoError(t, err)

	require.Equal(t, "restarting", res["status"])
	require.Equal(t, true, res["restarting"])
	require.InDelta(t, float64(137), res["exit_code"], 0)
}

func TestSysContainerStatusTool_Execute_MissingStateFields(t *testing.T) {
	inspectOutput := `[{
		"State": {},
		"Image": "docker.io/library/busybox:latest",
		"Created": "2024-01-01T00:00:00Z"
	}]`

	mock := &mockCommandExecutor{
		output: []byte(inspectOutput),
	}
	tool := &SysContainerStatusTool{executor: mock}
	ctx := context.Background()

	args := json.RawMessage(`{"container_name": "busybox"}`)
	result, err := tool.Execute(ctx, args)
	require.NoError(t, err)

	var res map[string]interface{}
	err = json.Unmarshal([]byte(result.Content[0].Text), &res)
	require.NoError(t, err)

	require.Equal(t, "unknown", res["status"])
	require.Equal(t, false, res["running"])
	require.Equal(t, false, res["paused"])
	require.Equal(t, false, res["restarting"])
	require.InDelta(t, float64(0), res["pid"], 0)
	require.Equal(t, "unknown", res["started_at"])
	require.Equal(t, "unknown", res["finished_at"])
	require.InDelta(t, float64(0), res["exit_code"], 0)
}

func TestSysContainerStatusTool_Execute_MissingImageAndCreated(t *testing.T) {
	inspectOutput := `[{
		"State": {
			"Status": "running",
			"Running": true,
			"Paused": false,
			"Restarting": false,
			"Pid": 12345,
			"StartedAt": "2024-01-01T00:00:00Z",
			"FinishedAt": "0001-01-01T00:00:00Z",
			"ExitCode": 0
		}
	}]`

	mock := &mockCommandExecutor{
		output: []byte(inspectOutput),
	}
	tool := &SysContainerStatusTool{executor: mock}
	ctx := context.Background()

	args := json.RawMessage(`{"container_name": "minimal"}`)
	result, err := tool.Execute(ctx, args)
	require.NoError(t, err)

	var res map[string]interface{}
	err = json.Unmarshal([]byte(result.Content[0].Text), &res)
	require.NoError(t, err)

	require.Equal(t, "unknown", res["image"])
	require.Equal(t, "unknown", res["created"])
}

// The nil executor falls back to the host's podman, so the expected outcome
// follows whether podman is installed: absent, the tool is unsupported;
// present, inspecting a missing container is a recorded inspect failure.
func TestSysContainerStatusTool_Execute_NilExecutorUsesHostPodman(t *testing.T) {
	tool := &SysContainerStatusTool{}
	result, err := tool.Execute(testutil.Context(t), json.RawMessage(`{"container_name":"ztd-test-missing-container"}`))
	if _, lookErr := exec.LookPath("podman"); lookErr != nil {
		require.ErrorIs(t, err, constants.ErrMCPToolUnsupportedPlatform)
		return
	}
	require.NoError(t, err)
	require.NotEmpty(t, result.Content)

	var res containerStatusResult
	require.NoError(t, json.Unmarshal([]byte(result.Content[0].Text), &res))
	assert.Equal(t, "ztd-test-missing-container", res.ContainerName)
	assert.False(t, res.Running)
	assert.Empty(t, res.Image)
}

func TestOrUnknown_EmptyString(t *testing.T) {
	require.Equal(t, "unknown", orUnknown(""))
}

func TestOrUnknown_NonEmptyString(t *testing.T) {
	require.Equal(t, "running", orUnknown("running"))
}

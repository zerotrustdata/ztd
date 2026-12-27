// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package models

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zerotrustdata/ztd/internal/constants"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestPayloadFromDomainResult_NilReturnsNil(t *testing.T) {
	t.Parallel()

	assert.Nil(t, PayloadFromDomainResult(nil))
}

func TestValidExecutableName(t *testing.T) {
	t.Parallel()

	assert.True(t, ValidExecutableName("echo"))
	assert.True(t, ValidExecutableName("./check.sh"))
	for _, command := range []string{"", " echo", "echo ", "sh ./check.sh", "echo\tok", "echo ok"} {
		assert.False(t, ValidExecutableName(command), "%q", command)
	}
}

func TestRunShellCommandRequestCanonicalJSONAndProto(t *testing.T) {
	t.Parallel()

	request := RunShellCommandRequest{
		Command: "printf", Args: []string{"%s", "hello"}, Timeout: 12,
		WorkingDir: "/tmp/work", Hostnames: []string{"operator-a"},
	}
	assert.Equal(t, `{"args":["%s","hello"],"command":"printf","hostnames":["operator-a"],"timeout":12,"working_dir":"/tmp/work"}`, request.CanonicalJSON()) //nolint:testifylint // exact bytes, not JSON equivalence

	proto := request.Proto()
	assert.Equal(t, "printf", proto.Command)
	assert.Equal(t, []string{"%s", "hello"}, proto.Args)
	assert.Equal(t, int32(12), proto.Timeout)
	assert.Equal(t, "/tmp/work", proto.WorkingDir)
	fromProto := RunShellCommandRequestFromProto(proto)
	assert.Equal(t, "printf", fromProto.Command)
	assert.Equal(t, []string{"%s", "hello"}, fromProto.Args)
	assert.Equal(t, 12, fromProto.Timeout)
	assert.Equal(t, "/tmp/work", fromProto.WorkingDir)
	assert.Empty(t, fromProto.Hostnames)
}

func TestRunShellCommandRequestDoctrineCheckPayloadCarriesCanonicalArguments(t *testing.T) {
	t.Parallel()

	request := RunShellCommandRequest{Command: "printf", Args: []string{"%s", "hello"}}
	payload := request.DoctrineCheckPayload()
	assert.Equal(t, constants.MCPToolRunShellCommand, payload.GetToolName())
	assert.Equal(t, request.CanonicalJSON(), payload.GetArgumentsJson())
	assert.Empty(t, payload.GetExecutionId())
}

func TestRunShellCommandRequestFromProtoNil(t *testing.T) {
	t.Parallel()
	assert.Equal(t, RunShellCommandRequest{}, RunShellCommandRequestFromProto(nil))
}

func TestRunShellCommandRequestExecutionDeadline(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		req  RunShellCommandRequest
		want time.Duration
	}{
		{
			name: "zero timeout uses DefaultShellCommandTimeout for one host",
			req:  RunShellCommandRequest{Command: "pwd"},
			want: time.Duration(constants.DefaultShellCommandTimeout) * time.Second,
		},
		{
			name: "negative timeout uses DefaultShellCommandTimeout for one host",
			req:  RunShellCommandRequest{Command: "pwd", Timeout: -5},
			want: time.Duration(constants.DefaultShellCommandTimeout) * time.Second,
		},
		{
			name: "explicit timeout applies for single host",
			req:  RunShellCommandRequest{Command: "du", Timeout: 120},
			want: 120 * time.Second,
		},
		{
			name: "multiple hosts scale sequentially",
			req:  RunShellCommandRequest{Command: "du", Timeout: 120, Hostnames: []string{"host-a", "host-b", "host-c"}},
			want: 360 * time.Second,
		},
		{
			name: "timeout above MaxShellCommandTimeout is clamped",
			req:  RunShellCommandRequest{Command: "sleep", Timeout: constants.MaxShellCommandTimeout + 999},
			want: time.Duration(constants.MaxShellCommandTimeout) * time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.req.ExecutionDeadline())
		})
	}
}

func TestPayloadFromDomainResult_PopulatesRequiredFields(t *testing.T) {
	t.Parallel()

	r := &ExecutionResult{
		ExecutionID:       "exec-1",
		CaseID:            "case-1",
		InvestigationID:   "inv-1",
		Command:           "ls",
		Args:              []string{"-la"},
		Status:            operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
		DurationSeconds:   1.5,
		OperatorID:        "op-1",
		OperatorSessionID: "sess-1",
		Stdout:            "output",
		Stderr:            "error",
		StdoutSize:        6,
		StderrSize:        5,
		StdoutHash:        "abc123",
		StderrHash:        "def456",
		StoredLocally:     true,
	}

	p := PayloadFromDomainResult(r)
	require.NotNil(t, p)

	assert.Equal(t, "execution_result", p.PayloadType)
	assert.Equal(t, r.ExecutionID, p.ExecutionID)
	assert.Equal(t, r.CaseID, p.CaseID)
	assert.Equal(t, r.InvestigationID, p.InvestigationID)
	assert.Equal(t, r.Command, p.Command)
	assert.Equal(t, r.Args, p.Args)
	assert.Equal(t, r.Status, p.Status)
	assert.InDelta(t, r.DurationSeconds, p.DurationSeconds, 0)
	assert.Equal(t, r.OperatorID, p.OperatorID)
	assert.Equal(t, r.OperatorSessionID, p.OperatorSessionID)
	assert.Equal(t, r.Stdout, p.Stdout)
	assert.Equal(t, r.Stderr, p.Stderr)
	assert.Equal(t, r.StdoutSize, p.StdoutSize)
	assert.Equal(t, r.StderrSize, p.StderrSize)
	assert.Equal(t, r.StdoutHash, p.StdoutHash)
	assert.Equal(t, r.StderrHash, p.StderrHash)
	assert.Equal(t, r.StoredLocally, p.StoredLocally)
}

func TestPayloadFromDomainResult_OptionalFieldsOmittedWhenZero(t *testing.T) {
	t.Parallel()

	r := &ExecutionResult{
		ExecutionID: "exec-2",
	}

	p := PayloadFromDomainResult(r)
	require.NotNil(t, p)

	assert.Nil(t, p.TaskID)
	assert.Nil(t, p.ReturnCode)
	assert.Nil(t, p.ErrorMessage)
	assert.Nil(t, p.ErrorType)
	assert.Nil(t, p.StartTime)
	assert.Nil(t, p.EndTime)
}

func TestPayloadFromDomainResult_OptionalFieldsPopulatedWhenNonZero(t *testing.T) {
	t.Parallel()

	taskID := "task-1"
	retCode := 42
	errMsg := "command failed"
	errType := "timeout"
	startTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	endTime := time.Date(2026, 1, 1, 12, 0, 5, 0, time.UTC)

	r := &ExecutionResult{
		ExecutionID:  "exec-3",
		TaskID:       taskID,
		ReturnCode:   retCode,
		ErrorMessage: errMsg,
		ErrorType:    errType,
		StartTime:    startTime,
		EndTime:      endTime,
	}

	p := PayloadFromDomainResult(r)
	require.NotNil(t, p)

	require.NotNil(t, p.TaskID)
	assert.Equal(t, taskID, *p.TaskID)

	require.NotNil(t, p.ReturnCode)
	assert.Equal(t, retCode, *p.ReturnCode)

	require.NotNil(t, p.ErrorMessage)
	assert.Equal(t, errMsg, *p.ErrorMessage)

	require.NotNil(t, p.ErrorType)
	assert.Equal(t, errType, *p.ErrorType)

	require.NotNil(t, p.StartTime)
	assert.Equal(t, startTime, *p.StartTime)

	require.NotNil(t, p.EndTime)
	assert.Equal(t, endTime, *p.EndTime)
}

func TestPayloadFromDomainResult_ReturnCodeZeroIsOmitted(t *testing.T) {
	t.Parallel()

	r := &ExecutionResult{
		ExecutionID: "exec-4",
		ReturnCode:  0,
	}

	p := PayloadFromDomainResult(r)
	require.NotNil(t, p)
	assert.Nil(t, p.ReturnCode)
}

func TestPayloadFromDomainResult_PreservesTerminalOutputAndSystemInfo(t *testing.T) {
	t.Parallel()

	termOut := &TerminalOutput{
		Command:        "ls -la",
		CombinedOutput: "total 0",
	}
	sysInfo := &ExecutionSystemInfo{
		Hostname: "test-host",
	}
	envInfo := &ExecutionEnvironmentInfo{
		ComponentName: "ztdo",
	}

	r := &ExecutionResult{
		ExecutionID:     "exec-5",
		TerminalOutput:  termOut,
		SystemInfo:      sysInfo,
		EnvironmentInfo: envInfo,
	}

	p := PayloadFromDomainResult(r)
	require.NotNil(t, p)

	require.NotNil(t, p.TerminalOutput)
	assert.Equal(t, "ls -la", p.TerminalOutput.Command)

	require.NotNil(t, p.SystemInfo)
	assert.Equal(t, "test-host", p.SystemInfo.Hostname)

	require.NotNil(t, p.EnvironmentInfo)
	assert.Equal(t, constants.ComponentName("ztdo"), p.EnvironmentInfo.ComponentName)
}

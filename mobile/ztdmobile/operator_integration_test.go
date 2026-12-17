// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package ztdmobile

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/gateway"
	inferdispatch "github.com/zerotrustdata/ztd/internal/services/inference/dispatch"
	"github.com/zerotrustdata/ztd/internal/services/inference/inferencetest"
	"github.com/zerotrustdata/ztd/internal/testutil"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
	"github.com/zerotrustdata/ztd/test/fixtures"
)

type recordingMobileListener struct {
	mu       sync.Mutex
	states   []string
	activeCh chan struct{}
	once     sync.Once
}

func newRecordingMobileListener() *recordingMobileListener {
	return &recordingMobileListener{activeCh: make(chan struct{})}
}

func (l *recordingMobileListener) OnStateChange(state, _, _, _ string) {
	l.mu.Lock()
	l.states = append(l.states, state)
	l.mu.Unlock()
	if state == "active" {
		l.once.Do(func() { close(l.activeCh) })
	}
}

func (l *recordingMobileListener) OnLog(_, _, _ string) {}

// TestMobileOperator_EndToEndWorkspaceDataAndLlamaCppInference exercises the
// real Gateway fixture, Device Link Key bootstrap enrollment, owner approval,
// WORKSPACE_ONLY enforcement (workspace file tools admitted; shell & path
// escape refused fail closed), local llama.cpp inference with signed L5
// receipts, and local LFEA audit summary inspection.
func TestMobileOperator_EndToEndWorkspaceDataAndLlamaCppInference(t *testing.T) {
	f := fixtures.NewGatewayFixture(t, fixtures.GatewayFixtureOptions{
		TestName: "mobile-operator-e2e",
		Posture:  constants.PostureDoctrine,
	})
	f.WaitForReady(t)

	owner := fixtures.NewOwnerConsole(t, f, fixtures.OwnerApprovesEach)
	issuedLinkKey, err := f.Service.GetDeviceLinkKeyService().Generate(t.Context(), "", 0, 1)
	require.NoError(t, err)

	base := testutil.OperatorDir(t)
	runtimeDir := filepath.Join(base, "runtime")
	workspaceDir := filepath.Join(base, "workspace")
	outsideDir := filepath.Join(base, "outside")
	modelRoot := filepath.Join(base, "models")
	require.NoError(t, os.MkdirAll(workspaceDir, constants.PermDirPrivate))
	require.NoError(t, os.MkdirAll(outsideDir, constants.PermDirPrivate))
	require.NoError(t, os.MkdirAll(modelRoot, constants.PermDirPrivate))

	require.NoError(t, os.WriteFile(filepath.Join(workspaceDir, "hello.txt"), []byte("hello from mobile workspace\n"), constants.PermFilePrivate))
	outsideSecret := filepath.Join(outsideDir, "private.txt")
	require.NoError(t, os.WriteFile(outsideSecret, []byte("outside secret"), constants.PermFilePrivate))
	require.NoError(t, os.WriteFile(filepath.Join(modelRoot, "qwen3.gguf"), []byte("fake-gguf-weights"), constants.PermFilePrivate))

	router := inferencetest.NewFakeLlamaCppRouter("qwen3")
	router.Provider = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(inferencetest.FakeLlamaCppStream))
	})
	llamaServer := httptest.NewServer(router)
	t.Cleanup(llamaServer.Close)

	listener := newRecordingMobileListener()
	cfg := Config{
		GatewayEndpoint:     constants.LocalhostIP,
		GatewayHTTPSPort:    f.Service.GetHTTPSPort(),
		DeviceLinkKey:       issuedLinkKey.Key,
		RuntimeDir:          runtimeDir,
		WorkspaceDir:        workspaceDir,
		DeviceID:            "android-pixel-test-001",
		DeviceName:          "Pixel-9-Mobile-Test",
		EnableData:          true,
		EnableInference:     true,
		LlamaCppEndpoint:    llamaServer.URL,
		LlamaCppModelRoot:   modelRoot,
		LlamaCppKeepAlive:   constants.InferenceUnloadKeepAlive,
		HeartbeatIntervalMs: 5000,
		LogLevel:            "info",
		AppVersion:          "test-mobile-1.0",
	}

	op, err := NewOperator(&cfg, &memoryKeyringBridge{}, listener)
	require.NoError(t, err)
	require.NoError(t, op.Start())
	t.Cleanup(func() {
		assert.NoError(t, op.Stop())
	})

	select {
	case <-listener.activeCh:
	case <-time.After(15 * time.Second):
		t.Fatalf("mobile operator did not become active in time (state=%s)", op.State())
	}

	require.NotEmpty(t, op.OperatorID())
	require.NotEmpty(t, op.SessionID())
	require.NotEmpty(t, op.ActuatorPublicKeyHex())

	// Runtime state (.ztd/) must live strictly inside RuntimeDir, never WorkspaceDir.
	_, err = os.Stat(filepath.Join(runtimeDir, constants.RuntimeDirname))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(workspaceDir, constants.RuntimeDirname))
	require.ErrorIs(t, err, os.ErrNotExist)

	// Verify Gateway recorded WORKSPACE_ONLY profile on the enrolled Operator document.
	rawOpDoc, err := f.Service.GetDocStore().DocGet(t.Context(), string(constants.CollectionOperators), op.OperatorID())
	require.NoError(t, err)
	require.NotNil(t, rawOpDoc)
	rtCfg, err := models.UnmarshalOperatorRuntimeConfig(rawOpDoc.Data["runtime_config"])
	require.NoError(t, err)
	assert.Equal(t, operatorv1.OperatorExecutionProfile_OPERATOR_EXECUTION_PROFILE_WORKSPACE_ONLY, rtCfg.GetExecutionProfile())

	dispatchSvc := f.Service.GetDispatchService()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	// 1. Governed workspace read_file succeeds with a signed L5 receipt.
	readArgs, err := json.Marshal(map[string]any{"path": "hello.txt"})
	require.NoError(t, err)
	readPayload, err := proto.Marshal(&operatorv1.McpCallRequested{
		ToolName:      constants.MCPToolReadFile,
		ArgumentsJson: string(readArgs),
	})
	require.NoError(t, err)
	readRes, err := dispatchSvc.Dispatch(ctx, gateway.DispatchRequest{
		TargetOperatorSessionID: op.SessionID(),
		EventType:               string(constants.EventOperatorMcpCallRequested),
		TargetResource:          constants.MCPToolReadFile,
		Payload:                 readPayload,
		RequestorUserID:         owner.UserID,
		CaseID:                  "mobile-case",
		InvestigationID:         "mobile-inv",
		TaskID:                  "mobile-task-read",
	})
	require.NoError(t, err)
	require.NotNil(t, readRes.Receipt)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, readRes.Receipt.GetStatus())
	assert.Contains(t, readRes.Receipt.GetResultSummary(), "hello from mobile workspace")

	// 2. Governed workspace file_edit writes a new file inside WorkspaceDir.
	editPayload, err := proto.Marshal(&operatorv1.FileEditRequested{
		ExecutionId:     "mobile-edit-1",
		FilePath:        "created.txt",
		Operation:       string(constants.FileOperationWrite),
		Content:         "written by governed mobile operator\n",
		CreateIfMissing: true,
		Justification:   "mobile workspace write test",
	})
	require.NoError(t, err)
	editRes, err := dispatchSvc.Dispatch(ctx, gateway.DispatchRequest{
		TargetOperatorSessionID: op.SessionID(),
		EventType:               string(constants.Event.Operator.FileEdit.Requested),
		TargetResource:          "created.txt",
		Payload:                 editPayload,
		RequestorUserID:         owner.UserID,
		CaseID:                  "mobile-case",
		InvestigationID:         "mobile-inv",
		TaskID:                  "mobile-task-edit",
	})
	require.NoError(t, err)
	require.NotNil(t, editRes.Receipt)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, editRes.Receipt.GetStatus())
	writtenBytes, err := os.ReadFile(filepath.Join(workspaceDir, "created.txt"))
	require.NoError(t, err)
	assert.Equal(t, "written by governed mobile operator\n", string(writtenBytes))

	// 3. Path traversal / escape outside WorkspaceDir fails closed.
	escapeArgs, err := json.Marshal(map[string]any{"path": outsideSecret})
	require.NoError(t, err)
	escapePayload, err := proto.Marshal(&operatorv1.McpCallRequested{
		ToolName:      constants.MCPToolReadFile,
		ArgumentsJson: string(escapeArgs),
	})
	require.NoError(t, err)
	escapeRes, escapeErr := dispatchSvc.Dispatch(ctx, gateway.DispatchRequest{
		TargetOperatorSessionID: op.SessionID(),
		EventType:               string(constants.EventOperatorMcpCallRequested),
		TargetResource:          constants.MCPToolReadFile,
		Payload:                 escapePayload,
		RequestorUserID:         owner.UserID,
		CaseID:                  "mobile-case",
		InvestigationID:         "mobile-inv",
		TaskID:                  "mobile-task-escape",
	})
	if escapeErr != nil {
		require.ErrorIs(t, escapeErr, constants.ErrOperatorWorkspacePathEscaped)
	} else {
		require.NotNil(t, escapeRes.Receipt)
		assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, escapeRes.Receipt.GetStatus())
		assert.NotContains(t, escapeRes.Receipt.GetResultSummary(), "outside secret")
	}

	// 4. Shell execution (EXECUTE_BASH and run_shell_command) fails closed up front.
	cmdPayload, err := proto.Marshal(&operatorv1.CommandRequested{
		ExecutionId:   "mobile-cmd-1",
		Command:       "echo should-never-run",
		Justification: "test shell refusal",
	})
	require.NoError(t, err)
	_, err = dispatchSvc.Dispatch(ctx, gateway.DispatchRequest{
		TargetOperatorSessionID: op.SessionID(),
		EventType:               string(constants.Event.Operator.Command.Requested),
		TargetResource:          "echo should-never-run",
		Payload:                 cmdPayload,
		RequestorUserID:         owner.UserID,
		CaseID:                  "mobile-case",
		InvestigationID:         "mobile-inv",
		TaskID:                  "mobile-task-cmd",
	})
	require.ErrorIs(t, err, constants.ErrOperatorWorkspaceOnlyActionDenied)

	shellArgs, err := json.Marshal(map[string]any{"command": "id"})
	require.NoError(t, err)
	shellPayload, err := proto.Marshal(&operatorv1.McpCallRequested{
		ToolName:      constants.MCPToolRunShellCommand,
		ArgumentsJson: string(shellArgs),
	})
	require.NoError(t, err)
	_, err = dispatchSvc.Dispatch(ctx, gateway.DispatchRequest{
		TargetOperatorSessionID: op.SessionID(),
		EventType:               string(constants.EventOperatorMcpCallRequested),
		TargetResource:          constants.MCPToolRunShellCommand,
		Payload:                 shellPayload,
		RequestorUserID:         owner.UserID,
		CaseID:                  "mobile-case",
		InvestigationID:         "mobile-inv",
		TaskID:                  "mobile-task-shell",
	})
	require.ErrorIs(t, err, constants.ErrOperatorWorkspaceOnlyActionDenied)

	// 5. Governed local llama.cpp inference executes on the mobile Operator and signs an L5 receipt.
	inferRes, err := f.Service.GetInferenceDispatchService().DispatchInference(ctx, inferdispatch.DispatchInferenceRequest{
		RequestSchemaVersion:    constants.InferenceRequestSchemaVersion,
		ProviderAttemptID:       "mobile-infer-attempt-1",
		Role:                    models.InferenceModelRolePrimary,
		Model:                   "qwen3",
		Messages:                []*operatorv1.InferenceMessage{{Role: operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER, Parts: []*operatorv1.InferenceMessagePart{{Part: &operatorv1.InferenceMessagePart_Text{Text: "hello"}}}}},
		TargetOperatorSessionID: op.SessionID(),
		RequestorUserID:         owner.UserID,
		CaseID:                  "mobile-case",
		InvestigationID:         "mobile-inv",
		TaskID:                  "mobile-task-infer",
	})
	require.NoError(t, err)
	require.NotNil(t, inferRes)
	require.NotNil(t, inferRes.Result)
	require.NotNil(t, inferRes.Receipt)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, inferRes.Receipt.GetStatus())
	assert.NotEmpty(t, inferRes.Receipt.GetSignature())

	// 6. Local LFEA audit summary is readable for mobile UI display.
	summaryRaw, err := op.AuditSummaryJSON(20)
	require.NoError(t, err)
	var summary AuditSummary
	require.NoError(t, json.Unmarshal([]byte(summaryRaw), &summary))
	assert.Equal(t, op.OperatorID(), summary.OperatorID)
	assert.Equal(t, op.SessionID(), summary.SessionID)
	assert.NotEmpty(t, summary.RecentEvents)
}

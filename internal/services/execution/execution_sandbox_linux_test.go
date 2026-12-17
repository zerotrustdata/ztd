// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build linux

package execution

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/execution/sandbox"
	"github.com/zerotrustdata/ztd/internal/testutil"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestMain(m *testing.M) {
	if sandbox.MaybeRunHelperMain() {
		return
	}
	os.Exit(m.Run())
}

func TestExecutionService_KernelSandboxEnforcesWorkspaceAndBlocksEscapes(t *testing.T) {
	parent := testutil.TempDir(t)
	ws := filepath.Join(parent, "ws")
	outside := filepath.Join(parent, "outside")
	require.NoError(t, os.MkdirAll(ws, constants.PermDirPrivate))
	require.NoError(t, os.MkdirAll(outside, constants.PermDirPrivate))

	exe, err := os.Executable()
	require.NoError(t, err)

	cfg := testutil.NewTestConfig(t)
	cfg.WorkDir = ws
	es := NewExecutionService(cfg, slog.Default())
	prof := sandbox.DefaultL5Profile(ws)
	prof.HelperBinary = exe
	prof.HelperPrefixArgs = []string{sandbox.HelperArg}
	es.SetSandboxProfile(&prof)

	ctx := context.Background()

	// 1. Benign in-workspace command succeeds.
	okRes, err := es.ExecuteCommand(ctx, &models.ExecutionRequestPayload{
		ExecutionID:    "exec-ok-1",
		Command:        "echo sandbox-ok > inside.txt && cat inside.txt",
		TimeoutSeconds: 10,
	})
	require.NoError(t, err)
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, okRes.Status)
	assert.Equal(t, "sandbox-ok\n", okRes.Stdout)

	// 2. Escape write outside workspace fails at the Linux kernel Landlock layer.
	escapePath := filepath.Join(outside, "pwn.txt")
	escRes, err := es.ExecuteCommand(ctx, &models.ExecutionRequestPayload{
		ExecutionID:    "exec-esc-1",
		Command:        "echo pwn > " + escapePath,
		TimeoutSeconds: 10,
	})
	require.NoError(t, err)
	assert.NotEqual(t, 0, escRes.ReturnCode, "kernel sandbox must cause non-zero exit on escape write")
	_, statErr := os.Stat(escapePath)
	assert.True(t, os.IsNotExist(statErr), "kernel sandbox must prevent creating file outside workspace")

	// 3. Outbound network exfiltration attempt fails at seccomp-BPF + Landlock v4.
	netRes, err := es.ExecuteCommand(ctx, &models.ExecutionRequestPayload{
		ExecutionID:    "exec-net-1",
		Command:        `python3 -c "import socket; s = socket.socket(socket.AF_INET, socket.SOCK_STREAM); s.connect(('1.1.1.1', 80))"`,
		TimeoutSeconds: 10,
	})
	require.NoError(t, err)
	assert.NotEqual(t, 0, netRes.ReturnCode, "kernel sandbox must reject outbound socket with non-zero exit")
	assert.Contains(t, netRes.Stderr, "PermissionError")
}

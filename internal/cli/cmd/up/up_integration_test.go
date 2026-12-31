// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package up

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	cliconfig "github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestUpAndDown_RealGatewayAndOutboundOperatorIntegration(t *testing.T) {
	binPath, err := filepath.Abs(filepath.Join(constants.TestPathRepoRootFromCLICmdPackage, constants.LocalBinaryName))
	require.NoError(t, err)
	if _, err := os.Stat(binPath); err != nil {
		t.Skipf("built ./ztd binary not found at %s (run 'make build-go' first): %v", binPath, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)

	rootDir := testutil.OperatorDir(t)
	fileSvc, err := fs.NewRuntimeFileService(rootDir, slog.Default())
	require.NoError(t, err)

	agent, err := keystore.StartEphemeralAgent(ctx, fileSvc, constants.EphemeralAgentDirname)
	require.NoError(t, err)
	t.Cleanup(func() { _ = agent.Close() })

	homeDir := testutil.TempDir(t)
	appData := filepath.Join(homeDir, "AppData", "Roaming")
	localAppData := filepath.Join(homeDir, "AppData", "Local")
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("APPDATA", appData)
	t.Setenv("LOCALAPPDATA", localAppData)

	var childEnv []string
	for _, kv := range cliconfig.WithoutUserEnv(os.Environ()) {
		key, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(key) {
		case "HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA",
			string(constants.EnvVar.Display), string(constants.EnvVar.WaylandDisplay), string(constants.EnvVar.Browser):
			continue
		}
		childEnv = append(childEnv, kv)
	}
	childEnv = append(childEnv, agent.Env()...)
	childEnv = append(childEnv,
		"HOME="+homeDir,
		"USERPROFILE="+homeDir,
		"APPDATA="+appData,
		"LOCALAPPDATA="+localAppData,
		string(constants.EnvVar.Display)+"=",
		string(constants.EnvVar.WaylandDisplay)+"=",
		string(constants.EnvVar.Browser)+"=true",
	)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())

	runRealZTD := func(callCtx context.Context, workDir string, args ...string) (string, string, error) {
		c := exec.CommandContext(callCtx, binPath, args...)
		c.Dir = workDir
		c.Env = childEnv
		var stdout, stderr bytes.Buffer
		c.Stdout = &stdout
		c.Stderr = &stderr
		runErr := c.Run()
		if runErr != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = strings.TrimSpace(stdout.String())
			}
			return stdout.String(), stderr.String(), fmt.Errorf("%s: %w", msg, runErr)
		}
		return stdout.String(), stderr.String(), nil
	}

	deps := defaultUpDeps()
	deps.runZTD = runRealZTD

	// Always guarantee teardown even on assertion failure.
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanCancel()
		downCmd := downCmdWithDeps(deps)
		var ignore bytes.Buffer
		downCmd.SetOut(&ignore)
		downCmd.SetErr(&ignore)
		downCmd.SetArgs([]string{"--working-dir", rootDir, "--grace", "3s"})
		_ = downCmd.ExecuteContext(cleanCtx)
	})

	// 1. Start real loopback Gateway + outbound local Data Operator via `ztd up`.
	var upOut bytes.Buffer
	upCmd := upCmdWithDeps(deps)
	upRoot := cmdtest.GlobalJSONRoot(t, upCmd)
	upRoot.SetOut(&upOut)
	upRoot.SetErr(&upOut)
	upRoot.SetArgs([]string{
		"up",
		"--posture", "doctrine",
		"--skip-models",
		"--https-port", strconv.Itoa(port),
		"--working-dir", rootDir,
		"--accept-unrecoverable",
	})
	require.NoError(t, upRoot.ExecuteContext(ctx))

	var state LocalStackState
	require.NoError(t, json.Unmarshal(upOut.Bytes(), &state))
	assert.Equal(t, constants.PostureDoctrine, state.Posture)
	assert.Equal(t, port, state.HTTPSPort)
	require.Len(t, state.Operators, 1)
	assert.Equal(t, localStackOperatorRoleData, state.Operators[0].Role)
	assert.NotEmpty(t, state.Operators[0].OperatorID)
	assert.NotEmpty(t, state.Operators[0].OperatorSessionID)

	// 2. Verify governed command dispatch succeeds through the bound local Data Operator.
	runOut, _, err := runRealZTD(ctx, rootDir, "-e", "127.0.0.1", "-p", strconv.Itoa(port), "operator", "run", state.Operators[0].OperatorSessionID, "--cmd", "echo ztd-local-speed")
	require.NoError(t, err)
	assert.Contains(t, runOut, "ztd-local-speed")

	// 3. Stop everything cleanly via `ztd down`.
	var downOut bytes.Buffer
	downCmd := downCmdWithDeps(deps)
	downRoot := cmdtest.GlobalJSONRoot(t, downCmd)
	downRoot.SetOut(&downOut)
	downRoot.SetErr(&downOut)
	downRoot.SetArgs([]string{"down", "--working-dir", rootDir, "--grace", "3s"})
	require.NoError(t, downRoot.ExecuteContext(ctx))

	var downRes downOutput
	require.NoError(t, json.Unmarshal(downOut.Bytes(), &downRes))
	assert.True(t, downRes.GatewayStopped)
	assert.True(t, downRes.StateCleared)
	assert.Contains(t, downRes.StoppedOperators, state.Operators[0].OperatorSessionID)

	persisted, err := ReadLocalStackState(ctx, fileSvc)
	require.NoError(t, err)
	assert.Nil(t, persisted)
}

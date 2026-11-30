// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build windows && integration

package execution

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/testutil"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func powerShellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func copyTestExecutable(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	require.NoError(t, err)
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, constants.PermFileExecutable)
	require.NoError(t, err)
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	require.NoError(t, copyErr)
	require.NoError(t, closeErr)
}

func TestExecutionService_WindowsCommandHasNoConsole(t *testing.T) {
	const probeEnv = "ZTD_EXECUTION_CONSOLE_PROBE"
	if os.Getenv(probeEnv) == "1" {
		console, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
		require.Zero(t, console, "a non-interactive Operator command must not allocate a console")
		fmt.Println("command completed without a console")
		return
	}

	bin, err := os.Executable()
	require.NoError(t, err)
	slashBin := filepath.ToSlash(bin)

	tildeDir := filepath.Join(testutil.TempDir(t), "RUNNER~1 path")
	require.NoError(t, os.MkdirAll(tildeDir, constants.PermDirPrivate))
	tildeBin := filepath.Join(tildeDir, filepath.Base(bin))
	copyTestExecutable(t, bin, tildeBin)

	svc := NewExecutionService(testutil.NewTestConfig(t), testutil.NewTestLogger())
	t.Cleanup(svc.Stop)
	for _, tc := range []struct {
		name    string
		command string
		args    []string
	}{
		{
			name:    "direct",
			command: slashBin,
			args:    []string{"-test.run=^TestExecutionService_WindowsCommandHasNoConsole$"},
		},
		{
			name:    "direct_tilde_and_space_path",
			command: tildeBin,
			args:    []string{"-test.run=^TestExecutionService_WindowsCommandHasNoConsole$"},
		},
		{
			name:    "shell",
			command: fmt.Sprintf("Write-Output 'console-probe'; & %s '-test.run=^TestExecutionService_WindowsCommandHasNoConsole$'", powerShellSingleQuote(slashBin)),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := svc.ExecuteCommand(context.Background(), &models.ExecutionRequestPayload{
				ExecutionID:    "windows-console-probe-" + tc.name,
				Command:        tc.command,
				Args:           tc.args,
				Environment:    map[string]string{probeEnv: "1"},
				TimeoutSeconds: 10,
			})
			require.NoError(t, err)
			require.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, result.Status, "%s", result.Stderr)
			require.Zero(t, result.ReturnCode, "stderr: %s", result.Stderr)
			assert.Contains(t, result.Stdout, "command completed without a console")
		})
	}
}

// executionTreeProbe and executionTreeSleep select the helper behavior of
// TestExecutionService_WindowsCancelKillsProcessTree through argv: the probe
// starts a grandchild, records its PID, and waits to be cancelled.
const (
	executionTreeProbe = "execution-tree-probe"
	executionTreeSleep = "execution-tree-sleep"
	executionTreePID   = "grandchild.pid"
)

func TestExecutionService_WindowsCancelKillsProcessTree(t *testing.T) {
	bin, err := os.Executable()
	require.NoError(t, err)
	selector := "-test.run=^TestExecutionService_WindowsCancelKillsProcessTree$"
	if args := flag.Args(); len(args) > 0 {
		switch args[0] {
		case executionTreeSleep:
			time.Sleep(2 * time.Minute)
			return
		case executionTreeProbe:
			grandchild := exec.Command(bin, selector, executionTreeSleep)
			require.NoError(t, grandchild.Start())
			pidFile := filepath.Join(args[1], executionTreePID)
			require.NoError(t, os.WriteFile(pidFile+".tmp", []byte(strconv.Itoa(grandchild.Process.Pid)), 0o600))
			require.NoError(t, os.Rename(pidFile+".tmp", pidFile))
			time.Sleep(2 * time.Minute)
			return
		}
	}

	dir := testutil.TempDir(t)
	svc := NewExecutionService(testutil.NewTestConfig(t), testutil.NewTestLogger())
	t.Cleanup(svc.Stop)
	const executionID = "windows-cancel-tree"
	done := make(chan *models.ExecutionResult, 1)
	go func() {
		result, _ := svc.ExecuteCommand(context.Background(), &models.ExecutionRequestPayload{
			ExecutionID:    executionID,
			Command:        filepath.ToSlash(bin),
			Args:           []string{selector, executionTreeProbe, dir},
			TimeoutSeconds: 120,
		})
		done <- result
	}()
	var grandchild int
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(filepath.Join(dir, executionTreePID))
		if err != nil {
			return false
		}
		grandchild, err = strconv.Atoi(string(data))
		return err == nil
	}, 30*time.Second, 50*time.Millisecond, "the probe never started its grandchild")
	t.Cleanup(func() {
		if proc, err := os.FindProcess(grandchild); err == nil {
			_ = proc.Kill()
		}
	})

	require.NoError(t, svc.CancelExecution(executionID))
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("cancelled command did not return")
	}

	require.Eventually(t, func() bool { return !testutil.ProcessAlive(grandchild) }, 15*time.Second, 50*time.Millisecond,
		"cancelling a command must kill the processes it started")
}

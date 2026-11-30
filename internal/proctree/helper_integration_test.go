// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration && (unix || windows)

package proctree_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// helperArg selects the helper process behavior in place of the tests. go test
// never passes it, so the selection travels in argv, not the environment.
const helperArg = "proctree-helper"

const (
	helperSleep           = "sleep"
	helperSpawnGrandchild = "spawn-grandchild"
	helperTrapTerm        = "trap-term"
	helperOwner           = "owner"

	rootPIDFile       = "root.pid"
	grandchildPIDFile = "grandchild.pid"
	readyFile         = "ready"
	terminatedFile    = "terminated"

	helperLifetime = 2 * time.Minute
	settleTimeout  = 15 * time.Second
	pollInterval   = 25 * time.Millisecond
)

func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == helperArg {
		os.Exit(runHelper(os.Args[2], os.Args[3:]))
	}
	os.Exit(m.Run())
}

func runHelper(mode string, args []string) int {
	switch mode {
	case helperSleep:
		time.Sleep(helperLifetime)
		return 0
	case helperSpawnGrandchild:
		// The grandchild starts before anything else the helper does.
		grandchild, err := helperCmd(helperSleep)
		if err == nil {
			err = grandchild.Start()
		}
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}
		dir := args[0]
		if err := writePID(dir, rootPIDFile, os.Getpid()); err != nil {
			return 1
		}
		if err := writePID(dir, grandchildPIDFile, grandchild.Process.Pid); err != nil {
			return 1
		}
		time.Sleep(helperLifetime)
		return 0
	default:
		return runPlatformHelper(mode, args)
	}
}

func helperCmd(mode string, args ...string) (*exec.Cmd, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// #nosec G204 -- re-executes this test binary with a fixed helper selector.
	return exec.Command(executable, append([]string{helperArg, mode}, args...)...), nil
}

func newHelperCmd(t *testing.T, mode string, args ...string) *exec.Cmd {
	t.Helper()
	cmd, err := helperCmd(mode, args...)
	require.NoError(t, err)
	return cmd
}

// writePID writes atomically, so a reader never sees a partial PID.
func writePID(dir, name string, pid int) error {
	tmp := filepath.Join(dir, name+".tmp")
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(pid)), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name))
}

func waitForPID(t *testing.T, dir, name string) int {
	t.Helper()
	var pid int
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
		return err == nil
	}, settleTimeout, pollInterval, "helper never wrote %s", name)
	return pid
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := os.Stat(path)
		return err == nil
	}, settleTimeout, pollInterval, "%s never appeared", filepath.Base(path))
}

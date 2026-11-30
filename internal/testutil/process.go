// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package testutil

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// processSettleTimeout bounds how long RequireProcessesGone waits for killed
// processes to exit.
const processSettleTimeout = 15 * time.Second

// RequireProcessesGone fails the test unless every pid has exited within a
// bounded wait. A process that has exited but awaits its parent's reap counts
// as gone.
func RequireProcessesGone(tb testing.TB, pids ...int) {
	tb.Helper()
	require.Eventually(tb, func() bool {
		for _, pid := range pids {
			if ProcessAlive(pid) {
				return false
			}
		}
		return true
	}, processSettleTimeout, 25*time.Millisecond, "a process from %v is still running", pids)
}

// KillPID kills pid, ignoring errors. It is cleanup for a process a test may
// have left running.
func KillPID(pid int) {
	if proc, err := os.FindProcess(pid); err == nil {
		_ = proc.Kill()
	}
}

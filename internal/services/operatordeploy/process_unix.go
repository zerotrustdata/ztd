//go:build !windows

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package operatordeploy

import (
	"os/exec"
	"syscall"
)

// DetachDeployedOperator detaches a launched Operator process into its own session.
func DetachDeployedOperator(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

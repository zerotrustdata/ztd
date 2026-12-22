//go:build windows

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package operatordeploy

import (
	"os/exec"
	"syscall"
)

// DetachDeployedOperator detaches a launched Operator process from the parent console.
func DetachDeployedOperator(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008 | 0x00000200} // DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP
}

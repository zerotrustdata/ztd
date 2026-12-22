// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package ssh

import (
	"context"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// ProxyCommand constructs an exec.Cmd for running a ProxyCommand on Windows.
func ProxyCommand(ctx context.Context, command string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, filepath.Base(constants.PathBinSh), "-c", command) //nolint:gosec // Windows shell proxy command requires sh invocation
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}

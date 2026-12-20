// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package ssh

import (
	"context"
	"os/exec"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// ProxyCommand constructs an exec.Cmd for running a ProxyCommand on Unix.
func ProxyCommand(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, constants.PathBinSh, "-c", command)
}

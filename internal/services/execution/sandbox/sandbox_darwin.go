// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build darwin

package sandbox

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// ProbeCapabilities checks for macOS Seatbelt (sandbox-exec).
func ProbeCapabilities() Capabilities {
	_, err := exec.LookPath("sandbox-exec")
	return Capabilities{
		OS:              runtime.GOOS,
		Supported:       err == nil,
		NetworkBlocking: err == nil,
		Backend:         "darwin-seatbelt",
	}
}

func wrapPlatformCmd(ctx context.Context, cmd *exec.Cmd, profile Profile) (*exec.Cmd, func(), error) {
	sbBin, err := exec.LookPath("sandbox-exec")
	if err != nil {
		return nil, nil, fmt.Errorf("%w: sandbox-exec not found", constants.ErrSandboxUnsupported)
	}
	sbpl := buildSeatbeltProfile(profile)
	args := append([]string{"-p", sbpl, cmd.Path}, cmd.Args[1:]...)
	wrapped := exec.CommandContext(ctx, sbBin, args...) //nolint:gosec
	wrapped.Dir = cmd.Dir
	wrapped.Env = cmd.Env
	wrapped.Stdin = cmd.Stdin
	wrapped.Stdout = cmd.Stdout
	wrapped.Stderr = cmd.Stderr
	wrapped.ExtraFiles = cmd.ExtraFiles
	return wrapped, func() {}, nil
}

func buildSeatbeltProfile(p Profile) string {
	var sb strings.Builder
	sb.WriteString("(version 1)\n(deny default)\n(allow process-exec)\n(allow process-fork)\n")
	sb.WriteString("(allow file-read* (subpath \"/usr\") (subpath \"/bin\") (subpath \"/System\") (subpath \"/Library\") (subpath \"/dev\"))\n")
	fmt.Fprintf(&sb, "(allow file-read* file-write* (subpath %q))\n", p.WorkspaceDir)
	for _, ro := range p.ReadOnlyPaths {
		fmt.Fprintf(&sb, "(allow file-read* (subpath %q))\n", ro)
	}
	for _, rw := range p.ReadWritePaths {
		fmt.Fprintf(&sb, "(allow file-read* file-write* (subpath %q))\n", rw)
	}
	for _, denied := range p.DeniedPaths {
		fmt.Fprintf(&sb, "(deny file-read* file-write* (subpath %q))\n", p.WorkspaceDir+"/"+denied)
	}
	switch p.Network {
	case NetworkHost:
		sb.WriteString("(allow network*)\n")
	case NetworkLoopback:
		sb.WriteString("(allow network* (local ip \"localhost:*\") (remote ip \"localhost:*\"))\n")
	}
	return sb.String()
}

func applyAndExec(helperSpec) error {
	return fmt.Errorf("%w: darwin uses sandbox-exec wrapper directly", constants.ErrSandboxUnsupported)
}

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
	"path/filepath"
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
	sbpl, err := buildSeatbeltProfile(profile)
	if err != nil {
		return nil, nil, err
	}
	args := []string{"-p", sbpl, cmd.Path}
	if len(cmd.Args) > 1 {
		args = append(args, cmd.Args[1:]...)
	}
	wrapped := exec.CommandContext(ctx, sbBin, args...) //nolint:gosec
	wrapped.Dir = cmd.Dir
	wrapped.Env = cmd.Env
	wrapped.Stdin = cmd.Stdin
	wrapped.Stdout = cmd.Stdout
	wrapped.Stderr = cmd.Stderr
	wrapped.SysProcAttr = cmd.SysProcAttr
	wrapped.Cancel = cmd.Cancel
	wrapped.WaitDelay = cmd.WaitDelay
	wrapped.ExtraFiles = cmd.ExtraFiles
	return wrapped, func() {}, nil
}

func canonicalDarwinPath(p string) string {
	cleaned := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return resolved
	}
	return cleaned
}

func escapeSBPLString(s string) (string, error) {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return "", fmt.Errorf("%w: control character in sandbox path", constants.ErrSandboxProfileInvalid)
		}
	}
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`, nil
}

func buildSeatbeltProfile(p Profile) (string, error) {
	var sb strings.Builder
	sb.WriteString("(version 1)\n(deny default)\n(allow process-exec)\n(allow process-fork)\n")
	sb.WriteString("(allow file-read* (subpath \"/usr\") (subpath \"/bin\") (subpath \"/System\") (subpath \"/Library\") (subpath \"/dev\"))\n")
	sb.WriteString("(allow file-write* (literal \"/dev/null\"))\n")

	wsPath := canonicalDarwinPath(p.WorkspaceDir)
	wsLit, err := escapeSBPLString(wsPath)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&sb, "(allow file-read* file-write* (subpath %s))\n", wsLit)
	for _, ro := range p.ReadOnlyPaths {
		if strings.TrimSpace(ro) == "" {
			continue
		}
		lit, err := escapeSBPLString(canonicalDarwinPath(ro))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&sb, "(allow file-read* (subpath %s))\n", lit)
	}
	for _, rw := range p.ReadWritePaths {
		if strings.TrimSpace(rw) == "" {
			continue
		}
		lit, err := escapeSBPLString(canonicalDarwinPath(rw))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&sb, "(allow file-read* file-write* (subpath %s))\n", lit)
	}
	for _, denied := range p.DeniedPaths {
		if strings.TrimSpace(denied) == "" {
			continue
		}
		lit, err := escapeSBPLString(canonicalDarwinPath(filepath.Join(wsPath, denied)))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&sb, "(deny file-read* file-write* (subpath %s))\n", lit)
	}
	switch p.Network {
	case NetworkHost:
		sb.WriteString("(allow network*)\n")
	case NetworkLoopback:
		sb.WriteString("(allow network* (local ip \"localhost:*\") (remote ip \"localhost:*\"))\n")
	}
	return sb.String(), nil
}

func applyAndExec(helperSpec) error {
	return fmt.Errorf("%w: darwin uses sandbox-exec wrapper directly", constants.ErrSandboxUnsupported)
}

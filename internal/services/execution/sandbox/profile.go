// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package sandbox provides OS/kernel-enforced execution confinement for both
// ztd's L5 Actuator commands and launched external coding agents. On Linux, it
// combines Landlock LSM filesystem/TCP allowlists, seccomp-BPF syscall and
// socket filters, PR_SET_NO_NEW_PRIVS, and POSIX rlimits without requiring root
// privileges or unprivileged user namespaces.
package sandbox

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// NetworkMode governs kernel-level network egress for a sandboxed child process.
type NetworkMode string

const (
	// NetworkNone blocks AF_INET, AF_INET6, and AF_PACKET sockets in seccomp-BPF
	// and TCP bind/connect in Landlock ABI v4+.
	NetworkNone NetworkMode = "none"
	// NetworkLoopback allows local TCP/loopback connections (e.g. local Gateway/MCP).
	NetworkLoopback NetworkMode = "loopback"
	// NetworkHost permits outbound network connections (e.g. external agent hosted APIs).
	NetworkHost NetworkMode = "host"
)

// ParseNetworkMode validates a network mode flag value.
func ParseNetworkMode(raw string) (NetworkMode, error) {
	m := NetworkMode(strings.ToLower(strings.TrimSpace(raw)))
	switch m {
	case NetworkNone, NetworkLoopback, NetworkHost:
		return m, nil
	default:
		return "", fmt.Errorf("%w: unsupported network mode %q (use none, loopback, or host)", constants.ErrSandboxProfileInvalid, raw)
	}
}

// Profile declares the exact kernel confinement policy bound to one execution.
type Profile struct {
	// Enforce causes WrapCmd to fail closed if kernel sandboxing cannot be applied.
	Enforce bool `json:"enforce"`
	// WorkspaceDir is the primary read-write workspace root permitted to the process.
	WorkspaceDir string `json:"workspace_dir"`
	// ReadOnlyPaths are additional host files or directories readable by the process.
	ReadOnlyPaths []string `json:"read_only_paths,omitempty"`
	// ReadWritePaths are additional host directories writable by the process (e.g. scratch).
	ReadWritePaths []string `json:"read_write_paths,omitempty"`
	// DeniedPaths are subpaths explicitly excluded even if nested under WorkspaceDir
	// (e.g. ".ztd").
	DeniedPaths []string `json:"denied_paths,omitempty"`
	// Network selects kernel network egress confinement.
	Network NetworkMode `json:"network"`
	// AllowedLoopbackPorts optionally restricts Linux Landlock ABI v4+ TCP connect
	// rules strictly to the listed local ports when Network == NetworkLoopback.
	AllowedLoopbackPorts []uint16 `json:"allowed_loopback_ports,omitempty"`
	// Resource limits applied via setrlimit before execve (0 = inherit).
	MaxCPUSeconds uint64 `json:"max_cpu_seconds,omitempty"`
	MaxFileBytes  uint64 `json:"max_file_bytes,omitempty"`
	MaxOpenFiles  uint64 `json:"max_open_files,omitempty"`

	// HelperBinary and HelperPrefixArgs configure the re-exec helper binary
	// (defaults to the current ztd executable + "__ztd-sandbox-exec").
	HelperBinary     string   `json:"-"`
	HelperPrefixArgs []string `json:"-"`
}

// DefaultL5Profile returns the strict fail-closed L5 Actuator sandbox profile:
// read-write confined strictly to workspaceDir (with .ztd excluded), zero
// network egress, and hardened syscall filtering.
func DefaultL5Profile(workspaceDir string) Profile {
	return Profile{
		Enforce:       true,
		WorkspaceDir:  workspaceDir,
		DeniedPaths:   []string{constants.RuntimeDirname},
		Network:       NetworkNone,
		MaxCPUSeconds: 120,
		MaxFileBytes:  64 * 1024 * 1024,
		MaxOpenFiles:  1024,
	}
}

// ExternalAgentProfile returns a hermetic confinement profile for external
// coding agents launched via `ztd mcp agent run --sandbox`: read-only system
// paths + config, read-write strictly on workspaceDir and scratchDir, .ztd
// secrets excluded, and selectable network mode.
func ExternalAgentProfile(workspaceDir, configPath, scratchDir string, netMode NetworkMode) Profile {
	p := Profile{
		Enforce:      true,
		WorkspaceDir: workspaceDir,
		DeniedPaths:  []string{constants.RuntimeDirname},
		Network:      netMode,
		MaxOpenFiles: 2048,
	}
	if strings.TrimSpace(configPath) != "" {
		p.ReadOnlyPaths = append(p.ReadOnlyPaths, configPath)
	}
	if strings.TrimSpace(scratchDir) != "" {
		p.ReadWritePaths = append(p.ReadWritePaths, scratchDir)
	}
	return p
}

// Validate checks that a Profile is well-formed before applying kernel controls.
func (p Profile) Validate() error {
	if strings.TrimSpace(p.WorkspaceDir) == "" {
		return fmt.Errorf("%w: workspace_dir is required", constants.ErrSandboxProfileInvalid)
	}
	if !filepath.IsAbs(p.WorkspaceDir) {
		return fmt.Errorf("%w: workspace_dir must be an absolute path", constants.ErrSandboxProfileInvalid)
	}
	if _, err := ParseNetworkMode(string(p.Network)); err != nil {
		return err
	}
	return nil
}

// Capabilities reports what kernel enforcement mechanisms are active on this host.
type Capabilities struct {
	OS              string `json:"os"`
	Supported       bool   `json:"supported"`
	LandlockABI     int    `json:"landlock_abi,omitempty"`
	SeccompEnabled  bool   `json:"seccomp_enabled"`
	NetworkBlocking bool   `json:"network_blocking"`
	Backend         string `json:"backend"`
}

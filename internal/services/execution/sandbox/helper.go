// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// HelperArg is the internal re-exec positional marker recognized by
// MaybeRunHelperMain in cmd/ztd/main.go before Cobra or goroutines start.
// Using a positional marker + inherited pipe FD avoids adding any environment
// variables (INV-ENV-04) or temporary files (INV-FS-11).
const (
	HelperArg          = "__ztd-sandbox-exec"
	maxHelperSpecBytes = 60 * 1024 // stays below Linux 64 KiB pipe buffer to prevent write deadlock
)

type helperSpec struct {
	Profile    Profile  `json:"profile"`
	TargetPath string   `json:"target_path"`
	TargetArgs []string `json:"target_args"`
	WorkDir    string   `json:"work_dir"`
}

// WrapCmd wraps cmd so that its execution runs inside a kernel-enforced sandbox
// matching profile. The returned cleanup function MUST be called after cmd.Wait
// (or on Start failure) to close the inherited profile pipe.
func WrapCmd(ctx context.Context, cmd *exec.Cmd, profile Profile) (*exec.Cmd, func(), error) {
	if cmd == nil {
		return nil, nil, fmt.Errorf("%w: nil command", constants.ErrSandboxProfileInvalid)
	}
	if err := profile.Validate(); err != nil {
		return nil, nil, err
	}
	caps := ProbeCapabilities()
	if !caps.Supported {
		if profile.Enforce {
			return nil, nil, fmt.Errorf("%w: %s", constants.ErrSandboxUnsupported, caps.OS)
		}
		return cmd, func() {}, nil
	}
	return wrapPlatformCmd(ctx, cmd, profile)
}

func wrapReexecCmd(ctx context.Context, cmd *exec.Cmd, profile Profile) (*exec.Cmd, func(), error) {
	helperBin := profile.HelperBinary
	prefixArgs := profile.HelperPrefixArgs
	if helperBin == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, nil, fmt.Errorf("%w: resolve helper executable: %w", constants.ErrSandboxApplyFailed, err)
		}
		helperBin = exe
		prefixArgs = []string{HelperArg}
	}

	targetPath := cmd.Path
	if targetPath == "" && len(cmd.Args) > 0 {
		resolved, err := exec.LookPath(cmd.Args[0])
		if err != nil {
			return nil, nil, fmt.Errorf("%w: resolve target %q: %w", constants.ErrSandboxApplyFailed, cmd.Args[0], err)
		}
		targetPath = resolved
	}
	if strings.TrimSpace(targetPath) == "" {
		return nil, nil, fmt.Errorf("%w: target executable path is empty", constants.ErrSandboxProfileInvalid)
	}
	if !filepath.IsAbs(targetPath) {
		abs, err := filepath.Abs(targetPath)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: resolve target absolute path: %w", constants.ErrSandboxApplyFailed, err)
		}
		targetPath = abs
	}

	workDir := cmd.Dir
	if strings.TrimSpace(workDir) == "" {
		workDir = profile.WorkspaceDir
	}

	spec := helperSpec{
		Profile:    profile,
		TargetPath: targetPath,
		TargetArgs: append([]string(nil), cmd.Args...),
		WorkDir:    workDir,
	}
	if len(spec.TargetArgs) == 0 {
		spec.TargetArgs = []string{targetPath}
	}

	specBytes, err := json.Marshal(spec)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: marshal helper spec: %w", constants.ErrSandboxApplyFailed, err)
	}
	if len(specBytes) > maxHelperSpecBytes {
		return nil, nil, fmt.Errorf("%w: helper spec size %d exceeds %d-byte pipe limit", constants.ErrSandboxProfileInvalid, len(specBytes), maxHelperSpecBytes)
	}

	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, nil, fmt.Errorf("%w: create spec pipe: %w", constants.ErrSandboxApplyFailed, err)
	}
	if _, err := pw.Write(specBytes); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return nil, nil, fmt.Errorf("%w: write spec pipe: %w", constants.ErrSandboxApplyFailed, err)
	}
	_ = pw.Close()

	wrapped := exec.CommandContext(ctx, helperBin, prefixArgs...) //nolint:gosec
	wrapped.Dir = workDir
	wrapped.Env = cmd.Env
	wrapped.Stdin = cmd.Stdin
	wrapped.Stdout = cmd.Stdout
	wrapped.Stderr = cmd.Stderr
	wrapped.SysProcAttr = cmd.SysProcAttr
	wrapped.Cancel = cmd.Cancel
	wrapped.WaitDelay = cmd.WaitDelay
	wrapped.ExtraFiles = append([]*os.File{pr}, cmd.ExtraFiles...)

	cleanup := func() {
		_ = pr.Close()
	}
	return wrapped, cleanup, nil
}

// MaybeRunHelperMain checks whether the process was re-execed strictly as the
// sandbox helper (`<exe> __ztd-sandbox-exec`). If so, it reads helperSpec from
// FD 3, applies kernel Landlock/seccomp/rlimits, and replaces the process via
// execve. Matching only os.Args[1] with exact arity avoids intercepting normal
// CLI invocations that happen to mention HelperArg as a user argument.
func MaybeRunHelperMain() bool {
	if len(os.Args) != 2 || os.Args[1] != HelperArg {
		return false
	}

	if err := runHelperFromFD3(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "ztd-sandbox: %v\n", err)
		os.Exit(126)
	}
	return true
}

func runHelperFromFD3() error {
	pipeFile := os.NewFile(3, "ztd-sandbox-spec")
	if pipeFile == nil {
		return fmt.Errorf("%w: missing spec descriptor", constants.ErrSandboxApplyFailed)
	}
	raw, err := io.ReadAll(io.LimitReader(pipeFile, 1024*1024))
	_ = pipeFile.Close()
	if err != nil {
		return fmt.Errorf("%w: read spec: %w", constants.ErrSandboxApplyFailed, err)
	}

	var spec helperSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return fmt.Errorf("%w: decode spec: %w", constants.ErrSandboxApplyFailed, err)
	}
	if err := spec.Profile.Validate(); err != nil {
		return err
	}
	if spec.WorkDir != "" {
		if err := os.Chdir(spec.WorkDir); err != nil {
			return fmt.Errorf("%w: chdir %q: %w", constants.ErrSandboxApplyFailed, spec.WorkDir, err)
		}
	}

	return applyAndExec(spec)
}

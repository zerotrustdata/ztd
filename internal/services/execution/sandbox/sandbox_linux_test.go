// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build linux

package sandbox

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	svcfs "github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// TestMain intercepts re-exec invocations carrying HelperArg so the test binary
// itself acts as the Landlock + seccomp-BPF sandbox helper inside unit tests.
func TestMain(m *testing.M) {
	if MaybeRunHelperMain() {
		return
	}
	os.Exit(m.Run())
}

func runSandboxedShell(t *testing.T, profile Profile, script string) (string, string, error) {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	profile.HelperBinary = exe
	profile.HelperPrefixArgs = []string{HelperArg}

	ctx := t.Context()
	rawCmd := exec.CommandContext(ctx, "/bin/sh", "-c", script)
	rawCmd.Dir = profile.WorkspaceDir
	rawCmd.Env = os.Environ()

	var stdout, stderr bytes.Buffer
	rawCmd.Stdout = &stdout
	rawCmd.Stderr = &stderr

	wrapped, cleanup, err := WrapCmd(ctx, rawCmd, profile)
	require.NoError(t, err)
	defer cleanup()

	runErr := wrapped.Run()
	return stdout.String(), stderr.String(), runErr
}

func TestProbeCapabilities_LinuxLandlockAndSeccomp(t *testing.T) {
	caps := ProbeCapabilities()
	assert.Equal(t, "linux", caps.OS)
	assert.True(t, caps.Supported, "Linux 5.13+ kernel should support Landlock LSM")
	assert.GreaterOrEqual(t, caps.LandlockABI, 1)
	assert.True(t, caps.SeccompEnabled)
	assert.True(t, caps.NetworkBlocking)
	t.Logf("Detected kernel sandbox backend: %s (ABI v%d)", caps.Backend, caps.LandlockABI)
}

func TestLinuxSandbox_AllowsInWorkspaceReadWrite(t *testing.T) {
	ws := testutil.TempDir(t)
	profile := DefaultL5Profile(ws)

	stdout, stderr, err := runSandboxedShell(t, profile, "echo zero-trust-ok > ok.txt && cat ok.txt")
	require.NoError(t, err, "stderr=%s", stderr)
	assert.Equal(t, "zero-trust-ok\n", stdout)

	data, err := os.ReadFile(filepath.Join(ws, "ok.txt"))
	require.NoError(t, err)
	assert.Equal(t, "zero-trust-ok\n", string(data))
}

func TestLinuxSandbox_BlocksWorkspaceEscapeWrite(t *testing.T) {
	parent := testutil.TempDir(t)
	ws := filepath.Join(parent, "workspace")
	outside := filepath.Join(parent, "outside")
	require.NoError(t, os.MkdirAll(ws, constants.PermDirPrivate))
	require.NoError(t, os.MkdirAll(outside, constants.PermDirPrivate))

	escapeTarget := filepath.Join(outside, "escaped.txt")
	profile := DefaultL5Profile(ws)

	_, _, err := runSandboxedShell(t, profile, "echo pwned > "+escapeTarget)
	require.Error(t, err, "Landlock LSM must reject writes outside WorkspaceDir")

	_, statErr := os.Stat(escapeTarget)
	assert.True(t, os.IsNotExist(statErr), "escaped file must never be created")
}

func TestLinuxSandbox_BlocksDotZTDSecretTheft(t *testing.T) {
	ctx := t.Context()
	ws := testutil.TempDir(t)
	fileSvc, err := svcfs.NewRuntimeFileService(ws, slog.Default())
	require.NoError(t, err)
	require.NoError(t, fileSvc.CreateRuntimeTree(ctx))
	require.NoError(t, fileSvc.WriteFile(ctx, "vault.key", []byte("TOP_SECRET_MASTER_KEY"), constants.PermFilePrivate))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "readme.txt"), []byte("public-readme"), constants.PermFilePrivate))
	// Plant a symlink pointing into .ztd/vault.key — O_NOFOLLOW must never grant Landlock access to it.
	require.NoError(t, os.Symlink(filepath.Join(ws, constants.RuntimeDirname, "vault.key"), filepath.Join(ws, "leak.link")))

	profile := DefaultL5Profile(ws)

	// Allowed non-.ztd file inside workspace is readable
	out, stderr, err := runSandboxedShell(t, profile, "cat readme.txt")
	require.NoError(t, err, "stderr=%s", stderr)
	assert.Equal(t, "public-readme", out)

	// .ztd/vault.key MUST be kernel-blocked
	theftOut, _, theftErr := runSandboxedShell(t, profile, "cat .ztd/vault.key")
	require.Error(t, theftErr, "Landlock LSM must deny reading .ztd/ secrets")
	assert.NotContains(t, theftOut, "TOP_SECRET_MASTER_KEY")

	// Symlink pointing to .ztd/vault.key MUST also be kernel-blocked
	symOut, _, symErr := runSandboxedShell(t, profile, "cat leak.link")
	require.Error(t, symErr, "Landlock LSM must deny reading .ztd/ secrets via workspace symlink")
	assert.NotContains(t, symOut, "TOP_SECRET_MASTER_KEY")
}

func TestLinuxSandbox_BlocksNetworkExfiltration(t *testing.T) {
	ws := testutil.TempDir(t)
	profile := DefaultL5Profile(ws)
	assert.Equal(t, NetworkNone, profile.Network)

	// Attempt IPv4 socket creation (blocked by seccomp-BPF with EACCES).
	_, stderr, err := runSandboxedShell(t, profile, `python3 -c "import socket; s = socket.socket(socket.AF_INET, socket.SOCK_STREAM); s.connect(('1.1.1.1', 80))"`)
	require.Error(t, err, "seccomp-BPF + Landlock must block outbound IPv4 sockets under NetworkNone")
	assert.Contains(t, stderr, "PermissionError", "kernel must return EACCES/PermissionError on AF_INET socket")
}

func TestLinuxSandbox_BlocksPtraceEscape(t *testing.T) {
	ws := testutil.TempDir(t)
	profile := DefaultL5Profile(ws)

	// Attempt ptrace(PTRACE_TRACEME) (blocked by seccomp-BPF with EPERM).
	script := `python3 -c "import ctypes, errno; libc = ctypes.CDLL('libc.so.6', use_errno=True); r = libc.ptrace(0, 0, 0, 0); err = ctypes.get_errno(); assert r == -1 and err == errno.EPERM, f'got r={r} err={err}'; print('PTRACE_BLOCKED_EPERM')"`
	stdout, stderr, err := runSandboxedShell(t, profile, script)
	require.NoError(t, err, "stderr=%s", stderr)
	assert.Contains(t, stdout, "PTRACE_BLOCKED_EPERM")
}

func TestWorkspaceSnapshot_DiffAndAtomicRollback(t *testing.T) {
	ctx := t.Context()
	root := testutil.TempDir(t)
	ws := filepath.Join(root, "ws")
	outside := filepath.Join(root, "outside.txt")
	require.NoError(t, os.MkdirAll(ws, constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(outside, []byte("outside-untouched"), constants.PermFilePrivate))

	fileSvc, err := svcfs.NewRuntimeFileService(root, slog.Default())
	require.NoError(t, err)
	require.NoError(t, fileSvc.CreateRuntimeTree(ctx))

	require.NoError(t, os.WriteFile(filepath.Join(ws, "keep.txt"), []byte("original"), constants.PermFilePrivate))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "delete-me.txt"), []byte("gone"), constants.PermFilePrivate))

	snap, err := CaptureWorkspaceSnapshot(ctx, fileSvc, ws)
	require.NoError(t, err)
	t.Cleanup(func() { _ = snap.Cleanup(context.Background()) })

	// Mutate workspace: modify one, delete one and plant symlink to outside file, add one.
	require.NoError(t, os.WriteFile(filepath.Join(ws, "keep.txt"), []byte("corrupted"), constants.PermFilePrivate))
	require.NoError(t, os.Remove(filepath.Join(ws, "delete-me.txt")))
	require.NoError(t, os.Symlink(outside, filepath.Join(ws, "delete-me.txt")))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "injected.txt"), []byte("evil"), constants.PermFilePrivate))

	diff, err := snap.DiffContext(ctx)
	require.NoError(t, err)
	assert.NotEqual(t, diff.BeforeSHA256, diff.AfterSHA256)
	assert.Equal(t, []string{"injected.txt"}, diff.Added)
	assert.Equal(t, []string{"keep.txt"}, diff.Modified)
	assert.Equal(t, []string{"delete-me.txt"}, diff.Deleted)

	// Atomic rollback restores bit-identical manifest SHA-256 without overwriting outside symlink target!
	require.NoError(t, snap.Rollback(ctx))
	outsideData, err := os.ReadFile(outside)
	require.NoError(t, err)
	assert.Equal(t, "outside-untouched", string(outsideData), "rollback must never follow planted symlinks outside workspace")

	afterRollback, err := snap.DiffContext(ctx)
	require.NoError(t, err)
	assert.Equal(t, snap.ManifestSHA256(), afterRollback.AfterSHA256)
	assert.Empty(t, afterRollback.Added)
	assert.Empty(t, afterRollback.Modified)
	assert.Empty(t, afterRollback.Deleted)
}

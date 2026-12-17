// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build linux

package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// Linux Landlock ABI constants (linux/landlock.h).
const (
	landlockCreateRulesetVersion = 1 << 0

	landlockRulePathBeneath = 1

	landlockAccessFSExecute    uint64 = 1 << 0
	landlockAccessFSWriteFile  uint64 = 1 << 1
	landlockAccessFSReadFile   uint64 = 1 << 2
	landlockAccessFSReadDir    uint64 = 1 << 3
	landlockAccessFSRemoveDir  uint64 = 1 << 4
	landlockAccessFSRemoveFile uint64 = 1 << 5
	landlockAccessFSMakeChar   uint64 = 1 << 6
	landlockAccessFSMakeDir    uint64 = 1 << 7
	landlockAccessFSMakeReg    uint64 = 1 << 8
	landlockAccessFSMakeSock   uint64 = 1 << 9
	landlockAccessFSMakeFifo   uint64 = 1 << 10
	landlockAccessFSMakeBlock  uint64 = 1 << 11
	landlockAccessFSMakeSym    uint64 = 1 << 12
	landlockAccessFSRefer      uint64 = 1 << 13 // ABI v2
	landlockAccessFSTruncate   uint64 = 1 << 14 // ABI v3

	landlockAccessNetBindTCP    uint64 = 1 << 0 // ABI v4
	landlockAccessNetConnectTCP uint64 = 1 << 1 // ABI v4
)

type landlockRulesetAttr struct {
	HandledAccessFS  uint64
	HandledAccessNet uint64
}

type landlockPathBeneathAttr struct {
	AllowedAccess uint64
	ParentFD      int32
	_             int32
}

// ProbeCapabilities inspects the running Linux kernel for Landlock ABI and seccomp support.
func ProbeCapabilities() Capabilities {
	abi := queryLandlockABI()
	return Capabilities{
		OS:              runtime.GOOS,
		Supported:       abi >= 1,
		LandlockABI:     abi,
		SeccompEnabled:  true,
		NetworkBlocking: true,
		Backend:         fmt.Sprintf("linux-landlock-v%d+seccomp-bpf", abi),
	}
}

func queryLandlockABI() int {
	r1, _, errno := unix.Syscall(
		unix.SYS_LANDLOCK_CREATE_RULESET,
		0,
		0,
		landlockCreateRulesetVersion,
	)
	if errno != 0 {
		return 0
	}
	return int(r1)
}

func wrapPlatformCmd(ctx context.Context, cmd *exec.Cmd, profile Profile) (*exec.Cmd, func(), error) {
	return wrapReexecCmd(ctx, cmd, profile)
}

// applyAndExec applies POSIX rlimits, PR_SET_NO_NEW_PRIVS, Linux Landlock LSM
// filesystem + TCP rules, and a seccomp-BPF syscall/socket filter, then execve's
// the target binary directly (inheriting all kernel restrictions irrevocably).
func applyAndExec(spec helperSpec) error {
	if err := applyRlimits(spec.Profile); err != nil {
		return err
	}

	// PR_SET_NO_NEW_PRIVS is required by both Landlock and unprivileged seccomp-BPF.
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("%w: prctl(PR_SET_NO_NEW_PRIVS): %w", constants.ErrSandboxApplyFailed, err)
	}

	if err := applyLandlock(spec.Profile, spec.TargetPath); err != nil {
		return err
	}

	if err := applySeccompBPF(spec.Profile); err != nil {
		return err
	}

	if err := syscall.Exec(spec.TargetPath, spec.TargetArgs, os.Environ()); err != nil {
		return fmt.Errorf("%w: execve %q: %w", constants.ErrSandboxApplyFailed, spec.TargetPath, err)
	}
	return nil
}

func applyRlimits(p Profile) error {
	if p.MaxCPUSeconds > 0 {
		rl := &unix.Rlimit{Cur: p.MaxCPUSeconds, Max: p.MaxCPUSeconds}
		if err := unix.Setrlimit(unix.RLIMIT_CPU, rl); err != nil {
			return fmt.Errorf("%w: setrlimit CPU: %w", constants.ErrSandboxApplyFailed, err)
		}
	}
	if p.MaxFileBytes > 0 {
		rl := &unix.Rlimit{Cur: p.MaxFileBytes, Max: p.MaxFileBytes}
		if err := unix.Setrlimit(unix.RLIMIT_FSIZE, rl); err != nil {
			return fmt.Errorf("%w: setrlimit FSIZE: %w", constants.ErrSandboxApplyFailed, err)
		}
	}
	if p.MaxOpenFiles > 0 {
		var cur unix.Rlimit
		if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &cur); err == nil {
			target := p.MaxOpenFiles
			if cur.Max > 0 && target > cur.Max {
				target = cur.Max
			}
			_ = unix.Setrlimit(unix.RLIMIT_NOFILE, &unix.Rlimit{Cur: target, Max: target})
		}
	}
	return nil
}

func applyLandlock(p Profile, targetPath string) error {
	abi := queryLandlockABI()
	if abi < 1 {
		return fmt.Errorf("%w: kernel Landlock LSM unavailable", constants.ErrSandboxUnsupported)
	}

	handledFS := landlockAccessFSExecute |
		landlockAccessFSWriteFile |
		landlockAccessFSReadFile |
		landlockAccessFSReadDir |
		landlockAccessFSRemoveDir |
		landlockAccessFSRemoveFile |
		landlockAccessFSMakeChar |
		landlockAccessFSMakeDir |
		landlockAccessFSMakeReg |
		landlockAccessFSMakeSock |
		landlockAccessFSMakeFifo |
		landlockAccessFSMakeBlock |
		landlockAccessFSMakeSym
	if abi >= 2 {
		handledFS |= landlockAccessFSRefer
	}
	if abi >= 3 {
		handledFS |= landlockAccessFSTruncate
	}

	var handledNet uint64
	if abi >= 4 && p.Network == NetworkNone {
		handledNet = landlockAccessNetBindTCP | landlockAccessNetConnectTCP
	}

	attr := landlockRulesetAttr{
		HandledAccessFS:  handledFS,
		HandledAccessNet: handledNet,
	}
	attrSize := uintptr(unsafe.Sizeof(attr))
	if abi < 4 {
		attrSize = unsafe.Sizeof(attr.HandledAccessFS)
	}

	rfd, _, errno := unix.Syscall(
		unix.SYS_LANDLOCK_CREATE_RULESET,
		uintptr(unsafe.Pointer(&attr)),
		attrSize,
		0,
	)
	if errno != 0 {
		return fmt.Errorf("%w: landlock_create_ruleset: %w", constants.ErrSandboxApplyFailed, errno)
	}
	rulesetFD := int(rfd)
	defer func() { _ = unix.Close(rulesetFD) }()

	readOnlyAccess := (landlockAccessFSExecute | landlockAccessFSReadFile | landlockAccessFSReadDir) & handledFS
	readFileOnly := (landlockAccessFSExecute | landlockAccessFSReadFile) & handledFS
	rwFileAccess := (landlockAccessFSReadFile | landlockAccessFSWriteFile | landlockAccessFSTruncate) & handledFS
	rwDirAccess := handledFS &^ (landlockAccessFSMakeChar | landlockAccessFSMakeBlock)

	// Minimal safe OS read-only paths (deliberately omitting /etc/shadow, /etc/sudoers, /root, /home).
	sysRODirs := []string{
		"/usr", "/bin", "/sbin", "/lib", "/lib64", "/lib32",
		"/etc/alternatives", "/etc/ld.so.conf.d", "/etc/ssl", "/etc/ca-certificates",
		"/proc/self",
	}
	for _, dir := range sysRODirs {
		_ = addLandlockPathRule(rulesetFD, dir, readOnlyAccess)
	}

	sysROFiles := []string{
		"/etc/ld.so.cache", "/etc/ld.so.conf", "/etc/passwd", "/etc/group",
		"/etc/nsswitch.conf", "/etc/hosts", "/etc/localtime", "/etc/timezone",
		"/dev/zero", "/dev/urandom", "/dev/random",
	}
	if p.Network != NetworkNone {
		sysROFiles = append(sysROFiles, "/etc/resolv.conf", "/etc/services", "/etc/protocols")
	}
	for _, f := range sysROFiles {
		_ = addLandlockPathRule(rulesetFD, f, readFileOnly)
	}
	// /dev/null and /dev/tty require write access for shell redirections.
	_ = addLandlockPathRule(rulesetFD, "/dev/null", rwFileAccess)
	_ = addLandlockPathRule(rulesetFD, "/dev/tty", rwFileAccess)

	// Allow executing the target binary itself.
	if targetPath != "" {
		_ = addLandlockPathRule(rulesetFD, targetPath, readFileOnly)
	}

	// Extra caller-specified read-only paths.
	for _, ro := range p.ReadOnlyPaths {
		if strings.TrimSpace(ro) == "" {
			continue
		}
		if fi, err := os.Stat(ro); err == nil {
			if fi.IsDir() {
				_ = addLandlockPathRule(rulesetFD, ro, readOnlyAccess)
			} else {
				_ = addLandlockPathRule(rulesetFD, ro, readFileOnly)
			}
		}
	}

	// Allow RW strictly on WorkspaceDir (excluding any DeniedPaths such as .ztd).
	if err := addWorkspaceLandlockRules(rulesetFD, p.WorkspaceDir, p.DeniedPaths, rwDirAccess, rwFileAccess); err != nil {
		return err
	}

	// Extra caller-specified RW scratch dirs.
	for _, rw := range p.ReadWritePaths {
		if strings.TrimSpace(rw) == "" {
			continue
		}
		if err := addLandlockPathRule(rulesetFD, rw, rwDirAccess); err != nil {
			return fmt.Errorf("%w: allow rw path %q: %w", constants.ErrSandboxApplyFailed, rw, err)
		}
	}

	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, uintptr(rulesetFD), 0, 0); errno != 0 {
		return fmt.Errorf("%w: landlock_restrict_self: %w", constants.ErrSandboxApplyFailed, errno)
	}
	return nil
}

func addWorkspaceLandlockRules(rulesetFD int, workspaceDir string, denied []string, rwDirAccess, rwFileAccess uint64) error {
	cleanWS := filepath.Clean(workspaceDir)
	deniedSet := make(map[string]bool, len(denied))
	for _, d := range denied {
		if trimmed := strings.TrimSpace(d); trimmed != "" {
			deniedSet[trimmed] = true
		}
	}

	// Check if any denied directory (e.g. .ztd) exists directly inside WorkspaceDir.
	hasDeniedChild := false
	entries, err := os.ReadDir(cleanWS)
	if err != nil {
		return fmt.Errorf("%w: read workspace dir %q: %w", constants.ErrSandboxApplyFailed, cleanWS, err)
	}
	for _, ent := range entries {
		if deniedSet[ent.Name()] {
			hasDeniedChild = true
			break
		}
	}

	if !hasDeniedChild {
		if err := addLandlockPathRule(rulesetFD, cleanWS, rwDirAccess); err != nil {
			return fmt.Errorf("%w: allow workspace %q: %w", constants.ErrSandboxApplyFailed, cleanWS, err)
		}
		return nil
	}

	// Because Landlock is an allowlist, when .ztd sits inside WorkspaceDir we
	// allow non-denied children explicitly and never grant access to .ztd.
	for _, ent := range entries {
		if deniedSet[ent.Name()] {
			continue
		}
		childPath := filepath.Join(cleanWS, ent.Name())
		if ent.IsDir() {
			_ = addLandlockPathRule(rulesetFD, childPath, rwDirAccess)
		} else {
			_ = addLandlockPathRule(rulesetFD, childPath, rwFileAccess)
		}
	}
	return nil
}

func addLandlockPathRule(rulesetFD int, targetPath string, access uint64) error {
	fd, err := unix.Open(targetPath, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()

	attr := landlockPathBeneathAttr{
		AllowedAccess: access,
		ParentFD:      int32(fd),
	}
	_, _, errno := unix.Syscall6(
		unix.SYS_LANDLOCK_ADD_RULE,
		uintptr(rulesetFD),
		landlockRulePathBeneath,
		uintptr(unsafe.Pointer(&attr)),
		0, 0, 0,
	)
	if errno != 0 {
		return errno
	}
	return nil
}

// applySeccompBPF installs a classic BPF seccomp filter blocking host-escape,
// kernel-module, namespace-escape, and memory-dumping syscalls (T1003.007),
// plus AF_INET/AF_INET6/AF_PACKET sockets when NetworkNone is active.
func applySeccompBPF(p Profile) error {
	var auditArch uint32
	var deniedSyscalls []uint32
	var sysSocket uint32

	switch runtime.GOARCH {
	case "amd64":
		auditArch = 0xc000003e // AUDIT_ARCH_X86_64
		sysSocket = 41
		deniedSyscalls = []uint32{
			101, // ptrace
			155, // pivot_root
			161, // chroot
			165, // mount
			166, // umount2
			169, // reboot
			175, // init_module
			246, // kexec_load
			272, // unshare
			308, // setns
			310, // process_vm_readv
			311, // process_vm_writev
			313, // finit_module
			321, // bpf
		}
	case "arm64":
		auditArch = 0xc00000b7 // AUDIT_ARCH_AARCH64
		sysSocket = 198
		deniedSyscalls = []uint32{
			117, // ptrace
			41,  // pivot_root
			51,  // chroot
			40,  // mount
			39,  // umount2
			142, // reboot
			105, // init_module
			104, // kexec_load
			97,  // unshare
			268, // setns
			270, // process_vm_readv
			271, // process_vm_writev
			273, // finit_module
			280, // bpf
		}
	default:
		return nil
	}

	const (
		seccompRetKillProcess = 0x80000000
		seccompRetErrno       = 0x00050000
		seccompRetAllow       = 0x7fff0000
		offsetArch            = 4
		offsetNR              = 0
		offsetArg0            = 16
	)

	retEPERM := uint32(seccompRetErrno | uint32(unix.EPERM))
	retEACCES := uint32(seccompRetErrno | uint32(unix.EACCES))

	var prog []unix.SockFilter
	emit := func(code uint16, jt, jf uint8, k uint32) {
		prog = append(prog, unix.SockFilter{Code: code, Jt: jt, Jf: jf, K: k})
	}

	// 1. Validate seccomp_data.arch == auditArch (fail closed with KILL_PROCESS).
	emit(unix.BPF_LD|unix.BPF_W|unix.BPF_ABS, 0, 0, offsetArch)
	emit(unix.BPF_JMP|unix.BPF_JEQ|unix.BPF_K, 1, 0, auditArch)
	emit(unix.BPF_RET|unix.BPF_K, 0, 0, seccompRetKillProcess)

	// 2. Load syscall number (seccomp_data.nr).
	emit(unix.BPF_LD|unix.BPF_W|unix.BPF_ABS, 0, 0, offsetNR)

	// 3. Block dangerous host-escape / memory-dump syscalls with EPERM.
	for _, nr := range deniedSyscalls {
		emit(unix.BPF_JMP|unix.BPF_JEQ|unix.BPF_K, 0, 1, nr)
		emit(unix.BPF_RET|unix.BPF_K, 0, 0, retEPERM)
	}

	// 4. Under NetworkNone, deny IPv4, IPv6, and raw packet sockets with EACCES.
	if p.Network == NetworkNone {
		emit(unix.BPF_JMP|unix.BPF_JEQ|unix.BPF_K, 0, 7, sysSocket)
		emit(unix.BPF_LD|unix.BPF_W|unix.BPF_ABS, 0, 0, offsetArg0)
		emit(unix.BPF_JMP|unix.BPF_JEQ|unix.BPF_K, 0, 1, unix.AF_INET)
		emit(unix.BPF_RET|unix.BPF_K, 0, 0, retEACCES)
		emit(unix.BPF_JMP|unix.BPF_JEQ|unix.BPF_K, 0, 1, unix.AF_INET6)
		emit(unix.BPF_RET|unix.BPF_K, 0, 0, retEACCES)
		emit(unix.BPF_JMP|unix.BPF_JEQ|unix.BPF_K, 0, 1, unix.AF_PACKET)
		emit(unix.BPF_RET|unix.BPF_K, 0, 0, retEACCES)
	}

	// 5. Default allow (all filesystem & TCP restrictions remain enforced by Landlock LSM).
	emit(unix.BPF_RET|unix.BPF_K, 0, 0, seccompRetAllow)

	fprog := unix.SockFprog{
		Len:    uint16(len(prog)),
		Filter: &prog[0],
	}
	if err := unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER, uintptr(unsafe.Pointer(&fprog)), 0, 0); err != nil {
		return fmt.Errorf("%w: prctl(PR_SET_SECCOMP): %w", constants.ErrSandboxApplyFailed, err)
	}
	return nil
}

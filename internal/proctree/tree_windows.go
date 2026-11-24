// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build windows

package proctree

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/zerotrustdata/ztd/internal/constants"
)

var procNtResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// Tree is the Job Object holding the root process and every process it
// starts. The job kills its processes when its last handle closes, so an
// owner that exits without stopping the tree never leaves a process from it.
type Tree struct {
	mu  sync.Mutex
	job windows.Handle
	pid uint32
}

// The root starts suspended so it cannot start a child before it is in its
// job, and in its own console process group so CTRL_BREAK reaches only it.
func sysProcAttr(opts Options, _ bool) *syscall.SysProcAttr {
	attr := &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED | windows.CREATE_NEW_PROCESS_GROUP}
	if opts.HideWindow {
		attr.HideWindow = true
		attr.CreationFlags |= windows.CREATE_NO_WINDOW
	}
	return attr
}

func attach(cmd *exec.Cmd) (*Tree, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create job object: %w", err)
	}
	if err := setJobLimits(job, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE); err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("configure job object: %w", err)
	}
	pid := uint32(cmd.Process.Pid)
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME, false, pid)
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("open process %d: %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(process) }()
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("assign process %d to job: %w", pid, err)
	}
	if status, _, _ := procNtResumeProcess.Call(uintptr(process)); status != 0 {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("resume process %d: %w", pid, windows.NTStatus(status))
	}
	return &Tree{job: job, pid: pid}, nil
}

func setJobLimits(job windows.Handle, flags uint32) error {
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: flags},
	}
	_, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	return err
}

// Terminate sends CTRL_BREAK, which Go programs receive as an interrupt, to
// the root's process group. A process without a console cannot receive it, so
// it is best effort: callers follow it with Kill after a grace period.
func (t *Tree) Terminate() error {
	if t.Exists() {
		_ = windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, t.pid)
	}
	return nil
}

// Kill terminates every process in the job.
func (t *Tree) Kill() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.job == 0 || !t.existsLocked() {
		return nil
	}
	if err := windows.TerminateJobObject(t.job, 1); err != nil {
		return fmt.Errorf("proctree: terminate job of process %d: %w: %w", t.pid, constants.ErrProcessStopFailed, err)
	}
	return nil
}

// jobBasicAccounting is JOBOBJECT_BASIC_ACCOUNTING_INFORMATION.
type jobBasicAccounting struct {
	TotalUserTime, TotalKernelTime                     int64
	ThisPeriodTotalUserTime, ThisPeriodTotalKernelTime int64
	TotalPageFaultCount, TotalProcesses                uint32
	ActiveProcesses, TotalTerminatedProcesses          uint32
}

// Exists reports whether any process in the job is still running. After
// Close or Release the tree is no longer tracked and Exists is false.
func (t *Tree) Exists() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.existsLocked()
}

func (t *Tree) existsLocked() bool {
	if t.job == 0 {
		return false
	}
	var info jobBasicAccounting
	if err := windows.QueryInformationJobObject(t.job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); err != nil {
		return true
	}
	return info.ActiveProcesses > 0
}

// Close releases the job handle, which kills every process still in the job.
// It is idempotent.
func (t *Tree) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closeLocked()
}

// Release stops owning the tree without killing it: the job's kill-on-close
// limit is cleared before its handle is released, so processes still in it
// keep running. It is idempotent.
func (t *Tree) Release() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.job == 0 {
		return nil
	}
	if err := setJobLimits(t.job, 0); err != nil {
		return fmt.Errorf("proctree: release job of process %d: %w: %w", t.pid, constants.ErrProcessStopFailed, err)
	}
	return t.closeLocked()
}

func (t *Tree) closeLocked() error {
	if t.job == 0 {
		return nil
	}
	job := t.job
	t.job = 0
	if err := windows.CloseHandle(job); err != nil {
		return fmt.Errorf("proctree: close job of process %d: %w: %w", t.pid, constants.ErrProcessStopFailed, err)
	}
	return nil
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build unix

package proctree

import (
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// Tree is the process group the root process leads. Signals reach every
// process still in the group, even after the root has exited and been reaped.
// After Close or Release the Tree no longer owns the group: it signals nothing
// and reports no processes, so a recycled group ID is never touched.
type Tree struct {
	mu       sync.Mutex
	pgid     int
	released bool
}

func sysProcAttr(_ Options, parentDeath bool) *syscall.SysProcAttr {
	attr := &syscall.SysProcAttr{Setpgid: true}
	if parentDeath {
		setParentDeathSignal(attr)
	}
	return attr
}

func attach(cmd *exec.Cmd) (*Tree, error) {
	return &Tree{pgid: cmd.Process.Pid}, nil
}

// Terminate sends SIGTERM to the group.
func (t *Tree) Terminate() error { return t.signal(syscall.SIGTERM) }

// Kill sends SIGKILL to the group.
func (t *Tree) Kill() error { return t.signal(syscall.SIGKILL) }

func (t *Tree) signal(sig syscall.Signal) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.released {
		return nil
	}
	if err := syscall.Kill(-t.pgid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("proctree: signal group %d: %w: %w", t.pgid, constants.ErrProcessStopFailed, err)
	}
	return nil
}

// Exists reports whether any process, including an unreaped root, is still in
// the group.
func (t *Tree) Exists() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.released {
		return false
	}
	err := syscall.Kill(-t.pgid, 0)
	return err == nil || !errors.Is(err, syscall.ESRCH)
}

// Close stops owning the group. A process group holds no handle, so nothing
// is freed and no process is signalled.
func (t *Tree) Close() error { return t.release() }

// Release stops owning the tree without killing it.
func (t *Tree) Release() error { return t.release() }

func (t *Tree) release() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.released = true
	return nil
}

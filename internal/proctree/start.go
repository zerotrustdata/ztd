// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build unix || windows

package proctree

import (
	"fmt"
	"os/exec"
	"runtime"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// Start starts cmd as the root of a new contained tree. Start owns
// cmd.SysProcAttr, which must be nil. A cmd.Start error is returned wrapped,
// so errors.Is still matches it. When containment fails, the started process is
// killed and reaped before the error is returned. The caller waits for cmd as
// usual and releases the tree with Close or Release.
func Start(cmd *exec.Cmd, opts Options) (*Tree, error) {
	return start(cmd, opts, false)
}

// StartLocked starts cmd like Start, and on Linux also delivers SIGKILL to
// the root when its owner dies (Pdeathsig). Pdeathsig fires when the thread
// that started the child exits, so StartLocked starts and waits for cmd from
// one goroutine that holds its OS thread for the child's whole life. The
// returned channel receives cmd.Wait's result once. The caller must not call
// cmd.Wait itself. Elsewhere the owner-death guarantee is the Windows job
// alone; macOS has none.
func StartLocked(cmd *exec.Cmd, opts Options) (*Tree, <-chan error, error) {
	type started struct {
		tree *Tree
		err  error
	}
	startedCh := make(chan started, 1)
	waitCh := make(chan error, 1)
	go func() {
		// Never unlocked: the thread must outlive the child, and exits with
		// this goroutine only after the child is reaped.
		runtime.LockOSThread()
		tree, err := start(cmd, opts, true)
		startedCh <- started{tree: tree, err: err}
		if err != nil {
			return
		}
		waitCh <- cmd.Wait()
	}()
	s := <-startedCh
	if s.err != nil {
		return nil, nil, s.err
	}
	return s.tree, waitCh, nil
}

func start(cmd *exec.Cmd, opts Options, parentDeath bool) (*Tree, error) {
	if cmd == nil {
		return nil, fmt.Errorf("proctree: start: nil command: %w", constants.ErrProcessStartFailed)
	}
	if cmd.SysProcAttr != nil {
		return nil, fmt.Errorf("proctree: start: SysProcAttr is owned by proctree: %w", constants.ErrProcessStartFailed)
	}
	cmd.SysProcAttr = sysProcAttr(opts, parentDeath)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("proctree: start: %w", err)
	}
	tree, err := attach(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("proctree: contain process %d: %w: %w", cmd.Process.Pid, constants.ErrProcessStartFailed, err)
	}
	return tree, nil
}

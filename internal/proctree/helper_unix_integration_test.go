// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration && unix

package proctree_test

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/zerotrustdata/ztd/internal/proctree"
)

func runPlatformHelper(mode string, args []string) int {
	switch mode {
	case helperTrapTerm:
		dir := args[0]
		terminated := make(chan os.Signal, 1)
		signal.Notify(terminated, syscall.SIGTERM)
		if err := os.WriteFile(filepath.Join(dir, readyFile), nil, 0o600); err != nil {
			return 1
		}
		select {
		case <-terminated:
			if err := os.WriteFile(filepath.Join(dir, terminatedFile), nil, 0o600); err != nil {
				return 1
			}
			return 0
		case <-time.After(helperLifetime):
			return 1
		}
	case helperOwner:
		dir := args[0]
		child, err := helperCmd(helperSleep)
		if err != nil {
			return 1
		}
		if _, _, err := proctree.StartLocked(child, proctree.Options{}); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if err := writePID(dir, rootPIDFile, child.Process.Pid); err != nil {
			return 1
		}
		time.Sleep(helperLifetime)
		return 0
	}
	return 2
}

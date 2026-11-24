// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build !unix && !windows

package proctree

import (
	"fmt"
	"os/exec"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// Tree is unsupported on this platform: Start refuses rather than run a child
// that could not be contained.
type Tree struct{}

// Start returns constants.ErrUnsupportedPlatform.
func Start(*exec.Cmd, Options) (*Tree, error) {
	return nil, fmt.Errorf("proctree: start: %w", constants.ErrUnsupportedPlatform)
}

// StartLocked returns constants.ErrUnsupportedPlatform.
func StartLocked(*exec.Cmd, Options) (*Tree, <-chan error, error) {
	return nil, nil, fmt.Errorf("proctree: start: %w", constants.ErrUnsupportedPlatform)
}

// Terminate returns constants.ErrUnsupportedPlatform.
func (*Tree) Terminate() error { return constants.ErrUnsupportedPlatform }

// Kill returns constants.ErrUnsupportedPlatform.
func (*Tree) Kill() error { return constants.ErrUnsupportedPlatform }

// Exists is always false.
func (*Tree) Exists() bool { return false }

// Close does nothing.
func (*Tree) Close() error { return nil }

// Release does nothing.
func (*Tree) Release() error { return nil }

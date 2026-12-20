// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package mcp

import "syscall"

func setStatfsBsize(stat *syscall.Statfs_t, bsize uint32) {
	stat.Bsize = bsize
}

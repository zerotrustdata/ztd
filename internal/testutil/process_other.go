// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !unix && !windows

package testutil

// ProcessAlive cannot observe processes on this platform; it reports none.
func ProcessAlive(int) bool { return false }

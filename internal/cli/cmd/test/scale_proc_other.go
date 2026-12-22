// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !windows

package testcmd

// readScaleProcStats has no portable process accounting outside Linux and Windows;
// the scale run records Gateway database sizes only on these platforms.
func readScaleProcStats(int) (scaleProcStats, bool) {
	return scaleProcStats{}, false
}

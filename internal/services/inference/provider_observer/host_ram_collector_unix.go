// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !windows && !darwin

package provider_observer

func newPlatformHostRAMCollector() HardwareCollector {
	return NewProcMeminfoCollector()
}

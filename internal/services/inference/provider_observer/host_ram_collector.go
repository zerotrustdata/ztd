// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package provider_observer

// NewHostRAMCollector returns the platform host RAM collector.
func NewHostRAMCollector() HardwareCollector {
	return newPlatformHostRAMCollector()
}

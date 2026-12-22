// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !windows
// +build !windows

package auth

import (
	"fmt"
	"log/slog"
)

// getWindowsMachineID is a stub for non-Windows platforms
// This should never be called on non-Windows platforms
func getWindowsMachineID(logger *slog.Logger) (string, error) {
	return "", fmt.Errorf("windows machine ID not available on this platform")
}

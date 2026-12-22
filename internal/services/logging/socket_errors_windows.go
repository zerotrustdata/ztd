// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package logging

import (
	"errors"

	"golang.org/x/sys/windows"
)

func isPlatformConnectionRefused(err error) bool {
	return errors.Is(err, windows.WSAECONNREFUSED)
}

func isPlatformConnectionReset(err error) bool {
	return errors.Is(err, windows.WSAECONNRESET) || errors.Is(err, windows.WSAECONNABORTED)
}

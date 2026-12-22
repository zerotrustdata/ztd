// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin && !windows

package keystore

import "io"

// ReaderIsTerminal is false on platforms without a console check, so a new
// master key is not printed and is not stored unless the caller accepts an
// unrecoverable runtime.
func ReaderIsTerminal(io.Reader) bool { return false }

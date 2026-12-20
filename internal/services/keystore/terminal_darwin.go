// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package keystore

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func fdIsTerminal(fd uintptr) bool {
	_, err := unix.IoctlGetTermios(int(fd), unix.TIOCGETA)
	return err == nil
}

// ReaderIsTerminal reports whether in is an open terminal. Pipes, files, and
// in-memory readers are not terminals, so a recovery key is never written there.
func ReaderIsTerminal(in io.Reader) bool {
	f, ok := in.(*os.File)
	if !ok || f == nil {
		return false
	}
	return fdIsTerminal(f.Fd())
}

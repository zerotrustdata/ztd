//go:build !unix

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package fs

func runtimeDirRepairHint(runtimeDir string) string {
	return "ensure the runtime directory is owned by the current user: " + runtimeDir
}

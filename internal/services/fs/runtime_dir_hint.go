// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package fs

// runtimeWriteFailureHint suggests a repair for a failed write under .ztd/.
func runtimeWriteFailureHint(dir string) string {
	if hint := runtimeDirRepairHint(dir); hint != "" {
		return hint
	}
	return "check .ztd ownership and permissions"
}

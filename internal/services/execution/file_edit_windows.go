// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build windows
// +build windows

package execution

import (
	"os"

	"github.com/zerotrustdata/ztd/internal/models"
)

// collectFileOwnership is a no-op on Windows (ownership handled differently)
func (fes *FileEditService) collectFileOwnership(fileInfo os.FileInfo, stats *models.FileStats) error {
	// Windows file ownership is handled via ACLs, not UID/GID
	// For now, leave ownership fields nil
	return nil
}

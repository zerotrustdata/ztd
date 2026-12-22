// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"fmt"
	"runtime"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// unsupportedPlatformError reports that a tool's OS data source is absent, so
// callers get a typed failure instead of an empty success.
func unsupportedPlatformError(tool, requirement string) error {
	return fmt.Errorf("%s: %w: requires %s (host is %s)", tool, constants.ErrMCPToolUnsupportedPlatform, requirement, runtime.GOOS)
}

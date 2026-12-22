//go:build !linux && !windows && !darwin

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package operatordeploy

import (
	"fmt"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// DiscoverLocalOperators fails closed on unsupported platforms.
func DiscoverLocalOperators() ([]LocalOperatorProcess, error) {
	return nil, fmt.Errorf("operator stop: discover local Operators: %w", constants.ErrUnsupportedPlatform)
}

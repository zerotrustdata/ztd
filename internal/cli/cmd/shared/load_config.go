// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package shared

import (
	"fmt"

	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
)

// ConfigLoad is the underlying config loader function. It is a package-level
// variable so tests can swap it for a mock that returns a controlled error.
var ConfigLoad = config.Load

// LoadConfig wraps ConfigLoad with the standard ErrConfigLoadFailed error
// wrapping. It is used by CLI commands that need a *config.Config.
//
// The signature accepts a projectRoot string (matching config.Load) so it
// can also be passed as the default configLoader in injectable command
// constructors.
func LoadConfig(projectRoot string) (*config.Config, error) {
	cfg, err := ConfigLoad(projectRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrConfigLoadFailed, err)
	}
	return cfg, nil
}

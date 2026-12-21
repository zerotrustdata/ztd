// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !llamaengine

package engine

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func runServe(*cobra.Command, serveOptions) error {
	return fmt.Errorf("engine serve: %w: this cross-compiled binary was built with ZTD_ENGINE=0; build natively with make build", constants.ErrInferenceEngineNotBuilt)
}

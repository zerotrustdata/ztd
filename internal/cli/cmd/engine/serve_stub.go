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
	return fmt.Errorf("engine serve: %w: this binary was built without llama.cpp; build with make engine-build", constants.ErrInferenceEngineNotBuilt)
}

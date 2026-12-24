// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !llamaengine

package inference

import (
	"context"
	"fmt"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// engineBuilt reports whether the in-process llama.cpp engine is linked into
// this binary.
const engineBuilt = false

// defaultEngineModelLoader fails closed when the binary was built without
// -tags llamaengine (e.g. ZTD_ENGINE=0 or cross-compiled binaries).
func defaultEngineModelLoader(context.Context, engineLoadParams) (engineModel, error) {
	return nil, fmt.Errorf("engine_backend: %w", constants.ErrInferenceEngineNotBuilt)
}

func defaultEngineDeviceMemory(string) (uint64, uint64, bool) {
	return 0, 0, false
}

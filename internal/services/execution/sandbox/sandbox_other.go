// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build (!linux || android) && !darwin

package sandbox

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// ProbeCapabilities reports sandbox support on non-Linux/non-Darwin targets.
func ProbeCapabilities() Capabilities {
	return Capabilities{
		OS:        runtime.GOOS,
		Supported: false,
		Backend:   "unsupported",
	}
}

func wrapPlatformCmd(_ context.Context, _ *exec.Cmd, _ Profile) (*exec.Cmd, func(), error) {
	return nil, nil, fmt.Errorf("%w: %s", constants.ErrSandboxUnsupported, runtime.GOOS)
}

func applyAndExec(helperSpec) error {
	return fmt.Errorf("%w: %s", constants.ErrSandboxUnsupported, runtime.GOOS)
}

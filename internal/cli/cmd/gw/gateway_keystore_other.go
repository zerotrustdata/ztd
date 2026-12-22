// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package gw

import (
	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// Native Keychain and DPAPI access stay with the executing runtime.
func prepareGatewayKeystore(_ *cobra.Command, _ fs.RuntimeFileService) error { return nil }

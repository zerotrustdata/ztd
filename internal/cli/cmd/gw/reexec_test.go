// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build !integration

package gw

import (
	"os"
	"testing"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest/reexec"
)

func TestMain(m *testing.M) {
	reexec.IfRequested()
	os.Exit(m.Run())
}

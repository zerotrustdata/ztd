// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package platform

import (
	"os"
	"testing"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest/reexec"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest/reexec/serve"
)

func TestMain(m *testing.M) {
	serve.IfRequested()
	reexec.IfRequested()
	os.Exit(m.Run())
}

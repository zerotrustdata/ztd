// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gw

import (
	"testing"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

func withServeReExec(t *testing.T, fileSvc fs.RuntimeFileService) {
	t.Helper()
	t.Setenv(string(constants.EnvVar.TestReexec), "serve")
	t.Cleanup(func() {
		reapRemainingChild(t, fileSvc)
	})
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration && linux

package inference

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/testutil"
)

// TestLlamaCppServer_OwnerCrashTakesTheRouterWithIt kills the process that supervises the router:
// the router PID exits through its parent-death signal. Worker survival is not asserted: workers are the router's children, not the owner's.
func TestLlamaCppServer_OwnerCrashTakesTheRouterWithIt(t *testing.T) {
	record := runKilledLlamaCppServerOwner(t)
	require.NotEmpty(t, record.Workers, "the owner's request started a model worker")
	testutil.RequireProcessesGone(t, record.PID)
}

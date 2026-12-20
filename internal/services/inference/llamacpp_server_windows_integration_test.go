// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration && windows

package inference

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/testutil"
)

// TestLlamaCppServer_OwnerCrashTakesTheWholeTreeWithIt kills the process that supervises the router:
// closing the Job Object takes the router and its model worker.
func TestLlamaCppServer_OwnerCrashTakesTheWholeTreeWithIt(t *testing.T) {
	record := runKilledLlamaCppServerOwner(t)
	require.NotEmpty(t, record.Workers, "the owner's request started a model worker")
	testutil.RequireProcessesGone(t, append([]int{record.PID}, record.Workers...)...)
}

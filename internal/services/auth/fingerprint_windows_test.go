// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build windows
// +build windows

package auth

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestGetWindowsMachineID(t *testing.T) {
	t.Parallel()
	logger := testutil.NewTestLogger()

	t.Run("reads MachineGuid from registry", func(t *testing.T) {
		t.Parallel()
		machineID, err := getWindowsMachineID(logger)
		require.NoError(t, err)
		require.NotEmpty(t, machineID)

		// MachineGuid should be a UUID without braces or dashes
		// After cleaning, it should be 32 hex characters
		require.Len(t, machineID, 32, "MachineID should be 32 hex characters after cleaning")
	})

	t.Run("machine ID does not contain braces or dashes", func(t *testing.T) {
		t.Parallel()
		machineID, err := getWindowsMachineID(logger)
		require.NoError(t, err)

		require.NotContains(t, machineID, "{", "MachineID should not contain braces")
		require.NotContains(t, machineID, "}", "MachineID should not contain braces")
		require.NotContains(t, machineID, "-", "MachineID should not contain dashes")
	})
}

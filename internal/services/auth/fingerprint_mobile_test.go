// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestResolveMachineID_AndroidRequiresExplicitDeviceID(t *testing.T) {
	logger := testutil.NewTestLogger()

	_, err := resolveMachineID(logger, string(constants.PlatformAndroid), "")
	require.ErrorIs(t, err, constants.ErrMobileDeviceIDRequired)

	_, err = resolveMachineID(logger, string(constants.PlatformAndroid), "   ")
	require.ErrorIs(t, err, constants.ErrMobileDeviceIDRequired)

	got, err := resolveMachineID(logger, string(constants.PlatformAndroid), "android-device-abc123")
	require.NoError(t, err)
	assert.Equal(t, "android-device-abc123", got)
}

func TestGenerateOperatorFingerprint_DistinctDeviceIDsPreventCollision(t *testing.T) {
	logger := testutil.NewTestLogger()

	fpA, err := GenerateOperatorFingerprint(logger, FingerprintOptions{
		LocalDir: "/data/user/0/ai.ztd.operator/files/workspace",
		Account:  "u0_a123",
		Port:     constants.Ports.OperatorHttps,
		DeviceID: "device-pixel-a",
		Hostname: "localhost",
	})
	require.NoError(t, err)

	fpB, err := GenerateOperatorFingerprint(logger, FingerprintOptions{
		LocalDir: "/data/user/0/ai.ztd.operator/files/workspace",
		Account:  "u0_a123",
		Port:     constants.Ports.OperatorHttps,
		DeviceID: "device-pixel-b",
		Hostname: "localhost",
	})
	require.NoError(t, err)

	assert.NotEqual(t, fpA.Fingerprint, fpB.Fingerprint)
	assert.Equal(t, "device-pixel-a", fpA.MachineID)
	assert.Equal(t, "device-pixel-b", fpB.MachineID)
}

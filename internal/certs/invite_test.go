// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package certs

import (
	"crypto/sha256"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestOperatorInviteRoundTrip(t *testing.T) {
	var fp [sha256.Size]byte
	var sec [constants.DeviceLinkKeySecretBytes]byte
	for i := range fp {
		fp[i] = byte(i + 1)
	}
	for i := range sec {
		sec[i] = byte(0xA0 + i)
	}
	linkKey := FormatDeviceLinkKey(fp, sec)

	tok, err := FormatOperatorInvite(OperatorInvite{
		Endpoint:     "enroll.opendevops.ai",
		Port:         8443,
		LinkKey:      linkKey,
		Capabilities: constants.OperatorCapabilities{constants.OperatorCapabilityInference},
	})
	require.NoError(t, err)
	assert.Greater(t, len(tok), len(OperatorInviteTokenPrefix))

	parsed, err := ParseOperatorInvite(tok)
	require.NoError(t, err)
	assert.Equal(t, 1, parsed.Version)
	assert.Equal(t, "enroll.opendevops.ai", parsed.Endpoint)
	assert.Equal(t, 8443, parsed.Port)
	assert.Equal(t, linkKey, parsed.LinkKey)
	assert.Equal(t, constants.OperatorCapabilities{constants.OperatorCapabilityInference}, parsed.Capabilities)
}

func TestOperatorInviteRejectsInvalidInputs(t *testing.T) {
	_, err := ParseOperatorInvite("")
	require.ErrorIs(t, err, constants.ErrInviteTokenInvalid)

	_, err = ParseOperatorInvite("not_an_invite")
	require.ErrorIs(t, err, constants.ErrInviteTokenInvalid)

	_, err = FormatOperatorInvite(OperatorInvite{
		Endpoint: "https://enroll.opendevops.ai/bad",
		LinkKey:  "ztd_dlk_bad",
	})
	require.ErrorIs(t, err, constants.ErrInviteTokenInvalid)
}

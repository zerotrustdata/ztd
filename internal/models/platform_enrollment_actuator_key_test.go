// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package models

import (
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
)

func TestDecodeActuatorPublicKey_AcceptsExactlyOneMLDSA65Key(t *testing.T) {
	priv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	pub := priv.PublicKey()

	got, err := DecodeActuatorPublicKey(pqcrypto.EncodePublicKeyHex(pub))
	require.NoError(t, err)
	assert.True(t, pub.Equal(got))
}

func TestDecodeActuatorPublicKey_RejectsBadHexAndWrongLength(t *testing.T) {
	priv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	valid := pqcrypto.EncodePublicKeyHex(priv.PublicKey())
	tests := []struct {
		name string
		key  string
	}{
		{name: "empty", key: ""},
		{name: "non-hex characters", key: "zz" + valid[2:]},
		{name: "odd hex length", key: valid[:len(valid)-1]},
		{name: "one byte short", key: valid[:len(valid)-2]},
		{name: "one byte long", key: valid + "00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := DecodeActuatorPublicKey(tt.key)
			assert.ErrorIs(t, err, constants.ErrOperatorActuatorKeyInvalid)
		})
	}
}

func TestPlatformOperatorCSRPayload_ActuatorKeyUsesPresentedKey(t *testing.T) {
	priv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	pub := priv.PublicKey()

	payload := &PlatformOperatorCSRPayload{ActuatorPublicKey: pqcrypto.EncodePublicKeyHex(pub)}
	got, err := payload.ActuatorKey()
	require.NoError(t, err)
	assert.True(t, pub.Equal(got))

	missing := &PlatformOperatorCSRPayload{}
	_, err = missing.ActuatorKey()
	assert.ErrorIs(t, err, constants.ErrOperatorActuatorKeyInvalid)
}

func TestPlatformOperatorCSRPayload_AuditorKeyUsesPresentedKey(t *testing.T) {
	priv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	pub := priv.PublicKey()

	keyHex := pqcrypto.EncodePublicKeyHex(pub)
	payload := &PlatformOperatorCSRPayload{AuditorPublicKey: keyHex, AuditorKeyID: pqcrypto.KeyID(pub)}
	got, err := payload.AuditorKey()
	require.NoError(t, err)
	assert.True(t, pub.Equal(got))

	missing := &PlatformOperatorCSRPayload{}
	_, err = missing.AuditorKey()
	require.ErrorIs(t, err, constants.ErrOperatorAuditorKeyInvalid)

	payload.AuditorKeyID = hex.EncodeToString(make([]byte, 32))
	_, err = payload.AuditorKey()
	require.ErrorIs(t, err, constants.ErrOperatorAuditorKeyInvalid)
}

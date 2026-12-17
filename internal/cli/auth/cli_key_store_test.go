// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package auth

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
)

func TestCLIKeyStore_DirectKeyringNeverWritesCLIKeyFile(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)
	priv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)

	require.NoError(t, StoreCLIKey(context.Background(), fileSvc, cfg, priv, time.Now().Add(time.Hour)))

	legacyExists, err := fileSvc.FileExists(context.Background(), constants.CliKeyFilename)
	require.NoError(t, err)
	assert.False(t, legacyExists, ".ztd/cli.key must never be created")

	sealedExists, err := fileSvc.FileExists(context.Background(), constants.SealedCLIKeyRelPath)
	require.NoError(t, err)
	assert.False(t, sealedExists, "direct OS keyring backend must not write a sealed file on disk")

	signer, err := LoadCLISigner(context.Background(), fileSvc, cfg)
	require.NoError(t, err)
	pub, ok := pqcrypto.IsMLDSA65PublicKey(signer.Public())
	require.True(t, ok)
	assert.True(t, pub.Equal(priv.PublicKey()))

	require.NoError(t, DeleteCLIKey(context.Background(), fileSvc, cfg))
	_, err = LoadCLISigner(context.Background(), fileSvc, cfg)
	require.ErrorIs(t, err, constants.ErrCLIKeyNotFound)
}

func TestCLIKeyStore_PersistFallbackUsesIsolatedIdentityKeystore(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)
	// Clear CLISeedKeyring so the explicit persistent sealed fallback path runs.
	cfg.CLISeedKeyring = nil
	cfg.PersistCLIKey = true

	priv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	require.NoError(t, StoreCLIKey(context.Background(), fileSvc, cfg, priv, time.Now().Add(time.Hour)))

	legacyExists, err := fileSvc.FileExists(context.Background(), constants.CliKeyFilename)
	require.NoError(t, err)
	assert.False(t, legacyExists, "persistent fallback must never write .ztd/cli.key")

	sealedExists, err := fileSvc.FileExists(context.Background(), constants.SealedCLIKeyRelPath)
	require.NoError(t, err)
	assert.True(t, sealedExists, "persistent fallback seals to .ztd/secrets/.cli_identity.sealed")

	// Replacing the Gateway runtime master keyring must NOT affect the CLI key.
	cfg.Keyring = keystoretest.NewMemoryKeyring()
	require.NoError(t, cfg.Keyring.StoreMasterKey(bytes.Repeat([]byte{0x22}, 32)))
	signer, err := LoadCLISigner(context.Background(), fileSvc, cfg)
	require.NoError(t, err)
	pub, ok := pqcrypto.IsMLDSA65PublicKey(signer.Public())
	require.True(t, ok)
	assert.True(t, pub.Equal(priv.PublicKey()))

	// Replacing the isolated IdentityKeyring MUST fail closed.
	cfg.IdentityKeyring = keystoretest.NewMemoryKeyring()
	require.NoError(t, cfg.IdentityKeyring.StoreMasterKey(bytes.Repeat([]byte{0x77}, 32)))
	_, err = LoadCLISigner(context.Background(), fileSvc, cfg)
	require.ErrorIs(t, err, constants.ErrIdentityFileUnseal)
}

func TestCLIKeyStore_LegacyCLIKeyFileFailsClosedAndClearRemovesIt(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)
	writeCompleteIdentity(t, fileSvc, cfg)

	// Plant a legacy .ztd/cli.key file.
	require.NoError(t, fileSvc.WriteFile(context.Background(), constants.CliKeyFilename, []byte("legacy-key"), constants.PermFilePrivate))

	store := NewCredentialStore(fileSvc, cfg)
	_, err := store.Inspect(context.Background())
	require.ErrorIs(t, err, constants.ErrLegacyCLIKeyFilePresent)

	// Logout / Clear cleans up the legacy file cleanly.
	require.NoError(t, store.Clear(context.Background()))
	exists, err := fileSvc.FileExists(context.Background(), constants.CliKeyFilename)
	require.NoError(t, err)
	assert.False(t, exists)
}

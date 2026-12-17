// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build linux

package keystore

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestIdentityKeystore_IsolatedFromRuntimeMasterKey(t *testing.T) {
	fileSvc, _ := setupTestFileService(t)
	dial := memoryAgentDialer(t, newEd25519(t))

	// Initialize the Gateway runtime keystore and seal a Gateway secret.
	runtimeKR := newSSHAgentKeyring(fileSvc, dial)
	runtimeKS, err := Open(fileSvc, testutil.NewTestLogger(), Options{Keyring: runtimeKR})
	require.NoError(t, err)
	require.NoError(t, runtimeKS.EncryptSecret(constants.SecretsFileVaultKey, "gateway-vault-key"))

	// Open the isolated client-identity keystore on the same runtime tree.
	// It must NOT fail with ErrKeyStoreOrphanedSecrets despite vault_key existing,
	// and it must generate a distinct 32-byte sealing key in .identity_key.ssh-agent.
	identityKR, err := selectLinuxKeyringFor(
		fileSvc,
		constants.IdentityKeySSHAgentRelPath,
		identityKeyStoreName,
		identityKeyName,
		noSecretService,
		dial,
	)
	require.NoError(t, err)
	identityKS, err := OpenIdentity(fileSvc, testutil.NewTestLogger(), Options{Keyring: identityKR})
	require.NoError(t, err)

	runtimeKey, err := runtimeKR.RetrieveMasterKey()
	require.NoError(t, err)
	identityKey, err := identityKR.RetrieveMasterKey()
	require.NoError(t, err)
	assert.NotEqual(t, runtimeKey, identityKey, "identity keystore must use an independent key from the runtime master key")

	// Ciphertext sealed by identityKS must NOT decrypt with runtimeKS.
	sealed, err := identityKS.Encrypt("apps/demo.key", "app-secret")
	require.NoError(t, err)
	_, err = runtimeKS.Decrypt("apps/demo.key", sealed)
	require.ErrorIs(t, err, constants.ErrInvalidCiphertext)

	// Storing a hidden sealed CLI identity file under .ztd/secrets/ must not
	// break Gateway recovery key verification of Gateway secrets.
	require.NoError(t, fileSvc.WriteFile(context.Background(), constants.SealedCLIKeyRelPath, []byte(sealed), constants.PermFilePrivate))
	require.NoError(t, runtimeKS.verifySealedSecrets(runtimeKey))
}

func TestSSHAgentUnlockError_DoesNotDuplicateFingerprint(t *testing.T) {
	fileSvc, _ := setupTestFileService(t)
	dial := memoryAgentDialer(t, newEd25519(t))
	require.NoError(t, newSSHAgentKeyring(fileSvc, dial).StoreMasterKey(testMasterKey(42)))

	otherDial := memoryAgentDialer(t, newEd25519(t))
	_, err := newSSHAgentKeyring(fileSvc, otherDial).RetrieveMasterKey()
	require.ErrorIs(t, err, constants.ErrKeyStoreSSHAgentKeyMissing)

	var unlock *SSHAgentUnlockError
	require.ErrorAs(t, err, &unlock)
	assert.Equal(t, 1, strings.Count(err.Error(), unlock.Fingerprint), "fingerprint must appear once in error text, got: %s", err.Error())
}

func TestSelectLinuxCLISeedKeyring_HeadlessAndDesktopSelection(t *testing.T) {
	t.Run("headless host without secret service returns ok=false", func(t *testing.T) {
		kr, ok, err := selectLinuxCLISeedKeyring(noSecretService, "runtime-abc")
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Nil(t, kr)
	})

	t.Run("secret service without default collection returns ok=false", func(t *testing.T) {
		fake := newFakeSecretService()
		fake.defaultAlias = noObject
		kr, ok, err := selectLinuxCLISeedKeyring(fake.dial, "runtime-abc")
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Nil(t, kr)
	})

	t.Run("desktop secret service stores and isolates CLI seed from master key", func(t *testing.T) {
		fake := newFakeSecretService()
		masterKR, err := newSecretServiceKeyring(fake.dial)
		require.NoError(t, err)
		require.NoError(t, masterKR.StoreMasterKey(testMasterKey(1)))

		cliKR, ok, err := selectLinuxCLISeedKeyring(fake.dial, "runtime-abc")
		require.NoError(t, err)
		require.True(t, ok)

		seed := testMasterKey(99)
		require.NoError(t, cliKR.StoreMasterKey(seed))

		gotCLI, err := cliKR.RetrieveMasterKey()
		require.NoError(t, err)
		assert.Equal(t, seed, gotCLI)

		gotMaster, err := masterKR.RetrieveMasterKey()
		require.NoError(t, err)
		assert.Equal(t, testMasterKey(1), gotMaster)

		require.NoError(t, cliKR.DeleteMasterKey())
		_, err = cliKR.RetrieveMasterKey()
		require.ErrorIs(t, err, constants.ErrKeyStoreKeyNotFound)

		// Deleting CLI key must leave the Gateway master key intact.
		gotMaster, err = masterKR.RetrieveMasterKey()
		require.NoError(t, err)
		assert.Equal(t, testMasterKey(1), gotMaster)
	})
}

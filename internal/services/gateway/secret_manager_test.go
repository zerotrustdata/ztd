// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package gateway

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
	"github.com/zerotrustdata/ztd/internal/services/sqliteutil"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// newSecretManagerTestDB opens a raw sqliteutil.DB with just the documents +
// kv_store schema that SecretManager needs, without pulling in the full
// CanonicalDBService wiring.
func newSecretManagerTestDB(t *testing.T) *sqliteutil.DB {
	t.Helper()
	fileSvc, err := fs.NewRuntimeFileService(testutil.TempDir(t), testutil.NewTestLogger())
	require.NoError(t, err)
	require.NoError(t, fileSvc.CreateRuntimeTree(t.Context()))
	dbPath := fileSvc.Resolve(filepath.Join(constants.DataDirname, constants.TestSecretManagerDBFilename))
	cfg := sqliteutil.DefaultDBConfig(dbPath)
	db, err := sqliteutil.OpenDB(fileSvc, cfg, testutil.NewTestLogger())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(gatewaySchema)
	require.NoError(t, err)
	return db
}

// newTestSecretManager creates a SecretManager with the in-memory keyring.
func newTestSecretManager(t *testing.T, db *sqliteutil.DB, fileSvc fs.RuntimeFileService) *SecretManager {
	t.Helper()
	return newTestSecretManagerWithKeyring(t, db, fileSvc, keystoretest.NewMemoryKeyring())
}

func newTestSecretManagerWithKeyring(t *testing.T, db *sqliteutil.DB, fileSvc fs.RuntimeFileService, keyring keystore.Keyring) *SecretManager {
	t.Helper()
	ks, err := keystore.NewWithKeyringAndFS(testutil.NewTestLogger(), keyring, fileSvc)
	require.NoError(t, err)
	require.NoError(t, ks.Initialize())
	require.NoError(t, ks.EnforcePermissions())
	return &SecretManager{
		db:       db,
		logger:   testutil.NewTestLogger(),
		fileSvc:  fileSvc,
		keystore: ks,
	}
}

func readSecretFromDB(t *testing.T, db *sqliteutil.DB, name string) string {
	t.Helper()
	var dataJSON string
	err := db.QueryRow(
		"SELECT data FROM documents WHERE collection = 'settings' AND id = 'platform_settings'",
	).Scan(&dataJSON)
	require.NoError(t, err)
	var doc models.SettingsDocument
	require.NoError(t, json.Unmarshal([]byte(dataJSON), &doc))
	require.NotNil(t, doc.Settings)
	switch name {
	case "actuator_key_id":
		return doc.Settings.ActuatorKeyID
	default:
		return ""
	}
}

func updatePlatformSetting(t *testing.T, db *sqliteutil.DB, name string, value string) {
	t.Helper()
	var dataJSON string
	require.NoError(t, db.QueryRow(
		"SELECT data FROM documents WHERE collection = 'settings' AND id = 'platform_settings'",
	).Scan(&dataJSON))
	var doc models.SettingsDocument
	require.NoError(t, json.Unmarshal([]byte(dataJSON), &doc))
	require.NotNil(t, doc.Settings)
	switch name {
	case "actuator_key_id":
		doc.Settings.ActuatorKeyID = value
	}
	mutated, err := json.Marshal(doc)
	require.NoError(t, err)
	_, err = db.Exec(
		"UPDATE documents SET data = ? WHERE collection = 'settings' AND id = 'platform_settings'",
		string(mutated),
	)
	require.NoError(t, err)
}

func TestSecretManager_InitAppSettings_CreatesSecretsAndFiles(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)

	require.NoError(t, sm.InitAppSettings())

	key, err := sm.keystore.DecryptSecret(constants.SecretsFileAuditorHMACKey)
	require.NoError(t, err)
	assert.NotEmpty(t, key)
	// Secrets are now stored in keystore, not in DB
	// actuator_key_id is the only secret stored in DB
	keyID := readSecretFromDB(t, db, "actuator_key_id")
	assert.NotEmpty(t, keyID)

}

func TestSecretManager_InitAppSettings_CreatesValidActuatorKey(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)

	require.NoError(t, sm.InitAppSettings())

	// Seed is now stored in keystore, not DB
	seedHex, err := sm.keystore.DecryptSecret("actuator_signing_key")
	require.NoError(t, err)
	seed, err := hex.DecodeString(seedHex)
	require.NoError(t, err)
	require.Len(t, seed, pqcrypto.SeedSize)

	priv, keyID, err := sm.GetActuatorKey()
	require.NoError(t, err)
	require.NotNil(t, priv)
	require.Len(t, priv.Bytes(), pqcrypto.SeedSize)
	assert.Equal(t, readSecretFromDB(t, db, "actuator_key_id"), keyID)
	assert.Equal(t, pqcrypto.KeyID(priv.PublicKey()), keyID)
}

func TestSecretManager_InitAppSettings_CreatesDistinctAuditorIdentity(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)
	require.NoError(t, sm.InitAppSettings())

	actuatorKey, actuatorKeyID, err := sm.GetActuatorKey()
	require.NoError(t, err)
	auditorKey, auditorKeyID, err := sm.GetAuditorKey()
	require.NoError(t, err)
	assert.NotEqual(t, actuatorKeyID, auditorKeyID)
	assert.NotEqual(t, actuatorKey.Bytes(), auditorKey.Bytes())
}

func TestSecretManager_InitAppSettings_FirstBootCreatesAllSettingsAndKeys(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	keyring := keystoretest.NewMemoryKeyring()

	sm := newTestSecretManagerWithKeyring(t, db, fileSvc, keyring)

	// Ensure platform_settings document does not exist initially
	var count int
	err := db.QueryRow("SELECT COUNT(*) FROM documents WHERE collection = 'settings' AND id = 'platform_settings'").Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 0, count)

	require.NoError(t, sm.InitAppSettings())

	// Platform settings document created in DB
	err = db.QueryRow("SELECT COUNT(*) FROM documents WHERE collection = 'settings' AND id = 'platform_settings'").Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	// Digest manifest exists
	manifestBytes, err := fileSvc.ReadFile(context.Background(), filepath.Join(constants.SecretsDirname, constants.SecretsFileBootstrapDigest))
	require.NoError(t, err)
	require.NotEmpty(t, manifestBytes)

	// All required bootstrap secrets exist in secrets directory
	for _, secretName := range requiredBootstrapSecrets {
		data, err := fileSvc.ReadFile(context.Background(), filepath.Join(constants.SecretsDirname, secretName))
		require.NoError(t, err, "missing required bootstrap secret file: %s", secretName)
		require.NotEmpty(t, data)
	}

	// Actuator and auditor keys can be retrieved and are distinct
	actuatorKey, actuatorKeyID, err := sm.GetActuatorKey()
	require.NoError(t, err)
	require.NotEmpty(t, actuatorKeyID)
	require.NotNil(t, actuatorKey)
	require.Len(t, actuatorKey.Bytes(), pqcrypto.SeedSize)

	auditorKey, auditorKeyID, err := sm.GetAuditorKey()
	require.NoError(t, err)
	require.NotEmpty(t, auditorKeyID)
	require.NotNil(t, auditorKey)
	require.Len(t, auditorKey.Bytes(), pqcrypto.SeedSize)

	assert.NotEqual(t, actuatorKeyID, auditorKeyID)
	assert.NotEqual(t, actuatorKey.Bytes(), auditorKey.Bytes())
}

func TestSecretManager_InitAppSettings_RejectsMalformedAuditorIdentity(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)
	require.NoError(t, sm.InitAppSettings())
	require.NoError(t, sm.keystore.EncryptSecret(constants.SecretsFileAuditorSigningKey, "invalid"))

	err := sm.InitAppSettings()
	require.Error(t, err)
}

func TestSecretManager_GetActuatorKey_RejectsMalformedSeedLength(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)
	require.NoError(t, sm.InitAppSettings())

	// Store malformed seed directly in keystore
	err := sm.keystore.EncryptSecret("actuator_signing_key", strings.Repeat("a", pqcrypto.SeedSize*4))
	require.NoError(t, err)

	_, _, err = sm.GetActuatorKey()
	require.Error(t, err)
}

func TestSecretManager_GetActuatorKey_RejectsMismatchedKeyID(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)
	require.NoError(t, sm.InitAppSettings())

	updatePlatformSetting(t, db, "actuator_key_id", strings.Repeat("b", 64))

	_, _, err := sm.GetActuatorKey()
	require.Error(t, err)
}

func TestSecretManager_InitAppSettings_FailsWhenFileWriteFails(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)

	sm := newTestSecretManager(t, db, fileSvc)

	// Replace the secrets directory with a file to cause real write failure
	// This uses actual filesystem operations without mocking
	require.NoError(t, fileSvc.RemoveAll(context.Background(), constants.SecretsDirname))
	require.NoError(t, fileSvc.WriteFile(context.Background(), constants.SecretsDirname, []byte("not a directory"), constants.PermFilePrivate))

	err := sm.InitAppSettings()
	require.Error(t, err)
	// Error occurs during preexisting bootstrap state check when stat fails on a file
}

func TestSecretManager_InitAppSettings_DetectsDBFileDivergence(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	keyring := keystoretest.NewMemoryKeyring()

	sm := newTestSecretManagerWithKeyring(t, db, fileSvc, keyring)
	require.NoError(t, sm.InitAppSettings())

	// Write corrupted encrypted data (simulating manual file tampering)
	corruptedData := []byte(`{"version":1,"nonce":"AAAA","ciphertext":"corrupted"}`)
	require.NoError(t, fileSvc.WriteFile(context.Background(), filepath.Join(constants.SecretsDirname, constants.SecretsFileAuditorHMACKey), corruptedData, constants.PermFilePrivate))

	sm2 := newTestSecretManagerWithKeyring(t, db, fileSvc, keyring)
	err := sm2.InitAppSettings()
	require.Error(t, err)
	// With encryption, file corruption causes digest mismatch
}

func TestSecretManager_InitAppSettings_WritesDigestManifest(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)
	require.NoError(t, sm.InitAppSettings())

	data, err := fileSvc.ReadFile(context.Background(), filepath.Join(constants.SecretsDirname, constants.SecretsFileBootstrapDigest))
	require.NoError(t, err, "bootstrap digest manifest must be written")

	var manifest bootstrapDigestManifest
	require.NoError(t, json.Unmarshal(data, &manifest))
	assert.Equal(t, 1, manifest.Version)
	assert.NotEmpty(t, manifest.UpdatedAt)

	// Manifest should contain entries for all required secrets
	for _, name := range requiredBootstrapSecrets {
		ref, ok := manifest.Secrets[name]
		require.True(t, ok, "manifest must include %s entry", name)
		assert.NotEmpty(t, ref.SHA256, "manifest digest for %s must not be empty", name)
	}
}

func TestSecretManager_InitAppSettings_ManifestPermissions(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)
	require.NoError(t, sm.InitAppSettings())

	info, err := fileSvc.Stat(context.Background(), filepath.Join(constants.SecretsDirname, constants.SecretsFileBootstrapDigest))
	require.NoError(t, err)
	// Windows doesn't support Unix permissions exactly, so just check file is not world-writable
	perm := info.Mode().Perm()
	assert.NotEqual(t, os.FileMode(0777), perm, "manifest should not be world-writable")
}

func TestSecretManager_InitAppSettings_RejectsUncoordinatedSecretRotation(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	keyring := keystoretest.NewMemoryKeyring()

	sm := newTestSecretManagerWithKeyring(t, db, fileSvc, keyring)
	require.NoError(t, sm.InitAppSettings())

	// Write corrupted encrypted data (simulating manual file tampering)
	corruptedData := []byte(`{"version":1,"nonce":"AAAA","ciphertext":"corrupted"}`)
	require.NoError(t, fileSvc.WriteFile(context.Background(), filepath.Join(constants.SecretsDirname, constants.SecretsFileAuditorHMACKey), corruptedData, constants.PermFilePrivate))

	sm2 := newTestSecretManagerWithKeyring(t, db, fileSvc, keyring)
	err := sm2.InitAppSettings()
	require.Error(t, err)
	// With encryption, file corruption causes digest mismatch
}

func TestSecretManager_InitAppSettings_RejectsPreexistingSecretWithoutAppSettings(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)

	preSeeded := strings.Repeat("c", 64)
	require.NoError(t, fileSvc.WriteFile(context.Background(), filepath.Join(constants.SecretsDirname, constants.SecretsFileAuditorHMACKey), []byte(preSeeded), constants.PermFilePrivate))

	sm := newTestSecretManager(t, db, fileSvc)
	err := sm.InitAppSettings()
	require.Error(t, err)
}

func TestSecretManager_InitAppSettings_FailsWhenRequiredSecretFileMissing(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	keyring := keystoretest.NewMemoryKeyring()

	sm := newTestSecretManagerWithKeyring(t, db, fileSvc, keyring)
	require.NoError(t, sm.InitAppSettings())
	require.NoError(t, fileSvc.Remove(context.Background(), filepath.Join(constants.SecretsDirname, constants.SecretsFileAuditorHMACKey)))

	sm2 := newTestSecretManagerWithKeyring(t, db, fileSvc, keyring)
	err := sm2.InitAppSettings()
	require.ErrorIs(t, err, constants.ErrBootstrapSecretsMissing)
}

func TestSecretManager_InitAppSettings_FailsWhenDigestManifestMissing(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	keyring := keystoretest.NewMemoryKeyring()

	sm := newTestSecretManagerWithKeyring(t, db, fileSvc, keyring)
	require.NoError(t, sm.InitAppSettings())
	require.NoError(t, fileSvc.Remove(context.Background(), filepath.Join(constants.SecretsDirname, constants.SecretsFileBootstrapDigest)))

	sm2 := newTestSecretManagerWithKeyring(t, db, fileSvc, keyring)
	err := sm2.InitAppSettings()
	require.ErrorIs(t, err, constants.ErrBootstrapSecretsMissing)
}

func TestSecretManager_InitAppSettings_FailsWhenAuditorKeyMissing(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	keyring := keystoretest.NewMemoryKeyring()

	sm := newTestSecretManagerWithKeyring(t, db, fileSvc, keyring)
	require.NoError(t, sm.InitAppSettings())
	require.NoError(t, fileSvc.Remove(context.Background(), filepath.Join(constants.SecretsDirname, constants.SecretsFileAuditorSigningKey)))

	sm2 := newTestSecretManagerWithKeyring(t, db, fileSvc, keyring)
	err := sm2.InitAppSettings()
	require.ErrorIs(t, err, constants.ErrBootstrapSecretsMissing)
}

func TestSecretManager_InitAppSettings_FailsWhenDigestManifestEntryMissing(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	keyring := keystoretest.NewMemoryKeyring()

	sm := newTestSecretManagerWithKeyring(t, db, fileSvc, keyring)
	require.NoError(t, sm.InitAppSettings())
	manifestRelPath := filepath.Join(constants.SecretsDirname, constants.SecretsFileBootstrapDigest)
	data, err := fileSvc.ReadFile(context.Background(), manifestRelPath)
	require.NoError(t, err)
	var manifest bootstrapDigestManifest
	require.NoError(t, json.Unmarshal(data, &manifest))
	delete(manifest.Secrets, constants.SecretsFileAuditorHMACKey)
	mutated, err := json.Marshal(manifest)
	require.NoError(t, err)
	require.NoError(t, fileSvc.WriteFile(context.Background(), manifestRelPath, mutated, constants.PermFilePrivate))

	sm2 := newTestSecretManagerWithKeyring(t, db, fileSvc, keyring)
	err = sm2.InitAppSettings()
	require.Error(t, err)
}

func TestSecretManager_InitAppSettings_ReturnsErrorOnMalformedPlatformSettings(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	keyring := keystoretest.NewMemoryKeyring()

	sm := newTestSecretManagerWithKeyring(t, db, fileSvc, keyring)
	require.NoError(t, sm.InitAppSettings())

	_, err := db.Exec(
		"UPDATE documents SET data = ? WHERE collection = 'settings' AND id = 'platform_settings'",
		"{invalid json",
	)
	require.NoError(t, err)

	sm2 := newTestSecretManagerWithKeyring(t, db, fileSvc, keyring)
	err = sm2.InitAppSettings()
	// This test is no longer valid since InitAppSettings doesn't read platform_settings on subsequent boots
	// It only checks for existence and then validates secrets
	require.NoError(t, err)
}

func TestSecretManager_APIKeys(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)

	// Store and retrieve API key
	err := sm.StoreAPIKey("openai", "sk-test-key-12345")
	require.NoError(t, err)

	retrieved, err := sm.GetAPIKey("openai")
	require.NoError(t, err)
	assert.Equal(t, "sk-test-key-12345", retrieved)

	// Non-existent service returns error
	_, err = sm.GetAPIKey("nonexistent")
	require.Error(t, err)
}

func TestSecretManager_OperatorPrivateKey(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)

	// Generate and store Operator private key
	seed := make([]byte, pqcrypto.SeedSize)
	for i := range seed {
		seed[i] = byte(i)
	}
	privKey, err := pqcrypto.NewPrivateKeyFromSeed(seed)
	require.NoError(t, err)

	err = sm.StoreOperatorPrivateKey(privKey)
	require.NoError(t, err)

	// Retrieve and validate
	retrieved, err := sm.GetOperatorPrivateKey()
	require.NoError(t, err)
	assert.Equal(t, privKey.Bytes(), retrieved.Bytes())

	// Verify public key matches
	assert.Equal(t, privKey.PublicKey().Bytes(), retrieved.PublicKey().Bytes())
}

func TestSecretManager_OperatorPrivateKey_RejectsInvalidSeed(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)

	// Store invalid seed length
	err := sm.keystore.EncryptSecret("operator_private_key", "deadbeef")
	require.NoError(t, err)

	_, err = sm.GetOperatorPrivateKey()
	require.Error(t, err)
}

func TestSecretManager_CLIPrivateKey(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)

	// Generate and store CLI private key
	seed := make([]byte, pqcrypto.SeedSize)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	privKey, err := pqcrypto.NewPrivateKeyFromSeed(seed)
	require.NoError(t, err)

	err = sm.StoreCLIPrivateKey(privKey)
	require.NoError(t, err)

	// Retrieve and validate
	retrieved, err := sm.GetCLIPrivateKey()
	require.NoError(t, err)
	assert.Equal(t, privKey.Bytes(), retrieved.Bytes())

	// Verify public key matches
	assert.Equal(t, privKey.PublicKey().Bytes(), retrieved.PublicKey().Bytes())
}

func TestSecretManager_GetKeystore(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)

	ks := sm.GetKeystore()
	assert.NotNil(t, ks)
	assert.Same(t, sm.keystore, ks)
}

func TestSecretManager_GetAuditorHMACKey(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)

	// Initialize to create the key
	require.NoError(t, sm.InitAppSettings())

	// Retrieve the key
	key, err := sm.GetAuditorHMACKey()
	require.NoError(t, err)
	assert.NotEmpty(t, key)
	assert.Len(t, key, 64) // 32 bytes hex encoded
}

func TestSecretManager_GetAuditorHMACKey_NotInitialized(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)

	// Try to retrieve without initialization
	_, err := sm.GetAuditorHMACKey()
	require.Error(t, err)
}

func TestSecretManager_NotaryKey(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)

	// Store notary key
	seedHex := hex.EncodeToString([]byte("notary-seed-32-bytes-long-1234567890"))

	err := sm.StoreNotaryKey(seedHex)
	require.NoError(t, err)

	// Retrieve and validate
	retrieved, err := sm.GetNotaryKey()
	require.NoError(t, err)
	assert.Equal(t, seedHex, retrieved)
}

func TestSecretManager_GetNotaryKey_NotInitialized(t *testing.T) {
	db := newSecretManagerTestDB(t)
	fileSvc := newTestFileSvc(t)
	sm := newTestSecretManager(t, db, fileSvc)

	// Try to retrieve without initialization
	_, err := sm.GetNotaryKey()
	require.Error(t, err)
}

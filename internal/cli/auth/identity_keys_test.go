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
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
)

func TestIdentityKey_SealedOnDiskAndUnsealsToPEM(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)
	_, keyPEM := generateTestCertificateWithSPIFFE(t, "sealed-app", time.Now().Add(time.Hour))

	require.NoError(t, SealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile("sealed-app"), []byte(keyPEM)))

	raw, err := fileSvc.ReadFile(context.Background(), "apps/sealed-app.key")
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "PRIVATE KEY", "the on-disk key must not be PEM")

	got, err := UnsealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile("sealed-app"))
	require.NoError(t, err)
	assert.Equal(t, keyPEM, string(got))
}

func TestIdentityKey_PlaintextPEMFailsClosed(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)
	_, keyPEM := generateTestCertificateWithSPIFFE(t, "plain-app", time.Now().Add(time.Hour))
	require.NoError(t, fileSvc.WriteFile(context.Background(), "apps/plain-app.key", []byte(keyPEM), constants.PermFilePrivate))

	got, err := UnsealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile("plain-app"))

	require.ErrorIs(t, err, constants.ErrIdentityFilePlaintext)
	assert.Nil(t, got)
}

func TestIdentityKey_WrongIdentityKeyFailsClosedAndIsIsolatedFromGatewayMasterKey(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)
	_, keyPEM := generateTestCertificateWithSPIFFE(t, "sealed-app", time.Now().Add(time.Hour))
	require.NoError(t, SealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile("sealed-app"), []byte(keyPEM)))

	// Swapping the Gateway master keyring must NOT break app identity unsealing.
	cfg.Keyring = keystoretest.NewMemoryKeyring()
	require.NoError(t, cfg.Keyring.StoreMasterKey(bytes.Repeat([]byte{0x11}, 32)))
	got, err := UnsealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile("sealed-app"))
	require.NoError(t, err)
	assert.Equal(t, keyPEM, string(got))

	// Swapping the isolated IdentityKeyring MUST fail closed.
	cfg.IdentityKeyring = keystoretest.NewMemoryKeyring()
	require.NoError(t, cfg.IdentityKeyring.StoreMasterKey(bytes.Repeat([]byte{0x5a}, 32)))
	got, err = UnsealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile("sealed-app"))

	require.ErrorIs(t, err, constants.ErrIdentityFileUnseal)
	require.ErrorIs(t, err, constants.ErrInvalidCiphertext)
	assert.Nil(t, got)
}

func TestIdentityKey_MissingIdentityKeyFailsClosed(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)
	_, keyPEM := generateTestCertificateWithSPIFFE(t, "sealed-app", time.Now().Add(time.Hour))
	require.NoError(t, SealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile("sealed-app"), []byte(keyPEM)))

	cfg.IdentityKeyring = keystoretest.NewMemoryKeyring()
	got, err := UnsealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile("sealed-app"))

	require.ErrorIs(t, err, constants.ErrIdentityFileUnseal)
	assert.Nil(t, got)

	cfg.CLISeedKeyring = keystoretest.NewMemoryKeyring()
	_, err = LoadCLICertificate(fileSvc, cfg)
	require.ErrorIs(t, err, constants.ErrFailedToLoadClientCertificate)
}

func TestIdentityKey_SealIsBoundToItsPath(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)
	_, keyPEM := generateTestCertificateWithSPIFFE(t, "sealed-app", time.Now().Add(time.Hour))
	require.NoError(t, SealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile("first"), []byte(keyPEM)))

	sealed, err := fileSvc.ReadFile(context.Background(), "apps/first.key")
	require.NoError(t, err)
	require.NoError(t, fileSvc.WriteFile(context.Background(), "apps/other.key", sealed, constants.PermFilePrivate))

	got, err := UnsealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile("other"))

	require.ErrorIs(t, err, constants.ErrIdentityFileUnseal)
	assert.Nil(t, got)
}

func TestLoadCLICertificate_UnsealsKeyForTLS(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)
	writeTestCLICert(t, fileSvc, cfg)

	cert, err := LoadCLICertificate(fileSvc, cfg)

	require.NoError(t, err)
	assert.NotEmpty(t, cert.Certificate)
	assert.NotNil(t, cert.PrivateKey)
}

func TestLoadCLICertificate_LegacyCLIKeyFileRefused(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)
	writeTestCLICert(t, fileSvc, cfg)
	_, keyPEM := generateTestCertificateWithSPIFFE(t, "plain", time.Now().Add(time.Hour))
	require.NoError(t, fileSvc.WriteFile(context.Background(), "cli.key", []byte(keyPEM), constants.PermFilePrivate))

	_, err := LoadCLICertificate(fileSvc, cfg)

	require.ErrorIs(t, err, constants.ErrFailedToLoadClientCertificate)
	require.ErrorIs(t, err, constants.ErrLegacyCLIKeyFilePresent)
}

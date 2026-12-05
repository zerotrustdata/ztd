// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package certutil

import (
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
)

func mustGenerateMLDSAKey(t *testing.T) *mldsa.PrivateKey {
	t.Helper()
	key, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	return key
}

func mustGenerateCertPEM(t *testing.T, key *mldsa.PrivateKey) string {
	t.Helper()
	template := x509.Certificate{
		SerialNumber:       big.NewInt(1),
		Subject:            pkix.Name{CommonName: "test"},
		NotBefore:          time.Now(),
		NotAfter:           time.Now().Add(time.Hour),
		SignatureAlgorithm: x509.MLDSA65,
	}
	derBytes, err := x509.CreateCertificate(rand.Reader, &template, &template, key.PublicKey(), key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes}))
}

func mustGenerateChainPEM(t *testing.T, key *mldsa.PrivateKey) string {
	t.Helper()
	template := x509.Certificate{
		SerialNumber:       big.NewInt(2),
		Subject:            pkix.Name{CommonName: "chain-ca"},
		NotBefore:          time.Now(),
		NotAfter:           time.Now().Add(time.Hour),
		SignatureAlgorithm: x509.MLDSA65,
	}
	derBytes, err := x509.CreateCertificate(rand.Reader, &template, &template, key.PublicKey(), key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes}))
}

func TestEncodeCertAndKey_LeafWithoutChain(t *testing.T) {
	key := mustGenerateMLDSAKey(t)
	certPEM := mustGenerateCertPEM(t, key)

	certBytes, keyBytes, err := EncodeCertAndKey(certPEM, "", key)
	require.NoError(t, err)

	assert.Equal(t, certPEM, string(certBytes))
	assert.Contains(t, string(keyBytes), "PRIVATE KEY")

	block, _ := pem.Decode(keyBytes)
	require.NotNil(t, block)
	assert.Equal(t, pqcrypto.PrivateKeyPEMType, block.Type)

	parsedKey, err := pqcrypto.ParsePrivateKeyPKCS8(block.Bytes)
	require.NoError(t, err)
	assert.True(t, key.Equal(parsedKey))
}

func TestEncodeCertAndKey_LeafWithChain(t *testing.T) {
	key := mustGenerateMLDSAKey(t)
	certPEM := mustGenerateCertPEM(t, key)
	chainPEM := mustGenerateChainPEM(t, key)

	certBytes, keyBytes, err := EncodeCertAndKey(certPEM, chainPEM, key)
	require.NoError(t, err)

	assert.Equal(t, certPEM+"\n"+chainPEM, string(certBytes))
	assert.Contains(t, string(keyBytes), "PRIVATE KEY")
}

func TestEncodeCertAndKey_ValidMLDSAKeyPEMRoundTrip(t *testing.T) {
	key := mustGenerateMLDSAKey(t)
	certPEM := mustGenerateCertPEM(t, key)

	_, keyBytes, err := EncodeCertAndKey(certPEM, "", key)
	require.NoError(t, err)

	parsedKey, err := pqcrypto.ParsePrivateKeyPEM(keyBytes)
	require.NoError(t, err)
	assert.True(t, key.Equal(parsedKey))
}

func TestParseCertFromPEM_ValidCertificate(t *testing.T) {
	key := mustGenerateMLDSAKey(t)
	certPEM := mustGenerateCertPEM(t, key)

	cert, err := ParseCertFromPEM([]byte(certPEM))
	require.NoError(t, err)
	require.NotNil(t, cert)
	assert.Equal(t, "test", cert.Subject.CommonName)
	assert.Equal(t, big.NewInt(1), cert.SerialNumber)
}

func TestParseCertFromPEM_InvalidPEMReturnsErrPEMDecodeFailed(t *testing.T) {
	_, err := ParseCertFromPEM([]byte("not a pem block at all"))
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrPEMDecodeFailed)
}

func TestParseCertFromPEM_WrongPEMTypeReturnsErrInvalidPEMType(t *testing.T) {
	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "EC PRIVATE KEY",
		Bytes: []byte("dummy"),
	})

	_, err := ParseCertFromPEM(keyPEM)
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrInvalidPEMType)
}

func TestParseCertFromPEM_MalformedCertBytesReturnsErrCertParseFailed(t *testing.T) {
	badCertPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: []byte("not a real certificate"),
	})

	_, err := ParseCertFromPEM(badCertPEM)
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrCertParseFailed)
}

func TestEncodeCertAndKey_NilKeyReturnsError(t *testing.T) {
	_, _, err := EncodeCertAndKey("cert", "", nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrKeyParseFailed)
}

func TestEncodeCertAndKey_SeparatorNoDuplicateNewline(t *testing.T) {
	key := mustGenerateMLDSAKey(t)
	certPEM := mustGenerateCertPEM(t, key)
	chainPEM := mustGenerateChainPEM(t, key)

	certBytes, _, err := EncodeCertAndKey(certPEM, chainPEM, key)
	require.NoError(t, err)

	content := string(certBytes)

	assert.True(t, strings.HasPrefix(content, "-----BEGIN CERTIFICATE-----"))
	assert.Contains(t, content, "-----END CERTIFICATE-----\n\n-----BEGIN CERTIFICATE-----")

	assert.NotContains(t, content, "-----END CERTIFICATE-----\n\n\n", "no triple newline")
}

func TestCLIReinstateProofDigest_BindsSessionAndCSR(t *testing.T) {
	key := mustGenerateMLDSAKey(t)
	digest := CLIReinstateProofDigest("session-1", "csr-a")
	assert.Len(t, digest, 32)
	sig, err := pqcrypto.Sign(key, digest)
	require.NoError(t, err)
	assert.True(t, pqcrypto.Verify(key.PublicKey(), CLIReinstateProofDigest("session-1", "csr-a"), sig))
	assert.False(t, pqcrypto.Verify(key.PublicKey(), CLIReinstateProofDigest("session-1", "csr-b"), sig), "bound to the CSR")
	assert.False(t, pqcrypto.Verify(key.PublicKey(), CLIReinstateProofDigest("session-2", "csr-a"), sig), "bound to the session")
}

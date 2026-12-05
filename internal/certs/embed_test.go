// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package certs

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/pqcrypto"
)

// generateTestCAPEM creates a self-signed ML-DSA-65 CA certificate and returns its PEM bytes.
func generateTestCAPEM(t *testing.T) []byte {
	t.Helper()
	key, err := pqcrypto.GenerateKey()
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		SignatureAlgorithm:    x509.MLDSA65,
	}

	certDER, err := x509.CreateCertificate(rand.Reader, template, template, key.PublicKey(), key)
	require.NoError(t, err)

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
}

// Tests for new DI types

func TestTrustStore_GetRawCA_ReturnsStoredValue(t *testing.T) {
	ts := NewTrustStore(nil)
	assert.Nil(t, ts.GetRawCA())
}

func TestTrustStore_SetCA_StoresBytes(t *testing.T) {
	ts := NewTrustStore(nil)
	pem := []byte("fake-pem-data")
	ts.SetCA(pem)
	assert.Equal(t, pem, ts.GetRawCA())
}

func TestTrustStore_SetCA_OverwritesPreviousValue(t *testing.T) {
	ts := NewTrustStore(nil)
	ts.SetCA([]byte("first"))
	ts.SetCA([]byte("second"))
	assert.Equal(t, []byte("second"), ts.GetRawCA())
}

func TestTrustStore_SetCA_NilClearsValue(t *testing.T) {
	ts := NewTrustStore(nil)
	ts.SetCA([]byte("some-ca"))
	ts.SetCA(nil)
	assert.Nil(t, ts.GetRawCA())
}

func TestTrustStore_GetRootCAs_WhenCANotSet(t *testing.T) {
	ts := NewTrustStore(nil)
	pool, err := ts.GetRootCAs()
	assert.Nil(t, pool)
	require.Error(t, err)
	assert.Error(t, err)
}

func TestTrustStore_GetRootCAs_InvalidPEM(t *testing.T) {
	ts := NewTrustStore(nil)
	ts.SetCA([]byte("not-a-valid-pem-block"))
	pool, err := ts.GetRootCAs()
	assert.Nil(t, pool)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse")
}

func TestTrustStore_GetRootCAs_ValidPEM(t *testing.T) {
	ts := NewTrustStore(nil)
	caBytes := generateTestCAPEM(t)
	ts.SetCA(caBytes)

	pool, err := ts.GetRootCAs()
	require.NoError(t, err)
	assert.NotNil(t, pool)
}

func TestClientIdentity_GetCertificate_WhenNotSet(t *testing.T) {
	ci := NewClientIdentity(tls.Certificate{})
	cert, ok := ci.GetCertificate()
	assert.False(t, ok)
	assert.Equal(t, tls.Certificate{}, cert)
}

func TestClientIdentity_SetCertificate_StoresCert(t *testing.T) {
	ci := NewClientIdentity(tls.Certificate{})
	cert := tls.Certificate{Certificate: [][]byte{[]byte("test")}}
	ci.SetCertificate(cert)

	retrieved, ok := ci.GetCertificate()
	assert.True(t, ok)
	assert.Equal(t, cert, retrieved)
}

func TestClientIdentity_SetCertificate_Overwrites(t *testing.T) {
	ci := NewClientIdentity(tls.Certificate{})
	ci.SetCertificate(tls.Certificate{Certificate: [][]byte{[]byte("first")}})
	ci.SetCertificate(tls.Certificate{Certificate: [][]byte{[]byte("second")}})

	retrieved, _ := ci.GetCertificate()
	assert.Equal(t, [][]byte{[]byte("second")}, retrieved.Certificate)
}

func TestTLSConfig_GetTLSConfig_WhenCANotSet(t *testing.T) {
	ts := NewTrustStore(nil)
	ci := NewClientIdentity(tls.Certificate{})
	tc := NewTLSConfig(ts, ci)

	cfg, err := tc.GetTLSConfig()
	assert.Nil(t, cfg)
	require.Error(t, err)
	assert.Error(t, err)
}

func TestTLSConfig_GetTLSConfig_WithValidCA(t *testing.T) {
	ts := NewTrustStore(nil)
	ci := NewClientIdentity(tls.Certificate{})
	tc := NewTLSConfig(ts, ci)

	caBytes := generateTestCAPEM(t)
	ts.SetCA(caBytes)

	cfg, err := tc.GetTLSConfig()
	require.NoError(t, err)
	require.NotNil(t, cfg)

	assert.Equal(t, uint16(tls.VersionTLS13), cfg.MinVersion)
	assert.NotNil(t, cfg.RootCAs)
	assert.NotContains(t, cfg.CurvePreferences, tls.X25519)
	assert.NotContains(t, cfg.CurvePreferences, tls.CurveP384)
	assert.NotContains(t, cfg.CurvePreferences, tls.CurveP256)
	assert.Contains(t, cfg.CurvePreferences, tls.MLKEM1024)
	assert.Contains(t, cfg.CurvePreferences, tls.SecP384r1MLKEM1024)
	assert.Contains(t, cfg.CurvePreferences, tls.SecP256r1MLKEM768)
	assert.Contains(t, cfg.CurvePreferences, tls.X25519MLKEM768)
}

func TestTLSConfig_GetTLSConfig_WithClientCert(t *testing.T) {
	ts := NewTrustStore(nil)
	ci := NewClientIdentity(tls.Certificate{})
	tc := NewTLSConfig(ts, ci)

	caBytes := generateTestCAPEM(t)
	ts.SetCA(caBytes)

	cert := tls.Certificate{Certificate: [][]byte{[]byte("test-cert")}}
	ci.SetCertificate(cert)

	cfg, err := tc.GetTLSConfig()
	require.NoError(t, err)
	assert.Empty(t, cfg.Certificates, "the certificate is read per handshake, never snapshotted")
	presented, err := cfg.GetClientCertificate(&tls.CertificateRequestInfo{})
	require.NoError(t, err)
	assert.Equal(t, cert, *presented)
}

func TestTLSConfig_GetTLSConfig_WithoutClientCert(t *testing.T) {
	ts := NewTrustStore(nil)
	ci := NewClientIdentity(tls.Certificate{})
	tc := NewTLSConfig(ts, ci)

	caBytes := generateTestCAPEM(t)
	ts.SetCA(caBytes)

	cfg, err := tc.GetTLSConfig()
	require.NoError(t, err)
	presented, err := cfg.GetClientCertificate(&tls.CertificateRequestInfo{})
	require.NoError(t, err)
	assert.Empty(t, presented.Certificate)
}

// A config built before a renewal presents the renewed certificate on its
// next handshake.
func TestTLSConfig_GetTLSConfig_PresentsRenewedCert(t *testing.T) {
	ts := NewTrustStore(generateTestCAPEM(t))
	ci := NewClientIdentity(tls.Certificate{Certificate: [][]byte{[]byte("first")}})
	cfg, err := NewTLSConfig(ts, ci).GetTLSConfig()
	require.NoError(t, err)

	renewed := tls.Certificate{Certificate: [][]byte{[]byte("renewed")}}
	ci.SetCertificate(renewed)

	presented, err := cfg.GetClientCertificate(&tls.CertificateRequestInfo{})
	require.NoError(t, err)
	assert.Equal(t, renewed, *presented)
}

func TestClientIdentity_Updated_ClosedBySetCertificate(t *testing.T) {
	ci := NewClientIdentity(tls.Certificate{})
	updated := ci.Updated()
	select {
	case <-updated:
		t.Fatal("Updated closed before SetCertificate")
	default:
	}

	ci.SetCertificate(tls.Certificate{Certificate: [][]byte{[]byte("next")}})
	select {
	case <-updated:
	default:
		t.Fatal("SetCertificate did not close Updated")
	}
	select {
	case <-ci.Updated():
		t.Fatal("the next Updated channel must wait for the next SetCertificate")
	default:
	}
}

// TestFIPSCurvePreferences_ExcludesX25519 is the FIPS 140-3 regression guard.
// X25519 is not SP 800-56A rev3 compliant and is excluded from Go's FIPS TLS
// mode, so it must never appear in any ztd TLS CurvePreferences list. Every
// ztd TLS configuration references FIPSCurvePreferences, so this single
// assertion covers the client (embed.go), server (gateway_certs.go), CLI
// mTLS (cli/auth/tls.go), and bootstrap transport (bootstrap.go) paths.
func TestFIPSCurvePreferences_ExcludesClassicalCurves(t *testing.T) {
	curves := FIPSCurvePreferences()
	assert.NotContains(t, curves, tls.X25519)
	assert.NotContains(t, curves, tls.CurveP256)
	assert.NotContains(t, curves, tls.CurveP384)
	assert.NotContains(t, curves, tls.CurveP521)
	assert.Contains(t, curves, tls.MLKEM1024)
	assert.Contains(t, curves, tls.SecP384r1MLKEM1024)
	assert.Contains(t, curves, tls.SecP256r1MLKEM768)
	assert.Contains(t, curves, tls.X25519MLKEM768)
}

// TestFIPSCurvePreferences_ReturnsCallerOwnedSlice verifies that each call
// returns a fresh, caller-owned slice: two calls produce distinct backing
// arrays and mutating one returned slice does not affect slices from other
// calls. This guards against replacing the fresh-slice implementation with
// shared package-level mutable storage.
func TestFIPSCurvePreferences_ReturnsCallerOwnedSlice(t *testing.T) {
	first := FIPSCurvePreferences()
	require.NotEmpty(t, first)
	second := FIPSCurvePreferences()
	require.NotEmpty(t, second)

	// Distinct backing arrays: the two slices must not share storage.
	require.NotSame(t, &first[0], &second[0],
		"FIPSCurvePreferences must return a fresh slice per call, not shared package-level storage")

	// Mutating one returned slice must not affect the other.
	originalSecond := append([]tls.CurveID(nil), second...)
	first[0] = tls.X25519
	assert.Equal(t, originalSecond, second,
		"mutating one returned slice must not affect slices from other calls")
}

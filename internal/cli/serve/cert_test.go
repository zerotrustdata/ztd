// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package serve

import (
	"crypto/mldsa"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"log/slog"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// testLogger returns a silent logger suitable for unit tests.
func testLogger() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

// generateTestCertPEM returns PEM-encoded certificate bytes for testing.
func generateTestCertPEM(t *testing.T, notBefore, notAfter time.Time) []byte {
	t.Helper()
	privKey, err := pqcrypto.GenerateKey()
	require.NoError(t, err)

	template := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		SignatureAlgorithm:    x509.MLDSA65,
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, &template, &template, privKey.PublicKey(), privKey)
	require.NoError(t, err)

	return pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: derBytes,
	})
}

// ---------------------------------------------------------------------------
// GenerateCSR
// ---------------------------------------------------------------------------

func TestGenerateCSR(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		csrPEM, privKey, err := GenerateCSR("test-operator")
		require.NoError(t, err)
		assert.NotEmpty(t, csrPEM)
		assert.NotNil(t, privKey)

		block, _ := pem.Decode([]byte(csrPEM))
		require.NotNil(t, block)
		assert.Equal(t, "CERTIFICATE REQUEST", block.Type)

		csr, err := x509.ParseCertificateRequest(block.Bytes)
		require.NoError(t, err)
		assert.Equal(t, "test-operator", csr.Subject.CommonName)
		assert.Equal(t, []string{"ztd"}, csr.Subject.Organization)

		mldsaPub, ok := privKey.Public().(*mldsa.PublicKey)
		require.True(t, ok)
		assert.Equal(t, pqcrypto.Parameters(), mldsaPub.Parameters())
		assert.Equal(t, x509.MLDSA65, csr.SignatureAlgorithm)
		assert.NotEqual(t, x509.Ed25519, csr.PublicKeyAlgorithm,
			"CSR must not use Ed25519 (excluded from Go FIPS TLS mode)")
	})

	t.Run("EmptyCommonName", func(t *testing.T) {
		csrPEM, privKey, err := GenerateCSR("")
		require.NoError(t, err)
		assert.NotEmpty(t, csrPEM)
		assert.NotNil(t, privKey)

		block, _ := pem.Decode([]byte(csrPEM))
		require.NotNil(t, block)
		csr, err := x509.ParseCertificateRequest(block.Bytes)
		require.NoError(t, err)
		assert.Empty(t, csr.Subject.CommonName)
	})

	t.Run("Uniqueness", func(t *testing.T) {
		csr1, key1, err := GenerateCSR("test")
		require.NoError(t, err)

		csr2, key2, err := GenerateCSR("test")
		require.NoError(t, err)

		assert.NotEqual(t, csr1, csr2, "two CSRs with same CN should differ due to random keys")
		assert.False(t, key1.Equal(key2), "private keys should be distinct")
	})
}

// ---------------------------------------------------------------------------
// LogCertBundle
// ---------------------------------------------------------------------------

func TestLogCertBundle(t *testing.T) {
	certPEM := generateTestCertPEM(t, time.Now(), time.Now().Add(365*24*time.Hour))

	privKey, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	keyPEM, err := pqcrypto.MarshalPrivateKeyPEM(privKey)
	require.NoError(t, err)

	tests := []struct {
		name     string
		label    string
		data     []byte
		wantLogs []string
		notLogs  []string
	}{
		{
			name:     "logs the details of a single certificate",
			label:    "test-bundle",
			data:     certPEM,
			wantLogs: []string{"bundle cert", "label=test-bundle", `subject="CN=test-ca"`, "cert_count=1"},
		},
		{
			name:     "logs every certificate of a multi-certificate bundle",
			label:    "multi-bundle",
			data:     append(certPEM, generateTestCertPEM(t, time.Now(), time.Now().Add(200*24*time.Hour))...),
			wantLogs: []string{"label=multi-bundle", "idx=1", "cert_count=2"},
		},
		{
			name:     "logs a zero count for empty data",
			label:    "empty",
			data:     []byte{},
			wantLogs: []string{"label=empty", "cert_count=0"},
			notLogs:  []string{"bundle cert"},
		},
		{
			name:     "reports a non-certificate PEM block and does not count it",
			label:    "mixed",
			data:     keyPEM,
			wantLogs: []string{"non-cert PEM block in bundle", "label=mixed", "cert_count=0"},
			notLogs:  []string{"bundle cert"},
		},
		{
			name:     "logs a zero count for nil data",
			label:    "nil",
			data:     nil,
			wantLogs: []string{"label=nil", "cert_count=0"},
			notLogs:  []string{"bundle cert"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger, sink := testutil.NewBufferLogger(t)
			LogCertBundle(logger, tt.label, tt.data)
			for _, want := range tt.wantLogs {
				assert.Contains(t, sink.String(), want)
			}
			for _, unwanted := range tt.notLogs {
				assert.NotContains(t, sink.String(), unwanted)
			}
		})
	}
}

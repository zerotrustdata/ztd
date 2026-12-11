// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package certs

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

type testMLDSAChain struct {
	rootPEM   []byte
	rootCert  *x509.Certificate
	interCert *x509.Certificate
	leafCert  *x509.Certificate
	tlsCert   tls.Certificate
}

func buildTestMLDSAChain(t *testing.T, dnsName string) testMLDSAChain {
	t.Helper()
	now := time.Now().UTC()

	rootKey, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)
	rootTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: constants.RootCACommonName},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		SignatureAlgorithm:    x509.MLDSA65,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, rootKey.PublicKey(), rootKey)
	require.NoError(t, err)
	rootCert, err := x509.ParseCertificate(rootDER)
	require.NoError(t, err)
	rootPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER})

	interKey, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)
	interTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "ztd Hub Intermediate CA"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		SignatureAlgorithm:    x509.MLDSA65,
	}
	interDER, err := x509.CreateCertificate(rand.Reader, interTmpl, rootCert, interKey.PublicKey(), rootKey)
	require.NoError(t, err)
	interCert, err := x509.ParseCertificate(interDER)
	require.NoError(t, err)

	leafKey, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)
	leafTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(3),
		Subject:               pkix.Name{CommonName: "operator-gateway"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:              []string{dnsName, "localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		BasicConstraintsValid: true,
		SignatureAlgorithm:    x509.MLDSA65,
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, interCert, leafKey.PublicKey(), interKey)
	require.NoError(t, err)
	leafCert, err := x509.ParseCertificate(leafDER)
	require.NoError(t, err)

	return testMLDSAChain{
		rootPEM:   rootPEM,
		rootCert:  rootCert,
		interCert: interCert,
		leafCert:  leafCert,
		tlsCert: tls.Certificate{
			Certificate: [][]byte{leafDER, interDER, rootDER},
			PrivateKey:  leafKey,
			Leaf:        leafCert,
		},
	}
}

func TestDeviceLinkKey_RoundTripAndValidation(t *testing.T) {
	chain := buildTestMLDSAChain(t, constants.GatewayInternalHostname)
	raw, minted, err := NewDeviceLinkKey(chain.rootPEM)
	require.NoError(t, err)
	assert.Contains(t, raw, constants.DeviceLinkKeyPrefix)

	parsed, err := ParseDeviceLinkKey("  " + raw + "\n")
	require.NoError(t, err)
	assert.Equal(t, minted.RootCAFingerprint, parsed.RootCAFingerprint)
	assert.Equal(t, minted.Secret, parsed.Secret)
	assert.Equal(t, minted.SecretHashHex(), parsed.SecretHashHex())
	assert.Len(t, parsed.KeyID(), 16)

	fpFromHex, err := ParseRootCAFingerprintHex(parsed.RootCAFingerprintHex())
	require.NoError(t, err)
	assert.Equal(t, parsed.RootCAFingerprint, fpFromHex)

	for name, bad := range map[string]string{
		"empty":          "",
		"wrong prefix":   "ztd_tok_abc",
		"truncated":      constants.DeviceLinkKeyPrefix + "AAAA",
		"zeroed payload": FormatDeviceLinkKey([sha256.Size]byte{}, minted.Secret),
		"zeroed secret":  FormatDeviceLinkKey(minted.RootCAFingerprint, [constants.DeviceLinkKeySecretBytes]byte{}),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseDeviceLinkKey(bad)
			require.ErrorIs(t, err, constants.ErrDeviceLinkKeyInvalid)
		})
	}
}

func TestVerifyPeerChainAgainstRootFingerprint_EnforcesPinnedRootAndMLDSA65(t *testing.T) {
	trusted := buildTestMLDSAChain(t, constants.GatewayInternalHostname)
	foreign := buildTestMLDSAChain(t, constants.GatewayInternalHostname)
	_, key, err := NewDeviceLinkKey(trusted.rootPEM)
	require.NoError(t, err)

	peers := []*x509.Certificate{trusted.leafCert, trusted.interCert, trusted.rootCert}
	require.NoError(t, VerifyPeerChainAgainstRootFingerprint(peers, key.RootCAFingerprint, constants.GatewayInternalHostname, time.Now()))

	t.Run("rejects foreign root CA", func(t *testing.T) {
		foreignPeers := []*x509.Certificate{foreign.leafCert, foreign.interCert, foreign.rootCert}
		err := VerifyPeerChainAgainstRootFingerprint(foreignPeers, key.RootCAFingerprint, constants.GatewayInternalHostname, time.Now())
		require.ErrorIs(t, err, constants.ErrDeviceLinkKeyCAMismatch)
	})

	t.Run("rejects server name mismatch", func(t *testing.T) {
		err := VerifyPeerChainAgainstRootFingerprint(peers, key.RootCAFingerprint, "unexpected.example", time.Now())
		require.ErrorIs(t, err, constants.ErrDeviceLinkKeyCAMismatch)
	})

	t.Run("rejects non-ML-DSA-65 chain", func(t *testing.T) {
		ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		tmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(9),
			Subject:               pkix.Name{CommonName: "ecdsa-root"},
			NotBefore:             time.Now().Add(-time.Minute),
			NotAfter:              time.Now().Add(time.Hour),
			KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
			ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			DNSNames:              []string{constants.GatewayInternalHostname},
			BasicConstraintsValid: true,
			IsCA:                  true,
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &ecKey.PublicKey, ecKey)
		require.NoError(t, err)
		ecCert, err := x509.ParseCertificate(der)
		require.NoError(t, err)
		ecFP := sha256.Sum256(ecCert.Raw)
		err = VerifyPeerChainAgainstRootFingerprint([]*x509.Certificate{ecCert}, ecFP, constants.GatewayInternalHostname, time.Now())
		require.ErrorIs(t, err, constants.ErrDeviceLinkKeyCAMismatch)
	})
}

func TestDeviceLinkTLSConfig_AuthenticatesLiveTLS13HandshakeWithoutCABundle(t *testing.T) {
	trusted := buildTestMLDSAChain(t, constants.GatewayInternalHostname)
	foreign := buildTestMLDSAChain(t, constants.GatewayInternalHostname)

	rawKey, _, err := NewDeviceLinkKey(trusted.rootPEM)
	require.NoError(t, err)
	parsedKey, err := ParseDeviceLinkKey(rawKey)
	require.NoError(t, err)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.TLS = &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: FIPSCurvePreferences(),
		Certificates:     []tls.Certificate{trusted.tlsCert},
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	goodClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: DeviceLinkTLSConfig(parsedKey.RootCAFingerprint, constants.GatewayInternalHostname),
		},
	}
	t.Cleanup(goodClient.CloseIdleConnections)

	resp, err := goodClient.Get(srv.URL)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	_, foreignKey, err := NewDeviceLinkKey(foreign.rootPEM)
	require.NoError(t, err)
	wrongClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: DeviceLinkTLSConfig(foreignKey.RootCAFingerprint, constants.GatewayInternalHostname),
		},
	}
	t.Cleanup(wrongClient.CloseIdleConnections)

	resp, err = wrongClient.Get(srv.URL)
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrDeviceLinkKeyCAMismatch)
}

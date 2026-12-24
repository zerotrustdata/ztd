// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
)

func TestBuildMTLSClient_MissingCertFile(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)

	_, err := BuildMTLSClient(fileSvc, cfg, 30*time.Second)
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrFailedToLoadClientCertificate)
}

func TestBuildMTLSClient_InvalidCertPair(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)

	certRel, err := fileSvc.RelFromAbs(cfg.CLICertFile())
	require.NoError(t, err)
	keyRel, err := fileSvc.RelFromAbs(cfg.CLIKeyFile())
	require.NoError(t, err)

	require.NoError(t, fileSvc.WriteFile(context.Background(), certRel, []byte("not a cert"), constants.PermFilePrivate))
	require.NoError(t, fileSvc.WriteFile(context.Background(), keyRel, []byte("not a key"), constants.PermFilePrivate))

	_, err = BuildMTLSClient(fileSvc, cfg, 30*time.Second)
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrFailedToLoadClientCertificate)
}

func TestBuildMTLSClient_MissingTrustBundle(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)

	privKey, err := pqcrypto.GenerateKey()
	require.NoError(t, err)

	template := x509.Certificate{
		SerialNumber:       big.NewInt(1),
		Subject:            pkix.Name{CommonName: "test"},
		NotBefore:          time.Now(),
		NotAfter:           time.Now().Add(time.Hour),
		SignatureAlgorithm: x509.MLDSA65,
	}
	certDER, err := x509.CreateCertificate(rand.Reader, &template, &template, privKey.PublicKey(), privKey)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	keyPEM, err := pqcrypto.MarshalPrivateKeyPEM(privKey)
	require.NoError(t, err)

	certRel, err := fileSvc.RelFromAbs(cfg.CLICertFile())
	require.NoError(t, err)

	require.NoError(t, fileSvc.WriteFile(context.Background(), certRel, certPEM, constants.PermFilePrivate))
	sealTestKey(t, fileSvc, cfg, cfg.CLIKeyFile(), keyPEM)

	_, err = BuildMTLSClient(fileSvc, cfg, 30*time.Second)
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrFailedToReadTrustBundle)
}

func TestBuildMTLSClient_InvalidTrustBundle(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)

	privKey, err := pqcrypto.GenerateKey()
	require.NoError(t, err)

	template := x509.Certificate{
		SerialNumber:       big.NewInt(1),
		Subject:            pkix.Name{CommonName: "test"},
		NotBefore:          time.Now(),
		NotAfter:           time.Now().Add(time.Hour),
		SignatureAlgorithm: x509.MLDSA65,
	}
	certDER, err := x509.CreateCertificate(rand.Reader, &template, &template, privKey.PublicKey(), privKey)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	keyPEM, err := pqcrypto.MarshalPrivateKeyPEM(privKey)
	require.NoError(t, err)

	certRel, err := fileSvc.RelFromAbs(cfg.CLICertFile())
	require.NoError(t, err)

	require.NoError(t, fileSvc.WriteFile(context.Background(), certRel, certPEM, constants.PermFilePrivate))
	sealTestKey(t, fileSvc, cfg, cfg.CLIKeyFile(), keyPEM)

	require.NoError(t, fileSvc.WriteFile(context.Background(), cfg.DefaultTrustBundleRelPath(), []byte("not a cert"), constants.PermFilePublic))

	_, err = BuildMTLSClient(fileSvc, cfg, 30*time.Second)
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrCAParseFailed)
}

func TestBuildMTLSClient_ValidCertsAndBundle(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)
	writeTestCLICert(t, fileSvc, cfg)

	caCertPEM, _ := generateTestCertificateWithSPIFFE(t, "test-ca", time.Now().Add(time.Hour))
	require.NoError(t, fileSvc.WriteFile(context.Background(), cfg.DefaultTrustBundleRelPath(), []byte(caCertPEM), constants.PermFilePublic))

	client, err := BuildMTLSClient(fileSvc, cfg, 30*time.Second)
	require.NoError(t, err)
	require.NotNil(t, client)

	transport, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	tlsConfig := transport.TLSClientConfig
	require.NotNil(t, tlsConfig)
	assert.Empty(t, tlsConfig.Certificates, "the CLI certificate is read per handshake, not snapshotted")
	require.NotNil(t, tlsConfig.GetClientCertificate)
	presented, err := tlsConfig.GetClientCertificate(&tls.CertificateRequestInfo{})
	require.NoError(t, err)
	assert.Len(t, presented.Certificate, 1)
	assert.NotNil(t, tlsConfig.RootCAs)
	assert.Equal(t, uint16(0x0304), tlsConfig.MinVersion) // tls.VersionTLS13
	assert.Equal(t, 30*time.Second, client.Timeout)
	assert.NotContains(t, tlsConfig.CurvePreferences, tls.X25519,
		"CLI mTLS must not use X25519 (excluded from Go's FIPS TLS mode)")
	assert.Contains(t, tlsConfig.CurvePreferences, tls.X25519MLKEM768)

	// The mTLS transport must use the IPv4-only dialer so `localhost`
	// resolves to 127.0.0.1 on Windows (where the OS resolver returns ::1
	// first and the IDE port-forward only listens on IPv4). A non-nil
	// DialContext that rejects a literal IPv6 address proves the IPv4
	// dialer is wired in.
	require.NotNil(t, transport.DialContext, "BuildMTLSClient transport must set an IPv4 DialContext")
	_, dialErr := transport.DialContext(context.Background(), "tcp", "[::1]:8443")
	require.Error(t, dialErr, "BuildMTLSClient dialer must reject literal IPv6 addresses (IPv4 only)")
	assert.ErrorIs(t, dialErr, constants.ErrNetworkIPv4Unavailable)
}

func TestBuildMTLSClient_ZeroTimeoutForSSEStreaming(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)
	writeTestCLICert(t, fileSvc, cfg)

	caCertPEM, _ := generateTestCertificateWithSPIFFE(t, "test-ca", time.Now().Add(time.Hour))
	require.NoError(t, fileSvc.WriteFile(context.Background(), cfg.DefaultTrustBundleRelPath(), []byte(caCertPEM), constants.PermFilePublic))

	client, err := BuildMTLSClient(fileSvc, cfg, 0)
	require.NoError(t, err)
	require.NotNil(t, client)
	assert.Equal(t, time.Duration(0), client.Timeout)
}

func TestBuildCLISessionMTLSClient_AttachesCLISessionHeader(t *testing.T) {
	fileSvc, cfg := newAuthTestEnv(t)
	writeTestCLICert(t, fileSvc, cfg)

	caCertPEM, _ := generateTestCertificateWithSPIFFE(t, "test-ca", time.Now().Add(time.Hour))
	require.NoError(t, fileSvc.WriteFile(context.Background(), cfg.DefaultTrustBundleRelPath(), []byte(caCertPEM), constants.PermFilePublic))
	require.NoError(t, SaveCredentials(fileSvc, cfg, &Credentials{
		UserID:       "user-1",
		CLISessionID: "cli-sess-mcp-42",
	}))

	client, err := BuildCLISessionMTLSClient(fileSvc, cfg, 30*time.Second)
	require.NoError(t, err)
	require.NotNil(t, client)

	wrapped, ok := client.Transport.(*cliSessionHeaderTransport)
	require.True(t, ok, "BuildCLISessionMTLSClient must wrap transport with CLI session header injector")
	assert.Equal(t, "cli-sess-mcp-42", wrapped.cliSessionID)

	var gotHeader string
	wrapped.base = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		gotHeader = req.Header.Get(constants.HeaderCLISessionID)
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: make(http.Header)}, nil
	})
	resp, err := client.Get("https://127.0.0.1:8443/mcp")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "cli-sess-mcp-42", gotHeader)
}

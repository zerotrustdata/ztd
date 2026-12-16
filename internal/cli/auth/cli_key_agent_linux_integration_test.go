// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build linux && integration

package auth

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/governance"
	"github.com/zerotrustdata/ztd/internal/pkg/certutil"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestCLIKeyAgent_InMemorySignerCompletesTLS13HandshakeAndCLIApproval(t *testing.T) {
	ctx, cancel := context.WithCancel(testutil.Context(t))
	defer cancel()

	sockDir := testutil.TempDir(t)
	sockPath := filepath.Join(sockDir, "cli-agent.sock")

	errCh := make(chan error, 1)
	go func() {
		errCh <- ServeCLIKeyAgent(ctx, sockPath)
	}()

	client := newCLIKeyAgentClient(sockPath, dialCLIKeyAgentSocket)

	// Wait for the agent socket to answer ping.
	deadline := time.Now().Add(2 * time.Second)
	for {
		resp, err := client.send(cliAgentRequest{Op: cliAgentOpPing})
		if err == nil && resp.OK {
			break
		}
		require.True(t, time.Now().Before(deadline), "cli key agent did not become ready")
		time.Sleep(10 * time.Millisecond)
	}

	// Generate a CA + CLI ML-DSA-65 certificate and store ONLY the seed in agent RAM.
	caKey, caCert := generateTestCAWithKey(t, "agent-test-ca")
	cliKey, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	spiffeURI, err := url.Parse("spiffe://ztd.local/cli/user-1/cli-sess-1")
	require.NoError(t, err)
	cliTmpl := &x509.Certificate{
		SerialNumber:       big.NewInt(10),
		Subject:            pkix.Name{CommonName: "ztd-cli-agent-test"},
		NotBefore:          time.Now().Add(-time.Minute),
		NotAfter:           time.Now().Add(time.Hour),
		KeyUsage:           x509.KeyUsageDigitalSignature,
		ExtKeyUsage:        []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		URIs:               []*url.URL{spiffeURI},
		SignatureAlgorithm: x509.MLDSA65,
	}
	cliDER, err := x509.CreateCertificate(rand.Reader, cliTmpl, caCert, cliKey.PublicKey(), caKey)
	require.NoError(t, err)
	cliCertPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cliDER})

	seed := cliKey.Bytes()
	storeResp, err := client.send(cliAgentRequest{
		Op:        cliAgentOpStore,
		SeedB64:   base64.StdEncoding.EncodeToString(seed),
		ExpiresAt: cliTmpl.NotAfter.UTC().Format(time.RFC3339Nano),
	})
	require.NoError(t, err)
	require.True(t, storeResp.OK)

	// Load the remote crypto.Signer from the agent — raw private key never leaves agent memory.
	signer, err := loadAgentCLISigner(sockPath)
	require.NoError(t, err)
	tlsCert, err := buildTLSCertificateFromSigner(cliCertPEM, signer)
	require.NoError(t, err)

	// 1. Verify a real TLS 1.3 post-quantum ML-DSA-65 mTLS handshake works with agentCLISigner.
	srvKey, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	srvTmpl := &x509.Certificate{
		SerialNumber:       big.NewInt(11),
		Subject:            pkix.Name{CommonName: "localhost"},
		DNSNames:           []string{"localhost"},
		NotBefore:          time.Now().Add(-time.Minute),
		NotAfter:           time.Now().Add(time.Hour),
		KeyUsage:           x509.KeyUsageDigitalSignature,
		ExtKeyUsage:        []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		SignatureAlgorithm: x509.MLDSA65,
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, srvKey.PublicKey(), caKey)
	require.NoError(t, err)
	caPool := x509.NewCertPool()
	caPool.AddCert(caCert)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !assert.NotNil(t, r.TLS) || !assert.NotEmpty(t, r.TLS.PeerCertificates) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		assert.Equal(t, spiffeURI.String(), r.TLS.PeerCertificates[0].URIs[0].String())
		w.WriteHeader(http.StatusOK)
	}))
	srv.TLS = &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: certs.FIPSCurvePreferences(),
		ClientAuth:       tls.RequireAndVerifyClientCert,
		ClientCAs:        caPool,
		Certificates:     []tls.Certificate{{Certificate: [][]byte{srvDER}, PrivateKey: srvKey}},
	}
	srv.StartTLS()
	defer srv.Close()

	httpClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				MinVersion:       tls.VersionTLS13,
				CurvePreferences: certs.FIPSCurvePreferences(),
				RootCAs:          caPool,
				ServerName:       "localhost",
				Certificates:     []tls.Certificate{tlsCert},
			},
		},
	}
	resp, err := httpClient.Get(srv.URL)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	// 2. Verify CLI L3 approval signing works through agentCLISigner.
	txHash := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	proof, err := governance.SignCLIApproval(txHash, &tlsCert)
	require.NoError(t, err)
	assert.NotEmpty(t, proof.GetCliSignature())

	// 3. Verify CLI reinstatement proof-of-possession signing works through agentCLISigner.
	sig, err := signPossessionProof(signer, certutil.CLIReinstateProofDigest("cli-sess-1", "dummy-csr"), constants.ErrCLIReinstateProofInvalid)
	require.NoError(t, err)
	assert.NotEmpty(t, sig)

	// 4. Delete zeroes memory and shuts down the agent cleanly.
	require.NoError(t, deleteAgentCLIKey(sockPath))
	select {
	case serveErr := <-errCh:
		require.NoError(t, serveErr)
	case <-time.After(2 * time.Second):
		t.Fatal("cli key agent did not exit after delete")
	}

	_, err = loadAgentCLISigner(sockPath)
	require.ErrorIs(t, err, constants.ErrCLIKeyNotFound)
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package pqcrypto

import (
	"crypto/mldsa"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMLDSA65KeyRoundTripAndSignVerify(t *testing.T) {
	t.Parallel()

	priv, err := GenerateKey()
	require.NoError(t, err)
	pub := priv.PublicKey()

	assert.Len(t, priv.Bytes(), SeedSize)
	assert.Len(t, pub.Bytes(), PublicKeySize)
	assert.Len(t, KeyID(pub), 64)

	restored, err := NewPrivateKeyFromSeed(priv.Bytes())
	require.NoError(t, err)
	assert.True(t, priv.Equal(restored))
	assert.Equal(t, KeyID(pub), KeyID(restored.PublicKey()))

	fromHex, err := ParsePrivateKeyHex(EncodePrivateKeyHex(priv))
	require.NoError(t, err)
	assert.True(t, priv.Equal(fromHex))

	pubFromHex, err := ParsePublicKeyHex(EncodePublicKeyHex(pub))
	require.NoError(t, err)
	assert.True(t, pub.Equal(pubFromHex))

	msg := []byte("ztd post-quantum governance payload")
	sig, err := Sign(priv, msg)
	require.NoError(t, err)
	assert.Len(t, sig, SignatureSize)
	assert.True(t, Verify(pub, msg, sig))
	assert.False(t, Verify(pub, []byte("tampered"), sig))

	sigHex, err := SignHex(priv, msg)
	require.NoError(t, err)
	assert.True(t, VerifyHex(pub, msg, sigHex))

	pemBytes, err := MarshalPrivateKeyPEM(priv)
	require.NoError(t, err)
	parsedPriv, err := ParsePrivateKeyPEM(pemBytes)
	require.NoError(t, err)
	assert.True(t, priv.Equal(parsedPriv))
}

func TestMLDSA65RejectsOtherParameterSets(t *testing.T) {
	t.Parallel()

	k44, err := mldsa.GenerateKey(mldsa.MLDSA44())
	require.NoError(t, err)
	_, ok := IsMLDSA65PrivateKey(k44)
	assert.False(t, ok)
	_, ok = IsMLDSA65PublicKey(k44.PublicKey())
	assert.False(t, ok)

	_, err = MarshalPrivateKeyPKCS8(k44)
	require.Error(t, err)
	assert.False(t, Verify(k44.PublicKey(), []byte("msg"), make([]byte, SignatureSize)))
}

func TestMLDSA65X509AndTLS13MLKEM1024Handshake(t *testing.T) {
	t.Parallel()

	caKey, err := GenerateKey()
	require.NoError(t, err)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "ztd Test ML-DSA-65 Root CA"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		SignatureAlgorithm:    x509.MLDSA65,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, caKey.PublicKey(), caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)
	assert.Equal(t, x509.MLDSA65, caCert.SignatureAlgorithm)
	assert.Equal(t, x509.MLDSA, caCert.PublicKeyAlgorithm)

	srvKey, err := GenerateKey()
	require.NoError(t, err)
	srvTmpl := &x509.Certificate{
		SerialNumber:       big.NewInt(2),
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

	srvCertPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER})
	srvKeyPEM, err := MarshalPrivateKeyPEM(srvKey)
	require.NoError(t, err)
	tlsCert, err := tls.X509KeyPair(srvCertPEM, srvKeyPEM)
	require.NoError(t, err)

	pool := x509.NewCertPool()
	pool.AddCert(caCert)

	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	srv := tls.Server(c1, &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: []tls.CurveID{tls.MLKEM1024},
		Certificates:     []tls.Certificate{tlsCert},
	})
	cli := tls.Client(c2, &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: []tls.CurveID{tls.MLKEM1024},
		ServerName:       "localhost",
		RootCAs:          pool,
	})

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Handshake() }()
	require.NoError(t, cli.Handshake())
	require.NoError(t, <-errCh)

	state := cli.ConnectionState()
	assert.Equal(t, uint16(tls.VersionTLS13), state.Version)
	assert.Equal(t, tls.MLKEM1024, state.CurveID)
}

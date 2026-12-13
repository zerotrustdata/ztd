// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package certs

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
)

const (
	deviceLinkKeyRawLen        = 1 + sha256.Size + constants.DeviceLinkKeySecretBytes
	deviceLinkKeySecretHashTag = "ztd-device-link-key-v1:"
)

// DeviceLinkKey is a parsed JIT one-time device link key. It embeds the
// Gateway Root CA DER SHA-256 fingerprint for TLS 1.3 handshake pinning
// without a prior CA bundle pull, together with a 256-bit one-time secret.
type DeviceLinkKey struct {
	RootCAFingerprint [sha256.Size]byte
	Secret            [constants.DeviceLinkKeySecretBytes]byte
}

// RootCAFingerprintHex returns the lowercase SHA-256 hex of the pinned Root CA.
func (k DeviceLinkKey) RootCAFingerprintHex() string {
	return hex.EncodeToString(k.RootCAFingerprint[:])
}

// SecretHashHex returns the domain-separated SHA-256 hex of the one-time secret.
// The Gateway persists only this digest, never the raw secret.
func (k DeviceLinkKey) SecretHashHex() string {
	h := sha256.New()
	_, _ = h.Write([]byte(deviceLinkKeySecretHashTag))
	_, _ = h.Write(k.Secret[:])
	sum := h.Sum(nil)
	return hex.EncodeToString(sum)
}

// KeyID returns a non-secret 16-hex prefix of SecretHashHex suitable for logs
// and operator display without exposing the secret.
func (k DeviceLinkKey) KeyID() string {
	return k.SecretHashHex()[:16]
}

// RootCAFingerprintFromPEM extracts and validates the self-signed ML-DSA-65
// Root CA certificate from rootCAPEM and returns its DER SHA-256 fingerprint.
func RootCAFingerprintFromPEM(rootCAPEM []byte) ([sha256.Size]byte, error) {
	var zero [sha256.Size]byte
	rest := rootCAPEM
	for len(rest) > 0 {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return zero, fmt.Errorf("%w: %w", constants.ErrCAParseFailed, err)
		}
		if !cert.IsCA || !bytes.Equal(cert.RawIssuer, cert.RawSubject) {
			continue
		}
		if cert.SignatureAlgorithm != x509.MLDSA65 {
			return zero, fmt.Errorf("%w: root CA uses %s", constants.ErrCAParseFailed, cert.SignatureAlgorithm)
		}
		if err := cert.CheckSignatureFrom(cert); err != nil {
			return zero, fmt.Errorf("%w: root CA signature: %w", constants.ErrCAParseFailed, err)
		}
		return sha256.Sum256(cert.Raw), nil
	}
	return zero, constants.ErrCAParseFailed
}

// FormatDeviceLinkKey encodes a Root CA SHA-256 fingerprint and a 256-bit
// one-time secret into the canonical ztd_dlk_ compact wire representation.
func FormatDeviceLinkKey(rootCAFingerprint [sha256.Size]byte, secret [constants.DeviceLinkKeySecretBytes]byte) string {
	var raw [deviceLinkKeyRawLen]byte
	raw[0] = constants.DeviceLinkKeyVersion
	copy(raw[1:1+sha256.Size], rootCAFingerprint[:])
	copy(raw[1+sha256.Size:], secret[:])
	return constants.DeviceLinkKeyPrefix + base64.RawURLEncoding.EncodeToString(raw[:])
}

// NewDeviceLinkKey mints a fresh one-time device link key bound to rootCAPEM.
func NewDeviceLinkKey(rootCAPEM []byte) (string, DeviceLinkKey, error) {
	rootFP, err := RootCAFingerprintFromPEM(rootCAPEM)
	if err != nil {
		return "", DeviceLinkKey{}, err
	}
	var secret [constants.DeviceLinkKeySecretBytes]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", DeviceLinkKey{}, fmt.Errorf("%w: %w", constants.ErrDeviceLinkKeyGenerationFailed, err)
	}
	key := DeviceLinkKey{
		RootCAFingerprint: rootFP,
		Secret:            secret,
	}
	return FormatDeviceLinkKey(rootFP, secret), key, nil
}

// ParseDeviceLinkKey parses and validates a compact ztd_dlk_ device link key.
func ParseDeviceLinkKey(raw string) (DeviceLinkKey, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, constants.DeviceLinkKeyPrefix) {
		return DeviceLinkKey{}, constants.ErrDeviceLinkKeyInvalid
	}
	encoded := strings.TrimPrefix(trimmed, constants.DeviceLinkKeyPrefix)
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(decoded) != deviceLinkKeyRawLen {
		return DeviceLinkKey{}, constants.ErrDeviceLinkKeyInvalid
	}
	if decoded[0] != constants.DeviceLinkKeyVersion {
		return DeviceLinkKey{}, constants.ErrDeviceLinkKeyInvalid
	}
	var key DeviceLinkKey
	copy(key.RootCAFingerprint[:], decoded[1:1+sha256.Size])
	copy(key.Secret[:], decoded[1+sha256.Size:])
	var zeroFP [sha256.Size]byte
	var zeroSecret [constants.DeviceLinkKeySecretBytes]byte
	if key.RootCAFingerprint == zeroFP || key.Secret == zeroSecret {
		return DeviceLinkKey{}, constants.ErrDeviceLinkKeyInvalid
	}
	return key, nil
}

// ParseRootCAFingerprintHex decodes a 64-character lowercase SHA-256 hex Root CA fingerprint.
func ParseRootCAFingerprintHex(fpHex string) ([sha256.Size]byte, error) {
	var out [sha256.Size]byte
	if len(fpHex) != sha256.Size*2 || strings.ToLower(fpHex) != fpHex {
		return out, constants.ErrDeviceLinkKeyInvalid
	}
	b, err := hex.DecodeString(fpHex)
	if err != nil || len(b) != sha256.Size {
		return out, constants.ErrDeviceLinkKeyInvalid
	}
	copy(out[:], b)
	var zero [sha256.Size]byte
	if out == zero {
		return out, constants.ErrDeviceLinkKeyInvalid
	}
	return out, nil
}

// DeviceLinkTLSConfig returns a TLS 1.3 client configuration that verifies the
// Gateway's certificate chain against rootCAFingerprint during the handshake,
// requiring ML-DSA-65 across the chain and matching serverName without needing
// a pre-fetched CA bundle file on disk.
func DeviceLinkTLSConfig(rootCAFingerprint [sha256.Size]byte, serverName string) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		CurvePreferences:   FIPSCurvePreferences(),
		ServerName:         serverName,
		InsecureSkipVerify: true, // #nosec G402 -- VerifyConnection pins the Gateway Root CA SHA-256 from the Device Link Key and enforces full ML-DSA-65 chain + ServerName verification
		VerifyConnection: func(cs tls.ConnectionState) error {
			return VerifyPeerChainAgainstRootFingerprint(cs.PeerCertificates, rootCAFingerprint, serverName, time.Now())
		},
	}
}

// VerifyPeerChainAgainstRootFingerprint verifies that peerCerts chains from
// leaf peerCerts[0] to a self-signed ML-DSA-65 Root CA in peerCerts whose DER
// SHA-256 equals rootCAFingerprint, valid for serverName and ServerAuth at now.
func VerifyPeerChainAgainstRootFingerprint(peerCerts []*x509.Certificate, rootCAFingerprint [sha256.Size]byte, serverName string, now time.Time) error {
	if len(peerCerts) == 0 {
		return fmt.Errorf("%w: empty peer certificate chain", constants.ErrDeviceLinkKeyCAMismatch)
	}
	var matchedRoot *x509.Certificate
	intermediates := x509.NewCertPool()
	for i, cert := range peerCerts {
		if cert == nil {
			return fmt.Errorf("%w: nil certificate in peer chain", constants.ErrDeviceLinkKeyCAMismatch)
		}
		if cert.SignatureAlgorithm != x509.MLDSA65 {
			return fmt.Errorf("%w: certificate %d uses %s instead of ML-DSA-65", constants.ErrDeviceLinkKeyCAMismatch, i, cert.SignatureAlgorithm)
		}
		if cert.IsCA && bytes.Equal(cert.RawIssuer, cert.RawSubject) {
			if sha256.Sum256(cert.Raw) == rootCAFingerprint {
				if err := cert.CheckSignatureFrom(cert); err != nil {
					return fmt.Errorf("%w: pinned root CA signature: %w", constants.ErrDeviceLinkKeyCAMismatch, err)
				}
				matchedRoot = cert
				continue
			}
		}
		if i > 0 {
			intermediates.AddCert(cert)
		}
	}
	if matchedRoot == nil {
		return fmt.Errorf("%w: gateway chain does not contain the pinned root CA", constants.ErrDeviceLinkKeyCAMismatch)
	}
	roots := x509.NewCertPool()
	roots.AddCert(matchedRoot)
	chains, err := peerCerts[0].Verify(x509.VerifyOptions{
		DNSName:       serverName,
		Roots:         roots,
		Intermediates: intermediates,
		CurrentTime:   now,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrDeviceLinkKeyCAMismatch, err)
	}
	for _, chain := range chains {
		for _, c := range chain {
			if c.SignatureAlgorithm != x509.MLDSA65 {
				return fmt.Errorf("%w: verified chain certificate uses %s", constants.ErrDeviceLinkKeyCAMismatch, c.SignatureAlgorithm)
			}
		}
	}
	return nil
}

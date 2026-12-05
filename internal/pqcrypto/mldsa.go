// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package pqcrypto centralizes ztd's post-quantum cryptographic primitives
// (FIPS 204 ML-DSA-65) for PKI, mTLS, governance signatures, audit chains,
// compliance evidence, and public-feed authentication.
package pqcrypto

import (
	"crypto"
	"crypto/mldsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"

	"github.com/zerotrustdata/ztd/internal/constants"
)

const (
	// AlgorithmName is the canonical wire/metadata identifier for ML-DSA-65.
	AlgorithmName = "ml-dsa-65"

	// SeedSize is the length in bytes of an ML-DSA private key seed.
	SeedSize = mldsa.PrivateKeySize // 32

	// PublicKeySize is the length in bytes of an encoded ML-DSA-65 public key.
	PublicKeySize = mldsa.MLDSA65PublicKeySize // 1952

	// SignatureSize is the length in bytes of an ML-DSA-65 signature.
	SignatureSize = mldsa.MLDSA65SignatureSize // 3309

	// PrivateKeyPEMType is the PKCS#8 PEM block type for ML-DSA-65 private keys.
	PrivateKeyPEMType = "PRIVATE KEY"
)

// Parameters returns the canonical ML-DSA-65 parameter set (NIST Level 3).
func Parameters() mldsa.Parameters {
	return mldsa.MLDSA65()
}

// GenerateKey generates a new random ML-DSA-65 private key.
func GenerateKey() (*mldsa.PrivateKey, error) {
	return mldsa.GenerateKey(mldsa.MLDSA65())
}

// NewPrivateKeyFromSeed reconstructs an ML-DSA-65 private key from a 32-byte seed.
func NewPrivateKeyFromSeed(seed []byte) (*mldsa.PrivateKey, error) {
	if len(seed) != SeedSize {
		return nil, fmt.Errorf("pqcrypto: invalid ML-DSA-65 seed length %d (expected %d): %w", len(seed), SeedSize, constants.ErrValidationFailed)
	}
	return mldsa.NewPrivateKey(mldsa.MLDSA65(), seed)
}

// ParsePrivateKeyHex decodes a hex-encoded 32-byte ML-DSA-65 seed.
func ParsePrivateKeyHex(seedHex string) (*mldsa.PrivateKey, error) {
	seed, err := hex.DecodeString(seedHex)
	if err != nil {
		return nil, fmt.Errorf("pqcrypto: decode ML-DSA-65 seed hex: %w: %w", constants.ErrValidationFailed, err)
	}
	defer clear(seed)
	return NewPrivateKeyFromSeed(seed)
}

// EncodePrivateKeyHex encodes an ML-DSA-65 private key's 32-byte seed as lowercase hex.
func EncodePrivateKeyHex(key *mldsa.PrivateKey) string {
	if key == nil {
		return ""
	}
	seed := key.Bytes()
	defer clear(seed)
	return hex.EncodeToString(seed)
}

// NewPublicKey parses raw ML-DSA-65 public key bytes (1952 bytes).
func NewPublicKey(raw []byte) (*mldsa.PublicKey, error) {
	if len(raw) != PublicKeySize {
		return nil, fmt.Errorf("pqcrypto: invalid ML-DSA-65 public key length %d (expected %d): %w", len(raw), PublicKeySize, constants.ErrValidationFailed)
	}
	return mldsa.NewPublicKey(mldsa.MLDSA65(), raw)
}

// ParsePublicKeyHex decodes a hex-encoded ML-DSA-65 public key.
func ParsePublicKeyHex(pubHex string) (*mldsa.PublicKey, error) {
	raw, err := hex.DecodeString(pubHex)
	if err != nil {
		return nil, fmt.Errorf("pqcrypto: decode ML-DSA-65 public key hex: %w: %w", constants.ErrValidationFailed, err)
	}
	return NewPublicKey(raw)
}

// EncodePublicKeyHex encodes an ML-DSA-65 public key as lowercase hex.
func EncodePublicKeyHex(pub *mldsa.PublicKey) string {
	if pub == nil {
		return ""
	}
	return hex.EncodeToString(pub.Bytes())
}

// KeyID returns the canonical 64-character lowercase hex identifier for an
// ML-DSA-65 public key: SHA-256 over the raw public key bytes.
func KeyID(pub *mldsa.PublicKey) string {
	if pub == nil {
		return ""
	}
	digest := sha256.Sum256(pub.Bytes())
	return hex.EncodeToString(digest[:])
}

// Sign signs message using pure FIPS 204 ML-DSA-65.
func Sign(key *mldsa.PrivateKey, message []byte) ([]byte, error) {
	if key == nil {
		return nil, fmt.Errorf("pqcrypto: signing key is nil: %w", constants.ErrValidationFailed)
	}
	if key.PublicKey().Parameters() != mldsa.MLDSA65() {
		return nil, fmt.Errorf("pqcrypto: signing key must use ML-DSA-65 (got %s): %w", key.PublicKey().Parameters().String(), constants.ErrValidationFailed)
	}
	return key.Sign(nil, message, nil)
}

// SignHex signs message using ML-DSA-65 and returns the lowercase hex signature.
func SignHex(key *mldsa.PrivateKey, message []byte) (string, error) {
	sig, err := Sign(key, message)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(sig), nil
}

// Verify checks an ML-DSA-65 signature over message.
func Verify(pub *mldsa.PublicKey, message, signature []byte) bool {
	if pub == nil || pub.Parameters() != mldsa.MLDSA65() || len(signature) != SignatureSize {
		return false
	}
	return mldsa.Verify(pub, message, signature, nil) == nil
}

// VerifyHex decodes a hex signature and checks it with ML-DSA-65.
func VerifyHex(pub *mldsa.PublicKey, message []byte, sigHex string) bool {
	sig, err := hex.DecodeString(sigHex)
	if err != nil {
		return false
	}
	return Verify(pub, message, sig)
}

// IsMLDSA65PublicKey checks that pub is a non-nil *mldsa.PublicKey using ML-DSA-65.
func IsMLDSA65PublicKey(pub crypto.PublicKey) (*mldsa.PublicKey, bool) {
	k, ok := pub.(*mldsa.PublicKey)
	if !ok || k == nil || k.Parameters() != mldsa.MLDSA65() {
		return nil, false
	}
	return k, true
}

// IsMLDSA65PrivateKey checks that priv is a non-nil *mldsa.PrivateKey using ML-DSA-65.
func IsMLDSA65PrivateKey(priv crypto.PrivateKey) (*mldsa.PrivateKey, bool) {
	k, ok := priv.(*mldsa.PrivateKey)
	if !ok || k == nil || k.PublicKey().Parameters() != mldsa.MLDSA65() {
		return nil, false
	}
	return k, true
}

// MarshalPrivateKeyPKCS8 encodes an ML-DSA-65 private key as PKCS#8 DER.
func MarshalPrivateKeyPKCS8(key *mldsa.PrivateKey) ([]byte, error) {
	if _, ok := IsMLDSA65PrivateKey(key); !ok {
		return nil, fmt.Errorf("pqcrypto: private key must be ML-DSA-65: %w", constants.ErrKeyParseFailed)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("pqcrypto: marshal PKCS#8 private key: %w: %w", constants.ErrKeyParseFailed, err)
	}
	return der, nil
}

// ParsePrivateKeyPKCS8 parses a PKCS#8 DER-encoded ML-DSA-65 private key.
func ParsePrivateKeyPKCS8(der []byte) (*mldsa.PrivateKey, error) {
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("pqcrypto: parse PKCS#8 private key: %w: %w", constants.ErrKeyParseFailed, err)
	}
	key, ok := IsMLDSA65PrivateKey(parsed)
	if !ok {
		return nil, fmt.Errorf("pqcrypto: expected ML-DSA-65 private key: %w", constants.ErrKeyParseFailed)
	}
	return key, nil
}

// MarshalPrivateKeyPEM encodes an ML-DSA-65 private key as PKCS#8 PEM ("PRIVATE KEY").
func MarshalPrivateKeyPEM(key *mldsa.PrivateKey) ([]byte, error) {
	der, err := MarshalPrivateKeyPKCS8(key)
	if err != nil {
		return nil, err
	}
	defer clear(der)
	return pem.EncodeToMemory(&pem.Block{
		Type:  PrivateKeyPEMType,
		Bytes: der,
	}), nil
}

// ParsePrivateKeyPEM decodes a PKCS#8 PEM-encoded ML-DSA-65 private key.
func ParsePrivateKeyPEM(pemBytes []byte) (*mldsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("pqcrypto: decode private key PEM: %w", constants.ErrPEMDecodeFailed)
	}
	if block.Type != PrivateKeyPEMType {
		return nil, fmt.Errorf("pqcrypto: unexpected PEM block %q (expected %q): %w", block.Type, PrivateKeyPEMType, constants.ErrInvalidPEMType)
	}
	return ParsePrivateKeyPKCS8(block.Bytes)
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package report

import (
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/compliance/catalog"
	compliancev1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/compliance/v1"
)

type ComplianceReportSigningIdentity struct {
	metadata   *compliancev1.ComplianceReportSigningKeyMetadata
	privateKey *mldsa.PrivateKey
}

func NewComplianceReportSigningIdentity(metadata *compliancev1.ComplianceReportSigningKeyMetadata, privateKey *mldsa.PrivateKey) (*ComplianceReportSigningIdentity, error) {
	if err := validateComplianceReportSigningKeyMetadata(metadata); err != nil {
		return nil, err
	}
	if _, ok := pqcrypto.IsMLDSA65PrivateKey(privateKey); !ok {
		return nil, fmt.Errorf("%w: ML-DSA-65 private key is invalid", constants.ErrReportSignatureFailed)
	}
	publicKey := privateKey.PublicKey()
	if metadata.PublicKeySha256 != pqcrypto.KeyID(publicKey) {
		return nil, fmt.Errorf("%w: signing key metadata does not match private key", constants.ErrReportSignatureFailed)
	}
	return &ComplianceReportSigningIdentity{
		metadata:   proto.Clone(metadata).(*compliancev1.ComplianceReportSigningKeyMetadata),
		privateKey: privateKey,
	}, nil
}

// Metadata returns a copy of the signing key metadata bound to this identity.
func (i *ComplianceReportSigningIdentity) Metadata() *compliancev1.ComplianceReportSigningKeyMetadata {
	if i == nil || i.metadata == nil {
		return nil
	}
	return proto.Clone(i.metadata).(*compliancev1.ComplianceReportSigningKeyMetadata)
}

// PublicKeyHex returns the lowercase hex ML-DSA-65 public key that verifies this
// identity's signatures.
func (i *ComplianceReportSigningIdentity) PublicKeyHex() (string, error) {
	if i == nil {
		return "", fmt.Errorf("%w: signing identity is unavailable", constants.ErrReportSignatureFailed)
	}
	if _, ok := pqcrypto.IsMLDSA65PrivateKey(i.privateKey); !ok {
		return "", fmt.Errorf("%w: signing identity is unavailable", constants.ErrReportSignatureFailed)
	}
	return pqcrypto.EncodePublicKeyHex(i.privateKey.PublicKey()), nil
}

func (i *ComplianceReportSigningIdentity) SignSHA256(digest string) (*compliancev1.ReportSignature, error) {
	if i == nil || i.metadata == nil {
		return nil, fmt.Errorf("%w: signing identity is unavailable", constants.ErrReportSignatureFailed)
	}
	if _, ok := pqcrypto.IsMLDSA65PrivateKey(i.privateKey); !ok {
		return nil, fmt.Errorf("%w: signing identity is unavailable", constants.ErrReportSignatureFailed)
	}
	digestBytes, err := decodeLowerSHA256(digest)
	if err != nil {
		return nil, err
	}
	sigHex, err := pqcrypto.SignHex(i.privateKey, digestBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: sign report digest: %w", constants.ErrReportSignatureFailed, err)
	}
	return &compliancev1.ReportSignature{
		KeyId:        i.metadata.KeyId,
		Algorithm:    constants.ComplianceReportSignatureAlgorithm,
		SignedSha256: digest,
		Signature:    sigHex,
	}, nil
}

func VerifyComplianceReportSignature(signature *compliancev1.ReportSignature, policy *compliancev1.ComplianceReportTrustPolicy, scopeRef string, signedAt time.Time) error {
	if err := catalog.ValidateReportSignature(signature); err != nil {
		return err
	}
	if err := validateComplianceReportTrustPolicy(policy); err != nil {
		return err
	}
	if strings.TrimSpace(scopeRef) == "" || signedAt.IsZero() {
		return fmt.Errorf("%w: report scope and signing time are required", constants.ErrEvidenceTrustNotAssessed)
	}
	trustedKey := findTrustedReportKey(policy, signature.KeyId)
	if trustedKey == nil {
		return fmt.Errorf("%w: report signing key %s is not assessed", constants.ErrEvidenceTrustNotAssessed, signature.KeyId)
	}
	if !containsExact(trustedKey.AllowedScopeRefs, scopeRef) {
		return fmt.Errorf("%w: report signing key %s is not assessed for scope %s", constants.ErrEvidenceTrustNotAssessed, signature.KeyId, scopeRef)
	}
	createdAt := trustedKey.Metadata.CreatedAt.AsTime()
	expiresAt := trustedKey.Metadata.ExpiresAt.AsTime()
	if signedAt.Before(createdAt) || signedAt.After(expiresAt) {
		return fmt.Errorf("%w: report signing key %s is outside its validity interval", constants.ErrEvidenceTrustNotAssessed, signature.KeyId)
	}
	if trustedKey.RevokedAt != nil && !signedAt.Before(trustedKey.RevokedAt.AsTime()) {
		return fmt.Errorf("%w: report signing key %s was revoked", constants.ErrEvidenceTrustNotAssessed, signature.KeyId)
	}
	publicKey, err := pqcrypto.ParsePublicKeyHex(trustedKey.PublicKey)
	if err != nil {
		return fmt.Errorf("%w: report signing key %s is malformed", constants.ErrEvidenceTrustNotAssessed, signature.KeyId)
	}
	if trustedKey.Metadata.PublicKeySha256 != pqcrypto.KeyID(publicKey) {
		return fmt.Errorf("%w: report signing key %s does not match assessed metadata", constants.ErrEvidenceTrustNotAssessed, signature.KeyId)
	}
	digestBytes, err := decodeLowerSHA256(signature.SignedSha256)
	if err != nil {
		return err
	}
	signatureBytes, err := hex.DecodeString(signature.Signature)
	if err != nil || !pqcrypto.Verify(publicKey, digestBytes, signatureBytes) {
		return fmt.Errorf("%w: ML-DSA-65 verification failed", constants.ErrReportSignatureFailed)
	}
	return nil
}

func validateComplianceReportSigningKeyMetadata(metadata *compliancev1.ComplianceReportSigningKeyMetadata) error {
	if metadata == nil || metadata.KeyId == "" || metadata.KeyId != strings.TrimSpace(metadata.KeyId) || metadata.Algorithm != constants.ComplianceReportSignatureAlgorithm || metadata.Purpose != constants.ComplianceReportSigningPurpose || metadata.CreatedAt == nil || metadata.ExpiresAt == nil {
		return fmt.Errorf("%w: signing key metadata is incomplete or unsupported", constants.ErrReportSignatureFailed)
	}
	if metadata.CreatedAt.CheckValid() != nil || metadata.ExpiresAt.CheckValid() != nil || !metadata.CreatedAt.AsTime().Before(metadata.ExpiresAt.AsTime()) {
		return fmt.Errorf("%w: signing key validity interval is invalid", constants.ErrReportSignatureFailed)
	}
	if _, err := decodeLowerSHA256(metadata.PublicKeySha256); err != nil {
		return fmt.Errorf("%w: signing key public digest is invalid", constants.ErrReportSignatureFailed)
	}
	return nil
}

func validateComplianceReportTrustPolicy(policy *compliancev1.ComplianceReportTrustPolicy) error {
	if policy == nil || policy.PolicyId == "" || policy.PolicyId != strings.TrimSpace(policy.PolicyId) || policy.PolicyVersion == "" || policy.PolicyVersion != strings.TrimSpace(policy.PolicyVersion) || len(policy.TrustedKeys) == 0 {
		return fmt.Errorf("%w: compliance report trust policy is incomplete", constants.ErrEvidenceTrustNotAssessed)
	}
	seen := make(map[string]struct{}, len(policy.TrustedKeys))
	for _, trustedKey := range policy.TrustedKeys {
		if trustedKey == nil || trustedKey.Metadata == nil || trustedKey.PublicKey == "" || trustedKey.PublicKey != strings.TrimSpace(trustedKey.PublicKey) || trustedKey.AssessmentId == "" || trustedKey.AssessmentId != strings.TrimSpace(trustedKey.AssessmentId) || trustedKey.AssessorIdentity == "" || trustedKey.AssessorIdentity != strings.TrimSpace(trustedKey.AssessorIdentity) || trustedKey.AssessedAt == nil || trustedKey.AssessedAt.CheckValid() != nil || len(trustedKey.AllowedScopeRefs) == 0 {
			return fmt.Errorf("%w: assessed report signing key is incomplete", constants.ErrEvidenceTrustNotAssessed)
		}
		if err := validateComplianceReportSigningKeyMetadata(trustedKey.Metadata); err != nil {
			return fmt.Errorf("%w: assessed report signing key metadata is invalid", constants.ErrEvidenceTrustNotAssessed)
		}
		publicKey, err := pqcrypto.ParsePublicKeyHex(trustedKey.PublicKey)
		if err != nil || trustedKey.PublicKey != strings.ToLower(trustedKey.PublicKey) {
			return fmt.Errorf("%w: assessed report signing key %s is malformed", constants.ErrEvidenceTrustNotAssessed, trustedKey.Metadata.KeyId)
		}
		if trustedKey.Metadata.PublicKeySha256 != pqcrypto.KeyID(publicKey) {
			return fmt.Errorf("%w: assessed report signing key %s does not match metadata", constants.ErrEvidenceTrustNotAssessed, trustedKey.Metadata.KeyId)
		}
		if _, exists := seen[trustedKey.Metadata.KeyId]; exists {
			return fmt.Errorf("%w: report signing key %s is duplicated", constants.ErrEvidenceTrustNotAssessed, trustedKey.Metadata.KeyId)
		}
		seen[trustedKey.Metadata.KeyId] = struct{}{}
		if !uniqueNonEmptyStrings(trustedKey.AllowedScopeRefs) {
			return fmt.Errorf("%w: assessed scopes for report signing key %s are invalid", constants.ErrEvidenceTrustNotAssessed, trustedKey.Metadata.KeyId)
		}
		if trustedKey.RevokedAt != nil && (trustedKey.RevokedAt.CheckValid() != nil || trustedKey.RevokedAt.AsTime().Before(trustedKey.Metadata.CreatedAt.AsTime())) {
			return fmt.Errorf("%w: revocation for report signing key %s is invalid", constants.ErrEvidenceTrustNotAssessed, trustedKey.Metadata.KeyId)
		}
	}
	return nil
}

func decodeLowerSHA256(value string) ([]byte, error) {
	decoded, err := hex.DecodeString(value)
	if err != nil || len(decoded) != sha256.Size || value != strings.ToLower(value) {
		return nil, fmt.Errorf("%w: SHA-256 digest is invalid", constants.ErrReportSignatureFailed)
	}
	return decoded, nil
}

func findTrustedReportKey(policy *compliancev1.ComplianceReportTrustPolicy, keyID string) *compliancev1.ComplianceReportTrustedKey {
	for _, trustedKey := range policy.TrustedKeys {
		if trustedKey.Metadata.KeyId == keyID {
			return trustedKey
		}
	}
	return nil
}

func containsExact(values []string, expected string) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}

func uniqueNonEmptyStrings(values []string) bool {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value == "" || value != strings.TrimSpace(value) {
			return false
		}
		if _, exists := seen[value]; exists {
			return false
		}
		seen[value] = struct{}{}
	}
	return true
}

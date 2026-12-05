// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package report

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/compliance/catalog"
	"github.com/zerotrustdata/ztd/internal/services/storage"
	compliancev1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/compliance/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// ReleaseScopeRequest carries the facts a Gateway operational-evidence release
// scope is derived from. Digests are lowercase SHA-256 hex. BinaryDigest is the
// SHA-256 of the ztd binary under assessment; it is recorded as the Gateway
// component digest.
type ReleaseScopeRequest struct {
	ScopeID        string
	OrganizationID string
	DeploymentID   string
	ProductVersion string
	BuildIdentity  string
	SourceRevision string
	BinaryDigest   string
	GatewayVersion string
	WindowStart    time.Time
	WindowEnd      time.Time
}

// BuildReleaseAssessmentScope constructs and validates the protected
// assessment scope for a Gateway operational-evidence release. Context that is
// not captured as a content-addressed artifact is declared unavailable with a
// typed reason rather than omitted.
func BuildReleaseAssessmentScope(request ReleaseScopeRequest) (*compliancev1.AssessmentScope, error) {
	if request.ScopeID == "" || request.OrganizationID == "" || request.DeploymentID == "" || request.ProductVersion == "" || request.BuildIdentity == "" || request.SourceRevision == "" || request.BinaryDigest == "" || request.GatewayVersion == "" {
		return nil, fmt.Errorf("%w: release scope request is incomplete", constants.ErrValidationFailed)
	}
	if request.WindowStart.IsZero() || !request.WindowStart.Before(request.WindowEnd) {
		return nil, fmt.Errorf("%w: release assessment window is invalid", constants.ErrValidationFailed)
	}
	scope := &compliancev1.AssessmentScope{
		ScopeId:        request.ScopeID,
		OrganizationId: request.OrganizationID,
		DeploymentId:   request.DeploymentID,
		ProductVersion: strings.TrimPrefix(request.ProductVersion, "v"),
		BuildIdentity:  request.BuildIdentity,
		SourceRevision: request.SourceRevision,
		ComponentInventory: []*compliancev1.ComponentInventoryEntry{{
			ComponentId:   constants.ComplianceReleaseGatewayComponentID,
			ComponentType: constants.ComplianceReleaseGatewayComponentType,
			Version:       strings.TrimPrefix(request.GatewayVersion, "v"),
			Digest:        request.BinaryDigest,
		}},
		CryptographicMode:     constants.ComplianceReleaseCryptographicMode,
		AssessmentWindowStart: timestamppb.New(request.WindowStart.UTC()),
		AssessmentWindowEnd:   timestamppb.New(request.WindowEnd.UTC()),
		AssessmentAsOf:        timestamppb.New(request.WindowEnd.UTC()),
		ActivePosture:         string(constants.PostureDoctrine),
		SourceAdmissions: []*compliancev1.AssessmentSourceAdmission{{
			AdmissionId:              constants.ComplianceReleaseSourceAdmissionID,
			SourceKind:               constants.ComplianceReleaseSourceKind,
			SourceVersion:            constants.ComplianceReleaseSourceVersion,
			SourceScopeId:            request.ScopeID,
			OwnerRuntimeBoundary:     constants.ComplianceReleaseOwnerRuntimeBoundary,
			AcquisitionBoundary:      constants.ComplianceReleaseAcquisitionBoundary,
			RunId:                    request.ScopeID,
			VerifierRef:              &compliancev1.VersionedReference{Id: constants.ComplianceReleaseVerifierID, Version: constants.ComplianceReleaseVerifierVersion},
			DisclosureClassification: constants.ComplianceBundleProfilePublic,
		}},
		Applicability: &compliancev1.AssessmentApplicabilitySelection{
			Components:    []string{constants.ComplianceReleaseComponentGateway, constants.ComplianceReleaseComponentOperator},
			ActionClasses: []string{constants.ComplianceReleaseActionClassGovernedMut},
			Arms:          []string{constants.ComplianceReleaseArmGoverned},
		},
		SelectedPopulation: &compliancev1.AssessmentPopulationSelection{},
		UnavailableContext: []*compliancev1.UnavailableAssessmentContext{
			{Kind: compliancev1.AssessmentContextKind_ASSESSMENT_CONTEXT_KIND_NETWORK_TOPOLOGY, Reason: constants.ComplianceReleaseUnavailableNetworkTopology},
			{Kind: compliancev1.AssessmentContextKind_ASSESSMENT_CONTEXT_KIND_CONFIGURATION, Reason: constants.ComplianceReleaseUnavailableConfiguration},
			{Kind: compliancev1.AssessmentContextKind_ASSESSMENT_CONTEXT_KIND_DOCTRINE_BUNDLES, Reason: constants.ComplianceReleaseUnavailableDoctrineBundles},
			{Kind: compliancev1.AssessmentContextKind_ASSESSMENT_CONTEXT_KIND_TRUST_ANCHORS, Reason: constants.ComplianceReleaseUnavailableTrustAnchors},
		},
	}
	if err := catalog.ValidateAssessmentScope(scope); err != nil {
		return nil, fmt.Errorf("release scope: %w", err)
	}
	return scope, nil
}

// CollectOperationalSignerKeys returns the sorted distinct signer key IDs that
// authenticate the receipts, deterministic-stage evidence, persistence
// attestations, and commitments in a snapshot. A retained row without a
// canonical body contributes no key; the exporter records that gap itself.
func CollectOperationalSignerKeys(snapshot *storage.OperationalEvidenceSnapshot) ([]string, error) {
	if snapshot == nil {
		return nil, fmt.Errorf("%w: operational snapshot is required", constants.ErrValidationFailed)
	}
	keys := make(map[string]struct{})
	add := func(keyID string) {
		if keyID != "" {
			keys[keyID] = struct{}{}
		}
	}
	for _, receipt := range snapshot.Receipts {
		if len(receipt.Body) == 0 {
			continue
		}
		message := &operatorv1.EventReceipt{}
		if err := compliancev1.UnmarshalCanonical(receipt.Body, message); err != nil {
			return nil, fmt.Errorf("release trust: decode receipt %s: %w", receipt.TransactionID, err)
		}
		add(message.GetSignerKeyId())
		add(message.GetFinalPersistenceAttestation().GetSignerKeyId())
		for _, stage := range message.GetDeterministicStageEvidence() {
			add(stage.GetSignerKeyId())
		}
	}
	for _, commitment := range snapshot.Commitments {
		if len(commitment.Body) == 0 {
			continue
		}
		message := &operatorv1.CommitmentAttestation{}
		if err := compliancev1.UnmarshalCanonical(commitment.Body, message); err != nil {
			return nil, fmt.Errorf("release trust: decode commitment %s: %w", commitment.TransactionID, err)
		}
		add(message.GetAuditorKeyId())
	}
	sorted := make([]string, 0, len(keys))
	for keyID := range keys {
		sorted = append(sorted, keyID)
	}
	sort.Strings(sorted)
	return sorted, nil
}

// ReleaseTrustRequest identifies one first-party signer assessment.
type ReleaseTrustRequest struct {
	PolicyID         string
	AssessmentID     string
	AssessorIdentity string
	ScopeID          string
	AssessedAt       time.Time
}

func (r ReleaseTrustRequest) validate() error {
	if r.PolicyID == "" || r.AssessmentID == "" || r.AssessorIdentity == "" || r.ScopeID == "" || r.AssessedAt.IsZero() {
		return fmt.Errorf("%w: release trust request is incomplete", constants.ErrValidationFailed)
	}
	return nil
}

// BuildReleaseReportTrustPolicy binds the report-signing identity to the
// release scope. The policy is an assessment record and must be stored outside
// the report bundle.
func BuildReleaseReportTrustPolicy(request ReleaseTrustRequest, identity *ComplianceReportSigningIdentity) (*compliancev1.ComplianceReportTrustPolicy, error) {
	if err := request.validate(); err != nil {
		return nil, err
	}
	publicKey, err := identity.PublicKeyHex()
	if err != nil {
		return nil, err
	}
	policy := &compliancev1.ComplianceReportTrustPolicy{
		PolicyId:      request.PolicyID,
		PolicyVersion: constants.ComplianceReleaseTrustPolicyVersion,
		TrustedKeys: []*compliancev1.ComplianceReportTrustedKey{{
			Metadata:         identity.Metadata(),
			PublicKey:        publicKey,
			AssessmentId:     request.AssessmentID,
			AssessorIdentity: request.AssessorIdentity,
			AssessedAt:       timestamppb.New(request.AssessedAt.UTC()),
			AllowedScopeRefs: []string{request.ScopeID},
		}},
	}
	if err := validateComplianceReportTrustPolicy(policy); err != nil {
		return nil, err
	}
	return policy, nil
}

// BuildReleaseEvidenceTrustPolicy binds the source signer keys observed in an
// operational snapshot to the release scope. publicKeysHex are the lowercase
// hex ML-DSA-65 public keys the Gateway or Operators sign with; each entry's
// KeyId and PublicKeySha256 are the SHA-256 hex digest of its public key bytes.
func BuildReleaseEvidenceTrustPolicy(request ReleaseTrustRequest, publicKeysHex []string) (*compliancev1.ComplianceEvidenceTrustPolicy, error) {
	if err := request.validate(); err != nil {
		return nil, err
	}
	if len(publicKeysHex) == 0 {
		return nil, fmt.Errorf("%w: no source signer keys were observed in the assessment window", constants.ErrEvidenceTrustNotAssessed)
	}
	validFrom := timestamppb.New(request.AssessedAt.UTC().Add(-constants.ComplianceReleaseEvidenceTrustValidity))
	validUntil := timestamppb.New(request.AssessedAt.UTC().Add(constants.ComplianceReleaseEvidenceTrustValidity))
	policy := &compliancev1.ComplianceEvidenceTrustPolicy{
		PolicyId:      request.PolicyID,
		PolicyVersion: constants.ComplianceReleaseTrustPolicyVersion,
		TrustedKeys:   make([]*compliancev1.ComplianceEvidenceTrustedKey, 0, len(publicKeysHex)),
	}
	for _, pubHex := range publicKeysHex {
		publicKey, err := pqcrypto.ParsePublicKeyHex(pubHex)
		if err != nil || pubHex != strings.ToLower(pubHex) {
			return nil, fmt.Errorf("%w: source signer key %q is not a lowercase hex ML-DSA-65 public key", constants.ErrEvidenceTrustNotAssessed, pubHex)
		}
		keyID := pqcrypto.KeyID(publicKey)
		policy.TrustedKeys = append(policy.TrustedKeys, &compliancev1.ComplianceEvidenceTrustedKey{
			KeyId:            keyID,
			PublicKey:        pubHex,
			PublicKeySha256:  keyID,
			AssessmentId:     request.AssessmentID,
			AssessorIdentity: request.AssessorIdentity,
			AssessedAt:       timestamppb.New(request.AssessedAt.UTC()),
			ValidFrom:        validFrom,
			ValidUntil:       validUntil,
			AllowedScopeRefs: []string{request.ScopeID},
		})
	}
	return policy, nil
}

// GenerateReportSigningKey creates a dedicated ML-DSA-65 report-signing key and
// its canonical metadata. Key generation is not a trust assessment; the caller
// records that separately in a trust policy.
func GenerateReportSigningKey(random io.Reader, keyID string, createdAt time.Time, lifetime time.Duration) (*compliancev1.ComplianceReportSigningKeyMetadata, string, error) {
	if keyID == "" || createdAt.IsZero() || lifetime <= 0 {
		return nil, "", fmt.Errorf("%w: signing key request is incomplete", constants.ErrValidationFailed)
	}
	seed := make([]byte, pqcrypto.SeedSize)
	if random != nil {
		if _, err := io.ReadFull(random, seed); err != nil {
			return nil, "", fmt.Errorf("%w: generate ML-DSA-65 signing key: %w", constants.ErrReportSignatureFailed, err)
		}
	} else {
		generated, err := pqcrypto.GenerateKey()
		if err != nil {
			return nil, "", fmt.Errorf("%w: generate ML-DSA-65 signing key: %w", constants.ErrReportSignatureFailed, err)
		}
		copy(seed, generated.Bytes())
	}
	defer clear(seed)
	privateKey, err := pqcrypto.NewPrivateKeyFromSeed(seed)
	if err != nil {
		return nil, "", fmt.Errorf("%w: generate ML-DSA-65 signing key: %w", constants.ErrReportSignatureFailed, err)
	}
	metadata := &compliancev1.ComplianceReportSigningKeyMetadata{
		KeyId:           keyID,
		Algorithm:       constants.ComplianceReportSignatureAlgorithm,
		Purpose:         constants.ComplianceReportSigningPurpose,
		PublicKeySha256: pqcrypto.KeyID(privateKey.PublicKey()),
		CreatedAt:       timestamppb.New(createdAt.UTC()),
		ExpiresAt:       timestamppb.New(createdAt.UTC().Add(lifetime)),
	}
	return metadata, pqcrypto.EncodePrivateKeyHex(privateKey), nil
}

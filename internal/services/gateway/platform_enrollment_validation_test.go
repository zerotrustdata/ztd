// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
)

func newPlatformEnrollmentCSR(t *testing.T) (string, *mldsa.PrivateKey) {
	t.Helper()
	key, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:            pkix.Name{CommonName: "ignored"},
		SignatureAlgorithm: x509.MLDSA65,
	}, key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})), key
}

func newPlatformEnrollmentTestOperatorKeys(t *testing.T) (actuatorPubHex, auditorPubHex, auditorKeyID string) {
	t.Helper()
	actKey, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	audKey, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	return pqcrypto.EncodePublicKeyHex(actKey.PublicKey()), pqcrypto.EncodePublicKeyHex(audKey.PublicKey()), pqcrypto.KeyID(audKey.PublicKey())
}

func TestValidatePlatformEnrollmentRequestComputesTypedFingerprints(t *testing.T) {
	appCSR, _ := newPlatformEnrollmentCSR(t)
	request := models.PlatformEnrollmentCreateRequest{
		TokenHash:     models.PlatformEnrollmentTokenHash("validation-token"),
		ComponentKind: models.PlatformComponentDashboard,
		InstanceID:    "dashboard-1",
		Hostname:      "dashboard.local",
		App:           &models.PlatformAppCSRPayload{CSRPEM: appCSR},
	}

	fingerprints, err := validatePlatformEnrollmentRequest(request)
	require.NoError(t, err)
	assert.Len(t, fingerprints.App, sha256.Size*2)
	assert.Empty(t, fingerprints.Operator)
	assert.Empty(t, fingerprints.CLI)
}

func TestValidatePlatformEnrollmentRequestRejectsDuplicateOperatorKeys(t *testing.T) {
	csr, _ := newPlatformEnrollmentCSR(t)
	actuatorPubHex, auditorPubHex, auditorKeyID := newPlatformEnrollmentTestOperatorKeys(t)
	request := models.PlatformEnrollmentCreateRequest{
		TokenHash:         models.PlatformEnrollmentTokenHash("validation-token"),
		ComponentKind:     models.PlatformComponentOperator,
		InstanceID:        "operator-1",
		Hostname:          "operator.local",
		SystemFingerprint: "fingerprint",
		Operator: &models.PlatformOperatorCSRPayload{
			OperatorCSRPEM:    csr,
			CLICSRPEM:         csr,
			ActuatorPublicKey: actuatorPubHex,
			AuditorPublicKey:  auditorPubHex,
			AuditorKeyID:      auditorKeyID,
		},
	}

	_, err := validatePlatformEnrollmentRequest(request)
	assert.ErrorIs(t, err, constants.ErrPlatformEnrollmentDuplicateKey)
}

func TestValidatePlatformEnrollmentRequestRejectsInvalidSigningKeys(t *testing.T) {
	csr, _ := newPlatformEnrollmentCSR(t)
	for _, key := range []string{"not-hex", "ab", strings.Repeat("ab", 32), strings.Repeat("ab", pqcrypto.PublicKeySize-1), strings.Repeat("ab", pqcrypto.PublicKeySize+1)} {
		t.Run(key, func(t *testing.T) {
			_, err := validatePlatformEnrollmentRequest(models.PlatformEnrollmentCreateRequest{
				TokenHash: models.PlatformEnrollmentTokenHash("signing-key"), ComponentKind: models.PlatformComponentApplication,
				AppName: "ordinary-app", InstanceID: "ordinary-app-1", Hostname: "app.local",
				App: &models.PlatformAppCSRPayload{CSRPEM: csr, SigningPublicKey: key},
			})
			require.ErrorIs(t, err, constants.ErrPlatformEnrollmentSigningKeyInvalid)
		})
	}
}

func TestValidatePlatformEnrollmentRequestRejectsReservedAppNames(t *testing.T) {
	csr, _ := newPlatformEnrollmentCSR(t)
	for _, name := range []string{"ztdo", "ztdd", "ztd-ensemble", "ensemble", "admin"} {
		t.Run(name, func(t *testing.T) {
			_, err := validatePlatformEnrollmentRequest(models.PlatformEnrollmentCreateRequest{
				TokenHash: models.PlatformEnrollmentTokenHash("reserved"), ComponentKind: models.PlatformComponentApplication,
				AppName: name, InstanceID: "app-1", Hostname: "app.local",
				App: &models.PlatformAppCSRPayload{CSRPEM: csr},
			})
			require.ErrorIs(t, err, constants.ErrPlatformEnrollmentReservedIdentity)
			require.ErrorIs(t, err, constants.ErrPlatformEnrollmentInvalidAppName)
		})
	}
}

func TestVerifyPlatformEnrollmentProofsRequiresEverySubmittedKey(t *testing.T) {
	operatorCSR, operatorKey := newPlatformEnrollmentCSR(t)
	cliCSR, cliKey := newPlatformEnrollmentCSR(t)
	actuatorPubHex, auditorPubHex, auditorKeyID := newPlatformEnrollmentTestOperatorKeys(t)
	request := &models.PlatformEnrollmentRequest{
		ID:            "request-id",
		TokenHash:     models.PlatformEnrollmentTokenHash("token"),
		ComponentKind: models.PlatformComponentOperator,
		InstanceID:    "operator-1",
		Operator: &models.PlatformOperatorCSRPayload{
			OperatorCSRPEM:    operatorCSR,
			CLICSRPEM:         cliCSR,
			ActuatorPublicKey: actuatorPubHex,
			AuditorPublicKey:  auditorPubHex,
			AuditorKeyID:      auditorKeyID,
		},
	}
	fingerprints, err := validatePlatformEnrollmentRequest(models.PlatformEnrollmentCreateRequest{
		TokenHash:         models.PlatformEnrollmentTokenHash("validation-token"),
		ComponentKind:     request.ComponentKind,
		InstanceID:        request.InstanceID,
		Hostname:          "operator.local",
		SystemFingerprint: "fingerprint",
		Operator:          request.Operator,
	})
	require.NoError(t, err)
	auditorPub, err := request.Operator.AuditorKey()
	require.NoError(t, err)
	assert.Equal(t, pqcrypto.KeyID(auditorPub), fingerprints.AuditorKey)
	request.Fingerprints = fingerprints
	transcript, err := platformEnrollmentCompletionTranscript(request)
	require.NoError(t, err)
	digest := sha256.Sum256(transcript)
	operatorSignature, err := pqcrypto.Sign(operatorKey, digest[:])
	require.NoError(t, err)
	cliSignature, err := pqcrypto.Sign(cliKey, digest[:])
	require.NoError(t, err)

	err = verifyPlatformEnrollmentProofs(request, models.PlatformEnrollmentProofs{
		Operator: base64.RawURLEncoding.EncodeToString(operatorSignature),
		CLI:      base64.RawURLEncoding.EncodeToString(cliSignature),
	})
	require.NoError(t, err)

	err = verifyPlatformEnrollmentProofs(request, models.PlatformEnrollmentProofs{
		Operator: base64.RawURLEncoding.EncodeToString(operatorSignature),
	})
	assert.ErrorIs(t, err, constants.ErrPlatformEnrollmentProofRequired)
}

func TestPlatformEnrollmentCompletionTranscriptIsDeterministicAndBound(t *testing.T) {
	request := &models.PlatformEnrollmentRequest{
		ID:            "request-id",
		TokenHash:     models.PlatformEnrollmentTokenHash("token"),
		ComponentKind: models.PlatformComponentDashboard,
		InstanceID:    "dashboard-1",
		Fingerprints:  models.PlatformEnrollmentCSRFingerprints{App: "app-fingerprint"},
	}

	first, err := platformEnrollmentCompletionTranscript(request)
	require.NoError(t, err)
	second, err := platformEnrollmentCompletionTranscript(request)
	require.NoError(t, err)
	assert.Equal(t, first, second)

	request.InstanceID = "dashboard-2"
	changed, err := platformEnrollmentCompletionTranscript(request)
	require.NoError(t, err)
	assert.NotEqual(t, first, changed)
}

// TestPlatformEnrollmentCompletionTranscriptGoldenVector pins the canonical
// completion transcript bytes for a fixed vector, so an encoding change fails a
// test instead of failing proof-of-possession verification for app clients that
// encode the same message independently.
func TestPlatformEnrollmentCompletionTranscriptGoldenVector(t *testing.T) {
	const goldenHex = "0a013112147265712d303132333435363738396162636465661a40" +
		"6161616161616161616161616161616161616161616161616161616161616161" +
		"6161616161616161616161616161616161616161616161616161616161616161" +
		"20012a1764617368626f6172642d636f6e74726163742d686f737432420a40" +
		"6262626262626262626262626262626262626262626262626262626262626262" +
		"6262626262626262626262626262626262626262626262626262626262626262"

	request := &models.PlatformEnrollmentRequest{
		ID:            "req-0123456789abcdef",
		TokenHash:     strings.Repeat("a", 64),
		ComponentKind: models.PlatformComponentDashboard,
		InstanceID:    "dashboard-contract-host",
		Fingerprints:  models.PlatformEnrollmentCSRFingerprints{App: strings.Repeat("b", 64)},
	}

	transcript, err := platformEnrollmentCompletionTranscript(request)
	require.NoError(t, err)
	assert.Equal(t, goldenHex, hex.EncodeToString(transcript))
}

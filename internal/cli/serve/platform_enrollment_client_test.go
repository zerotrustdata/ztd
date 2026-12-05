// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package serve

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/auth"
	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"

	"google.golang.org/protobuf/proto"
)

// --- Transcript construction parity ---

// TestBuildOperatorCompletionTranscript_MatchesGatewayProto verifies
// that the operator client's transcript construction produces
// byte-identical output to the gateway's deterministic protobuf
// encoding. This is the Go parity vector for the operator component
// (operator, CLI, and auditor-key fingerprints).
func TestBuildOperatorCompletionTranscript_MatchesGatewayProto(t *testing.T) {
	requestID := "req-abc-123"
	tokenHash := "deadbeef" + strings.Repeat("0", 56)
	instanceID := "operator-test-host"
	operatorFP := "aaaa" + strings.Repeat("1", 60)
	cliFP := "bbbb" + strings.Repeat("2", 60)

	// Build via the client function.
	clientTranscript, err := buildOperatorCompletionTranscript(requestID, tokenHash, instanceID, operatorFP, cliFP, "auditor-fp")
	require.NoError(t, err)

	// Build via the gateway's exact proto construction (mirrors
	// platform_enrollment_validation.go).
	expectedMessage := &commonv1.PlatformEnrollmentCompletionTranscript{
		ProtocolVersion: constants.PlatformEnrollmentProtocolVersion,
		RequestId:       requestID,
		TokenHash:       tokenHash,
		ComponentKind:   commonv1.PlatformComponentKind_PLATFORM_COMPONENT_KIND_OPERATOR,
		InstanceId:      instanceID,
		Fingerprints: &commonv1.PlatformEnrollmentFingerprints{
			Operator:   operatorFP,
			Cli:        cliFP,
			AuditorKey: "auditor-fp",
		},
	}
	expected, err := (proto.MarshalOptions{Deterministic: true}).Marshal(expectedMessage)
	require.NoError(t, err)

	assert.Equal(t, expected, clientTranscript, "operator transcript must be byte-identical to gateway proto encoding")
}

// TestBuildOperatorCompletionTranscript_ComponentKindIsOperator
// verifies the enum value is 3 (OPERATOR), not 1 (DASHBOARD) or 4
// (APPLICATION). A wrong component kind would cause proof verification
// to fail on the gateway.
func TestBuildOperatorCompletionTranscript_ComponentKindIsOperator(t *testing.T) {
	transcript, err := buildOperatorCompletionTranscript("req", "hash", "instance", "opfp", "clifp", "auditor-fp")
	require.NoError(t, err)

	msg := &commonv1.PlatformEnrollmentCompletionTranscript{}
	require.NoError(t, proto.Unmarshal(transcript, msg))
	assert.Equal(t, commonv1.PlatformComponentKind_PLATFORM_COMPONENT_KIND_OPERATOR, msg.GetComponentKind())
}

// TestBuildOperatorCompletionTranscript_IncludesAllOperatorFingerprints
// verifies the operator transcript includes operator, CLI, and auditor-key
// fingerprints (unlike dashboard/application which only include the app
// fingerprint). A missing fingerprint would cause proof verification
// to fail.
func TestBuildOperatorCompletionTranscript_IncludesAllOperatorFingerprints(t *testing.T) {
	operatorFP := "op-fp-value"
	cliFP := "cli-fp-value"
	transcript, err := buildOperatorCompletionTranscript("req", "hash", "instance", operatorFP, cliFP, "auditor-fp")
	require.NoError(t, err)

	msg := &commonv1.PlatformEnrollmentCompletionTranscript{}
	require.NoError(t, proto.Unmarshal(transcript, msg))
	require.NotNil(t, msg.Fingerprints)
	assert.Equal(t, operatorFP, msg.Fingerprints.GetOperator())
	assert.Equal(t, cliFP, msg.Fingerprints.GetCli())
	assert.Equal(t, "auditor-fp", msg.Fingerprints.GetAuditorKey())
	assert.Empty(t, msg.Fingerprints.GetApp(), "operator transcript must not set the app fingerprint")
}

// TestBuildOperatorCompletionTranscript_SharedParityVector verifies the
// operator client's transcript construction produces the exact hex bytes
// from the shared parity vector in
// protocol/constants/platform_enrollment_completion_transcript_vectors.json.
// The JavaScript (dashboard) client asserts against the same vector file
// for its component kind. This test
// ties the Go operator client to the cross-language golden vector.
func TestBuildOperatorCompletionTranscript_SharedParityVector(t *testing.T) {
	const requestID = "parity-req-001"
	const tokenHash = "aabbccdd"
	const instanceID = "parity-host"
	const operatorFP = "parity-op-fp"
	const cliFP = "parity-cli-fp"

	transcript, err := buildOperatorCompletionTranscript(requestID, tokenHash, instanceID, operatorFP, cliFP, "parity-auditor-fp")
	require.NoError(t, err)

	// Expected hex from
	// protocol/constants/platform_enrollment_completion_transcript_vectors.json
	// (operator vector). Generated by proto.MarshalOptions{Deterministic: true}.
	const expectedHex = "0a0131120e7061726974792d7265712d3030311a08616162626363646420032a0b7061726974792d686f73743230120c7061726974792d6f702d66701a0d7061726974792d636c692d66702a117061726974792d61756469746f722d6670"

	assert.Equal(t, expectedHex, hex.EncodeToString(transcript),
		"operator transcript must match the shared parity vector hex bytes")
}

// --- CSR fingerprint ---

// TestCSRFingerprint_MatchesGatewayComputation verifies the fingerprint
// the Operator checks the created frame against matches the gateway's:
// SHA-256 of the SubjectPublicKeyInfo DER bytes, hex-encoded.
func TestCSRFingerprint_MatchesGatewayComputation(t *testing.T) {
	csrPEM, privKey := generateTestCSR(t, "test-fp")

	clientFP, err := auth.CSRFingerprint(csrPEM)
	require.NoError(t, err)

	// Gateway computation (mirrors parsePlatformEnrollmentCSR).
	publicDER, err := x509.MarshalPKIXPublicKey(privKey.PublicKey())
	require.NoError(t, err)
	digest := sha256.Sum256(publicDER)
	assert.Equal(t, hex.EncodeToString(digest[:]), clientFP)
}

// TestCSRFingerprint_RejectsNonMLDSA65Key verifies the fingerprint
// function fails closed on classical ECDSA keys.
func TestCSRFingerprint_RejectsNonMLDSA65Key(t *testing.T) {
	for name, curve := range map[string]elliptic.Curve{
		"P-256": elliptic.P256(),
		"P-384": elliptic.P384(),
	} {
		t.Run(name, func(t *testing.T) {
			privKey, err := ecdsa.GenerateKey(curve, rand.Reader)
			require.NoError(t, err)
			csrBytes, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "test-" + name}}, privKey)
			require.NoError(t, err)
			csrPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrBytes}))

			_, err = auth.CSRFingerprint(csrPEM)
			assert.ErrorIs(t, err, constants.ErrPlatformEnrollmentUnsupportedKey)
		})
	}
}

// --- Token hash ---

// TestTokenHash_MatchesGatewayComputation verifies the client's token
// hash matches the gateway's: SHA-256 of the raw token, hex-encoded.
func TestTokenHash_MatchesGatewayComputation(t *testing.T) {
	token := "test-token-value-abc123"
	digest := sha256.Sum256([]byte(token))
	assert.Equal(t, hex.EncodeToString(digest[:]), models.PlatformEnrollmentTokenHash(token))
}

// --- Transcript signing and verification ---

// TestSignTranscript_ProducesVerifiableMLDSA65Signature verifies the
// client's signature can be verified with pqcrypto.Verify against the
// corresponding ML-DSA-65 public key. This mirrors the gateway's
// verifyPlatformEnrollmentProof.
func TestSignTranscript_ProducesVerifiableMLDSA65Signature(t *testing.T) {
	csrPEM, privateKey := generateTestCSR(t, "test-sign")

	transcript := []byte("test transcript bytes for verification")
	proof, err := signTranscript(privateKey, transcript)
	require.NoError(t, err)

	signature, err := base64.RawURLEncoding.DecodeString(proof)
	require.NoError(t, err)
	digest := sha256.Sum256(transcript)
	assert.True(t, pqcrypto.Verify(csrPublicKey(t, csrPEM), digest[:], signature), "signature must verify against the CSR public key")
}

// --- Bootstrap URL ---

func TestOperatorBootstrapURL(t *testing.T) {
	path := constants.APIPaths.AuthOperatorBootstrapWebSocket
	tests := []struct {
		name     string
		endpoint string
		httpPort int
		want     string
	}{
		{"bare host uses the Operator HTTP default", "ztd.local", 0, "ws://ztd.local:" + strconv.Itoa(constants.Ports.OperatorHttp) + path},
		{"bare host uses the given port", "10.0.0.5", 9000, "ws://10.0.0.5:9000" + path},
		{"endpoint port wins", "10.0.0.5:7000", 9000, "ws://10.0.0.5:7000" + path},
		{"http maps to ws", "http://ztd.local:8080/", 0, "ws://ztd.local:8080" + path},
		{"https maps to wss", "https://ztd.example.com", 0, "wss://ztd.example.com" + path},
		{"ws scheme is kept", "wss://ztd.example.com:8443", 0, "wss://ztd.example.com:8443" + path},
		{"surrounding whitespace is trimmed", "  ztd.local:8080\n", 0, "ws://ztd.local:8080" + path},
		{"empty endpoint", "", 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, OperatorBootstrapURL(tt.endpoint, tt.httpPort))
		})
	}
}

func TestOperatorBootstrapDialURL(t *testing.T) {
	path := constants.APIPaths.AuthOperatorBootstrapWebSocket
	cfg := &config.Config{PubSubURL: "wss://10.0.0.5:9443"}
	t.Run("a pinned trust bundle dials wss on the Gateway HTTPS port", func(t *testing.T) {
		assert.Equal(t, "wss://10.0.0.5:9443"+path, operatorBootstrapDialURL(cfg, "10.0.0.5", 9080, true))
	})
	t.Run("without one it dials the plain-HTTP bootstrap", func(t *testing.T) {
		assert.Equal(t, "ws://10.0.0.5:9080"+path, operatorBootstrapDialURL(cfg, "10.0.0.5", 9080, false))
	})
}

// --- Client construction ---

func TestNewOperatorBootstrapClient_RejectsIncompleteConfig(t *testing.T) {
	deployment, err := NewOperatorDeploymentRecorder(newTestFileSvc(t), "")
	require.NoError(t, err)
	actuatorPriv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	auditorPriv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	valid := OperatorBootstrapClientConfig{
		URL:               "ws://ztd.local:8080" + constants.APIPaths.AuthOperatorBootstrapWebSocket,
		InstanceID:        "op-instance",
		Hostname:          "op-host",
		RuntimeConfig:     []byte(`{}`),
		Deployment:        deployment,
		Logger:            testLogger(),
		ActuatorPublicKey: pqcrypto.EncodePublicKeyHex(actuatorPriv.PublicKey()),
		AuditorPublicKey:  pqcrypto.EncodePublicKeyHex(auditorPriv.PublicKey()),
	}
	client, err := NewOperatorBootstrapClient(valid)
	require.NoError(t, err)
	require.NotNil(t, client.dialer.TLSClientConfig, "a bootstrap without a trust bundle still pins TLS 1.3 for wss")
	assert.Equal(t, uint16(tls.VersionTLS13), client.dialer.TLSClientConfig.MinVersion)

	for name, mutate := range map[string]func(*OperatorBootstrapClientConfig){
		"url":            func(c *OperatorBootstrapClientConfig) { c.URL = "" },
		"instance id":    func(c *OperatorBootstrapClientConfig) { c.InstanceID = "" },
		"hostname":       func(c *OperatorBootstrapClientConfig) { c.Hostname = "" },
		"runtime config": func(c *OperatorBootstrapClientConfig) { c.RuntimeConfig = nil },
		"deployment":     func(c *OperatorBootstrapClientConfig) { c.Deployment = nil },
		"logger":         func(c *OperatorBootstrapClientConfig) { c.Logger = nil },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := valid
			mutate(&cfg)
			_, err := NewOperatorBootstrapClient(cfg)
			assert.ErrorIs(t, err, constants.ErrInternal)
		})
	}

	t.Run("unparseable trust bundle", func(t *testing.T) {
		cfg := valid
		cfg.TrustBundlePEM = []byte("not a certificate")
		_, err := NewOperatorBootstrapClient(cfg)
		assert.ErrorIs(t, err, constants.ErrCAParseFailed)
	})
}

// --- Delivered identity ---

// TestOperatorBootstrapAttempt_IdentityPairsBundleWithInMemoryKey proves the
// delivered certificate is usable with the key that never left the process.
func TestOperatorBootstrapAttempt_IdentityPairsBundleWithInMemoryKey(t *testing.T) {
	caPEM, caCert, caKey := generateTestCA(t)
	operatorCSR, operatorKey := generateTestCSR(t, "ztd-operator-test")
	attempt := &operatorBootstrapAttempt{operatorKey: operatorKey}
	attempt.request.Enrollment.SystemFingerprint = "system-fp"

	bundle := &models.OperatorBootstrapBundle{
		Credentials: models.PlatformEnrollmentOperatorCredentials{
			OperatorCert:      signTestCSR(t, operatorCSR, caCert, caKey),
			OperatorCertChain: caPEM,
			HubTrustBundle:    caPEM,
			OperatorID:        "op-1",
			OperatorSessionID: "op-session-1",
			Posture:           "doctrine",
		},
		MaxConcurrentTasks: 25,
		MaxMemoryMB:        2048,
	}
	identity, err := attempt.identity(bundle)
	require.NoError(t, err)

	assert.Equal(t, "op-1", identity.OperatorID)
	assert.Equal(t, "op-session-1", identity.OperatorSessionID)
	assert.Equal(t, constants.PostureDoctrine, identity.Posture)
	assert.Equal(t, "system-fp", identity.SystemFingerprint)
	assert.Equal(t, 25, identity.MaxConcurrentTasks)
	assert.Equal(t, 2048, identity.MaxMemoryMB)
	assert.Equal(t, []byte(caPEM), identity.TrustBundlePEM)
	assert.Len(t, identity.Certificate.Certificate, 2, "leaf and chain are presented together")
	assert.True(t, operatorKey.Equal(identity.Certificate.PrivateKey))

	t.Run("a certificate for another key is refused", func(t *testing.T) {
		otherCSR, _ := generateTestCSR(t, "ztd-operator-other")
		foreign := *bundle
		foreign.Credentials.OperatorCert = signTestCSR(t, otherCSR, caCert, caKey)
		_, err := attempt.identity(&foreign)
		assert.ErrorIs(t, err, constants.ErrLoadCertKeyPair)
	})

	for name, mutate := range map[string]func(*models.PlatformEnrollmentOperatorCredentials){
		"certificate": func(c *models.PlatformEnrollmentOperatorCredentials) { c.OperatorCert = "" },
		"trust":       func(c *models.PlatformEnrollmentOperatorCredentials) { c.HubTrustBundle = "" },
		"operator id": func(c *models.PlatformEnrollmentOperatorCredentials) { c.OperatorID = "" },
		"session":     func(c *models.PlatformEnrollmentOperatorCredentials) { c.OperatorSessionID = "" },
	} {
		t.Run("missing "+name, func(t *testing.T) {
			incomplete := *bundle
			mutate(&incomplete.Credentials)
			_, err := attempt.identity(&incomplete)
			assert.Error(t, err)
		})
	}
}

// --- Helpers ---

// generateTestCSR generates an ML-DSA-65 CSR and returns its PEM and private key.
func generateTestCSR(t *testing.T, commonName string) (string, *mldsa.PrivateKey) {
	t.Helper()
	privKey, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	csrBytes, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:            pkix.Name{CommonName: commonName, Organization: []string{"ztd"}},
		SignatureAlgorithm: x509.MLDSA65,
	}, privKey)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrBytes})), privKey
}

// generateTestCA returns a self-signed ML-DSA-65 CA as PEM, certificate, and key.
func generateTestCA(t *testing.T) (string, *x509.Certificate, *mldsa.PrivateKey) {
	t.Helper()
	key, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "ztd-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		SignatureAlgorithm:    x509.MLDSA65,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.PublicKey(), key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), cert, key
}

// signTestCSR issues a client certificate for the CSR's key from the CA.
func signTestCSR(t *testing.T, csrPEM string, caCert *x509.Certificate, caKey *mldsa.PrivateKey) string {
	t.Helper()
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:       serial,
		Subject:            pkix.Name{CommonName: "ztd-operator-test"},
		NotBefore:          time.Now().Add(-time.Hour),
		NotAfter:           time.Now().Add(time.Hour),
		KeyUsage:           x509.KeyUsageDigitalSignature,
		ExtKeyUsage:        []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		SignatureAlgorithm: x509.MLDSA65,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, caCert, csrPublicKey(t, csrPEM), caKey)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// csrPublicKey returns the ML-DSA-65 public key a CSR carries.
func csrPublicKey(t *testing.T, csrPEM string) *mldsa.PublicKey {
	t.Helper()
	block, _ := pem.Decode([]byte(csrPEM))
	require.NotNil(t, block)
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	require.NoError(t, err)
	publicKey, ok := csr.PublicKey.(*mldsa.PublicKey)
	require.True(t, ok)
	return publicKey
}

func TestRenderOperatorEnrollmentInstructions(t *testing.T) {
	t.Run("with approval URL prints CLI approve command and passkey URL", func(t *testing.T) {
		var buf bytes.Buffer
		renderOperatorEnrollmentInstructions(&buf, &models.PlatformEnrollmentCreateResponse{
			RequestID:   "req-1",
			ApprovalURL: "https://localhost:8443/console/#enrollments",
		})
		out := buf.String()
		assert.Contains(t, out, "ztd auth enroll approve req-1")
		assert.Contains(t, out, "Passkey approval URL: https://localhost:8443/console/#enrollments")
	})

	t.Run("without approval URL prints CLI approve command only", func(t *testing.T) {
		var buf bytes.Buffer
		renderOperatorEnrollmentInstructions(&buf, &models.PlatformEnrollmentCreateResponse{
			RequestID: "req-2",
		})
		out := buf.String()
		assert.Contains(t, out, "ztd auth enroll approve req-2")
		assert.NotContains(t, out, "Passkey approval URL:")
	})
}

func TestOperatorBootstrapCreatedRejectsChangedAuditorFingerprint(t *testing.T) {
	client := &OperatorBootstrapClient{}
	attempt := &operatorBootstrapAttempt{fingerprints: models.PlatformEnrollmentCSRFingerprints{
		Operator: "operator-fp", CLI: "cli-fp", AuditorKey: "auditor-fp",
	}}
	for _, auditorFP := range []string{"", "foreign-auditor-fp"} {
		created := &models.PlatformEnrollmentCreateResponse{
			RequestID: "request-1",
			Fingerprints: models.PlatformEnrollmentCSRFingerprints{
				Operator: "operator-fp", CLI: "cli-fp", AuditorKey: auditorFP,
			},
		}
		require.Error(t, client.observeCreated(t.Context(), attempt, created))
		assert.Empty(t, attempt.requestID, "a substituted key is never announced or signed")
	}
}

// A managed llama.cpp Operator enrolls as a llama.cpp provider at its loopback
// router and declares that it supervises that router.
func TestOperatorRuntimeConfig_ReportsManagedLlamaCpp(t *testing.T) {
	cfg := &config.Config{Inference: config.InferenceConfig{
		Enabled:           true,
		Provider:          constants.InferenceProviderLlamaCpp,
		LlamaCppManaged:   true,
		LlamaCppEndpoint:  "http://127.0.0.1:11480",
		LlamaCppModelRoot: "/models",
		LlamaCppTuning:    config.LlamaCppTuning{CtxSize: 65536, GPULayers: "all", Parallel: 1, Device: "CUDA0"},
	}}
	data, err := operatorRuntimeConfig(cfg)
	require.NoError(t, err)
	rc, err := models.UnmarshalOperatorRuntimeConfig(data)
	require.NoError(t, err)
	assert.True(t, rc.GetInferenceLlamacppManaged())
	assert.Equal(t, "http://127.0.0.1:11480", rc.GetInferenceLlamacppEndpoint())
	assert.Equal(t, "/models", rc.GetInferenceLlamacppModelRoot())
	tuning := rc.GetInferenceLlamacppTuning()
	require.NotNil(t, tuning)
	assert.Equal(t, int32(65536), tuning.GetCtxSize())
	assert.Equal(t, "all", tuning.GetGpuLayers())
	assert.Equal(t, int32(1), tuning.GetParallel())
	assert.Equal(t, "CUDA0", tuning.GetDevice())

	cfg.Inference.LlamaCppTuning = config.LlamaCppTuning{}
	data, err = operatorRuntimeConfig(cfg)
	require.NoError(t, err)
	rc, err = models.UnmarshalOperatorRuntimeConfig(data)
	require.NoError(t, err)
	assert.Nil(t, rc.GetInferenceLlamacppTuning(), "no tuning flag reports no tuning")
}

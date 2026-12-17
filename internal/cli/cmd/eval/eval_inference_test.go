// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"bytes"
	"context"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	inferdispatch "github.com/zerotrustdata/ztd/internal/services/inference/dispatch"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
	"github.com/zerotrustdata/ztd/internal/testutil"
	harnessclient "github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
	harnessconfig "github.com/zerotrustdata/ztd/internal/tools/agent_harness/config"
)

// mustGenerateCA creates a self-signed CA certificate and key, returned as PEM.
func mustGenerateCA(t *testing.T, commonName string) (*mldsa.PrivateKey, *x509.Certificate, []byte) {
	t.Helper()
	key, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	template := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		SignatureAlgorithm:    x509.MLDSA65,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, key.PublicKey(), key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return key, cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// mustGenerateClientLeaf issues a client-auth leaf certificate for ztd-eval
// signed by the given CA, returned as PEM cert and PEM key.
func mustGenerateClientLeaf(t *testing.T, caKey *mldsa.PrivateKey, caCert *x509.Certificate, notAfter time.Time) ([]byte, []byte) {
	t.Helper()
	key, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	uri, err := url.Parse("spiffe://ztd.local/app/" + constants.EvaluationAppName)
	require.NoError(t, err)
	template := x509.Certificate{
		SerialNumber:       big.NewInt(2),
		Subject:            pkix.Name{CommonName: fmtAppCN(constants.EvaluationAppName)},
		NotBefore:          time.Now().Add(-time.Hour),
		NotAfter:           notAfter,
		ExtKeyUsage:        []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		URIs:               []*url.URL{uri},
		SignatureAlgorithm: x509.MLDSA65,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, caCert, key.PublicKey(), caKey)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM, err := pqcrypto.MarshalPrivateKeyPEM(key)
	require.NoError(t, err)
	return certPEM, keyPEM
}

func fmtAppCN(appName string) string {
	return "ztd-app-" + appName
}

func newEvalTestFileSvc(t *testing.T) fs.RuntimeFileService {
	t.Helper()
	svc, err := fs.NewRuntimeFileService(testutil.TempDir(t), slog.Default())
	require.NoError(t, err)
	require.NoError(t, svc.CreateRuntimeTree(context.Background()))
	return svc
}

func evalInferenceCredTestConfig(t *testing.T, base string, trustBundlePEM []byte) *config.Config {
	t.Helper()
	appCertDir := filepath.Join(base, "pki", "issued", "apps")
	require.NoError(t, os.MkdirAll(appCertDir, constants.PermDirPrivate))
	cfg := &config.Config{
		RuntimeDir: base,
		Paths:      &config.PathsConfig{},
		Keyring:    keystoretest.NewMemoryKeyring(),
	}
	cfg.Paths.Infra.AppCertDir = appCertDir
	trustDir := filepath.Join(base, "pki", "trust")
	require.NoError(t, os.MkdirAll(trustDir, constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(filepath.Join(trustDir, constants.PkiFileGatewayBundle), trustBundlePEM, constants.PermFilePrivate))
	return cfg
}

func TestResolveInferenceProbeAppCredentials_NoCandidateReturnsMissingError(t *testing.T) {
	fileSvc := newEvalTestFileSvc(t)
	base := fileSvc.Resolve("")
	_, _, caBundle := mustGenerateCA(t, "current ztd Root CA")
	cfg := evalInferenceCredTestConfig(t, base, caBundle)

	_, err := resolveInferenceProbeAppCredentials(fileSvc, cfg)

	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrAppIdentityNotFound)
	assert.Contains(t, err.Error(), "ztd auth enroll app ztd-eval")

	// Verify it never touches or expects ztde paths.
	assert.NoFileExists(t, cfg.AppCertFile("ztde"))
	assert.NoFileExists(t, filepath.Join(cfg.Paths.Infra.AppCertDir, "ztde.crt"))
}

func TestResolveInferenceProbeAppCredentials_CurrentAppCertAccepted(t *testing.T) {
	fileSvc := newEvalTestFileSvc(t)
	base := fileSvc.Resolve("")
	caKey, caCert, caBundle := mustGenerateCA(t, "current ztd Root CA")
	cfg := evalInferenceCredTestConfig(t, base, caBundle)

	certPEM, keyPEM := mustGenerateClientLeaf(t, caKey, caCert, time.Now().Add(7*24*time.Hour))
	wantCert := cfg.AppCertFile("ztd-eval")
	wantKey := cfg.AppKeyFile("ztd-eval")

	certRel, err := fileSvc.RelFromAbs(wantCert)
	require.NoError(t, err)
	require.NoError(t, fileSvc.WriteFile(context.Background(), certRel, certPEM, constants.PermFilePrivate))
	require.NoError(t, auth.SealIdentityKey(context.Background(), fileSvc, cfg, wantKey, keyPEM))

	gotCert, err := resolveInferenceProbeAppCredentials(fileSvc, cfg)

	require.NoError(t, err)
	require.NotNil(t, gotCert)
	assert.NotEmpty(t, gotCert.Certificate)
}

func TestResolveInferenceProbeAppCredentials_StaleAppCertRejected(t *testing.T) {
	fileSvc := newEvalTestFileSvc(t)
	base := fileSvc.Resolve("")
	_, _, currentCABundle := mustGenerateCA(t, "current ztd Root CA")
	cfg := evalInferenceCredTestConfig(t, base, currentCABundle)

	// Signed by a prior gateway CA generation.
	staleCAKey, staleCACert, _ := mustGenerateCA(t, "prior ztd Root CA")
	staleCertPEM, staleKeyPEM := mustGenerateClientLeaf(t, staleCAKey, staleCACert, time.Now().Add(7*24*time.Hour))

	certRel, err := fileSvc.RelFromAbs(cfg.AppCertFile("ztd-eval"))
	require.NoError(t, err)
	require.NoError(t, fileSvc.WriteFile(context.Background(), certRel, staleCertPEM, constants.PermFilePrivate))
	require.NoError(t, auth.SealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile("ztd-eval"), staleKeyPEM))

	_, err = resolveInferenceProbeAppCredentials(fileSvc, cfg)

	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrAppIdentityUntrusted)
	assert.Contains(t, err.Error(), "ztd auth enroll app ztd-eval")
}

func TestResolveInferenceProbeAppCredentials_ExpiredAppCertRejected(t *testing.T) {
	fileSvc := newEvalTestFileSvc(t)
	base := fileSvc.Resolve("")
	caKey, caCert, caBundle := mustGenerateCA(t, "current ztd Root CA")
	cfg := evalInferenceCredTestConfig(t, base, caBundle)

	// Expired 1 hour ago.
	expiredCertPEM, expiredKeyPEM := mustGenerateClientLeaf(t, caKey, caCert, time.Now().Add(-time.Hour))

	certRel, err := fileSvc.RelFromAbs(cfg.AppCertFile("ztd-eval"))
	require.NoError(t, err)
	require.NoError(t, fileSvc.WriteFile(context.Background(), certRel, expiredCertPEM, constants.PermFilePrivate))
	require.NoError(t, auth.SealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile("ztd-eval"), expiredKeyPEM))

	_, err = resolveInferenceProbeAppCredentials(fileSvc, cfg)

	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrAppIdentityExpired)
	assert.Contains(t, err.Error(), "ztd auth enroll app ztd-eval")
}

func TestGatesInference_RequiresModel(t *testing.T) {
	cmd := gatesInferenceEvalCmd(nativeEvalDeps{})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs(nil)

	err := cmd.ExecuteContext(context.Background())

	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrEvaluationModelRequired)
}

func TestGatesProbe_TakesModelOnlyAsPositionalArgument(t *testing.T) {
	cmd := gatesProbeEvalCmd(nativeEvalDeps{})

	assert.Nil(t, cmd.Flags().Lookup("model"), "the deprecated --model flag must not exist")
	assert.NotNil(t, cmd.Flags().Lookup("operator-session-id"), "the --operator-session-id flag must exist")
	require.Error(t, cmd.Args(cmd, nil), "probe requires the positional <model>")
	assert.NoError(t, cmd.Args(cmd, []string{"qwen3:4b"}))
}

func TestGovernedInferenceDispatchDeadline_CoversApprovalAndProviderRequest(t *testing.T) {
	assert.Equal(t, mcp.ApprovalRequestTTL+inferdispatch.RequestDeadline, governedInferenceDispatchDeadline)
	assert.Greater(t, governedInferenceDispatchDeadline, mcp.ApprovalRequestTTL+inference.ProviderRequestTimeout,
		"a probe must outlast the human approval wait plus the provider request")
}

func TestParseInferenceAcceptanceCases_RejectsAllBlankSelection(t *testing.T) {
	_, err := parseInferenceAcceptanceCases(" , ,")

	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrEvaluationNoCasesSelected)
}

func TestResolveInferenceProbeAppCredentials_NilParameters(t *testing.T) {
	_, err := resolveInferenceProbeAppCredentials(nil, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrInternal)
}

func TestValidateProbeProviderClass(t *testing.T) {
	tests := []struct {
		name          string
		providerClass string
		wantErr       error
	}{
		{name: "empty uses local operator provider", providerClass: ""},
		{name: "gemini hosted", providerClass: constants.InferenceProviderGemini},
		{name: "anthropic hosted", providerClass: constants.InferenceProviderAnthropic},
		{name: "openai hosted", providerClass: constants.InferenceProviderOpenAI},
		{name: "ollama selects an Ollama Operator", providerClass: constants.InferenceProviderOllama},
		{name: "llamacpp selects a llama.cpp Operator", providerClass: constants.InferenceProviderLlamaCpp},
		{name: "unknown provider rejected", providerClass: "unknown-vendor", wantErr: constants.ErrInferenceProviderInvalid},
		{name: "non-canonical casing rejected", providerClass: "GEMINI", wantErr: constants.ErrInferenceProviderInvalid},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateProbeProviderClass(tc.providerClass)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

// A local --provider only selects the Inference Operator serving that class;
// the request itself goes to that Operator's local provider, so it carries no
// class. A hosted class is both selected and sent.
func TestProbeProviderClasses_LocalClassSelectsWithoutRouting(t *testing.T) {
	assert.Nil(t, probeProviderClasses(""))
	assert.Empty(t, probeRequestProviderClass(""))
	assert.Equal(t, []string{constants.InferenceProviderLlamaCpp}, probeProviderClasses(constants.InferenceProviderLlamaCpp))
	assert.Empty(t, probeRequestProviderClass(constants.InferenceProviderLlamaCpp))
	assert.Equal(t, []string{constants.InferenceProviderGemini}, probeProviderClasses(constants.InferenceProviderGemini))
	assert.Equal(t, constants.InferenceProviderGemini, probeRequestProviderClass(constants.InferenceProviderGemini))
}

func TestGatesCommands_RejectInvalidProviderFlag(t *testing.T) {
	for _, provider := range []string{"unknown"} {
		t.Run("probe/"+provider, func(t *testing.T) {
			cmd := gatesProbeEvalCmd(nativeEvalDeps{})
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{"qwen3:4b", "--provider", provider})
			err := cmd.ExecuteContext(context.Background())
			require.ErrorIs(t, err, constants.ErrInferenceProviderInvalid)
		})
		t.Run("inference/"+provider, func(t *testing.T) {
			cmd := gatesInferenceEvalCmd(nativeEvalDeps{})
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs([]string{"--model", "qwen3:4b", "--provider", provider})
			err := cmd.ExecuteContext(context.Background())
			require.ErrorIs(t, err, constants.ErrInferenceProviderInvalid)
		})
	}
}

type failingTestKeyring struct {
	name        string
	retrieveErr error
}

func (k failingTestKeyring) Name() string                       { return k.name }
func (k failingTestKeyring) StoreMasterKey([]byte) error        { return k.retrieveErr }
func (k failingTestKeyring) RetrieveMasterKey() ([]byte, error) { return nil, k.retrieveErr }
func (k failingTestKeyring) DeleteMasterKey() error             { return k.retrieveErr }

var _ keystore.Keyring = failingTestKeyring{}

func TestAppIdentityNeedsEnrollment_SeparatesUnopenableKeysFromLockedKeyStore(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "missing app identity",
			err:  fmt.Errorf("load: %w", constants.ErrAppIdentityNotFound),
			want: true,
		},
		{
			name: "expired app identity",
			err:  fmt.Errorf("load: %w", constants.ErrAppIdentityExpired),
			want: true,
		},
		{
			name: "untrusted app identity",
			err:  fmt.Errorf("load: %w", constants.ErrAppIdentityUntrusted),
			want: true,
		},
		{
			name: "legacy plaintext app key",
			err:  fmt.Errorf("app identity: %w", constants.ErrIdentityFilePlaintext),
			want: true,
		},
		{
			name: "unopenable legacy app key before isolated identity key exists",
			err:  fmt.Errorf("%w: %w: %w", constants.ErrIdentityFileUnseal, constants.ErrKeyStoreRetrieveFailed, constants.ErrKeyStoreKeyNotFound),
			want: true,
		},
		{
			name: "app key sealed under different key",
			err:  fmt.Errorf("%w: %w", constants.ErrIdentityFileUnseal, constants.ErrInvalidCiphertext),
			want: true,
		},
		{
			name: "corrupt base64 app key",
			err:  fmt.Errorf("%w: %w", constants.ErrIdentityFileUnseal, constants.ErrKeyStoreDecodeBase64),
			want: true,
		},
		{
			name: "corrupt json app key",
			err:  fmt.Errorf("%w: %w", constants.ErrIdentityFileUnseal, constants.ErrKeyStoreUnmarshalFailed),
			want: true,
		},
		{
			name: "unsupported secret version in app key",
			err:  fmt.Errorf("%w: %w", constants.ErrIdentityFileUnseal, constants.ErrKeyStoreUnsupportedVersion),
			want: true,
		},
		{
			name: "locked ssh-agent missing sealing key fails closed",
			err:  fmt.Errorf("%w: %w: %w", constants.ErrIdentityFileUnseal, constants.ErrKeyStoreRetrieveFailed, constants.ErrKeyStoreSSHAgentKeyMissing),
			want: false,
		},
		{
			name: "unavailable ssh-agent fails closed",
			err:  fmt.Errorf("%w: %w: %w", constants.ErrIdentityFileUnseal, constants.ErrKeyStoreOSKeyringRequired, constants.ErrKeyStoreSSHAgentUnavailable),
			want: false,
		},
		{
			name: "locked OS keyring fails closed",
			err:  fmt.Errorf("%w: %w: %w", constants.ErrIdentityFileUnseal, constants.ErrKeyStoreRetrieveFailed, constants.ErrKeyStoreLocked),
			want: false,
		},
		{
			name: "secret service unavailable fails closed",
			err:  fmt.Errorf("%w: %w: %w", constants.ErrIdentityFileUnseal, constants.ErrKeyStoreRetrieveFailed, constants.ErrKeyStoreSecretServiceDown),
			want: false,
		},
		{
			name: "corrupt keystore seal itself fails closed",
			err:  fmt.Errorf("%w: %w: %w", constants.ErrIdentityFileUnseal, constants.ErrKeyStoreRetrieveFailed, constants.ErrInvalidCiphertext),
			want: false,
		},
		{
			name: "unsupported keystore seal version fails closed",
			err:  fmt.Errorf("%w: %w: %w", constants.ErrIdentityFileUnseal, constants.ErrKeyStoreRetrieveFailed, constants.ErrKeyStoreUnsupportedVersion),
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, appIdentityNeedsEnrollment(tc.err))
		})
	}
}

func TestInferenceEvalAppClient_ReenrollsWhenAppKeyUnopenableUnderIdentityKeystore(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, fileSvc fs.RuntimeFileService, cfg *config.Config, caKey *mldsa.PrivateKey, caCert *x509.Certificate)
	}{
		{
			name: "app key sealed under prior master key with empty isolated identity keystore",
			setup: func(t *testing.T, fileSvc fs.RuntimeFileService, cfg *config.Config, caKey *mldsa.PrivateKey, caCert *x509.Certificate) {
				t.Helper()
				oldCertPEM, oldKeyPEM := mustGenerateClientLeaf(t, caKey, caCert, time.Now().Add(7*24*time.Hour))
				certRel, err := fileSvc.RelFromAbs(cfg.AppCertFile(constants.EvaluationAppName))
				require.NoError(t, err)
				require.NoError(t, fileSvc.WriteFile(context.Background(), certRel, oldCertPEM, constants.PermFilePublic))
				require.NoError(t, auth.SealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile(constants.EvaluationAppName), oldKeyPEM))
				// Isolate client identities onto a fresh identity keyring that does not yet hold a key.
				cfg.IdentityKeyring = keystoretest.NewMemoryKeyring()
			},
		},
		{
			name: "app key sealed under prior master key with distinct isolated identity key",
			setup: func(t *testing.T, fileSvc fs.RuntimeFileService, cfg *config.Config, caKey *mldsa.PrivateKey, caCert *x509.Certificate) {
				t.Helper()
				oldCertPEM, oldKeyPEM := mustGenerateClientLeaf(t, caKey, caCert, time.Now().Add(7*24*time.Hour))
				certRel, err := fileSvc.RelFromAbs(cfg.AppCertFile(constants.EvaluationAppName))
				require.NoError(t, err)
				require.NoError(t, fileSvc.WriteFile(context.Background(), certRel, oldCertPEM, constants.PermFilePublic))
				require.NoError(t, auth.SealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile(constants.EvaluationAppName), oldKeyPEM))
				cfg.IdentityKeyring = keystoretest.NewMemoryKeyring()
				require.NoError(t, cfg.IdentityKeyring.StoreMasterKey(bytes.Repeat([]byte{0x42}, 32)))
			},
		},
		{
			name: "legacy plaintext app key",
			setup: func(t *testing.T, fileSvc fs.RuntimeFileService, cfg *config.Config, caKey *mldsa.PrivateKey, caCert *x509.Certificate) {
				t.Helper()
				oldCertPEM, oldKeyPEM := mustGenerateClientLeaf(t, caKey, caCert, time.Now().Add(7*24*time.Hour))
				certRel, err := fileSvc.RelFromAbs(cfg.AppCertFile(constants.EvaluationAppName))
				require.NoError(t, err)
				require.NoError(t, fileSvc.WriteFile(context.Background(), certRel, oldCertPEM, constants.PermFilePublic))
				keyRel, err := fileSvc.RelFromAbs(cfg.AppKeyFile(constants.EvaluationAppName))
				require.NoError(t, err)
				require.NoError(t, fileSvc.WriteFile(context.Background(), keyRel, oldKeyPEM, constants.PermFilePrivate))
				cfg.IdentityKeyring = keystoretest.NewMemoryKeyring()
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fileSvc := newEvalTestFileSvc(t)
			base := fileSvc.Resolve("")
			caKey, caCert, caBundle := mustGenerateCA(t, "current ztd Root CA")
			cfg := evalInferenceCredTestConfig(t, base, caBundle)
			tc.setup(t, fileSvc, cfg, caKey, caCert)

			var capturedCert *tls.Certificate
			enrollerCalls := 0
			deps := nativeEvalDeps{
				appEnroller: func(ctx context.Context, _ io.Writer, fsSvc fs.RuntimeFileService, c *config.Config) error {
					enrollerCalls++
					freshCertPEM, freshKeyPEM := mustGenerateClientLeaf(t, caKey, caCert, time.Now().Add(7*24*time.Hour))
					certRel, err := fsSvc.RelFromAbs(c.AppCertFile(constants.EvaluationAppName))
					require.NoError(t, err)
					require.NoError(t, fsSvc.WriteFile(ctx, certRel, freshCertPEM, constants.PermFilePublic))
					return auth.SealIdentityKey(ctx, fsSvc, c, c.AppKeyFile(constants.EvaluationAppName), freshKeyPEM)
				},
				clientFactory: func(hcfg harnessconfig.Config) (*harnessclient.Client, error) {
					cert, err := hcfg.Auth.GetClientCertificate(&tls.CertificateRequestInfo{})
					require.NoError(t, err)
					capturedCert = cert
					return &harnessclient.Client{}, nil
				},
			}

			var stderr bytes.Buffer
			client, err := inferenceEvalAppClient(context.Background(), &stderr, deps, fileSvc, cfg, &auth.ClientAuthContext{UserID: "owner-1"})
			require.NoError(t, err)
			require.NotNil(t, client)
			assert.Equal(t, 1, enrollerCalls)
			assert.NotNil(t, capturedCert)
			assert.Contains(t, stderr.String(), constants.EvaluationAppName)
		})
	}
}

func TestInferenceEvalAppClient_FailsClosedWithoutReenrollingWhenIdentityKeyStoreLocked(t *testing.T) {
	for _, lockErr := range []error{constants.ErrKeyStoreSSHAgentKeyMissing, constants.ErrKeyStoreLocked} {
		t.Run(lockErr.Error(), func(t *testing.T) {
			fileSvc := newEvalTestFileSvc(t)
			base := fileSvc.Resolve("")
			caKey, caCert, caBundle := mustGenerateCA(t, "current ztd Root CA")
			cfg := evalInferenceCredTestConfig(t, base, caBundle)
			cfg.IdentityKeyring = keystoretest.NewMemoryKeyring()

			certPEM, keyPEM := mustGenerateClientLeaf(t, caKey, caCert, time.Now().Add(7*24*time.Hour))
			certRel, err := fileSvc.RelFromAbs(cfg.AppCertFile(constants.EvaluationAppName))
			require.NoError(t, err)
			require.NoError(t, fileSvc.WriteFile(context.Background(), certRel, certPEM, constants.PermFilePublic))
			require.NoError(t, auth.SealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile(constants.EvaluationAppName), keyPEM))

			// Simulate a locked or missing-key identity keystore.
			cfg.IdentityKeyring = failingTestKeyring{name: "locked-store", retrieveErr: lockErr}

			enrollerCalls := 0
			deps := nativeEvalDeps{
				appEnroller: func(context.Context, io.Writer, fs.RuntimeFileService, *config.Config) error {
					enrollerCalls++
					return errors.New("enroller must not be called when keystore is locked")
				},
				clientFactory: func(harnessconfig.Config) (*harnessclient.Client, error) {
					t.Fatal("clientFactory must not be called when keystore is locked")
					return nil, nil
				},
			}

			_, err = inferenceEvalAppClient(context.Background(), io.Discard, deps, fileSvc, cfg, &auth.ClientAuthContext{UserID: "owner-1"})
			require.Error(t, err)
			require.ErrorIs(t, err, constants.ErrIdentityFileUnseal)
			require.ErrorIs(t, err, lockErr)
			assert.Zero(t, enrollerCalls, "locked keystore must fail closed instead of re-enrolling")
			assert.NotContains(t, err.Error(), "ztd auth enroll app", "locked keystore error must not falsely tell the operator to re-enroll")
		})
	}
}

func TestHeldEvalAppIdentity_ReusesLoadedCertAfterKeyStoreStopsAnswering(t *testing.T) {
	fileSvc := newEvalTestFileSvc(t)
	base := fileSvc.Resolve("")
	caKey, caCert, caBundle := mustGenerateCA(t, "current ztd Root CA")
	cfg := evalInferenceCredTestConfig(t, base, caBundle)
	cfg.IdentityKeyring = keystoretest.NewMemoryKeyring()

	certPEM, keyPEM := mustGenerateClientLeaf(t, caKey, caCert, time.Now().Add(7*24*time.Hour))
	certRel, err := fileSvc.RelFromAbs(cfg.AppCertFile(constants.EvaluationAppName))
	require.NoError(t, err)
	require.NoError(t, fileSvc.WriteFile(context.Background(), certRel, certPEM, constants.PermFilePublic))
	require.NoError(t, auth.SealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile(constants.EvaluationAppName), keyPEM))

	loads := 0
	held := heldEvalAppIdentity(func(fsSvc fs.RuntimeFileService, c *config.Config) (*tls.Certificate, error) {
		loads++
		return resolveInferenceProbeAppCredentials(fsSvc, c)
	})

	first, err := held(fileSvc, cfg)
	require.NoError(t, err)
	require.NotNil(t, first)
	assert.Equal(t, 1, loads)

	// Simulate an ssh-agent key expiring mid-rollout: the held cert stays usable.
	cfg.IdentityKeyring = failingTestKeyring{name: "expired-agent", retrieveErr: constants.ErrKeyStoreSSHAgentKeyMissing}
	second, err := held(fileSvc, cfg)
	require.NoError(t, err)
	assert.Same(t, first, second)
	assert.Equal(t, 1, loads)
}

func TestHeldEvalAppIdentity_InvalidatesOnCertOrTrustChangeAndDoesNotHoldFailures(t *testing.T) {
	fileSvc := newEvalTestFileSvc(t)
	base := fileSvc.Resolve("")
	caKey, caCert, caBundle := mustGenerateCA(t, "current ztd Root CA")
	cfg := evalInferenceCredTestConfig(t, base, caBundle)
	cfg.IdentityKeyring = keystoretest.NewMemoryKeyring()

	loads := 0
	held := heldEvalAppIdentity(func(fsSvc fs.RuntimeFileService, c *config.Config) (*tls.Certificate, error) {
		loads++
		return resolveInferenceProbeAppCredentials(fsSvc, c)
	})

	// Missing identity fails and is not held.
	_, err := held(fileSvc, cfg)
	require.ErrorIs(t, err, constants.ErrAppIdentityNotFound)
	assert.Equal(t, 1, loads)

	// Enrolling writes cert + key; next load succeeds and is held.
	certPEM1, keyPEM1 := mustGenerateClientLeaf(t, caKey, caCert, time.Now().Add(7*24*time.Hour))
	certRel, err := fileSvc.RelFromAbs(cfg.AppCertFile(constants.EvaluationAppName))
	require.NoError(t, err)
	require.NoError(t, fileSvc.WriteFile(context.Background(), certRel, certPEM1, constants.PermFilePublic))
	require.NoError(t, auth.SealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile(constants.EvaluationAppName), keyPEM1))

	first, err := held(fileSvc, cfg)
	require.NoError(t, err)
	require.NotNil(t, first)
	assert.Equal(t, 2, loads)

	// Replacing the certificate on disk forces a fresh unseal.
	certPEM2, keyPEM2 := mustGenerateClientLeaf(t, caKey, caCert, time.Now().Add(7*24*time.Hour))
	require.NoError(t, fileSvc.WriteFile(context.Background(), certRel, certPEM2, constants.PermFilePublic))
	require.NoError(t, auth.SealIdentityKey(context.Background(), fileSvc, cfg, cfg.AppKeyFile(constants.EvaluationAppName), keyPEM2))

	second, err := held(fileSvc, cfg)
	require.NoError(t, err)
	assert.NotSame(t, first, second)
	assert.Equal(t, 3, loads)

	// Changing the trust bundle to a new CA invalidates the held cert and rejects it as untrusted.
	_, _, newCABundle := mustGenerateCA(t, "rotated ztd Root CA")
	require.NoError(t, fileSvc.WriteFile(context.Background(), cfg.DefaultTrustBundleRelPath(), newCABundle, constants.PermFilePrivate))
	_, err = held(fileSvc, cfg)
	require.ErrorIs(t, err, constants.ErrAppIdentityUntrusted)
	assert.Equal(t, 4, loads)

	// Restore trust bundle, reload, then expire the cached leaf to confirm expiry invalidates the cache.
	require.NoError(t, fileSvc.WriteFile(context.Background(), cfg.DefaultTrustBundleRelPath(), caBundle, constants.PermFilePrivate))
	third, err := held(fileSvc, cfg)
	require.NoError(t, err)
	assert.Equal(t, 5, loads)
	expiredLeaf := *third.Leaf
	expiredLeaf.NotAfter = time.Now().Add(-time.Second)
	third.Leaf = &expiredLeaf
	_, err = held(fileSvc, cfg)
	require.NoError(t, err)
	assert.Equal(t, 6, loads)
}

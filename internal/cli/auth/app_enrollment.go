// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package auth

import (
	"bytes"
	"context"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	mathrand "math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	serviceauth "github.com/zerotrustdata/ztd/internal/services/auth"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/vault"
	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"

	"google.golang.org/protobuf/proto"
)

const (
	appEnrollHTTPTimeout     = 10 * time.Second
	appEnrollRedialInitial   = 2 * time.Second
	appEnrollRedialMax       = 30 * time.Second
	appEnrollRedialJitter    = 500 * time.Millisecond
	appEnrollDefaultDeadline = 30 * time.Minute

	appEnrollSubmitInitial  = 3 * time.Second
	appEnrollSubmitMax      = 30 * time.Second
	appEnrollSubmitJitter   = 1 * time.Second
	appEnrollSubmitDeadline = 30 * time.Minute
)

// AppEnrollmentApprover records the owner decision for the client's own
// pending request when the caller already holds the owner's CLI identity, so
// enrollment completes without a separate approve command. The target binds
// the request ID to the app CSR fingerprint this client generated; the Gateway
// still enforces owner authority server-side.
type AppEnrollmentApprover func(ctx context.Context, target models.PlatformEnrollmentDecisionTarget) error

// AppEnrollmentOptions provides optional overrides for app platform enrollment.
type AppEnrollmentOptions struct {
	GenerateSigningKey bool
	GatewayURL         string
	DeviceLinkKey      string
	InstanceID         string
	Hostname           string
	Approver           AppEnrollmentApprover
	HTTPClient         *http.Client
}

// appPendingState is the resumable pending enrollment attempt,
// sealed under the keystore master key at pki/pending-enrollment/app_<name>.json
// (the key and bearer token never touch disk in the clear) and removed on
// completion, denial, or expiry. Only the non-secret RootCAFingerprint is
// persisted for resumed status/completion handshakes, never the raw link key.
type appPendingState struct {
	SigningSeed       []byte    `json:"signing_seed,omitempty"`
	RequestID         string    `json:"request_id"`
	Token             string    `json:"token"`
	AppFingerprint    string    `json:"app_fingerprint"`
	RootCAFingerprint string    `json:"root_ca_fingerprint,omitempty"`
	KeyPEM            string    `json:"key_pem"`
	ExpiresAt         time.Time `json:"expires_at"`
	AppName           string    `json:"app_name"`
	InstanceID        string    `json:"instance_id"`
	Hostname          string    `json:"hostname"`
	CSRPEM            string    `json:"csr_pem"`
}

// AppPlatformEnrollmentClient drives the owner-approved platform
// enrollment protocol for application components.
type AppPlatformEnrollmentClient struct {
	generateSigningKey bool
	appName            string
	gatewayURL         string
	deviceLinkKey      string
	rootCAFingerprint  string
	instanceID         string
	hostname           string
	approver           AppEnrollmentApprover
	fileSvc            fs.RuntimeFileService
	cfg                *config.Config
	logger             *slog.Logger
	httpClient         *http.Client
}

// NewAppPlatformEnrollmentClient constructs an app platform enrollment client.
func NewAppPlatformEnrollmentClient(appName string, fileSvc fs.RuntimeFileService, cfg *config.Config, logger *slog.Logger, opts ...AppEnrollmentOptions) (*AppPlatformEnrollmentClient, error) {
	if err := models.ValidateAppName(appName); err != nil {
		return nil, err
	}
	if fileSvc == nil {
		return nil, fmt.Errorf("%w: file service is required for app platform enrollment", constants.ErrInternal)
	}
	if cfg == nil {
		return nil, fmt.Errorf("%w: config is required for app platform enrollment", constants.ErrInternal)
	}
	if logger == nil {
		logger = slog.Default()
	}

	var opt AppEnrollmentOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	hostname := opt.Hostname
	if hostname == "" {
		h, err := os.Hostname()
		if err != nil || h == "" {
			hostname = "localhost"
		} else {
			hostname = h
		}
	}

	instanceID := opt.InstanceID
	if instanceID == "" {
		instanceID = fmt.Sprintf("app-%s-%s", appName, hostname)
	}

	deviceLinkKey := strings.TrimSpace(opt.DeviceLinkKey)
	var rootCAFingerprint string
	if deviceLinkKey != "" {
		parsed, err := certs.ParseDeviceLinkKey(deviceLinkKey)
		if err != nil {
			return nil, err
		}
		rootCAFingerprint = parsed.RootCAFingerprintHex()
	}

	gatewayURL := opt.GatewayURL
	if gatewayURL == "" {
		gatewayURL = cfg.OperatorPublicURL()
	}
	gatewayURL = strings.TrimRight(gatewayURL, "/")

	return &AppPlatformEnrollmentClient{
		generateSigningKey: opt.GenerateSigningKey,
		appName:            appName,
		gatewayURL:         gatewayURL,
		deviceLinkKey:      deviceLinkKey,
		rootCAFingerprint:  rootCAFingerprint,
		instanceID:         instanceID,
		hostname:           hostname,
		approver:           opt.Approver,
		fileSvc:            fileSvc,
		cfg:                cfg,
		logger:             logger,
		httpClient:         opt.HTTPClient,
	}, nil
}

// Enroll performs the platform enrollment sequence for the application.
// If a resumable pending attempt exists on disk, it resumes from that state.
// Output instructions are written to out (e.g. cmd.OutOrStdout()).
func (c *AppPlatformEnrollmentClient) Enroll(ctx context.Context, out io.Writer) (*models.PlatformEnrollmentCompleteResponse, error) {
	pendingPath := c.pendingStatePath()

	// Step 1: Load persisted pending attempt if it exists.
	pending, err := c.loadPendingState(pendingPath)
	if err != nil {
		return nil, err
	}

	var (
		token, requestID string
		appFP            string
		appKeyPEM        string
		appKey           *mldsa.PrivateKey
	)

	if pending != nil && pending.Token != "" && (pending.ExpiresAt.IsZero() || time.Now().Before(pending.ExpiresAt)) {
		if (len(pending.SigningSeed) != 0 && len(pending.SigningSeed) != pqcrypto.SeedSize) || (c.generateSigningKey && len(pending.SigningSeed) == 0) {
			return nil, fmt.Errorf("app enrollment: pending signing identity: %w", constants.ErrAppSigningKeyInvalid)
		}
		c.instanceID = pending.InstanceID
		c.hostname = pending.Hostname
		defer vault.SecureZero(pending.SigningSeed)
		token = pending.Token
		requestID = pending.RequestID
		appFP = pending.AppFingerprint
		appKeyPEM = pending.KeyPEM
		appKey, err = pqcrypto.ParsePrivateKeyPEM([]byte(appKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("app enrollment: resume private key: %w", err)
		}
		if requestID != "" {
			resolvedClient, rErr := c.resolveHTTPClient(pending)
			if rErr != nil {
				return nil, rErr
			}
			copied := *c
			copied.httpClient = resolvedClient
			c = &copied
			c.logger.Info("app enrollment: resuming pending attempt", "app_name", c.appName, "request_id", requestID)
		} else {
			if c.rootCAFingerprint != "" && pending.RootCAFingerprint == "" {
				pending.RootCAFingerprint = c.rootCAFingerprint
			}
			resolvedClient, rErr := c.resolveHTTPClient(pending)
			if rErr != nil {
				return nil, rErr
			}
			copied := *c
			copied.httpClient = resolvedClient
			c = &copied
			createResp, submitErr := c.submitRequest(ctx, pending, token)
			if submitErr != nil {
				return nil, submitErr
			}
			requestID = createResp.RequestID
			pending.RequestID = requestID
			pending.ExpiresAt = createResp.ExpiresAt
			if err := c.persistPendingState(pendingPath, pending); err != nil {
				return nil, err
			}
		}
	} else {
		// Step 2: Generate new key and CSR.
		csrPEM, key, err := GenerateCSR(fmt.Sprintf("ztd-app-%s", c.appName))
		if err != nil {
			return nil, err
		}
		appKey = key

		appFP, err = csrFingerprint(csrPEM)
		if err != nil {
			return nil, fmt.Errorf("app enrollment: app csr fingerprint: %w", err)
		}

		appKeyPEMBytes, err := pqcrypto.MarshalPrivateKeyPEM(appKey)
		if err != nil {
			return nil, fmt.Errorf("app enrollment: encode app key: %w", err)
		}
		appKeyPEM = string(appKeyPEMBytes)

		token, err = models.NewPlatformEnrollmentToken()
		if err != nil {
			return nil, fmt.Errorf("app enrollment: generate request token: %w", err)
		}

		// Persist pending state with 0600 permissions.
		pending = &appPendingState{
			RequestID:         requestID,
			Token:             token,
			AppFingerprint:    appFP,
			RootCAFingerprint: c.rootCAFingerprint,
			KeyPEM:            appKeyPEM,
			AppName:           c.appName,
			InstanceID:        c.instanceID,
			Hostname:          c.hostname,
			CSRPEM:            csrPEM,
		}
		resolvedClient, rErr := c.resolveHTTPClient(pending)
		if rErr != nil {
			return nil, rErr
		}
		copied := *c
		copied.httpClient = resolvedClient
		c = &copied
		if c.generateSigningKey {
			pending.SigningSeed = make([]byte, pqcrypto.SeedSize)
			if _, err := rand.Read(pending.SigningSeed); err != nil {
				return nil, fmt.Errorf("app enrollment: generate signing seed: %w", err)
			}
			defer vault.SecureZero(pending.SigningSeed)
		}
		if err := c.persistPendingState(pendingPath, pending); err != nil {
			return nil, err
		}
		createResp, err := c.submitRequest(ctx, pending, token)
		if err != nil {
			return nil, err
		}
		requestID = createResp.RequestID
		pending.RequestID = requestID
		pending.ExpiresAt = createResp.ExpiresAt
		if err := c.persistPendingState(pendingPath, pending); err != nil {
			return nil, err
		}

		c.logger.Info("app enrollment: request submitted", "app_name", c.appName, "request_id", requestID, "fingerprint", appFP)
		if out != nil {
			fmt.Fprintf(out, "Enrollment request submitted for application %q.\n", c.appName)
			if c.approver == nil {
				fmt.Fprintf(out, "Approve on the Gateway host with:\n%s auth enroll approve %s\n", constants.LocalBinaryName, requestID)
				if url := strings.TrimSpace(createResp.ApprovalURL); url != "" {
					fmt.Fprintf(out, "Passkey approval URL: %s\n", url)
				}
			}
		}
	}

	var signingKey *mldsa.PrivateKey
	fingerprints := models.PlatformEnrollmentCSRFingerprints{App: appFP}
	if len(pending.SigningSeed) != 0 {
		signingKey, err = pqcrypto.NewPrivateKeyFromSeed(pending.SigningSeed)
		if err != nil {
			return nil, fmt.Errorf("app enrollment: signing identity: %w", constants.ErrAppSigningKeyInvalid)
		}
		fingerprints.SigningKey = pqcrypto.KeyID(signingKey.PublicKey())
	}
	if out != nil {
		for _, fingerprint := range PlatformEnrollmentFingerprints(fingerprints) {
			fmt.Fprintf(out, "%s: %s\n", fingerprint.Label, fingerprint.Value)
		}
	}
	if c.approver != nil {
		target := models.PlatformEnrollmentDecisionTarget{
			RequestID:    requestID,
			Fingerprints: fingerprints,
		}
		if err := c.approver(ctx, target); err != nil {
			var l3Err *models.PlatformEnrollmentL3RequiredError
			if errors.As(err, &l3Err) {
				if out != nil {
					if err := WritePlatformEnrollmentSuspension(out, l3Err.Suspension); err != nil {
						return nil, fmt.Errorf("app enrollment: write approval instructions: %w", err)
					}
					fmt.Fprintf(out, "Awaiting passkey approval...\n")
				}
			} else {
				return nil, fmt.Errorf("app enrollment: owner approval of %s: %w", requestID, err)
			}
		}
	}

	// Step 3: Hold on the status endpoint until the owner decides.
	deadline := appEnrollDefaultDeadline
	if pending != nil && !pending.ExpiresAt.IsZero() {
		deadline = time.Until(pending.ExpiresAt)
	}
	if err := c.awaitDecision(ctx, token, deadline); err != nil {
		if isTerminalAppEnrollmentError(err) {
			// Terminal: the request can never complete, so the pending key and
			// token are dead material. Remove them with the attempt.
			if rmErr := c.removePendingState(pendingPath); rmErr != nil {
				c.logger.Warn("app enrollment: failed to remove terminal pending state", "error", rmErr)
			}
		}
		return nil, err
	}

	// Step 4: Sign the completion transcript.
	tokenHashStr := models.PlatformEnrollmentTokenHash(token)
	transcript, err := buildAppCompletionTranscript(requestID, tokenHashStr, c.instanceID, fingerprints)
	if err != nil {
		return nil, err
	}
	appProof, err := signTranscript(appKey, transcript)
	if err != nil {
		return nil, fmt.Errorf("app enrollment: sign app proof: %w", err)
	}

	// Step 5: Submit completion.
	proofs := models.PlatformEnrollmentProofs{App: appProof}
	if signingKey != nil {
		digest := sha256.Sum256(transcript)
		sig, err := pqcrypto.Sign(signingKey, digest[:])
		if err != nil {
			return nil, fmt.Errorf("app enrollment: sign signing-key proof: %w", err)
		}
		proofs.SigningKey = base64.RawURLEncoding.EncodeToString(sig)
	}
	completionResp, err := c.submitCompletion(ctx, token, proofs)
	if err != nil {
		return nil, err
	}
	if completionResp.App == nil || completionResp.App.AppCert == "" {
		return nil, fmt.Errorf("app enrollment: completion response missing app credentials")
	}

	// Step 6: Write credentials to disk and clear pending state.
	if signingKey != nil {
		signingRel, err := c.fileSvc.RelFromAbs(c.cfg.AppSigningKeyFile(c.appName))
		if err != nil {
			return nil, fmt.Errorf("app enrollment: signing key path: %w", err)
		}
		if err := sealIdentityFile(ctx, c.fileSvc, c.cfg, filepath.ToSlash(signingRel), pending.SigningSeed); err != nil {
			return nil, fmt.Errorf("app enrollment: seal signing key: %w", err)
		}
	}
	if err := c.writeCredentials(completionResp.App, appKeyPEM, pending); err != nil {
		return nil, err
	}
	if err := c.removePendingState(pendingPath); err != nil && !isNotFound(err) {
		return nil, fmt.Errorf("app enrollment: remove completed pending state: %w", err)
	}

	c.logger.Info("app enrollment: completed successfully", "app_name", c.appName, "app_id", completionResp.App.AppID)
	if out != nil {
		fmt.Fprintf(out, "Application %q enrolled successfully (App ID: %s).\n", c.appName, completionResp.App.AppID)
	}

	return completionResp, nil
}

// LoadIdentity loads and verifies the installed TLS certificate for this client's appName.
func (c *AppPlatformEnrollmentClient) LoadIdentity() (*tls.Certificate, error) {
	return LoadAppIdentity(c.fileSvc, c.cfg, c.appName)
}

// HasValidIdentity checks if this client's application has a valid, non-expired identity.
func (c *AppPlatformEnrollmentClient) HasValidIdentity() bool {
	return HasValidAppIdentity(c.fileSvc, c.cfg, c.appName)
}

// LoadAppIdentity loads and verifies the installed TLS certificate for the given appName.
func LoadAppIdentity(fileSvc fs.RuntimeFileService, cfg *config.Config, appName string) (*tls.Certificate, error) {
	if err := models.ValidateAppName(appName); err != nil {
		return nil, err
	}
	if fileSvc == nil || cfg == nil {
		return nil, constants.ErrInternal
	}

	certPath := cfg.AppCertFile(appName)
	keyPath := cfg.AppKeyFile(appName)

	certRel, err := fileSvc.RelFromAbs(certPath)
	if err != nil {
		certRel = certPath
	}

	certPEM, err := fileSvc.ReadFile(context.Background(), certRel)
	if err != nil {
		return nil, fmt.Errorf("%w: failed to read app cert for %q: %w", constants.ErrAppIdentityNotFound, appName, err)
	}
	keyPEM, err := UnsealIdentityKey(context.Background(), fileSvc, cfg, keyPath)
	if err != nil {
		if isNotFound(err) {
			return nil, fmt.Errorf("%w: failed to read app key for %q: %w", constants.ErrAppIdentityNotFound, appName, err)
		}
		return nil, fmt.Errorf("app identity %q: %w", appName, err)
	}
	defer vault.SecureZero(keyPEM)

	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid cert/key pair for %q: %w", constants.ErrAppIdentityNotFound, appName, err)
	}

	if len(tlsCert.Certificate) == 0 {
		return nil, fmt.Errorf("%w: no certificates found for %q", constants.ErrAppIdentityNotFound, appName)
	}

	leaf, err := x509.ParseCertificate(tlsCert.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("%w: failed to parse certificate for %q: %w", constants.ErrAppIdentityNotFound, appName, err)
	}

	now := time.Now()
	if now.After(leaf.NotAfter) {
		return nil, fmt.Errorf("%w: app certificate for %q expired at %s", constants.ErrAppIdentityExpired, appName, leaf.NotAfter.Format(time.RFC3339))
	}
	if now.Before(leaf.NotBefore) {
		return nil, fmt.Errorf("%w: app certificate for %q not yet valid", constants.ErrAppIdentityNotFound, appName)
	}

	// Verify certificate chain against gateway trust bundle if available.
	trustBundlePEM, err := ReadTrustBundle(fileSvc, cfg)
	if err == nil && len(trustBundlePEM) > 0 {
		pool := x509.NewCertPool()
		if pool.AppendCertsFromPEM(trustBundlePEM) {
			intermediates := x509.NewCertPool()
			for _, extra := range tlsCert.Certificate[1:] {
				if extraCert, err := x509.ParseCertificate(extra); err == nil {
					intermediates.AddCert(extraCert)
				}
			}
			opts := x509.VerifyOptions{
				Roots:         pool,
				Intermediates: intermediates,
				CurrentTime:   now,
				KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
			}
			if _, err := leaf.Verify(opts); err != nil {
				return nil, fmt.Errorf("%w: app certificate for %q untrusted: %w", constants.ErrAppIdentityUntrusted, appName, err)
			}
		}
	}

	tlsCert.Leaf = leaf
	return &tlsCert, nil
}

// AppIdentityState is the local enrollment state of an application identity.
type AppIdentityState string

const (
	AppIdentityAbsent   AppIdentityState = "absent"
	AppIdentityPending  AppIdentityState = "pending"
	AppIdentityExpired  AppIdentityState = "expired"
	AppIdentityEnrolled AppIdentityState = "enrolled"
)

// InspectAppIdentity reports the local enrollment state of appName from its
// public certificate and the presence of a pending enrollment attempt. It
// unseals nothing and does not contact the Gateway, so it can say which setup
// step comes next; LoadAppIdentity stays the authority on whether the
// identity can authenticate.
func InspectAppIdentity(fileSvc fs.RuntimeFileService, cfg *config.Config, appName string) (AppIdentityState, error) {
	if err := models.ValidateAppName(appName); err != nil {
		return "", err
	}
	if fileSvc == nil || cfg == nil {
		return "", constants.ErrInternal
	}

	certRel, err := fileSvc.RelFromAbs(cfg.AppCertFile(appName))
	if err != nil {
		certRel = cfg.AppCertFile(appName)
	}
	certPEM, err := fileSvc.ReadFile(context.Background(), certRel)
	switch {
	case err == nil:
		block, _ := pem.Decode(certPEM)
		if block == nil {
			return "", fmt.Errorf("%w: app certificate for %q is not PEM", constants.ErrAppIdentityNotFound, appName)
		}
		leaf, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return "", fmt.Errorf("%w: failed to parse certificate for %q: %w", constants.ErrAppIdentityNotFound, appName, err)
		}
		if time.Now().After(leaf.NotAfter) {
			return AppIdentityExpired, nil
		}
		return AppIdentityEnrolled, nil
	case !isNotFound(err):
		return "", fmt.Errorf("app identity %q: read certificate: %w", appName, err)
	}

	pending, err := fileSvc.FileExists(context.Background(), appPendingStatePath(appName))
	if err != nil {
		return "", fmt.Errorf("app identity %q: check pending enrollment: %w", appName, err)
	}
	if pending {
		return AppIdentityPending, nil
	}
	return AppIdentityAbsent, nil
}

// HasValidAppIdentity returns true if an unexpired, trusted certificate exists for appName.
func HasValidAppIdentity(fileSvc fs.RuntimeFileService, cfg *config.Config, appName string) bool {
	_, err := LoadAppIdentity(fileSvc, cfg, appName)
	return err == nil
}

// PendingAppEnrollmentRequestID returns the request ID stored in appName's
// local pending enrollment attempt, or "" when no pending attempt exists.
func PendingAppEnrollmentRequestID(fileSvc fs.RuntimeFileService, cfg *config.Config, appName string) (string, error) {
	if err := models.ValidateAppName(appName); err != nil {
		return "", err
	}
	if fileSvc == nil || cfg == nil {
		return "", constants.ErrInternal
	}
	client := &AppPlatformEnrollmentClient{appName: appName, fileSvc: fileSvc, cfg: cfg}
	pending, err := client.loadPendingState(client.pendingStatePath())
	if err != nil {
		return "", err
	}
	if pending == nil {
		return "", nil
	}
	return pending.RequestID, nil
}

// --- Internal Implementation ---

func (c *AppPlatformEnrollmentClient) pendingStatePath() string {
	return appPendingStatePath(c.appName)
}

func appPendingStatePath(appName string) string {
	return filepath.Join(constants.PkiDirname, constants.PkiSubdirPendingEnroll, fmt.Sprintf("app_%s.json", appName))
}

func (c *AppPlatformEnrollmentClient) loadPendingState(relPath string) (*appPendingState, error) {
	exists, err := c.fileSvc.FileExists(context.Background(), relPath)
	if err != nil {
		return nil, fmt.Errorf("app enrollment: check pending state exists: %w", err)
	}
	if !exists {
		return nil, nil
	}
	data, err := unsealIdentityFile(context.Background(), c.fileSvc, c.cfg, filepath.ToSlash(relPath))
	if err != nil {
		return nil, fmt.Errorf("app enrollment: read pending state: %w", err)
	}
	defer vault.SecureZero(data)
	var state appPendingState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("app enrollment: parse pending state: %w", err)
	}
	return &state, nil
}

func (c *AppPlatformEnrollmentClient) persistPendingState(relPath string, state *appPendingState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("app enrollment: marshal pending state: %w", err)
	}
	defer vault.SecureZero(data)
	if err := sealIdentityFile(context.Background(), c.fileSvc, c.cfg, filepath.ToSlash(relPath), data); err != nil {
		return fmt.Errorf("app enrollment: write pending state: %w", err)
	}
	return nil
}

func isTerminalAppEnrollmentError(err error) bool {
	return errors.Is(err, constants.ErrPlatformEnrollmentRequestDenied) ||
		errors.Is(err, constants.ErrPlatformEnrollmentRequestExpired) ||
		errors.Is(err, constants.ErrPlatformEnrollmentRevoked)
}

func (c *AppPlatformEnrollmentClient) removePendingState(relPath string) error {
	return c.fileSvc.Remove(context.Background(), relPath)
}

func (c *AppPlatformEnrollmentClient) submitRequest(ctx context.Context, pending *appPendingState, token string) (*models.PlatformEnrollmentCreateResponse, error) {
	endpoint := c.gatewayURL + constants.APIPaths.AuthPlatformEnrollmentRequest
	payload := models.PlatformEnrollmentCreateRequest{
		ComponentKind: models.PlatformComponentApplication,
		AppName:       c.appName,
		InstanceID:    c.instanceID,
		Hostname:      c.hostname,
		TokenHash:     models.PlatformEnrollmentTokenHash(token),
		DeviceLinkKey: c.deviceLinkKey,
		App: &models.PlatformAppCSRPayload{
			CSRPEM: pending.CSRPEM,
		},
	}
	if len(pending.SigningSeed) != 0 {
		key, err := pqcrypto.NewPrivateKeyFromSeed(pending.SigningSeed)
		if err != nil {
			return nil, fmt.Errorf("app enrollment: signing identity: %w", constants.ErrAppSigningKeyInvalid)
		}
		payload.App.SigningPublicKey = pqcrypto.EncodePublicKeyHex(key.PublicKey())
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("app enrollment: marshal request: %w", err)
	}

	delay := appEnrollSubmitInitial
	deadline := time.Now().Add(appEnrollSubmitDeadline)
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("app enrollment: create request: %w", err)
		}
		req.Header.Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)

		resp, err := c.doHTTPRequest(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("app enrollment: submit request: %w", err)
		}

		respBody, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("app enrollment: read request response: %w", err)
		}

		if resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK {
			var createResp models.PlatformEnrollmentCreateResponse
			if err := json.Unmarshal(respBody, &createResp); err != nil {
				return nil, fmt.Errorf("app enrollment: parse create response: %w", err)
			}
			return &createResp, nil
		}

		gwErr := httpclient.DecodeGatewayError(resp.StatusCode, respBody)
		if errors.Is(gwErr, constants.ErrPlatformEnrollmentRequiresBootstrap) {
			if time.Now().After(deadline) {
				return nil, fmt.Errorf("app enrollment: timed out waiting for gateway bootstrap: %w", gwErr)
			}
			if waitErr := c.sleep(ctx, delay, appEnrollSubmitJitter); waitErr != nil {
				return nil, waitErr
			}
			delay = time.Duration(math.Min(float64(delay*2), float64(appEnrollSubmitMax)))
			continue
		}

		if resp.StatusCode != http.StatusConflict {
			return nil, fmt.Errorf("app enrollment: request rejected: %w", gwErr)
		}
		_ = c.removePendingState(c.pendingStatePath())
		if errors.Is(gwErr, constants.ErrDeviceLinkKeyConsumed) {
			// Starting again with the same key cannot succeed; the owner must
			// mint a new Device Link Key.
			return nil, fmt.Errorf("app enrollment: pending state cleared: %w", gwErr)
		}
		if errors.Is(gwErr, constants.ErrPlatformEnrollmentSigningKeyConflict) {
			return nil, fmt.Errorf("app enrollment: %w", gwErr)
		}
		return nil, fmt.Errorf("app enrollment: pending request conflicts with gateway state; pending state cleared, start enrollment again to create a fresh request: %w", gwErr)
	}
}

// awaitDecision holds the status request until the owner decides. The Gateway
// holds wait=true while the request is pending and answers on a committed
// decision, expiry, or cancellation, so the requester wakes on the decision
// instead of polling for it. A dropped connection or a rate-limited response
// redials after a bounded delay.
func (c *AppPlatformEnrollmentClient) awaitDecision(ctx context.Context, token string, deadline time.Duration) error {
	endpoint := fmt.Sprintf("%s%s?token=%s&wait=true", c.gatewayURL, constants.APIPaths.AuthPlatformEnrollmentStatus, url.QueryEscape(token))
	holdCtx, cancelHold := context.WithTimeout(ctx, deadline)
	defer cancelHold()

	delay := appEnrollRedialInitial
	for {
		if holdCtx.Err() != nil {
			return fmt.Errorf("app enrollment: timed out waiting for owner approval: %w", holdCtx.Err())
		}

		req, err := http.NewRequestWithContext(holdCtx, http.MethodGet, endpoint, nil)
		if err != nil {
			return fmt.Errorf("app enrollment: create status request: %w", err)
		}

		resp, err := c.doHTTPRequest(holdCtx, req)
		if err != nil {
			if waitErr := c.sleep(holdCtx, delay, appEnrollRedialJitter); waitErr != nil {
				return waitErr
			}
			delay = time.Duration(math.Min(float64(delay*2), float64(appEnrollRedialMax)))
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests {
			retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"))
			resp.Body.Close()
			wait := retryAfter
			if wait == 0 {
				wait = delay
			}
			if waitErr := c.sleep(holdCtx, wait, appEnrollRedialJitter); waitErr != nil {
				return waitErr
			}
			delay = time.Duration(math.Min(float64(delay*2), float64(appEnrollRedialMax)))
			continue
		}

		respBody, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return fmt.Errorf("app enrollment: read status response: %w", err)
		}

		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("app enrollment: status query failed: %w", httpclient.DecodeGatewayError(resp.StatusCode, respBody))
		}

		var statusResp models.PlatformEnrollmentStatusResponse
		if err := json.Unmarshal(respBody, &statusResp); err != nil {
			return fmt.Errorf("app enrollment: parse status response: %w", err)
		}

		switch statusResp.State {
		case models.PlatformEnrollmentStateApproved, models.PlatformEnrollmentStateCompleted:
			return nil
		case models.PlatformEnrollmentStateDenied:
			return fmt.Errorf("app enrollment: %w", constants.ErrPlatformEnrollmentRequestDenied)
		case models.PlatformEnrollmentStateExpired:
			return fmt.Errorf("app enrollment: %w", constants.ErrPlatformEnrollmentRequestExpired)
		case models.PlatformEnrollmentStateRevoked:
			return fmt.Errorf("app enrollment: %w", constants.ErrPlatformEnrollmentRevoked)
		}

		// The Gateway answered while still pending, so hold again after a
		// bounded pause rather than spin on an early answer.
		if waitErr := c.sleep(holdCtx, appEnrollRedialInitial, appEnrollRedialJitter); waitErr != nil {
			return waitErr
		}
		delay = appEnrollRedialInitial
	}
}

func (c *AppPlatformEnrollmentClient) submitCompletion(ctx context.Context, token string, proofs models.PlatformEnrollmentProofs) (*models.PlatformEnrollmentCompleteResponse, error) {
	endpoint := c.gatewayURL + constants.APIPaths.AuthPlatformEnrollmentComplete
	payload := models.PlatformEnrollmentCompleteRequest{
		Token:  token,
		Proofs: proofs,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("app enrollment: marshal completion: %w", err)
	}

	compCtx, cancel := context.WithTimeout(ctx, appEnrollHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(compCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("app enrollment: create completion request: %w", err)
	}
	req.Header.Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)
	req.Header.Set(constants.HeaderCacheControl, "no-store")

	resp, err := c.doHTTPRequest(compCtx, req)
	if err != nil {
		return nil, fmt.Errorf("app enrollment: submit completion: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("app enrollment: read completion response: %w", err)
	}
	if resp.StatusCode != http.StatusCreated {
		return nil, fmt.Errorf("app enrollment: completion rejected: %w", httpclient.DecodeGatewayError(resp.StatusCode, respBody))
	}

	var completionResp models.PlatformEnrollmentCompleteResponse
	if err := json.Unmarshal(respBody, &completionResp); err != nil {
		return nil, fmt.Errorf("app enrollment: parse completion response: %w", err)
	}
	return &completionResp, nil
}

func (c *AppPlatformEnrollmentClient) writeCredentials(creds *models.PlatformEnrollmentAppCredentials, keyPEM string, pending *appPendingState) error {
	expectedFP := c.rootCAFingerprint
	if expectedFP == "" && pending != nil {
		expectedFP = pending.RootCAFingerprint
	}
	if creds.TrustBundle != "" && expectedFP != "" {
		bundleFP, err := certs.RootCAFingerprintFromPEM([]byte(creds.TrustBundle))
		if err != nil {
			return fmt.Errorf("app enrollment: verify returned trust bundle: %w", err)
		}
		pinnedFP, err := certs.ParseRootCAFingerprintHex(expectedFP)
		if err != nil {
			return fmt.Errorf("app enrollment: invalid pinned root CA fingerprint: %w", err)
		}
		if bundleFP != pinnedFP {
			return fmt.Errorf("app enrollment: %w: returned trust bundle root CA does not match device link key", constants.ErrDeviceLinkKeyCAMismatch)
		}
	}
	certRel, err := c.fileSvc.RelFromAbs(c.cfg.AppCertFile(c.appName))
	if err != nil {
		certRel = c.cfg.AppCertFile(c.appName)
	}
	keyRel, err := c.fileSvc.RelFromAbs(c.cfg.AppKeyFile(c.appName))
	if err != nil {
		keyRel = c.cfg.AppKeyFile(c.appName)
	}

	fullCertPEM := strings.TrimSpace(creds.AppCert)
	if creds.CertChain != "" {
		fullCertPEM = fmt.Sprintf("%s\n%s", fullCertPEM, strings.TrimSpace(creds.CertChain))
	}

	if err := c.fileSvc.WriteFile(context.Background(), certRel, []byte(fullCertPEM), constants.PermFilePublic); err != nil {
		return fmt.Errorf("app enrollment: write app cert: %w", err)
	}
	if err := sealIdentityFile(context.Background(), c.fileSvc, c.cfg, filepath.ToSlash(keyRel), []byte(keyPEM)); err != nil {
		return fmt.Errorf("app enrollment: write app key: %w", err)
	}

	if creds.TrustBundle != "" {
		trustBundleRel := c.cfg.DefaultTrustBundleRelPath()
		exists, _ := c.fileSvc.FileExists(context.Background(), trustBundleRel)
		if !exists {
			_ = c.fileSvc.WriteFile(context.Background(), trustBundleRel, []byte(creds.TrustBundle), constants.PermFilePublic)
		}
	}

	return nil
}

func (c *AppPlatformEnrollmentClient) sleep(ctx context.Context, base, maxJitter time.Duration) error {
	jitter := time.Duration(0)
	if maxJitter > 0 {
		jitter = time.Duration(mathrand.Int64N(int64(maxJitter))) //nolint:gosec
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(base + jitter):
		return nil
	}
}

// --- Completion Transcript & Proof ---

func buildAppCompletionTranscript(requestID, tokenHash, instanceID string, fingerprints models.PlatformEnrollmentCSRFingerprints) ([]byte, error) {
	message := &commonv1.PlatformEnrollmentCompletionTranscript{
		ProtocolVersion: constants.PlatformEnrollmentProtocolVersion,
		RequestId:       requestID,
		TokenHash:       tokenHash,
		ComponentKind:   commonv1.PlatformComponentKind_PLATFORM_COMPONENT_KIND_APPLICATION,
		InstanceId:      instanceID,
		Fingerprints: &commonv1.PlatformEnrollmentFingerprints{
			App:        fingerprints.App,
			SigningKey: fingerprints.SigningKey,
		},
	}
	encoded, err := (proto.MarshalOptions{Deterministic: true}).Marshal(message)
	if err != nil {
		return nil, fmt.Errorf("app enrollment: marshal completion transcript: %w", err)
	}
	return encoded, nil
}

func signTranscript(privateKey *mldsa.PrivateKey, transcript []byte) (string, error) {
	digest := sha256.Sum256(transcript)
	signature, err := pqcrypto.Sign(privateKey, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign transcript: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(signature), nil
}

func csrFingerprint(csrPEM string) (string, error) {
	return serviceauth.CSRFingerprint(csrPEM)
}

func (c *AppPlatformEnrollmentClient) resolveHTTPClient(pending *appPendingState) (*http.Client, error) {
	if c.httpClient != nil {
		return c.httpClient, nil
	}
	fpHex := c.rootCAFingerprint
	if fpHex == "" && pending != nil {
		fpHex = strings.TrimSpace(pending.RootCAFingerprint)
	}
	if fpHex != "" {
		fp, err := certs.ParseRootCAFingerprintHex(fpHex)
		if err != nil {
			return nil, fmt.Errorf("app enrollment: %w", err)
		}
		return &http.Client{
			Timeout:   httpclient.DefaultTimeout,
			Transport: httpclient.NewIPv4Transport(certs.DeviceLinkTLSConfig(fp, tlsServerNameForURL(c.gatewayURL))),
		}, nil
	}
	if bundleBytes, err := ReadTrustBundle(c.fileSvc, c.cfg); err == nil && len(bundleBytes) > 0 {
		return BuildTrustedClient(c.fileSvc, c.cfg, httpclient.DefaultTimeout)
	}
	return nil, fmt.Errorf("app enrollment: %w: pass --link-key <key> (minted on the Gateway via 'ztd operator link-key' or the Console), or run from a directory holding the Gateway trust bundle", constants.ErrDeviceLinkKeyRequired)
}

func (c *AppPlatformEnrollmentClient) doHTTPRequest(ctx context.Context, req *http.Request) (*http.Response, error) {
	client := c.httpClient
	if client == nil {
		var err error
		client, err = c.resolveHTTPClient(nil)
		if err != nil {
			return nil, err
		}
	}
	return client.Do(req.WithContext(ctx))
}

func parseRetryAfter(value string) time.Duration {
	if value == "" {
		return 0
	}
	var seconds int
	if _, err := fmt.Sscanf(value, "%d", &seconds); err != nil || seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

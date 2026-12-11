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
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pkg/certutil"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/auth"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// EnrollmentClient is the gateway enrollment transport. It performs ONLY
// HTTP I/O and response validation: it receives a context.Context, returns
// typed EnrollmentArtifacts, and writes no files, performs no UI/platform
// work, and never opens a browser. Per §4.1, this replaces the transport
// slices of BootstrapWithURL/CLIEnroll/ReEnroll/EnrollWithGateway with one
// typed client surface per operation.
//
// All methods centralize:
//   - HTTP status + JSON parsing
//   - Success/structured-error handling
//   - Required session/user/certificate field validation
//   - PEM/cert validity and cert/key public-key matching
//   - Full trust-bundle parse and root-anchor discovery
//   - Fingerprint pin verification when the caller supplies a pin
//
// The client is safe for concurrent use (it holds no mutable state).
type EnrollmentClient struct {
	httpClient        *http.Client
	cfg               *config.Config
	fileSvc           fs.RuntimeFileService
	deviceLinkKey     string
	systemFingerprint func() (string, error)
}

// NewEnrollmentClient returns an enrollment client for bootstrap, recovery,
// and mTLS CLI lifecycle operations. The CLI rotation/renewal methods build
// their own mTLS client from the local identity via BuildMTLSClient.
//
// systemFingerprint, when nil, defaults to the production fingerprint
// generator. It is injectable for tests.
func NewEnrollmentClient(cfg *config.Config, systemFingerprint func() (string, error)) *EnrollmentClient {
	return NewEnrollmentClientWithTrust(nil, cfg, "", systemFingerprint)
}

// NewEnrollmentClientWithTrust returns an enrollment client configured with
// fileSvc (for same-host runtime trust-bundle discovery) and an optional JIT
// Device Link Key (for remote pre-mTLS TLS 1.3 handshake pinning and recovery).
func NewEnrollmentClientWithTrust(fileSvc fs.RuntimeFileService, cfg *config.Config, deviceLinkKey string, systemFingerprint func() (string, error)) *EnrollmentClient {
	if systemFingerprint == nil {
		systemFingerprint = defaultSystemFingerprint
	}
	return &EnrollmentClient{
		httpClient:        &http.Client{Timeout: httpTimeout, Transport: httpclient.NewIPv4Transport(nil)},
		cfg:               cfg,
		fileSvc:           fileSvc,
		deviceLinkKey:     strings.TrimSpace(deviceLinkKey),
		systemFingerprint: systemFingerprint,
	}
}

// WithDeviceLinkKey returns a shallow copy of c bound to deviceLinkKey.
func (c *EnrollmentClient) WithDeviceLinkKey(deviceLinkKey string) *EnrollmentClient {
	copied := *c
	copied.deviceLinkKey = strings.TrimSpace(deviceLinkKey)
	return &copied
}

func tlsServerNameForURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "localhost"
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return "localhost"
	}
	return host
}

// preMTLSClient returns the HTTP client for pre-mTLS enrollment endpoints
// (bootstrap, bootstrap status, CA bundle discovery, and CLI recovery).
// Plain http:// URLs (test mocks) use c.httpClient directly; https:// URLs
// authenticate the Gateway either via a JIT Device Link Key (TLS 1.3 handshake
// Root CA fingerprint pin) or via the local runtime/custom trust bundle.
func (c *EnrollmentClient) preMTLSClient(targetURL string) (*http.Client, error) {
	linkKey := strings.TrimSpace(c.deviceLinkKey)
	if strings.HasPrefix(strings.ToLower(targetURL), "http://") {
		if linkKey != "" {
			if _, err := certs.ParseDeviceLinkKey(linkKey); err != nil {
				return nil, err
			}
		}
		return c.httpClient, nil
	}
	if linkKey != "" {
		parsed, err := certs.ParseDeviceLinkKey(linkKey)
		if err != nil {
			return nil, err
		}
		return &http.Client{
			Timeout:   httpTimeout,
			Transport: httpclient.NewIPv4Transport(certs.DeviceLinkTLSConfig(parsed.RootCAFingerprint, tlsServerNameForURL(targetURL))),
		}, nil
	}
	if c.cfg != nil {
		if bundleBytes, err := ReadTrustBundle(c.fileSvc, c.cfg); err == nil && len(bundleBytes) > 0 {
			return BuildTrustedClient(c.fileSvc, c.cfg, httpTimeout)
		}
	}
	return nil, fmt.Errorf("%w: pass --link-key <key> (minted on the Gateway via 'ztd operator link-key' or the Console) or --ca-cert <bundle.pem>", constants.ErrDeviceLinkKeyRequired)
}

// defaultSystemFingerprint generates the host system fingerprint used by
// bootstrap/recovery/remote enrollment to stamp the request with host
// metadata. Extracted here so tests can inject a no-op fingerprint.
func defaultSystemFingerprint() (string, error) {
	logger := slog.New(slog.DiscardHandler)
	fp, err := auth.GenerateSystemFingerprint(logger)
	if err != nil {
		return "", fmt.Errorf("%w: %w", constants.ErrInternal, err)
	}
	return fp.Fingerprint, nil
}

// localOSUser returns the current OS user metadata for gateway requests.
// Reuses the package-level getLocalOSUser helper.

// Bootstrap performs the initial unbootstrapped-gateway CLI enrollment
// (POST /api/v1/auth/bootstrap over the discovery/plain-HTTP surface).
// The caller supplies the CLI CSR (and its private key, for staging). The
// gateway claims its pending embedded operator as part of the same
// explicit first-user enrollment act and returns the first user/session,
// the embedded operator binding, and the full runtime trust bundle. The
// embedded operator is certless — no operator CSR is submitted and no
// operator certs are returned.
//
// baseURL, when non-empty, overrides the discovery URL (used by demos and
// tests). caFingerprint, when non-empty, pins the expected root CA
// fingerprint.
func (c *EnrollmentClient) Bootstrap(ctx context.Context, cliCSR string, cliKey *mldsa.PrivateKey, caFingerprint, baseURL string) (EnrollmentArtifacts, error) {
	systemFp, err := c.systemFingerprint()
	if err != nil {
		return EnrollmentArtifacts{}, err
	}

	req := models.BootstrapRequest{
		CLICSR:            cliCSR,
		SystemFingerprint: systemFp,
		LocalOSUser:       getLocalOSUser(),
	}

	discoveryURL := c.cfg.OperatorHTTPURL()
	if baseURL != "" {
		discoveryURL = baseURL
	}
	httpClient, err := c.preMTLSClient(discoveryURL)
	if err != nil {
		return EnrollmentArtifacts{}, err
	}

	var resp models.BootstrapResponse
	if err := postJSON(ctx, httpClient, discoveryURL+constants.APIPaths.AuthBootstrap, req, &resp); err != nil {
		return EnrollmentArtifacts{}, err
	}
	if !resp.Success {
		return EnrollmentArtifacts{}, fmt.Errorf("%w: bootstrap unsuccessful", constants.ErrEnrollmentFailed)
	}

	artifacts := EnrollmentArtifacts{
		Source:            EnrollmentSourceBootstrap,
		CLISessionID:      resp.CLISessionID,
		UserID:            resp.UserID,
		OperatorSessionID: resp.OperatorSessionID,
		OperatorID:        resp.OperatorID,
		CLICertPEM:        resp.CLICert,
		CLICertChainPEM:   resp.CLICertChain,
		CLIKey:            cliKey,
		TrustBundlePEM:    resp.HubTrustBundle,
	}

	if err := validateLocalCLI(artifacts, caFingerprint); err != nil {
		return EnrollmentArtifacts{}, err
	}
	return artifacts, nil
}

// CreateRecoveryRequest posts a CLI CSR to the recovery request endpoint
// (POST /api/v1/auth/cli/recovery/request over the discovery surface) and
// returns the opaque one-time token, the request ID, the browser approval
// URL, and the request expiry. No certificate is issued yet — the caller
// must poll CompleteRecovery after the user approves in the console.
//
// baseURL, when non-empty, overrides the discovery URL.
func (c *EnrollmentClient) CreateRecoveryRequest(ctx context.Context, cliCSR, baseURL string) (requestID, token, approvalURL string, expiresAt time.Time, err error) {
	systemFp, ferr := c.systemFingerprint()
	if ferr != nil {
		return "", "", "", time.Time{}, ferr
	}

	req := models.CLIRecoveryRequestRequest{
		CLICSRPEM:         cliCSR,
		SystemFingerprint: systemFp,
		LocalOSUser:       getLocalOSUser(),
		DeviceLinkKey:     strings.TrimSpace(c.deviceLinkKey),
	}

	discoveryURL := c.cfg.OperatorHTTPURL()
	if baseURL != "" {
		discoveryURL = baseURL
	}
	httpClient, err := c.preMTLSClient(discoveryURL)
	if err != nil {
		return "", "", "", time.Time{}, err
	}

	var resp models.CLIRecoveryRequestResponse
	if err = postJSON(ctx, httpClient, discoveryURL+constants.APIPaths.AuthCLIRecoveryRequest, req, &resp); err != nil {
		return "", "", "", time.Time{}, err
	}
	if !resp.Success {
		return "", "", "", time.Time{}, fmt.Errorf("%w: recovery request unsuccessful", constants.ErrEnrollmentFailed)
	}
	if resp.Token == "" || resp.RequestID == "" {
		return "", "", "", time.Time{}, constants.ErrMissingRequiredField
	}
	return resp.RequestID, resp.Token, resp.ApprovalURL, resp.ExpiresAt, nil
}

// RecoveryStatus polls the recovery request state
// (GET /api/v1/auth/cli/recovery/status?token=...). Returns the current
// lifecycle state. Used by the coordinator's bounded-backoff poll loop.
func (c *EnrollmentClient) RecoveryStatus(ctx context.Context, token, baseURL string) (models.CLIRecoveryState, error) {
	discoveryURL := c.cfg.OperatorHTTPURL()
	if baseURL != "" {
		discoveryURL = baseURL
	}
	httpClient, err := c.preMTLSClient(discoveryURL)
	if err != nil {
		return "", err
	}

	url := discoveryURL + constants.APIPaths.AuthCLIRecoveryStatus + "?token=" + token
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("%w: %w", constants.ErrHTTPRequestCreateFailed, err)
	}
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("%w: %w", constants.ErrHTTPRequestExecuteFailed, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return "", fmt.Errorf("%w: HTTP %d", constants.ErrHTTPStatusError, resp.StatusCode)
	}
	var status models.CLIRecoveryStatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return "", fmt.Errorf("%w: %w", constants.ErrInvalidJSONResponse, err)
	}
	return status.State, nil
}

// CompleteRecovery posts the proof-of-possession signature to the recovery
// completion endpoint (POST /api/v1/auth/cli/recovery/complete) and
// returns the issued CLI identity. The caller must have generated the CSR
// and signed the request ID with the CSR private key.
//
// The signature is over the requestID bytes (UTF-8), base64-encoded. The
// caller's cliKey is staged into the returned artifacts so CredentialStore
// can commit it.
//
// baseURL, when non-empty, overrides the discovery URL.
func (c *EnrollmentClient) CompleteRecovery(ctx context.Context, requestID, token string, cliCSR string, cliKey *mldsa.PrivateKey, caFingerprint, baseURL string) (EnrollmentArtifacts, error) {
	if requestID == "" {
		return EnrollmentArtifacts{}, constants.ErrCLIRecoveryProofInvalid
	}
	sig, err := signPossessionProof(cliKey, certutil.CLIRecoveryProofDigest(requestID), constants.ErrCLIRecoveryProofInvalid)
	if err != nil {
		return EnrollmentArtifacts{}, err
	}

	req := models.CLIRecoveryCompleteRequest{
		Token:     token,
		Signature: sig,
	}

	discoveryURL := c.cfg.OperatorHTTPURL()
	if baseURL != "" {
		discoveryURL = baseURL
	}
	httpClient, err := c.preMTLSClient(discoveryURL)
	if err != nil {
		return EnrollmentArtifacts{}, err
	}

	var resp models.CLIRecoveryCompleteResponse
	if err := postJSON(ctx, httpClient, discoveryURL+constants.APIPaths.AuthCLIRecoveryComplete, req, &resp); err != nil {
		return EnrollmentArtifacts{}, err
	}
	if !resp.Success {
		return EnrollmentArtifacts{}, fmt.Errorf("%w: recovery completion unsuccessful", constants.ErrEnrollmentFailed)
	}

	artifacts := EnrollmentArtifacts{
		Source:            EnrollmentSourceRecovery,
		CLISessionID:      resp.CLISessionID,
		UserID:            resp.UserID,
		OperatorSessionID: resp.OperatorSessionID,
		OperatorID:        resp.OperatorID,
		CLICertPEM:        resp.CLICert,
		CLICertChainPEM:   resp.CLICertChain,
		CLIKey:            cliKey,
		TrustBundlePEM:    resp.HubTrustBundle,
	}
	if err := validateLocalCLI(artifacts, caFingerprint); err != nil {
		return EnrollmentArtifacts{}, err
	}
	return artifacts, nil
}

// Rotate performs the mTLS CLI rotation
// (POST /api/v1/auth/cli/rotate over the public HTTPS surface). The
// caller's existing CLI identity is used to build the mTLS client; the
// gateway derives the user and CLI session from the authenticated
// certificate context. The request body carries only the new CLI CSR.
// Rotation replaces the CLI session: the returned artifacts name a new one.
//
// The caller supplies the new CLI CSR and its private key for staging.
// caFingerprint, when non-empty, pins the expected root CA fingerprint.
func (c *EnrollmentClient) Rotate(ctx context.Context, fileSvc fs.RuntimeFileService, cliCSR string, cliKey *mldsa.PrivateKey, caFingerprint string) (EnrollmentArtifacts, error) {
	return c.reissueCLICertificate(ctx, fileSvc, constants.APIPaths.AuthCLIRotate, EnrollmentSourceRotation, cliCSR, cliKey, caFingerprint)
}

// Renew performs the session-preserving mTLS CLI renewal
// (POST /api/v1/auth/cli/renew over the public HTTPS surface). It takes the
// same inputs as Rotate, but the renewed certificate names the caller's
// existing CLI session, so the returned artifacts carry the same session ID.
func (c *EnrollmentClient) Renew(ctx context.Context, fileSvc fs.RuntimeFileService, cliCSR string, cliKey *mldsa.PrivateKey, caFingerprint string) (EnrollmentArtifacts, error) {
	return c.reissueCLICertificate(ctx, fileSvc, constants.APIPaths.AuthCLIRenew, EnrollmentSourceRenewal, cliCSR, cliKey, caFingerprint)
}

// reissueCLICertificate posts a CLI CSR to the rotation or renewal route over
// mTLS with the current CLI identity and validates the returned identity.
func (c *EnrollmentClient) reissueCLICertificate(ctx context.Context, fileSvc fs.RuntimeFileService, path string, source EnrollmentSource, cliCSR string, cliKey *mldsa.PrivateKey, caFingerprint string) (EnrollmentArtifacts, error) {
	mtlsClient, err := BuildMTLSClient(fileSvc, c.cfg, httpTimeout)
	if err != nil {
		return EnrollmentArtifacts{}, err
	}

	req := models.CLIRotationRequest{CLICSRPEM: cliCSR}
	publicURL := c.cfg.OperatorPublicURL()

	store := NewCredentialStore(fileSvc, c.cfg)
	creds, _ := store.LoadCredentials(ctx)
	headers := map[string]string{}
	if creds != nil && creds.CLISessionID != "" {
		headers[constants.HeaderCLISessionID] = creds.CLISessionID
	}

	var resp models.CLIRotationResponse
	if err := postJSON(ctx, mtlsClient, publicURL+path, req, &resp, headers); err != nil {
		var status *HTTPStatusError
		if source == EnrollmentSourceRenewal && errors.As(err, &status) && status.StatusCode == http.StatusNotFound {
			return EnrollmentArtifacts{}, fmt.Errorf("%w: %w", constants.ErrCLIRenewalUnavailable, err)
		}
		if source == EnrollmentSourceRenewal && errors.As(err, &status) && status.StatusCode == http.StatusPreconditionFailed {
			// A renewal the Gateway committed but this CLI never stored
			// leaves the local certificate as the session's replaced one,
			// which cannot renew again. Rotation still accepts it.
			return EnrollmentArtifacts{}, fmt.Errorf("%w\nRotate the CLI identity with:\n./ztd auth enroll user --rotate-cli", constants.ErrCLIRenewalStaleCertificate)
		}
		return EnrollmentArtifacts{}, err
	}
	return reissuedCLIArtifacts(resp, source, cliKey, caFingerprint)
}

// reissuedCLIArtifacts validates a rotation, renewal, or reinstatement
// response and maps it to staged artifacts carrying the new key.
func reissuedCLIArtifacts(resp models.CLIRotationResponse, source EnrollmentSource, cliKey *mldsa.PrivateKey, caFingerprint string) (EnrollmentArtifacts, error) {
	if !resp.Success {
		return EnrollmentArtifacts{}, fmt.Errorf("%w: %s unsuccessful", constants.ErrEnrollmentFailed, source)
	}
	artifacts := EnrollmentArtifacts{
		Source:          source,
		CLISessionID:    resp.CLISessionID,
		UserID:          resp.UserID,
		CLICertPEM:      resp.CLICert,
		CLICertChainPEM: resp.CLICertChain,
		CLIKey:          cliKey,
		TrustBundlePEM:  resp.HubTrustBundle,
	}
	if err := validateLocalCLI(artifacts, caFingerprint); err != nil {
		return EnrollmentArtifacts{}, err
	}
	return artifacts, nil
}

// Reinstate reissues the local CLI certificate after it has expired, keeping
// its CLI session (POST /api/v1/auth/cli/reinstate over the public HTTPS
// surface). An expired certificate cannot complete the mTLS handshake, so the
// request goes over server-authenticated TLS (the local trust bundle) and
// carries the expired certificate with a proof of possession of its private
// key, unsealed from the keystore: a signature over
// certutil.CLIReinstateProofDigest, which binds the CLI session and the new
// CSR. The Gateway accepts it only for the session's current certificate,
// within constants.CLIReinstateWindow of its expiry, while the session and
// user are active. No human approval is involved.
func (c *EnrollmentClient) Reinstate(ctx context.Context, fileSvc fs.RuntimeFileService, cliCSR string, cliKey *mldsa.PrivateKey, caFingerprint string) (EnrollmentArtifacts, error) {
	expired, err := LoadIdentityCertificate(ctx, fileSvc, c.cfg, c.cfg.CLICertFile(), c.cfg.CLIKeyFile())
	if err != nil {
		return EnrollmentArtifacts{}, fmt.Errorf("%w: %w", constants.ErrFailedToLoadClientCertificate, err)
	}
	expiredKey, ok := pqcrypto.IsMLDSA65PrivateKey(expired.PrivateKey)
	if !ok || len(expired.Certificate) == 0 {
		return EnrollmentArtifacts{}, constants.ErrCLIReinstateProofInvalid
	}
	creds, err := NewCredentialStore(fileSvc, c.cfg).LoadCredentials(ctx)
	if err != nil {
		return EnrollmentArtifacts{}, fmt.Errorf("%w: %w", constants.ErrFailedToLoadCredentials, err)
	}
	if creds == nil || creds.CLISessionID == "" {
		return EnrollmentArtifacts{}, fmt.Errorf("%w: CLI session ID", constants.ErrMissingRequiredField)
	}
	sig, err := signPossessionProof(expiredKey, certutil.CLIReinstateProofDigest(creds.CLISessionID, cliCSR), constants.ErrCLIReinstateProofInvalid)
	if err != nil {
		return EnrollmentArtifacts{}, err
	}
	client, err := BuildTrustedClient(fileSvc, c.cfg, httpTimeout)
	if err != nil {
		return EnrollmentArtifacts{}, err
	}
	req := models.CLIReinstateRequest{
		CLICertPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: expired.Certificate[0]})),
		CLICSRPEM:  cliCSR,
		Signature:  sig,
	}
	var resp models.CLIRotationResponse
	if err := postJSON(ctx, client, c.cfg.OperatorPublicURL()+constants.APIPaths.AuthCLIReinstate, req, &resp); err != nil {
		var status *HTTPStatusError
		if errors.As(err, &status) && status.StatusCode == http.StatusNotFound {
			return EnrollmentArtifacts{}, fmt.Errorf("%w: %w", constants.ErrCLIReinstateUnavailable, err)
		}
		return EnrollmentArtifacts{}, err
	}
	return reissuedCLIArtifacts(resp, EnrollmentSourceReinstatement, cliKey, caFingerprint)
}

// Refresh performs the mTLS CLI session refresh
// (POST /api/v1/auth/cli/refresh over the public HTTPS surface). The
// caller's existing CLI cert is used to build the mTLS client; the
// gateway derives the user from the authenticated certificate context.
// The request body is empty — the cert is the proof of identity. The
// caller's CLI session is extended in place: the same session ID, bound to
// the same user, with a fresh TTL. The cert is NOT rotated.
//
// This is the recovery path for an expired CLI session with a still-valid
// cert. The caller must hold a valid (non-expired) cert; an expired cert
// cannot authenticate via mTLS and must use the recovery flow instead.
func (c *EnrollmentClient) Refresh(ctx context.Context, fileSvc fs.RuntimeFileService) (CLISessionRefresh, error) {
	mtlsClient, err := BuildMTLSClient(fileSvc, c.cfg, httpTimeout)
	if err != nil {
		return CLISessionRefresh{}, err
	}

	publicURL := c.cfg.OperatorPublicURL()

	store := NewCredentialStore(fileSvc, c.cfg)
	creds, _ := store.LoadCredentials(ctx)
	headers := map[string]string{}
	if creds != nil && creds.CLISessionID != "" {
		headers[constants.HeaderCLISessionID] = creds.CLISessionID
	}

	var resp models.CLIRefreshResponse
	if err := postJSON(ctx, mtlsClient, publicURL+constants.APIPaths.AuthCLIRefresh, models.CLIRefreshRequest{}, &resp, headers); err != nil {
		return CLISessionRefresh{}, err
	}
	if !resp.Success {
		return CLISessionRefresh{}, fmt.Errorf("%w: refresh unsuccessful", constants.ErrCLIRefreshFailed)
	}
	if resp.CLISessionID == "" || resp.UserID == "" || resp.OperatorSessionID == "" || resp.OperatorID == "" {
		return CLISessionRefresh{}, constants.ErrMissingRequiredField
	}
	return CLISessionRefresh{
		CLISessionID:      resp.CLISessionID,
		UserID:            resp.UserID,
		OperatorSessionID: resp.OperatorSessionID,
		OperatorID:        resp.OperatorID,
	}, nil
}

// Bind pins the authenticated CLI session to the requested operator sessions
// in a single request (POST /api/v1/auth/cli/bind over the public HTTPS
// surface). The first ID is the primary binding. The caller's existing CLI
// cert is used to build the mTLS client; the gateway derives the user from
// the authenticated certificate context and validates every target before
// changing the binding. The binding is updated in place: the CLI session
// keeps its ID and certificate, so the returned CLI session ID is the one
// already in local credentials.
func (c *EnrollmentClient) Bind(ctx context.Context, fileSvc fs.RuntimeFileService, operatorSessionIDs []string) (CLISessionBind, error) {
	if len(operatorSessionIDs) == 0 {
		return CLISessionBind{}, constants.ErrGatewayOperatorSessionIDRequired
	}
	for _, id := range operatorSessionIDs {
		if id == "" {
			return CLISessionBind{}, constants.ErrGatewayOperatorSessionIDRequired
		}
	}

	mtlsClient, err := BuildMTLSClient(fileSvc, c.cfg, httpTimeout)
	if err != nil {
		return CLISessionBind{}, err
	}

	publicURL := c.cfg.OperatorPublicURL()

	store := NewCredentialStore(fileSvc, c.cfg)
	creds, _ := store.LoadCredentials(ctx)
	headers := map[string]string{}
	if creds != nil && creds.CLISessionID != "" {
		headers[constants.HeaderCLISessionID] = creds.CLISessionID
	}

	var respBody models.CLIBindResponse
	if err := postJSON(ctx, mtlsClient, publicURL+constants.APIPaths.AuthCLIBind, models.CLIBindRequest{
		OperatorSessionIDs: operatorSessionIDs,
	}, &respBody, headers); err != nil {
		return CLISessionBind{}, err
	}
	return ValidateCLIBindResponse(respBody, operatorSessionIDs)
}

// CLISessionBind is the result of a successful CLI operator bind. The primary
// binding is OperatorSessionID/OperatorID; Bound lists every bound operator,
// primary first.
type CLISessionBind struct {
	CLISessionID      string
	UserID            string
	OperatorSessionID string
	OperatorID        string
	AlreadyBound      bool
	Bound             []models.CLIBoundOperator
}

// Unbind clears the authenticated CLI session's operator binding
// (POST /api/v1/auth/cli/unbind over the public HTTPS surface). The binding is
// cleared in place; the CLI session keeps its ID and certificate.
func (c *EnrollmentClient) Unbind(ctx context.Context, fileSvc fs.RuntimeFileService) (CLISessionUnbind, error) {
	mtlsClient, err := BuildMTLSClient(fileSvc, c.cfg, httpTimeout)
	if err != nil {
		return CLISessionUnbind{}, err
	}

	publicURL := c.cfg.OperatorPublicURL()

	store := NewCredentialStore(fileSvc, c.cfg)
	creds, _ := store.LoadCredentials(ctx)
	headers := map[string]string{}
	if creds != nil && creds.CLISessionID != "" {
		headers[constants.HeaderCLISessionID] = creds.CLISessionID
	}

	var respBody models.CLIUnbindResponse
	if err := postJSON(ctx, mtlsClient, publicURL+constants.APIPaths.AuthCLIUnbind, models.CLIUnbindRequest{}, &respBody, headers); err != nil {
		return CLISessionUnbind{}, err
	}
	return ValidateCLIUnbindResponse(respBody)
}

// SessionInfo returns the authenticated CLI session's persisted identity
// binding (GET /api/v1/auth/cli/session over the public HTTPS surface).
func (c *EnrollmentClient) SessionInfo(ctx context.Context, fileSvc fs.RuntimeFileService) (CLISessionInfo, error) {
	mtlsClient, err := BuildMTLSClient(fileSvc, c.cfg, httpTimeout)
	if err != nil {
		return CLISessionInfo{}, err
	}

	publicURL := c.cfg.OperatorPublicURL()

	store := NewCredentialStore(fileSvc, c.cfg)
	creds, _ := store.LoadCredentials(ctx)
	headers := map[string]string{}
	if creds != nil && creds.CLISessionID != "" {
		headers[constants.HeaderCLISessionID] = creds.CLISessionID
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, publicURL+constants.APIPaths.AuthCLISession, nil)
	if err != nil {
		return CLISessionInfo{}, fmt.Errorf("%w: %w", constants.ErrHTTPRequestCreateFailed, err)
	}
	for key, value := range headers {
		httpReq.Header.Set(key, value)
	}

	resp, err := mtlsClient.Do(httpReq)
	if err != nil {
		return CLISessionInfo{}, fmt.Errorf("%w: %w", constants.ErrHTTPRequestExecuteFailed, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return CLISessionInfo{}, fmt.Errorf("%w: %w", constants.ErrHTTPResponseReadFailed, err)
	}
	if resp.StatusCode != http.StatusOK {
		return CLISessionInfo{}, fmt.Errorf("%w: status %d: %s", constants.ErrHTTPStatusError, resp.StatusCode, string(body))
	}

	var info models.CLISessionInfoResponse
	if err := json.Unmarshal(body, &info); err != nil {
		return CLISessionInfo{}, fmt.Errorf("%w: %w", constants.ErrInvalidJSONResponse, err)
	}
	if !info.Success || info.CLISessionID == "" || info.UserID == "" {
		return CLISessionInfo{}, constants.ErrMissingRequiredField
	}
	return CLISessionInfo{
		CLISessionID:      info.CLISessionID,
		UserID:            info.UserID,
		PasskeyRegistered: info.PasskeyRegistered,
		OperatorSessionID: info.OperatorSessionID,
		OperatorID:        info.OperatorID,

		BoundOperatorSessionIDs: info.BoundOperatorSessionIDs,
	}, nil
}

// CLISessionUnbind is the result of a successful CLI operator unbind.
type CLISessionUnbind struct {
	CLISessionID   string
	UserID         string
	AlreadyUnbound bool
}

// CLISessionInfo is the authoritative CLI session identity binding.
type CLISessionInfo struct {
	CLISessionID            string
	UserID                  string
	PasskeyRegistered       bool
	OperatorSessionID       string
	OperatorID              string
	BoundOperatorSessionIDs []string
}

// CLISessionRefresh is the result of a successful CLI session refresh.
// It carries the full session/operator binding so the caller can persist
// the authoritative pair back to local credentials.
type CLISessionRefresh struct {
	CLISessionID      string
	UserID            string
	OperatorSessionID string
	OperatorID        string
}

// ProbeCLISession issues a lightweight authenticated mTLS GET to
// ApprovalsCLIList (/api/v1/approvals/pending) to determine whether the
// local CLI session is still valid server-side. The coordinator calls
// this on the complete-reuse path to detect an expired or invalidated
// session before printing "Reusing existing CLI identity".
//
// Returns nil when the session is healthy (HTTP 200). Returns
// constants.ErrCLISessionExpired or constants.ErrCLISessionInvalid when
// the gateway rejects the session with 401, or constants.ErrMTLSCertRevoked
// when it rejects the certificate itself (for example after 'ztd logout' on
// another machine). Returns a wrapped
// constants.ErrHTTPRequestExecuteFailed on network failure.
func (c *EnrollmentClient) ProbeCLISession(ctx context.Context, fileSvc fs.RuntimeFileService) error {
	mtlsClient, err := BuildMTLSClient(fileSvc, c.cfg, httpTimeout)
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrHTTPRequestExecuteFailed, err)
	}

	publicURL := c.cfg.OperatorPublicURL()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, publicURL+constants.APIPaths.ApprovalsCLIList, nil)
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrHTTPRequestCreateFailed, err)
	}

	store := NewCredentialStore(fileSvc, c.cfg)
	creds, _ := store.LoadCredentials(ctx)
	if creds != nil && creds.CLISessionID != "" {
		httpReq.Header.Set(constants.HeaderCLISessionID, creds.CLISessionID)
	}

	resp, err := mtlsClient.Do(httpReq)
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrHTTPRequestExecuteFailed, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		return nil
	}
	if resp.StatusCode == http.StatusUnauthorized {
		respBytes, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			return fmt.Errorf("%w: %w", constants.ErrHTTPResponseReadFailed, readErr)
		}
		body := string(respBytes)
		// A revoked certificate cannot refresh, so it must not be reported as
		// an invalid session (whose remedy is 'auth refresh').
		if strings.Contains(body, constants.ErrMTLSCertRevoked.Error()) {
			return constants.ErrMTLSCertRevoked
		}
		if strings.Contains(body, constants.ErrCLISessionExpired.Error()) {
			return constants.ErrCLISessionExpired
		}
		if strings.Contains(body, constants.ErrCLISessionInvalid.Error()) {
			return constants.ErrCLISessionInvalid
		}
		return constants.ErrCLISessionInvalid
	}
	return fmt.Errorf("%w: HTTP %d", constants.ErrHTTPStatusError, resp.StatusCode)
}

// CheckBootstrapStatus reports whether the gateway has been bootstrapped
// (started and at least one owner user exists). Used by the coordinator to
// choose between bootstrap and recovery for an absent local identity.
//
// baseURL, when non-empty, overrides the discovery URL.
func (c *EnrollmentClient) CheckBootstrapStatus(ctx context.Context, baseURL string) (bool, error) {
	discoveryURL := c.cfg.OperatorHTTPURL()
	if baseURL != "" {
		discoveryURL = baseURL
	}
	httpClient, err := c.preMTLSClient(discoveryURL)
	if err != nil {
		return false, err
	}

	url := discoveryURL + constants.APIPaths.AuthBootstrapStatus
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, fmt.Errorf("%w: %w", constants.ErrHTTPRequestCreateFailed, err)
	}
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return false, fmt.Errorf("%w: %w", constants.ErrServiceUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return false, fmt.Errorf("%w: HTTP %d", constants.ErrHTTPStatusError, resp.StatusCode)
	}
	var status models.BootstrapStatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return false, fmt.Errorf("%w: %w", constants.ErrInvalidJSONResponse, err)
	}
	return status.Bootstrapped, nil
}

// DiscoverGatewayCA fetches the live gateway root CA bundle from the
// unauthenticated discovery surface (plain-HTTP
// /.well-known/ztd/pki/ca-bundle). It returns the raw PEM bundle and the
// SHA-256 fingerprint of the primary root anchor (the first self-signed CA
// in the bundle).
//
// The call is best-effort: a network failure returns a non-nil err and
// empty bundle/fingerprint. The coordinator decides whether to abort. No
// fingerprint pin is applied — the live bundle IS the source of truth for
// the pin, so pinning against the local bundle would be circular.
//
// Delegates to DiscoverLiveTrustBundle so identity enrollment and gw
// connect share one implementation of root selection, chain verification,
// and fingerprint formatting.
//
// See EnrollmentGateway.DiscoverGatewayCA for the contract.
func (c *EnrollmentClient) DiscoverGatewayCA(ctx context.Context) ([]byte, string, error) {
	discoveryURL := c.cfg.OperatorHTTPURL()
	httpClient, err := c.preMTLSClient(discoveryURL)
	if err != nil {
		return nil, "", err
	}
	caURL := discoveryURL + constants.APIPaths.WellKnownPKICABundle

	result, err := DiscoverLiveTrustBundleWithClient(ctx, caURL, httpClient, time.Now)
	if err != nil {
		return nil, "", err
	}
	return result.BundlePEM, result.Fingerprint, nil
}

// postJSON is the centralized HTTP POST + JSON decode + status check
// helper used by all enrollment transport methods. It enforces the
// §4.2 centralized response validation rules: HTTP status, JSON parsing,
// and (via the caller's validateLocalCLI) required fields and cert/key
// matching.
func postJSON(ctx context.Context, httpClient *http.Client, url string, reqBody any, respBody any, headers ...map[string]string) error {
	body, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrHTTPRequestMarshalFailed, err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrHTTPRequestCreateFailed, err)
	}
	httpReq.Header.Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)
	for _, h := range headers {
		for k, v := range h {
			httpReq.Header.Set(k, v)
		}
	}

	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrHTTPRequestExecuteFailed, err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrHTTPResponseReadFailed, err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return &HTTPStatusError{StatusCode: resp.StatusCode}
	}
	if err := json.Unmarshal(respBytes, respBody); err != nil {
		return fmt.Errorf("%w: %w", constants.ErrInvalidJSONResponse, err)
	}
	return nil
}

// HTTPStatusError is a Gateway response with a non-2xx status on the
// enrollment client's JSON routes. It matches constants.ErrHTTPStatusError
// with errors.Is; use errors.As to branch on the status code.
type HTTPStatusError struct {
	StatusCode int
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("%s: HTTP %d", constants.ErrHTTPStatusError, e.StatusCode)
}

// Is reports whether target is constants.ErrHTTPStatusError.
func (e *HTTPStatusError) Is(target error) bool {
	return target == constants.ErrHTTPStatusError
}

// validateLocalCLI centralizes the post-response validation for local CLI
// enrollment artifacts (bootstrap, recovery, rotation). It checks:
//   - required session/user/cert fields
//   - trust bundle parses and root anchors are discoverable
//   - cert/key public-key matching (when key is present)
//   - fingerprint pin (when caFingerprint is non-empty)
func validateLocalCLI(a EnrollmentArtifacts, caFingerprint string) error {
	if a.CLISessionID == "" || a.UserID == "" || a.CLICertPEM == "" {
		return constants.ErrMissingRequiredField
	}
	// Rotation, renewal, and reinstatement inherit the persisted operator
	// binding from local credentials; bootstrap and recovery must carry the
	// authoritative operator pair returned by the gateway.
	if !a.Source.inheritsOperatorBinding() && (a.OperatorSessionID == "" || a.OperatorID == "") {
		return fmt.Errorf("%w: operator binding", constants.ErrMissingRequiredField)
	}
	if a.TrustBundlePEM == "" {
		return constants.ErrEmptyTrustBundle
	}
	bundle, err := ParseTrustBundle([]byte(a.TrustBundlePEM), time.Now())
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrValidationFailed, err)
	}
	if err := bundle.VerifyFingerprintPin(caFingerprint); err != nil {
		return err
	}
	if a.CLIKey != nil {
		cert, err := parseCertPEMBytes([]byte(a.CLICertPEM))
		if err != nil {
			return fmt.Errorf("%w: staged CLI cert: %w", constants.ErrValidationFailed, err)
		}
		if !pubKeyMatchesCert(cert, a.CLIKey.PublicKey()) {
			return fmt.Errorf("%w: CLI cert/key mismatch", constants.ErrValidationFailed)
		}
	}
	return nil
}

// signPossessionProof signs message with key and returns the base64-encoded
// ML-DSA-65 signature. CompleteRecovery signs certutil.CLIRecoveryProofDigest
// with the new CSR key; Reinstate signs certutil.CLIReinstateProofDigest with
// the expired certificate's key. Failures wrap invalid, the caller's sentinel.
func signPossessionProof(key *mldsa.PrivateKey, message []byte, invalid error) (string, error) {
	if key == nil || len(message) == 0 {
		return "", invalid
	}
	sig, err := pqcrypto.Sign(key, message)
	if err != nil {
		return "", fmt.Errorf("%w: %w", invalid, err)
	}
	return base64.StdEncoding.EncodeToString(sig), nil
}

// parseCertPEMBytes parses a single PEM-encoded certificate. Local helper
// used by validateLocalCLI (the certutil version requires the whole file).
func parseCertPEMBytes(data []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, constants.ErrPEMDecodeFailed
	}
	if block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("%w: type=%s", constants.ErrInvalidPEMType, block.Type)
	}
	return x509.ParseCertificate(block.Bytes)
}

// osHostname wraps os.Hostname for testability.
func osHostname() (string, error) {
	return os.Hostname()
}

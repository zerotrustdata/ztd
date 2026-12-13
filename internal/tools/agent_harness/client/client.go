// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package client is Agent Harness's thin, faithful client for a real ztd Gateway.
// It speaks the actual wire surfaces (health/state-root, MCP & A2A JSON-RPC,
// the governance envelope admission API, the OOB approve flow, and audit
// receipts) and records every exchange so the run can be audited in detail.
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/cli/auth"
	cliconfig "github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/tools/agent_harness/config"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// Persona is the identity Agent Harness wears for a given exchange. This is the ONLY
// thing Agent Harness fakes: it pretends to be whatever AI tool/agent we point at the
// Gateway. The Gateway and Operator are real and treat it like any BYO client.
type Persona struct {
	// ID is a stable handle, e.g. "claude-desktop", "cursor", "langchain-agent".
	ID string
	// UserAgent is sent on the wire so the Gateway/audit log attributes the call.
	UserAgent string
	// OperatorSessionID is the Operator session ID for Bearer token authentication.
	OperatorSessionID string
	// CLISessionID is the CLI session ID. It is sent as X-ZTD-CLI-Session-ID only on requests
	// made with the CLI certificate; requests made with an Operator certificate never carry it.
	CLISessionID string
	// UserID is the user ID for session binding.
	UserID string
	// OperatorID is the operator ID for session binding.
	OperatorID string
}

// Exchange is a single recorded HTTP round-trip. Slices of these are the spine
// of the detailed audit report.
type Exchange struct {
	Persona   string          `json:"persona"`
	Method    string          `json:"method"`
	URL       string          `json:"url"`
	ReqBody   json.RawMessage `json:"request,omitempty"`
	ReqRaw    string          `json:"request_raw,omitempty"`
	Status    int             `json:"status"`
	RespBody  json.RawMessage `json:"response,omitempty"`
	RespRaw   string          `json:"response_raw,omitempty"`
	LatencyMS int64           `json:"latency_ms"`
	Err       string          `json:"error,omitempty"`
	At        time.Time       `json:"at"`
}

// Client wraps an mTLS-capable http.Client plus the recorder.
type Client struct {
	cfg  config.Config
	http *http.Client // Operator identity (Auth)
	// roots are the Operator identity's trust anchors; nil when its config
	// names no CA bundle.
	roots *x509.CertPool
	// cliHTTP presents the CLI identity (CLIAuth). It is the Operator client itself when both name
	// the same certificate, and nil when no CLI certificate is configured.
	cliHTTP *http.Client
	// cliTLS is the TLS config of the CLI identity; nil when no CLI certificate is configured.
	cliTLS *tls.Config
	rec    *[]Exchange // optional sink for the current scenario
}

// New builds a Client with mTLS material loaded per config. The MCP/A2A surface
// also accepts an API key; both are attached automatically when present. Material
// the config names must load: New fails rather than run with a silently missing
// identity or trust anchor.
func New(cfg config.Config) (*Client, error) {
	tlsCfg, err := loadTLS(cfg.Auth)
	if err != nil {
		return nil, fmt.Errorf("agent harness: operator identity: %w", err)
	}

	c := &Client{
		cfg: cfg,
		http: &http.Client{
			Timeout:   httpclient.DefaultTimeout,
			Transport: httpclient.NewIPv4Transport(tlsCfg),
		},
		roots: tlsCfg.RootCAs,
	}

	// The CLI identity carries notary-scenario submits and approval streams, so
	// handleCLIAuth can stamp the host user onto the suspended transaction. Its
	// material is loaded even when it names no certificate, so a broken CA bundle
	// fails New either way. When CLIAuth names the Operator certificate and trust
	// anchors, the Operator client already presents the CLI identity and serves
	// both. Otherwise CLIAuth gets its own client, and only when it names a
	// certificate.
	cliTLS, err := loadTLS(cfg.CLIAuth)
	if err != nil {
		return nil, fmt.Errorf("agent harness: CLI identity: %w", err)
	}
	if cfg.CLIAuth.GetClientCertificate == nil && cfg.CLIAuth.ClientCert == "" && cfg.CLIAuth.ClientKey == "" {
		return c, nil
	}
	same, err := sameClientIdentity(cfg.Auth, tlsCfg, cfg.CLIAuth, cliTLS)
	if err != nil {
		return nil, fmt.Errorf("agent harness: identify client credentials: %w", err)
	}
	if same {
		c.cliHTTP = c.http
		c.cliTLS = tlsCfg
		return c, nil
	}
	c.cliTLS = cliTLS
	c.cliHTTP = &http.Client{
		Timeout:   httpclient.DefaultTimeout,
		Transport: httpclient.NewIPv4Transport(cliTLS),
	}
	return c, nil
}

// loadTLS builds the TLS config for one mTLS identity: the trust anchors from its CA
// bundle and its client certificate. Nothing configured yields a config with no client
// certificate. Anything configured must load. An unreadable CA bundle, a bundle with no
// PEM certificates, a half-named certificate pair, and a pair that fails to load are all
// errors, never dropped.
func loadTLS(auth config.Auth) (*tls.Config, error) {
	tlsCfg := &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: certs.FIPSCurvePreferences(),
	}

	if auth.CABundle != "" {
		pem, err := os.ReadFile(auth.CABundle)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", constants.ErrFailedToReadTrustBundle, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%w: no certificates in %s", constants.ErrFailedToParseTrustBundle, auth.CABundle)
		}
		tlsCfg.RootCAs = pool
	}

	switch {
	case auth.GetClientCertificate != nil:
		cert, err := auth.GetClientCertificate(&tls.CertificateRequestInfo{})
		if err != nil {
			return nil, fmt.Errorf("%w: %w", constants.ErrFailedToLoadClientCertificate, err)
		}
		if cert == nil || len(cert.Certificate) == 0 || cert.PrivateKey == nil {
			return nil, constants.ErrMissingCertificate
		}
		tlsCfg.GetClientCertificate = auth.GetClientCertificate
	case auth.ClientCert != "" && auth.ClientKey != "":
		crt, err := tls.LoadX509KeyPair(auth.ClientCert, auth.ClientKey)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", constants.ErrFailedToLoadClientCertificate, err)
		}
		tlsCfg.Certificates = []tls.Certificate{crt}
	case auth.ClientCert != "" || auth.ClientKey != "":
		return nil, fmt.Errorf("%w: client certificate and key", constants.ErrIncompleteCredentialPair)
	}
	return tlsCfg, nil
}

// sameClientIdentity compares the actual initial certificates, never function
// pointers: closures backed by different identities can share the same code.
// Both transports retain the callback and follow later renewals.
func sameClientIdentity(a config.Auth, aTLS *tls.Config, b config.Auth, bTLS *tls.Config) (bool, error) {
	if a.CABundle != b.CABundle {
		return false, nil
	}
	certificate := func(cfg *tls.Config) (*tls.Certificate, error) {
		if cfg.GetClientCertificate != nil {
			return cfg.GetClientCertificate(&tls.CertificateRequestInfo{})
		}
		if len(cfg.Certificates) > 0 {
			return &cfg.Certificates[0], nil
		}
		return nil, nil
	}
	aCert, err := certificate(aTLS)
	if err != nil {
		return false, err
	}
	bCert, err := certificate(bTLS)
	if err != nil {
		return false, err
	}
	return aCert != nil && bCert != nil && len(aCert.Certificate) > 0 && len(bCert.Certificate) > 0 && bytes.Equal(aCert.Certificate[0], bCert.Certificate[0]), nil
}

// Config exposes the live config (scenarios need TTLs, key ids, etc.).
func (c *Client) Config() config.Config { return c.cfg }

// Record points the client at a sink; every subsequent call appends an Exchange.
func (c *Client) Record(sink *[]Exchange) { c.rec = sink }

// doWithCLI sends a request with the CLI identity and its CLI session. It is used for
// notary-scenario transaction submits so handleCLIAuth stamps the host user's identity
// onto the suspended transaction. It fails closed without a CLI certificate: only a CLI
// certificate establishes a CLI session, so the request must not fall back to the
// Operator identity.
func (c *Client) doWithCLI(ctx context.Context, p Persona, method, url string, body []byte) (int, []byte, error) {
	if c.cliHTTP == nil {
		return 0, nil, fmt.Errorf("agent harness: %s %s needs the CLI certificate: %w", method, url, constants.ErrMissingCertificate)
	}
	return c.doWithClient(ctx, p, method, url, body, c.cliHTTP, "application/json", true)
}

// do executes a JSON request against the mTLS surface with the Operator identity and
// records it. The persona's CLI session is sent only when the Operator identity is the
// CLI identity.
func (c *Client) do(ctx context.Context, p Persona, method, url string, body []byte) (int, []byte, error) {
	return c.doWithClient(ctx, p, method, url, body, c.http, "application/json", c.cliHTTP == c.http)
}

// doWithClient is the core request executor. It is shared by do (Operator identity),
// doWithCLI (CLI identity), and the application client in Deliberate, so every path gets
// identical header/recording logic. cliIdentity reports whether hc presents the CLI
// certificate; only then is the persona's CLI session sent.
func (c *Client) doWithClient(ctx context.Context, p Persona, method, url string, body []byte, hc *http.Client, contentType string, cliIdentity bool) (int, []byte, error) {
	start := time.Now()
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rdr)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	if p.UserAgent != "" {
		req.Header.Set("User-Agent", p.UserAgent)
		// Surface the impersonated identity for audit attribution too.
		req.Header.Set("X-ZTD-Client-Persona", p.ID)
	}
	if p.OperatorSessionID != "" {
		req.Header.Set("Authorization", "Bearer "+p.OperatorSessionID)
	}
	if cliIdentity && p.CLISessionID != "" {
		req.Header.Set(constants.HeaderCLISessionID, p.CLISessionID)
	}
	if p.UserID != "" {
		req.Header.Set(constants.HeaderUserID, p.UserID)
	}
	if p.OperatorID != "" {
		req.Header.Set(constants.HeaderOperatorID, p.OperatorID)
	}
	if p.OperatorSessionID != "" {
		req.Header.Set(constants.HeaderOperatorSessionID, p.OperatorSessionID)
	}

	resp, err := hc.Do(req)
	ex := Exchange{Persona: p.ID, Method: method, URL: url, At: start}
	attachBody(&ex.ReqBody, &ex.ReqRaw, body)

	if err != nil {
		ex.Err = err.Error()
		ex.LatencyMS = time.Since(start).Milliseconds()
		c.append(ex, c.cfg.Verbose)
		return 0, nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)

	ex.Status = resp.StatusCode
	ex.LatencyMS = time.Since(start).Milliseconds()
	attachBody(&ex.RespBody, &ex.RespRaw, out)
	c.append(ex, c.cfg.Verbose)
	return resp.StatusCode, out, nil
}

func (c *Client) append(ex Exchange, echo bool) {
	if c.rec != nil {
		*c.rec = append(*c.rec, ex)
	}
	if echo {
		fmt.Fprintf(os.Stderr, "  %-3s %d %dms %s\n", ex.Method, ex.Status, ex.LatencyMS, ex.URL)
		if ex.Err != "" {
			fmt.Fprintf(os.Stderr, "      err: %s\n", ex.Err)
		}
	}
}

// attachBody stores valid JSON as structured, anything else as raw text.
func attachBody(j *json.RawMessage, raw *string, b []byte) {
	if len(b) == 0 {
		return
	}
	if json.Valid(b) {
		*j = append(json.RawMessage(nil), b...)
		return
	}
	*raw = string(b)
}

// ---- Gateway surfaces -------------------------------------------------------

// StateRoot fetches the current state_merkle_root from /state on the public surface.
// Maximal envelopes must bind to this exact root or the Operator drops them (TOCTOU gap).
func (c *Client) StateRoot(ctx context.Context) (string, error) {
	return c.stateRoot(ctx, c.cfg.PublicBaseURL)
}

// StateRootFromMTLS fetches the current state_merkle_root from /state on the mTLS surface.
// Use this when the gateway is running in full cert mode where all ports require mTLS.
func (c *Client) StateRootFromMTLS(ctx context.Context) (string, error) {
	return c.stateRoot(ctx, c.cfg.MTLSBaseURL)
}

func (c *Client) stateRoot(ctx context.Context, baseURL string) (string, error) {
	_, body, err := c.do(ctx, Persona{ID: "agent-harness"}, http.MethodGet, baseURL+constants.APIPaths.State, nil)
	if err != nil {
		return "", err
	}
	var h models.StateResponse
	if err := json.Unmarshal(body, &h); err != nil {
		return "", fmt.Errorf("state root: decode response: %w", err)
	}
	if h.StateMerkleRoot == "" {
		return "", fmt.Errorf("state root: %w", constants.ErrMissingRequiredField)
	}
	return h.StateMerkleRoot, nil
}

// EnrollSignerApplication enrolls an application with an ML-DSA-65 signing key through
// governed platform enrollment, replacing self-registration via RegisterSigner.
func (c *Client) EnrollSignerApplication(ctx context.Context, appName string, fileSvc fs.RuntimeFileService, cfg *cliconfig.Config, approver auth.AppEnrollmentApprover) (*models.PlatformEnrollmentCompleteResponse, error) {
	enroller, err := auth.NewAppPlatformEnrollmentClient(appName, fileSvc, cfg, slog.Default(), auth.AppEnrollmentOptions{
		GenerateSigningKey: true,
		GatewayURL:         c.cfg.MTLSBaseURL,
		Approver:           approver,
	})
	if err != nil {
		return nil, fmt.Errorf("create app platform enrollment client: %w", err)
	}
	return enroller.Enroll(ctx, io.Discard)
}

// SubscribeApprovals opens the approval subscription for the persona's CLI session over
// the CLI identity, so the stream is authenticated with the same identity as the notary
// submit. It fails closed when no CLI certificate is configured or the persona has no CLI
// session: the Operator identity cannot receive a CLI session's approvals. It returns once
// the gateway has registered the listener, so it must run before the attended call is
// submitted.
func (c *Client) SubscribeApprovals(ctx context.Context, p Persona) (*auth.ApprovalSubscription, error) {
	if c.cliTLS == nil {
		return nil, fmt.Errorf("agent harness: subscribe approvals needs the CLI certificate: %w", constants.ErrMissingCertificate)
	}
	if p.CLISessionID == "" {
		return nil, fmt.Errorf("agent harness: subscribe approvals needs a CLI session: %w", constants.ErrMissingRequiredField)
	}
	sseHTTPClient := httpclient.WithTimeout(c.cliHTTP, 0)
	return auth.SubscribeApprovals(ctx, sseHTTPClient, c.cfg.PublicBaseURL, p.CLISessionID)
}

// ApprovalDecision is the decision the banner asks the human approver to make.
type ApprovalDecision int

const (
	// ApprovalDecisionApprove asks the human to approve the transaction.
	ApprovalDecisionApprove ApprovalDecision = iota
	// ApprovalDecisionDeny asks the human to deny the transaction.
	ApprovalDecisionDeny
)

// AnnounceApproval prints the human approval banner asking for decision. A
// non-empty txHash adds the transaction and its direct approval link. An empty
// txHash announces an approval whose transaction does not exist yet: a governed
// dispatch holds its request open and the Gateway creates the transaction only
// when the call is suspended, so the approver finds it pending in the console.
func (c *Client) AnnounceApproval(txHash string, decision ApprovalDecision) {
	// The human approver reaches the gateway from the host, which uses different
	// host/ports than the harness process (container-internal). Prefer the
	// host-reachable display URL for the printed link; fall back to PublicBaseURL
	// so non-demo invocations keep working.
	cfg := c.cfg
	displayBase := cfg.ApprovalDisplayURL
	if displayBase == "" {
		displayBase = cfg.PublicBaseURL
	}
	consoleURL := displayBase + constants.APIPaths.ConsolePrefix

	fmt.Fprintf(os.Stderr, "\n  ╔════════════════════════════════════════════════════════════╗\n")
	fmt.Fprintf(os.Stderr, "  ║  HUMAN APPROVAL REQUIRED                                    ║\n")
	if decision == ApprovalDecisionDeny {
		fmt.Fprintf(os.Stderr, "  ║  DENY this transaction in your console (pushed via SSE):    ║\n")
	} else {
		fmt.Fprintf(os.Stderr, "  ║  Approve in your console (approval pushed via SSE):        ║\n")
	}
	fmt.Fprintf(os.Stderr, "  ║  %s\n", consoleURL)
	if txHash != "" {
		fmt.Fprintf(os.Stderr, "  ║  Or open this direct link as an alternative:                ║\n")
		fmt.Fprintf(os.Stderr, "  ║  %s\n", displayBase+constants.APIPaths.ApprovePagePrefix+txHash)
		fmt.Fprintf(os.Stderr, "  ║  Transaction: %s\n", txHash)
	}
	fmt.Fprintf(os.Stderr, "  ╚════════════════════════════════════════════════════════════╝\n\n")
}

// WaitForApproval prints the human approval banner for txHash, asking for decision,
// waits on sub for the decision, and returns the signed receipt: the resumed
// receipt on approve, or the L3_DENIED rejection receipt on deny.
func (c *Client) WaitForApproval(ctx context.Context, sub *auth.ApprovalSubscription, txHash, userID string, decision ApprovalDecision) (*operatorv1.EventReceipt, error) {
	c.AnnounceApproval(txHash, decision)

	receipt, err := sub.Wait(ctx, txHash, userID)
	if err != nil {
		return nil, err
	}
	if receipt.GetRejectionCode() == operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L3_DENIED {
		fmt.Fprintf(os.Stderr, "  ✗ Human denied transaction %s (signed L3_DENIED receipt)\n\n", txHash)
		return receipt, nil
	}
	fmt.Fprintf(os.Stderr, "  ✓ Human approval confirmed for transaction %s\n\n", txHash)
	return receipt, nil
}

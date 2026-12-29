// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/cli/mcptransport"
	"github.com/zerotrustdata/ztd/internal/cli/platform"
	ztdconfig "github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/response"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/logging"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
)

func mcpStdioCmd() *cobra.Command {
	return McpStdioCmdWithConfig(shared.NewFileSvc)
}

// McpStdioCmdWithConfig builds the `ztd mcp stdio` subcommand using the
// provided RuntimeFileService factory.
func McpStdioCmdWithConfig(fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "stdio",
		Short: "Run MCP stdio server with full L1-L5 governance (proxies to gateway)",
		Long: `Run as an MCP stdio server that proxies all requests to the running gateway over
mTLS with a bound CLI session. Every tool call passes through the L1-L5 governance
pipeline. Plaintext HTTP is never used — all MCP proxy traffic, CA bundle
discovery, and health checks run over HTTPS/mTLS.

This command is launched automatically by ztd mcp agent run. When invoked
directly (e.g. from an IDE MCP config), credentials resolve in order:
  1. --app <name>: the owner-approved application identity enrolled under that name
  2. --client-cert/--client-key flags
  3. Enrolled CLI credentials on disk

The CA bundle defaults to the managed trust bundle (override with --ca-bundle) and
the gateway URL defaults to the local gateway (override with --gateway-url).

Every request, initialize included, is answered by the Gateway, so the negotiated
protocol version and advertised tools are the Gateway's. One proxied request waits
longer than the Gateway's dispatch wait, so a slow tools/call returns the Operator's
signed answer rather than a transport error.

This command is a credential CONSUMER, not an enrollment UI. It does NOT enroll,
open a browser, install OS trust, or run a passkey ceremony. If credentials are
absent, enroll or launch first with one of these commands:
ztd login
ztd auth enroll app <name>
ztd mcp agent setup <agent>
ztd mcp agent run <agent>

to obtain them. With --app, a missing, pending, or expired application identity
fails before connecting, naming the command that moves enrollment forward.
--check runs only that local check, plus the trust bundle read, and exits: it
unseals no key and does not contact the Gateway.

Cert and key must be supplied as a pair per tier; supplying only one half fails closed.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMCPStdioProxy(cmd, args, fileSvcFactory)
		},
	}
	cmd.Flags().String(constants.Flag.ClientCert, "", "Path to CLI client certificate (mTLS)")
	cmd.Flags().String(constants.Flag.ClientKey, "", "Path to CLI client key (mTLS)")
	cmd.Flags().String(constants.Flag.CABundle, "", "Path to gateway CA bundle PEM")
	cmd.Flags().String(constants.Flag.GatewayURL, "", "Gateway MCP endpoint URL, https only (default: <the Gateway this CLI addresses>/mcp)")
	cmd.Flags().String(constants.Flag.App, "", "Name of enrolled platform application to authenticate session")
	cmd.Flags().Bool(constants.Flag.Check, false, "Check locally that the credentials are ready, print the result, and exit")
	return cmd
}

// gatewayCallTimeout bounds one proxied request. A tools/call answers only after
// L2 deliberation (bounded by DefaultEnvelopeExpiry) and the Gateway's own
// dispatch wait (DefaultDispatchResultDeadline), so the bridge must outlast both
// or it reports a transport error for a call the Operator went on to sign.
const gatewayCallTimeout = constants.DefaultEnvelopeExpiry + constants.DefaultDispatchResultDeadline + constants.MCPStdioCallMargin

// gatewayConn is the mTLS connection to the gateway established at startup.
// For platform-enrolled application credentials, identity is cryptographically
// bound in the cert's URI SANs — the cert IS the session. For CLI credentials (the enrolled
// CLI cert on disk), the cert's URI SAN is a CLI SPIFFE URI that the gateway
// validates against the CLI session ID, so cliSessionID must be sent as the
// X-ZTD-CLI-Session-ID header on every proxied request.
type gatewayConn struct {
	client      *http.Client
	gatewayURL  string
	openBrowser func(string) error

	// cliSessionID is set when the resolved credential tier is a CLI cert (client
	// flags or enrolled CLI disk cert). When non-empty, it is attached
	// as X-ZTD-CLI-Session-ID on every proxied request so the gateway routes the
	// request through handleCLIAuth instead of falling through to handleAppAuth
	// (which would reject a CLI cert SAN) and returning 401.
	cliSessionID string

	// SSE fields for L3 approval notifications. Populated when CLI credentials
	// are available so the stdio proxy can subscribe to approval.completed events
	// instead of polling. The cliSessionID is sent as the X-ZTD-CLI-Session-ID
	// header on the SSE subscription; user_id is derived from the mTLS cert.
	sseBaseURL string
	sseClient  *http.Client
}

// stdioCredentialFlags holds the credential overrides parsed from 'mcp stdio' flags.
// Empty fields mean "not supplied" and fall through to the next tier, ending at the
// enrolled CLI credentials on disk.
type stdioCredentialFlags struct {
	ClientCert string
	ClientKey  string
	CABundle   string
	GatewayURL string
	App        string
}

// parseStdioCredentialFlags reads the credential flags from the cobra command.
// The zero value is valid (all fields empty), so tests that do not exercise flags
// pass stdioCredentialFlags{}.
func parseStdioCredentialFlags(cmd *cobra.Command) (stdioCredentialFlags, error) {
	var f stdioCredentialFlags
	var err error
	if f.ClientCert, err = cmd.Flags().GetString(constants.Flag.ClientCert); err != nil {
		return f, fmt.Errorf("mcp: get %s flag: %w", constants.Flag.ClientCert, err)
	}
	if f.ClientKey, err = cmd.Flags().GetString(constants.Flag.ClientKey); err != nil {
		return f, fmt.Errorf("mcp: get %s flag: %w", constants.Flag.ClientKey, err)
	}
	if f.CABundle, err = cmd.Flags().GetString(constants.Flag.CABundle); err != nil {
		return f, fmt.Errorf("mcp: get %s flag: %w", constants.Flag.CABundle, err)
	}
	if f.GatewayURL, err = cmd.Flags().GetString(constants.Flag.GatewayURL); err != nil {
		return f, fmt.Errorf("mcp: get %s flag: %w", constants.Flag.GatewayURL, err)
	}
	if f.App, err = cmd.Flags().GetString(constants.Flag.App); err != nil {
		return f, fmt.Errorf("mcp: get %s flag: %w", constants.Flag.App, err)
	}
	return f, nil
}

// resolveCredentialPair picks the first complete (cert+key) pair from the ordered
// tiers. Exactly one half of any tier present returns ErrIncompleteCredentialPair.
// The name of the winning tier is returned so callers can distinguish application
// credentials (which carry identity in the cert URI SANs) from CLI credentials
// (which require an X-ZTD-CLI-Session-ID header for gateway auth).
func resolveCredentialPair(tiers []struct{ cert, key, name string }) (string, string, string, error) {
	for _, t := range tiers {
		switch {
		case t.cert != "" && t.key != "":
			return t.cert, t.key, t.name, nil
		case t.cert != "" || t.key != "":
			return "", "", "", fmt.Errorf("%w: tier %s", constants.ErrIncompleteCredentialPair, t.name)
		}
	}
	return "", "", "", nil
}

// isCLICredentialTier reports whether the resolved credential tier carries a CLI
// SPIFFE URI SAN (validated by the gateway via handleCLIAuth) rather than an
// application SAN (validated via handleAppAuth). CLI tiers require the
// X-ZTD-CLI-Session-ID header; app tiers do not.
func isCLICredentialTier(tierName string) bool {
	switch tierName {
	case "client flags", "CLI disk":
		return true
	default:
		return false
	}
}

// buildGatewayConn constructs a gatewayConn. Credentials resolve in order:
//  1. --app <name>: the platform-enrolled application's managed cert/key
//  2. --client-cert/--client-key flags
//  3. enrolled CLI identity (cfg.CLICertFile + CLI key store: OS keyring,
//     in-memory CLI session agent, or isolated identity keystore)
//
// Only the --client-cert/--client-key tier reads operator-supplied PEM files.
// Cert and key are resolved as pairs per tier; supplying only one half fails closed.
// CA bundle resolves: --ca-bundle flag -> auth.ReadTrustBundle.
// Gateway URL resolves: --gateway-url flag -> cfg.OperatorPublicURL() + "/mcp".
func buildGatewayConn(fileSvc fs.RuntimeFileService, cfg *config.Config, flags stdioCredentialFlags, loggers ...*slog.Logger) (*gatewayConn, error) {
	var appCert, appKey string
	if flags.App != "" {
		if err := checkAppIdentity(fileSvc, cfg, flags.App); err != nil {
			return nil, err
		}
		appCert = cfg.AppCertFile(flags.App)
		appKey = cfg.AppKeyFile(flags.App)
	}

	certFile, keyFile, tierName, err := resolveCredentialPair([]struct{ cert, key, name string }{
		{appCert, appKey, "app"},
		{flags.ClientCert, flags.ClientKey, "client flags"},
	})
	if err != nil {
		return nil, err
	}
	if tierName == "" {
		tierName = "CLI disk"
	}

	var caBundleBytes []byte
	if flags.CABundle != "" {
		caBundleBytes, err = readCABundle(fileSvc, flags.CABundle)
	} else {
		caBundleBytes, err = auth.ReadTrustBundle(fileSvc, cfg)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrFailedToReadTrustBundle, err)
	}

	// The default is the Gateway this CLI addresses: -e/--port overrides, else the
	// ports the local Gateway bound, the same URL every other CLI command uses.
	gatewayURL := flags.GatewayURL
	if gatewayURL == "" {
		gatewayURL = strings.TrimSuffix(cfg.OperatorPublicURL(), "/") + "/mcp"
	}
	gatewayAddr, err := url.Parse(gatewayURL)
	switch {
	case err != nil, gatewayAddr.Scheme != "https":
		return nil, fmt.Errorf("%w: %s", constants.ErrMCPConfigGatewayURLInvalidScheme, gatewayURL)
	case gatewayAddr.Host == "":
		return nil, fmt.Errorf("%w: %s", constants.ErrMCPConfigGatewayURLHostEmpty, gatewayURL)
	}

	var cert tls.Certificate
	switch tierName {
	case "client flags":
		// Operator-supplied PEM files outside the runtime tree: the caller owns
		// their protection, so they load as-is.
		cert, err = tls.LoadX509KeyPair(certFile, keyFile)
	case "app":
		// App keys under .ztd/apps/ are sealed by the isolated identity keystore.
		cert, err = auth.LoadIdentityCertificate(context.Background(), fileSvc, cfg, certFile, keyFile)
	default:
		// Enrolled CLI identity loads its private key signer from the CLI key
		// store (OS keyring, in-memory CLI session agent, or isolated identity
		// keystore — never .ztd/cli.key).
		cert, err = auth.LoadCLICertificate(fileSvc, cfg)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrFailedToLoadClientCertificate, err)
	}
	caPool := x509.NewCertPool()
	caPool.AppendCertsFromPEM(caBundleBytes)

	tlsCfg := &tls.Config{
		Certificates:     []tls.Certificate{cert},
		RootCAs:          caPool,
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: certs.FIPSCurvePreferences(),
		ServerName:       constants.GatewayInternalHostname,
	}

	session := &gatewayConn{
		openBrowser: platform.OpenBrowser,
		client: &http.Client{
			Transport: httpclient.NewIPv4Transport(tlsCfg),
			Timeout:   gatewayCallTimeout,
		},
		gatewayURL: gatewayURL,
	}

	// CLI-tier certs (client flags or enrolled CLI disk cert) carry a
	// CLI SPIFFE URI SAN that the gateway validates against the CLI session ID via
	// handleCLIAuth. The gateway only routes to handleCLIAuth when the X-ZTD-CLI-
	// Session-ID header is present; without it, the request falls through to
	// handleAppAuth (which rejects a CLI SAN) and returns 401. Platform-enrolled
	// application certs (--app) carry an app SAN and authenticate via handleAppAuth
	// without any header, so we only attach the session ID for CLI tiers.
	if isCLICredentialTier(tierName) {
		if creds, cerr := auth.LoadCredentials(fileSvc, cfg); cerr == nil && creds != nil && creds.CLISessionID != "" {
			session.cliSessionID = creds.CLISessionID
		}
	}

	if gatewayAddr.Hostname() != constants.GatewayInternalHostname {
		return session, nil
	}

	if ztdconfig.GatewayDialHost(constants.GatewayInternalHostname) == constants.GatewayInternalHostname {
		return session, nil
	}

	// tlsCfg pins ServerName to ztd.local, so dialing the loopback IP on the same
	// port still verifies the Gateway certificate.
	gatewayAddr.Host = constants.LocalhostIP
	if port := gatewayAddr.Port(); port != "" {
		gatewayAddr.Host = net.JoinHostPort(constants.LocalhostIP, port)
	}
	session.gatewayURL = gatewayAddr.String()
	var fallbackLogger *slog.Logger
	if len(loggers) > 0 && loggers[0] != nil {
		fallbackLogger = loggers[0]
	} else {
		fallbackLogger, _ = logging.NewLogger(constants.LogLevelInfo, os.Stderr)
	}
	if fallbackLogger != nil {
		fallbackLogger.Info("ztd.local DNS resolution failed, falling back to loopback", "ip", constants.LocalhostIP)
	}

	return session, nil
}

// checkAppIdentity fails, before any key is unsealed, when the application
// identity named by --app cannot authenticate yet, and names the command that
// moves its enrollment forward.
func checkAppIdentity(fileSvc fs.RuntimeFileService, cfg *config.Config, appName string) error {
	state, err := auth.InspectAppIdentity(fileSvc, cfg, appName)
	if err != nil {
		return err
	}
	switch state {
	case auth.AppIdentityEnrolled:
		return nil
	case auth.AppIdentityPending:
		return fmt.Errorf("%w: enrollment of application %q is waiting for the owner's approval\nApprove it in the Console or with:\nztd auth enroll approve\nor resume it with:\nztd auth enroll app %s", constants.ErrAppIdentityNotFound, appName, appName)
	case auth.AppIdentityExpired:
		return fmt.Errorf("%w: the certificate of application %q has expired\nRe-enroll it with:\nztd auth enroll app %s", constants.ErrAppIdentityExpired, appName, appName)
	}
	// The owner's CLI identity approves the enrollment inline, so sign in first
	// when it is absent.
	if creds, err := auth.LoadCredentials(fileSvc, cfg); err != nil || creds == nil {
		return fmt.Errorf("%w: application %q is not enrolled and no CLI user is signed in\nSign in with:\nztd login\n(ztd login web under the ratify or notary posture), then enroll it with:\nztd auth enroll app %s", constants.ErrAppIdentityNotFound, appName, appName)
	}
	return fmt.Errorf("%w: application %q is not enrolled\nEnroll it with:\nztd auth enroll app %s", constants.ErrAppIdentityNotFound, appName, appName)
}

// readCABundle reads a CA bundle from a path, preferring fileSvc.ReadFile when the
// path is under the .ztd/ runtime root, falling back to os.ReadFile for external paths.
func readCABundle(fileSvc fs.RuntimeFileService, caPath string) ([]byte, error) {
	rel, inRuntime, err := fs.RuntimeRelativePath(fileSvc, caPath)
	if err != nil {
		return nil, err
	}
	if inRuntime {
		return fileSvc.ReadFile(context.Background(), rel)
	}
	return os.ReadFile(caPath)
}

func runMCPStdioProxy(cmd *cobra.Command, _ []string, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) error {
	cfg, err := shared.LoadConfig("")
	if err != nil {
		return fmt.Errorf("mcp: load config: %w", err)
	}

	logger, err := logging.NewLogger(constants.LogLevelInfo, os.Stderr)
	if err != nil {
		return fmt.Errorf("mcp: configure logger: %w", err)
	}

	fileSvc, err := fileSvcFactory("", logger)
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
	}

	credFlags, err := parseStdioCredentialFlags(cmd)
	if err != nil {
		return err
	}
	check, err := cmd.Flags().GetBool(constants.Flag.Check)
	if err != nil {
		return fmt.Errorf("mcp: get %s flag: %w", constants.Flag.Check, err)
	}
	if check {
		return checkStdioBridge(cmd.OutOrStdout(), fileSvc, cfg, credFlags)
	}
	return serveStdioBridge(cmd.Context(), fileSvc, cfg, credFlags, os.Stdin, os.Stdout, logger)
}

// ServeStdioBridge runs the governed stdio bridge over in and out with the
// enrolled CLI identity, as `ztd mcp stdio` with no credential flags runs it. It
// returns when in ends or ctx is done.
func ServeStdioBridge(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config, in io.Reader, out io.Writer, logger *slog.Logger) error {
	return serveStdioBridge(ctx, fileSvc, cfg, stdioCredentialFlags{}, in, out, logger)
}

// checkStdioBridge reports whether the bridge's local prerequisites are in
// place, in setup order: the Gateway trust bundle, then the --app identity.
func checkStdioBridge(out io.Writer, fileSvc fs.RuntimeFileService, cfg *config.Config, flags stdioCredentialFlags) error {
	if flags.CABundle == "" {
		if _, err := auth.ReadTrustBundle(fileSvc, cfg); err != nil {
			return fmt.Errorf("%w: %w\nStart the Gateway from this directory with:\nztd gw start", constants.ErrFailedToReadTrustBundle, err)
		}
	}
	if flags.App != "" {
		if err := checkAppIdentity(fileSvc, cfg, flags.App); err != nil {
			return err
		}
		_, err := fmt.Fprintf(out, "ready: application %q is enrolled\n", flags.App)
		return err
	}
	_, err := fmt.Fprintln(out, "ready")
	return err
}

func serveStdioBridge(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config, credFlags stdioCredentialFlags, in io.Reader, out io.Writer, logger *slog.Logger) error {
	conn, err := buildGatewayConn(fileSvc, cfg, credFlags, logger)
	if err != nil {
		if errors.Is(err, constants.ErrAppIdentityNotFound) || errors.Is(err, constants.ErrAppIdentityExpired) {
			return err
		}
		return fmt.Errorf("%w: %w", constants.ErrGatewayNotReady, err)
	}

	logger.Info("ztd MCP governance proxy starting",
		"gateway_url", conn.gatewayURL,
	)

	// Populate SSE fields for L3 approval notifications. The SSE client uses
	// the CLI cert (not the application cert) because the gateway's SSE auth
	// middleware validates CLI session ownership.
	if creds, err := auth.LoadCredentials(fileSvc, cfg); err == nil && creds != nil && creds.CLISessionID != "" {
		if sseClient, err := auth.BuildMTLSClient(fileSvc, cfg, 0); err == nil {
			conn.sseClient = sseClient
			conn.sseBaseURL = strings.TrimSuffix(cfg.OperatorPublicURL(), "/")
			logger.Info("SSE approval notifications enabled", "cli_session_id", creds.CLISessionID)
		}
	}

	handler := mcptransport.HandlerFunc(func(ctx context.Context, req mcptransport.JSONRPCRequest) (mcptransport.JSONRPCResponse, error) {
		logger.Info("Proxying MCP request", "method", req.Method, "id", req.ID)
		return proxySessionToGatewayWithRetryContext(ctx, conn, req, logger)
	})

	if err := mcptransport.ServeStdio(ctx, in, out, logger, handler); err != nil {
		logger.Error("MCP stdio proxy terminated with error", "error", err)
		return fmt.Errorf("mcp: serve stdio: %w", err)
	}

	logger.Info("ztd MCP governance proxy shutting down")
	return nil
}

// proxySessionToGateway posts a JSON-RPC request to the gateway over mTLS.
// In CLI mode, it attaches CLI session headers. In app mode, it relies purely on mTLS cert.
func proxySessionToGateway(session *gatewayConn, req JSONRPCRequest) (JSONRPCResponse, error) {
	reqBody, err := json.Marshal(req)
	if err != nil {
		return JSONRPCResponse{}, fmt.Errorf("mcp: marshal request: %w", err)
	}

	httpReq, err := http.NewRequest(http.MethodPost, session.gatewayURL, bytes.NewReader(reqBody))
	if err != nil {
		return JSONRPCResponse{}, fmt.Errorf("mcp: create request: %w", err)
	}
	httpReq.Header.Set(constants.HeaderContentType, "application/json")

	if session.cliSessionID != "" {
		httpReq.Header.Set(constants.HeaderCLISessionID, session.cliSessionID)
	}

	httpResp, err := session.client.Do(httpReq)
	if err != nil {
		return JSONRPCResponse{}, fmt.Errorf("mcp: execute request: %w", err)
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(httpResp.Body)
		return JSONRPCResponse{}, fmt.Errorf("%w: HTTP %d: %s", constants.ErrHTTPStatusError, httpResp.StatusCode, string(body))
	}

	var wire gatewayRPCResponse
	if err := json.NewDecoder(httpResp.Body).Decode(&wire); err != nil {
		return JSONRPCResponse{}, fmt.Errorf("mcp: decode response: %w", err)
	}
	return wire.response(), nil
}

// gatewayRPCResponse is the Gateway's JSON-RPC answer with result and error.data
// kept as bytes. The proxy relays the signed receipt and the typed governance
// failure exactly as the Gateway encoded them; decoding them into interface{}
// would reorder keys and turn numbers into float64.
type gatewayRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data,omitempty"`
	} `json:"error,omitempty"`
}

// response is the relayed answer. An absent result or data stays absent: a nil
// RawMessage stored in an interface field would encode as null.
func (w gatewayRPCResponse) response() JSONRPCResponse {
	resp := JSONRPCResponse{JSONRPC: w.JSONRPC}
	if len(w.ID) > 0 {
		resp.ID = w.ID
	}
	if len(w.Result) > 0 {
		resp.Result = w.Result
	}
	if w.Error != nil {
		resp.Error = &mcptransport.JSONRPCError{Code: w.Error.Code, Message: w.Error.Message}
		if len(w.Error.Data) > 0 {
			resp.Error.Data = w.Error.Data
		}
	}
	return resp
}

// proxySessionToGatewayWithRetryContext handles L3 approval responses by opening
// the browser for WebAuthn authorization and waiting for the approval.completed
// SSE event from the gateway. The event carries the resumed transaction's signed
// receipt, which becomes the tools/call result; the request is not re-sent. SSE
// credentials are required — there is no polling fallback.
func proxySessionToGatewayWithRetryContext(ctx context.Context, session *gatewayConn, req JSONRPCRequest, logger *slog.Logger) (JSONRPCResponse, error) {
	var approvals *auth.ApprovalSubscription
	if req.Method == "tools/call" && session.sseClient != nil && session.sseBaseURL != "" && session.cliSessionID != "" {
		sub, err := auth.SubscribeApprovals(ctx, session.sseClient, session.sseBaseURL, session.cliSessionID)
		if err != nil {
			return JSONRPCResponse{}, fmt.Errorf("L3 approval: subscribe: %w", err)
		}
		defer sub.Close()
		approvals = sub
	}

	resp, err := proxySessionToGateway(session, req)
	if err != nil {
		return resp, err
	}

	suspension, err := l3Suspension(resp)
	if err != nil {
		return resp, err
	}
	if suspension == nil {
		return resp, nil
	}
	if suspension.TxHash == "" || suspension.ApprovalURL == "" {
		return resp, fmt.Errorf("L3 approval: suspension: %w", constants.ErrMissingRequiredField)
	}
	if logger != nil {
		logger.Info("L3 approval required, waiting for user to authorize...", "url", suspension.ApprovalURL)
	}

	if approvals == nil {
		return resp, fmt.Errorf("L3 approval: %w", constants.ErrNotAuthenticated)
	}
	if session.openBrowser == nil {
		return resp, fmt.Errorf("L3 approval: browser opener: %w", constants.ErrMissingRequiredField)
	}

	if err := session.openBrowser(suspension.ApprovalURL); err != nil {
		if logger != nil {
			logger.Warn("Failed to auto-open browser", "error", err)
		}
		fmt.Fprintf(os.Stderr, "\n[ztd] Please visit: %s\n", suspension.ApprovalURL)
	}

	receipt, err := approvals.Wait(ctx, suspension.TxHash, "")
	if err != nil {
		if logger != nil {
			logger.Warn("L3 approval SSE wait ended", "error", err)
		}
		return resp, err
	}

	if rejection := governance.ReceiptRejection(receipt); rejection != nil {
		data, err := response.MarshalProtoJSONCanonical(rejection)
		if err != nil {
			return resp, fmt.Errorf("L3 approval: encode rejection: %w", err)
		}
		if logger != nil {
			logger.Info("L3 approval completed with a signed rejection", "rejection_code", receipt.GetRejectionCode().String())
		}
		return JSONRPCResponse{
			JSONRPC: constants.JSONRPCVersion,
			ID:      resp.ID,
			Error:   &mcptransport.JSONRPCError{Code: constants.ErrCodeL3ProofInvalid, Message: rejection.GetError(), Data: json.RawMessage(data)},
		}, nil
	}

	receiptJSON, err := response.MarshalProtoJSONCanonical(receipt)
	if err != nil {
		return resp, fmt.Errorf("L3 approval: encode resumed receipt: %w", err)
	}
	if logger != nil {
		logger.Info("L3 approval completed, returning the resumed receipt")
	}
	return JSONRPCResponse{
		JSONRPC: constants.JSONRPCVersion,
		ID:      resp.ID,
		Result:  mcp.ReceiptCallToolResult(receipt, receiptJSON),
	}, nil
}

// l3Suspension decodes the typed suspension of a tools/call result. It returns nil
// when the call was not suspended for L3 approval.
func l3Suspension(resp JSONRPCResponse) (*mcp.GovernedSuspension, error) {
	if resp.Result == nil {
		return nil, nil
	}
	resultBytes, err := json.Marshal(resp.Result)
	if err != nil {
		return nil, fmt.Errorf("mcp: encode tool result: %w", err)
	}
	var result mcp.CallToolResult
	if err := json.Unmarshal(resultBytes, &result); err != nil {
		return nil, fmt.Errorf("mcp: decode tool result: %w", err)
	}
	return result.Suspension, nil
}

func buildStdioConfig() (*mcp.SimpleConfig, error) {
	binaryPath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrPathNotFound, err)
	}

	mcpConfig, err := mcp.NewStdioConfigSimple(binaryPath)
	if err != nil {
		return nil, fmt.Errorf("mcp: build stdio config: %w", err)
	}
	return mcpConfig, nil
}

func writeMCPConfigStdio(cmd *cobra.Command, mcpConfig *mcp.SimpleConfig) error {
	configJSON, err := json.MarshalIndent(mcpConfig, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrHTTPRequestMarshalFailed, err)
	}

	cmd.Println(string(configJSON))
	return nil
}

func printMCPConfigStdio(cmd *cobra.Command) error {
	mcpConfig, err := buildStdioConfig()
	if err != nil {
		return err
	}
	return writeMCPConfigStdio(cmd, mcpConfig)
}

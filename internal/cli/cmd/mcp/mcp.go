// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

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
	"os/exec"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/cli/agent"
	"github.com/zerotrustdata/ztd/internal/cli/auth"
	authcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/auth"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/cli/mcptransport"
	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/cli/platform"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	ztdconfig "github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/response"
	"github.com/zerotrustdata/ztd/internal/services/execution/sandbox"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/gateway"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/logging"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
	"github.com/zerotrustdata/ztd/internal/services/network"
)

// mcpCmd is the parent command for MCP stdio operations.
func Cmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "MCP protocol operations (stdio transport with full governance)",
		Long:  `Run ztd as an MCP server using stdio transport for local agent integration. All MCP calls are proxied through the gateway with full L1-L5 governance enforcement.`,
	}

	cmd.AddCommand(
		mcpStdioCmd(),
		agentCmd(),
	)

	return cmd
}

// JSONRPCRequest represents a JSON-RPC 2.0 request.
type JSONRPCRequest = mcptransport.JSONRPCRequest

// JSONRPCResponse represents a JSON-RPC 2.0 response.
type JSONRPCResponse = mcptransport.JSONRPCResponse

// RPCError represents a JSON-RPC error object.
type RPCError = mcptransport.JSONRPCError

// ToolsListResult is the result payload for tools/list.
type ToolsListResult struct {
	Tools []Tool `json:"tools"`
}

// Tool represents a single MCP tool descriptor.
type Tool struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	InputSchema *mcp.InputSchema `json:"inputSchema"`
}

// MCPToolsCapability declares the tools capability for the MCP initialize handshake.
type MCPToolsCapability struct{}

// MCPCapabilities represents the capabilities object in the MCP initialize response.
type MCPCapabilities struct {
	Tools MCPToolsCapability `json:"tools"`
}

// InitializeResult is the result payload for initialize.
type InitializeResult struct {
	ProtocolVersion string          `json:"protocolVersion"`
	Capabilities    MCPCapabilities `json:"capabilities"`
	ServerInfo      ServerInfo      `json:"serverInfo"`
}

// ServerInfo contains server information for initialize.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ─── stdio: governed proxy (the only supported mode) ────────────────────────

func mcpStdioCmd() *cobra.Command {
	return McpStdioCmdWithConfig(shared.NewFileSvc)
}

func McpStdioCmdWithConfig(fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "stdio",
		Short: "Run MCP stdio server with full L1-L5 governance (proxies to gateway)",
		Long: `Run as an MCP stdio server that proxies all requests to the running gateway over
mTLS with a bound CLI session. Every tool call passes through the L1-L5 governance
pipeline. HTTP is never used for proxy traffic — it is reserved for CA bundle
discovery and health checks only.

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
ztd mcp agent run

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

// ─── stdio: governed proxy, full mTLS + CLI session to gateway ────────────────

// gatewayCallTimeout bounds one proxied request. A tools/call answers only after
// the Gateway's own dispatch wait, so the bridge must outlast it or it reports a
// transport error for a call the Operator went on to sign.
const gatewayCallTimeout = gateway.DispatchTimeout + 10*time.Second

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
// CA bundle resolves: --ca-bundle flag → auth.ReadTrustBundle.
// Gateway URL resolves: --gateway-url flag → cfg.OperatorPublicURL() + "/mcp".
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
	//
	// Best-effort: tests and some edge cases use synthetic certs without enrolled
	// credentials on disk. If LoadCredentials fails, leave cliSessionID empty and
	// let the gateway reject the request — this preserves existing behavior for
	// application certs and fails closed for CLI certs without a session.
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

	// Parse credential flags from the stdio subcommand. Empty fields fall through
	// to the enrolled CLI credentials on disk.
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

// serveStdioBridge connects to the Gateway with the resolved credentials and
// proxies every request read from in, writing each answer to out.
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
	// Build the mTLS gateway connection once. Identity is in the application cert's
	// URI SANs — no session object or headers. All proxy calls reuse this connection.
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
	// middleware validates CLI session ownership. The gateway URL is stripped
	// of the /mcp suffix to get the base URL for SSE endpoints.
	if creds, err := auth.LoadCredentials(fileSvc, cfg); err == nil && creds != nil && creds.CLISessionID != "" {
		if sseClient, err := auth.BuildMTLSClient(fileSvc, cfg, 0); err == nil {
			conn.sseClient = sseClient
			// Use OperatorPublicURL (ztd.local) for SSE to ensure TLS ServerName
			// matches the gateway cert SAN. Deriving from gatewayURL may produce
			// an IP-based URL that fails TLS verification.
			conn.sseBaseURL = strings.TrimSuffix(cfg.OperatorPublicURL(), "/")
			logger.Info("SSE approval notifications enabled", "cli_session_id", creds.CLISessionID)
		}
	}

	// Every request, initialize included, is the Gateway's to answer: it
	// negotiates the protocol version and advertises the served capabilities.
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

	// For CLI-tier credentials, the cert's URI SAN is a CLI SPIFFE URI that the
	// gateway validates against the CLI session ID in handleCLIAuth. That path is
	// only reached when X-ZTD-CLI-Session-ID is present; without it the gateway
	// falls through to handleAppAuth (which rejects a CLI SAN) and returns 401.
	// Application certs carry identity in their URI SANs and need no header.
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
//
// Only tools/call can suspend, so only it opens the approval stream. It opens the
// stream before the call is forwarded, so an approval completed while the call is
// in flight is already held by the subscription when Wait runs. A subscribe failure
// fails the call before anything is forwarded.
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

	// A deny is the Operator-signed L3_DENIED rejection. It is answered as the
	// Gateway answers every signed rejection: a JSON-RPC error whose data is the
	// typed GovernanceRejection, never a tool result.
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

// ─── agent show config printers ─────────────────────────────────────────────

func buildStdioConfig() (*mcp.SimpleConfig, error) {
	binaryPath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrPathNotFound, err)
	}

	mcpConfig, err := mcp.NewStdioConfigSimple(binaryPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrGatewayURLRequired, err)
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

// ─── agent subcommands ───────────────────────────────────────────────────────

func agentCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Agent integration commands for popular AI coding tools",
		Long: `Configure and integrate ztd with popular AI agent binaries (Claude, Codex,
Cursor, Devin, etc.) for seamless MCP tool access.

For tools the launcher does not support, run this command:
ztd mcp agent show <agent>
to display the Stdio Transport MCP client configuration, then copy the
generated JSON to your agent's MCP settings file.`,
	}

	cmd.AddCommand(
		shared.DeclareNoCLIRenewal(agentListCmd()),
		shared.DeclareNoCLIRenewal(agentShowCmd()),
		shared.DeclareNoCLIRenewal(agentVerifyCmd(shared.NewFileSvc)),
		agentRunCmd(),
	)

	return cmd
}

func agentVerifyCmd(fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) *cobra.Command {
	return agentVerifyCmdWithConfig(shared.LoadConfig, authcmd.DefaultAPIClientFactory, fileSvcFactory)
}

func agentVerifyCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	clientFactory authcmd.APIClientFactory,
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) *cobra.Command {
	return &cobra.Command{
		Use:   "verify <agent>",
		Short: "Verify an agent's launcher config and tool lockdown without starting it",
		Long: `Write the agent's MCP config into an isolated scratch home directory under .ztd/tmp/, compute
its launch arguments, and run the registry's tool-interception checks. For agents with a
matching hosted inference provider class, also reports whether an active Gateway Inference
Operator serves that class and which models of that class are in the eval registry. The
agent binary is never started and your real agent config is never touched, so this is
safe to run in CI without the agent installed.`,
		Args:          cobra.ExactArgs(1),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAgentVerifyWithConfig(cmd, args[0], configLoader, clientFactory, fileSvcFactory)
		},
	}
}

func runAgentVerify(cmd *cobra.Command, agentID string, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error)) error {
	return runAgentVerifyWithConfig(cmd, agentID, shared.LoadConfig, authcmd.DefaultAPIClientFactory, fileSvcFactory)
}

func runAgentVerifyWithConfig(
	cmd *cobra.Command,
	agentID string,
	configLoader func(string) (*config.Config, error),
	clientFactory authcmd.APIClientFactory,
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) error {
	integration, err := agent.Lookup(agentID)
	if err != nil {
		return fmt.Errorf("mcp: agent verify: %w", err)
	}

	fileSvc, err := fileSvcFactory("", slog.Default())
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
	}

	binaryPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrPathNotFound, err)
	}

	if err := integration.VerifyIsolated(shared.CommandContext(cmd), fileSvc, binaryPath); err != nil {
		return fmt.Errorf("mcp: agent verify: %w", err)
	}

	report, err := inspectAgentHostedProvider(shared.CommandContext(cmd), integration.ID, configLoader, clientFactory, fileSvc)
	if err != nil {
		return fmt.Errorf("mcp: agent verify: %w", err)
	}

	if output.JSONEnabled(cmd) {
		return output.WriteJSON(cmd.OutOrStdout(), agentVerifyJSON{
			Agent:          string(integration.ID),
			DisplayName:    integration.DisplayName,
			ToolLockdown:   string(integration.ToolLockdown),
			Passed:         true,
			HostedProvider: report,
		})
	}

	cmd.Printf("PASS %s: ztd is the only MCP server (%s tool lockdown)\n", integration.ID, integration.ToolLockdown)
	if report != nil {
		printAgentHostedVerifyReport(cmd, report)
	}
	return nil
}

func agentListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List supported agent binaries",
		Long:  `List all popular AI agent binaries that ztd supports for MCP integration.`,
		Run: func(cmd *cobra.Command, args []string) {
			cmd.Println("Supported Agent Binaries:")
			cmd.Println()
			for _, integration := range agent.All() {
				cmd.Printf("  %-13s - %s\n", integration.ID, integration.DisplayName)
			}
			cmd.Println()
			cmd.Println("Show the configuration for a specific agent with:")
			cmd.Println("ztd mcp agent show <agent>")
		},
	}
}

func agentShowCmd() *cobra.Command {
	return agentShowCmdWithConfig(shared.LoadConfig, authcmd.DefaultAPIClientFactory, shared.NewFileSvc)
}

func agentShowCmdWithConfig(
	configLoader func(string) (*config.Config, error),
	clientFactory authcmd.APIClientFactory,
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) *cobra.Command {
	return &cobra.Command{
		Use:   "show <agent>",
		Short: "Print MCP client configuration for the Gateway",
		Long: `Print the MCP client configuration for connecting to the ztd Gateway from local coding tools.
Displays the Stdio Transport configuration, which runs the ztd binary as a local bridge that
unseals the enrolled CLI identity in process. For agents with a matching hosted inference
provider class, also reports whether an active Gateway Inference Operator serves that class
and which models of that class are in the eval registry.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return printAgentShowWithConfig(cmd, args[0], configLoader, clientFactory, fileSvcFactory)
		},
	}
}

func printAgentShow(cmd *cobra.Command, agentID string) error {
	return printAgentShowWithConfig(cmd, agentID, shared.LoadConfig, authcmd.DefaultAPIClientFactory, shared.NewFileSvc)
}

func printAgentShowWithConfig(
	cmd *cobra.Command,
	agentID string,
	configLoader func(string) (*config.Config, error),
	clientFactory authcmd.APIClientFactory,
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
) error {
	integration, err := agent.Lookup(agentID)
	if err != nil {
		return fmt.Errorf("mcp: agent show: %w", err)
	}

	fileSvc, err := fileSvcFactory("", slog.Default())
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
	}

	mcpConfig, err := buildStdioConfig()
	if err != nil {
		return fmt.Errorf("mcp: print stdio config: %w", err)
	}

	report, err := inspectAgentHostedProvider(shared.CommandContext(cmd), integration.ID, configLoader, clientFactory, fileSvc)
	if err != nil {
		return fmt.Errorf("mcp: agent show: %w", err)
	}

	if output.JSONEnabled(cmd) {
		return output.WriteJSON(cmd.OutOrStdout(), agentShowJSON{
			Agent:          string(integration.ID),
			DisplayName:    integration.DisplayName,
			ToolLockdown:   string(integration.ToolLockdown),
			MCPConfig:      mcpConfig,
			HostedProvider: report,
		})
	}

	cmd.Println("╔═════════════════════════════════════════════════════════════════════════")
	cmd.Println("║           ztd Gateway MCP Configurations")
	cmd.Printf("║  Use these configs to connect %s \n", integration.DisplayName)
	cmd.Println("║  to the ztd Gateway for agent orchestration and tool execution.")
	cmd.Println("╚═════════════════════════════════════════════════════════════════════════")
	cmd.Println()

	cmd.Println("┌─ Stdio Transport ────────────────────────────────────────────────────────────")
	cmd.Println("│ Use: Stdio bridge to gateway with L1–L5; requires running gateway + enrolled credentials")
	cmd.Println("│ Apps: Claude Code, Codex, Goose, Gemini CLI")
	cmd.Println("│ Requires: ztd binary in PATH or full path in config")
	cmd.Println("└─────────────────────────────────────────────────────────────────────────────")
	if err := writeMCPConfigStdio(cmd, mcpConfig); err != nil {
		return fmt.Errorf("mcp: print stdio config: %w", err)
	}

	if report != nil {
		printAgentHostedShowBox(cmd, report)
	}

	return nil
}

// ─── agent run ──────────────────────────────────────────────────────────────

func agentRunPostureHelp() string {
	var sb strings.Builder
	sb.WriteString("GATEWAY POSTURE:\n")
	sb.WriteString("  If the launcher has to start the gateway, it uses --posture, else the posture of\n")
	fmt.Fprintf(&sb, "  the previous managed gateway (its launch profile), else %s. Posture is\n", constants.DefaultPosture)
	sb.WriteString("  immutable on a running gateway; an explicit --posture that does not match it is\n")
	sb.WriteString("  an error. Available postures:\n")
	for _, p := range constants.AllPostures {
		fmt.Fprintf(&sb, "    - %-10s %s\n", p, p.Description())
	}
	sb.WriteString("  Change it with:\n    ztd gw restart\n  or with:\n    ztd gw start --posture <p>")
	return sb.String()
}

func agentRunCmd() *cobra.Command {
	return agentRunCmdWithConfig(shared.NewFileSvc, authcmd.NewDefaultEnrollmentCoordinator)
}

func agentRunCmdWithConfig(
	fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error),
	enrollerFactory authcmd.EnrollerFactory,
) *cobra.Command {
	var verify bool
	var posture string
	var enableSandbox bool
	var sandboxNet string

	cmd := &cobra.Command{
		Use:   "run <agent> [-- <args...>]",
		Short: "Launch an AI agent with ztd governance",
		Long: `Launch an AI agent configured to use ztd as its governed MCP provider.

LAUNCH AN AGENT (one command does everything):

  ztd mcp agent run claude       Start the ztd gateway (if not already running),
                                  perform CLI auth, then launch Claude with native
                                  tools disabled so ALL I/O must go through ztd MCP
                                  — every action is audited at L1-L5. No other MCP
                                  servers are reachable.

  ztd mcp agent run codex         Launch OpenAI Codex with native tools disabled
                                  via --disallowed-tools, forcing all I/O through
                                  ztd MCP governance.

  ztd mcp agent run goose         Launch Goose with --no-profile flag (zero
                                  extensions), forcing all I/O through ztd MCP.

  ztd mcp agent run gemini        Launch Gemini CLI with tools.core set to an
                                  empty allowlist in settings.json, forcing all
                                  I/O through ztd MCP.

  ztd mcp agent run devin         Launch Devin CLI with ztd as the only MCP
                                  server in ~/.config/devin/config.json,
                                  forcing all I/O through ztd MCP.

  Extra args are forwarded to the agent:
    ztd mcp agent run claude -- -p "fix the failing tests"
    ztd mcp agent run goose -- --provider ollama --model <tag> -t "run echo, then a denied command"

  Goose starts an interactive session unless the forwarded args are a one-shot
  (-t/--text, -i/--instructions, or --recipe). Those start goose run, which
  accepts them. goose session does not.

EXTERNAL MCP SERVERS:
  To govern external third-party MCP servers (stdio subprocess or HTTP), attach
  them directly to the gateway via downstream egress flags:
    ztd gw start --mcp-downstream-cmd npx --mcp-downstream-args '-y,@modelcontextprotocol/server-filesystem,/path'
    ztd gw start --mcp-downstream-url http://localhost:3000

` + agentRunPostureHelp() + `

AUDIT TRAIL:
  When launching an agent, the agent is automatically enrolled as an external app
  identity (SPIFFE ID: spiffe://ztd.local/app/<agent-name>). All MCP tool calls
  are recorded in the audit vault with this app identity, enabling per-agent audit
  trails separate from human operator activity.

  Query audit events for a specific agent:
    ztd audit events --app spiffe://ztd.local/app/claude
    ztd audit summary --app spiffe://ztd.local/app/claude

APPLICATION ENROLLMENT MODEL:
  Each agent is an application enrolled through the owner-approved platform
  enrollment protocol. The first launch submits the enrollment. Under doctrine
  and consensus the authenticated owner CLI approves that enrollment in-line,
  with no passkey and no second command. Under ratify and notary the decision
  suspends for a passkey approval at the URL the launcher prints. The approved
  mTLS certificate (7-day validity, revocable by request ID)
  carries both identities:
  - App SPIFFE ID: spiffe://ztd.local/app/<agent-name> (the agent's policy identity)
  - Approving User ID: spiffe://ztd.local/user/<id> (the human who approved the agent)

  Both identities are cryptographically bound in the certificate's URI SANs and
  presented at the TLS handshake. No trusted identity headers are used; the
  certificate IS the session. Every governed transaction includes both identities
  in the signed hash, ensuring end-to-end identity correctness and auditability.

L3 APPROVAL FLOW:
  When a tool requires L3 approval, ztd will:
  1. Automatically open your browser to the approval URL
  2. Wait for you to authorize via WebAuthn
  3. Retry the tool call automatically
  4. Return the result to the tool

  Sign-in follows the gateway posture. Under doctrine and consensus the launcher
  signs in like 'ztd login': a headless CLI session with no browser, OS trust
  installation, or passkey ceremony. Under ratify and notary L3 approval needs a
  registered passkey: if your user already has one the launcher stays headless;
  otherwise it installs OS trust and runs the passkey ceremony once, as
  'ztd login web' does.

For full L1-L5 governance (L2 consensus, L3 human approval via WebAuthn), start
the gateway, then run this command:
ztd mcp stdio`,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts := agentRunOptions{
				Verify:        verify,
				Posture:       constants.Posture(posture),
				Sandbox:       enableSandbox,
				SandboxNetRaw: sandboxNet,
			}
			return runMCPAgentRunWithOptions(args, opts, fileSvcFactory, enrollerFactory)
		},
	}

	cmd.Flags().BoolVar(&verify, "verify", true, "Verify tool interception config before launching agent (use --verify=false to skip)")
	cmd.Flags().StringVar(&posture, "posture", "", "Governance posture for a gateway the launcher starts: doctrine, consensus, ratify, or notary (default: the previous managed gateway's posture, else doctrine). A running gateway keeps its posture; an explicit value that differs fails closed")
	cmd.Flags().BoolVar(&enableSandbox, "sandbox", false, "Confine the launched external agent process inside ztd's OS/kernel sandbox (Linux Landlock + seccomp-BPF / macOS Seatbelt), blocking writes outside the workspace and hiding .ztd/ secrets")
	cmd.Flags().StringVar(&sandboxNet, "sandbox-net", string(sandbox.NetworkHost), "Network mode when --sandbox is enabled: none (air-gapped), loopback, or host")
	return cmd
}

// validateRequestedPosture rejects an unrecognized --posture value. An empty
// value means "not requested".
func validateRequestedPosture(requested constants.Posture) error {
	if requested == "" || requested.Valid() {
		return nil
	}
	return fmt.Errorf("%w: %q (must be one of: %s, %s, %s, %s)", constants.ErrInvalidPosture, requested,
		constants.PostureDoctrine, constants.PostureConsensus, constants.PostureRatify, constants.PostureNotary)
}

// resolveGatewayLaunchConfig builds the config for a gateway the launcher must
// start. The persisted launch profile of the previous managed gateway is the
// base so its ports, origins, and downstream settings survive; without one the
// launcher starts a localhost gateway. The posture is the requested one, else
// the profile's, else the doctrine default. A corrupt profile fails closed.
func resolveGatewayLaunchConfig(fileSvc fs.RuntimeFileService, requested constants.Posture) (serve.GatewayConfig, error) {
	cfg := serve.GatewayConfig{LogLevel: "info", CertIdentityMode: "localhost"}
	profile, err := serve.ReadLaunchProfile(fileSvc)
	switch {
	case err == nil:
		cfg = profile.Config
	case !errors.Is(err, constants.ErrLaunchProfileMissing):
		return serve.GatewayConfig{}, fmt.Errorf("mcp: read launch profile: %w", err)
	}

	switch {
	case requested != "":
		cfg.Posture = requested
	case cfg.Posture == "":
		cfg.Posture = constants.DefaultPosture
	}
	return cfg, nil
}

// runningGatewayPosture returns the posture of the running gateway from its
// launch profile, which every managed gateway start persists. Posture is
// immutable at runtime and decides how the launcher signs in, so a posture
// that cannot be read fails closed, and an explicit --posture that differs
// fails closed rather than launching an agent under a different posture than
// the user asked for.
func runningGatewayPosture(fileSvc fs.RuntimeFileService, requested constants.Posture) (constants.Posture, error) {
	profile, err := serve.ReadLaunchProfile(fileSvc)
	if err != nil {
		if requested != "" {
			return "", fmt.Errorf("%w: cannot confirm the running gateway's posture is %q: %w", constants.ErrGatewayPostureMismatch, requested, err)
		}
		return "", fmt.Errorf("%w: %w; restart it with:\nztd gw restart", constants.ErrGatewayPostureUnknown, err)
	}
	if requested != "" && profile.Config.Posture != requested {
		return "", fmt.Errorf("%w: running gateway posture is %q, requested %q; restart it with:\nztd gw restart\nor omit --posture",
			constants.ErrGatewayPostureMismatch, profile.Config.Posture, requested)
	}
	return profile.Config.Posture, nil
}

// startGatewayIfNeeded starts the gateway if it is not already running and
// waits until it is healthy, then returns the gateway's posture.
// HTTP is only used here to poll the bootstrap health endpoint before mTLS
// certs have been issued — all subsequent traffic uses mTLS.
//
// requestedPosture is the --posture flag value ("" when unset). It selects the
// posture of a gateway the launcher starts; a gateway that is already running
// keeps the posture it was started with, which must match an explicit request.
func startGatewayIfNeeded(fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error), requestedPosture constants.Posture) (constants.Posture, error) {
	if err := validateRequestedPosture(requestedPosture); err != nil {
		return "", err
	}

	cfg, err := shared.LoadConfig("")
	if err != nil {
		return "", fmt.Errorf("mcp: load config: %w", err)
	}

	fileSvc, err := fileSvcFactory("", slog.Default())
	if err != nil {
		return "", fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
	}

	pm, err := platform.NewProcessManager(fileSvc)
	if err != nil {
		return "", fmt.Errorf("%w: %w", constants.ErrProcessStartFailed, err)
	}

	running, pid, err := pm.OperatorStatus()
	if err != nil {
		return "", fmt.Errorf("%w: %w", constants.ErrProcessStartFailed, err)
	}

	var posture constants.Posture
	if running {
		posture, err = runningGatewayPosture(fileSvc, requestedPosture)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(os.Stderr, "[ztd] Gateway already running (PID %d, posture: %s)\n", pid, posture)
		// The root command recorded these ports before this command ran. Record
		// them again so a profile written by an earlier start in this process
		// is what enrollment dials.
		if profile, perr := serve.ReadLaunchProfile(fileSvc); perr == nil {
			config.SetLocalGatewayPort(profile.Config.HTTPSPort)
		}
	} else {
		gatewayCfg, err := resolveGatewayLaunchConfig(fileSvc, requestedPosture)
		if err != nil {
			return "", err
		}
		posture = gatewayCfg.Posture
		fmt.Fprintf(os.Stderr, "[ztd] Starting gateway (posture: %s)...\n", posture)
		startOpts := platform.OperatorStartOptions{GatewayConfig: gatewayCfg, Notices: os.Stderr}
		if err := pm.StartOperator(context.Background(), &startOpts); err != nil {
			return "", fmt.Errorf("%w: %w", constants.ErrProcessStartFailed, err)
		}
		if err := serve.WriteLaunchProfile(fileSvc, startOpts.GatewayConfig); err != nil {
			if stopErr := pm.StopOperator(); stopErr != nil {
				return "", fmt.Errorf("%w: persist launch profile: %w; stop untracked gateway: %w", constants.ErrInternal, err, stopErr)
			}
			return "", fmt.Errorf("%w: persist launch profile: %w", constants.ErrInternal, err)
		}
		// gw start may shift the HTTPS listener when busy. Record the port just
		// bound so enrollment dials this Gateway rather than the protocol default.
		config.SetLocalGatewayPort(startOpts.HTTPSPort)

		// Poll HTTPS health against the Gateway trust bundle written at startup.
		healthURL := network.LocalhostHTTPSURL(startOpts.HTTPSPort) + constants.APIPaths.Health
		trustedClient, err := auth.BuildTrustedClient(fileSvc, cfg, 2*time.Second)
		if err != nil {
			return "", fmt.Errorf("%w: build trusted health client: %w", constants.ErrGatewayNotReady, err)
		}
		const (
			maxAttempts  = 30
			pollInterval = 500 * time.Millisecond
		)
		for i := 0; i < maxAttempts; i++ {
			resp, err := trustedClient.Get(healthURL) //nolint:gosec,noctx
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					break
				}
			}
			if i == maxAttempts-1 {
				return "", fmt.Errorf("%w: gateway did not become healthy after %v",
					constants.ErrGatewayNotReady, time.Duration(maxAttempts)*pollInterval)
			}
			time.Sleep(pollInterval)
		}
	}

	fmt.Fprintf(os.Stderr, "[ztd] Gateway ready (L1-L5 governance active)\n")
	return posture, nil
}

type agentRunOptions struct {
	Verify        bool
	Posture       constants.Posture
	Sandbox       bool
	SandboxNetRaw string
}

// launchAgentWithGovernance starts the gateway if needed, performs CLI auth,
// then launches the requested agent with 'ztd mcp stdio --app <agent>' as its sole
// MCP server. The stdio bridge loads the agent's managed application credentials by
// name; no credential material or paths are passed through the environment.
func launchAgentWithGovernance(agentID string, extraArgs []string, verify bool, posture constants.Posture, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error), enrollerFactory authcmd.EnrollerFactory) error {
	return launchAgentWithOptions(agentID, extraArgs, agentRunOptions{
		Verify:  verify,
		Posture: posture,
	}, fileSvcFactory, enrollerFactory)
}

func launchAgentWithOptions(agentID string, extraArgs []string, opts agentRunOptions, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error), enrollerFactory authcmd.EnrollerFactory) error {
	verify := opts.Verify
	posture := opts.Posture
	integration, err := agent.Lookup(agentID)
	if err != nil {
		return fmt.Errorf("mcp: launch agent: %w", err)
	}

	gatewayPosture, err := startGatewayIfNeeded(fileSvcFactory, posture)
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrGatewayNotReady, err)
	}

	cfg, err := shared.LoadConfig("")
	if err != nil {
		return fmt.Errorf("mcp: load config: %w", err)
	}

	fileSvc, err := fileSvcFactory("", slog.Default())
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
	}

	// mcp agent run is a CLI session. Under a posture without L3 it ensures
	// the identity exactly as `ztd login` does: headless, with no OS trust
	// installation and no passkey ceremony. Under ratify and notary every
	// governed action needs a passkey approval, so the user must hold a
	// passkey: an identity that already has one stays headless, and one that
	// does not gets the trust installation and passkey ceremony of
	// `ztd login web`. The coordinator inspects local state and bootstraps,
	// recovers, rotates, or reuses as needed.
	fmt.Fprintf(os.Stderr, "[ztd] Ensuring CLI credentials...\n")
	coordinator, err := enrollerFactory(func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, format+"\n", args...)
	}, fileSvc, cfg)
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrEnrollmentFailed, err)
	}
	enrollResult, err := coordinator.Enroll(context.Background(), auth.PostureLoginOptions(gatewayPosture))
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrEnrollmentFailed, err)
	}
	if enrollResult.UserID == "" || enrollResult.CLISessionID == "" {
		return fmt.Errorf("%w: enrollment returned empty identity", constants.ErrEnrollmentFailed)
	}

	// Ensure the agent application is enrolled with the gateway
	agentAppName := strings.ToLower(agentID)
	if err := agent.EnsureAppIdentity(context.Background(), fileSvc, cfg, agentAppName, "ztd mcp agent run: enrolled by the authenticated owner", os.Stderr); err != nil {
		return err
	}

	configPath, cleanup, launchArgs, err := prepareAgentLaunch(context.Background(), fileSvc, agentID, agentAppName, verify)
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer cleanup()
	}
	return launchAgentProcessWithSandbox(integration, extraArgs, launchArgs, configPath, opts)
}

// prepareAgentLaunch validates the agent binary, writes the agent config, computes launch
// args, and optionally verifies tool interception. The stdio bridge the agent spawns runs
// as application appName. Returns configPath, cleanup func, launchArgs.
func prepareAgentLaunch(ctx context.Context, fileSvc fs.RuntimeFileService, agentID, appName string, verify bool) (string, func(), []string, error) {
	integration, err := agent.Lookup(agentID)
	if err != nil {
		return "", nil, nil, fmt.Errorf("mcp: prepare launch: %w", err)
	}

	if _, err := exec.LookPath(integration.BinaryName); err != nil {
		return "", nil, nil, fmt.Errorf("%w: %q not found in PATH — is it installed?", constants.ErrAgentNotInPath, integration.BinaryName)
	}

	binaryPath, err := os.Executable()
	if err != nil {
		return "", nil, nil, fmt.Errorf("%w: %w", constants.ErrPathNotFound, err)
	}

	homeDir, err := agent.ResolveHomeDir()
	if err != nil {
		return "", nil, nil, fmt.Errorf("mcp: prepare launch: %w", err)
	}

	prepared, err := integration.Prepare(ctx, fileSvc, homeDir, binaryPath, appName, verify)
	if err != nil {
		return "", nil, nil, fmt.Errorf("mcp: prepare launch: %w", err)
	}

	return prepared.ConfigPath, prepared.Cleanup, prepared.LaunchArgs, nil
}

// launchAgentProcess spawns the agent binary. The agent inherits the caller's
// environment unchanged; governance identity is carried by the generated MCP config.
func launchAgentProcess(integration agent.Integration, extraArgs, launchArgs []string) error {
	return launchAgentProcessWithSandbox(integration, extraArgs, launchArgs, "", agentRunOptions{})
}

func launchAgentProcessWithSandbox(integration agent.Integration, extraArgs, launchArgs []string, configPath string, opts agentRunOptions) error {
	agentBin, err := exec.LookPath(integration.BinaryName)
	if err != nil {
		return fmt.Errorf("%w: %q not found in PATH — is it installed?", constants.ErrAgentNotInPath, integration.BinaryName)
	}

	if integration.ToolLockdown == agent.LockdownPartial {
		if opts.Sandbox {
			fmt.Fprintf(os.Stderr, "[ztd] Kernel sandbox active (%s): %s native filesystem/syscall side channels are confined to workspace\n", sandbox.ProbeCapabilities().Backend, integration.ID)
		} else {
			fmt.Fprintf(os.Stderr, "[ztd] WARNING: %s cannot disable its native tools; actions it takes without MCP bypass ztd governance (pass --sandbox for kernel confinement)\n", integration.ID)
		}
	}
	launchArgs = agent.RewriteGooseLaunch(launchArgs, extraArgs)
	fmt.Fprintf(os.Stderr, "[ztd] Launching %s with L1-L5 governance via gateway\n", integration.ID)

	agentCmd := exec.Command(agentBin, append(launchArgs, extraArgs...)...) //nolint:gosec
	agentCmd.Stdin = os.Stdin
	agentCmd.Stdout = os.Stdout
	agentCmd.Stderr = os.Stderr

	if opts.Sandbox {
		netModeRaw := opts.SandboxNetRaw
		if strings.TrimSpace(netModeRaw) == "" {
			netModeRaw = string(sandbox.NetworkHost)
		}
		netMode, err := sandbox.ParseNetworkMode(netModeRaw)
		if err != nil {
			return fmt.Errorf("mcp: agent sandbox: %w", err)
		}
		workDir, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("mcp: agent sandbox: resolve cwd: %w", err)
		}
		prof := sandbox.ExternalAgentProfile(workDir, configPath, "", netMode)
		wrapped, cleanup, err := sandbox.WrapCmd(context.Background(), agentCmd, prof)
		if err != nil {
			return fmt.Errorf("mcp: agent sandbox: %w", err)
		}
		defer cleanup()
		agentCmd = wrapped
	}

	return agentCmd.Run()
}

func runMCPAgentRun(args []string, verify bool, posture constants.Posture, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error), enrollerFactory authcmd.EnrollerFactory) error {
	return runMCPAgentRunWithOptions(args, agentRunOptions{
		Verify:  verify,
		Posture: posture,
	}, fileSvcFactory, enrollerFactory)
}

func runMCPAgentRunWithOptions(args []string, opts agentRunOptions, fileSvcFactory func(string, *slog.Logger) (fs.RuntimeFileService, error), enrollerFactory authcmd.EnrollerFactory) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: specify an agent name to launch with ztd governance\n\nUsage:\n  ztd mcp agent run <agent> [-- <args...>]\n\nList supported agents with:\nztd mcp agent list", constants.ErrAgentNotFound)
	}

	integration, err := agent.Lookup(args[0])
	if err != nil {
		return fmt.Errorf("mcp: agent run: %w", err)
	}
	return launchAgentWithOptions(string(integration.ID), args[1:], opts, fileSvcFactory, enrollerFactory)
}

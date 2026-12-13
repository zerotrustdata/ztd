// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package operatordeploy stages, starts, and watches Operator deployments
// locally and over SSH.
package operatordeploy

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/netutil"
)

// GatewayPreflightTimeout bounds each Gateway preflight dial.
const GatewayPreflightTimeout = 10 * time.Second

// OperatorBootstrapURL returns the Gateway bootstrap websocket URL (wss://) for
// an endpoint flag value. An http(s) scheme maps to ws(s); an endpoint port
// wins, otherwise httpsPort (or the Operator HTTPS default when zero) is used.
func OperatorBootstrapURL(endpoint string, httpsPort int) string {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return ""
	}
	var base string
	switch {
	case strings.HasPrefix(endpoint, "https://"):
		base = "wss://" + strings.TrimPrefix(endpoint, "https://")
	case strings.HasPrefix(endpoint, "http://"):
		base = "ws://" + strings.TrimPrefix(endpoint, "http://")
	case strings.Contains(endpoint, "://"):
		base = endpoint
	default:
		if host, port, err := netutil.SplitEndpoint(endpoint); err == nil && port == 0 {
			if httpsPort == 0 {
				httpsPort = constants.Ports.OperatorHttps
			}
			endpoint = net.JoinHostPort(host, strconv.Itoa(httpsPort))
		}
		base = "wss://" + endpoint
	}
	return strings.TrimRight(base, "/") + constants.APIPaths.AuthOperatorBootstrapWebSocket
}

// ValidateGatewayPort reports whether a Gateway port value is valid.
func ValidateGatewayPort(flag string, port int) error {
	if port < 0 || port > 65535 {
		return fmt.Errorf("--%s %d: %w", flag, port, constants.ErrOperatorGatewayPortInvalid)
	}
	return nil
}

// RunGatewayPreflight opens the TLS 1.3 bootstrap websocket a worker enrolls
// over and closes it before sending a request frame, so no enrollment request
// is created and no device link key is consumed. The worker itself verifies the
// Gateway's Root CA via its device link key; preflight checks TLS 1.3 + route
// reachability only.
func RunGatewayPreflight(ctx context.Context, host string, httpsPort int) error {
	if httpsPort == 0 {
		httpsPort = constants.Ports.OperatorHttps
	}
	ctx, cancel := context.WithTimeout(ctx, GatewayPreflightTimeout)
	defer cancel()

	bootstrapURL := OperatorBootstrapURL(host, httpsPort)
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		CurvePreferences:   certs.FIPSCurvePreferences(),
		InsecureSkipVerify: true, // #nosec G402 -- preflight probes reachability of /ws/operator/bootstrap without sending credentials; workers enforce pinned Root CA verification
	}
	conn, resp, err := httpclient.WebSocketDialerWithTLS(tlsCfg).DialContext(ctx, bootstrapURL, nil)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return fmt.Errorf("%w: gateway preflight: bootstrap websocket %s: %w", constants.ErrGatewayNotReachable, bootstrapURL, err)
	}
	_ = conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	if err := conn.Close(); err != nil {
		return fmt.Errorf("gateway preflight: close bootstrap websocket: %w", err)
	}
	return nil
}

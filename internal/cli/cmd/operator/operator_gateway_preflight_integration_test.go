// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package operatorcmd

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/operatordeploy"
)

// preflightGateway serves the Operator bootstrap websocket over TLS on a single
// HTTPS port. bootstrapFrames receives, for each bootstrap socket, the number
// of data frames the peer sent before closing it.
type preflightGateway struct {
	httpsPort       int
	bootstrapFrames chan int
}

func startPreflightGateway(t *testing.T) *preflightGateway {
	t.Helper()
	gw := &preflightGateway{bootstrapFrames: make(chan int, 1)}
	var upgrader websocket.Upgrader
	bootstrap := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != constants.APIPaths.AuthOperatorBootstrapWebSocket {
			http.NotFound(w, r)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		frames := 0
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				gw.bootstrapFrames <- frames
				return
			}
			frames++
		}
	}))
	t.Cleanup(bootstrap.Close)
	gw.httpsPort = listenerPort(t, bootstrap.Listener)
	return gw
}

func listenerPort(t *testing.T, l net.Listener) int {
	t.Helper()
	_, port, err := net.SplitHostPort(l.Addr().String())
	require.NoError(t, err)
	n, err := strconv.Atoi(port)
	require.NoError(t, err)
	return n
}

func unusedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", net.JoinHostPort(constants.LocalhostIP, "0"))
	require.NoError(t, err)
	port := listenerPort(t, l)
	require.NoError(t, l.Close())
	return port
}

func TestGatewayPreflightOpensTheBootstrapWebsocketWithoutEnrolling(t *testing.T) {
	gw := startPreflightGateway(t)
	require.NoError(t, operatordeploy.RunGatewayPreflight(context.Background(), constants.LocalhostIP, gw.httpsPort))
	assert.Zero(t, <-gw.bootstrapFrames, "preflight must not send a bootstrap request frame")
}

func TestGatewayPreflightFailsWhenTheBootstrapWebsocketIsUnreachable(t *testing.T) {
	err := operatordeploy.RunGatewayPreflight(context.Background(), constants.LocalhostIP, unusedPort(t))
	require.ErrorIs(t, err, constants.ErrGatewayNotReachable)
	assert.Contains(t, err.Error(), "bootstrap websocket")
}

func TestGatewayPreflightFailsWhenTheHTTPSPortServesNoBootstrapWebsocket(t *testing.T) {
	tlsServer := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(tlsServer.Close)
	err := operatordeploy.RunGatewayPreflight(context.Background(), constants.LocalhostIP, listenerPort(t, tlsServer.Listener))
	require.ErrorIs(t, err, constants.ErrGatewayNotReachable)
	assert.ErrorIs(t, err, websocket.ErrBadHandshake)
}

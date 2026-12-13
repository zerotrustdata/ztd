// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package config

import (
	"net"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestResolveGatewayPort(t *testing.T) {
	// Try to bind to a port to make it unavailable
	ln, err := net.Listen("tcp", net.JoinHostPort(constants.LocalhostIP, "0"))
	require.NoError(t, err)
	defer ln.Close()

	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	takenPort, _ := strconv.Atoi(portStr)

	t.Run("resolves when port is taken", func(t *testing.T) {
		s := ResolveGatewayPort(takenPort)
		assert.NotEqual(t, takenPort, s)
		assert.Greater(t, s, takenPort)
	})

	t.Run("resolves when port is available", func(t *testing.T) {
		s := ResolveGatewayPort(55001)
		assert.GreaterOrEqual(t, s, 55001)
	})
}

// TestLoadGateway_NeverProbesPorts verifies that loading configuration keeps a
// taken port as configured. Free-port resolution belongs to Gateway start
// (ResolveGatewayPort), so config loading opens no socket.
func TestLoadGateway_NeverProbesPorts(t *testing.T) {
	basePort := 56000
	var ln net.Listener
	var err error
	for i := 0; i < 10; i++ {
		ln, err = net.Listen("tcp", net.JoinHostPort(constants.LocalhostIP, strconv.Itoa(basePort+i)))
		if err == nil {
			basePort = basePort + i
			break
		}
	}
	if ln == nil {
		t.Skip("Could not find a port to block for test")
		return
	}
	defer ln.Close()

	cfg, err := LoadGateway(GatewayOptions{
		HTTPSPort:         basePort,
		AllowTestPortZero: false,
	})
	require.NoError(t, err)
	assert.Equal(t, basePort, cfg.Gateway.HTTPSPort)
}

// The embedded Operator's managed llama-server router owns its default port,
// so the Gateway's HTTPS fallback walk never lands on it.
func TestResolveGatewayPort_SkipsManagedLlamaCppPort(t *testing.T) {
	managed := constants.InferenceLlamaCppManagedDefaultPort
	s := ResolveGatewayPort(managed)
	assert.NotEqual(t, managed, s)
}

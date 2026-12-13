// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package certs

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestDeviceLinkTLSConfig_AuthenticatesLiveTLS13HandshakeWithoutCABundle(t *testing.T) {
	trusted := buildTestMLDSAChain(t)
	foreign := buildTestMLDSAChain(t)

	rawKey, _, err := NewDeviceLinkKey(trusted.rootPEM)
	require.NoError(t, err)
	parsedKey, err := ParseDeviceLinkKey(rawKey)
	require.NoError(t, err)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.TLS = &tls.Config{
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: FIPSCurvePreferences(),
		Certificates:     []tls.Certificate{trusted.tlsCert},
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	goodClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: DeviceLinkTLSConfig(parsedKey.RootCAFingerprint, constants.GatewayInternalHostname),
		},
	}
	t.Cleanup(goodClient.CloseIdleConnections)

	resp, err := goodClient.Get(srv.URL)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	_, foreignKey, err := NewDeviceLinkKey(foreign.rootPEM)
	require.NoError(t, err)
	wrongClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: DeviceLinkTLSConfig(foreignKey.RootCAFingerprint, constants.GatewayInternalHostname),
		},
	}
	t.Cleanup(wrongClient.CloseIdleConnections)

	resp, err = wrongClient.Get(srv.URL)
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err)
	assert.ErrorIs(t, err, constants.ErrDeviceLinkKeyCAMismatch)
}

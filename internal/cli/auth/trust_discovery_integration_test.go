// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

// These tests exercise DiscoverLiveTrustBundle against real httptest TLS
// servers. They use network listeners and therefore belong in Tier 2
// (integration), not Tier 1. Pure ValidateTrustBundle tests (no network)
// live in trust_discovery_test.go.

package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/platform"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// serveTrustBundle starts a TLS server returning body. Its Client() trusts
// only that server, standing in for the caller's already-authenticated
// Gateway client.
func serveTrustBundle(t *testing.T, body []byte) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(constants.HeaderContentType, "application/x-pem-file")
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestDiscoverLiveTrustBundle_FetchesAndValidatesBundle(t *testing.T) {
	caKey, caCert := generateTestCAWithKey(t, "discovery-root")
	caPEM := pemEncode("CERTIFICATE", caCert.Raw)
	leafPEM, _ := testutil.GenerateTestSignedCert(t, "discovery-leaf", caCert, caKey)
	bundlePEM := []byte(caPEM + leafPEM)
	server := serveTrustBundle(t, bundlePEM)

	result, err := DiscoverLiveTrustBundle(t.Context(), server.URL, server.Client(), time.Now)

	require.NoError(t, err)
	assert.Equal(t, bundlePEM, result.BundlePEM)
	require.Len(t, result.RootAnchors, 1)
	assert.True(t, result.RootAnchors[0].IsCA)
	assert.Equal(t, "discovery-root", result.PrimaryRoot.Subject.CommonName)
	assert.Equal(t, platform.CertFingerprint(caCert), result.Fingerprint)
}

func TestDiscoverLiveTrustBundle_RequiresAuthenticatedClient(t *testing.T) {
	caKey, caCert := generateTestCAWithKey(t, "untrusted-root")
	leafPEM, _ := testutil.GenerateTestSignedCert(t, "untrusted-leaf", caCert, caKey)
	server := serveTrustBundle(t, []byte(pemEncode("CERTIFICATE", caCert.Raw)+leafPEM))

	t.Run("nil client", func(t *testing.T) {
		_, err := DiscoverLiveTrustBundle(t.Context(), server.URL, nil, time.Now)
		require.ErrorIs(t, err, constants.ErrHTTPRequestCreateFailed)
	})
	t.Run("client that does not trust the Gateway", func(t *testing.T) {
		_, err := DiscoverLiveTrustBundle(t.Context(), server.URL, &http.Client{Timeout: time.Second}, time.Now)
		require.ErrorIs(t, err, constants.ErrHTTPRequestExecuteFailed)
	})
}

func TestDiscoverLiveTrustBundle_NetworkFailureReturnsError(t *testing.T) {
	server := serveTrustBundle(t, []byte("ok"))
	client := server.Client()
	server.Close()

	_, err := DiscoverLiveTrustBundle(t.Context(), server.URL, client, time.Now)
	require.ErrorIs(t, err, constants.ErrHTTPRequestExecuteFailed)
}

func TestDiscoverLiveTrustBundle_NonPEMContentReturnsFetchError(t *testing.T) {
	// certs.FetchTrustBundle rejects non-PEM content before
	// ValidateTrustBundle runs, so this is not ErrSystemTrustInvalidAnchor.
	server := serveTrustBundle(t, []byte("not a certificate bundle"))

	_, err := DiscoverLiveTrustBundle(t.Context(), server.URL, server.Client(), time.Now)
	require.Error(t, err)
	assert.NotErrorIs(t, err, constants.ErrSystemTrustInvalidAnchor)
}

func TestDiscoverLiveTrustBundle_RootOnlyNoLeafReturnsErrSystemTrustNoChainToAnchor(t *testing.T) {
	// A root with no non-root certificate chaining to it is not usable.
	_, caCert := generateTestCAWithKey(t, "lonely-root")
	server := serveTrustBundle(t, []byte(pemEncode("CERTIFICATE", caCert.Raw)))

	_, err := DiscoverLiveTrustBundle(t.Context(), server.URL, server.Client(), time.Now)
	require.ErrorIs(t, err, constants.ErrSystemTrustNoChainToAnchor)
}

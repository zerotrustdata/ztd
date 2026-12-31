// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package inference

import (
	"bytes"
	"context"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/llamacpp"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestStageModelPack_TLSResumableDownloadAndInsecureRedirectRefusal(t *testing.T) {
	ctx := context.Background()
	payload := append(buildSyntheticGGUF("gemma4", 15, "pplx-decider"), bytes.Repeat([]byte("TLS-RANGE-RESUME"), 4096)...)
	manifest, spec := buildTestManifestWithPayload(t, payload)

	var rangeRequests int
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/insecure-redirect/"+spec.Filename {
			http.Redirect(w, r, "http://127.0.0.1:1/downgrade.gguf", http.StatusFound)
			return
		}
		if r.URL.Path != "/"+spec.Filename {
			http.NotFound(w, r)
			return
		}
		rangeHdr := r.Header.Get("Range")
		if rangeHdr != "" {
			rangeRequests++
			rawStart := strings.TrimSuffix(strings.TrimPrefix(rangeHdr, "bytes="), "-")
			start, err := strconv.Atoi(rawStart)
			if err != nil || start < 0 || start >= len(payload) {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(payload)-1, len(payload)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[start:])
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	t.Cleanup(tlsServer.Close)

	roots := x509.NewCertPool()
	roots.AddCert(tlsServer.Certificate())

	// 1. Verify insecure HTTP redirect is refused fail-closed.
	tmpReject := testutil.TempDir(t)
	fileSvcReject, err := fs.NewRuntimeFileService(tmpReject, slog.Default())
	require.NoError(t, err)
	specReject := spec
	specReject.Mirrors = []DownloadMirrorSpec{{Name: "tls-redirect", URL: tlsServer.URL + "/insecure-redirect/" + spec.Filename}}

	_, err = StageModelPack(ctx, fileSvcReject, manifest, StageModelPackOptions{
		Artifacts: []ModelArtifactSpec{specReject},
		RootCAs:   roots,
	})
	require.ErrorIs(t, err, constants.ErrModelStageInsecureRedirect)

	// 2. Verify real TLS HTTP Range resume + atomic promotion + llamacpp.ResolveModel compatibility.
	tmpOK := testutil.TempDir(t)
	fileSvcOK, err := fs.NewRuntimeFileService(tmpOK, slog.Default())
	require.NoError(t, err)

	split := len(payload) / 4
	require.NoError(t, fileSvcOK.WriteFile(ctx, localModelPartRelPath(spec), payload[:split], constants.PermFilePublic))

	specOK := spec
	specOK.Mirrors = []DownloadMirrorSpec{{Name: "tls-local", URL: tlsServer.URL + "/" + spec.Filename}}

	results, err := StageModelPack(ctx, fileSvcOK, manifest, StageModelPackOptions{
		Artifacts: []ModelArtifactSpec{specOK},
		RootCAs:   roots,
	})
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, 1, rangeRequests)
	assert.Equal(t, int64(split), results[0].ResumedBytes)

	// Verify llamacpp.ResolveModel discovers the staged model directly from .ztd/models/.
	resolved, err := llamacpp.ResolveModel(fileSvcOK.Resolve(constants.LocalModelsDirname), spec.ID)
	require.NoError(t, err)
	assert.Equal(t, spec.ID, resolved.ID)
	assert.Len(t, resolved.Shards, 1)
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestAppsHandler_ServesInstalledAppWithStrictHeaders(t *testing.T) {
	t.Parallel()
	logger := testutil.NewTestLogger()
	fileSvc, err := fs.NewRuntimeFileService(testutil.TempDir(t), logger)
	require.NoError(t, err)
	require.NoError(t, fileSvc.CreateRuntimeTree(t.Context()))

	require.NoError(t, fileSvc.WriteFile(t.Context(), filepath.Join(constants.UIAppsDirname, "paper-co", "index.html"), []byte("<h1>Paper Co</h1>"), constants.PermFilePublic))
	require.NoError(t, fileSvc.WriteFile(t.Context(), filepath.Join(constants.UIAppsDirname, "paper-co", "app.js"), []byte("console.log('ok');"), constants.PermFilePublic))
	require.NoError(t, fileSvc.WriteFile(t.Context(), filepath.Join(constants.UIAppsDirname, "paper-co", ".secret"), []byte("nope"), constants.PermFilePrivate))

	h := newAppsHandler(fileSvc, logger)

	// Listing /apps/
	listRR := httptest.NewRecorder()
	h.ServeHTTP(listRR, httptest.NewRequest(http.MethodGet, "/apps/", nil))
	require.Equal(t, http.StatusOK, listRR.Code)
	var listResp uiAppsListResponse
	require.NoError(t, json.Unmarshal(listRR.Body.Bytes(), &listResp))
	require.Len(t, listResp.Apps, 1)
	assert.Equal(t, "paper-co", listResp.Apps[0].Name)
	assert.Equal(t, "/apps/paper-co/", listResp.Apps[0].URL)

	// Redirect /apps/paper-co -> /apps/paper-co/
	redirRR := httptest.NewRecorder()
	h.ServeHTTP(redirRR, httptest.NewRequest(http.MethodGet, "/apps/paper-co", nil))
	assert.Equal(t, http.StatusMovedPermanently, redirRR.Code)
	assert.Equal(t, "/apps/paper-co/", redirRR.Header().Get("Location"))

	// Serve index.html with strict CSP
	idxRR := httptest.NewRecorder()
	h.ServeHTTP(idxRR, httptest.NewRequest(http.MethodGet, "/apps/paper-co/", nil))
	assert.Equal(t, http.StatusOK, idxRR.Code)
	assert.Contains(t, idxRR.Header().Get("Content-Type"), "text/html")
	assert.Contains(t, idxRR.Header().Get("Content-Security-Policy"), "script-src 'self'")
	assert.Equal(t, "DENY", idxRR.Header().Get("X-Frame-Options"))
	assert.Equal(t, "<h1>Paper Co</h1>", idxRR.Body.String())

	// Serve JS asset
	jsRR := httptest.NewRecorder()
	h.ServeHTTP(jsRR, httptest.NewRequest(http.MethodGet, "/apps/paper-co/app.js", nil))
	assert.Equal(t, http.StatusOK, jsRR.Code)
	assert.Contains(t, jsRR.Header().Get("Content-Type"), "text/javascript")

	// Reject dotfiles, path traversal, disallowed extensions, and symlinks
	for _, bad := range []string{
		"/apps/paper-co/.secret",
		"/apps/paper-co/../../secrets/vault_key",
		"/apps/paper-co/evil.sh",
		"/apps/INVALID_NAME/",
	} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, bad, nil))
		assert.Equal(t, http.StatusNotFound, rr.Code, bad)
	}

	// Symlink escape attempt rejected
	linkTarget := filepath.Join(fileSvc.Resolve(constants.UIAppsDirname), "paper-co", "link.txt")
	if err := os.Symlink("/etc/hosts", linkTarget); err == nil {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/apps/paper-co/link.txt", nil))
		assert.Equal(t, http.StatusNotFound, rr.Code)
	}
}

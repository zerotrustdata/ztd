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
	require.NoError(t, fileSvc.WriteFile(t.Context(), filepath.Join(constants.UIAppsDirname, "paper-co", "logo.svg"), []byte("<svg></svg>"), constants.PermFilePublic))
	require.NoError(t, fileSvc.WriteFile(t.Context(), filepath.Join(constants.UIAppsDirname, "paper-co", ".secret"), []byte("nope"), constants.PermFilePrivate))

	h := newAppsHandler(fileSvc, logger)

	// Listing /apps/
	listRR := httptest.NewRecorder()
	h.ServeHTTP(listRR, httptest.NewRequest(http.MethodGet, "/apps/", nil))
	require.Equal(t, http.StatusOK, listRR.Code)
	assert.Equal(t, constants.HeaderValueDeny, listRR.Header().Get(constants.HeaderXFrameOptions))
	var listResp uiAppsListResponse
	require.NoError(t, json.Unmarshal(listRR.Body.Bytes(), &listResp))
	require.Len(t, listResp.Apps, 1)
	assert.Equal(t, "paper-co", listResp.Apps[0].Name)
	assert.Equal(t, "/apps/paper-co/", listResp.Apps[0].URL)

	// Redirect /apps/paper-co -> /apps/paper-co/ (302 Found for existing app only)
	redirRR := httptest.NewRecorder()
	h.ServeHTTP(redirRR, httptest.NewRequest(http.MethodGet, "/apps/paper-co", nil))
	assert.Equal(t, http.StatusFound, redirRR.Code)
	assert.Equal(t, "/apps/paper-co/", redirRR.Header().Get("Location"))

	// Missing slug returns 404 (not a redirect)
	missingRedirRR := httptest.NewRecorder()
	h.ServeHTTP(missingRedirRR, httptest.NewRequest(http.MethodGet, "/apps/does-not-exist", nil))
	assert.Equal(t, http.StatusNotFound, missingRedirRR.Code)

	// Serve index.html with strict CSP (no unsafe-inline styles) and Permissions-Policy
	idxRR := httptest.NewRecorder()
	h.ServeHTTP(idxRR, httptest.NewRequest(http.MethodGet, "/apps/paper-co/", nil))
	assert.Equal(t, http.StatusOK, idxRR.Code)
	assert.Contains(t, idxRR.Header().Get(constants.HeaderContentType), "text/html")
	assert.Contains(t, idxRR.Header().Get(constants.HeaderContentSecurityPolicy), "script-src 'self'")
	assert.NotContains(t, idxRR.Header().Get(constants.HeaderContentSecurityPolicy), "'unsafe-inline'")
	assert.Equal(t, constants.HeaderValueDeny, idxRR.Header().Get(constants.HeaderXFrameOptions))
	assert.NotEmpty(t, idxRR.Header().Get("Permissions-Policy"))
	assert.Equal(t, "same-origin", idxRR.Header().Get("Cross-Origin-Resource-Policy"))
	assert.Equal(t, "<h1>Paper Co</h1>", idxRR.Body.String())

	// Serve SVG with sandboxed CSP so direct navigation cannot execute scripts
	svgRR := httptest.NewRecorder()
	h.ServeHTTP(svgRR, httptest.NewRequest(http.MethodGet, "/apps/paper-co/logo.svg", nil))
	assert.Equal(t, http.StatusOK, svgRR.Code)
	assert.Equal(t, "image/svg+xml", svgRR.Header().Get(constants.HeaderContentType))
	assert.Contains(t, svgRR.Header().Get(constants.HeaderContentSecurityPolicy), "sandbox")

	// Serve JS asset
	jsRR := httptest.NewRecorder()
	h.ServeHTTP(jsRR, httptest.NewRequest(http.MethodGet, "/apps/paper-co/app.js", nil))
	assert.Equal(t, http.StatusOK, jsRR.Code)
	assert.Contains(t, jsRR.Header().Get(constants.HeaderContentType), "text/javascript")

	// Reject dotfiles, raw path traversal (including clamping attempts), disallowed extensions
	for _, bad := range []string{
		"/apps/paper-co/.secret",
		"/apps/paper-co/../../index.html",
		"/apps/paper-co/.hidden/../index.html",
		"/apps/paper-co/../../secrets/vault_key",
		"/apps/paper-co/evil.sh",
		"/apps/INVALID_NAME/",
	} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, bad, nil))
		assert.Equal(t, http.StatusNotFound, rr.Code, bad)
	}

	// Direct leaf symlink AND intermediate-directory symlink escapes fail closed via os.Root
	outsideDir := testutil.TempDir(t)
	outsideFile := filepath.Join(outsideDir, "leak.json")
	require.NoError(t, os.WriteFile(outsideFile, []byte(`{"secret":true}`), constants.PermFilePrivate))

	leafLink := filepath.Join(fileSvc.Resolve(constants.UIAppsDirname), "paper-co", "link.json")
	testutil.Symlink(t, outsideFile, leafLink)
	leafRR := httptest.NewRecorder()
	h.ServeHTTP(leafRR, httptest.NewRequest(http.MethodGet, "/apps/paper-co/link.json", nil))
	assert.Equal(t, http.StatusNotFound, leafRR.Code)

	subDirLink := filepath.Join(fileSvc.Resolve(constants.UIAppsDirname), "paper-co", "sub")
	testutil.Symlink(t, outsideDir, subDirLink)
	subRR := httptest.NewRecorder()
	h.ServeHTTP(subRR, httptest.NewRequest(http.MethodGet, "/apps/paper-co/sub/leak.json", nil))
	assert.Equal(t, http.StatusNotFound, subRR.Code)

	appRootLink := filepath.Join(fileSvc.Resolve(constants.UIAppsDirname), "evil-app")
	testutil.Symlink(t, outsideDir, appRootLink)
	appRR := httptest.NewRecorder()
	h.ServeHTTP(appRR, httptest.NewRequest(http.MethodGet, "/apps/evil-app/leak.json", nil))
	assert.Equal(t, http.StatusNotFound, appRR.Code)
}

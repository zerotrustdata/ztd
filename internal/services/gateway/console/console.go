// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package console

import (
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// staticFS holds the production build of the console SPA. The source lives in
// web/console/ at the repository root; `make console-embed` copies its dist/ here.
//
//go:embed static
var staticFS embed.FS

// contentSecurityPolicy confines the console to its own origin. The console
// runs passkey ceremonies, so it loads no third-party script, style, or frame
// and cannot be framed. React style props are applied through the CSSOM and
// are not subject to style-src.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// Handler returns the HTTP handler serving the embedded Console SPA.
//
// @Summary		Console SPA
// @Description	Serves the ztd Console: passkey authentication, approvals, Operator inventory, binding, deploy, and stop, and the native API reference.
// @Tags			public
// @Accept			html
// @Produce		html
// @Success		200	{string}	string	"Returns the index.html SPA"
// @Router			/console/ [get]
func Handler() (http.Handler, error) {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, fmt.Errorf("console: sub static FS: %w", err)
	}
	files := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w, r.URL.Path)
		files.ServeHTTP(w, r)
	}), nil
}

// ClientJSHandler serves the standalone ztd browser SDK ES module at
// /.well-known/ztd/client.js. It is compiled from web/console/src/sdk/client.ts
// alongside the Console SPA so user- and model-built UIs can import audited
// WebAuthn, L3 approval, SSE, and audit helpers directly from the Gateway.
//
// @Summary		Standalone ztd browser SDK
// @Description	Serves the embedded ES module browser SDK for same-origin and connected UI apps (WebAuthn, L3 approvals, SSE, and audit helpers).
// @Tags			public
// @Produce		text/javascript
// @Success		200	{string}	string	"ES module JavaScript source"
// @Failure		405	{string}	string	"Method Not Allowed"
// @Router			/.well-known/ztd/client.js [get]
func ClientJSHandler() (http.Handler, error) {
	data, err := fs.ReadFile(staticFS, "static/ztd-client.js")
	if err != nil {
		return nil, fmt.Errorf("console: read embedded ztd-client.js: %w", err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/javascript; charset=utf-8")
		h.Set(constants.HeaderXContentTypeOptions, constants.HeaderValueNoSniff)
		h.Set(constants.HeaderCacheControl, constants.HeaderValueNoCache)
		h.Set("Referrer-Policy", "no-referrer")
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write(data)
	}), nil
}

func setSecurityHeaders(w http.ResponseWriter, path string) {
	h := w.Header()
	h.Set(constants.HeaderContentSecurityPolicy, contentSecurityPolicy)
	h.Set("Referrer-Policy", "no-referrer")
	h.Set(constants.HeaderXContentTypeOptions, constants.HeaderValueNoSniff)
	h.Set(constants.HeaderXFrameOptions, constants.HeaderValueDeny)
	h.Set("Permissions-Policy", "camera=(), geolocation=(), microphone=(), payment=(), usb=()")
	if strings.HasPrefix(path, "/assets/") {
		// Vite content-hashes asset filenames, so they never change in place.
		h.Set(constants.HeaderCacheControl, "public, max-age=31536000, immutable")
	} else {
		h.Set(constants.HeaderCacheControl, constants.HeaderValueNoCache)
	}
}

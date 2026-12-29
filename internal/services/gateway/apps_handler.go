// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/logging"
)

const (
	appsContentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; " +
		"img-src 'self' data:; connect-src 'self' http://127.0.0.1:* http://localhost:*; " +
		"font-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

	appsSVGContentSecurityPolicy = "default-src 'none'; style-src 'unsafe-inline'; sandbox"

	appsPermissionsPolicy = "camera=(), geolocation=(), microphone=(), payment=(), usb=()"

	maxAppsHandlerAssetBytes = 10 * 1024 * 1024 // 10 MiB per static asset
)

var appSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

var allowedAppAssetTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".mjs":  "text/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".json": "application/json; charset=utf-8",
	".svg":  "image/svg+xml",
	".png":  "image/png",
	".ico":  "image/x-icon",
	".webp": "image/webp",
	".txt":  "text/plain; charset=utf-8",
}

type uiAppEntry struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type uiAppsListResponse struct {
	Apps []uiAppEntry `json:"apps"`
}

// IsValidUIAppSlug reports whether slug is a valid same-origin UI app name.
func IsValidUIAppSlug(slug string) bool {
	return appSlugPattern.MatchString(slug)
}

// IsAllowedUIAppAsset reports whether relAsset is a safe, allowlisted static
// asset path relative to a UI app root directory.
func IsAllowedUIAppAsset(relAsset string) bool {
	_, _, ok := validateAppAssetPath(relAsset)
	return ok
}

// newAppsHandler serves installed same-origin UI apps under /apps/<name>/ from
// .ztd/ui-apps/<name>/ with strict CSP and confined static asset reading.
//
// @Summary		Serve same-origin UI app asset
// @Description	Serves an allowlisted static asset from an installed same-origin UI app under .ztd/ui-apps/{name}/ with strict CSP headers.
// @Tags			public
// @Produce		html
// @Param			name	path		string	true	"Installed UI app slug"
// @Param			asset	path		string	true	"Relative static asset path (defaults to index.html)"
// @Success		200		{file}		file
// @Failure		404		{string}	string	"Not Found"
// @Failure		405		{string}	string	"Method Not Allowed"
// @Router			/apps/{name}/{asset} [get]
func newAppsHandler(fileSvc fs.RuntimeFileService, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if fileSvc == nil {
			http.NotFound(w, r)
			return
		}

		trimmed := strings.TrimPrefix(r.URL.Path, constants.APIPaths.AppsPrefix)
		if trimmed == "" {
			serveAppsIndex(w, r, fileSvc, logger)
			return
		}

		// Require trailing slash for installed app roots (/apps/paper-co -> /apps/paper-co/)
		// so relative asset links inside index.html resolve inside the app.
		if !strings.Contains(trimmed, "/") {
			if !IsValidUIAppSlug(trimmed) {
				http.NotFound(w, r)
				return
			}
			matched, ok := findInstalledUIApp(r, fileSvc, trimmed)
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Location", constants.APIPaths.AppsPrefix+matched+"/")
			w.Header().Set(constants.HeaderCacheControl, constants.HeaderValueNoCache)
			w.WriteHeader(http.StatusFound)
			return
		}

		slug, relAsset, _ := strings.Cut(trimmed, "/")
		if !IsValidUIAppSlug(slug) {
			http.NotFound(w, r)
			return
		}
		if relAsset == "" || strings.HasSuffix(relAsset, "/") {
			relAsset += "index.html"
		}

		cleanRel, contentType, ok := validateAppAssetPath(relAsset)
		if !ok {
			http.NotFound(w, r)
			return
		}

		appRootRel := filepath.Join(constants.UIAppsDirname, slug)
		data, err := fileSvc.ReadConfinedFile(r.Context(), appRootRel, filepath.FromSlash(cleanRel), maxAppsHandlerAssetBytes)
		if err != nil {
			if !errors.Is(err, constants.ErrNotFound) && logger != nil {
				logger.Warn("apps handler: failed reading asset", slog.String("slug", slug), logging.ErrorKind(err))
			}
			http.NotFound(w, r)
			return
		}

		csp := appsContentSecurityPolicy
		if strings.EqualFold(path.Ext(cleanRel), ".svg") {
			csp = appsSVGContentSecurityPolicy
		}

		h := w.Header()
		h.Set(constants.HeaderContentType, contentType)
		h.Set(constants.HeaderContentSecurityPolicy, csp)
		h.Set("Permissions-Policy", appsPermissionsPolicy)
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set(constants.HeaderXContentTypeOptions, constants.HeaderValueNoSniff)
		h.Set(constants.HeaderXFrameOptions, constants.HeaderValueDeny)
		h.Set(constants.HeaderCacheControl, constants.HeaderValueNoCache)
		h.Set("Content-Length", strconv.Itoa(len(data)))
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		//nolint:gosec // G705: data is read via os.OpenRoot-confined static allowlist with strict CSP and X-Content-Type-Options: nosniff.
		_, _ = w.Write(data)
	})
}

func findInstalledUIApp(r *http.Request, fileSvc fs.RuntimeFileService, slug string) (string, bool) {
	entries, err := fileSvc.ReadDir(r.Context(), constants.UIAppsDirname)
	if err != nil {
		return "", false
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() != slug {
			continue
		}
		if _, err := fileSvc.ReadConfinedFile(r.Context(), filepath.Join(constants.UIAppsDirname, entry.Name()), "index.html", maxAppsHandlerAssetBytes); err == nil {
			return entry.Name(), true
		}
		return "", false
	}
	return "", false
}

func validateAppAssetPath(relAsset string) (string, string, bool) {
	if relAsset == "" || strings.ContainsAny(relAsset, "\\\x00") {
		return "", "", false
	}
	if strings.HasPrefix(relAsset, "/") {
		return "", "", false
	}
	// Validate raw segments BEFORE path.Clean so traversal sequences like
	// "../../index.html" or ".secret/../index.html" fail closed instead of
	// being silently clamped to "/index.html".
	rawSegments := strings.Split(relAsset, "/")
	for _, seg := range rawSegments {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", "", false
		}
	}
	cleaned := strings.Join(rawSegments, "/")
	ext := strings.ToLower(path.Ext(cleaned))
	contentType, allowed := allowedAppAssetTypes[ext]
	if !allowed {
		return "", "", false
	}
	return cleaned, contentType, true
}

// serveAppsIndex lists installed same-origin UI apps under .ztd/ui-apps/.
//
// @Summary		List installed same-origin UI apps
// @Description	Returns the sorted inventory of installed same-origin UI apps served under /apps/{name}/.
// @Tags			public
// @Produce		json
// @Success		200	{object}	object
// @Failure		500	{string}	string	"Internal Server Error"
// @Router			/apps/ [get]
func serveAppsIndex(w http.ResponseWriter, r *http.Request, fileSvc fs.RuntimeFileService, logger *slog.Logger) {
	entries, err := fileSvc.ReadDir(r.Context(), constants.UIAppsDirname)
	if err != nil && !errors.Is(err, constants.ErrNotFound) {
		if logger != nil {
			logger.Warn("apps handler: failed reading ui-apps directory", logging.ErrorKind(err))
		}
		http.Error(w, constants.ErrInternal.Error(), http.StatusInternalServerError)
		return
	}
	apps := make([]uiAppEntry, 0)
	for _, entry := range entries {
		if !entry.IsDir() || !IsValidUIAppSlug(entry.Name()) {
			continue
		}
		if _, err := fileSvc.ReadConfinedFile(r.Context(), filepath.Join(constants.UIAppsDirname, entry.Name()), "index.html", maxAppsHandlerAssetBytes); err == nil {
			apps = append(apps, uiAppEntry{
				Name: entry.Name(),
				URL:  constants.APIPaths.AppsPrefix + entry.Name() + "/",
			})
		}
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].Name < apps[j].Name })
	payload, err := json.Marshal(uiAppsListResponse{Apps: apps})
	if err != nil {
		http.Error(w, constants.ErrInternal.Error(), http.StatusInternalServerError)
		return
	}
	payload = append(payload, '\n')
	h := w.Header()
	h.Set(constants.HeaderContentType, "application/json; charset=utf-8")
	h.Set("Permissions-Policy", appsPermissionsPolicy)
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set(constants.HeaderXContentTypeOptions, constants.HeaderValueNoSniff)
	h.Set(constants.HeaderXFrameOptions, constants.HeaderValueDeny)
	h.Set(constants.HeaderCacheControl, constants.HeaderValueNoCache)
	h.Set("Content-Length", strconv.Itoa(len(payload)))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(payload)
}

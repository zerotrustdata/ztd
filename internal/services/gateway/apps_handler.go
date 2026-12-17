// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

const appsContentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; connect-src 'self' http://127.0.0.1:* http://localhost:*; " +
	"font-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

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
	_, _, ok := validateAppAssetPath("app", relAsset)
	return ok
}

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
			serveAppsIndex(w, r, fileSvc)
			return
		}

		// Require trailing slash for app roots (/apps/paper-co -> /apps/paper-co/)
		// so relative asset links inside index.html resolve inside the app.
		if !strings.Contains(trimmed, "/") {
			if !IsValidUIAppSlug(trimmed) {
				http.NotFound(w, r)
				return
			}
			http.Redirect(w, r, constants.APIPaths.AppsPrefix+trimmed+"/", http.StatusMovedPermanently)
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

		assetPath, contentType, ok := validateAppAssetPath(slug, relAsset)
		if !ok {
			http.NotFound(w, r)
			return
		}

		info, err := fileSvc.Lstat(r.Context(), assetPath)
		if err != nil || info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			http.NotFound(w, r)
			return
		}

		data, err := fileSvc.ReadFile(r.Context(), assetPath)
		if err != nil {
			if !errors.Is(err, constants.ErrNotFound) && logger != nil {
				logger.Warn("apps handler: failed reading asset", "path", assetPath, "error", err)
			}
			http.NotFound(w, r)
			return
		}

		h := w.Header()
		h.Set("Content-Type", contentType)
		h.Set(constants.HeaderContentSecurityPolicy, appsContentSecurityPolicy)
		h.Set("Referrer-Policy", "no-referrer")
		h.Set(constants.HeaderXContentTypeOptions, constants.HeaderValueNoSniff)
		h.Set(constants.HeaderXFrameOptions, constants.HeaderValueDeny)
		h.Set(constants.HeaderCacheControl, constants.HeaderValueNoCache)
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write(data)
	})
}

func validateAppAssetPath(slug, relAsset string) (string, string, bool) {
	if strings.ContainsAny(relAsset, "\\\x00") {
		return "", "", false
	}
	cleaned := path.Clean("/" + relAsset)
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "..") {
		return "", "", false
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", "", false
		}
	}
	ext := strings.ToLower(path.Ext(cleaned))
	contentType, allowed := allowedAppAssetTypes[ext]
	if !allowed {
		return "", "", false
	}
	return filepath.Join(constants.UIAppsDirname, slug, filepath.FromSlash(cleaned)), contentType, true
}

func serveAppsIndex(w http.ResponseWriter, r *http.Request, fileSvc fs.RuntimeFileService) {
	entries, err := fileSvc.ReadDir(r.Context(), constants.UIAppsDirname)
	apps := make([]uiAppEntry, 0)
	if err == nil {
		for _, entry := range entries {
			if !entry.IsDir() || !IsValidUIAppSlug(entry.Name()) {
				continue
			}
			indexPath := filepath.Join(constants.UIAppsDirname, entry.Name(), "index.html")
			if ok, _ := fileSvc.FileExists(r.Context(), indexPath); ok {
				apps = append(apps, uiAppEntry{
					Name: entry.Name(),
					URL:  constants.APIPaths.AppsPrefix + entry.Name() + "/",
				})
			}
		}
		sort.Slice(apps, func(i, j int) bool { return apps[i].Name < apps[j].Name })
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set(constants.HeaderXContentTypeOptions, constants.HeaderValueNoSniff)
	w.Header().Set(constants.HeaderCacheControl, constants.HeaderValueNoCache)
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_ = json.NewEncoder(w).Encode(uiAppsListResponse{Apps: apps})
}

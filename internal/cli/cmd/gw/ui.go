// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gw

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/constants"
	runtimefs "github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/gateway"
)

const (
	defaultUIAppName   = "my-app"
	maxUIAppFileBytes  = 10 * 1024 * 1024 // 10 MiB per static asset
	maxUIAppTotalBytes = 50 * 1024 * 1024 // 50 MiB per installed UI app
	maxUIAppFileCount  = 500
)

type installedUIApp struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type installedUIAppsResponse struct {
	Apps []installedUIApp `json:"apps"`
}

func uiCmd() *cobra.Command {
	return uiCmdWithDeps(shared.NewFileSvc)
}

func uiCmdWithDeps(fileSvcFactory func(string, *slog.Logger) (runtimefs.RuntimeFileService, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ui",
		Short: "Manage same-origin web UI apps served by the Gateway",
		Long: `Manage zero-friction, same-origin web UI apps served directly by the ztd
Gateway under /apps/<name>/ using the embedded browser SDK at /.well-known/ztd/client.js.

Because apps are served from the same HTTPS origin as the Gateway, WebAuthn
passkey sign-in, L3 Notary approvals, HttpOnly session cookies, and live SSE
streams work immediately with zero CORS or proxy setup.`,
	}

	cmd.AddCommand(
		uiPromptCmd(),
		uiInstallCmd(fileSvcFactory),
		uiListCmd(fileSvcFactory),
		uiRemoveCmd(fileSvcFactory),
	)
	return cmd
}

func defaultGatewayBaseURL() string {
	return fmt.Sprintf("https://localhost:%d", constants.Ports.OperatorHttps)
}

func uiPromptCmd() *cobra.Command {
	var gatewayURL string
	var backendHint string

	cmd := &cobra.Command{
		Use:   "prompt [app-name]",
		Short: "Print a copy-paste prompt for an AI model to build a ztd-connected UI",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			appName := defaultUIAppName
			if len(args) == 1 {
				appName = strings.TrimSpace(args[0])
			}
			if !gateway.IsValidUIAppSlug(appName) {
				return fmt.Errorf("%w: invalid app name %q (use lowercase letters, digits, hyphens; 1-64 chars)", constants.ErrValidationFailed, appName)
			}
			baseURL := strings.TrimRight(strings.TrimSpace(gatewayURL), "/")
			if baseURL == "" {
				baseURL = defaultGatewayBaseURL()
			}
			appURL := baseURL + constants.APIPaths.AppsPrefix + appName + "/"
			sdkPath := constants.APIPaths.WellKnownClientJS

			var b strings.Builder
			fmt.Fprintf(&b, "Build a ztd-connected browser UI app named %q.\n\n", appName)
			fmt.Fprintf(&b, "Hosting & Output:\n")
			fmt.Fprintf(&b, "- Write static files (index.html, styles.css, app.js) into a local workspace folder (e.g. ./%s/),\n", appName)
			fmt.Fprintf(&b, "  then install into the Gateway runtime with: ./ztd gw ui install %s ./%s\n", appName, appName)
			fmt.Fprintf(&b, "  (never edit .ztd/ directly; the Gateway serves installed apps from .ztd/ui-apps/%s/).\n", appName)
			fmt.Fprintf(&b, "- The ztd Gateway serves this app same-origin at: %s\n", appURL)
			fmt.Fprintf(&b, "- No bundler or npm install is required; plain ES modules work directly.\n\n")

			fmt.Fprintf(&b, "Embedded ztd Browser SDK (already served by the Gateway at %s):\n", sdkPath)
			fmt.Fprintf(&b, "  import { createZtdClient, operatorStatusAt } from %q;\n", sdkPath)
			fmt.Fprintf(&b, "  const ztd = createZtdClient(); // same-origin: passkey cookies + SSE work automatically\n\n")

			fmt.Fprintf(&b, "SDK Methods:\n")
			fmt.Fprintf(&b, "- await ztd.health()                     -> Gateway health, version, posture\n")
			fmt.Fprintf(&b, "- await ztd.bootstrapStatus()            -> { bootstrapped, version }\n")
			fmt.Fprintf(&b, "- await ztd.me()                         -> authenticated User or null\n")
			fmt.Fprintf(&b, "- await ztd.session()                    -> active WebSession or null\n")
			fmt.Fprintf(&b, "- await ztd.registerBootstrap(name)      -> first-user WebAuthn passkey bootstrap (when !bootstrapped)\n")
			fmt.Fprintf(&b, "- await ztd.signIn(userId)               -> WebAuthn passkey sign-in\n")
			fmt.Fprintf(&b, "- await ztd.enroll(token)                -> CLI-initiated WebAuthn passkey enrollment\n")
			fmt.Fprintf(&b, "- await ztd.logout()                     -> end browser session\n")
			fmt.Fprintf(&b, "- ztd.onUnauthorized(fn)                 -> subscribe to 401 session expiry events (returns unsubscribe)\n")
			fmt.Fprintf(&b, "- await ztd.approvals()                  -> pending L3 Notary approvals ([{ transaction_hash, tool_name, ... }])\n")
			fmt.Fprintf(&b, "- await ztd.approve(txHash, onSigned)    -> WebAuthn passkey L3 approval -> { ok, status, message } (check outcome.ok)\n")
			fmt.Fprintf(&b, "- await ztd.deny(txHash)                 -> deny pending L3 approval\n")
			fmt.Fprintf(&b, "- await ztd.operators()                  -> live Operator fleet inventory\n")
			fmt.Fprintf(&b, "- await ztd.bindOperators(ids)           -> bind Operator IDs to session\n")
			fmt.Fprintf(&b, "- await ztd.unbindOperators(ids)         -> unbind Operator IDs from session\n")
			fmt.Fprintf(&b, "- await ztd.auditSummary()               -> audit summary counts\n")
			fmt.Fprintf(&b, "- await ztd.auditEvents({ limit: 25 })   -> recent signed governance events\n")
			fmt.Fprintf(&b, "- await ztd.auditConsensusVotes(txId)    -> L2 consensus votes for one transaction\n")
			fmt.Fprintf(&b, "- await ztd.auditVerify()                -> live cryptographic audit chain check\n")
			fmt.Fprintf(&b, "- ztd.stream(onEvent, onState)           -> live Server-Sent Events subscription (call .stop() to close)\n\n")

			fmt.Fprintf(&b, "Security & CSP Rules (enforced by Gateway on %s):\n", constants.APIPaths.AppsPrefix)
			fmt.Fprintf(&b, "- No inline <script>, inline <style>, or inline event handlers (onclick=...). Load external ./styles.css and <script type=\"module\" src=\"./app.js\"></script>.\n")
			fmt.Fprintf(&b, "- Escape or use textContent for all API/SSE values (never interpolate untrusted data into innerHTML).\n")
			fmt.Fprintf(&b, "- Allowed asset extensions: .html, .js, .mjs, .css, .json, .svg, .png, .ico, .webp, .txt.\n")
			fmt.Fprintf(&b, "- Do not store secrets in localStorage; the Gateway manages HttpOnly session cookies.\n")
			if strings.TrimSpace(backendHint) != "" {
				fmt.Fprintf(&b, "- Local app backend API available at: %s (Gateway CSP connect-src permits 'self' and http://127.0.0.1:* / http://localhost:*)\n", strings.TrimSpace(backendHint))
			}

			_, err := fmt.Fprint(cmd.OutOrStdout(), b.String())
			return err
		},
	}

	cmd.Flags().StringVar(&gatewayURL, "gateway-url", "", "Gateway base URL to include in the prompt (default: https://localhost:<port>)")
	cmd.Flags().StringVar(&backendHint, "backend-url", "", "Optional local app API URL to mention in the prompt (e.g. http://127.0.0.1:9100)")
	return cmd
}

func uiInstallCmd(fileSvcFactory func(string, *slog.Logger) (runtimefs.RuntimeFileService, error)) *cobra.Command {
	var gatewayURL string

	cmd := &cobra.Command{
		Use:   "install <app-name> <source-dir>",
		Short: "Install a static web UI directory into .ztd/ui-apps/<app-name>/",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			slug := strings.TrimSpace(args[0])
			srcDir := strings.TrimSpace(args[1])
			if !gateway.IsValidUIAppSlug(slug) {
				return fmt.Errorf("%w: invalid app name %q (use lowercase letters, digits, hyphens; 1-64 chars)", constants.ErrValidationFailed, slug)
			}

			fileSvc, err := fileSvcFactory("", slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}

			staged, err := readUIAppSourceDir(srcDir)
			if err != nil {
				return err
			}

			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			if err := installUIAppAtomically(ctx, fileSvc, slug, staged); err != nil {
				return err
			}

			baseURL := strings.TrimRight(strings.TrimSpace(gatewayURL), "/")
			if baseURL == "" {
				baseURL = defaultGatewayBaseURL()
			}
			cmd.Printf("Installed UI app %q (%d files)\n", slug, len(staged))
			cmd.Printf("URL: %s%s%s/\n", baseURL, constants.APIPaths.AppsPrefix, slug)
			return nil
		},
	}

	cmd.Flags().StringVar(&gatewayURL, "gateway-url", "", "Gateway base URL to display in output (default: https://localhost:<port>)")
	return cmd
}

func installUIAppAtomically(ctx context.Context, fileSvc runtimefs.RuntimeFileService, slug string, staged map[string][]byte) error {
	if err := fileSvc.MkdirAll(ctx, constants.UIAppsDirname, constants.PermDirPrivate); err != nil {
		return fmt.Errorf("failed to create UI apps root: %w", err)
	}
	stageDir, err := fileSvc.MkdirTemp(ctx, "ui-install-*")
	if err != nil {
		return fmt.Errorf("failed to create staging directory for %q: %w", slug, err)
	}
	stageCleanup := true
	defer func() {
		if stageCleanup {
			_ = fileSvc.RemoveAll(context.Background(), stageDir)
		}
	}()

	relPaths := make([]string, 0, len(staged))
	for rel := range staged {
		relPaths = append(relPaths, rel)
	}
	sort.Strings(relPaths)
	for _, rel := range relPaths {
		dstRel := filepath.Join(stageDir, filepath.FromSlash(rel))
		if err := fileSvc.WriteFile(ctx, dstRel, staged[rel], constants.PermFilePrivate); err != nil {
			return fmt.Errorf("failed to stage UI asset %q: %w", rel, err)
		}
	}

	appRoot := filepath.Join(constants.UIAppsDirname, slug)
	existed, err := fileSvc.FileExists(ctx, appRoot)
	if err != nil {
		return fmt.Errorf("failed to check existing UI app %q: %w", slug, err)
	}

	var backupDir string
	if existed {
		backupParent, err := fileSvc.MkdirTemp(ctx, "ui-backup-*")
		if err != nil {
			return fmt.Errorf("failed to create backup directory for %q: %w", slug, err)
		}
		defer func() { _ = fileSvc.RemoveAll(context.Background(), backupParent) }()
		backupDir = filepath.Join(backupParent, slug)
		if err := fileSvc.Rename(ctx, appRoot, backupDir); err != nil {
			return fmt.Errorf("failed to archive existing UI app %q: %w", slug, err)
		}
	}

	if err := fileSvc.Rename(ctx, stageDir, appRoot); err != nil {
		if backupDir != "" {
			_ = fileSvc.Rename(context.Background(), backupDir, appRoot)
		}
		return fmt.Errorf("failed to install UI app %q: %w", slug, err)
	}
	stageCleanup = false
	return nil
}

func readUIAppSourceDir(srcDir string) (map[string][]byte, error) {
	info, err := os.Lstat(srcDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: source directory %q: %w", constants.ErrNotFound, srcDir, err)
		}
		return nil, fmt.Errorf("%w: stat source directory %q: %w", constants.ErrStatFailed, srcDir, err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %q must be a real directory", constants.ErrValidationFailed, srcDir)
	}

	root, err := os.OpenRoot(srcDir)
	if err != nil {
		return nil, fmt.Errorf("%w: open source directory %q: %w", constants.ErrFileOpenFailed, srcDir, err)
	}
	defer root.Close()

	files := make(map[string][]byte)
	var totalBytes int64
	hasIndex := false

	walkErr := filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == srcDir {
			return nil
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		slashRel := filepath.ToSlash(rel)
		for _, seg := range strings.Split(slashRel, "/") {
			if strings.HasPrefix(seg, ".") {
				return fmt.Errorf("%w: dotfiles are not allowed in UI apps (%q)", constants.ErrValidationFailed, slashRel)
			}
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlinks are not allowed in UI apps (%q)", constants.ErrValidationFailed, slashRel)
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%w: only regular files are allowed in UI apps (%q)", constants.ErrValidationFailed, slashRel)
		}
		if !gateway.IsAllowedUIAppAsset(slashRel) {
			return fmt.Errorf("%w: asset type not allowed for UI apps (%q)", constants.ErrValidationFailed, slashRel)
		}
		if len(files) >= maxUIAppFileCount {
			return fmt.Errorf("%w: UI app exceeds max file count (%d)", constants.ErrValidationFailed, maxUIAppFileCount)
		}

		f, err := root.Open(rel)
		if err != nil {
			return fmt.Errorf("%w: open asset %q: %w", constants.ErrValidationFailed, slashRel, err)
		}
		fi, statErr := f.Stat()
		if statErr != nil {
			_ = f.Close()
			return statErr
		}
		if !fi.Mode().IsRegular() {
			_ = f.Close()
			return fmt.Errorf("%w: only regular files are allowed in UI apps (%q)", constants.ErrValidationFailed, slashRel)
		}
		if fi.Size() > maxUIAppFileBytes {
			_ = f.Close()
			return fmt.Errorf("%w: file %q exceeds max size (%d bytes)", constants.ErrValidationFailed, slashRel, maxUIAppFileBytes)
		}
		data, readErr := io.ReadAll(io.LimitReader(f, maxUIAppFileBytes+1))
		_ = f.Close()
		if readErr != nil {
			return readErr
		}
		if int64(len(data)) > maxUIAppFileBytes {
			return fmt.Errorf("%w: file %q exceeds max size (%d bytes)", constants.ErrValidationFailed, slashRel, maxUIAppFileBytes)
		}
		totalBytes += int64(len(data))
		if totalBytes > maxUIAppTotalBytes {
			return fmt.Errorf("%w: UI app exceeds max total size (%d bytes)", constants.ErrValidationFailed, maxUIAppTotalBytes)
		}
		if slashRel == "index.html" {
			hasIndex = true
		}
		files[slashRel] = data
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	if !hasIndex {
		return nil, fmt.Errorf("%w: UI app directory %q must contain index.html at its root", constants.ErrValidationFailed, srcDir)
	}
	return files, nil
}

func uiListCmd(fileSvcFactory func(string, *slog.Logger) (runtimefs.RuntimeFileService, error)) *cobra.Command {
	var asJSON bool
	var gatewayURL string

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List installed same-origin UI apps",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fileSvc, err := fileSvcFactory("", slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			baseURL := strings.TrimRight(strings.TrimSpace(gatewayURL), "/")
			if baseURL == "" {
				baseURL = defaultGatewayBaseURL()
			}

			apps := make([]installedUIApp, 0)
			entries, err := fileSvc.ReadDir(ctx, constants.UIAppsDirname)
			if err != nil && !errors.Is(err, constants.ErrNotFound) {
				return fmt.Errorf("failed to list UI apps: %w", err)
			}
			for _, entry := range entries {
				if !entry.IsDir() || !gateway.IsValidUIAppSlug(entry.Name()) {
					continue
				}
				indexRel := filepath.Join(constants.UIAppsDirname, entry.Name(), "index.html")
				ok, existsErr := fileSvc.FileExists(ctx, indexRel)
				if existsErr != nil {
					return fmt.Errorf("failed to inspect UI app %q: %w", entry.Name(), existsErr)
				}
				if ok {
					apps = append(apps, installedUIApp{
						Name: entry.Name(),
						URL:  baseURL + constants.APIPaths.AppsPrefix + entry.Name() + "/",
					})
				}
			}
			sort.Slice(apps, func(i, j int) bool { return apps[i].Name < apps[j].Name })

			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(installedUIAppsResponse{Apps: apps})
			}
			if len(apps) == 0 {
				cmd.Println("No UI apps installed.")
				cmd.Println("Run `./ztd gw ui prompt <name>` to generate a model prompt, or `./ztd gw ui install <name> <dir>` to install one.")
				return nil
			}
			for _, app := range apps {
				cmd.Printf("%-24s %s\n", app.Name, app.URL)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&asJSON, "json", false, "Output installed UI apps as JSON")
	cmd.Flags().StringVar(&gatewayURL, "gateway-url", "", "Gateway base URL to display in output (default: https://localhost:<port>)")
	return cmd
}

func uiRemoveCmd(fileSvcFactory func(string, *slog.Logger) (runtimefs.RuntimeFileService, error)) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <app-name>",
		Short: "Remove an installed UI app from .ztd/ui-apps/",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			slug := strings.TrimSpace(args[0])
			if !gateway.IsValidUIAppSlug(slug) {
				return fmt.Errorf("%w: invalid app name %q", constants.ErrValidationFailed, slug)
			}
			fileSvc, err := fileSvcFactory("", slog.Default())
			if err != nil {
				return fmt.Errorf("%w: %w", constants.ErrFileServiceInit, err)
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			appRoot := filepath.Join(constants.UIAppsDirname, slug)
			exists, err := fileSvc.FileExists(ctx, appRoot)
			if err != nil {
				return fmt.Errorf("failed to inspect UI app %q: %w", slug, err)
			}
			if !exists {
				return fmt.Errorf("UI app %q: %w", slug, constants.ErrNotFound)
			}
			if err := fileSvc.RemoveAll(ctx, appRoot); err != nil {
				return fmt.Errorf("failed to remove UI app %q: %w", slug, err)
			}
			cmd.Printf("Removed UI app %q.\n", slug)
			return nil
		},
	}
}

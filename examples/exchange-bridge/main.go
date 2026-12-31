// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Command exchange-bridge connects a ztd Gateway (over native ML-DSA-65 TLS 1.3
// mTLS) to ztd Exchange using a SINGLE platform-enrolled application identity
// (`./ztd auth enroll app ztd-exchange`):
//
//  1. Status Reporter: polls GET /api/v1/inference/operators over app mTLS and
//     pushes `operator.status` updates (including `external_binding_id`) to
//     POST /api/public/gateway/bridge-sync. Requires ZERO owner CLI credentials.
//  2. Server-to-Server Proxy (--proxy-listen): serves GET /health,
//     POST /v1/invites (mints short-TTL inference-only auto-admitting
//     `ztd_inv1_...` invite tokens via Gateway POST /api/v1/inference/invites),
//     POST /v1/inference/chat (forwards governed inference via Gateway
//     POST /api/v1/inference/dispatch), and POST /v1/rentals/revoke.
//
// Pass --cli-sync only for legacy owner-CLI manual-approval workflows.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zerotrustdata/ztd/internal/cli/api"
	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/cli/sse"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

func main() {
	var (
		bridgeURL          string
		gatewayEndpoint    string
		gatewayPort        int
		projectRoot        string
		syncInterval       time.Duration
		notifyWebhook      string
		proxyListen        string
		appName            string
		inferenceTimeout   time.Duration
		cliSync            bool
		once               bool
		dryRun             bool
		allowInsecureLocal bool
		verbose            bool
	)

	flag.StringVar(&bridgeURL, "bridge-url", DefaultBridgeURL, "Exchange bridge-sync HTTPS URL")
	flag.StringVar(&gatewayEndpoint, "endpoint", "", "Optional ztd Gateway endpoint override (host or host:port)")
	flag.IntVar(&gatewayPort, "port", 0, "Optional ztd Gateway HTTPS/mTLS port override")
	flag.StringVar(&projectRoot, "project-root", "", "Path to the ztd project root holding .ztd/ (defaults to cwd)")
	flag.DurationVar(&syncInterval, "sync-interval", 5*time.Second, "Periodic reconciliation interval for operator status & staleness")
	flag.StringVar(&notifyWebhook, "notify-webhook", "", "Optional owner notification webhook URL (legacy --cli-sync mode; defaults to OWNER_NOTIFY_WEBHOOK_URL)")
	flag.StringVar(&proxyListen, "proxy-listen", "", "Optional HTTP listen address for the Exchange API proxy (/health, /v1/invites, /v1/inference/chat, /v1/rentals/revoke)")
	flag.StringVar(&appName, "app-name", DefaultProxyAppName, "Enrolled ztd app identity name (enroll once via './ztd auth enroll app <name>')")
	flag.DurationVar(&inferenceTimeout, "inference-timeout", DefaultInferenceTimeout, "Per-request timeout for forwarded inference calls")
	flag.BoolVar(&cliSync, "cli-sync", false, "Use legacy owner CLI mTLS identity for SSE pending-enrollment sync instead of single-identity app mode")
	flag.BoolVar(&once, "once", false, "Run a single sync pass and exit")
	flag.BoolVar(&dryRun, "dry-run", false, "Print mapped bridge-sync JSON payloads without posting")
	flag.BoolVar(&allowInsecureLocal, "allow-insecure-local", false, "Allow http://localhost or http://127.0.0.1 bridge URLs for local testing")
	flag.BoolVar(&verbose, "verbose", false, "Enable debug logging")
	flag.Parse()

	logLevel := slog.LevelInfo
	if verbose {
		logLevel = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel}))

	if strings.TrimSpace(notifyWebhook) == "" {
		notifyWebhook = strings.TrimSpace(os.Getenv("OWNER_NOTIFY_WEBHOOK_URL"))
	}
	secret := strings.TrimSpace(os.Getenv("GATEWAY_BRIDGE_SECRET"))

	poster, err := NewBridgeClient(bridgeURL, secret, allowInsecureLocal, dryRun, nil, os.Stdout)
	if err != nil {
		logger.Error("bridge client configuration invalid", "error", err)
		os.Exit(2)
	}

	if strings.TrimSpace(gatewayEndpoint) != "" {
		config.SetEndpointOverride(strings.TrimSpace(gatewayEndpoint))
	}
	if gatewayPort > 0 {
		config.SetLocalGatewayPort(gatewayPort)
	}

	cfg, err := config.Load(projectRoot)
	if err != nil {
		logger.Error("failed to load ztd CLI config", "error", err)
		os.Exit(1)
	}

	fileSvc, err := fs.NewRuntimeFileService(projectRoot, logger)
	if err != nil {
		logger.Error("failed to initialize ztd runtime file service", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Prefer single-identity enrolled app mode (zero owner CLI credentials required).
	appDispatcher, appErr := NewAppInferenceDispatcher(fileSvc, cfg, appName, inferenceTimeout)
	if appErr != nil && !cliSync {
		logger.Error("app identity not ready; enroll once with './ztd auth enroll app "+appName+"' or pass --cli-sync",
			"app_name", appName,
			"error", appErr)
		os.Exit(1)
	}

	var (
		reader    GatewayReader
		sseClient *sse.Client
		bgWG      sync.WaitGroup
		mode      = "app-single-identity"
	)
	if cliSync {
		mode = "legacy-cli-sync"
		creds, credErr := auth.LoadCredentials(fileSvc, cfg)
		if credErr != nil || creds == nil {
			logger.Error("not authenticated to ztd Gateway; run './ztd auth enroll user' first", "error", credErr)
			os.Exit(1)
		}
		if renewed, renewErr := auth.RenewCLIIdentityIfDue(ctx, fileSvc, cfg, auth.NewEnrollmentClient(cfg, nil), auth.FileKeyProvider{}, time.Now); renewErr != nil {
			logger.Warn("startup CLI certificate renewal check returned warning", "error", renewErr)
		} else if renewed {
			logger.Info("renewed CLI certificate before starting bridge")
		}
		apiClient, clientErr := api.NewClientWithTimeout(fileSvc, cfg, 15*time.Second)
		if clientErr != nil {
			logger.Error("failed to create Gateway mTLS API client", "error", clientErr)
			os.Exit(1)
		}
		reader = NewAPIGatewayReader(apiClient, creds.UserID)
		sseClient = apiClient.NewSSEClient()
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			auth.CLIRenewalLoop(ctx, fileSvc, cfg, auth.NewEnrollmentClient(cfg, nil), auth.FileKeyProvider{}, logger)
		}()
	} else {
		reader = NewAppGatewayReader(appDispatcher)
	}

	bridge := NewBridge(reader, poster, BridgeConfig{
		SyncInterval:     syncInterval,
		NotifyWebhookURL: notifyWebhook,
		Logger:           logger,
	})

	logger.Info("starting ztd Exchange bridge",
		"mode", mode,
		"app_name", appName,
		"gateway", cfg.OperatorPublicURL(),
		"bridge_url", bridgeURL,
		"proxy_listen", proxyListen,
		"sync_interval", syncInterval.String(),
		"dry_run", dryRun,
		"once", once)

	if once {
		if err := bridge.SyncOnce(ctx); err != nil {
			logger.Error("one-shot sync failed", "error", err)
			os.Exit(1)
		}
		return
	}

	var proxySrv *http.Server
	if listenAddr := strings.TrimSpace(proxyListen); listenAddr != "" {
		if appDispatcher == nil {
			logger.Error("cannot start proxy: app identity not ready", "app_name", appName, "error", appErr)
			os.Exit(1)
		}
		proxy, proxyErr := NewInferenceProxy(appDispatcher, InferenceProxyConfig{
			Secret:          secret,
			GatewayEndpoint: cfg.OperatorPublicURL(),
			AppEnrolled:     true,
			InviteMinter:    appDispatcher,
			Logger:          logger,
		})
		if proxyErr != nil {
			logger.Error("inference proxy configuration invalid", "error", proxyErr)
			os.Exit(2)
		}
		proxySrv = &http.Server{
			Addr:              listenAddr,
			Handler:           proxy.Handler(),
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
		}
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			logger.Info("exchange proxy listening", "addr", listenAddr, "app_name", appName)
			if serveErr := proxySrv.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
				logger.Error("exchange proxy server failed", "error", serveErr)
				stop()
			}
		}()
	}

	bridge.Run(ctx, sseClient)

	stop()
	if proxySrv != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = proxySrv.Shutdown(shutCtx)
		cancel()
	}
	bgWG.Wait()
	fmt.Fprintln(os.Stderr, "ztd Exchange bridge stopped cleanly.")
}

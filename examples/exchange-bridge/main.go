// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Command exchange-bridge connects a local ztd Gateway (over native ML-DSA-65
// TLS 1.3 mTLS) to ztd Exchange:
//
//  1. Read-only reporter (owner CLI mTLS identity): streams pending enrollments
//     and live operator status/heartbeats to POST /api/public/gateway/bridge-sync.
//     It never mints Device Link Keys and never approves enrollments.
//  2. Optional server-to-server inference proxy (--proxy-listen, enrolled App
//     mTLS identity via `ztd auth enroll app`): serves GET /health,
//     POST /v1/inference/chat, and POST /v1/rentals/revoke authenticated by
//     X-Bridge-Secret and forwards governed inference calls to Gateway
//     POST /api/v1/inference/dispatch.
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
		once               bool
		dryRun             bool
		allowInsecureLocal bool
		verbose            bool
	)

	flag.StringVar(&bridgeURL, "bridge-url", DefaultBridgeURL, "Exchange bridge-sync HTTPS URL")
	flag.StringVar(&gatewayEndpoint, "endpoint", "", "Optional ztd Gateway endpoint override (host or host:port)")
	flag.IntVar(&gatewayPort, "port", 0, "Optional ztd Gateway HTTPS/mTLS port override")
	flag.StringVar(&projectRoot, "project-root", "", "Path to the ztd project root holding .ztd/ (defaults to cwd)")
	flag.DurationVar(&syncInterval, "sync-interval", 30*time.Second, "Periodic reconciliation interval for derived staleness")
	flag.StringVar(&notifyWebhook, "notify-webhook", "", "Optional owner notification webhook URL (defaults to OWNER_NOTIFY_WEBHOOK_URL env var)")
	flag.StringVar(&proxyListen, "proxy-listen", "", "Optional HTTP listen address for the inference proxy (e.g. 127.0.0.1:8787 behind HTTPS/Cloudflare Tunnel)")
	flag.StringVar(&appName, "app-name", DefaultProxyAppName, "Enrolled ztd app identity name for --proxy-listen (enroll via './ztd auth enroll app <name>')")
	flag.DurationVar(&inferenceTimeout, "inference-timeout", DefaultInferenceTimeout, "Per-request timeout for forwarded inference calls")
	flag.BoolVar(&once, "once", false, "Run a single pending+operator sync pass and exit")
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

	creds, err := auth.LoadCredentials(fileSvc, cfg)
	if err != nil || creds == nil {
		logger.Error("not authenticated to ztd Gateway; run './ztd auth enroll user' first", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Renew CLI certificate up front if due (or reinstate within the 7-day window).
	if renewed, renewErr := auth.RenewCLIIdentityIfDue(ctx, fileSvc, cfg, auth.NewEnrollmentClient(cfg, nil), auth.FileKeyProvider{}, time.Now); renewErr != nil {
		logger.Warn("startup CLI certificate renewal check returned warning", "error", renewErr)
	} else if renewed {
		logger.Info("renewed CLI certificate before starting bridge")
	}

	apiClient, err := api.NewClientWithTimeout(fileSvc, cfg, 15*time.Second)
	if err != nil {
		logger.Error("failed to create Gateway mTLS API client", "error", err)
		os.Exit(1)
	}

	reader := NewAPIGatewayReader(apiClient, creds.UserID)
	bridge := NewBridge(reader, poster, BridgeConfig{
		SyncInterval:     syncInterval,
		NotifyWebhookURL: notifyWebhook,
		Logger:           logger,
	})

	logger.Info("starting ztd Exchange bridge",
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

	var bgWG sync.WaitGroup

	// Optionally start the server-to-server inference proxy backed by an
	// enrolled ztd application identity (POST /api/v1/inference/dispatch).
	var proxySrv *http.Server
	if listenAddr := strings.TrimSpace(proxyListen); listenAddr != "" {
		dispatcher, appErr := NewAppInferenceDispatcher(fileSvc, cfg, appName, inferenceTimeout)
		if appErr != nil {
			logger.Error("cannot start inference proxy: app identity not ready",
				"app_name", appName,
				"error", appErr)
			os.Exit(1)
		}
		proxy, proxyErr := NewInferenceProxy(dispatcher, InferenceProxyConfig{
			Secret:          secret,
			GatewayEndpoint: cfg.OperatorPublicURL(),
			AppEnrolled:     true,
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
			logger.Info("inference proxy listening", "addr", listenAddr, "app_name", appName)
			if serveErr := proxySrv.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
				logger.Error("inference proxy server failed", "error", serveErr)
				stop()
			}
		}()
	}

	// Keep the 7-day CLI certificate renewed automatically during long runs.
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		auth.CLIRenewalLoop(ctx, fileSvc, cfg, auth.NewEnrollmentClient(cfg, nil), auth.FileKeyProvider{}, logger)
	}()

	sseClient := apiClient.NewSSEClient()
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

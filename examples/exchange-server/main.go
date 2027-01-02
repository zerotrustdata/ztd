// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Command exchange-server serves the first-party opendevops.ai/api/exchange/*
// backend alongside the Cloud Gateway, using loopback ML-DSA-65 TLS 1.3 mTLS:
//
//   - Owner CLI mTLS: real-time SSE + periodic operator/pending sync and
//     standard one-time Device Link Key minting (POST /api/v1/auth/device-link-keys).
//   - Enrolled App mTLS (ztd-exchange): rate-limited governed inference dispatch
//     (POST /api/v1/inference/dispatch) with verified L5 receipts.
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
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zerotrustdata/ztd/internal/cli/api"
	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/uuid"
)

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(v string) error {
	if trimmed := strings.TrimSpace(v); trimmed != "" {
		*s = append(*s, trimmed)
	}
	return nil
}

func main() {
	os.Exit(run())
}

func run() int {
	var (
		listenAddr                  string
		projectRoot                 string
		dbPath                      string
		gatewayEndpoint             string
		publicEndpoint              string
		allowLoopbackPublicEndpoint bool
		gatewayPort                 int
		appName                     string
		syncInterval                time.Duration
		inferenceTimeout            time.Duration
		providerPasscode            string
		seedOperators               stringSliceFlag
		verbose                     bool
	)

	flag.StringVar(&listenAddr, "listen", "127.0.0.1:8788", "HTTP listen address behind Caddy (/api/exchange/*)")
	flag.StringVar(&projectRoot, "project-root", "", "Path to the ztd project root holding .ztd/ (defaults to cwd)")
	flag.StringVar(&dbPath, "db-path", "", "Path to SQLite listings database (defaults to <project-root>/.ztd/exchange.db)")
	flag.StringVar(&gatewayEndpoint, "endpoint", "enroll.opendevops.ai", "ztd Gateway mTLS endpoint to dial")
	flag.StringVar(&publicEndpoint, "public-endpoint", "enroll.opendevops.ai", "Public Gateway hostname printed in copy-paste operator start commands")
	flag.BoolVar(&allowLoopbackPublicEndpoint, "allow-loopback-public-endpoint", false, "Allow loopback or unspecified --public-endpoint values (for local development only)")
	flag.IntVar(&gatewayPort, "port", 0, "Optional ztd Gateway HTTPS/mTLS port override")
	flag.StringVar(&appName, "app-name", DefaultAppName, "Enrolled ztd app identity name for governed inference dispatch")
	flag.DurationVar(&syncInterval, "sync-interval", 10*time.Second, "Periodic Gateway reconciliation interval")
	flag.DurationVar(&inferenceTimeout, "inference-timeout", DefaultInferenceTimeout, "Per-request inference timeout")
	flag.StringVar(&providerPasscode, "provider-passcode", "", "Optional passcode required to mint link keys (defaults to EXCHANGE_PROVIDER_PASSCODE)")
	flag.Var(&seedOperators, "seed-operator", "Optional pre-enrolled operator seed in format operator_id|name|model (repeatable)")
	flag.BoolVar(&verbose, "verbose", false, "Enable debug logging")
	flag.Parse()

	logLevel := slog.LevelInfo
	if verbose {
		logLevel = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel}))

	validatedPublicEndpoint, endpointErr := formatCLIEndpointArg(publicEndpoint)
	if endpointErr != nil {
		logger.Error("invalid --public-endpoint value", "endpoint", publicEndpoint, "error", endpointErr)
		return 2
	}
	if isLoopbackOrUnspecifiedEndpoint(validatedPublicEndpoint) && !allowLoopbackPublicEndpoint {
		logger.Error("refusing loopback or unspecified --public-endpoint without --allow-loopback-public-endpoint; pass the public Gateway hostname (e.g. enroll.opendevops.ai) while keeping --endpoint on loopback if desired",
			"public_endpoint", validatedPublicEndpoint)
		return 2
	}

	if strings.TrimSpace(providerPasscode) == "" {
		providerPasscode = strings.TrimSpace(os.Getenv("EXCHANGE_PROVIDER_PASSCODE"))
	}
	if providerPasscode == "" {
		logger.Warn("provider passcode is unset (--provider-passcode / EXCHANGE_PROVIDER_PASSCODE); listing creation is unauthenticated (for local development only)")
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
		return 1
	}

	fileSvc, err := fs.NewRuntimeFileService(projectRoot, logger)
	if err != nil {
		logger.Error("failed to initialize ztd runtime file service", "error", err)
		return 1
	}

	if strings.TrimSpace(dbPath) == "" {
		base := strings.TrimSpace(projectRoot)
		if base == "" {
			cwd, cwdErr := os.Getwd()
			if cwdErr != nil {
				logger.Error("failed to determine working directory for default db path", "error", cwdErr)
				return 1
			}
			base = cwd
		}
		dbPath = filepath.Join(base, ".ztd", "exchange.db")
	}

	store, err := OpenStore(dbPath)
	if err != nil {
		logger.Error("failed to open exchange sqlite store", "db_path", dbPath, "error", err)
		return 1
	}
	defer func() { _ = store.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	for _, rawSeed := range seedOperators {
		parts := strings.SplitN(rawSeed, "|", 3)
		if len(parts) != 3 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" || strings.TrimSpace(parts[2]) == "" {
			logger.Error("invalid --seed-operator value (expected operator_id|name|model)", "value", rawSeed)
			return 2
		}
		seedID, uidErr := uuid.NewString()
		if uidErr != nil {
			logger.Error("failed generating seed listing ID", "error", uidErr)
			return 1
		}
		now := time.Now().UTC()
		if err := store.UpsertSeededOperator(ctx, ListingRecord{
			ID:           seedID,
			Name:         strings.TrimSpace(parts[1]),
			Model:        strings.TrimSpace(parts[2]),
			Capabilities: []string{"inference"},
			Engine:       "ztd-engine",
			ModelsDir:    "/workspace/models",
			OperatorID:   strings.TrimSpace(parts[0]),
			Seeded:       true,
			CreatedAt:    now,
			UpdatedAt:    now,
		}); err != nil {
			logger.Error("failed seeding operator listing", "operator_id", parts[0], "error", err)
			return 1
		}
	}

	creds, credErr := auth.LoadCredentials(fileSvc, cfg)
	if credErr != nil || creds == nil {
		logger.Error("not authenticated to ztd Gateway; run 'ztd auth enroll user' first", "error", credErr)
		return 1
	}
	if renewed, renewErr := auth.RenewCLIIdentityIfDue(ctx, fileSvc, cfg, auth.NewEnrollmentClient(cfg, nil), auth.FileKeyProvider{}, time.Now); renewErr != nil {
		logger.Warn("startup CLI certificate renewal check returned warning", "error", renewErr)
	} else if renewed {
		logger.Info("renewed CLI certificate before starting exchange-server")
	}

	apiClient, clientErr := api.NewClientWithTimeout(fileSvc, cfg, 15*time.Second)
	if clientErr != nil {
		logger.Error("failed to create Gateway mTLS API client", "error", clientErr)
		return 1
	}
	control := NewAPIGatewayControl(apiClient, creds.UserID)
	sseClient := apiClient.NewSSEClient()

	appDispatcher, appErr := NewAppInferenceDispatcher(fileSvc, cfg, appName, inferenceTimeout)
	appEnrolled := appErr == nil
	if appErr != nil {
		logger.Warn("app identity not ready; playground chat will be unavailable until enrolled",
			"app_name", appName,
			"error", appErr)
	}

	live := NewLiveState(control, store, syncInterval, logger)
	server := NewExchangeServer(store, control, appDispatcher, live, ServerConfig{
		PublicEndpoint:   validatedPublicEndpoint,
		ProviderPasscode: providerPasscode,
		AppEnrolled:      appEnrolled,
		Logger:           logger,
	})

	httpSrv := &http.Server{
		Addr:              listenAddr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		auth.CLIRenewalLoop(ctx, fileSvc, cfg, auth.NewEnrollmentClient(cfg, nil), auth.FileKeyProvider{}, logger)
	}()
	go func() {
		defer wg.Done()
		live.Run(ctx, sseClient)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		logger.Info("ztd exchange-server listening",
			"addr", listenAddr,
			"gateway", cfg.OperatorPublicURL(),
			"public_endpoint", validatedPublicEndpoint,
			"app_name", appName,
			"app_enrolled", appEnrolled,
			"db_path", dbPath)
		if serveErr := httpSrv.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			logger.Error("exchange-server HTTP error", "error", serveErr)
			stop()
		}
	}()

	<-ctx.Done()
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = httpSrv.Shutdown(shutCtx)
	cancel()
	wg.Wait()
	fmt.Fprintln(os.Stderr, "ztd exchange-server stopped cleanly.")
	return 0
}

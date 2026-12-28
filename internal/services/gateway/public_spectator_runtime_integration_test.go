// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package gateway

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/response"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
	"github.com/zerotrustdata/ztd/internal/services/network"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestPublicSpectatorRuntime_StartsMirrorListeners(t *testing.T) {
	fileSvc := newProducerFileSvc(t)
	logger := testutil.NewTestLogger()
	ks := newTestKeystore(t, fileSvc, logger)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runtime, err := NewPublicSpectatorRuntime(PublicSpectatorConfig{
		Enabled:               true,
		PrivateListenAddress:  "127.0.0.1:0",
		PublicListenAddress:   "127.0.0.1:0",
		ExplorerListenAddress: "",
		TrustedProxyCIDRs:     []string{"172.28.0.1/32"},
	}, fileSvc, ks, logger)
	require.NoError(t, err)
	require.NoError(t, runtime.Start(ctx))

	requireBootstrapHealthy(t, "http://"+runtime.PublicListenAddress()+"/bootstrap")
	require.Len(t, runtime.mirror.trustedProxyNetworks, 1)

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()
	require.NoError(t, runtime.Stop(stopCtx))
}

func TestPublicSpectatorRuntime_StartsDedicatedExplorerListener(t *testing.T) {
	fileSvc := newProducerFileSvc(t)
	logger := testutil.NewTestLogger()
	ks := newTestKeystore(t, fileSvc, logger)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runtime, err := NewPublicSpectatorRuntime(PublicSpectatorConfig{
		Enabled:               true,
		PrivateListenAddress:  "127.0.0.1:0",
		PublicListenAddress:   "127.0.0.1:0",
		ExplorerListenAddress: "localhost:0",
	}, fileSvc, ks, logger)
	require.NoError(t, err)
	require.NoError(t, runtime.Start(ctx))

	requireBootstrapHealthy(t, "http://"+runtime.PublicListenAddress()+"/bootstrap")
	// The explorer listener serves the feed itself and names its own origin, so
	// the browser never reads the public mirror listener.
	explorerOrigin := "http://" + runtime.cfg.ExplorerListenAddress
	requireBootstrapHealthy(t, explorerOrigin+"/bootstrap")
	requireExplorerRuntime(t, explorerOrigin+"/runtime.json", explorerOrigin)

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()
	require.NoError(t, runtime.Stop(stopCtx))
}

func TestPublicSpectatorRuntime_PublicMirrorDisabledServesFeedLocally(t *testing.T) {
	fileSvc := newProducerFileSvc(t)
	logger := testutil.NewTestLogger()
	ks := newTestKeystore(t, fileSvc, logger)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The explorer names the public listener's address: with the public mirror
	// off it still gets a listener of its own.
	runtime, err := NewPublicSpectatorRuntime(PublicSpectatorConfig{
		Enabled:               true,
		PublicMirrorDisabled:  true,
		PrivateListenAddress:  "127.0.0.1:0",
		PublicListenAddress:   "127.0.0.1:0",
		ExplorerListenAddress: "127.0.0.1:0",
	}, fileSvc, ks, logger)
	require.NoError(t, err)
	require.NoError(t, runtime.Start(ctx))

	require.Empty(t, runtime.PublicListenAddress(), "no public mirror listener starts")
	require.Nil(t, runtime.publicServer)
	require.Nil(t, runtime.bucketCancel, "no bucket publisher starts")
	require.NotNil(t, runtime.Publisher(), "the local feed still publishes")

	explorerOrigin := "http://" + runtime.cfg.ExplorerListenAddress
	requireBootstrapHealthy(t, explorerOrigin+"/bootstrap")
	requireExplorerRuntime(t, explorerOrigin+"/runtime.json", explorerOrigin)
	status, body := getSpectatorBody(t, explorerOrigin+"/"+constants.PublicLayoutPointerKey)
	require.Equal(t, http.StatusOK, status, "pointer on the explorer listener: %s", body)

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()
	require.NoError(t, runtime.Stop(stopCtx))
}

func TestNewPublicSpectatorRuntime_ContainerBindRequiresExplicitConfig(t *testing.T) {
	cfg := PublicSpectatorConfig{
		Enabled:               true,
		PrivateListenAddress:  "127.0.0.1:0",
		PublicListenAddress:   "0.0.0.0:0",
		ExplorerListenAddress: "",
	}

	fileSvc := newProducerFileSvc(t)
	logger := testutil.NewTestLogger()
	ks := newTestKeystore(t, fileSvc, logger)

	_, err := NewPublicSpectatorRuntime(cfg, fileSvc, ks, logger)
	require.ErrorIs(t, err, constants.ErrPublicFeedListenAddress)

	cfg.AllowContainerBind = true
	_, err = NewPublicSpectatorRuntime(cfg, fileSvc, ks, logger)
	require.NoError(t, err)

	// Verify private address cannot bind 0.0.0.0 even with AllowContainerBind
	cfg.PrivateListenAddress = "0.0.0.0:0"
	_, err = NewPublicSpectatorRuntime(cfg, fileSvc, ks, logger)
	require.ErrorIs(t, err, constants.ErrPublicFeedListenAddress)
}

func TestPublicSpectatorRuntime_StartAsyncServes503UntilVerifiedThenSwapsToLive(t *testing.T) {
	fileSvc := newProducerFileSvc(t)
	logger := testutil.NewTestLogger()
	ks := newTestKeystore(t, fileSvc, logger)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	runtime, err := NewPublicSpectatorRuntime(PublicSpectatorConfig{
		Enabled:               true,
		PrivateListenAddress:  "127.0.0.1:0",
		PublicListenAddress:   "127.0.0.1:0",
		ExplorerListenAddress: "127.0.0.1:0",
	}, fileSvc, ks, logger)
	require.NoError(t, err)

	entered := make(chan struct{})
	release := make(chan struct{})
	runtime.openStore = func(ctx context.Context, fileSvc fs.RuntimeFileService, logger *slog.Logger, onStage func(string)) (*PublicMirrorStore, error) {
		if onStage != nil {
			onStage("artifacts")
		}
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return OpenPublicMirrorStoreWithProgress(ctx, fileSvc, logger, onStage)
	}

	require.NoError(t, runtime.StartAsync(ctx))
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		_ = runtime.Stop(stopCtx)
	})

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("verification goroutine did not start")
	}

	require.Equal(t, models.PublicMirrorStateVerifying, runtime.State())
	require.False(t, runtime.Running())
	require.Nil(t, runtime.Mirror())
	require.Nil(t, runtime.Publisher())

	health := runtime.Health()
	require.NotNil(t, health)
	require.Equal(t, models.PublicMirrorStateVerifying, health.State)
	require.Equal(t, "artifacts", health.Stage)

	// Every bound spectator listener fails closed with 503 + Retry-After while verifying.
	for _, url := range []string{
		"http://" + runtime.PublicListenAddress() + "/bootstrap",
		"http://" + runtime.cfg.ExplorerListenAddress + "/bootstrap",
		"http://" + runtime.cfg.PrivateListenAddress + "/proof-root",
	} {
		resp, err := http.Get(url)
		require.NoError(t, err)
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, readErr)
		require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode, "url %s body %s", url, string(body))
		require.Equal(t, "5", resp.Header.Get("Retry-After"))
		var status models.HealthPublicMirror
		require.NoError(t, json.Unmarshal(body, &status))
		require.Equal(t, models.PublicMirrorStateVerifying, status.State)
	}

	// Authenticated public-feed controller and campaign discard also fail closed with ErrPublicFeedMirrorVerifying.
	feedCtrl := newPublicFeedController(PublicFeedControllerDeps{
		Logger:    logger,
		Responder: response.NewWriter(logger),
		Spectator: func() *PublicSpectatorRuntime { return runtime },
	})
	rec := httptest.NewRecorder()
	feedCtrl.handlePublicFeedBootstrap(rec, httptest.NewRequest(http.MethodGet, constants.APIPaths.PublicFeedBootstrap, nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)

	db, err := OpenCanonicalDBService(logger, ks, fileSvc)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	pubSvc, err := NewEvalCampaignPublicationService(db.GetDocStore(), func() *PublicSpectatorRuntime { return runtime })
	require.NoError(t, err)
	require.ErrorIs(t, pubSvc.Discard(ctx, "run-1"), constants.ErrPublicFeedMirrorVerifying)

	// Release verification and confirm listeners atomically swap to verified handlers.
	close(release)
	require.NoError(t, runtime.WaitReady(ctx))
	require.Equal(t, models.PublicMirrorStateReady, runtime.State())
	require.True(t, runtime.Running())
	require.NotNil(t, runtime.Mirror())
	require.NotNil(t, runtime.Publisher())
	requireBootstrapHealthy(t, "http://"+runtime.PublicListenAddress()+"/bootstrap")
	requireBootstrapHealthy(t, "http://"+runtime.cfg.ExplorerListenAddress+"/bootstrap")
}

func TestPublicSpectatorRuntime_StartAsyncFailsClosedOnCorruptStore(t *testing.T) {
	fileSvc := newProducerFileSvc(t)
	logger := testutil.NewTestLogger()
	ks := newTestKeystore(t, fileSvc, logger)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	runtime, err := NewPublicSpectatorRuntime(PublicSpectatorConfig{
		Enabled:               true,
		PrivateListenAddress:  "127.0.0.1:0",
		PublicListenAddress:   "127.0.0.1:0",
		ExplorerListenAddress: "",
	}, fileSvc, ks, logger)
	require.NoError(t, err)

	runtime.openStore = func(context.Context, fs.RuntimeFileService, *slog.Logger, func(string)) (*PublicMirrorStore, error) {
		return nil, constants.ErrPublicFeedMirrorStoreCorrupt
	}

	require.NoError(t, runtime.StartAsync(ctx))
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		_ = runtime.Stop(stopCtx)
	})

	require.ErrorIs(t, runtime.WaitReady(ctx), constants.ErrPublicFeedMirrorStoreCorrupt)
	require.Equal(t, models.PublicMirrorStateFailed, runtime.State())
	require.False(t, runtime.Running())
	require.Nil(t, runtime.Mirror())
	require.Nil(t, runtime.Publisher())

	resp, err := http.Get("http://" + runtime.PublicListenAddress() + "/bootstrap")
	require.NoError(t, err)
	body, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.NoError(t, readErr)
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	var status models.HealthPublicMirror
	require.NoError(t, json.Unmarshal(body, &status))
	require.Equal(t, models.PublicMirrorStateFailed, status.State)

	// Authenticated public-feed controller and campaign discard also fail closed with ErrPublicFeedMirrorFailed.
	feedCtrl := newPublicFeedController(PublicFeedControllerDeps{
		Logger:    logger,
		Responder: response.NewWriter(logger),
		Spectator: func() *PublicSpectatorRuntime { return runtime },
	})
	rec := httptest.NewRecorder()
	feedCtrl.handlePublicFeedBootstrap(rec, httptest.NewRequest(http.MethodGet, constants.APIPaths.PublicFeedBootstrap, nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)

	db, err := OpenCanonicalDBService(logger, ks, fileSvc)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	pubSvc, err := NewEvalCampaignPublicationService(db.GetDocStore(), func() *PublicSpectatorRuntime { return runtime })
	require.NoError(t, err)
	require.ErrorIs(t, pubSvc.Discard(ctx, "run-1"), constants.ErrPublicFeedMirrorFailed)
}

func TestPublicSpectatorRuntime_StopCancelsInFlightAsyncVerification(t *testing.T) {
	fileSvc := newProducerFileSvc(t)
	logger := testutil.NewTestLogger()
	ks := newTestKeystore(t, fileSvc, logger)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	runtime, err := NewPublicSpectatorRuntime(PublicSpectatorConfig{
		Enabled:               true,
		PrivateListenAddress:  "127.0.0.1:0",
		PublicListenAddress:   "127.0.0.1:0",
		ExplorerListenAddress: "",
	}, fileSvc, ks, logger)
	require.NoError(t, err)

	entered := make(chan struct{})
	var cancelled sync.WaitGroup
	cancelled.Add(1)
	runtime.openStore = func(verifyCtx context.Context, _ fs.RuntimeFileService, _ *slog.Logger, _ func(string)) (*PublicMirrorStore, error) {
		close(entered)
		<-verifyCtx.Done()
		cancelled.Done()
		return nil, verifyCtx.Err()
	}

	require.NoError(t, runtime.StartAsync(ctx))
	<-entered

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()
	require.NoError(t, runtime.Stop(stopCtx))
	cancelled.Wait()
}

func TestGatewayModeService_BecomesReadyWhilePublicMirrorVerifies(t *testing.T) {
	testPaths := testutil.NewTestPaths(testutil.TempDir(t))
	logger := testutil.NewTestLogger()
	cfg, err := config.LoadGateway(config.GatewayOptions{
		WorkDir:           testPaths.BaseDir,
		DataDir:           testPaths.DataDir,
		PKIDir:            testPaths.PKIDir,
		SecretsDir:        testPaths.SecretsDir,
		VaultDir:          testPaths.VaultDir,
		PasskeyRpID:       "localhost",
		PasskeyRpName:     "ztd",
		AllowTestPortZero: true,
		Posture:           constants.PostureDoctrine,
	})
	require.NoError(t, err)
	cfg.Gateway.ListenHost = "127.0.0.1"
	cfg.Gateway.EvalExplorerEnabled = true
	cfg.Gateway.PublicSpectatorEnabled = true
	cfg.Gateway.PublicSpectatorPrivateAddr = "127.0.0.1:0"
	cfg.Gateway.PublicSpectatorPublicAddr = "127.0.0.1:0"
	cfg.Gateway.EvalExplorerAddr = "127.0.0.1:0"

	fileSvc, err := fs.NewRuntimeFileService(testPaths.BaseDir, logger)
	require.NoError(t, err)
	require.NoError(t, fileSvc.CreateRuntimeTree(t.Context()))

	ks, err := keystore.NewWithKeyringAndFS(logger, keystoretest.NewMemoryKeyring(), fileSvc)
	require.NoError(t, err)
	require.NoError(t, ks.Initialize())

	db, err := OpenCanonicalDBService(logger, ks, fileSvc)
	require.NoError(t, err)

	ls, err := NewGatewayModeServiceWithDB(cfg, fileSvc, logger, db)
	require.NoError(t, err)
	require.NoError(t, ls.GetDocStore().DocSet(t.Context(), string(constants.CollectionSettings), "platform_settings", json.RawMessage(`{}`)))

	release := make(chan struct{})
	ls.publicSpectator.openStore = func(ctx context.Context, fileSvc fs.RuntimeFileService, logger *slog.Logger, onStage func(string)) (*PublicMirrorStore, error) {
		if onStage != nil {
			onStage("snapshots")
		}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return OpenPublicMirrorStoreWithProgress(ctx, fileSvc, logger, onStage)
	}

	ctx, cancel := context.WithCancel(context.Background())
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- ls.Start(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-serverErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Logf("gateway start error: %v", err)
		}
		_ = ls.Stop(context.Background())
	})

	// Core Gateway HTTPS listener becomes ready even while mirror verification is blocked.
	select {
	case <-ls.Ready():
	case err := <-serverErr:
		t.Fatalf("gateway failed to start: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("gateway did not become ready while mirror verification was blocked")
	}

	httpClient := &http.Client{
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, //nolint:gosec // test loopback self-signed cert
		Timeout:   5 * time.Second,
	}
	defer httpClient.CloseIdleConnections()

	healthURL := network.LocalhostHTTPSURL(ls.GetHTTPSPort()) + constants.APIPaths.Health
	resp, err := httpClient.Get(healthURL)
	require.NoError(t, err)
	var health models.HealthResponse
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&health))
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, constants.GatewayModeStatusOK, health.Status)
	require.NotNil(t, health.PublicMirror)
	require.Equal(t, models.PublicMirrorStateVerifying, health.PublicMirror.State)

	// Public mirror fails closed while verification is still blocked.
	mirrorResp, err := http.Get("http://" + ls.publicSpectator.PublicListenAddress() + "/bootstrap")
	require.NoError(t, err)
	_ = mirrorResp.Body.Close()
	require.Equal(t, http.StatusServiceUnavailable, mirrorResp.StatusCode)

	// Unblock verification and confirm both /health and /bootstrap transition to ready.
	close(release)
	waitCtx, waitCancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer waitCancel()
	require.NoError(t, ls.WaitPublicSpectatorReady(waitCtx))

	resp, err = httpClient.Get(healthURL)
	require.NoError(t, err)
	health = models.HealthResponse{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&health))
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NotNil(t, health.PublicMirror)
	require.Equal(t, models.PublicMirrorStateReady, health.PublicMirror.State)
	requireBootstrapHealthy(t, "http://"+ls.publicSpectator.PublicListenAddress()+"/bootstrap")
}

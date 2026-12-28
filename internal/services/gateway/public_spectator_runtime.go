// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"crypto/mldsa"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
)

// PublicSpectatorConfig configures the gateway-owned evaluation feed: its store,
// loopback ingest, publisher retransmit loop, and the evaluation explorer
// listener, plus the optional public mirror of that feed.
type PublicSpectatorConfig struct {
	Enabled bool
	// PublicMirrorDisabled keeps the feed local. The explorer listener still
	// serves the explorer and the feed's read routes; the anonymous public read
	// listener and the bucket publisher do not start. Set by
	// --public-spectator=false.
	PublicMirrorDisabled  bool
	PrivateListenAddress  string
	PublicListenAddress   string
	ExplorerListenAddress string
	PublicBaseURL         string
	SourceID              string
	ExplorerRoot          string
	TrustedProxyCIDRs     []string
	// DetailReleaseSeries is how many of the newest release series the mirror
	// publishes in full. Zero selects constants.PublicDetailReleaseSeriesDefault.
	DetailReleaseSeries int
	// AllowContainerBind permits the mirror and explorer listeners to bind
	// 0.0.0.0 so the container network can reach them. It is set only by the
	// explicit --public-spectator-allow-container-bind gateway flag.
	AllowContainerBind bool
}

// DefaultPublicSpectatorConfig returns loopback defaults for local development.
func DefaultPublicSpectatorConfig() PublicSpectatorConfig {
	return PublicSpectatorConfig{
		Enabled:               true,
		PrivateListenAddress:  fmt.Sprintf("127.0.0.1:%d", constants.PublicSpectatorPrivatePort),
		PublicListenAddress:   fmt.Sprintf("127.0.0.1:%d", constants.PublicSpectatorPublicPort),
		ExplorerListenAddress: fmt.Sprintf("127.0.0.1:%d", constants.EvalExplorerDefaultPort),
		SourceID:              defaultPublicSpectatorSourceID,
	}
}

// PublicSpectatorRuntime owns the in-process evaluation feed, the evaluation
// explorer listener that serves it locally, and the optional public mirror
// listener and bucket publisher that copy it out.
type PublicSpectatorRuntime struct {
	cfg       PublicSpectatorConfig
	fileSvc   fs.RuntimeFileService
	keystore  *keystore.Keystore
	logger    *slog.Logger
	openStore func(ctx context.Context, fileSvc fs.RuntimeFileService, logger *slog.Logger, onStage func(string)) (*PublicMirrorStore, error)
	publisher *PublicPublisherService
	mirror    *PublicMirrorServer
	store     *PublicMirrorStore

	// bucketCancel and bucketDone stop and join the bucket publisher's loop. Both
	// are nil when bucket publishing is off.
	bucketCancel     context.CancelFunc
	bucketDone       chan struct{}
	retransmitCancel context.CancelFunc
	retransmitDone   chan struct{}

	// verifyCancel and verifyDone cancel and join the background mirror
	// verification goroutine when StartAsync is used.
	verifyCancel context.CancelFunc
	verifyDone   chan struct{}

	privateServer  *http.Server
	publicServer   *http.Server
	explorerServer *http.Server

	mu        sync.Mutex
	started   bool
	stopped   bool
	running   bool
	state     models.PublicMirrorState
	stage     string
	verifyErr error
}

type swappableHTTPHandler struct {
	current atomic.Pointer[http.Handler]
}

func newSwappableHTTPHandler(initial http.Handler) *swappableHTTPHandler {
	h := &swappableHTTPHandler{}
	h.Set(initial)
	return h
}

func (h *swappableHTTPHandler) Set(next http.Handler) {
	h.current.Store(&next)
}

func (h *swappableHTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if cur := h.current.Load(); cur != nil && *cur != nil {
		(*cur).ServeHTTP(w, r)
		return
	}
	http.Error(w, "service unavailable", http.StatusServiceUnavailable)
}

type preparedPublicSpectator struct {
	exportConfig      models.PublicExportConfig
	privateKey        *mldsa.PrivateKey
	tokenHex          string
	publicMirror      bool
	dedicatedExplorer bool
	privateHandler    *swappableHTTPHandler
	publicHandler     *swappableHTTPHandler
	explorerHandler   *swappableHTTPHandler
	verifyCtx         context.Context
	verifyCancel      context.CancelFunc
	verifyDone        chan struct{}
}

// Mirror returns the gateway-owned public mirror server when the spectator
// runtime has finished verification and started serving.
func (runtime *PublicSpectatorRuntime) Mirror() *PublicMirrorServer {
	if runtime == nil {
		return nil
	}
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	return runtime.mirror
}

// State reports the lifecycle state of the spectator runtime.
func (runtime *PublicSpectatorRuntime) State() models.PublicMirrorState {
	if runtime == nil {
		return ""
	}
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	return runtime.state
}

// Health returns a safe unauthenticated summary of the mirror verification and
// serving state for /health, or nil if the runtime has not been started.
func (runtime *PublicSpectatorRuntime) Health() *models.HealthPublicMirror {
	if runtime == nil {
		return nil
	}
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	if runtime.state == "" {
		return nil
	}
	return &models.HealthPublicMirror{
		State: runtime.state,
		Stage: runtime.stage,
	}
}

// WaitReady blocks until background mirror verification finishes or ctx is
// cancelled. Returns the verification error when verification failed.
func (runtime *PublicSpectatorRuntime) WaitReady(ctx context.Context) error {
	if runtime == nil {
		return nil
	}
	runtime.mu.Lock()
	done := runtime.verifyDone
	err := runtime.verifyErr
	runtime.mu.Unlock()
	if done == nil {
		return err
	}
	select {
	case <-done:
		runtime.mu.Lock()
		defer runtime.mu.Unlock()
		return runtime.verifyErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (runtime *PublicSpectatorRuntime) setStage(stage string) {
	runtime.mu.Lock()
	if runtime.state == models.PublicMirrorStateVerifying {
		runtime.stage = stage
	}
	runtime.mu.Unlock()
}

func (runtime *PublicSpectatorRuntime) unavailableHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status := runtime.Health()
		if status == nil {
			status = &models.HealthPublicMirror{State: models.PublicMirrorStateVerifying}
		}
		if status.State == models.PublicMirrorStateVerifying {
			w.Header().Set("Retry-After", "5")
		}
		w.Header().Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)
		w.Header().Set(constants.HeaderCacheControl, "no-store")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(status)
	})
}

// NewPublicSpectatorRuntime prepares the gateway-owned public spectator stack.
func NewPublicSpectatorRuntime(cfg PublicSpectatorConfig, fileSvc fs.RuntimeFileService, ks *keystore.Keystore, logger *slog.Logger) (*PublicSpectatorRuntime, error) {
	if ks == nil {
		return nil, fmt.Errorf("public spectator: %w: keystore", constants.ErrMissingRequiredField)
	}
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.PrivateListenAddress == "" {
		cfg.PrivateListenAddress = DefaultPublicSpectatorConfig().PrivateListenAddress
	}
	if cfg.PublicListenAddress == "" {
		cfg.PublicListenAddress = DefaultPublicSpectatorConfig().PublicListenAddress
	}
	if err := ValidatePublicMirrorListenAddresses(cfg.PrivateListenAddress, cfg.PublicListenAddress, cfg.AllowContainerBind); err != nil {
		return nil, err
	}
	if err := ValidatePublicExplorerListenAddress(cfg.ExplorerListenAddress, cfg.PrivateListenAddress, cfg.PublicListenAddress, cfg.AllowContainerBind); err != nil {
		return nil, err
	}
	return &PublicSpectatorRuntime{
		cfg:       cfg,
		fileSvc:   fileSvc,
		keystore:  ks,
		logger:    logger,
		openStore: OpenPublicMirrorStoreWithProgress,
	}, nil
}

// Start binds listeners, verifies the mirror store synchronously, and begins
// serving verified public content and ingest routes before returning.
func (runtime *PublicSpectatorRuntime) Start(ctx context.Context) error {
	prepared, err := runtime.prepareStart(ctx)
	if err != nil {
		return err
	}
	if prepared == nil {
		return nil
	}
	if err := runtime.finishVerification(prepared.verifyCtx, ctx, prepared); err != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = runtime.Stop(stopCtx)
		return err
	}
	return nil
}

// StartAsync binds listeners and validates feed configuration/secrets
// synchronously, serves 503 fail-closed responses on mirror routes while
// verifying the mirror store in the background, and atomically swaps in the
// verified handlers once verification succeeds.
func (runtime *PublicSpectatorRuntime) StartAsync(ctx context.Context) error {
	prepared, err := runtime.prepareStart(ctx)
	if err != nil {
		return err
	}
	if prepared == nil {
		return nil
	}
	go func() {
		_ = runtime.finishVerification(prepared.verifyCtx, ctx, prepared)
	}()
	return nil
}

func (runtime *PublicSpectatorRuntime) prepareStart(ctx context.Context) (*preparedPublicSpectator, error) {
	if runtime == nil {
		return nil, fmt.Errorf("public spectator: %w", constants.ErrMissingRequiredField)
	}
	runtime.mu.Lock()
	if runtime.started || runtime.running {
		runtime.mu.Unlock()
		return nil, nil
	}
	runtime.mu.Unlock()

	// Bind the mirror listeners first so port 0 is assigned atomically by the
	// kernel and held before feed and explorer origins are materialized, and so
	// port conflicts fail startup immediately.
	publicMirror := !runtime.cfg.PublicMirrorDisabled
	dedicatedExplorer := shouldServeDedicatedExplorer(runtime.cfg)
	privateListener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", runtime.cfg.PrivateListenAddress)
	if err != nil {
		return nil, fmt.Errorf("public spectator mirror-private: listen %s: %w", runtime.cfg.PrivateListenAddress, err)
	}
	started := false
	defer func() {
		if !started {
			_ = privateListener.Close()
		}
	}()
	runtime.cfg.PrivateListenAddress = privateListener.Addr().String()

	var publicListener net.Listener
	if publicMirror {
		publicListener, err = (&net.ListenConfig{}).Listen(ctx, "tcp", runtime.cfg.PublicListenAddress)
		if err != nil {
			return nil, fmt.Errorf("public spectator mirror-public: listen %s: %w", runtime.cfg.PublicListenAddress, err)
		}
		defer func() {
			if !started {
				_ = publicListener.Close()
			}
		}()
		runtime.cfg.PublicListenAddress = publicListener.Addr().String()
		if !dedicatedExplorer && strings.TrimSpace(runtime.cfg.ExplorerListenAddress) != "" {
			runtime.cfg.ExplorerListenAddress = runtime.cfg.PublicListenAddress
		}
	} else {
		runtime.cfg.PublicListenAddress = ""
	}

	var explorerListener net.Listener
	if dedicatedExplorer {
		explorerListener, err = (&net.ListenConfig{}).Listen(ctx, "tcp", runtime.cfg.ExplorerListenAddress)
		if err != nil {
			return nil, fmt.Errorf("public spectator explorer: listen %s: %w", runtime.cfg.ExplorerListenAddress, err)
		}
		defer func() {
			if !started {
				_ = explorerListener.Close()
			}
		}()
		runtime.cfg.ExplorerListenAddress = explorerListener.Addr().String()
	}

	privateMirrorOrigin := "http://" + runtime.cfg.PrivateListenAddress
	exportConfig, err := ReadPublicExportConfig(ctx, runtime.fileSvc)
	if errors.Is(err, constants.ErrPublicFeedConfigRequired) && errors.Is(err, constants.ErrNotFound) {
		sourceID := strings.TrimSpace(runtime.cfg.SourceID)
		if sourceID == "" {
			sourceID = defaultPublicSpectatorSourceID
		}
		origin := strings.TrimSpace(privateMirrorOrigin)
		if origin == "" {
			origin = fmt.Sprintf("http://127.0.0.1:%d", constants.PublicSpectatorPrivatePort)
		}
		exportConfig, err = InitializeLocalPublicFeed(ctx, runtime.fileSvc, runtime.keystore, sourceID, origin)
	}
	if err != nil {
		return nil, fmt.Errorf("public spectator: load or initialize feed: %w", err)
	}
	if exportConfig.MirrorOrigin == "" {
		exportConfig.MirrorOrigin = "http://" + runtime.cfg.PrivateListenAddress
	} else if _, port, splitErr := net.SplitHostPort(runtime.cfg.PrivateListenAddress); splitErr == nil {
		expectedPrivate := "http://" + runtime.cfg.PrivateListenAddress
		expectedLocalhost := fmt.Sprintf("http://localhost:%s", port)
		if exportConfig.MirrorOrigin != expectedPrivate && exportConfig.MirrorOrigin != expectedLocalhost {
			runtime.logger.Warn("Public feed mirror origin does not match gateway private listener",
				"mirror_origin", exportConfig.MirrorOrigin,
				"private_listen", runtime.cfg.PrivateListenAddress)
		}
	}

	keySeed, err := ReadPublicSecret(ctx, runtime.fileSvc, runtime.keystore, constants.PublicFeedSigningKeyPath, pqcrypto.SeedSize, constants.ErrPublicFeedSigningKeyRequired)
	if err != nil {
		return nil, fmt.Errorf("public spectator: %w", err)
	}
	privateKey, err := pqcrypto.NewPrivateKeyFromSeed(keySeed)
	if err != nil {
		return nil, fmt.Errorf("public spectator: %w", err)
	}
	token, err := ReadPublicSecret(ctx, runtime.fileSvc, runtime.keystore, constants.PublicFeedIngestTokenPath, constants.PublicFeedIngestTokenBytes, constants.ErrPublicFeedIngestTokenRequired)
	if err != nil {
		return nil, fmt.Errorf("public spectator: %w", err)
	}

	if _, assetsErr := resolveEvalExplorerFS(runtime.cfg.ExplorerRoot); assetsErr != nil {
		runtime.logger.Warn("Evaluation explorer static assets unavailable", "error", assetsErr)
	}

	unavail := runtime.unavailableHandler()
	privateHandler := newSwappableHTTPHandler(unavail)
	runtime.privateServer = newPublicMirrorHTTPServer(runtime.cfg.PrivateListenAddress, privateHandler, runtime.logger.With("server", "mirror-private"))

	var publicHandler *swappableHTTPHandler
	if publicMirror {
		publicHandler = newSwappableHTTPHandler(unavail)
		runtime.publicServer = newPublicMirrorHTTPServer(runtime.cfg.PublicListenAddress, publicHandler, runtime.logger.With("server", "mirror-public"))
	}
	var explorerHandler *swappableHTTPHandler
	if dedicatedExplorer {
		explorerHandler = newSwappableHTTPHandler(unavail)
		runtime.explorerServer = newPublicMirrorHTTPServer(runtime.cfg.ExplorerListenAddress, explorerHandler, runtime.logger.With("server", "explorer"))
	}

	verifyCtx, verifyCancel := context.WithCancel(ctx)
	verifyDone := make(chan struct{})

	runtime.mu.Lock()
	runtime.started = true
	runtime.stopped = false
	runtime.state = models.PublicMirrorStateVerifying
	runtime.stage = "feed"
	runtime.verifyErr = nil
	runtime.verifyCancel = verifyCancel
	runtime.verifyDone = verifyDone
	runtime.mu.Unlock()

	type spectatorListener struct {
		server   *http.Server
		label    string
		listener net.Listener
	}
	bound := []spectatorListener{
		{server: runtime.privateServer, label: "mirror-private", listener: privateListener},
	}
	if runtime.publicServer != nil {
		bound = append(bound, spectatorListener{server: runtime.publicServer, label: "mirror-public", listener: publicListener})
	}
	if runtime.explorerServer != nil {
		bound = append(bound, spectatorListener{server: runtime.explorerServer, label: "explorer", listener: explorerListener})
	}

	errCh := make(chan error, len(bound))
	for _, surface := range bound {
		go func() {
			runtime.logger.Info("Public spectator listener started", "surface", surface.label, "addr", surface.server.Addr)
			if serveErr := surface.server.Serve(surface.listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
				errCh <- fmt.Errorf("public spectator %s: %w", surface.label, serveErr)
			}
		}()
	}

	started = true
	go func() {
		select {
		case serveErr := <-errCh:
			if serveErr != nil {
				runtime.logger.Error("Public spectator listener failed", "error", serveErr)
			}
		case <-ctx.Done():
		}
	}()

	return &preparedPublicSpectator{
		exportConfig:      exportConfig,
		privateKey:        privateKey,
		tokenHex:          hex.EncodeToString(token),
		publicMirror:      publicMirror,
		dedicatedExplorer: dedicatedExplorer,
		privateHandler:    privateHandler,
		publicHandler:     publicHandler,
		explorerHandler:   explorerHandler,
		verifyCtx:         verifyCtx,
		verifyCancel:      verifyCancel,
		verifyDone:        verifyDone,
	}, nil
}

func (runtime *PublicSpectatorRuntime) finishVerification(verifyCtx, runtimeCtx context.Context, prepared *preparedPublicSpectator) error {
	defer close(prepared.verifyDone)
	defer prepared.verifyCancel()

	fail := func(err error) error {
		runtime.mu.Lock()
		runtime.state = models.PublicMirrorStateFailed
		runtime.stage = ""
		runtime.verifyErr = err
		runtime.mu.Unlock()
		runtime.logger.Error("Public mirror verification failed; mirror stays fail-closed", "error", err)
		return err
	}

	openFn := runtime.openStore
	if openFn == nil {
		openFn = OpenPublicMirrorStoreWithProgress
	}
	store, err := openFn(verifyCtx, runtime.fileSvc, runtime.logger, runtime.setStage)
	if err != nil {
		return fail(fmt.Errorf("public spectator: %w", err))
	}
	verified := false
	defer func() {
		if !verified {
			_ = store.Close()
		}
	}()

	mirror, err := NewPublicMirrorServer(runtime.logger, store, PublicMirrorConfig{
		TrustedProxyCIDRs:   runtime.cfg.TrustedProxyCIDRs,
		DetailReleaseSeries: runtime.cfg.DetailReleaseSeries,
	})
	if err != nil {
		return fail(err)
	}
	mirror.SetIngestAuthToken(prepared.tokenHex)
	if err := mirror.RegisterSourceKey(verifyCtx, prepared.exportConfig.SourceID, prepared.exportConfig.SigningKeyID, prepared.privateKey.PublicKey()); err != nil {
		return fail(fmt.Errorf("public spectator: register source key: %w", err))
	}

	publisher := NewPublicPublisherService(nil, runtime.fileSvc, runtime.logger, prepared.exportConfig, prepared.privateKey, prepared.exportConfig.SigningKeyID)
	publisher.SetIngestAuthToken(prepared.tokenHex)
	publisher.SetMirrorOrigin("http://" + runtime.cfg.PrivateListenAddress)
	// The publisher's own signed batches land in this store, so assignment
	// audit databases are built from the rows it holds.
	publisher.SetAssignmentEventSource(store)
	// Run bundles are built from the same accepted rows.
	publisher.SetRunBundleSource(store)
	// The mirror holds no signing key, so its own pointer is signed through the
	// colocated publisher.
	mirror.SetPointerSigner(publisher.SignFeedPointer)

	retransmitCtx, retransmitCancel := context.WithCancel(runtimeCtx)
	retransmitDone := make(chan struct{})

	runtime.mu.Lock()
	if runtime.stopped {
		runtime.mu.Unlock()
		retransmitCancel()
		return context.Canceled
	}
	verified = true
	runtime.store = store
	runtime.mirror = mirror
	runtime.publisher = publisher
	runtime.retransmitCancel = retransmitCancel
	runtime.retransmitDone = retransmitDone
	runtime.running = true
	runtime.state = models.PublicMirrorStateReady
	runtime.stage = ""

	prepared.privateHandler.Set(mirror.IngestHandler())
	if prepared.publicMirror && prepared.publicHandler != nil {
		// The public mirror copies the local feed and explorer for anonymous
		// visitors. Behind a tunnel its runtime.json names the public base URL.
		mirrorOrigin := resolveEvalExplorerMirrorOrigin(runtime.cfg.PublicBaseURL, runtime.cfg.PublicListenAddress)
		prepared.publicHandler.Set(runtime.feedHandler(mirror, mirrorOrigin))
	}
	if prepared.dedicatedExplorer && prepared.explorerHandler != nil {
		// The explorer listener serves the feed itself, so the explorer reads
		// from the origin that served it and needs no public mirror. It never
		// names the Gateway public base URL, which fronts approval links.
		prepared.explorerHandler.Set(runtime.feedHandler(mirror, ""))
	}
	runtime.mu.Unlock()

	go func() {
		defer close(retransmitDone)
		runtime.runPublisherRetransmitLoop(retransmitCtx, publisher)
	}()
	if prepared.publicMirror {
		runtime.startBucketPublisher(runtimeCtx, prepared.exportConfig, mirror, publisher)
	}
	runtime.logger.Info("Public spectator stack verified and ready",
		"mirror_private", runtime.cfg.PrivateListenAddress,
		"explorer", runtime.cfg.ExplorerListenAddress,
		"mirror_public", runtime.cfg.PublicListenAddress)
	return nil
}

// Serve starts the spectator listeners and blocks until ctx is cancelled.
func (runtime *PublicSpectatorRuntime) Serve(ctx context.Context) error {
	if err := runtime.Start(ctx); err != nil {
		return err
	}
	<-ctx.Done()
	stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return runtime.Stop(stopCtx)
}

// Stop shuts down mirror and explorer listeners and cancels any in-flight
// background verification.
func (runtime *PublicSpectatorRuntime) Stop(ctx context.Context) error {
	if runtime == nil {
		return nil
	}
	runtime.mu.Lock()
	if !runtime.started && !runtime.running {
		runtime.mu.Unlock()
		return nil
	}
	runtime.stopped = true
	verifyCancel := runtime.verifyCancel
	verifyDone := runtime.verifyDone
	runtime.mu.Unlock()

	if verifyCancel != nil {
		verifyCancel()
	}
	if verifyDone != nil {
		<-verifyDone
	}

	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	runtime.running = false
	runtime.started = false
	store := runtime.store
	runtime.store = nil
	mirror := runtime.mirror
	runtime.mirror = nil
	runtime.publisher = nil
	bucketCancel, bucketDone := runtime.bucketCancel, runtime.bucketDone
	runtime.bucketCancel, runtime.bucketDone = nil, nil
	retransmitCancel, retransmitDone := runtime.retransmitCancel, runtime.retransmitDone
	runtime.retransmitCancel, runtime.retransmitDone = nil, nil
	servers := []*http.Server{runtime.privateServer, runtime.publicServer, runtime.explorerServer}
	runtime.privateServer, runtime.publicServer, runtime.explorerServer = nil, nil, nil

	shutdownCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// The bucket publisher and retransmit loop read the store, so they stop
	// before the store closes.
	if bucketCancel != nil {
		bucketCancel()
		<-bucketDone
	}
	if retransmitCancel != nil {
		retransmitCancel()
		<-retransmitDone
	}
	var errs []error
	if mirror != nil {
		mirror.CloseStreams()
	}
	for _, server := range servers {
		if server == nil {
			continue
		}
		if err := server.Shutdown(shutdownCtx); err != nil {
			errs = append(errs, fmt.Errorf("public spectator: shutdown %s: %w", server.Addr, err))
		}
	}
	if store != nil {
		if err := store.Close(); err != nil {
			errs = append(errs, fmt.Errorf("public spectator: close mirror store: %w", err))
		}
	}
	return errors.Join(errs...)
}

// Running reports whether the spectator listeners have completed verification
// and are serving live feed traffic.
func (runtime *PublicSpectatorRuntime) Running() bool {
	if runtime == nil {
		return false
	}
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	return runtime.running
}

// Publisher returns the in-process publisher used for outbox retransmit.
func (runtime *PublicSpectatorRuntime) Publisher() *PublicPublisherService {
	if runtime == nil {
		return nil
	}
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	return runtime.publisher
}

// PublicListenAddress returns the anonymous public mirror listen address, or
// empty when the public mirror is disabled.
func (runtime *PublicSpectatorRuntime) PublicListenAddress() string {
	if runtime == nil {
		return ""
	}
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	return runtime.cfg.PublicListenAddress
}

// startBucketPublisher starts the bucket publisher when the export configuration
// names a bucket. A failure here leaves the mirror serving and is logged, so a
// root with missing credentials keeps starting.
func (runtime *PublicSpectatorRuntime) startBucketPublisher(ctx context.Context, exportConfig models.PublicExportConfig, mirror *PublicMirrorServer, publisher *PublicPublisherService) {
	if !exportConfig.Enabled || exportConfig.Bucket == nil {
		return
	}
	creds, err := ReadPublicBucketCredentials(ctx, runtime.fileSvc, runtime.keystore)
	if err != nil {
		runtime.logger.Error("Public bucket publishing disabled", "error", err)
		return
	}
	bucket, err := newPublicBucketPublisher(ctx, *exportConfig.Bucket, exportConfig.SourceID, mirror, publisher.SignFeedPointer,
		newPublicBucketHTTPClient(*exportConfig.Bucket, creds), newPublicCloudflarePurger(*exportConfig.Bucket, creds), runtime.fileSvc, runtime.logger)
	if err != nil {
		runtime.logger.Error("Public bucket publishing disabled", "error", err)
		return
	}
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	runtime.mu.Lock()
	if runtime.stopped {
		runtime.mu.Unlock()
		cancel()
		return
	}
	runtime.bucketCancel, runtime.bucketDone = cancel, done
	runtime.mu.Unlock()
	go func() {
		defer close(done)
		bucket.Run(loopCtx)
	}()
}

// feedHandler serves the feed's anonymous reads and, when its static assets
// are available, the evaluation explorer from one origin. configuredOrigin is
// passed to NewEvalExplorerHandler.
func (runtime *PublicSpectatorRuntime) feedHandler(mirror *PublicMirrorServer, configuredOrigin string) http.Handler {
	explorer, err := NewEvalExplorerHandler(runtime.cfg.ExplorerRoot, configuredOrigin)
	if err != nil {
		return mirror.PublicHandler()
	}
	return combinePublicSpectatorHandler(mirror.PublicHandler(), explorer)
}

// shouldServeDedicatedExplorer reports whether the explorer gets its own
// listener. It shares the public mirror listener only when both name the same
// address and the public mirror runs.
func shouldServeDedicatedExplorer(cfg PublicSpectatorConfig) bool {
	if strings.TrimSpace(cfg.ExplorerListenAddress) == "" {
		return false
	}
	return cfg.PublicMirrorDisabled || !sameListenAddress(cfg.ExplorerListenAddress, cfg.PublicListenAddress)
}

func (runtime *PublicSpectatorRuntime) runPublisherRetransmitLoop(ctx context.Context, publisher *PublicPublisherService) {
	if publisher == nil {
		return
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := publisher.RetransmitOutbox(ctx); err != nil {
				runtime.logger.Debug("Public publisher retransmit", "error", err)
			}
		}
	}
}

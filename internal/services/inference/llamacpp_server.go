// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package inference

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/proctree"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/logging"
)

// LlamaCppServer supervises the loopback llama-server router an Inference
// Operator runs with --inference-llamacpp-managed.
//
// The router runs in its own process tree with an explicit environment and a
// per-server key it reads from a private key file. A request reaches the
// router only through DialContext, which refuses unless the current child has
// proven ready and is ours: /health answers, and /models refuses a request
// without the key and accepts one with it. The supervisor restarts a router
// that exits unexpectedly, with bounded exponential backoff, and never stops
// the Operator. Close stops the router and every process it started.
type LlamaCppServer struct {
	bin       string
	modelRoot string
	addr      string
	tuning    []string
	key       string
	fileSvc   fs.RuntimeFileService
	logger    *slog.Logger
	probe     *http.Client
	dialer    net.Dialer

	mu      sync.Mutex
	ready   bool
	started bool
	closed  bool
	cancel  context.CancelFunc
	scratch string
	wg      sync.WaitGroup
	// generation counts the routers that became ready; Restart waits for it
	// to pass the generation it replaced.
	generation int
	// conns counts connections DialContext handed out and not yet closed.
	conns int
	// idle, when set, is closed once conns reaches zero.
	idle chan struct{}
	// restarting closes the dial gate while Restart drains and replaces the
	// router.
	restarting bool
	// restartReq carries a restart to the supervisor while a ready router
	// serves; done is closed by Close.
	restartReq chan struct{}
	done       chan struct{}
	// restartMu serializes Restart calls.
	restartMu sync.Mutex
}

// NewLlamaCppServer validates a managed llama.cpp config and creates the
// server's key. It starts no goroutine, process, or socket; Start does.
func NewLlamaCppServer(cfg config.InferenceConfig, fileSvc fs.RuntimeFileService, logger *slog.Logger) (*LlamaCppServer, error) {
	switch {
	case !cfg.LlamaCppManaged:
		return nil, fmt.Errorf("llamacpp_server: managed config: %w", constants.ErrMissingRequiredField)
	case cfg.LlamaCppServerBin == "":
		return nil, fmt.Errorf("llamacpp_server: server binary: %w", constants.ErrMissingRequiredField)
	case cfg.LlamaCppModelRoot == "":
		return nil, fmt.Errorf("llamacpp_server: model root: %w", constants.ErrMissingRequiredField)
	case cfg.LlamaCppPort < 1 || cfg.LlamaCppPort > 65535:
		return nil, fmt.Errorf("llamacpp_server: port: %w", constants.ErrMissingRequiredField)
	case fileSvc == nil:
		return nil, fmt.Errorf("llamacpp_server: file service: %w", constants.ErrMissingRequiredField)
	case logger == nil:
		return nil, fmt.Errorf("llamacpp_server: logger: %w", constants.ErrMissingRequiredField)
	}
	if err := cfg.LlamaCppTuning.Validate(); err != nil {
		return nil, fmt.Errorf("llamacpp_server: %w", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("llamacpp_server: generate key: %w", err)
	}
	probeTransport := http.DefaultTransport.(*http.Transport).Clone()
	probeTransport.Proxy = nil
	probeTransport.DisableKeepAlives = true
	return &LlamaCppServer{
		bin:        cfg.LlamaCppServerBin,
		modelRoot:  cfg.LlamaCppModelRoot,
		addr:       net.JoinHostPort(constants.LocalhostIP, strconv.Itoa(cfg.LlamaCppPort)),
		tuning:     cfg.LlamaCppTuning.ServerArgs(),
		key:        hex.EncodeToString(key),
		fileSvc:    fileSvc,
		logger:     logger,
		probe:      &http.Client{Timeout: constants.InferenceLlamaCppProbeTimeout, Transport: probeTransport},
		restartReq: make(chan struct{}),
		done:       make(chan struct{}),
	}, nil
}

// Headers returns the headers every request to the router carries: the
// server's key as a bearer token.
func (s *LlamaCppServer) Headers() http.Header {
	headers := http.Header{}
	headers.Set(constants.HeaderAuthorization, constants.BearerScheme+s.key)
	return headers
}

// DialContext connects to the router, and only while the current child is
// ready and no Restart is under way. Otherwise it fails closed with
// ErrInferenceBackendUnavailable. The requested address is ignored: a managed
// client reaches only this router. Every connection it returns is counted
// until it is closed, so Restart can wait for in-flight requests.
func (s *LlamaCppServer) DialContext(ctx context.Context, network, _ string) (net.Conn, error) {
	s.mu.Lock()
	if !s.ready || s.restarting {
		s.mu.Unlock()
		return nil, fmt.Errorf("llamacpp_server: router not ready: %w", constants.ErrInferenceBackendUnavailable)
	}
	s.conns++
	s.mu.Unlock()
	conn, err := s.dialer.DialContext(ctx, network, s.addr)
	if err != nil {
		s.releaseConn()
		return nil, err
	}
	return &llamaCppConn{Conn: conn, release: s.releaseConn}, nil
}

// releaseConn uncounts one connection and wakes a Restart waiting for none.
func (s *LlamaCppServer) releaseConn() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conns--
	if s.conns == 0 && s.idle != nil {
		close(s.idle)
		s.idle = nil
	}
}

// llamaCppConn is a router connection counted until its first Close.
type llamaCppConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *llamaCppConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}

// Restart replaces a serving router with a new one, so it registers models
// added to the model root since it started. It closes the dial gate at once
// (new requests fail closed with ErrInferenceBackendUnavailable), waits until
// every connection DialContext handed out is closed, has the supervisor stop
// the router and start the next one without backoff, and returns once that
// router is ready. ctx bounds every wait; on its expiry the gate reopens for
// whichever router is ready. It fails closed before Start and after Close.
func (s *LlamaCppServer) Restart(ctx context.Context) error {
	s.restartMu.Lock()
	defer s.restartMu.Unlock()
	s.mu.Lock()
	if !s.started || s.closed {
		s.mu.Unlock()
		return fmt.Errorf("llamacpp_server: restart: not running: %w", constants.ErrInferenceBackendUnavailable)
	}
	s.restarting = true
	replaced := s.generation
	var idle chan struct{}
	if s.conns > 0 {
		idle = make(chan struct{})
		s.idle = idle
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.restarting = false
		s.idle = nil
		s.mu.Unlock()
	}()
	s.logger.Info("Managed llama-server restart requested")

	if idle != nil {
		select {
		case <-idle:
		case <-s.done:
			return fmt.Errorf("llamacpp_server: restart: drain connections: closed: %w", constants.ErrInferenceBackendUnavailable)
		case <-ctx.Done():
			return fmt.Errorf("llamacpp_server: restart: drain connections: %w: %w", constants.ErrInferenceBackendUnavailable, ctx.Err())
		}
	}
	select {
	case s.restartReq <- struct{}{}:
	case <-s.done:
		return fmt.Errorf("llamacpp_server: restart: closed: %w", constants.ErrInferenceBackendUnavailable)
	case <-ctx.Done():
		return fmt.Errorf("llamacpp_server: restart: no serving router: %w: %w", constants.ErrInferenceBackendUnavailable, ctx.Err())
	}
	ticker := time.NewTicker(constants.InferenceLlamaCppReadyPollInterval)
	defer ticker.Stop()
	for {
		s.mu.Lock()
		replacedReady := s.ready && s.generation > replaced
		s.mu.Unlock()
		if replacedReady {
			return nil
		}
		select {
		case <-ticker.C:
		case <-s.done:
			return fmt.Errorf("llamacpp_server: restart: await new router: closed: %w", constants.ErrInferenceBackendUnavailable)
		case <-ctx.Done():
			return fmt.Errorf("llamacpp_server: restart: await new router: %w: %w", constants.ErrInferenceBackendUnavailable, ctx.Err())
		}
	}
}

// backendOptions are the LlamaCppBackend options of a managed provider.
func (s *LlamaCppServer) backendOptions() LlamaCppBackendOptions {
	return LlamaCppBackendOptions{Headers: s.Headers(), DialContext: s.DialContext, RefreshRouter: s.Restart}
}

// Start starts the supervisor goroutine and returns without waiting for the
// router to become ready. Cancelling ctx or calling Close stops it.
func (s *LlamaCppServer) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("llamacpp_server: start after close: %w", constants.ErrInferenceBackendUnavailable)
	}
	if s.started {
		return nil
	}
	s.started = true
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.supervise(runCtx)
	}()
	return nil
}

// Close stops the supervisor and the router, waits until no process from
// the router's tree is running, and removes the key file's scratch
// directory. It is idempotent and safe before Start.
func (s *LlamaCppServer) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.ready = false
	cancel := s.cancel
	close(s.done)
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
	s.probe.CloseIdleConnections()
	if s.scratch != "" {
		if err := s.fileSvc.RemoveAll(context.Background(), s.scratch); err != nil {
			return fmt.Errorf("llamacpp_server: remove scratch directory: %w", err)
		}
	}
	return nil
}

// clearReady closes the dial gate until the next router becomes ready.
func (s *LlamaCppServer) clearReady() {
	s.mu.Lock()
	s.ready = false
	s.mu.Unlock()
}

// supervise runs the router until ctx is cancelled, restarting it after
// every exit with bounded exponential backoff.
func (s *LlamaCppServer) supervise(ctx context.Context) {
	var backoff time.Duration
	for restarts := 0; ; restarts++ {
		readyFor, requested, err := s.runOnce(ctx, restarts)
		if ctx.Err() != nil {
			return
		}
		if requested {
			// A requested restart replaces a healthy router: no backoff.
			backoff = 0
			continue
		}
		if err != nil {
			s.logger.Warn("Managed llama-server did not start", slog.Int("restart_count", restarts), logging.ErrorKind(err))
		}
		backoff = llamaCppRestartBackoff(backoff, readyFor)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}

// llamaCppRestartBackoff returns the delay before the next restart: the
// initial backoff after a router that stayed ready for
// InferenceLlamaCppRestartStableReady (or before the first restart), otherwise
// double the previous delay, capped at InferenceLlamaCppRestartMaxBackoff.
func llamaCppRestartBackoff(previous, readyFor time.Duration) time.Duration {
	if previous == 0 || readyFor >= constants.InferenceLlamaCppRestartStableReady {
		return constants.InferenceLlamaCppRestartInitialBackoff
	}
	return min(previous*2, constants.InferenceLlamaCppRestartMaxBackoff)
}

// llamaCppSpawn is one running router child.
type llamaCppSpawn struct {
	cmd     *exec.Cmd
	tree    *proctree.Tree
	waitCh  <-chan error
	keyFile string
	stderr  *llamaCppStderr
	drained chan struct{}
	reaped  sync.Once
}

// runOnce spawns one router, waits for it to become ready, serves until it
// exits, Restart asks for a new one, or ctx is cancelled, and leaves no
// process from its tree running. It returns how long the router was ready and
// whether Restart stopped it.
func (s *LlamaCppServer) runOnce(ctx context.Context, restarts int) (time.Duration, bool, error) {
	child, err := s.spawn(ctx)
	if err != nil {
		return 0, false, err
	}
	pid := child.cmd.Process.Pid
	s.logger.Info("Managed llama-server started", slog.Int("pid", pid), slog.Int("restart_count", restarts))
	defer s.reap(child)

	spawnedAt := time.Now()
	cause, exited, exitErr := s.awaitReady(ctx, child)
	if ctx.Err() != nil {
		s.stop(child, exited)
		return 0, false, nil
	}
	if cause != "" {
		s.logger.Warn("Managed llama-server not ready", slog.Int("pid", pid), slog.String("exit_cause", string(cause)), slog.Int("restart_count", restarts))
		if !exited {
			_ = child.tree.Kill()
			<-child.waitCh
		}
		return 0, false, nil
	}
	if exited {
		s.reap(child)
		s.logExit(child, pid, restarts, exitErr)
		return 0, false, nil
	}

	readyAt := time.Now()
	s.removeKeyFile(child)
	s.mu.Lock()
	s.ready = true
	s.generation++
	s.mu.Unlock()
	s.logger.Info("Managed llama-server ready", slog.Int("pid", pid), slog.Int64("ready_ms", readyAt.Sub(spawnedAt).Milliseconds()), slog.String("compute_backend", string(child.stderr.compute())))

	requested := false
	select {
	case err := <-child.waitCh:
		s.clearReady()
		s.reap(child)
		s.logExit(child, pid, restarts, err)
	case <-s.restartReq:
		requested = true
		s.clearReady()
		s.stop(child, false)
		s.logger.Info("Managed llama-server stopped for restart", slog.Int("pid", pid), slog.Int("restart_count", restarts))
	case <-ctx.Done():
		s.clearReady()
		s.stop(child, false)
	}
	return time.Since(readyAt), requested, nil
}

// spawn writes a fresh key file and starts the router in its own tree.
func (s *LlamaCppServer) spawn(ctx context.Context) (*llamaCppSpawn, error) {
	if s.scratch == "" {
		scratch, err := s.fileSvc.MkdirTemp(ctx, constants.LlamaCppServerScratchPattern)
		if err != nil {
			return nil, fmt.Errorf("llamacpp_server: scratch directory: %w", err)
		}
		s.mu.Lock()
		s.scratch = scratch
		s.mu.Unlock()
	}
	dirs, err := s.childDirs(ctx)
	if err != nil {
		return nil, err
	}
	keyFile := filepath.Join(s.scratch, constants.LlamaCppServerKeyFilename)
	// llama-server reads one key per line and does not trim it.
	if err := s.fileSvc.WriteFile(ctx, keyFile, []byte(s.key+"\n"), constants.PermFilePrivate); err != nil {
		return nil, fmt.Errorf("llamacpp_server: write key file: %w", err)
	}
	host, port, _ := net.SplitHostPort(s.addr)
	// The router passes its argv to every model worker, so the tuning applies
	// to each loaded model.
	args := append([]string{
		"--models-dir", s.modelRoot,
		"--host", host,
		"--port", port,
		"--jinja",
		"--api-key-file", s.fileSvc.Resolve(keyFile),
	}, s.tuning...)
	cmd := exec.Command(s.bin, args...) //nolint:gosec // the binary is resolved once at config load from an operator flag or PATH; the tuning is validated typed config
	cmd.Env = llamaCppServerChildEnv(os.Environ(), runtime.GOOS, dirs)
	// stderr is a pipe the supervisor owns: model workers inherit it, so an
	// exec-managed copy would make Wait block until every worker exits.
	stderrRead, stderrWrite, err := os.Pipe()
	if err != nil {
		_ = s.fileSvc.Remove(ctx, keyFile)
		return nil, fmt.Errorf("llamacpp_server: stderr pipe: %w", err)
	}
	cmd.Stderr = stderrWrite
	tree, waitCh, err := proctree.StartLocked(cmd, proctree.Options{HideWindow: true})
	_ = stderrWrite.Close()
	if err != nil {
		_ = stderrRead.Close()
		_ = s.fileSvc.Remove(ctx, keyFile)
		return nil, fmt.Errorf("llamacpp_server: start: %w", err)
	}
	child := &llamaCppSpawn{cmd: cmd, tree: tree, waitCh: waitCh, keyFile: keyFile, stderr: &llamaCppStderr{}, drained: make(chan struct{})}
	go func() {
		defer close(child.drained)
		defer func() { _ = stderrRead.Close() }()
		child.stderr.drain(stderrRead)
	}()
	return child, nil
}

// awaitReady polls the router until it is ready and ours, fails the identity
// check, exits, or InferenceLlamaCppReadyTimeout elapses. A non-empty cause
// means the router must be killed; exited reports that it already exited.
func (s *LlamaCppServer) awaitReady(ctx context.Context, child *llamaCppSpawn) (cause constants.LlamaCppExitCause, exited bool, exitErr error) {
	timeout := time.NewTimer(constants.InferenceLlamaCppReadyTimeout)
	defer timeout.Stop()
	ticker := time.NewTicker(constants.InferenceLlamaCppReadyPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", false, nil
		case err := <-child.waitCh:
			return "", true, err
		case <-timeout.C:
			return constants.LlamaCppExitNotReady, false, nil
		case <-ticker.C:
		}
		if !child.tree.Exists() {
			continue
		}
		ready, cause := s.probeIdentity(ctx)
		if cause != "" {
			return cause, false, nil
		}
		if ready {
			return "", false, nil
		}
	}
}

// probeIdentity checks once that the listener on the router port is our
// router: /health answers 200, /models refuses a request without the key
// (401) and accepts one with it (200). A listener that answers /models
// without the key, or refuses our key, is a foreign server holding the port.
func (s *LlamaCppServer) probeIdentity(ctx context.Context) (bool, constants.LlamaCppExitCause) {
	if s.probeStatus(ctx, "/health", false) != http.StatusOK {
		return false, ""
	}
	switch s.probeStatus(ctx, "/models", false) {
	case http.StatusUnauthorized:
	case http.StatusOK:
		return false, constants.LlamaCppExitPortInUse
	default:
		return false, ""
	}
	switch s.probeStatus(ctx, "/models", true) {
	case http.StatusOK:
		return true, ""
	case http.StatusUnauthorized:
		return false, constants.LlamaCppExitPortInUse
	default:
		return false, ""
	}
}

// probeStatus returns the status of one GET to the router port, or 0 when it
// does not answer.
func (s *LlamaCppServer) probeStatus(ctx context.Context, path string, withKey bool) int {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.addr+path, nil) //nolint:gosec // s.addr is the supervisor's own loopback router port; path is a constant
	if err != nil {
		return 0
	}
	if withKey {
		req.Header = s.Headers()
	}
	resp, err := s.probe.Do(req) //nolint:gosec // the request targets only the supervisor's own loopback router port
	if err != nil {
		return 0
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
	_ = resp.Body.Close()
	return resp.StatusCode
}

// stop terminates a running router, kills its tree after
// InferenceLlamaCppStopGrace, and waits for it to exit.
func (s *LlamaCppServer) stop(child *llamaCppSpawn, exited bool) {
	if exited {
		return
	}
	_ = child.tree.Terminate()
	grace := time.NewTimer(constants.InferenceLlamaCppStopGrace)
	defer grace.Stop()
	select {
	case <-child.waitCh:
	case <-grace.C:
		_ = child.tree.Kill()
		<-child.waitCh
	}
}

// reap kills whatever is left of an exited router's tree (model workers hold
// GPU memory and the stderr pipe), waits until none of it runs, and releases
// the tree, the stderr drain, and the key file. It runs once per child: an
// exit is reaped before it is logged, so the log sees all of stderr.
func (s *LlamaCppServer) reap(child *llamaCppSpawn) {
	child.reaped.Do(func() { s.reapOnce(child) })
}

func (s *LlamaCppServer) reapOnce(child *llamaCppSpawn) {
	s.clearReady()
	_ = child.tree.Kill()
	deadline := time.Now().Add(constants.InferenceLlamaCppStopGrace)
	for child.tree.Exists() && time.Now().Before(deadline) {
		time.Sleep(constants.InferenceLlamaCppReadyPollInterval / 10)
	}
	_ = child.tree.Close()
	<-child.drained
	s.removeKeyFile(child)
}

func (s *LlamaCppServer) removeKeyFile(child *llamaCppSpawn) {
	if err := s.fileSvc.Remove(context.Background(), child.keyFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.logger.Warn("Managed llama-server key file removal failed", logging.ErrorKind(err))
	}
}

func (s *LlamaCppServer) logExit(child *llamaCppSpawn, pid, restarts int, err error) {
	cause := child.stderr.exitCause()
	if cause == "" {
		cause = constants.LlamaCppExitExited
	}
	attrs := []any{slog.Int("pid", pid), slog.Int("exit_code", child.cmd.ProcessState.ExitCode()), slog.String("exit_cause", string(cause)), slog.Int("restart_count", restarts)}
	if err != nil {
		attrs = append(attrs, logging.ErrorKind(err))
	}
	s.logger.Warn("Managed llama-server exited", attrs...)
}

// llamaCppChildDirs are the absolute ztd-owned directories the router's
// environment names.
type llamaCppChildDirs struct {
	cache  string
	temp   string
	libDir string
}

// childDirs creates the router's cache and temporary directories under its
// scratch directory and returns their absolute paths. It runs before every
// spawn, so a restart recreates a directory removed while the Operator runs.
func (s *LlamaCppServer) childDirs(ctx context.Context) (llamaCppChildDirs, error) {
	cache := filepath.Join(s.scratch, constants.LlamaCppServerCacheDirname)
	temp := filepath.Join(s.scratch, constants.LlamaCppServerTempDirname)
	for _, dir := range []string{cache, temp} {
		if err := s.fileSvc.MkdirAll(ctx, dir, constants.PermDirPrivate); err != nil {
			return llamaCppChildDirs{}, fmt.Errorf("llamacpp_server: child directory: %w", err)
		}
	}
	return llamaCppChildDirs{
		cache:  s.fileSvc.Resolve(cache),
		temp:   s.fileSvc.Resolve(temp),
		libDir: filepath.Dir(s.bin),
	}, nil
}

// llamaCppServerChildEnv returns the router's environment. It inherits only
// the registered host keys a process needs to load and run, PATH and, on
// Windows, SYSTEMROOT, and pins every directory llama-server would otherwise
// derive from the user profile to the ztd-owned dirs: LLAMA_CACHE, which
// llama.cpp reads ahead of HF_HOME, XDG_CACHE_HOME, HOME, USERPROFILE, and
// LOCALAPPDATA for its own and its Hugging Face cache, and the temporary
// directory (TMP and TEMP on Windows, TMPDIR elsewhere). Without a cache
// directory a llama-server router exits at startup, and the profile keys that
// would name one are withheld, so the router never depends on them and never
// lists a host Hugging Face cache. A host value for a pinned key is dropped.
// No secret, endpoint, test, or inherited LLAMA_* variable reaches the router
// or the model workers it starts, which inherit its whole environment.
func llamaCppServerChildEnv(environ []string, goos string, dirs llamaCppChildDirs) []string {
	inherit := []constants.EnvVarKey{constants.EnvVar.Path}
	pinned := []string{string(constants.EnvVar.LlamaCache) + "=" + dirs.cache}
	if goos == "windows" {
		inherit = append(inherit, constants.EnvVar.SystemRoot)
		pinned = append(pinned,
			string(constants.EnvVar.Tmp)+"="+dirs.temp,
			string(constants.EnvVar.Temp)+"="+dirs.temp)
	} else {
		pinned = append(pinned, string(constants.EnvVar.TmpDir)+"="+dirs.temp)
		if goos == string(constants.PlatformAndroid) && dirs.libDir != "" {
			pinned = append(pinned, string(constants.EnvVar.LDLibraryPath)+"="+dirs.libDir)
		}
	}
	var env []string
	for _, entry := range environ {
		name, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		for _, key := range inherit {
			if name == string(key) || (goos == "windows" && strings.EqualFold(name, string(key))) {
				env = append(env, entry)
				break
			}
		}
	}
	return append(env, pinned...)
}

// llamaCppStderr classifies router stderr line by line into typed kinds. No
// line is retained, logged, or persisted.
type llamaCppStderr struct {
	mu      sync.Mutex
	cause   constants.LlamaCppExitCause
	backend constants.LlamaCppComputeBackend
}

// drain reads r to EOF, classifying each line; lines longer than
// InferenceLlamaCppStderrLineLimit are skipped.
func (e *llamaCppStderr) drain(r io.Reader) {
	reader := bufio.NewReaderSize(r, constants.InferenceLlamaCppStderrLineLimit)
	for {
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = reader.ReadSlice('\n')
			}
			line = nil
		}
		if len(line) > 0 {
			cause, backend := classifyLlamaCppStderr(string(line))
			e.mu.Lock()
			if cause != "" {
				e.cause = cause
			}
			if backend != "" {
				e.backend = backend
			}
			e.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (e *llamaCppStderr) exitCause() constants.LlamaCppExitCause {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cause
}

func (e *llamaCppStderr) compute() constants.LlamaCppComputeBackend {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.backend
}

// classifyLlamaCppStderr maps one router stderr line to an exit cause or a
// loaded compute backend. Unknown lines yield neither.
func classifyLlamaCppStderr(line string) (constants.LlamaCppExitCause, constants.LlamaCppComputeBackend) {
	lower := strings.ToLower(line)
	switch {
	case strings.Contains(lower, "couldn't bind"), strings.Contains(lower, "address already in use"):
		return constants.LlamaCppExitPortInUse, ""
	case strings.Contains(lower, "fail") && (strings.Contains(lower, "cache directory") || strings.Contains(lower, "%localappdata%") || strings.Contains(lower, "%appdata%")):
		// llama.cpp derives its cache and config directories from the
		// environment and aborts when it cannot. The router reports it as
		// "failed to initialize router models: ...", so this case comes first.
		return constants.LlamaCppExitEnvironment, ""
	case strings.Contains(lower, "failed to initialize router models"):
		// The router's only startup read is --models-dir: a missing or
		// unreadable directory aborts it with this line and exit code 1.
		return constants.LlamaCppExitBadModelsDir, ""
	case strings.Contains(lower, "models directory"), strings.Contains(lower, "--models-dir"), strings.Contains(lower, "models_dir"):
		if strings.Contains(lower, "fail") || strings.Contains(lower, "error") || strings.Contains(lower, "no such") || strings.Contains(lower, "not found") {
			return constants.LlamaCppExitBadModelsDir, ""
		}
	case strings.Contains(lower, "ggml_cuda_init"):
		return "", constants.LlamaCppComputeCUDA
	case strings.Contains(lower, "ggml_vulkan"):
		return "", constants.LlamaCppComputeVulkan
	case strings.Contains(lower, "ggml_metal"):
		return "", constants.LlamaCppComputeMetal
	case strings.Contains(lower, "loaded cpu backend"):
		return "", constants.LlamaCppComputeCPU
	}
	return "", ""
}

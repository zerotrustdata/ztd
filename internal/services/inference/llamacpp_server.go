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
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("llamacpp_server: generate key: %w", err)
	}
	probeTransport := http.DefaultTransport.(*http.Transport).Clone()
	probeTransport.Proxy = nil
	probeTransport.DisableKeepAlives = true
	return &LlamaCppServer{
		bin:       cfg.LlamaCppServerBin,
		modelRoot: cfg.LlamaCppModelRoot,
		addr:      net.JoinHostPort(constants.LocalhostIP, strconv.Itoa(cfg.LlamaCppPort)),
		key:       hex.EncodeToString(key),
		fileSvc:   fileSvc,
		logger:    logger,
		probe:     &http.Client{Timeout: constants.InferenceLlamaCppProbeTimeout, Transport: probeTransport},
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
// ready. Otherwise it fails closed with ErrInferenceBackendUnavailable. The
// requested address is ignored: a managed client reaches only this router.
func (s *LlamaCppServer) DialContext(ctx context.Context, network, _ string) (net.Conn, error) {
	s.mu.Lock()
	ready := s.ready
	s.mu.Unlock()
	if !ready {
		return nil, fmt.Errorf("llamacpp_server: router not ready: %w", constants.ErrInferenceBackendUnavailable)
	}
	return s.dialer.DialContext(ctx, network, s.addr)
}

// backendOptions are the LlamaCppBackend options of a managed provider.
func (s *LlamaCppServer) backendOptions() LlamaCppBackendOptions {
	return LlamaCppBackendOptions{Headers: s.Headers(), DialContext: s.DialContext}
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

func (s *LlamaCppServer) setReady(ready bool) {
	s.mu.Lock()
	s.ready = ready
	s.mu.Unlock()
}

// supervise runs the router until ctx is cancelled, restarting it after
// every exit with bounded exponential backoff.
func (s *LlamaCppServer) supervise(ctx context.Context) {
	var backoff time.Duration
	for restarts := 0; ; restarts++ {
		readyFor, err := s.runOnce(ctx, restarts)
		if ctx.Err() != nil {
			return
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
// exits or ctx is cancelled, and leaves no process from its tree running. It
// returns how long the router was ready.
func (s *LlamaCppServer) runOnce(ctx context.Context, restarts int) (time.Duration, error) {
	child, err := s.spawn(ctx)
	if err != nil {
		return 0, err
	}
	pid := child.cmd.Process.Pid
	s.logger.Info("Managed llama-server started", slog.Int("pid", pid), slog.Int("restart_count", restarts))
	defer s.reap(child)

	spawnedAt := time.Now()
	cause, exited, exitErr := s.awaitReady(ctx, child)
	if ctx.Err() != nil {
		s.stop(child, exited)
		return 0, nil
	}
	if cause != "" {
		s.logger.Warn("Managed llama-server not ready", slog.Int("pid", pid), slog.String("exit_cause", string(cause)), slog.Int("restart_count", restarts))
		if !exited {
			_ = child.tree.Kill()
			<-child.waitCh
		}
		return 0, nil
	}
	if exited {
		s.reap(child)
		s.logExit(child, pid, restarts, exitErr)
		return 0, nil
	}

	readyAt := time.Now()
	s.removeKeyFile(child)
	s.setReady(true)
	s.logger.Info("Managed llama-server ready", slog.Int("pid", pid), slog.Int64("ready_ms", readyAt.Sub(spawnedAt).Milliseconds()), slog.String("compute_backend", string(child.stderr.compute())))

	select {
	case err := <-child.waitCh:
		s.setReady(false)
		s.reap(child)
		s.logExit(child, pid, restarts, err)
	case <-ctx.Done():
		s.setReady(false)
		s.stop(child, false)
	}
	return time.Since(readyAt), nil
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
	keyFile := filepath.Join(s.scratch, constants.LlamaCppServerKeyFilename)
	// llama-server reads one key per line and does not trim it.
	if err := s.fileSvc.WriteFile(ctx, keyFile, []byte(s.key+"\n"), constants.PermFilePrivate); err != nil {
		return nil, fmt.Errorf("llamacpp_server: write key file: %w", err)
	}
	host, port, _ := net.SplitHostPort(s.addr)
	cmd := exec.Command(s.bin, //nolint:gosec // the binary is resolved once at config load from an operator flag or PATH
		"--models-dir", s.modelRoot,
		"--host", host,
		"--port", port,
		"--jinja",
		"--api-key-file", s.fileSvc.Resolve(keyFile),
	)
	cmd.Env = llamaCppServerChildEnv(os.Environ(), runtime.GOOS)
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
	s.setReady(false)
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

// llamaCppServerChildEnv returns the router's environment: only the
// registered host keys it needs to run, PATH and, on Windows, SYSTEMROOT. No
// secret, endpoint, test, or LLAMA_* variable reaches the router or the model
// workers it starts, which inherit its whole environment.
func llamaCppServerChildEnv(environ []string, goos string) []string {
	keep := []constants.EnvVarKey{constants.EnvVar.Path}
	if goos == "windows" {
		keep = append(keep, constants.EnvVar.SystemRoot)
	}
	var env []string
	for _, entry := range environ {
		name, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		for _, key := range keep {
			if name == string(key) || (goos == "windows" && strings.EqualFold(name, string(key))) {
				env = append(env, entry)
				break
			}
		}
	}
	return env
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

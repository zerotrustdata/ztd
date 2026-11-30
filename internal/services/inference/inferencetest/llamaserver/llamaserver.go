// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package llamaserver is a fake llama-server executable for supervisor tests.
// A test binary becomes it when the supervisor starts the binary with
// llama-server arguments: tests pass os.Executable() as the server binary, and
// the package's TestMain calls IfRequested first.
//
// The fake serves inferencetest.FakeLlamaCppRouter on --host/--port with the
// key read from --api-key-file. It is steered by a control file the test
// writes into --models-dir, and records what it observed into one record file
// per process in the same directory.
package llamaserver

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/llamacpp"
	"github.com/zerotrustdata/ztd/internal/services/inference/inferencetest"
)

const (
	// ControlFilename is the control file the fake reads from --models-dir.
	ControlFilename = "fake-llama-server.json"
	// RecordPattern globs the record files the fake writes into --models-dir,
	// one per process: fake-llama-server.<pid>.record.json.
	RecordPattern = "fake-llama-server.*.record.json"
	// StderrSentinel is a line the fake writes to stderr, so tests can assert
	// that router output never reaches logs.
	StderrSentinel = "fake-llama-server-stderr-sentinel"
	// NoCacheDirLine is the line llama-server writes to stderr before it
	// exits 1 when it cannot derive a cache directory from its environment.
	NoCacheDirLine = "srv  server_run_r: failed to initialize router models: Failed to determine HF cache directory"
	// Model is the model the fake router lists.
	Model = "qwen3"

	workerArg      = "fake-llama-server-worker"
	modelsDirFlag  = "--models-dir"
	workerLifetime = 2 * time.Minute
)

// Control steers one fake llama-server. The zero value serves normally.
type Control struct {
	// HealthDelay makes /health answer 503 (loading) until it has elapsed.
	HealthDelay time.Duration `json:"health_delay"`
	// SkipKey serves without enforcing the key, as a keyless server would.
	SkipKey bool `json:"skip_key"`
	// RefuseBind exits at once as llama-server does when it cannot bind.
	RefuseBind bool `json:"refuse_bind"`
	// SkipListen keeps the process running without binding, so whatever
	// else holds the port answers the supervisor's probes.
	SkipListen bool `json:"skip_listen"`
	// ListModelsDir lists every model --models-dir holds when the fake
	// starts, as llamacpp.ListModels resolves them, instead of Model alone.
	// Models added later stay unlisted until the next fake starts.
	ListModelsDir bool `json:"list_models_dir"`
}

// Record is what one fake llama-server process observed.
type Record struct {
	PID     int      `json:"pid"`
	Args    []string `json:"args"`
	EnvKeys []string `json:"env_keys"`
	// CacheDir is LLAMA_CACHE as the fake saw it.
	CacheDir string `json:"cache_dir"`
	// TempDir is the temporary directory the fake resolved (TMP and TEMP on
	// Windows, TMPDIR elsewhere).
	TempDir    string   `json:"temp_dir"`
	KeyFile    string   `json:"key_file"`
	KeyFileMod uint32   `json:"key_file_mode"`
	Workers    []int    `json:"workers"`
	Calls      []string `json:"calls"`
	Rejected   []string `json:"rejected"`
}

// WriteControl writes the control file for the fakes started over modelsDir.
func WriteControl(modelsDir string, control Control) error {
	data, err := json.Marshal(control)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(modelsDir, ControlFilename), data, 0o600)
}

// ReadRecords returns the record of every fake started over modelsDir, in
// no particular order.
func ReadRecords(modelsDir string) ([]Record, error) {
	paths, err := filepath.Glob(filepath.Join(modelsDir, RecordPattern))
	if err != nil {
		return nil, err
	}
	var records []Record
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var record Record
		if err := json.Unmarshal(data, &record); err != nil {
			continue // a record being replaced; the next read sees it whole
		}
		records = append(records, record)
	}
	return records, nil
}

// IfRequested runs the fake llama-server, or one of its model workers, and
// exits when this process was started as one. Call it first in TestMain:
// llama-server arguments are not test flags.
func IfRequested() {
	if len(os.Args) > 1 && os.Args[1] == workerArg {
		time.Sleep(workerLifetime)
		os.Exit(0)
	}
	if !slices.Contains(os.Args[1:], modelsDirFlag) {
		return
	}
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	flags := flag.NewFlagSet("llama-server", flag.ContinueOnError)
	modelsDir := flags.String("models-dir", "", "")
	host := flags.String("host", "", "")
	port := flags.String("port", "", "")
	keyFile := flags.String("api-key-file", "", "")
	flags.Bool("jinja", false, "")
	flags.String("ctx-size", "", "")
	flags.String("gpu-layers", "", "")
	flags.String("parallel", "", "")
	flags.String("device", "", "")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	control := Control{}
	if data, err := os.ReadFile(filepath.Join(*modelsDir, ControlFilename)); err == nil {
		_ = json.Unmarshal(data, &control)
	}
	_, _ = fmt.Fprintln(os.Stderr, StderrSentinel)
	_, _ = fmt.Fprintln(os.Stderr, "load_backend: loaded CPU backend from fake")

	rec := &recorder{path: filepath.Join(*modelsDir, fmt.Sprintf("fake-llama-server.%d.record.json", os.Getpid()))}
	rec.record.PID = os.Getpid()
	rec.record.Args = args
	rec.record.KeyFile = *keyFile
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		rec.record.EnvKeys = append(rec.record.EnvKeys, name)
	}
	rec.record.CacheDir = os.Getenv(string(constants.EnvVar.LlamaCache))
	rec.record.TempDir = resolvedTempDir()
	key := ""
	if info, err := os.Stat(*keyFile); err == nil {
		rec.record.KeyFileMod = uint32(info.Mode().Perm())
		data, _ := os.ReadFile(*keyFile)
		key = strings.TrimSuffix(string(data), "\n")
	}
	rec.flush()

	// The supervisor withholds the profile variables llama-server falls back
	// to, so without LLAMA_CACHE a real router cannot name its cache and
	// exits at startup.
	if rec.record.CacheDir == "" {
		_, _ = fmt.Fprintln(os.Stderr, NoCacheDirLine)
		return 1
	}
	if control.RefuseBind {
		_, _ = fmt.Fprintf(os.Stderr, "couldn't bind HTTP server socket, hostname: %s, port: %s\n", *host, *port)
		return 1
	}
	if control.SkipListen {
		time.Sleep(workerLifetime)
		return 0
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(*host, *port))
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "couldn't bind HTTP server socket, hostname: %s, port: %s\n", *host, *port)
		return 1
	}
	served := []string{Model}
	if control.ListModelsDir {
		listed, err := llamacpp.ListModels(*modelsDir)
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "failed to list models dir: %v\n", err)
			return 1
		}
		served = served[:0]
		for _, model := range listed {
			served = append(served, model.ID)
		}
	}
	router := inferencetest.NewFakeLlamaCppRouter(served...)
	router.Stream = inferencetest.FakeLlamaCppStream
	if !control.SkipKey {
		router.APIKey = key
	}
	router.OnLoad = func(string) { rec.addWorker(startWorker()) }
	started := time.Now()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.URL.Path == "/health" || r.URL.Path == "/v1/health") && time.Since(started) < control.HealthDelay {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"code":503,"message":"Loading model","type":"unavailable_error"}}`)
			return
		}
		router.ServeHTTP(w, r)
		rec.setCalls(router.Calls(), router.RejectedCalls())
	})
	if err := http.Serve(listener, handler); err != nil && !errors.Is(err, http.ErrServerClosed) { //nolint:gosec // test fake on loopback
		return 1
	}
	return 0
}

// startWorker starts one model worker, as the router does per loaded model.
func startWorker() int {
	cmd := exec.Command(os.Args[0], workerArg) //nolint:gosec // re-executes this test binary
	if err := cmd.Start(); err != nil {
		return 0
	}
	go func() { _ = cmd.Wait() }()
	return cmd.Process.Pid
}

type recorder struct {
	mu     sync.Mutex
	path   string
	record Record
}

func (r *recorder) addWorker(pid int) {
	r.mu.Lock()
	r.record.Workers = append(r.record.Workers, pid)
	r.mu.Unlock()
	r.flush()
}

func (r *recorder) setCalls(calls, rejected []string) {
	r.mu.Lock()
	r.record.Calls, r.record.Rejected = calls, rejected
	r.mu.Unlock()
	r.flush()
}

// flush replaces the record file atomically.
func (r *recorder) flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	data, err := json.Marshal(r.record)
	if err != nil {
		return
	}
	tmp := r.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, r.path)
}

// resolvedTempDir reads the child temporary directory from the typed
// environment keys (INV-ENV-04, INV-FS-11). On Windows both TMP and TEMP must
// match; elsewhere TMPDIR is used.
func resolvedTempDir() string {
	if runtime.GOOS == "windows" {
		tmp := os.Getenv(string(constants.EnvVar.Tmp))
		temp := os.Getenv(string(constants.EnvVar.Temp))
		if tmp == "" || tmp != temp {
			return ""
		}
		return tmp
	}
	return os.Getenv(string(constants.EnvVar.TmpDir))
}

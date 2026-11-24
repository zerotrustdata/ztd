// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package inference

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/netutil"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/inference/inferencetest"
	"github.com/zerotrustdata/ztd/internal/services/inference/inferencetest/llamaserver"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// llamaCppServerReadyWait bounds how long a test waits for the supervised
// fake router to become ready, or to come back after a crash.
const llamaCppServerReadyWait = 30 * time.Second

// llamaCppServerFixture is one supervised fake llama-server.
type llamaCppServerFixture struct {
	server      *LlamaCppServer
	provider    Provider
	modelRoot   string
	runtimeRoot string
	fileSvc     fs.RuntimeFileService
	port        int
	logs        *testutil.LogSink
}

// freeLlamaCppTestPort returns a free loopback port that is never the
// managed default.
func freeLlamaCppTestPort(t *testing.T) int {
	t.Helper()
	for {
		port, reservation, err := netutil.ReserveTCPPort()
		require.NoError(t, err)
		require.NoError(t, reservation.Close())
		if port != constants.InferenceLlamaCppManagedDefaultPort {
			return port
		}
	}
}

// newLlamaCppServerFixture builds, but does not start, a supervisor over a
// model root holding qwen3.gguf, with the test binary as llama-server.
func newLlamaCppServerFixture(t *testing.T, control llamaserver.Control) *llamaCppServerFixture {
	t.Helper()
	bin, err := os.Executable()
	require.NoError(t, err)
	modelRoot := testutil.TempDir(t)
	writeLlamaCppTestModel(t, modelRoot, llamaserver.Model+".gguf", inferencetest.GGUF(llamaserver.Model))
	require.NoError(t, llamaserver.WriteControl(modelRoot, control))
	logger, logs := testutil.NewBufferLogger(t)
	runtimeRoot := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(runtimeRoot, logger)
	require.NoError(t, err)
	port := freeLlamaCppTestPort(t)
	cfg := managedLlamaCppConfig(bin, modelRoot, port)
	server, err := NewLlamaCppServer(cfg, fileSvc, logger)
	require.NoError(t, err)
	provider, err := NewProvider(cfg, server, logger)
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, server.Close())
		records, _ := llamaserver.ReadRecords(modelRoot)
		for _, record := range records {
			testutil.KillPID(record.PID)
			for _, worker := range record.Workers {
				testutil.KillPID(worker)
			}
		}
	})
	return &llamaCppServerFixture{server: server, provider: provider, modelRoot: modelRoot, runtimeRoot: runtimeRoot, fileSvc: fileSvc, port: port, logs: logs}
}

func (f *llamaCppServerFixture) start(t *testing.T) {
	t.Helper()
	require.NoError(t, f.server.Start(testutil.Context(t)))
}

// awaitReady waits until a governed request reaches the router.
func (f *llamaCppServerFixture) awaitReady(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := f.provider.Status(testutil.Context(t))
		return err == nil
	}, llamaCppServerReadyWait, constants.InferenceLlamaCppReadyPollInterval, "the managed router never became ready")
}

func (f *llamaCppServerFixture) generate(t *testing.T) (*models.GenerateResponse, error) {
	t.Helper()
	return f.provider.Generate(testutil.Context(t), models.GenerateRequest{Model: llamaserver.Model, Messages: textInferenceMessages("hi")})
}

func (f *llamaCppServerFixture) records(t *testing.T) []llamaserver.Record {
	t.Helper()
	records, err := llamaserver.ReadRecords(f.modelRoot)
	require.NoError(t, err)
	return records
}

// onlyRecord returns the record of the one fake llama-server started so far.
func (f *llamaCppServerFixture) onlyRecord(t *testing.T) llamaserver.Record {
	t.Helper()
	records := f.records(t)
	require.Len(t, records, 1)
	return records[0]
}

// requireOnlyKeylessProbesRejected asserts the router refused nothing but
// the supervisor's keyless /models identity probe: every governed request
// carried the key.
func requireOnlyKeylessProbesRejected(t *testing.T, record llamaserver.Record) {
	t.Helper()
	require.NotEmpty(t, record.Rejected, "the identity probe asks /models without the key")
	for _, call := range record.Rejected {
		assert.Equal(t, "GET /models", call)
	}
}

func TestLlamaCppServer_ServesGovernedRequestsOnceReady(t *testing.T) {
	f := newLlamaCppServerFixture(t, llamaserver.Control{})
	f.start(t)
	f.awaitReady(t)
	ctx := testutil.Context(t)

	response, err := f.generate(t)
	require.NoError(t, err)
	assert.Equal(t, "hello", response.Parts[0].GetText())
	status, err := f.provider.Status(ctx)
	require.NoError(t, err)
	assert.NotNil(t, status)
	residency, err := f.provider.ReadResidency(ctx)
	require.NoError(t, err)
	assert.Equal(t, []ProviderResidencyModel{{Name: llamaserver.Model}}, residency.Models)
	require.NoError(t, f.provider.ReleaseModels(ctx, []string{llamaserver.Model}))
	inventory, err := f.provider.ListProviderModelInventory(ctx)
	require.NoError(t, err)
	require.Len(t, inventory, 1)
	assert.Equal(t, llamaserver.Model, inventory[0].ServedModelTag)

	record := f.onlyRecord(t)
	assert.Contains(t, record.Calls, "POST /v1/chat/completions")
	assert.Contains(t, record.Calls, "POST /models/load")
	assert.Contains(t, record.Calls, "POST /models/unload")
	requireOnlyKeylessProbesRejected(t, record)
}

func TestLlamaCppServer_RequestsBeforeReadyFailClosed(t *testing.T) {
	f := newLlamaCppServerFixture(t, llamaserver.Control{HealthDelay: time.Hour})
	f.start(t)
	require.Eventually(t, func() bool { return len(f.records(t)) == 1 }, llamaCppServerReadyWait, constants.InferenceLlamaCppReadyPollInterval, "the router never started")

	response, err := f.generate(t)
	require.ErrorIs(t, err, constants.ErrInferenceBackendUnavailable)
	assert.Nil(t, response)
	_, err = f.provider.Status(testutil.Context(t))
	require.ErrorIs(t, err, constants.ErrInferenceBackendUnavailable)

	record := f.onlyRecord(t)
	assert.NotContains(t, record.Calls, "POST /v1/chat/completions")
	assert.NotContains(t, record.Calls, "POST /models/load")
	assert.Empty(t, record.Workers)
}

func TestLlamaCppServer_NeverTrustsAForeignListenerOnItsPort(t *testing.T) {
	for name, foreignKey := range map[string]string{"keyless": "", "keyed": "another-runtime-key"} {
		t.Run(name, func(t *testing.T) {
			// The fake router stays alive without binding, so the foreign
			// listener answers every identity probe.
			f := newLlamaCppServerFixture(t, llamaserver.Control{SkipListen: true})
			foreign := inferencetest.NewFakeLlamaCppRouter(llamaserver.Model)
			foreign.Stream = inferencetest.FakeLlamaCppStream
			foreign.APIKey = foreignKey
			listener, err := net.Listen("tcp", net.JoinHostPort(constants.LocalhostIP, strconv.Itoa(f.port)))
			require.NoError(t, err)
			foreignServer := &http.Server{Handler: foreign, ReadHeaderTimeout: time.Second}
			go func() { _ = foreignServer.Serve(listener) }()
			t.Cleanup(func() { _ = foreignServer.Close() })

			f.start(t)
			require.Eventually(t, func() bool {
				return strings.Contains(firstLogLine(f.logs.String(), "Managed llama-server not ready"), "exit_cause="+string(constants.LlamaCppExitPortInUse))
			}, llamaCppServerReadyWait, constants.InferenceLlamaCppReadyPollInterval, "the identity probe never reported the port in use")

			_, err = f.generate(t)
			require.ErrorIs(t, err, constants.ErrInferenceBackendUnavailable)
			probes := append(foreign.Calls(), foreign.RejectedCalls()...)
			require.NotEmpty(t, probes, "the identity probe reached the foreign listener")
			for _, call := range probes {
				assert.Contains(t, []string{"GET /health", "GET /models"}, call, "the foreign listener sees only identity probes")
			}
			if foreignKey != "" {
				assert.Contains(t, foreign.RejectedCalls(), "GET /models", "the foreign listener refused our key")
			}
		})
	}
}

func TestLlamaCppServer_LogsPortInUseWhenTheRouterCannotBind(t *testing.T) {
	f := newLlamaCppServerFixture(t, llamaserver.Control{RefuseBind: true})
	f.start(t)
	var exited string
	require.Eventually(t, func() bool {
		exited = firstLogLine(f.logs.String(), "Managed llama-server exited")
		return exited != ""
	}, llamaCppServerReadyWait, constants.InferenceLlamaCppReadyPollInterval/5, "the supervisor never saw the router exit")
	assert.Contains(t, exited, "exit_cause="+string(constants.LlamaCppExitPortInUse), "the exit is classified from all of the router's stderr")
	assert.Contains(t, exited, "exit_code=1")
	_, err := f.generate(t)
	require.ErrorIs(t, err, constants.ErrInferenceBackendUnavailable)
}

// firstLogLine returns the first log line carrying msg, or "".
func firstLogLine(logs, msg string) string {
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(line, msg) {
			return line
		}
	}
	return ""
}

func TestLlamaCppServer_RestartsAfterCrashAndFailsClosedMeanwhile(t *testing.T) {
	f := newLlamaCppServerFixture(t, llamaserver.Control{})
	f.start(t)
	f.awaitReady(t)
	_, err := f.generate(t)
	require.NoError(t, err)
	first := f.onlyRecord(t)

	testutil.KillPID(first.PID)
	require.Eventually(t, func() bool {
		return strings.Contains(f.logs.String(), "Managed llama-server exited")
	}, llamaCppServerReadyWait, constants.InferenceLlamaCppReadyPollInterval/5, "the supervisor never saw the crash")
	_, err = f.generate(t)
	require.ErrorIs(t, err, constants.ErrInferenceBackendUnavailable, "requests fail closed until the restarted router is ready")

	f.awaitReady(t)
	_, err = f.generate(t)
	require.NoError(t, err)
	records := f.records(t)
	require.Len(t, records, 2)
	second := records[slices.IndexFunc(records, func(r llamaserver.Record) bool { return r.PID != first.PID })]
	assert.Equal(t, first.Args, second.Args, "the restart reuses the port, binary, and key file")
	assert.Equal(t, uint32(testutil.FileMode(constants.PermFilePrivate, false)), second.KeyFileMod, "the restart wrote a fresh key file")
	requireOnlyKeylessProbesRejected(t, second)
	testutil.RequireProcessesGone(t, append([]int{first.PID}, first.Workers...)...)
}

func TestLlamaCppServer_ChildNeverSeesHostSecretsOrKeyInArgv(t *testing.T) {
	secrets := []constants.EnvVarKey{constants.EnvVar.TestReexec}
	for _, name := range []string{"ANTHROPIC_API_KEY", "ZTD_OLLAMA_ENDPOINT", "LLAMA_ARG_HOST", "LLAMA_API_KEY"} {
		t.Setenv(name, "host-secret")
	}
	for _, key := range secrets {
		t.Setenv(string(key), "host-secret")
	}
	f := newLlamaCppServerFixture(t, llamaserver.Control{})
	f.start(t)
	f.awaitReady(t)

	record := f.onlyRecord(t)
	allowed := []string{string(constants.EnvVar.Path), string(constants.EnvVar.SystemRoot)}
	for _, name := range record.EnvKeys {
		assert.True(t, slices.ContainsFunc(allowed, func(key string) bool { return strings.EqualFold(key, name) }), "the router saw host variable %s", name)
	}
	keyAt := slices.Index(record.Args, "--api-key-file")
	require.GreaterOrEqual(t, keyAt, 0)
	require.Less(t, keyAt+1, len(record.Args))
	keyFile := record.Args[keyAt+1]
	assert.Equal(t, keyFile, record.KeyFile)
	assert.True(t, strings.HasPrefix(keyFile, f.fileSvc.Resolve(constants.TmpDirname)+string(filepath.Separator)), "the key file lives under the runtime tmp directory")
	for _, arg := range record.Args {
		assert.NotContains(t, arg, f.server.key, "no key in argv")
	}
	assert.Equal(t, uint32(testutil.FileMode(constants.PermFilePrivate, false)), record.KeyFileMod)
	_, err := os.Stat(keyFile)
	require.ErrorIs(t, err, os.ErrNotExist, "the key file is removed once the router is ready")
}

func TestLlamaCppServer_CloseLeavesNoProcessTree(t *testing.T) {
	f := newLlamaCppServerFixture(t, llamaserver.Control{})
	f.start(t)
	f.awaitReady(t)
	_, err := f.generate(t)
	require.NoError(t, err)
	record := f.onlyRecord(t)
	require.Len(t, record.Workers, 1, "the load started a model worker")

	require.NoError(t, f.server.Close())

	testutil.RequireProcessesGone(t, record.PID, record.Workers[0])
	require.NoError(t, netutil.CheckTCPPortAvailable(f.port))
	require.NoError(t, f.server.Close(), "Close is idempotent")
	_, err = f.generate(t)
	require.ErrorIs(t, err, constants.ErrInferenceBackendUnavailable)
	entries, err := os.ReadDir(filepath.Join(f.runtimeRoot, constants.TmpDirname))
	if !errors.Is(err, os.ErrNotExist) {
		require.NoError(t, err)
		assert.Empty(t, entries, "Close removes the key file's scratch directory")
	}
}

func TestLlamaCppServer_LogsCarryNoPathsOrOutput(t *testing.T) {
	f := newLlamaCppServerFixture(t, llamaserver.Control{})
	f.start(t)
	f.awaitReady(t)
	_, err := f.generate(t)
	require.NoError(t, err)
	record := f.onlyRecord(t)
	testutil.KillPID(record.PID)
	require.Eventually(t, func() bool {
		return strings.Contains(f.logs.String(), "Managed llama-server exited")
	}, llamaCppServerReadyWait, constants.InferenceLlamaCppReadyPollInterval/5)
	require.NoError(t, f.server.Close())

	logs := f.logs.String()
	assert.Contains(t, logs, "compute_backend="+string(constants.LlamaCppComputeCPU), "stderr is classified")
	for _, secret := range []string{f.modelRoot, f.runtimeRoot, f.server.key, llamaserver.StderrSentinel, "loaded CPU backend", record.KeyFile} {
		assert.NotContains(t, logs, secret)
	}
	assert.NotContains(t, logs, slog.LevelError.String(), "a crash and restart are warnings")
}

// runKilledLlamaCppServerOwner starts the owner helper (a second test-binary
// process that supervises a fake llama-server and generates once), waits for
// the router to start a model worker, kills the helper without letting it
// clean up, and returns the router's record.
func runKilledLlamaCppServerOwner(t *testing.T) llamaserver.Record {
	t.Helper()
	bin, err := os.Executable()
	require.NoError(t, err)
	modelRoot := testutil.TempDir(t)
	writeLlamaCppTestModel(t, modelRoot, llamaserver.Model+".gguf", inferencetest.GGUF(llamaserver.Model))
	require.NoError(t, llamaserver.WriteControl(modelRoot, llamaserver.Control{}))
	port := freeLlamaCppTestPort(t)
	owner := exec.Command(bin, llamaCppServerOwnerArg, bin, modelRoot, testutil.TempDir(t), strconv.Itoa(port)) //nolint:gosec // re-executes this test binary
	require.NoError(t, owner.Start())
	t.Cleanup(func() {
		testutil.KillPID(owner.Process.Pid)
		records, _ := llamaserver.ReadRecords(modelRoot)
		for _, record := range records {
			testutil.KillPID(record.PID)
			for _, worker := range record.Workers {
				testutil.KillPID(worker)
			}
		}
	})

	var record llamaserver.Record
	require.Eventually(t, func() bool {
		records, err := llamaserver.ReadRecords(modelRoot)
		if err != nil || len(records) != 1 || len(records[0].Workers) == 0 {
			return false
		}
		record = records[0]
		return true
	}, llamaCppServerReadyWait, constants.InferenceLlamaCppReadyPollInterval, "the owner's router never started a model worker")
	require.True(t, testutil.ProcessAlive(record.PID))

	require.NoError(t, owner.Process.Kill())
	_ = owner.Wait()
	return record
}

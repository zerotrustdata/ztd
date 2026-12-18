// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package inference

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestLlamaCppServerChildEnv_CarriesOnlyRegisteredHostKeysAndPinnedDirs(t *testing.T) {
	environ := []string{
		"PATH=/usr/local/bin:/usr/bin",
		"SYSTEMROOT=C:\\Windows",
		"ANTHROPIC_API_KEY=secret",
		string(constants.EnvVar.OllamaEndpoint) + "=http://10.0.0.2:11434",
		"LLAMA_ARG_HOST=0.0.0.0",
		"LLAMA_API_KEY=other",
		string(constants.EnvVar.TestReexec) + "=hold",
		"CUDA_VISIBLE_DEVICES=1",
		"HOME=/home/me",
		"USERPROFILE=C:\\Users\\me",
		"LOCALAPPDATA=C:\\Users\\me\\AppData\\Local",
		"HF_HOME=/home/me/.cache/huggingface",
		"LLAMA_CACHE=/home/me/.cache/llama.cpp",
		"TMP=C:\\Users\\me\\AppData\\Local\\Temp",
		"TEMP=C:\\Users\\me\\AppData\\Local\\Temp",
		"TMPDIR=/var/folders/me",
	}
	dirs := llamaCppChildDirs{cache: "/srv/ztd/.ztd/tmp/llama-server-1/cache", temp: "/srv/ztd/.ztd/tmp/llama-server-1/tmp"}

	assert.Equal(t, []string{
		"PATH=/usr/local/bin:/usr/bin",
		"LLAMA_CACHE=" + dirs.cache,
		"TMPDIR=" + dirs.temp,
	}, llamaCppServerChildEnv(environ, "linux", dirs), "host profile, cache, and temp values never reach the router")
	assert.Equal(t, []string{
		"PATH=/usr/local/bin:/usr/bin",
		"SYSTEMROOT=C:\\Windows",
		"LLAMA_CACHE=" + dirs.cache,
		"TMP=" + dirs.temp,
		"TEMP=" + dirs.temp,
	}, llamaCppServerChildEnv(environ, "windows", dirs))
	// Windows environment names are case-insensitive and keep their spelling.
	assert.Equal(t, []string{"Path=C:\\bin", "SystemRoot=C:\\Windows", "LLAMA_CACHE=" + dirs.cache, "TMP=" + dirs.temp, "TEMP=" + dirs.temp},
		llamaCppServerChildEnv([]string{"Path=C:\\bin", "SystemRoot=C:\\Windows", "ANTHROPIC_API_KEY=x", "Tmp=C:\\host"}, "windows", dirs))
	assert.Equal(t, []string{"LLAMA_CACHE=" + dirs.cache, "TMPDIR=" + dirs.temp},
		llamaCppServerChildEnv([]string{"Path=/bin"}, "linux", dirs), "Unix names are case-sensitive")
	assert.Equal(t, []string{"LLAMA_CACHE=" + dirs.cache, "TMP=" + dirs.temp, "TEMP=" + dirs.temp},
		llamaCppServerChildEnv(nil, "windows", dirs), "the pinned directories do not depend on the host environment")

	androidDirs := llamaCppChildDirs{
		cache:  dirs.cache,
		temp:   dirs.temp,
		libDir: "/data/app/ai.ztd.operator/lib/arm64",
	}
	assert.Equal(t, []string{
		"PATH=/usr/local/bin:/usr/bin",
		"LLAMA_CACHE=" + androidDirs.cache,
		"TMPDIR=" + androidDirs.temp,
		"LD_LIBRARY_PATH=" + androidDirs.libDir,
	}, llamaCppServerChildEnv(append(environ, "LD_LIBRARY_PATH=/untrusted"), "android", androidDirs),
		"Android pins LD_LIBRARY_PATH strictly to the server binary directory")
}

func TestNewLlamaCppServer_RejectsInvalidInputs(t *testing.T) {
	root := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(root, testutil.NewTestLogger())
	require.NoError(t, err)
	managed := config.InferenceConfig{
		Enabled:           true,
		Provider:          constants.InferenceProviderLlamaCpp,
		LlamaCppManaged:   true,
		LlamaCppEndpoint:  "http://127.0.0.1:11480",
		LlamaCppModelRoot: root,
		LlamaCppServerBin: "/opt/llama/llama-server",
		LlamaCppPort:      constants.InferenceLlamaCppManagedDefaultPort,
	}

	server, err := NewLlamaCppServer(managed, fileSvc, testutil.NewTestLogger())
	require.NoError(t, err)
	assert.Len(t, server.key, 64, "a 32-byte key, hex-encoded")
	assert.Equal(t, "Bearer "+server.key, server.Headers().Get("Authorization"))
	other, err := NewLlamaCppServer(managed, fileSvc, testutil.NewTestLogger())
	require.NoError(t, err)
	assert.NotEqual(t, server.key, other.key, "each server has its own key")
	require.NoError(t, server.Close(), "Close before Start is safe")
	require.NoError(t, server.Close(), "Close is idempotent")

	mutate := func(edit func(*config.InferenceConfig)) config.InferenceConfig {
		cfg := managed
		edit(&cfg)
		return cfg
	}
	for name, tc := range map[string]struct {
		cfg     config.InferenceConfig
		fileSvc fs.RuntimeFileService
		nilLog  bool
	}{
		"non-managed config": {cfg: mutate(func(c *config.InferenceConfig) { c.LlamaCppManaged = false }), fileSvc: fileSvc},
		"no server binary":   {cfg: mutate(func(c *config.InferenceConfig) { c.LlamaCppServerBin = "" }), fileSvc: fileSvc},
		"no model root":      {cfg: mutate(func(c *config.InferenceConfig) { c.LlamaCppModelRoot = "" }), fileSvc: fileSvc},
		"no port":            {cfg: mutate(func(c *config.InferenceConfig) { c.LlamaCppPort = 0 }), fileSvc: fileSvc},
		"nil file service":   {cfg: managed},
		"nil logger":         {cfg: managed, fileSvc: fileSvc, nilLog: true},
	} {
		t.Run(name, func(t *testing.T) {
			logger := testutil.NewTestLogger()
			if tc.nilLog {
				logger = nil
			}
			server, err := NewLlamaCppServer(tc.cfg, tc.fileSvc, logger)
			require.ErrorIs(t, err, constants.ErrMissingRequiredField)
			assert.Nil(t, server)
		})
	}
	entries, err := fileSvc.ReadDir(testutil.Context(t), constants.TmpDirname)
	if err == nil {
		assert.Empty(t, entries, "construction creates no scratch directory")
	}
}

func TestLlamaCppServerBackoff_GrowsToCapAndResetsAfterStableReady(t *testing.T) {
	var schedule []time.Duration
	backoff := time.Duration(0)
	for range 9 {
		backoff = llamaCppRestartBackoff(backoff, 0)
		schedule = append(schedule, backoff)
	}
	assert.Equal(t, []time.Duration{
		time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second,
		32 * time.Second, time.Minute, time.Minute, time.Minute,
	}, schedule)

	assert.Equal(t, constants.InferenceLlamaCppRestartInitialBackoff,
		llamaCppRestartBackoff(constants.InferenceLlamaCppRestartMaxBackoff, constants.InferenceLlamaCppRestartStableReady),
		"a router that stayed ready long enough restarts at the initial backoff")
	assert.Equal(t, constants.InferenceLlamaCppRestartMaxBackoff,
		llamaCppRestartBackoff(constants.InferenceLlamaCppRestartMaxBackoff, constants.InferenceLlamaCppRestartStableReady-time.Second),
		"a briefly ready router keeps backing off")
}

func TestLlamaCppServerStderr_ClassifiesExitCauseAndComputeBackend(t *testing.T) {
	for _, tc := range []struct {
		line    string
		cause   constants.LlamaCppExitCause
		compute constants.LlamaCppComputeBackend
	}{
		{line: "couldn't bind HTTP server socket, hostname: 127.0.0.1, port: 11480", cause: constants.LlamaCppExitPortInUse},
		{line: "srv    operator(): failed to initialize router models: error: '/mnt/d/missing' does not exist or is not a directory", cause: constants.LlamaCppExitBadModelsDir},
		{line: "srv    load_models: failed to read models directory: /models", cause: constants.LlamaCppExitBadModelsDir},
		{line: "error: --models-dir: no such file or directory", cause: constants.LlamaCppExitBadModelsDir},
		{line: "0.00.116.947 E srv  server_run_r: failed to initialize router models: Failed to determine HF cache directory", cause: constants.LlamaCppExitEnvironment},
		{line: "error: failed to create cache directory: /srv/ztd/.ztd/tmp/llama-server-1/cache", cause: constants.LlamaCppExitEnvironment},
		{line: "error: Failed to find %LOCALAPPDATA% directory", cause: constants.LlamaCppExitEnvironment},
		{line: "ggml_cuda_init: found 1 CUDA devices:", compute: constants.LlamaCppComputeCUDA},
		{line: "ggml_vulkan: Found 1 Vulkan devices:", compute: constants.LlamaCppComputeVulkan},
		{line: "ggml_metal_init: picking default device: Apple M2", compute: constants.LlamaCppComputeMetal},
		{line: "load_backend: loaded CPU backend from /opt/llama/libggml-cpu.so", compute: constants.LlamaCppComputeCPU},
		{line: "main: server is listening on http://127.0.0.1:11480"},
		{line: ""},
	} {
		cause, compute := classifyLlamaCppStderr(tc.line)
		assert.Equal(t, tc.cause, cause, tc.line)
		assert.Equal(t, tc.compute, compute, tc.line)
	}
}

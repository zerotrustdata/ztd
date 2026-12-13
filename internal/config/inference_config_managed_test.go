// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package config_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// External test package: testutil imports config, and these tests need
// testutil.TempDir for the fake llama-server.

var inferenceCapability = constants.OperatorCapabilities{constants.OperatorCapabilityInference}

// fakeLlamaServer puts an executable llama-server in a fresh directory and
// makes that directory the whole PATH, so managed configs never depend on the
// host's llama.cpp install. It returns the executable's absolute path.
func fakeLlamaServer(t *testing.T) string {
	t.Helper()
	dir := testutil.TempDir(t)
	name := constants.LlamaCppServerExecutable
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)) //nolint:gosec // the fake must be executable
	t.Setenv(string(constants.EnvVar.Path), dir)
	return bin
}

// loadInference loads an outbound Operator config with opts' inference fields.
func loadInference(t *testing.T, capabilities constants.OperatorCapabilities, opts config.LoadOptions) (config.InferenceConfig, error) {
	t.Helper()
	opts.OperatorCapabilities = capabilities
	opts.OperatorEndpoint = constants.DefaultEndpoint
	opts.WorkDir = testutil.TempDir(t)
	cfg, err := config.Load(opts)
	if err != nil {
		return config.InferenceConfig{}, err
	}
	return cfg.Inference, nil
}

func managedOptions() config.LoadOptions {
	return config.LoadOptions{InferenceLlamaCppManaged: true, InferenceLlamaCppModelRoot: "/models"}
}

func TestNewInferenceConfig_ManagedLlamaCppDecisionTable(t *testing.T) {
	bin := fakeLlamaServer(t)

	t.Run("managed selects a loopback llama.cpp router on the default port", func(t *testing.T) {
		got, err := loadInference(t, inferenceCapability, managedOptions())
		require.NoError(t, err)
		assert.True(t, got.LlamaCppManaged)
		assert.Equal(t, constants.InferenceProviderLlamaCpp, got.Provider)
		assert.Equal(t, constants.InferenceLlamaCppManagedDefaultPort, got.LlamaCppPort)
		assert.Equal(t, "http://127.0.0.1:11480", got.LlamaCppEndpoint)
		assert.Equal(t, got.LlamaCppEndpoint, got.Endpoint())
		assert.Equal(t, bin, got.LlamaCppServerBin)
		assert.Empty(t, got.OllamaEndpoint)
	})
	t.Run("an explicit port is honored", func(t *testing.T) {
		opts := managedOptions()
		opts.InferenceLlamaCppPort = 18080
		got, err := loadInference(t, inferenceCapability, opts)
		require.NoError(t, err)
		assert.Equal(t, 18080, got.LlamaCppPort)
		assert.Equal(t, "http://127.0.0.1:18080", got.LlamaCppEndpoint)
	})
	t.Run("the default port applies only when managed", func(t *testing.T) {
		got, err := loadInference(t, inferenceCapability, config.LoadOptions{})
		require.NoError(t, err)
		assert.False(t, got.LlamaCppManaged)
		assert.Zero(t, got.LlamaCppPort)
		assert.Empty(t, got.LlamaCppServerBin)
		assert.Equal(t, constants.InferenceProviderOllama, got.Provider)
	})

	withManaged := func(edit func(*config.LoadOptions)) config.LoadOptions {
		opts := managedOptions()
		edit(&opts)
		return opts
	}
	for name, tc := range map[string]struct {
		capabilities constants.OperatorCapabilities
		opts         config.LoadOptions
		want         error
	}{
		"managed without a model root": {inferenceCapability, config.LoadOptions{InferenceLlamaCppManaged: true}, constants.ErrInferenceLlamaCppModelRootRequired},
		"managed with a llama.cpp endpoint": {inferenceCapability, withManaged(func(o *config.LoadOptions) {
			o.InferenceLlamaCppEndpoint = "http://127.0.0.1:8081"
		}), constants.ErrInferenceProviderConflict},
		"managed with an explicit Ollama endpoint": {inferenceCapability, withManaged(func(o *config.LoadOptions) {
			o.InferenceOllamaEndpoint = "http://127.0.0.1:11434"
		}), constants.ErrInferenceProviderConflict},
		"managed without the inference capability": {nil, managedOptions(), constants.ErrInferenceLlamaCppManagedRequiresInference},
		"server bin without managed":               {inferenceCapability, config.LoadOptions{InferenceLlamaCppServerBin: bin}, constants.ErrInferenceLlamaCppManagedFlagRequired},
		"port without managed":                     {inferenceCapability, config.LoadOptions{InferenceLlamaCppPort: 18080}, constants.ErrInferenceLlamaCppManagedFlagRequired},
		"server bin without managed or inference":  {nil, config.LoadOptions{InferenceLlamaCppServerBin: bin}, constants.ErrInferenceLlamaCppManagedFlagRequired},
		"port below range":                         {inferenceCapability, withManaged(func(o *config.LoadOptions) { o.InferenceLlamaCppPort = -1 }), constants.ErrInferenceLlamaCppPortInvalid},
		"port above range":                         {inferenceCapability, withManaged(func(o *config.LoadOptions) { o.InferenceLlamaCppPort = 65536 }), constants.ErrInferenceLlamaCppPortInvalid},
		"port on the default Gateway HTTPS port": {inferenceCapability, withManaged(func(o *config.LoadOptions) {
			o.InferenceLlamaCppPort = constants.Ports.OperatorHttps
		}), constants.ErrInferenceLlamaCppPortInvalid},
		"port on the configured Gateway HTTPS port": {inferenceCapability, withManaged(func(o *config.LoadOptions) {
			o.HTTPSPort = 9443
			o.InferenceLlamaCppPort = 9443
		}), constants.ErrInferenceLlamaCppPortInvalid},
		"port on the spectator ingest port": {inferenceCapability, withManaged(func(o *config.LoadOptions) {
			o.InferenceLlamaCppPort = constants.PublicSpectatorPrivatePort
		}), constants.ErrInferenceLlamaCppPortInvalid},
		"port on the spectator public port": {inferenceCapability, withManaged(func(o *config.LoadOptions) {
			o.InferenceLlamaCppPort = constants.PublicSpectatorPublicPort
		}), constants.ErrInferenceLlamaCppPortInvalid},
		"port on the eval explorer port": {inferenceCapability, withManaged(func(o *config.LoadOptions) {
			o.InferenceLlamaCppPort = constants.EvalExplorerDefaultPort
		}), constants.ErrInferenceLlamaCppPortInvalid},
		"port on the profiling port": {inferenceCapability, withManaged(func(o *config.LoadOptions) {
			o.InferenceLlamaCppPort = constants.ProfilingSuggestedPort
		}), constants.ErrInferenceLlamaCppPortInvalid},
		"keep-alive duration": {inferenceCapability, withManaged(func(o *config.LoadOptions) { o.InferenceKeepAlive = "5m" }), constants.ErrInferenceLlamaCppKeepAliveInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadInference(t, tc.capabilities, tc.opts)
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestNewInferenceConfig_ManagedErrorsNameEverySelector(t *testing.T) {
	fakeLlamaServer(t)
	_, err := loadInference(t, inferenceCapability, config.LoadOptions{InferenceLlamaCppManaged: true})
	require.ErrorIs(t, err, constants.ErrInferenceLlamaCppModelRootRequired)
	assert.Contains(t, err.Error(), "--inference-llamacpp-endpoint")
	assert.Contains(t, err.Error(), "--inference-llamacpp-managed")

	opts := managedOptions()
	opts.InferenceLlamaCppEndpoint = "http://127.0.0.1:8081"
	_, err = loadInference(t, inferenceCapability, opts)
	require.ErrorIs(t, err, constants.ErrInferenceProviderConflict)
	for _, selector := range []string{"--inference-ollama-endpoint", "--inference-llamacpp-endpoint", "--inference-llamacpp-managed"} {
		assert.Contains(t, err.Error(), selector)
	}
}

func TestNewInferenceConfig_ManagedServerBinResolvesToAbsolutePath(t *testing.T) {
	t.Run("an unset value is looked up on PATH", func(t *testing.T) {
		bin := fakeLlamaServer(t)
		got, err := loadInference(t, inferenceCapability, managedOptions())
		require.NoError(t, err)
		assert.Equal(t, bin, got.LlamaCppServerBin)
	})
	t.Run("an explicit relative value becomes absolute", func(t *testing.T) {
		bin := fakeLlamaServer(t)
		t.Chdir(filepath.Dir(bin))
		opts := managedOptions()
		opts.InferenceLlamaCppServerBin = "." + string(filepath.Separator) + filepath.Base(bin)
		got, err := loadInference(t, inferenceCapability, opts)
		require.NoError(t, err)
		assert.True(t, filepath.IsAbs(got.LlamaCppServerBin))
		assert.Equal(t, bin, got.LlamaCppServerBin)
	})
	t.Run("nothing on PATH is not found", func(t *testing.T) {
		t.Setenv(string(constants.EnvVar.Path), testutil.TempDir(t))
		_, err := loadInference(t, inferenceCapability, managedOptions())
		require.ErrorIs(t, err, constants.ErrInferenceLlamaCppServerBinNotFound)
		require.ErrorIs(t, err, exec.ErrNotFound)
	})
	t.Run("a directory is not an executable", func(t *testing.T) {
		fakeLlamaServer(t)
		opts := managedOptions()
		opts.InferenceLlamaCppServerBin = testutil.TempDir(t)
		_, err := loadInference(t, inferenceCapability, opts)
		require.ErrorIs(t, err, constants.ErrInferenceLlamaCppServerBinNotFound)
	})
	t.Run("a non-executable file is not found", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows has no executable mode bit; PATHEXT decides")
		}
		bin := fakeLlamaServer(t)
		require.NoError(t, os.Chmod(bin, 0o600))
		opts := managedOptions()
		opts.InferenceLlamaCppServerBin = bin
		_, err := loadInference(t, inferenceCapability, opts)
		require.ErrorIs(t, err, constants.ErrInferenceLlamaCppServerBinNotFound)
	})
	t.Run("a PATH lookup through the current directory is refused", func(t *testing.T) {
		bin := fakeLlamaServer(t)
		t.Chdir(filepath.Dir(bin))
		t.Setenv(string(constants.EnvVar.Path), ".")
		_, err := loadInference(t, inferenceCapability, managedOptions())
		require.ErrorIs(t, err, constants.ErrInferenceLlamaCppServerBinNotFound)
		require.ErrorIs(t, err, exec.ErrDot)
	})
}

func TestLoadGateway_ManagedLlamaCppReachesInferenceConfig(t *testing.T) {
	bin := fakeLlamaServer(t)
	cfg, err := config.LoadGateway(config.GatewayOptions{
		WorkDir:                    testutil.TempDir(t),
		OperatorCapabilities:       inferenceCapability,
		InferenceLlamaCppManaged:   true,
		InferenceLlamaCppModelRoot: "/models",
		InferenceLlamaCppServerBin: bin,
		InferenceLlamaCppPort:      18081,
		InferenceLlamaCppTuning:    config.LlamaCppTuning{CtxSize: 65536, GPULayers: "all", Parallel: 1, Device: "CUDA0"},
		AllowTestPortZero:          true,
	})
	require.NoError(t, err)
	assert.True(t, cfg.Inference.LlamaCppManaged)
	assert.Equal(t, bin, cfg.Inference.LlamaCppServerBin)
	assert.Equal(t, 18081, cfg.Inference.LlamaCppPort)
	assert.Equal(t, "http://127.0.0.1:18081", cfg.Inference.LlamaCppEndpoint)
	assert.Equal(t, config.LlamaCppTuning{CtxSize: 65536, GPULayers: "all", Parallel: 1, Device: "CUDA0"}, cfg.Inference.LlamaCppTuning)
}

func TestNewInferenceConfig_TuningFlagsValidateAndRequireManaged(t *testing.T) {
	fakeLlamaServer(t)

	t.Run("valid tuning reaches the managed config", func(t *testing.T) {
		for _, tuning := range []config.LlamaCppTuning{
			{},
			{CtxSize: 65536, GPULayers: "all", Parallel: 1, Device: "CUDA0"},
			{GPULayers: "auto"},
			{GPULayers: "0"},
			{GPULayers: "99"},
			{Device: "CUDA0,CUDA1"},
			{Device: "none"},
			{Device: "Vulkan0"},
			{ModelsMax: 1},
		} {
			opts := managedOptions()
			opts.InferenceLlamaCppTuning = tuning
			got, err := loadInference(t, inferenceCapability, opts)
			require.NoError(t, err, "%+v", tuning)
			assert.Equal(t, tuning, got.LlamaCppTuning)
		}
	})
	t.Run("out-of-range or malformed values are refused", func(t *testing.T) {
		for _, tuning := range []config.LlamaCppTuning{
			{CtxSize: -1},
			{Parallel: -1},
			{ModelsMax: -1},
			{GPULayers: "-1"},
			{GPULayers: "most"},
			{GPULayers: "1.5"},
			{Device: ","},
			{Device: "CUDA0,"},
			{Device: "CUDA0 CUDA1"},
			{Device: "--list-devices"},
		} {
			opts := managedOptions()
			opts.InferenceLlamaCppTuning = tuning
			_, err := loadInference(t, inferenceCapability, opts)
			require.ErrorIs(t, err, constants.ErrInferenceLlamaCppTuningInvalid, "%+v", tuning)
		}
	})
	t.Run("tuning without managed is refused", func(t *testing.T) {
		for _, tuning := range []config.LlamaCppTuning{{CtxSize: 4096}, {GPULayers: "all"}, {Parallel: 1}, {Device: "CUDA0"}, {ModelsMax: 1}} {
			_, err := loadInference(t, inferenceCapability, config.LoadOptions{InferenceLlamaCppEndpoint: "http://127.0.0.1:8081", InferenceLlamaCppModelRoot: "/models", InferenceLlamaCppTuning: tuning})
			require.ErrorIs(t, err, constants.ErrInferenceLlamaCppManagedFlagRequired, "%+v", tuning)
			_, err = loadInference(t, nil, config.LoadOptions{InferenceLlamaCppTuning: tuning})
			require.ErrorIs(t, err, constants.ErrInferenceLlamaCppManagedFlagRequired, "%+v", tuning)
		}
	})
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package config_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestLoadInferenceEngineConfig_ValidAndTuning(t *testing.T) {
	workDir := testutil.TempDir(t)
	cfg, err := config.Load(config.LoadOptions{
		OperatorEndpoint:           "gateway.local",
		WorkDir:                    workDir,
		OperatorCapabilities:       constants.OperatorCapabilities{constants.OperatorCapabilityInference},
		InferenceEngine:            true,
		InferenceLlamaCppModelRoot: "/models",
		InferenceLlamaCppTuning: config.LlamaCppTuning{
			CtxSize:   65536,
			GPULayers: "all",
			Parallel:  1,
			Device:    "CUDA0",
			ModelsMax: 1,
		},
		InferenceKeepAlive: "-1",
	})
	require.NoError(t, err)
	assert.True(t, cfg.Inference.Enabled)
	assert.Equal(t, constants.InferenceProviderZTDEngine, cfg.Inference.Provider)
	assert.True(t, cfg.Inference.Engine)
	assert.False(t, cfg.Inference.LlamaCppManaged)
	assert.Empty(t, cfg.Inference.LlamaCppEndpoint)
	assert.Equal(t, "/models", cfg.Inference.LlamaCppModelRoot)
	assert.Equal(t, 65536, cfg.Inference.LlamaCppTuning.CtxSize)
	assert.Equal(t, "all", cfg.Inference.LlamaCppTuning.GPULayers)
	assert.Equal(t, 1, cfg.Inference.LlamaCppTuning.ModelsMax)
}

func TestLoadInferenceEngineConfig_RejectsInvalidCombinations(t *testing.T) {
	workDir := testutil.TempDir(t)
	base := func(mutate func(*config.LoadOptions)) config.LoadOptions {
		opts := config.LoadOptions{
			OperatorEndpoint:           "gateway.local",
			WorkDir:                    workDir,
			OperatorCapabilities:       constants.OperatorCapabilities{constants.OperatorCapabilityInference},
			InferenceEngine:            true,
			InferenceLlamaCppModelRoot: "/models",
		}
		if mutate != nil {
			mutate(&opts)
		}
		return opts
	}

	cases := map[string]struct {
		opts config.LoadOptions
		want error
	}{
		"missing inference capability": {
			opts: base(func(o *config.LoadOptions) {
				o.OperatorCapabilities = constants.OperatorCapabilities{constants.OperatorCapabilityData}
			}),
			want: constants.ErrInferenceEngineRequiresInference,
		},
		"missing model root": {
			opts: base(func(o *config.LoadOptions) { o.InferenceLlamaCppModelRoot = "" }),
			want: constants.ErrInferenceLlamaCppModelRootRequired,
		},
		"conflicts with managed llamacpp": {
			opts: base(func(o *config.LoadOptions) { o.InferenceLlamaCppManaged = true }),
			want: constants.ErrInferenceProviderConflict,
		},
		"conflicts with llamacpp endpoint": {
			opts: base(func(o *config.LoadOptions) { o.InferenceLlamaCppEndpoint = "http://127.0.0.1:8080" }),
			want: constants.ErrInferenceProviderConflict,
		},
		"conflicts with ollama endpoint": {
			opts: base(func(o *config.LoadOptions) { o.InferenceOllamaEndpoint = "http://127.0.0.1:11434" }),
			want: constants.ErrInferenceProviderConflict,
		},
		"rejects managed server-bin": {
			opts: base(func(o *config.LoadOptions) { o.InferenceLlamaCppServerBin = "/usr/bin/llama-server" }),
			want: constants.ErrInferenceLlamaCppManagedFlagRequired,
		},
		"rejects managed port": {
			opts: base(func(o *config.LoadOptions) { o.InferenceLlamaCppPort = 11480 }),
			want: constants.ErrInferenceLlamaCppManagedFlagRequired,
		},
		"rejects parallel > 1": {
			opts: base(func(o *config.LoadOptions) { o.InferenceLlamaCppTuning.Parallel = 2 }),
			want: constants.ErrInferenceLlamaCppTuningInvalid,
		},
		"rejects unsupported keep-alive": {
			opts: base(func(o *config.LoadOptions) { o.InferenceKeepAlive = "5m" }),
			want: constants.ErrInferenceLlamaCppKeepAliveInvalid,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := config.Load(tc.opts)
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestLoadGateway_InferenceEngine(t *testing.T) {
	workDir := testutil.TempDir(t)
	cfg, err := config.LoadGateway(config.GatewayOptions{
		WorkDir:                    workDir,
		OperatorCapabilities:       constants.OperatorCapabilities{constants.OperatorCapabilityData, constants.OperatorCapabilityInference},
		InferenceEngine:            true,
		InferenceLlamaCppModelRoot: "/models",
		InferenceLlamaCppTuning:    config.LlamaCppTuning{CtxSize: 32768, GPULayers: "all", ModelsMax: 1},
		AllowTestPortZero:          true,
	})
	require.NoError(t, err)
	assert.True(t, cfg.Inference.Enabled)
	assert.True(t, cfg.Inference.Engine)
	assert.Equal(t, constants.InferenceProviderZTDEngine, cfg.Inference.Provider)
	assert.Equal(t, "/models", cfg.Inference.LlamaCppModelRoot)
}

func TestLoadInferenceEngineDecodeGuard(t *testing.T) {
	workDir := testutil.TempDir(t)
	_, err := config.Load(config.LoadOptions{
		WorkDir:                    workDir,
		OperatorEndpoint:           "localhost",
		OperatorCapabilities:       constants.OperatorCapabilities{constants.OperatorCapabilityData, constants.OperatorCapabilityInference},
		InferenceEngine:            false,
		InferenceEngineDecodeGuard: true,
		InferenceLlamaCppModelRoot: "/models",
	})
	require.ErrorIs(t, err, constants.ErrInferenceEngineRequiresInference)

	cfg, err := config.Load(config.LoadOptions{
		WorkDir:                    workDir,
		OperatorEndpoint:           "localhost",
		OperatorCapabilities:       constants.OperatorCapabilities{constants.OperatorCapabilityData, constants.OperatorCapabilityInference},
		InferenceEngine:            true,
		InferenceEngineDecodeGuard: true,
		InferenceLlamaCppModelRoot: "/models",
	})
	require.NoError(t, err)
	assert.True(t, cfg.Inference.Engine)
	assert.True(t, cfg.Inference.EngineDecodeGuard)
}

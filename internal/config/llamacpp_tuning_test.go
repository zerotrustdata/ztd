// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package config_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zerotrustdata/ztd/internal/config"
)

func TestLlamaCppTuning_ServerArgsCarriesEverySetField(t *testing.T) {
	tuning := config.LlamaCppTuning{CtxSize: 65536, GPULayers: "all", Parallel: 1, Device: "CUDA0", ModelsMax: 1}

	assert.Equal(t, []string{"--ctx-size", "65536", "--gpu-layers", "all", "--parallel", "1", "--device", "CUDA0", "--models-max", "1"}, tuning.ServerArgs())
}

func TestLlamaCppTuning_ServerArgsOmitsUnsetModelsMax(t *testing.T) {
	assert.Empty(t, config.LlamaCppTuning{}.ServerArgs())
	assert.Equal(t, []string{"--parallel", "1"}, config.LlamaCppTuning{Parallel: 1}.ServerArgs())
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package config

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// LlamaCppTuning is the typed llama-server tuning of a managed router. Each
// field is unset at its zero value, and an unset field leaves llama-server's
// own default in place. The router passes its argv to every model worker it
// spawns, so the tuning applies to each loaded model. Tuning is argv only:
// host LLAMA_ARG_* variables never reach the router.
type LlamaCppTuning struct {
	// CtxSize is --inference-llamacpp-ctx-size: the context window every model
	// is loaded with (llama-server --ctx-size). The window the router reports
	// in /props stays the only generation length bound.
	CtxSize int `json:"ctx_size,omitempty"`
	// GPULayers is --inference-llamacpp-gpu-layers: "auto", "all", or a
	// non-negative layer count (llama-server --gpu-layers).
	GPULayers string `json:"gpu_layers,omitempty"`
	// Parallel is --inference-llamacpp-parallel: server slots per model
	// (llama-server --parallel).
	Parallel int `json:"parallel,omitempty"`
	// Device is --inference-llamacpp-device: a comma-separated device list,
	// or "none" (llama-server --device).
	Device string `json:"device,omitempty"`
	// ModelsMax is --inference-llamacpp-models-max: models the router keeps
	// loaded at once (llama-server --models-max). The router consumes it and
	// never passes it to a model worker. Models loaded side by side share the
	// device, so llama-server's --fit can shrink a later model's context window.
	ModelsMax int `json:"models_max,omitempty"`
}

// llamaCppDeviceNamePattern matches one llama.cpp device name, for example
// CUDA0, Vulkan1, or Metal. A leading '-' would read as another flag.
var llamaCppDeviceNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]*$`)

// IsZero reports whether no tuning field is set.
func (t LlamaCppTuning) IsZero() bool {
	return t == LlamaCppTuning{}
}

// Validate rejects a tuning value llama-server would refuse or misread.
func (t LlamaCppTuning) Validate() error {
	if t.CtxSize < 0 || t.CtxSize > math.MaxInt32 {
		return fmt.Errorf("config: --inference-llamacpp-ctx-size %d: %w", t.CtxSize, constants.ErrInferenceLlamaCppTuningInvalid)
	}
	if t.Parallel < 0 || t.Parallel > math.MaxInt32 {
		return fmt.Errorf("config: --inference-llamacpp-parallel %d: %w", t.Parallel, constants.ErrInferenceLlamaCppTuningInvalid)
	}
	if t.ModelsMax < 0 || t.ModelsMax > math.MaxInt32 {
		return fmt.Errorf("config: --inference-llamacpp-models-max %d: %w", t.ModelsMax, constants.ErrInferenceLlamaCppTuningInvalid)
	}
	if !validLlamaCppGPULayers(t.GPULayers) {
		return fmt.Errorf("config: --inference-llamacpp-gpu-layers %q: %w", t.GPULayers, constants.ErrInferenceLlamaCppTuningInvalid)
	}
	if t.Device != "" {
		for name := range strings.SplitSeq(t.Device, ",") {
			if !llamaCppDeviceNamePattern.MatchString(name) {
				return fmt.Errorf("config: --inference-llamacpp-device %q: %w", t.Device, constants.ErrInferenceLlamaCppTuningInvalid)
			}
		}
	}
	return nil
}

func validLlamaCppGPULayers(value string) bool {
	switch value {
	case "", constants.LlamaCppGPULayersAuto, constants.LlamaCppGPULayersAll:
		return true
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	n, err := strconv.ParseInt(value, 10, 32)
	return err == nil && n >= 0
}

// ServerArgs returns the llama-server argv for each set field.
func (t LlamaCppTuning) ServerArgs() []string {
	var args []string
	if t.CtxSize > 0 {
		args = append(args, "--ctx-size", strconv.Itoa(t.CtxSize))
	}
	if t.GPULayers != "" {
		args = append(args, "--gpu-layers", t.GPULayers)
	}
	if t.Parallel > 0 {
		args = append(args, "--parallel", strconv.Itoa(t.Parallel))
	}
	if t.Device != "" {
		args = append(args, "--device", t.Device)
	}
	if t.ModelsMax > 0 {
		args = append(args, "--models-max", strconv.Itoa(t.ModelsMax))
	}
	return args
}

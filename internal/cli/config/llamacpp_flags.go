// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package config

import (
	"strconv"

	"github.com/spf13/pflag"

	"github.com/zerotrustdata/ztd/internal/config"
)

// Managed llama.cpp tuning flags, shared by ztd gw start and ztd operator
// start, forwarded by the Gateway re-exec and ztd operator deploy.
const (
	FlagInferenceLlamaCppCtxSize   = "inference-llamacpp-ctx-size"
	FlagInferenceLlamaCppGPULayers = "inference-llamacpp-gpu-layers"
	FlagInferenceLlamaCppParallel  = "inference-llamacpp-parallel"
	FlagInferenceLlamaCppDevice    = "inference-llamacpp-device"
	FlagInferenceLlamaCppModelsMax = "inference-llamacpp-models-max"
)

// LlamaCppTuningFlags lists the tuning flag names in registration order.
var LlamaCppTuningFlags = []string{FlagInferenceLlamaCppCtxSize, FlagInferenceLlamaCppGPULayers, FlagInferenceLlamaCppParallel, FlagInferenceLlamaCppDevice, FlagInferenceLlamaCppModelsMax}

// RegisterLlamaCppTuningFlags registers the managed llama.cpp tuning flags
// into t. Every flag is unset by default, which keeps llama-server's own
// default; config validates the values at load.
func RegisterLlamaCppTuningFlags(flags *pflag.FlagSet, t *config.LlamaCppTuning) {
	flags.IntVar(&t.CtxSize, FlagInferenceLlamaCppCtxSize, 0, "Context window every model loads with on the managed llama-server router (llama-server --ctx-size; default: llama-server's)")
	flags.StringVar(&t.GPULayers, FlagInferenceLlamaCppGPULayers, "", "Layers offloaded to the GPU on the managed router: auto, all, or a count (llama-server --gpu-layers; default: llama-server's)")
	flags.IntVar(&t.Parallel, FlagInferenceLlamaCppParallel, 0, "Server slots per model on the managed router (llama-server --parallel; default: llama-server's)")
	flags.StringVar(&t.Device, FlagInferenceLlamaCppDevice, "", "Comma-separated offload devices for the managed router, or none (llama-server --device; default: llama-server's)")
	flags.IntVar(&t.ModelsMax, FlagInferenceLlamaCppModelsMax, 0, "Models the managed router keeps loaded at once; 1 gives each model the whole device (llama-server --models-max; default: llama-server's)")
}

// LlamaCppTuningArgs returns the ztd argv that reproduces t: one flag per set
// field, for the Gateway re-exec.
func LlamaCppTuningArgs(t config.LlamaCppTuning) []string {
	var args []string
	if t.CtxSize != 0 {
		args = append(args, "--"+FlagInferenceLlamaCppCtxSize, strconv.Itoa(t.CtxSize))
	}
	if t.GPULayers != "" {
		args = append(args, "--"+FlagInferenceLlamaCppGPULayers, t.GPULayers)
	}
	if t.Parallel != 0 {
		args = append(args, "--"+FlagInferenceLlamaCppParallel, strconv.Itoa(t.Parallel))
	}
	if t.Device != "" {
		args = append(args, "--"+FlagInferenceLlamaCppDevice, t.Device)
	}
	if t.ModelsMax != 0 {
		args = append(args, "--"+FlagInferenceLlamaCppModelsMax, strconv.Itoa(t.ModelsMax))
	}
	return args
}

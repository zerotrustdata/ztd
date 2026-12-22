// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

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
	flags.IntVar(&t.CtxSize, FlagInferenceLlamaCppCtxSize, 0, "Context window every model loads with on --inference-llamacpp-managed or --inference-engine (default: model/runtime default)")
	flags.StringVar(&t.GPULayers, FlagInferenceLlamaCppGPULayers, "", "Layers offloaded to the GPU on --inference-llamacpp-managed or --inference-engine: auto, all, or a count")
	flags.IntVar(&t.Parallel, FlagInferenceLlamaCppParallel, 0, "Server slots per model on --inference-llamacpp-managed (default: llama-server's; --inference-engine supports 1)")
	flags.StringVar(&t.Device, FlagInferenceLlamaCppDevice, "", "Comma-separated offload devices on --inference-llamacpp-managed or --inference-engine, or none")
	flags.IntVar(&t.ModelsMax, FlagInferenceLlamaCppModelsMax, 0, "Models kept loaded at once on --inference-llamacpp-managed or --inference-engine; 1 gives each model the whole device")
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

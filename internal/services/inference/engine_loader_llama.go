// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build llamaengine

package inference

import (
	"context"

	"github.com/zerotrustdata/ztd/internal/services/engine/llama"
)

// engineBuilt reports whether the in-process llama.cpp engine is linked into
// this binary.
const engineBuilt = true

// defaultEngineModelLoader loads a GGUF model directly into this process via
// the statically linked llama.cpp runtime.
func defaultEngineModelLoader(ctx context.Context, p engineLoadParams) (engineModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return llama.Load(llama.Params{
		Path:       p.Path,
		Name:       p.Name,
		Device:     p.Device,
		NCtx:       p.NCtx,
		NBatch:     p.NBatch,
		NThreads:   p.NThreads,
		GPULayers:  p.GPULayers,
		Verbose:    p.Verbose,
		Slots:      p.Slots,
		SWAFull:    p.SWAFull,
		FlashAttn:  p.FlashAttn,
		CacheTypeK: p.CacheTypeK,
		CacheTypeV: p.CacheTypeV,
	})
}

// defaultEngineDeviceMemory queries live GPU VRAM via the linked llama.cpp
// backend devices so EngineBackend can proactively evict resident models or
// fail closed before attempting an OOM load.
func defaultEngineDeviceMemory(device string) (freeBytes, totalBytes uint64, ok bool) {
	return llama.DeviceMemory(device)
}

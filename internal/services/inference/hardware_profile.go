// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"fmt"
	"runtime"
	"slices"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/system"
)

const bytesPerMiB uint64 = 1 << 20

// HardwareInfo summarizes the local GPU and host RAM capabilities used to pick
// a zero-swap co-resident local model profile.
type HardwareInfo struct {
	OS                    string `json:"os"`
	Arch                  string `json:"arch"`
	GPUDetected           bool   `json:"gpu_detected"`
	GPUFreeBytes          uint64 `json:"gpu_free_bytes"`
	GPUTotalBytes         uint64 `json:"gpu_total_bytes"`
	HostRAMTotalBytes     uint64 `json:"host_ram_total_bytes"`
	HostRAMAvailableBytes uint64 `json:"host_ram_available_bytes"`
	UnifiedMemory         bool   `json:"unified_memory"`
	EngineBuilt           bool   `json:"engine_built"`
}

// EffectiveVRAMMiB returns the usable GPU memory budget in MiB for co-residency
// planning. On Apple Silicon unified memory, at most 5/8 (62.5%) of physical
// RAM is budgeted for GPU residency so macOS and interactive workloads keep
// comfortable headroom (16 GB -> local-8g, 24-32 GB -> local-16g, 48 GB+ -> local-pro).
func (h HardwareInfo) EffectiveVRAMMiB() uint64 {
	var gpuMiB uint64
	if h.GPUDetected && h.GPUTotalBytes > 0 {
		gpuMiB = h.GPUTotalBytes / bytesPerMiB
	}
	if h.UnifiedMemory && h.HostRAMTotalBytes > 0 {
		unifiedCapMiB := (h.HostRAMTotalBytes / bytesPerMiB) * 5 / 8
		if gpuMiB == 0 || gpuMiB > unifiedCapMiB {
			return unifiedCapMiB
		}
		return gpuMiB
	}
	return gpuMiB
}

// HostRAMTotalMiB returns total host RAM in MiB.
func (h HardwareInfo) HostRAMTotalMiB() uint64 {
	return h.HostRAMTotalBytes / bytesPerMiB
}

// ResolvedProfile is the deterministic output of SelectHardwareProfile: the
// chosen profile, exact pinned artifacts to stage, VRAM/download budgets, and
// any host-specific advisories.
type ResolvedProfile struct {
	Profile            HardwareProfileSpec `json:"profile"`
	Mode               LocalStackMode      `json:"mode"`
	Artifacts          []ModelArtifactSpec `json:"artifacts"`
	EffectiveVRAMMiB   uint64              `json:"effective_vram_mib"`
	EstimatedVRAMMiB   uint64              `json:"estimated_vram_mib"`
	TotalDownloadBytes int64               `json:"total_download_bytes"`
	DedicatedTribunal  bool                `json:"dedicated_tribunal"`
	SelectionReason    string              `json:"selection_reason"`
	Warnings           []string            `json:"warnings,omitempty"`
}

// ProbeHardware inspects local GPU memory via the linked llama.cpp runtime and
// host RAM via internal/services/system. It performs no network or disk writes.
func ProbeHardware(device string) HardwareInfo {
	freeVRAM, totalVRAM, gpuOK := defaultEngineDeviceMemory(device)
	mem := system.GetMemoryDetails()

	var ramTotalBytes, ramAvailBytes uint64
	if mem.TotalMB > 0 {
		ramTotalBytes = uint64(mem.TotalMB) * bytesPerMiB
	}
	if mem.AvailableMB > 0 {
		ramAvailBytes = uint64(mem.AvailableMB) * bytesPerMiB
	}

	unified := runtime.GOOS == "darwin" && runtime.GOARCH == "arm64"
	return HardwareInfo{
		OS:                    runtime.GOOS,
		Arch:                  runtime.GOARCH,
		GPUDetected:           gpuOK && totalVRAM > 0,
		GPUFreeBytes:          freeVRAM,
		GPUTotalBytes:         totalVRAM,
		HostRAMTotalBytes:     ramTotalBytes,
		HostRAMAvailableBytes: ramAvailBytes,
		UnifiedMemory:         unified,
		EngineBuilt:           engineBuilt,
	}
}

// SelectHardwareProfile deterministically selects a co-resident hardware
// profile from manifest given hw, mode, and optional explicit profile override
// (empty or HardwareProfileAuto selects automatically).
func SelectHardwareProfile(
	manifest *ModelManifest,
	hw HardwareInfo,
	mode LocalStackMode,
	requested HardwareProfileID,
) (ResolvedProfile, error) {
	if manifest == nil {
		return ResolvedProfile{}, constants.ErrModelManifestInvalid
	}
	if mode == "" {
		mode = LocalStackModeHybrid
	}
	if _, err := ParseLocalStackMode(string(mode)); err != nil {
		return ResolvedProfile{}, err
	}
	if requested == "" {
		requested = HardwareProfileAuto
	}
	if _, err := ParseHardwareProfileID(string(requested)); err != nil {
		return ResolvedProfile{}, err
	}

	effectiveVRAMMiB := hw.EffectiveVRAMMiB()

	var chosen HardwareProfileSpec
	var reason string
	if requested != HardwareProfileAuto {
		spec, err := manifest.ProfileByID(requested)
		if err != nil {
			return ResolvedProfile{}, err
		}
		if !slices.Contains(spec.SupportedModes, mode) {
			return ResolvedProfile{}, fmt.Errorf("local models: profile %q does not support mode %q: %w", spec.ID, mode, constants.ErrModelProfileUnsupported)
		}
		chosen = spec
		reason = fmt.Sprintf("explicitly selected profile %s", spec.ID)
	} else {
		var matched bool
		// Profiles in the manifest are ordered highest-capacity to lowest,
		// but sort candidates by MinVRAMMiB descending so selection is
		// independent of JSON ordering.
		candidates := append([]HardwareProfileSpec(nil), manifest.Profiles...)
		slices.SortFunc(candidates, func(a, b HardwareProfileSpec) int {
			switch {
			case a.MinVRAMMiB > b.MinVRAMMiB:
				return -1
			case a.MinVRAMMiB < b.MinVRAMMiB:
				return 1
			default:
				return 0
			}
		})
		for _, candidate := range candidates {
			if !slices.Contains(candidate.SupportedModes, mode) {
				continue
			}
			if effectiveVRAMMiB >= candidate.MinVRAMMiB {
				chosen = candidate
				matched = true
				break
			}
		}
		if !matched {
			return ResolvedProfile{}, fmt.Errorf(
				"local models: host effective GPU memory (%d MiB) does not meet any profile supporting mode %q (sovereign mode requires local-16g or local-pro): %w",
				effectiveVRAMMiB, mode, constants.ErrModelProfileUnsupported,
			)
		}
		if effectiveVRAMMiB > 0 {
			reason = fmt.Sprintf("auto-selected %s for %d MiB effective GPU memory", chosen.ID, effectiveVRAMMiB)
		} else {
			reason = fmt.Sprintf("auto-selected %s (no GPU VRAM detected; CPU-only mode)", chosen.ID)
		}
	}

	artifacts, err := manifest.ArtifactsForProfile(chosen.ID, mode)
	if err != nil {
		return ResolvedProfile{}, err
	}

	var totalDownload int64
	for _, a := range artifacts {
		totalDownload += a.SizeBytes
	}
	estVRAMMiB := estimateCoResidentVRAMMiB(chosen, artifacts)

	// On local-16g in sovereign mode, models_max=2 means Dash and Primary swap
	// cleanly via EngineBackend's KV flush rather than all 3 sitting hot at once.
	var warnings []string
	if chosen.ID == HardwareProfileLocal16G && mode == LocalStackModeSovereign {
		warnings = append(warnings, "sovereign mode on local-16g uses models_max=2 LRU residency with KV-cache flush between Dash and Primary; local-pro (24 GB+ GPU) keeps all three tiers resident with zero swaps")
	}
	if chosen.GPULayers != "0" && effectiveVRAMMiB < chosen.MinVRAMMiB {
		warnings = append(warnings, fmt.Sprintf("detected effective GPU memory (%d MiB) is below profile %s minimum (%d MiB)", effectiveVRAMMiB, chosen.ID, chosen.MinVRAMMiB))
	}
	if hw.GPUDetected && hw.GPUFreeBytes > 0 && chosen.GPULayers != "0" {
		freeMiB := hw.GPUFreeBytes / bytesPerMiB
		if freeMiB < estVRAMMiB {
			warnings = append(warnings, fmt.Sprintf("live free GPU VRAM (%d MiB) is currently below estimated co-resident footprint (%d MiB); close other GPU workloads before starting", freeMiB, estVRAMMiB))
		}
	}
	if hostRAMMiB := hw.HostRAMTotalMiB(); hostRAMMiB > 0 && hostRAMMiB < chosen.MinHostRAMMiB {
		warnings = append(warnings, fmt.Sprintf("host RAM (%d MiB) is below recommended minimum (%d MiB) for profile %s", hostRAMMiB, chosen.MinHostRAMMiB, chosen.ID))
	}
	if !hw.EngineBuilt {
		warnings = append(warnings, "in-process llama.cpp engine is not compiled into this binary; rebuild with default native build tags or use a managed llama.cpp runtime")
	}

	return ResolvedProfile{
		Profile:            chosen,
		Mode:               mode,
		Artifacts:          artifacts,
		EffectiveVRAMMiB:   effectiveVRAMMiB,
		EstimatedVRAMMiB:   estVRAMMiB,
		TotalDownloadBytes: totalDownload,
		DedicatedTribunal:  chosen.DedicatedTribunal,
		SelectionReason:    reason,
		Warnings:           warnings,
	}, nil
}

// estimateCoResidentVRAMMiB computes the peak concurrent GPU VRAM footprint in
// MiB across the Engine Operator (capped at chosen.ModelsMax resident models:
// arbiter plus the top ModelsMax-1 remaining models by EstVRAMMiB) and, when
// chosen.DedicatedTribunal is enabled, the isolated 5-seat Tribunal Operator's
// arbiter copy (INV-MOD-ROLE-04).
func estimateCoResidentVRAMMiB(chosen HardwareProfileSpec, artifacts []ModelArtifactSpec) uint64 {
	if chosen.GPULayers == "0" || len(artifacts) == 0 {
		return 0
	}
	maxResident := chosen.ModelsMax
	if maxResident <= 0 {
		maxResident = 1
	}

	var arbiter *ModelArtifactSpec
	others := make([]uint64, 0, len(artifacts))
	for i := range artifacts {
		a := artifacts[i]
		if a.Role == LocalModelRoleArbiter && arbiter == nil {
			arb := a
			arbiter = &arb
			continue
		}
		others = append(others, a.EstVRAMMiB)
	}
	slices.SortFunc(others, func(a, b uint64) int {
		switch {
		case a > b:
			return -1
		case a < b:
			return 1
		default:
			return 0
		}
	})

	var total uint64
	remainingSlots := maxResident
	if arbiter != nil {
		total += arbiter.EstVRAMMiB
		remainingSlots--
		if chosen.DedicatedTribunal {
			total += arbiter.EstVRAMMiB
		}
	}
	for i := 0; i < len(others) && i < remainingSlots; i++ {
		total += others[i]
	}
	return total
}

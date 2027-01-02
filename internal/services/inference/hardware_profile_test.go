// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

const gib uint64 = 1 << 30

func TestSelectHardwareProfile_AutoSelectionMatrix(t *testing.T) {
	manifest, err := DefaultModelManifest()
	require.NoError(t, err)

	tests := []struct {
		name              string
		hw                HardwareInfo
		mode              LocalStackMode
		wantProfile       HardwareProfileID
		wantArtifacts     []string
		wantDedicatedTrib bool
		wantWarnings      bool
	}{
		{
			name: "8 GB discrete GPU hybrid selects local-8g with Granite-3B",
			hw: HardwareInfo{
				OS: "linux", Arch: "amd64",
				GPUDetected: true, GPUTotalBytes: 8 * gib, GPUFreeBytes: 7600 << 20,
				HostRAMTotalBytes: 16 * gib, EngineBuilt: true,
			},
			mode:              LocalStackModeHybrid,
			wantProfile:       HardwareProfileLocal8G,
			wantArtifacts:     []string{"ztd-arbiter-e2b-v4-Q4_K_M", "ztd-dash-granite42-3b-v1-Q4_K_M"},
			wantDedicatedTrib: false,
		},
		{
			name: "16 GB RTX 4070 Ti SUPER hybrid selects local-16g with K2-4B and dedicated tribunal",
			hw: HardwareInfo{
				OS: "linux", Arch: "amd64",
				GPUDetected: true, GPUTotalBytes: 16 * gib, GPUFreeBytes: 15 * gib,
				HostRAMTotalBytes: 32 * gib, EngineBuilt: true,
			},
			mode:              LocalStackModeHybrid,
			wantProfile:       HardwareProfileLocal16G,
			wantArtifacts:     []string{"ztd-arbiter-e2b-v4-Q4_K_M", "ztd-dash-k2-4b-v1-Q4_K_M"},
			wantDedicatedTrib: true,
		},
		{
			name: "16 GB GPU sovereign selects local-16g with primary and swap advisory",
			hw: HardwareInfo{
				OS: "linux", Arch: "amd64",
				GPUDetected: true, GPUTotalBytes: 16 * gib, GPUFreeBytes: 15 * gib,
				HostRAMTotalBytes: 32 * gib, EngineBuilt: true,
			},
			mode:              LocalStackModeSovereign,
			wantProfile:       HardwareProfileLocal16G,
			wantArtifacts:     []string{"ztd-arbiter-e2b-v4-Q4_K_M", "ztd-dash-k2-4b-v1-Q4_K_M", "gemma4-e4b-zero-trust-sage-v1-Q4_K_M"},
			wantDedicatedTrib: true,
			wantWarnings:      true,
		},
		{
			name: "24 GB RTX 4090 sovereign selects local-pro zero-swap",
			hw: HardwareInfo{
				OS: "linux", Arch: "amd64",
				GPUDetected: true, GPUTotalBytes: 24 * gib, GPUFreeBytes: 23 * gib,
				HostRAMTotalBytes: 64 * gib, EngineBuilt: true,
			},
			mode:              LocalStackModeSovereign,
			wantProfile:       HardwareProfileLocalPro,
			wantArtifacts:     []string{"ztd-arbiter-e2b-v4-Q4_K_M", "ztd-dash-k2-4b-v1-Q4_K_M", "gemma4-e4b-zero-trust-sage-v1-Q4_K_M"},
			wantDedicatedTrib: true,
		},
		{
			name: "16 GB Apple Silicon unified memory selects local-8g",
			hw: HardwareInfo{
				OS: "darwin", Arch: "arm64",
				UnifiedMemory: true, HostRAMTotalBytes: 16 * gib, EngineBuilt: true,
			},
			mode:              LocalStackModeHybrid,
			wantProfile:       HardwareProfileLocal8G,
			wantArtifacts:     []string{"ztd-arbiter-e2b-v4-Q4_K_M", "ztd-dash-granite42-3b-v1-Q4_K_M"},
			wantDedicatedTrib: false,
		},
		{
			name: "32 GB Apple Silicon unified memory selects local-16g",
			hw: HardwareInfo{
				OS: "darwin", Arch: "arm64",
				UnifiedMemory: true, GPUDetected: true, GPUTotalBytes: 24 * gib,
				HostRAMTotalBytes: 32 * gib, EngineBuilt: true,
			},
			mode:              LocalStackModeHybrid,
			wantProfile:       HardwareProfileLocal16G,
			wantArtifacts:     []string{"ztd-arbiter-e2b-v4-Q4_K_M", "ztd-dash-k2-4b-v1-Q4_K_M"},
			wantDedicatedTrib: true,
		},
		{
			name: "48 GB Apple Silicon unified memory selects local-pro",
			hw: HardwareInfo{
				OS: "darwin", Arch: "arm64",
				UnifiedMemory: true, GPUDetected: true, GPUTotalBytes: 36 * gib,
				HostRAMTotalBytes: 48 * gib, EngineBuilt: true,
			},
			mode:              LocalStackModeSovereign,
			wantProfile:       HardwareProfileLocalPro,
			wantArtifacts:     []string{"ztd-arbiter-e2b-v4-Q4_K_M", "ztd-dash-k2-4b-v1-Q4_K_M", "gemma4-e4b-zero-trust-sage-v1-Q4_K_M"},
			wantDedicatedTrib: true,
		},
		{
			name: "CPU-only workstation selects local-edge with FunctionGemma-270M",
			hw: HardwareInfo{
				OS: "linux", Arch: "amd64",
				GPUDetected: false, HostRAMTotalBytes: 16 * gib, EngineBuilt: true,
			},
			mode:              LocalStackModeHybrid,
			wantProfile:       HardwareProfileLocalEdge,
			wantArtifacts:     []string{"ztd-arbiter-e2b-v4-Q4_K_M", "functiongemma-270m-zero-trust-dash-v3-Q8_0"},
			wantDedicatedTrib: false,
		},
		{
			name: "low-RAM WSL warns when below minimum host RAM",
			hw: HardwareInfo{
				OS: "linux", Arch: "amd64",
				GPUDetected: false, HostRAMTotalBytes: 4 * gib, EngineBuilt: true,
			},
			mode:              LocalStackModeHybrid,
			wantProfile:       HardwareProfileLocalEdge,
			wantArtifacts:     []string{"ztd-arbiter-e2b-v4-Q4_K_M", "functiongemma-270m-zero-trust-dash-v3-Q8_0"},
			wantDedicatedTrib: false,
			wantWarnings:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolved, err := SelectHardwareProfile(manifest, tt.hw, tt.mode, HardwareProfileAuto)
			require.NoError(t, err)
			assert.Equal(t, tt.wantProfile, resolved.Profile.ID)
			assert.Equal(t, tt.wantDedicatedTrib, resolved.DedicatedTribunal)

			gotIDs := make([]string, 0, len(resolved.Artifacts))
			for _, a := range resolved.Artifacts {
				gotIDs = append(gotIDs, a.ID)
			}
			assert.Equal(t, tt.wantArtifacts, gotIDs)
			assert.Positive(t, resolved.TotalDownloadBytes)
			if tt.wantProfile == HardwareProfileLocalEdge {
				assert.Zero(t, resolved.EstimatedVRAMMiB)
			} else {
				assert.Positive(t, resolved.EstimatedVRAMMiB)
			}
			if tt.wantWarnings {
				assert.NotEmpty(t, resolved.Warnings)
			} else {
				assert.Empty(t, resolved.Warnings)
			}
		})
	}
}

func TestSelectHardwareProfile_FailsClosedOnUnsupportedModeOrHardware(t *testing.T) {
	manifest, err := DefaultModelManifest()
	require.NoError(t, err)

	// 8 GB GPU cannot auto-select sovereign mode.
	_, err = SelectHardwareProfile(manifest, HardwareInfo{
		GPUDetected: true, GPUTotalBytes: 8 * gib, HostRAMTotalBytes: 16 * gib, EngineBuilt: true,
	}, LocalStackModeSovereign, HardwareProfileAuto)
	require.ErrorIs(t, err, constants.ErrModelProfileUnsupported)

	// Explicit local-8g with sovereign fails closed.
	_, err = SelectHardwareProfile(manifest, HardwareInfo{
		GPUDetected: true, GPUTotalBytes: 16 * gib, HostRAMTotalBytes: 32 * gib, EngineBuilt: true,
	}, LocalStackModeSovereign, HardwareProfileLocal8G)
	require.ErrorIs(t, err, constants.ErrModelProfileUnsupported)

	// Unknown mode or profile fails closed.
	_, err = SelectHardwareProfile(manifest, HardwareInfo{}, LocalStackMode("turbo"), HardwareProfileAuto)
	require.ErrorIs(t, err, constants.ErrModelProfileUnsupported)

	_, err = SelectHardwareProfile(manifest, HardwareInfo{}, LocalStackModeHybrid, HardwareProfileID("local-99g"))
	require.ErrorIs(t, err, constants.ErrModelProfileUnsupported)
}

func TestSelectHardwareProfile_Local16GSovereignCoResidentVRAMAndLowFreeWarning(t *testing.T) {
	manifest, err := DefaultModelManifest()
	require.NoError(t, err)

	// local-16g sovereign has models_max=2 + dedicated_tribunal=true:
	// Engine holds arbiter (3277) + largest remaining model primary (6400) = 9677 MiB,
	// plus dedicated Tribunal arbiter (3277) = 12954 MiB (NOT all 3 models at once = 16854 MiB).
	clean16G, err := SelectHardwareProfile(manifest, HardwareInfo{
		OS: "linux", Arch: "amd64",
		GPUDetected: true, GPUTotalBytes: 16 * gib, GPUFreeBytes: 15 * gib,
		HostRAMTotalBytes: 32 * gib, EngineBuilt: true,
	}, LocalStackModeSovereign, HardwareProfileLocal16G)
	require.NoError(t, err)
	assert.Equal(t, uint64(3277+6400+3277), clean16G.EstimatedVRAMMiB)
	for _, w := range clean16G.Warnings {
		assert.NotContains(t, w, "live free GPU VRAM", "15 GiB free is above 12954 MiB co-resident footprint")
	}

	// When free GPU VRAM genuinely drops below 12954 MiB on local-16g sovereign,
	// the live low-free-VRAM warning must fire (no exemption).
	lowFree16G, err := SelectHardwareProfile(manifest, HardwareInfo{
		OS: "linux", Arch: "amd64",
		GPUDetected: true, GPUTotalBytes: 16 * gib, GPUFreeBytes: 10 * gib,
		HostRAMTotalBytes: 32 * gib, EngineBuilt: true,
	}, LocalStackModeSovereign, HardwareProfileLocal16G)
	require.NoError(t, err)
	assert.Equal(t, uint64(12954), lowFree16G.EstimatedVRAMMiB)
	var sawLowFreeWarning bool
	for _, w := range lowFree16G.Warnings {
		if strings.Contains(w, "live free GPU VRAM") {
			sawLowFreeWarning = true
		}
	}
	assert.True(t, sawLowFreeWarning, "expected live free GPU VRAM warning on local-16g sovereign with 10 GiB free, got: %v", lowFree16G.Warnings)
}

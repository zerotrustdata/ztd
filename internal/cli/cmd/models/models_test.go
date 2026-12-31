// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package modelscmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/inference"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func syntheticGGUF(arch string, fileType uint32, decisionType string) []byte {
	var buf bytes.Buffer
	buf.WriteString("GGUF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(0))
	kvCount := uint64(2)
	if decisionType != "" {
		kvCount = 3
	}
	_ = binary.Write(&buf, binary.LittleEndian, kvCount)
	writeKVString := func(k, v string) {
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(k)))
		buf.WriteString(k)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(8))
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(v)))
		buf.WriteString(v)
	}
	writeKVUint32 := func(k string, v uint32) {
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(k)))
		buf.WriteString(k)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(4))
		_ = binary.Write(&buf, binary.LittleEndian, v)
	}
	writeKVString("general.architecture", arch)
	writeKVUint32("general.file_type", fileType)
	if decisionType != "" {
		writeKVString(arch+".decision.type", decisionType)
	}
	return buf.Bytes()
}

func TestModelsCatalogAndStatus_JSONOutput(t *testing.T) {
	fileSvc, _ := cmdtest.NewCmdTestEnv(t)
	deps := modelsDeps{
		newFileSvc:   cmdtest.FileSvcFactoryFor(fileSvc),
		loadManifest: inference.DefaultModelManifest,
		probeHardware: func(string) inference.HardwareInfo {
			return inference.HardwareInfo{
				OS: "linux", Arch: "amd64",
				GPUDetected: true, GPUTotalBytes: 16 << 30, GPUFreeBytes: 15 << 30,
				HostRAMTotalBytes: 32 << 30, EngineBuilt: true,
			}
		},
	}

	// Catalog JSON
	catalogCmd := cmdWithDeps(deps)
	root := cmdtest.GlobalJSONRoot(t, catalogCmd)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"models", "catalog"})
	require.NoError(t, root.Execute())

	var manifest inference.ModelManifest
	require.NoError(t, json.Unmarshal(out.Bytes(), &manifest))
	assert.Len(t, manifest.Artifacts, 5)
	assert.Len(t, manifest.Profiles, 4)

	// Status JSON
	out.Reset()
	statusCmd := cmdWithDeps(deps)
	root2 := cmdtest.GlobalJSONRoot(t, statusCmd)
	root2.SetOut(&out)
	root2.SetErr(&out)
	root2.SetArgs([]string{"models", "status"})
	require.NoError(t, root2.Execute())

	var status statusOutput
	require.NoError(t, json.Unmarshal(out.Bytes(), &status))
	assert.Equal(t, inference.HardwareProfileLocal16G, status.Resolved.Profile.ID)
	assert.Len(t, status.Inspection.Artifacts, 5)
}

func TestModelsPullVerifyImportAndPrune_EndToEndCLI(t *testing.T) {
	fileSvc, _ := cmdtest.NewCmdTestEnv(t)
	payload := append(syntheticGGUF("gemma4", 15, "pplx-decider"), bytes.Repeat([]byte("M"), 512)...)
	sum := sha256.Sum256(payload)
	spec := inference.ModelArtifactSpec{
		ID:          "cli-arbiter-e2b-Q4_K_M",
		Role:        inference.LocalModelRoleArbiter,
		DisplayName: "CLI Arbiter",
		Filename:    "cli-arbiter-e2b-Q4_K_M.gguf",
		SizeBytes:   int64(len(payload)),
		SHA256:      hex.EncodeToString(sum[:]),
		License:     "Apache-2.0",
		EstVRAMMiB:  256,
		GGUF: inference.GGUFExpectations{
			Architecture: "gemma4",
			Quantization: "Q4_K_M",
			DecisionType: "pplx-decider",
		},
		Mirrors: []inference.DownloadMirrorSpec{
			{Name: "test-mirror", URL: "https://mirror.example.invalid/cli-arbiter-e2b-Q4_K_M.gguf"},
		},
	}
	manifest := &inference.ModelManifest{
		SchemaVersion: "1.0.0",
		Release:       "test",
		Artifacts:     []inference.ModelArtifactSpec{spec},
		Profiles: []inference.HardwareProfileSpec{
			{
				ID:              inference.HardwareProfileLocalEdge,
				DisplayName:     "Edge",
				MinHostRAMMiB:   1024,
				CtxSize:         8192,
				DecisionCtxSize: 8192,
				KVCacheType:     "q8_0",
				FlashAttn:       "auto",
				GPULayers:       "0",
				ModelsMax:       1,
				SupportedModes:  []inference.LocalStackMode{inference.LocalStackModeHybrid},
				Roles: []inference.ProfileRoleBinding{
					{Role: inference.LocalModelRoleArbiter, ArtifactID: spec.ID, Modes: []inference.LocalStackMode{inference.LocalStackModeHybrid}},
				},
			},
		},
	}

	deps := modelsDeps{
		newFileSvc:   cmdtest.FileSvcFactoryFor(fileSvc),
		loadManifest: func() (*inference.ModelManifest, error) { return manifest, nil },
		probeHardware: func(string) inference.HardwareInfo {
			return inference.HardwareInfo{OS: "linux", Arch: "amd64", HostRAMTotalBytes: 8 << 30, EngineBuilt: true}
		},
		transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(payload)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	// Pull
	var out bytes.Buffer
	pullCmd := cmdWithDeps(deps)
	pullCmd.SetOut(&out)
	pullCmd.SetErr(&out)
	pullCmd.SetArgs([]string{"pull", "--profile", "local-edge"})
	require.NoError(t, pullCmd.Execute())
	assert.Contains(t, out.String(), "OK cli-arbiter-e2b-Q4_K_M")

	// Verify
	out.Reset()
	verifyCmd := cmdWithDeps(deps)
	verifyCmd.SetOut(&out)
	verifyCmd.SetErr(&out)
	verifyCmd.SetArgs([]string{"verify", "--model", spec.ID})
	require.NoError(t, verifyCmd.Execute())
	assert.Contains(t, out.String(), "verified")

	// Add untracked directory and verify prune --yes removes it cleanly.
	staleRel := path.Join(constants.LocalModelsDirname, "old-model", "old.gguf")
	require.NoError(t, fileSvc.WriteFile(context.Background(), staleRel, []byte("stale"), constants.PermFilePublic))

	out.Reset()
	pruneCmd := cmdWithDeps(deps)
	pruneCmd.SetOut(&out)
	pruneCmd.SetErr(&out)
	pruneCmd.SetArgs([]string{"prune", "--yes"})
	require.NoError(t, pruneCmd.Execute())
	assert.Contains(t, out.String(), "Removed")

	exists, err := fileSvc.FileExists(context.Background(), staleRel)
	require.NoError(t, err)
	assert.False(t, exists)

	// Offline import from directory into a fresh runtime root.
	fileSvc2, _ := cmdtest.NewCmdTestEnv(t)
	bundleDir := filepath.Join(testutil.TempDir(t), "offline-bundle")
	require.NoError(t, os.MkdirAll(bundleDir, constants.PermDirStandard))
	require.NoError(t, os.WriteFile(filepath.Join(bundleDir, spec.Filename), payload, constants.PermFilePublic))

	deps2 := deps
	deps2.newFileSvc = cmdtest.FileSvcFactoryFor(fileSvc2)
	deps2.transport = nil // Prove zero network transport required.

	out.Reset()
	importCmd := cmdWithDeps(deps2)
	importCmd.SetOut(&out)
	importCmd.SetErr(&out)
	importCmd.SetArgs([]string{"import", "--bundle", bundleDir, "--model", spec.ID})
	require.NoError(t, importCmd.Execute())
	assert.Contains(t, out.String(), "Imported cli-arbiter-e2b-Q4_K_M")
}

func TestModelsVerifyFailuresAndPruneConfirmationAbort(t *testing.T) {
	fileSvc, _ := cmdtest.NewCmdTestEnv(t)
	payload := append(syntheticGGUF("gemma4", 15, "pplx-decider"), bytes.Repeat([]byte("V"), 256)...)
	sum := sha256.Sum256(payload)
	spec := inference.ModelArtifactSpec{
		ID:          "cli-verify-e2b-Q4_K_M",
		Role:        inference.LocalModelRoleArbiter,
		DisplayName: "CLI Verify Arbiter",
		Filename:    "cli-verify-e2b-Q4_K_M.gguf",
		SizeBytes:   int64(len(payload)),
		SHA256:      hex.EncodeToString(sum[:]),
		License:     "Apache-2.0",
		EstVRAMMiB:  256,
		GGUF: inference.GGUFExpectations{
			Architecture: "gemma4",
			Quantization: "Q4_K_M",
			DecisionType: "pplx-decider",
		},
		Mirrors: []inference.DownloadMirrorSpec{
			{Name: "test-mirror", URL: "https://mirror.example.invalid/cli-verify-e2b-Q4_K_M.gguf"},
		},
	}
	manifest := &inference.ModelManifest{
		SchemaVersion: "1.0.0",
		Release:       "test",
		Artifacts:     []inference.ModelArtifactSpec{spec},
		Profiles: []inference.HardwareProfileSpec{
			{
				ID:              inference.HardwareProfileLocalEdge,
				DisplayName:     "Edge",
				MinHostRAMMiB:   1024,
				CtxSize:         8192,
				DecisionCtxSize: 8192,
				KVCacheType:     "q8_0",
				FlashAttn:       "auto",
				GPULayers:       "0",
				ModelsMax:       1,
				SupportedModes:  []inference.LocalStackMode{inference.LocalStackModeHybrid},
				Roles: []inference.ProfileRoleBinding{
					{Role: inference.LocalModelRoleArbiter, ArtifactID: spec.ID, Modes: []inference.LocalStackMode{inference.LocalStackModeHybrid}},
				},
			},
		},
	}
	deps := modelsDeps{
		newFileSvc:   cmdtest.FileSvcFactoryFor(fileSvc),
		loadManifest: func() (*inference.ModelManifest, error) { return manifest, nil },
		probeHardware: func(string) inference.HardwareInfo {
			return inference.HardwareInfo{OS: "linux", Arch: "amd64", HostRAMTotalBytes: 8 << 30, EngineBuilt: true}
		},
	}

	t.Run("pull rejects mutually exclusive --model and --role", func(t *testing.T) {
		var out bytes.Buffer
		cmd := cmdWithDeps(deps)
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"pull", "--model", spec.ID, "--role", "arbiter"})
		err := cmd.Execute()
		require.ErrorIs(t, err, constants.ErrModelStageRequestInvalid)
	})

	t.Run("verify missing model fails closed in JSON mode with wrapped error", func(t *testing.T) {
		var out, errOut bytes.Buffer
		verifyCmd := cmdWithDeps(deps)
		root := cmdtest.GlobalJSONRoot(t, verifyCmd)
		root.SilenceUsage = true
		root.SilenceErrors = true
		root.SetOut(&out)
		root.SetErr(&errOut)
		root.SetArgs([]string{"models", "verify", "--model", spec.ID})
		err := root.Execute()
		require.ErrorIs(t, err, constants.ErrModelOfflineMissing)
		assert.Contains(t, err.Error(), "models verify:")

		var insp inference.LocalModelsInspection
		require.NoError(t, json.Unmarshal(out.Bytes(), &insp))
		require.Len(t, insp.Artifacts, 1)
		assert.Equal(t, inference.LocalModelStateMissing, insp.Artifacts[0].State)
	})

	t.Run("verify corrupt digest fails closed", func(t *testing.T) {
		corrupt := append([]byte(nil), payload...)
		corrupt[len(corrupt)-1] ^= 0xff
		require.NoError(t, fileSvc.WriteFile(context.Background(), inference.LocalModelRelPath(spec), corrupt, constants.PermFilePublic))

		var out bytes.Buffer
		cmd := cmdWithDeps(deps)
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"verify", "--model", spec.ID})
		err := cmd.Execute()
		require.ErrorIs(t, err, constants.ErrModelDigestMismatch)
	})

	t.Run("prune without --yes aborts and preserves untracked files", func(t *testing.T) {
		staleRel := path.Join(constants.LocalModelsDirname, "untracked-dir", "old.gguf")
		require.NoError(t, fileSvc.WriteFile(context.Background(), staleRel, []byte("stale"), constants.PermFilePublic))

		var out bytes.Buffer
		cmd := cmdWithDeps(deps)
		cmd.SetIn(bytes.NewBufferString("n\n"))
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"prune"})
		err := cmd.Execute()
		require.ErrorIs(t, err, constants.ErrConfirmationAborted)

		exists, statErr := fileSvc.FileExists(context.Background(), staleRel)
		require.NoError(t, statErr)
		assert.True(t, exists, "aborted prune must leave untracked files untouched")
	})
}

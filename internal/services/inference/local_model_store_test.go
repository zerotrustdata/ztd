// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func buildTestManifestWithPayload(t *testing.T, payload []byte) (*ModelManifest, ModelArtifactSpec) {
	t.Helper()
	sum := sha256.Sum256(payload)
	spec := ModelArtifactSpec{
		ID:          "test-arbiter-e2b-Q4_K_M",
		Role:        LocalModelRoleArbiter,
		DisplayName: "Test Arbiter",
		Filename:    "test-arbiter-e2b-Q4_K_M.gguf",
		SizeBytes:   int64(len(payload)),
		SHA256:      hex.EncodeToString(sum[:]),
		License:     "Apache-2.0",
		EstVRAMMiB:  256,
		GGUF: GGUFExpectations{
			Architecture: "gemma4",
			Quantization: "Q4_K_M",
			DecisionType: "pplx-decider",
		},
		Mirrors: []DownloadMirrorSpec{
			{Name: "primary", URL: "https://mirror-a.example.invalid/test-arbiter-e2b-Q4_K_M.gguf"},
			{Name: "fallback", URL: "https://mirror-b.example.invalid/test-arbiter-e2b-Q4_K_M.gguf"},
		},
	}
	manifest := &ModelManifest{
		SchemaVersion: "1.0.0",
		Release:       "test",
		Artifacts:     []ModelArtifactSpec{spec},
		Profiles: []HardwareProfileSpec{
			{
				ID:              HardwareProfileLocalEdge,
				DisplayName:     "Test Edge",
				MinHostRAMMiB:   1024,
				CtxSize:         8192,
				DecisionCtxSize: 8192,
				KVCacheType:     "q8_0",
				FlashAttn:       "auto",
				GPULayers:       "0",
				ModelsMax:       1,
				SupportedModes:  []LocalStackMode{LocalStackModeHybrid},
				Roles: []ProfileRoleBinding{
					{Role: LocalModelRoleArbiter, ArtifactID: spec.ID, Modes: []LocalStackMode{LocalStackModeHybrid}},
				},
			},
		},
	}
	require.NoError(t, ValidateModelManifest(manifest))
	return manifest, spec
}

func TestStageModelPack_ResumesPartialDownloadAndVerifiesGGUF(t *testing.T) {
	ctx := context.Background()
	tmp := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(tmp, slog.Default())
	require.NoError(t, err)

	payload := append(buildSyntheticGGUF("gemma4", 15, "pplx-decider"), bytes.Repeat([]byte("ZTD"), 2048)...)
	manifest, spec := buildTestManifestWithPayload(t, payload)

	// Pre-seed a partial .part file inside .ztd/models/.staging/ via RuntimeFileService.
	split := len(payload) / 3
	partRel := localModelPartRelPath(spec)
	require.NoError(t, fileSvc.WriteFile(ctx, partRel, payload[:split], constants.PermFilePublic))

	var sawRangeHeader string
	var primaryCalls, fallbackCalls int
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "mirror-a.example.invalid":
			primaryCalls++
			return &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Body:       io.NopCloser(strings.NewReader("unavailable")),
				Header:     make(http.Header),
			}, nil
		case "mirror-b.example.invalid":
			fallbackCalls++
			sawRangeHeader = req.Header.Get("Range")
			require.Equal(t, fmt.Sprintf("bytes=%d-", split), sawRangeHeader)
			hdr := make(http.Header)
			hdr.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", split, len(payload)-1, len(payload)))
			return &http.Response{
				StatusCode: http.StatusPartialContent,
				Body:       io.NopCloser(bytes.NewReader(payload[split:])),
				Header:     hdr,
			}, nil
		default:
			return nil, fmt.Errorf("unexpected host %s", req.URL.Host)
		}
	})

	results, err := StageModelPack(ctx, fileSvc, manifest, StageModelPackOptions{
		Artifacts: []ModelArtifactSpec{spec},
		Transport: transport,
	})
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "fallback", results[0].Source)
	assert.Equal(t, int64(split), results[0].ResumedBytes)
	assert.False(t, results[0].Skipped)
	assert.Equal(t, 1, primaryCalls)
	assert.Equal(t, 1, fallbackCalls)

	// Re-running StageModelPack skips verified model with zero HTTP calls.
	results2, err := StageModelPack(ctx, fileSvc, manifest, StageModelPackOptions{
		Artifacts: []ModelArtifactSpec{spec},
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("must not call network for already verified model")
			return nil, nil
		}),
	})
	require.NoError(t, err)
	require.Len(t, results2, 1)
	assert.True(t, results2[0].Skipped)

	// VerifyLocalModels passes cleanly.
	inspection, err := VerifyLocalModels(ctx, fileSvc, manifest, []string{spec.ID})
	require.NoError(t, err)
	require.Len(t, inspection.Artifacts, 1)
	assert.Equal(t, LocalModelStateVerified, inspection.Artifacts[0].State)
}

func TestStageModelPack_FailsClosedAndDeletesPartOnDigestMismatch(t *testing.T) {
	ctx := context.Background()
	tmp := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(tmp, slog.Default())
	require.NoError(t, err)

	payload := append(buildSyntheticGGUF("gemma4", 15, "pplx-decider"), bytes.Repeat([]byte("A"), 1024)...)
	corrupt := append([]byte(nil), payload...)
	corrupt[len(corrupt)-1] ^= 0xff
	manifest, spec := buildTestManifestWithPayload(t, payload)

	_, err = StageModelPack(ctx, fileSvc, manifest, StageModelPackOptions{
		Artifacts: []ModelArtifactSpec{spec},
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(corrupt)),
				Header:     make(http.Header),
			}, nil
		}),
	})
	require.ErrorIs(t, err, constants.ErrModelDigestMismatch)

	// Neither destination nor corrupt .part file may remain.
	existsDest, err := fileSvc.FileExists(ctx, LocalModelRelPath(spec))
	require.NoError(t, err)
	assert.False(t, existsDest)

	existsPart, err := fileSvc.FileExists(ctx, localModelPartRelPath(spec))
	require.NoError(t, err)
	assert.False(t, existsPart)
}

func TestStageModelPack_FailsClosedOnGGUFMetadataMismatch(t *testing.T) {
	ctx := context.Background()
	tmp := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(tmp, slog.Default())
	require.NoError(t, err)

	// File hashes cleanly to its manifest SHA-256, but lacks pplx-decider header!
	wrongMetaPayload := buildSyntheticGGUF("gemma4", 15, "wrong-head")
	manifest, spec := buildTestManifestWithPayload(t, wrongMetaPayload)

	_, err = StageModelPack(ctx, fileSvc, manifest, StageModelPackOptions{
		Artifacts: []ModelArtifactSpec{spec},
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(wrongMetaPayload)),
				Header:     make(http.Header),
			}, nil
		}),
	})
	require.ErrorIs(t, err, constants.ErrModelGGUFMetadataMismatch)

	existsDest, err := fileSvc.FileExists(ctx, LocalModelRelPath(spec))
	require.NoError(t, err)
	assert.False(t, existsDest)
}

func TestImportModelBundle_DirectoryAndTarGzAndPrune(t *testing.T) {
	ctx := context.Background()
	payload := append(buildSyntheticGGUF("gemma4", 15, "pplx-decider"), bytes.Repeat([]byte("OFFLINE"), 512)...)
	manifest, spec := buildTestManifestWithPayload(t, payload)

	t.Run("directory bundle", func(t *testing.T) {
		tmp := testutil.TempDir(t)
		fileSvc, err := fs.NewRuntimeFileService(tmp, slog.Default())
		require.NoError(t, err)

		bundleDir := filepath.Join(tmp, "bundle-dir")
		require.NoError(t, os.MkdirAll(filepath.Join(bundleDir, "models"), constants.PermDirStandard))
		require.NoError(t, os.WriteFile(filepath.Join(bundleDir, "models", spec.Filename), payload, constants.PermFilePublic))

		res, err := ImportModelBundle(ctx, fileSvc, manifest, ImportModelBundleOptions{
			BundlePath: bundleDir,
			Artifacts:  []ModelArtifactSpec{spec},
		})
		require.NoError(t, err)
		require.Len(t, res, 1)
		assert.Equal(t, spec.SHA256, res[0].SHA256)
	})

	t.Run("tar.gz bundle and prune untracked", func(t *testing.T) {
		tmp := testutil.TempDir(t)
		fileSvc, err := fs.NewRuntimeFileService(tmp, slog.Default())
		require.NoError(t, err)

		archivePath := filepath.Join(tmp, "sovereign.tar.gz")
		af, err := os.Create(archivePath)
		require.NoError(t, err)
		gz := gzip.NewWriter(af)
		tw := tar.NewWriter(gz)
		require.NoError(t, tw.WriteHeader(&tar.Header{
			Name: "models/" + spec.Filename,
			Mode: 0o644,
			Size: int64(len(payload)),
		}))
		_, err = tw.Write(payload)
		require.NoError(t, err)
		require.NoError(t, tw.Close())
		require.NoError(t, gz.Close())
		require.NoError(t, af.Close())

		res, err := ImportModelBundle(ctx, fileSvc, manifest, ImportModelBundleOptions{
			BundlePath: archivePath,
			Artifacts:  []ModelArtifactSpec{spec},
		})
		require.NoError(t, err)
		require.Len(t, res, 1)
		assert.Equal(t, spec.ID, res[0].ArtifactID)

		// Add an untracked legacy model file and verify prune dry-run vs real prune.
		legacyRel := path.Join(constants.LocalModelsDirname, "legacy-old-model", "old.gguf")
		require.NoError(t, fileSvc.WriteFile(ctx, legacyRel, []byte("legacy-weights"), constants.PermFilePublic))

		dry, err := PruneLocalModels(ctx, fileSvc, manifest, true)
		require.NoError(t, err)
		assert.True(t, dry.DryRun)
		assert.Contains(t, dry.Removed, path.Join(constants.LocalModelsDirname, "legacy-old-model"))
		exists, err := fileSvc.FileExists(ctx, legacyRel)
		require.NoError(t, err)
		assert.True(t, exists, "dry-run prune must not delete files")

		pruned, err := PruneLocalModels(ctx, fileSvc, manifest, false)
		require.NoError(t, err)
		assert.False(t, pruned.DryRun)
		assert.Positive(t, pruned.ReclaimedBytes)
		exists, err = fileSvc.FileExists(ctx, legacyRel)
		require.NoError(t, err)
		assert.False(t, exists)

		// Verified active model remains intact after prune.
		_, err = VerifyLocalModels(ctx, fileSvc, manifest, []string{spec.ID})
		require.NoError(t, err)
	})

	t.Run("missing required artifact fails closed with ErrModelOfflineMissing", func(t *testing.T) {
		tmp := testutil.TempDir(t)
		fileSvc, err := fs.NewRuntimeFileService(tmp, slog.Default())
		require.NoError(t, err)

		emptyDir := filepath.Join(tmp, "empty-bundle")
		require.NoError(t, os.MkdirAll(emptyDir, constants.PermDirStandard))
		_, err = ImportModelBundle(ctx, fileSvc, manifest, ImportModelBundleOptions{
			BundlePath: emptyDir,
			Artifacts:  []ModelArtifactSpec{spec},
		})
		require.ErrorIs(t, err, constants.ErrModelOfflineMissing)
	})
}

func TestInspectLocalModels_ReadOnlyDoesNotCreateModelsDir(t *testing.T) {
	ctx := context.Background()
	tmp := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(tmp, slog.Default())
	require.NoError(t, err)

	manifest, err := DefaultModelManifest()
	require.NoError(t, err)

	inspection, err := InspectLocalModels(ctx, fileSvc, manifest, InspectLocalModelsOptions{})
	require.NoError(t, err)
	assert.Len(t, inspection.Artifacts, len(manifest.Artifacts))
	for _, a := range inspection.Artifacts {
		assert.Equal(t, LocalModelStateMissing, a.State)
	}
	exists, err := fileSvc.FileExists(ctx, constants.LocalModelsDirname)
	require.NoError(t, err)
	assert.False(t, exists, "InspectLocalModels must never create directories as a lookup side effect (INV-CODE-12)")
}

func TestContentRangeStartsAt(t *testing.T) {
	assert.True(t, contentRangeStartsAt("bytes 1024-4095/4096", 1024))
	assert.True(t, contentRangeStartsAt("bytes 0-10/*", 0))
	assert.False(t, contentRangeStartsAt("bytes 512-4095/4096", 1024))
	assert.False(t, contentRangeStartsAt("items 0-10/11", 0))
	assert.False(t, contentRangeStartsAt("", 0))
	_ = strconv.Itoa(0)
}

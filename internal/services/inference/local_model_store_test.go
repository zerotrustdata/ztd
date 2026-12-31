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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/config"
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
			Mode: int64(constants.PermFilePublic),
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
}

func TestLocalModelStore_StagingNotUntrackedAndPruneRespectsLocks(t *testing.T) {
	ctx := context.Background()
	tmp := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(tmp, slog.Default())
	require.NoError(t, err)

	payload := append(buildSyntheticGGUF("gemma4", 15, "pplx-decider"), bytes.Repeat([]byte("LOCK"), 512)...)
	manifest, spec := buildTestManifestWithPayload(t, payload)

	// Clean pull leaves .staging/ and .lock behind, neither of which may be reported as untracked.
	_, err = StageModelPack(ctx, fileSvc, manifest, StageModelPackOptions{
		Artifacts: []ModelArtifactSpec{spec},
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(payload)),
				Header:     make(http.Header),
			}, nil
		}),
	})
	require.NoError(t, err)

	insp, err := InspectLocalModels(ctx, fileSvc, manifest, InspectLocalModelsOptions{})
	require.NoError(t, err)
	assert.Empty(t, insp.Untracked, "clean pull must not report .staging/ or .lock as untracked")

	// Simulate an active download holding the artifact lock alongside an in-flight .part file.
	partRel := localModelPartRelPath(spec)
	require.NoError(t, fileSvc.WriteFile(ctx, partRel, payload[:64], constants.PermFilePublic))
	lock, err := fileSvc.TryLock(ctx, localModelLockRelPath(spec.ID), constants.PermFilePrivate)
	require.NoError(t, err)

	inspLocked, err := InspectLocalModels(ctx, fileSvc, manifest, InspectLocalModelsOptions{})
	require.NoError(t, err)
	assert.Empty(t, inspLocked.Untracked, "locked in-flight .part must not be reported as untracked")

	prunedLocked, err := PruneLocalModels(ctx, fileSvc, manifest, false)
	require.NoError(t, err)
	assert.Empty(t, prunedLocked.Removed)
	existsPart, err := fileSvc.FileExists(ctx, partRel)
	require.NoError(t, err)
	assert.True(t, existsPart, "prune must not delete a locked .part file")

	// Release lock: stale .part is now reported and pruned, while .staging/ itself stays intact.
	require.NoError(t, lock.Close())

	inspUnlocked, err := InspectLocalModels(ctx, fileSvc, manifest, InspectLocalModelsOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{partRel}, inspUnlocked.Untracked)

	prunedUnlocked, err := PruneLocalModels(ctx, fileSvc, manifest, false)
	require.NoError(t, err)
	assert.Equal(t, []string{partRel}, prunedUnlocked.Removed)
	assert.Equal(t, int64(64), prunedUnlocked.ReclaimedBytes)

	existsPart, err = fileSvc.FileExists(ctx, partRel)
	require.NoError(t, err)
	assert.False(t, existsPart)

	stagingExists, err := fileSvc.FileExists(ctx, path.Join(constants.LocalModelsDirname, constants.LocalModelsStagingDirname))
	require.NoError(t, err)
	assert.True(t, stagingExists, "prune must never RemoveAll .staging/")
}

func TestStageModelPack_ShortEOFRemovedBeforeFallbackMirror(t *testing.T) {
	ctx := context.Background()
	tmp := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(tmp, slog.Default())
	require.NoError(t, err)

	payload := append(buildSyntheticGGUF("gemma4", 15, "pplx-decider"), bytes.Repeat([]byte("SHORT"), 512)...)
	manifest, spec := buildTestManifestWithPayload(t, payload)

	var fallbackRange string
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "mirror-a.example.invalid":
			// Clean EOF with truncated corrupt error body (200 OK).
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("<html>truncated mirror error</html>")),
				Header:     make(http.Header),
			}, nil
		case "mirror-b.example.invalid":
			fallbackRange = req.Header.Get("Range")
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(payload)),
				Header:     make(http.Header),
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
	assert.Empty(t, fallbackRange, "fallback mirror must start from offset 0 after clean short EOF from mirror 1")
}

func TestStageModelPack_MirrorFallbackOnDigestMismatchAndStalePartRetry(t *testing.T) {
	ctx := context.Background()
	payload := append(buildSyntheticGGUF("gemma4", 15, "pplx-decider"), bytes.Repeat([]byte("FALLBACK"), 512)...)
	corrupt := append([]byte(nil), payload...)
	corrupt[len(corrupt)-1] ^= 0xff

	t.Run("falls back to mirror 2 when mirror 1 serves corrupt full payload", func(t *testing.T) {
		tmp := testutil.TempDir(t)
		fileSvc, err := fs.NewRuntimeFileService(tmp, slog.Default())
		require.NoError(t, err)
		manifest, spec := buildTestManifestWithPayload(t, payload)

		var mirror1Calls, mirror2Calls int
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Host {
			case "mirror-a.example.invalid":
				mirror1Calls++
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(corrupt)),
					Header:     make(http.Header),
				}, nil
			case "mirror-b.example.invalid":
				mirror2Calls++
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(payload)),
					Header:     make(http.Header),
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
		assert.Equal(t, 1, mirror1Calls)
		assert.Equal(t, 1, mirror2Calls)
	})

	t.Run("retries same mirror from offset 0 when resumed stale part fails verification", func(t *testing.T) {
		tmp := testutil.TempDir(t)
		fileSvc, err := fs.NewRuntimeFileService(tmp, slog.Default())
		require.NoError(t, err)
		manifest, spec := buildTestManifestWithPayload(t, payload)

		// Pre-seed a corrupt prefix in staging so the first attempt resumes into a bad digest.
		split := len(payload) / 4
		badPrefix := bytes.Repeat([]byte("X"), split)
		require.NoError(t, fileSvc.WriteFile(ctx, localModelPartRelPath(spec), badPrefix, constants.PermFilePublic))

		var mirror1Calls, mirror2Calls int
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Host {
			case "mirror-a.example.invalid":
				mirror1Calls++
				if req.Header.Get("Range") != "" {
					hdr := make(http.Header)
					hdr.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", split, len(payload)-1, len(payload)))
					return &http.Response{
						StatusCode: http.StatusPartialContent,
						Body:       io.NopCloser(bytes.NewReader(payload[split:])),
						Header:     hdr,
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(payload)),
					Header:     make(http.Header),
				}, nil
			case "mirror-b.example.invalid":
				mirror2Calls++
				return nil, fmt.Errorf("should not reach mirror 2 when mirror 1 succeeds on fresh retry")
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
		assert.Equal(t, "primary", results[0].Source)
		assert.Zero(t, results[0].ResumedBytes)
		assert.Equal(t, 2, mirror1Calls)
		assert.Equal(t, 0, mirror2Calls)
	})
}

func TestStageModelPack_MirrorOverrideQueryStringAndMultiArtifactValidation(t *testing.T) {
	ctx := context.Background()
	payload := append(buildSyntheticGGUF("gemma4", 15, "pplx-decider"), bytes.Repeat([]byte("Q"), 256)...)
	manifest, spec := buildTestManifestWithPayload(t, payload)

	// Query parameters on a base mirror override are preserved after joining spec.Filename onto Path.
	cands := buildMirrorCandidates(spec, "https://cdn.example.invalid/releases/v1?sig=abc&exp=123")
	require.NotEmpty(t, cands)
	assert.Equal(t, "https://cdn.example.invalid/releases/v1/"+spec.Filename+"?sig=abc&exp=123", cands[0].URL)

	// Direct .gguf mirror override is rejected when staging more than one artifact.
	tmp := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(tmp, slog.Default())
	require.NoError(t, err)
	spec2 := spec
	spec2.ID = "test-dash-v1-Q4_K_M"
	spec2.Filename = "test-dash-v1-Q4_K_M.gguf"
	_, err = StageModelPack(ctx, fileSvc, manifest, StageModelPackOptions{
		Artifacts:      []ModelArtifactSpec{spec, spec2},
		MirrorOverride: "https://cdn.example.invalid/only-one.gguf",
	})
	require.ErrorIs(t, err, constants.ErrModelStageRequestInvalid)
}

func TestNewLocalModelHTTPClient_TimeoutAndRedirectSecurity(t *testing.T) {
	client := newLocalModelHTTPClient(nil, nil)
	tr, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	assert.Equal(t, 30*time.Second, tr.ResponseHeaderTimeout)

	// Embedded credentials in redirect target must fail closed.
	reqCreds, err := http.NewRequest(http.MethodGet, "https://user:secret@mirror.example.invalid/model.gguf", nil)
	require.NoError(t, err)
	err = client.CheckRedirect(reqCreds, nil)
	require.ErrorIs(t, err, constants.ErrModelStageInsecureRedirect)
	assert.NotContains(t, err.Error(), "secret")

	// Empty hostname in redirect target must fail closed.
	reqNoHost, err := http.NewRequest(http.MethodGet, "https://:443/model.gguf", nil)
	require.NoError(t, err)
	err = client.CheckRedirect(reqNoHost, nil)
	require.ErrorIs(t, err, constants.ErrModelStageInsecureRedirect)
}

func TestImportModelBundle_TarSizePrecheckAndDirectoryDepthCap(t *testing.T) {
	ctx := context.Background()
	payload := append(buildSyntheticGGUF("gemma4", 15, "pplx-decider"), bytes.Repeat([]byte("D"), 256)...)
	manifest, spec := buildTestManifestWithPayload(t, payload)

	t.Run("tar mismatched header size fails closed before staging", func(t *testing.T) {
		tmp := testutil.TempDir(t)
		fileSvc, err := fs.NewRuntimeFileService(tmp, slog.Default())
		require.NoError(t, err)

		archivePath := filepath.Join(tmp, "bad-size.tar.gz")
		af, err := os.Create(archivePath)
		require.NoError(t, err)
		gz := gzip.NewWriter(af)
		tw := tar.NewWriter(gz)
		shortPayload := payload[:16]
		require.NoError(t, tw.WriteHeader(&tar.Header{
			Name: "models/" + spec.Filename,
			Mode: int64(constants.PermFilePublic),
			Size: int64(len(shortPayload)),
		}))
		_, err = tw.Write(shortPayload)
		require.NoError(t, err)
		require.NoError(t, tw.Close())
		require.NoError(t, gz.Close())
		require.NoError(t, af.Close())

		_, err = ImportModelBundle(ctx, fileSvc, manifest, ImportModelBundleOptions{
			BundlePath: archivePath,
			Artifacts:  []ModelArtifactSpec{spec},
		})
		require.ErrorIs(t, err, constants.ErrModelDigestMismatch)
	})

	t.Run("directory depth cap skips files deeper than depth 2", func(t *testing.T) {
		tmp := testutil.TempDir(t)
		fileSvc, err := fs.NewRuntimeFileService(tmp, slog.Default())
		require.NoError(t, err)

		bundleDir := filepath.Join(tmp, "deep-bundle")
		deepDir := filepath.Join(bundleDir, "level1", "level2")
		require.NoError(t, os.MkdirAll(deepDir, constants.PermDirStandard))
		require.NoError(t, os.WriteFile(filepath.Join(deepDir, spec.Filename), payload, constants.PermFilePublic))

		_, err = ImportModelBundle(ctx, fileSvc, manifest, ImportModelBundleOptions{
			BundlePath: bundleDir,
			Artifacts:  []ModelArtifactSpec{spec},
		})
		require.ErrorIs(t, err, constants.ErrModelOfflineMissing)
	})
}

func TestEngineBackend_KVCacheTypeAndFlashAttn(t *testing.T) {
	// Default EngineBackend load applies q8_0 KV cache with flash_attn auto (-1).
	require.NoError(t, config.LlamaCppTuning{KVCacheType: "q8_0", FlashAttn: "auto"}.Validate())
	require.NoError(t, config.LlamaCppTuning{KVCacheType: "f16", FlashAttn: "off"}.Validate())
	require.ErrorIs(t, config.LlamaCppTuning{KVCacheType: "q8_0", FlashAttn: "off"}.Validate(), constants.ErrInferenceLlamaCppTuningInvalid)
	require.ErrorIs(t, config.LlamaCppTuning{KVCacheType: "bogus"}.Validate(), constants.ErrInferenceLlamaCppTuningInvalid)
	require.ErrorIs(t, config.LlamaCppTuning{FlashAttn: "maybe"}.Validate(), constants.ErrInferenceLlamaCppTuningInvalid)

	fa, err := parseEngineFlashAttn("")
	require.NoError(t, err)
	assert.Equal(t, -1, fa)
	fa, err = parseEngineFlashAttn("auto")
	require.NoError(t, err)
	assert.Equal(t, -1, fa)
	fa, err = parseEngineFlashAttn("on")
	require.NoError(t, err)
	assert.Equal(t, 1, fa)
	fa, err = parseEngineFlashAttn("off")
	require.NoError(t, err)
	assert.Equal(t, 0, fa)
	_, err = parseEngineFlashAttn("invalid")
	require.ErrorIs(t, err, constants.ErrInferenceLlamaCppTuningInvalid)

	// Verify EngineBackend.acquireModel passes CacheTypeK/V="q8_0" by default and honors overrides.
	root := testutil.TempDir(t)
	payload := buildSyntheticGGUF("gemma4", 15, "")
	require.NoError(t, os.WriteFile(filepath.Join(root, "kv-test.gguf"), payload, constants.PermFilePublic))

	var gotDefault engineLoadParams
	backendDefault, err := newEngineBackendWithLoader(
		root,
		config.LlamaCppTuning{CtxSize: 8192, GPULayers: "0", ModelsMax: 1},
		nil,
		testutil.NewTestLogger(),
		func(_ context.Context, p engineLoadParams) (engineModel, error) {
			gotDefault = p
			return &fakeEngineModel{name: p.Name, nCtx: p.NCtx}, nil
		},
	)
	require.NoError(t, err)
	defer func() { _ = backendDefault.Close() }()
	_, _, release, err := backendDefault.acquireModel(context.Background(), "kv-test", 8192)
	require.NoError(t, err)
	release()
	assert.Equal(t, "q8_0", gotDefault.CacheTypeK)
	assert.Equal(t, "q8_0", gotDefault.CacheTypeV)
	assert.Equal(t, -1, gotDefault.FlashAttn)

	var gotOff engineLoadParams
	backendOff, err := newEngineBackendWithLoader(
		root,
		config.LlamaCppTuning{CtxSize: 8192, GPULayers: "0", ModelsMax: 1, FlashAttn: "off"},
		nil,
		testutil.NewTestLogger(),
		func(_ context.Context, p engineLoadParams) (engineModel, error) {
			gotOff = p
			return &fakeEngineModel{name: p.Name, nCtx: p.NCtx}, nil
		},
	)
	require.NoError(t, err)
	defer func() { _ = backendOff.Close() }()
	_, _, release2, err := backendOff.acquireModel(context.Background(), "kv-test", 8192)
	require.NoError(t, err)
	release2()
	assert.Empty(t, gotOff.CacheTypeK, "unset KV cache with flash_attn=off must fall back to f16")
	assert.Empty(t, gotOff.CacheTypeV)
	assert.Equal(t, 0, gotOff.FlashAttn)
}

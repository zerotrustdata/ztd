// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package model_provenance

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestOllamaStorageAttestor_AttestMatchesManifestDigest(t *testing.T) {
	t.Parallel()

	root := testutil.TempDir(t)
	modelTag := "probe-model:7b"
	layerBytes := []byte("synthetic gguf payload")
	layerDigest := models.SHA256Hex(layerBytes)

	require.NoError(t, os.MkdirAll(filepath.Join(root, "blobs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "blobs", "sha256-"+layerDigest), layerBytes, 0o600))

	manifest := map[string]interface{}{
		"schemaVersion": 2,
		"layers": []map[string]interface{}{
			{
				"digest":    "sha256:" + layerDigest,
				"mediaType": "application/vnd.ollama.image.model",
				"size":      len(layerBytes),
			},
		},
	}
	manifestBytes, err := json.Marshal(manifest)
	require.NoError(t, err)
	manifestPath := filepath.Join(root, "manifests", "registry.ollama.ai", "library", "probe-model", "7b")
	require.NoError(t, os.MkdirAll(filepath.Dir(manifestPath), 0o755))
	require.NoError(t, os.WriteFile(manifestPath, manifestBytes, 0o600))

	expectedDigest := models.SHA256Hex(manifestBytes)
	attestor, err := NewOllamaStorageAttestor(root, "test-provenance-operator")
	require.NoError(t, err)

	window, err := attestor.Attest(context.Background(), modelTag, expectedDigest, time.UnixMilli(1_700_000_000_000))
	require.NoError(t, err)
	assert.True(t, window.GetDigestMatch())
	assert.Equal(t, expectedDigest, window.GetObservedModelDigest())
	assert.Len(t, window.GetWeightAttestations(), 1)
	assert.Equal(t, layerDigest, window.GetWeightAttestations()[0].GetBlobDigest())
	assert.Equal(t, fullHash, window.GetWeightAttestations()[0].GetVerificationMode())
	assert.Positive(t, window.GetWeightAttestations()[0].GetFullHashCompletedAtUnixMs())
}

func TestOllamaStorageAttestor_AttestNamespacedModelTag(t *testing.T) {
	t.Parallel()

	root := testutil.TempDir(t)
	modelTag := "Impulse2000/smollm3:3b-q4_k_m"
	layerBytes := []byte("namespaced gguf payload")
	layerDigest := models.SHA256Hex(layerBytes)

	require.NoError(t, os.MkdirAll(filepath.Join(root, "blobs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "blobs", "sha256-"+layerDigest), layerBytes, 0o600))

	manifest := map[string]interface{}{
		"schemaVersion": 2,
		"layers": []map[string]interface{}{
			{
				"digest":    "sha256:" + layerDigest,
				"mediaType": "application/vnd.ollama.image.model",
				"size":      len(layerBytes),
			},
		},
	}
	manifestBytes, err := json.Marshal(manifest)
	require.NoError(t, err)
	manifestPath := filepath.Join(root, "manifests", "registry.ollama.ai", "Impulse2000", "smollm3", "3b-q4_k_m")
	require.NoError(t, os.MkdirAll(filepath.Dir(manifestPath), 0o755))
	require.NoError(t, os.WriteFile(manifestPath, manifestBytes, 0o600))

	expectedDigest := models.SHA256Hex(manifestBytes)
	attestor, err := NewOllamaStorageAttestor(root, "test-provenance-operator")
	require.NoError(t, err)

	window, err := attestor.Attest(context.Background(), modelTag, expectedDigest, time.UnixMilli(1_700_000_000_000))
	require.NoError(t, err)
	assert.True(t, window.GetDigestMatch())
	assert.Equal(t, modelTag, window.GetServedModelTag())
}

func TestResolveOllamaManifestPath_NamespacedVsLibrary(t *testing.T) {
	t.Parallel()

	root := testutil.TempDir(t)
	libraryPath := filepath.Join(root, "manifests", "registry.ollama.ai", "library", "probe-model", "7b")
	require.NoError(t, os.MkdirAll(filepath.Dir(libraryPath), 0o755))
	require.NoError(t, os.WriteFile(libraryPath, []byte("{}"), 0o600))

	libraryResolved, err := resolveOllamaManifestPath(root, "probe-model:7b")
	require.NoError(t, err)
	assert.Equal(t, libraryPath, libraryResolved)

	namespacedPath := filepath.Join(root, "manifests", "registry.ollama.ai", "Impulse2000", "smollm3", "3b-q4_k_m")
	require.NoError(t, os.MkdirAll(filepath.Dir(namespacedPath), 0o755))
	require.NoError(t, os.WriteFile(namespacedPath, []byte("{}"), 0o600))

	namespacedResolved, err := resolveOllamaManifestPath(root, "Impulse2000/smollm3:3b-q4_k_m")
	require.NoError(t, err)
	assert.Equal(t, namespacedPath, namespacedResolved)
}

func TestResolveOllamaManifestPath_HuggingFaceHostPull(t *testing.T) {
	t.Parallel()

	root := testutil.TempDir(t)
	manifestPath := filepath.Join(root, "manifests", "huggingface.co", "unsloth", "Qwen3.8-27B-GGUF", "UD-Q4_K_M")
	require.NoError(t, os.MkdirAll(filepath.Dir(manifestPath), 0o755))
	require.NoError(t, os.WriteFile(manifestPath, []byte("{}"), 0o600))

	resolved, err := resolveOllamaManifestPath(root, "huggingface.co/unsloth/Qwen3.8-27B-GGUF:UD-Q4_K_M")
	require.NoError(t, err)
	assert.Equal(t, manifestPath, resolved)
}

func TestResolveOllamaManifestPath_UntaggedModelDefaultsToLatest(t *testing.T) {
	t.Parallel()

	root := testutil.TempDir(t)
	manifestPath := filepath.Join(root, "manifests", "registry.ollama.ai", "library", "glm-5.3-flash", "latest")
	require.NoError(t, os.MkdirAll(filepath.Dir(manifestPath), 0o755))
	require.NoError(t, os.WriteFile(manifestPath, []byte("{}"), 0o600))

	resolved, err := resolveOllamaManifestPath(root, "glm-5.3-flash")
	require.NoError(t, err)
	assert.Equal(t, manifestPath, resolved)
}

func TestOllamaStorageAttestor_AttestUntaggedModelTag(t *testing.T) {
	t.Parallel()

	root := testutil.TempDir(t)
	modelTag := "glm-5.3-flash"
	layerBytes := []byte("glm flash payload")
	layerDigest := models.SHA256Hex(layerBytes)

	require.NoError(t, os.MkdirAll(filepath.Join(root, "blobs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "blobs", "sha256-"+layerDigest), layerBytes, 0o600))

	manifest := map[string]interface{}{
		"schemaVersion": 2,
		"layers": []map[string]interface{}{
			{
				"digest":    "sha256:" + layerDigest,
				"mediaType": "application/vnd.ollama.image.model",
				"size":      len(layerBytes),
			},
		},
	}
	manifestBytes, err := json.Marshal(manifest)
	require.NoError(t, err)
	manifestPath := filepath.Join(root, "manifests", "registry.ollama.ai", "library", "glm-5.3-flash", "latest")
	require.NoError(t, os.MkdirAll(filepath.Dir(manifestPath), 0o755))
	require.NoError(t, os.WriteFile(manifestPath, manifestBytes, 0o600))

	expectedDigest := models.SHA256Hex(manifestBytes)
	attestor, err := NewOllamaStorageAttestor(root, "test-provenance-operator")
	require.NoError(t, err)

	window, err := attestor.Attest(context.Background(), modelTag, expectedDigest, time.UnixMilli(1_700_000_000_000))
	require.NoError(t, err)
	assert.True(t, window.GetDigestMatch())
	assert.Equal(t, modelTag, window.GetServedModelTag())
}

// A multi-runner tag (Ollama 0.40+) stores a wrapper manifest whose layers
// include one manifest per runner; the provider reports the served runner
// manifest's digest. The window attests that runner manifest's weights only.
func TestOllamaStorageAttestor_AttestMultiRunnerManifest(t *testing.T) {
	t.Parallel()

	root := testutil.TempDir(t)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "blobs"), 0o755))
	writeBlob := func(body []byte) string {
		digest := models.SHA256Hex(body)
		require.NoError(t, os.WriteFile(filepath.Join(root, "blobs", "sha256-"+digest), body, 0o600))
		return digest
	}
	runnerManifest := func(weights string) []byte {
		body, err := json.Marshal(map[string]interface{}{
			"schemaVersion": 2,
			"mediaType":     ollamaRunnerManifestMediaType,
			"layers":        []map[string]interface{}{{"digest": "sha256:" + weights, "mediaType": "application/vnd.ollama.image.model", "size": 7}},
		})
		require.NoError(t, err)
		return body
	}
	ggmlWeights := writeBlob([]byte("ggml-wt"))
	llamaWeights := writeBlob([]byte("llama-w"))
	ggmlManifest := writeBlob(runnerManifest(ggmlWeights))
	llamaManifestBody := runnerManifest(llamaWeights)
	llamaManifest := writeBlob(llamaManifestBody)
	wrapper, err := json.Marshal(map[string]interface{}{
		"schemaVersion": 2,
		"layers": []map[string]interface{}{
			{"digest": "sha256:" + ggmlWeights, "mediaType": "application/vnd.ollama.image.model", "size": 7},
			{"digest": "sha256:" + ggmlManifest, "mediaType": ollamaRunnerManifestMediaType, "size": len(runnerManifest(ggmlWeights))},
			{"digest": "sha256:" + llamaManifest, "mediaType": ollamaRunnerManifestMediaType, "size": len(llamaManifestBody)},
		},
	})
	require.NoError(t, err)
	manifestPath := filepath.Join(root, "manifests", "registry.ollama.ai", "library", "probe-model", "1b")
	require.NoError(t, os.MkdirAll(filepath.Dir(manifestPath), 0o755))
	require.NoError(t, os.WriteFile(manifestPath, wrapper, 0o600))
	attestor, err := NewOllamaStorageAttestor(root, "test-provenance-operator")
	require.NoError(t, err)

	window, err := attestor.Attest(context.Background(), "probe-model:1b", llamaManifest, time.UnixMilli(1_700_000_000_000))
	require.NoError(t, err)
	assert.True(t, window.GetDigestMatch())
	assert.Equal(t, llamaManifest, window.GetObservedModelDigest())
	require.Len(t, window.GetWeightAttestations(), 1)
	assert.Equal(t, llamaWeights, window.GetWeightAttestations()[0].GetBlobDigest())

	// A digest the wrapper does not reference still fails closed.
	window, err = attestor.Attest(context.Background(), "probe-model:1b", strings.Repeat("a", 64), time.UnixMilli(1_700_000_000_000))
	require.NoError(t, err)
	assert.False(t, window.GetDigestMatch())
	assert.Equal(t, models.SHA256Hex(wrapper), window.GetObservedModelDigest())

	// A tampered runner manifest blob is rejected.
	require.NoError(t, os.WriteFile(filepath.Join(root, "blobs", "sha256-"+llamaManifest), []byte("tampered"), 0o600))
	_, err = attestor.Attest(context.Background(), "probe-model:1b", llamaManifest, time.UnixMilli(1_700_000_000_000))
	require.Error(t, err)
}

func TestOllamaStorageAttestor_AttestManifestsV2Fallback(t *testing.T) {
	t.Parallel()

	root := testutil.TempDir(t)
	modelTag := "ztd-e4b-grpo-v2:latest"
	layerBytes := []byte("local gguf created under manifests-v2")
	layerDigest := models.SHA256Hex(layerBytes)

	require.NoError(t, os.MkdirAll(filepath.Join(root, "blobs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "blobs", "sha256-"+layerDigest), layerBytes, 0o600))

	manifestBytes, err := json.Marshal(map[string]interface{}{
		"schemaVersion": 2,
		"mediaType":     ollamaRunnerManifestMediaType,
		"layers": []map[string]interface{}{
			{
				"digest":    "sha256:" + layerDigest,
				"mediaType": "application/vnd.ollama.image.model",
				"size":      len(layerBytes),
			},
		},
	})
	require.NoError(t, err)
	manifestPath := filepath.Join(root, "manifests-v2", "ollama.com", "library", "ztd-e4b-grpo-v2", "latest")
	require.NoError(t, os.MkdirAll(filepath.Dir(manifestPath), 0o755))
	require.NoError(t, os.WriteFile(manifestPath, manifestBytes, 0o600))

	expectedDigest := models.SHA256Hex(manifestBytes)
	attestor, err := NewOllamaStorageAttestor(root, "test-provenance-operator")
	require.NoError(t, err)

	window, err := attestor.Attest(context.Background(), modelTag, expectedDigest, time.UnixMilli(1_700_000_000_000))
	require.NoError(t, err)
	assert.True(t, window.GetDigestMatch())
	assert.Equal(t, expectedDigest, window.GetObservedModelDigest())
	require.Len(t, window.GetWeightAttestations(), 1)
	assert.Equal(t, layerDigest, window.GetWeightAttestations()[0].GetBlobDigest())
}

func TestOllamaStorageAttestor_AttestManifestsV2MultiRunnerList(t *testing.T) {
	t.Parallel()

	root := testutil.TempDir(t)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "blobs"), 0o755))
	writeBlob := func(body []byte) string {
		digest := models.SHA256Hex(body)
		require.NoError(t, os.WriteFile(filepath.Join(root, "blobs", "sha256-"+digest), body, 0o600))
		return digest
	}
	llamaWeights := writeBlob([]byte("llama-v2"))
	llamaManifestBody, err := json.Marshal(map[string]interface{}{
		"schemaVersion": 2,
		"mediaType":     ollamaRunnerManifestMediaType,
		"layers":        []map[string]interface{}{{"digest": "sha256:" + llamaWeights, "mediaType": "application/vnd.ollama.image.model", "size": 8}},
	})
	require.NoError(t, err)
	llamaManifest := writeBlob(llamaManifestBody)

	v2List, err := json.Marshal(map[string]interface{}{
		"schemaVersion": 2,
		"mediaType":     "application/vnd.ollama.manifest.list.v2+json",
		"manifests": []map[string]interface{}{
			{"mediaType": ollamaRunnerManifestMediaType, "digest": "sha256:" + llamaManifest},
		},
	})
	require.NoError(t, err)
	manifestPath := filepath.Join(root, "manifests-v2", "ollama.com", "library", "gemma4", "e2b")
	require.NoError(t, os.MkdirAll(filepath.Dir(manifestPath), 0o755))
	require.NoError(t, os.WriteFile(manifestPath, v2List, 0o600))

	attestor, err := NewOllamaStorageAttestor(root, "test-provenance-operator")
	require.NoError(t, err)

	window, err := attestor.Attest(context.Background(), "gemma4:e2b", llamaManifest, time.UnixMilli(1_700_000_000_000))
	require.NoError(t, err)
	assert.True(t, window.GetDigestMatch())
	assert.Equal(t, llamaManifest, window.GetObservedModelDigest())
	require.Len(t, window.GetWeightAttestations(), 1)
	assert.Equal(t, llamaWeights, window.GetWeightAttestations()[0].GetBlobDigest())
}

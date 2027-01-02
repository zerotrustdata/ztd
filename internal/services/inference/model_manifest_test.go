// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestDefaultModelManifest_ValidatesEmbeddedPinsAndProfiles(t *testing.T) {
	manifest, err := DefaultModelManifest()
	require.NoError(t, err)
	require.NotEmpty(t, manifest.SchemaVersion)
	require.NotEmpty(t, manifest.Release)
	require.Len(t, manifest.Artifacts, 5)
	require.Len(t, manifest.Profiles, 4)

	arbiter, err := manifest.ArtifactByID("ztd-arbiter-e2b-v4-Q4_K_M")
	require.NoError(t, err)
	assert.Equal(t, LocalModelRoleArbiter, arbiter.Role)
	assert.Equal(t, "pplx-decider", arbiter.GGUF.DecisionType)
	assert.Equal(t, "gemma4", arbiter.GGUF.Architecture)
	assert.Equal(t, "Q4_K_M", arbiter.GGUF.Quantization)

	artifacts16gHybrid, err := manifest.ArtifactsForProfile(HardwareProfileLocal16G, LocalStackModeHybrid)
	require.NoError(t, err)
	require.Len(t, artifacts16gHybrid, 2)
	assert.Equal(t, "ztd-arbiter-e2b-v4-Q4_K_M", artifacts16gHybrid[0].ID)
	assert.Equal(t, "ztd-dash-k2-4b-v1-Q4_K_M", artifacts16gHybrid[1].ID)

	artifacts16gSov, err := manifest.ArtifactsForProfile(HardwareProfileLocal16G, LocalStackModeSovereign)
	require.NoError(t, err)
	require.Len(t, artifacts16gSov, 3)
	assert.Equal(t, "gemma4-e4b-zero-trust-sage-v1-Q4_K_M", artifacts16gSov[2].ID)

	artifacts8g, err := manifest.ArtifactsForProfile(HardwareProfileLocal8G, LocalStackModeHybrid)
	require.NoError(t, err)
	require.Len(t, artifacts8g, 2)
	assert.Equal(t, "ztd-dash-granite42-3b-v1-Q4_K_M", artifacts8g[1].ID)

	_, err = manifest.ArtifactsForProfile(HardwareProfileLocal8G, LocalStackModeSovereign)
	require.ErrorIs(t, err, constants.ErrModelProfileUnsupported)

	artifactsEdge, err := manifest.ArtifactsForProfile(HardwareProfileLocalEdge, LocalStackModeHybrid)
	require.NoError(t, err)
	require.Len(t, artifactsEdge, 2)
	assert.Equal(t, "functiongemma-270m-zero-trust-dash-v3-Q8_0", artifactsEdge[1].ID)
}

func TestValidateModelManifest_RejectsInvalidPinsAndInsecureMirrors(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(m *ModelManifest)
		wantErr error
	}{
		{
			name: "short sha256",
			mutate: func(m *ModelManifest) {
				m.Artifacts[0].SHA256 = "abcd"
			},
		},
		{
			name: "http mirror",
			mutate: func(m *ModelManifest) {
				m.Artifacts[0].Mirrors[0].URL = "http://huggingface.co/badoot/model.gguf"
			},
			wantErr: constants.ErrModelStageInsecureRedirect,
		},
		{
			name: "embedded credentials mirror",
			mutate: func(m *ModelManifest) {
				m.Artifacts[0].Mirrors[0].URL = "https://user:pass@huggingface.co/badoot/model.gguf"
			},
			wantErr: constants.ErrModelStageInsecureRedirect,
		},
		{
			name: "empty hostname mirror",
			mutate: func(m *ModelManifest) {
				m.Artifacts[0].Mirrors[0].URL = "https://:443/badoot/model.gguf"
			},
			wantErr: constants.ErrModelStageInsecureRedirect,
		},
		{
			name: "path traversal filename",
			mutate: func(m *ModelManifest) {
				m.Artifacts[0].Filename = "../evil.gguf"
			},
		},
		{
			name: "arbiter missing decision type",
			mutate: func(m *ModelManifest) {
				m.Artifacts[0].GGUF.DecisionType = ""
			},
		},
		{
			name: "profile references missing artifact",
			mutate: func(m *ModelManifest) {
				m.Profiles[0].Roles[0].ArtifactID = "does-not-exist"
			},
		},
		{
			name: "decision ctx exceeds engine cap",
			mutate: func(m *ModelManifest) {
				m.Profiles[0].DecisionCtxSize = engineDecisionMaxCtxSize + 1
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cloned, err := ParseModelManifest(embeddedModelManifestJSON)
			require.NoError(t, err)
			tt.mutate(cloned)
			err = ValidateModelManifest(cloned)
			require.ErrorIs(t, err, constants.ErrModelManifestInvalid)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			}
		})
	}

	t.Run("trailing JSON tokens rejected", func(t *testing.T) {
		trailing := append(append([]byte(nil), embeddedModelManifestJSON...), []byte(` {"extra":true}`)...)
		_, err := ParseModelManifest(trailing)
		require.ErrorIs(t, err, constants.ErrModelManifestInvalid)
	})
}

func TestVerifyGGUFExpectations_ValidatesHeaderAndFailsClosed(t *testing.T) {
	tmp := testutil.TempDir(t)

	arbiterGGUF := filepath.Join(tmp, "arbiter.gguf")
	require.NoError(t, os.WriteFile(arbiterGGUF, buildSyntheticGGUF("gemma4", 15, "pplx-decider"), constants.PermFilePublic))

	meta, err := VerifyGGUFExpectations(arbiterGGUF, GGUFExpectations{
		Architecture: "gemma4",
		Quantization: "Q4_K_M",
		DecisionType: "pplx-decider",
	})
	require.NoError(t, err)
	assert.Equal(t, "gemma4", meta.Architecture)
	assert.Equal(t, "Q4_K_M", meta.Quantization)
	assert.Equal(t, "pplx-decider", meta.DecisionType)

	// Mismatched decision type fails closed.
	_, err = VerifyGGUFExpectations(arbiterGGUF, GGUFExpectations{
		Architecture: "gemma4",
		Quantization: "Q4_K_M",
		DecisionType: "other-decider",
	})
	require.ErrorIs(t, err, constants.ErrModelGGUFMetadataMismatch)

	// Edge Q8_0 model verifies cleanly with distinct architecture and file type.
	edgeGGUF := filepath.Join(tmp, "edge.gguf")
	require.NoError(t, os.WriteFile(edgeGGUF, buildSyntheticGGUF("gemma3", 7, ""), constants.PermFilePublic))
	edgeMeta, err := VerifyGGUFExpectations(edgeGGUF, GGUFExpectations{
		Architecture: "gemma3",
		Quantization: "Q8_0",
	})
	require.NoError(t, err)
	assert.Equal(t, "gemma3", edgeMeta.Architecture)
	assert.Equal(t, "Q8_0", edgeMeta.Quantization)

	// Non-GGUF bytes fail closed.
	badGGUF := filepath.Join(tmp, "bad.gguf")
	require.NoError(t, os.WriteFile(badGGUF, []byte("not a gguf file"), constants.PermFilePublic))
	_, err = VerifyGGUFExpectations(badGGUF, GGUFExpectations{Architecture: "gemma4", Quantization: "Q4_K_M"})
	require.ErrorIs(t, err, constants.ErrModelGGUFMetadataMismatch)
}

// buildSyntheticGGUF constructs a minimal valid GGUF v3 file with the given
// general.architecture, general.file_type, and optional <arch>.decision.type.
func buildSyntheticGGUF(arch string, fileType uint32, decisionType string) []byte {
	var buf bytes.Buffer
	buf.WriteString("GGUF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3)) // version 3
	_ = binary.Write(&buf, binary.LittleEndian, uint64(0)) // tensor count
	kvCount := uint64(2)
	if decisionType != "" {
		kvCount = 3
	}
	_ = binary.Write(&buf, binary.LittleEndian, kvCount)

	writeKVString := func(k, v string) {
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(k)))
		buf.WriteString(k)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(8)) // string
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(v)))
		buf.WriteString(v)
	}
	writeKVUint32 := func(k string, v uint32) {
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(k)))
		buf.WriteString(k)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(4)) // uint32
		_ = binary.Write(&buf, binary.LittleEndian, v)
	}

	writeKVString("general.architecture", arch)
	writeKVUint32("general.file_type", fileType)
	if decisionType != "" {
		writeKVString(arch+".decision.type", decisionType)
	}
	return buf.Bytes()
}

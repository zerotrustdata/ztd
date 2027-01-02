// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package llamacpp

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestComposeModelDigest(t *testing.T) {
	first := models.SHA256Hex([]byte("a"))
	second := models.SHA256Hex([]byte("b"))

	single, err := ComposeModelDigest([]string{first})
	require.NoError(t, err)
	assert.Equal(t, first, single)

	split, err := ComposeModelDigest([]string{first, second})
	require.NoError(t, err)
	assert.Equal(t, models.SHA256Hex([]byte(first+"\n"+second)), split)

	_, err = ComposeModelDigest(nil)
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)
	_, err = ComposeModelDigest([]string{strings.ToUpper(first)})
	require.ErrorIs(t, err, constants.ErrInferenceEvidenceHashInvalid)
}

func TestComputeGGUFKVBytesPerToken_HybridArrayHeadCountKV(t *testing.T) {
	t.Parallel()

	// Exact Nemotron-3-Nano-4B geometry: 42 layers, only 4 attention layers with 8 KV heads each.
	nemotronKV := make([]uint64, 42)
	nemotronKV[12], nemotronKV[17], nemotronKV[24], nemotronKV[32] = 8, 8, 8, 8
	got := computeGGUFKVBytesPerToken(
		"nemotron_h",
		map[string]uint64{
			"nemotron_h.block_count":            42,
			"nemotron_h.attention.head_count":   40,
			"nemotron_h.attention.key_length":   128,
			"nemotron_h.attention.value_length": 128,
		},
		map[string][]uint64{
			"nemotron_h.attention.head_count_kv": nemotronKV,
		},
		nil,
	)
	// 4 * 8 KV heads * (128+128) * 2 bytes = 16,384 bytes/token (not 860,160!)
	assert.Equal(t, uint64(16384), got)

	// Standard scalar head_count_kv remains unchanged.
	scalar := computeGGUFKVBytesPerToken(
		"llama",
		map[string]uint64{
			"llama.block_count":             32,
			"llama.attention.head_count":    32,
			"llama.attention.head_count_kv": 8,
			"llama.attention.key_length":    128,
			"llama.attention.value_length":  128,
		},
		nil,
		nil,
	)
	assert.Equal(t, uint64(32*8*256*2), scalar)
}

func TestComputeGGUFKVBytesPerToken_HighBitBlockCountAndOverflowFailClosed(t *testing.T) {
	t.Parallel()

	// High-bit uint64 block_count previously truncated to a negative signed int,
	// making len(pattern) >= int(uniqueLayers) true and panicking on pattern[i].
	highBitBlocks := uint64(1) << 63
	gotScalar := computeGGUFKVBytesPerToken(
		"gemma",
		map[string]uint64{
			"gemma.block_count":              highBitBlocks,
			"gemma.attention.head_count":     8,
			"gemma.attention.head_count_kv":  4,
			"gemma.attention.key_length":     128,
			"gemma.attention.value_length":   128,
			"gemma.attention.key_length_swa": 64,
		},
		nil,
		nil,
	)
	assert.Equal(t, uint64(0), gotScalar, "uint64 overflow with high-bit block_count must return 0 without panicking")

	// Per-layer array with high-bit block_count and SWA key lengths but empty
	// sliding_window_pattern must not panic and must compute cleanly from array length.
	gotArray := computeGGUFKVBytesPerToken(
		"hybrid",
		map[string]uint64{
			"hybrid.block_count":              highBitBlocks,
			"hybrid.attention.head_count":     8,
			"hybrid.attention.key_length":     128,
			"hybrid.attention.value_length":   128,
			"hybrid.attention.key_length_swa": 64,
		},
		map[string][]uint64{
			"hybrid.attention.head_count_kv": {4, 4},
		},
		nil,
	)
	assert.Equal(t, uint64(2*4*256*2), gotArray)

	// Overflow inside key_length + value_length and per-layer accumulation must return 0.
	gotDimOverflow := computeGGUFKVBytesPerToken(
		"llama",
		map[string]uint64{
			"llama.block_count":            1,
			"llama.attention.head_count":   1,
			"llama.attention.key_length":   math.MaxUint64,
			"llama.attention.value_length": 1,
		},
		nil,
		nil,
	)
	assert.Equal(t, uint64(0), gotDimOverflow)

	gotArrayOverflow := computeGGUFKVBytesPerToken(
		"hybrid",
		map[string]uint64{
			"hybrid.block_count":            2,
			"hybrid.attention.head_count":   8,
			"hybrid.attention.key_length":   128,
			"hybrid.attention.value_length": 128,
		},
		map[string][]uint64{
			"hybrid.attention.head_count_kv": {math.MaxUint64 / 512, math.MaxUint64 / 512},
		},
		nil,
	)
	assert.Equal(t, uint64(0), gotArrayOverflow)
}

func TestReadMetadata_HybridArrayHeadCountKVGGUF(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	writeU32 := func(v uint32) {
		t.Helper()
		require.NoError(t, binary.Write(&buf, binary.LittleEndian, v))
	}
	writeU64 := func(v uint64) {
		t.Helper()
		require.NoError(t, binary.Write(&buf, binary.LittleEndian, v))
	}
	writeStr := func(s string) {
		t.Helper()
		writeU64(uint64(len(s)))
		buf.WriteString(s)
	}

	// GGUF v3 header: 0 tensors, 6 KV pairs
	buf.WriteString("GGUF")
	writeU32(3)
	writeU64(0)
	writeU64(6)

	writeStr("general.architecture")
	writeU32(ggufTypeString)
	writeStr("nemotron_h")

	writeStr("nemotron_h.block_count")
	writeU32(ggufTypeUint32)
	writeU32(42)

	writeStr("nemotron_h.attention.head_count")
	writeU32(ggufTypeUint32)
	writeU32(40)

	writeStr("nemotron_h.attention.key_length")
	writeU32(ggufTypeUint32)
	writeU32(128)

	writeStr("nemotron_h.attention.value_length")
	writeU32(ggufTypeUint32)
	writeU32(128)

	writeStr("nemotron_h.attention.head_count_kv")
	writeU32(ggufTypeArray)
	writeU32(ggufTypeUint32)
	writeU64(42)
	for i := range 42 {
		if i == 12 || i == 17 || i == 24 || i == 32 {
			writeU32(8)
		} else {
			writeU32(0)
		}
	}

	ggufPath := filepath.Join(testutil.TempDir(t), "nemotron-test.gguf")
	require.NoError(t, os.WriteFile(ggufPath, buf.Bytes(), constants.PermFilePrivate))

	meta, err := ReadMetadata([]string{ggufPath})
	require.NoError(t, err)
	assert.Equal(t, "nemotron_h", meta.Architecture)
	assert.Equal(t, uint64(16384), meta.KVBytesPerToken)
}

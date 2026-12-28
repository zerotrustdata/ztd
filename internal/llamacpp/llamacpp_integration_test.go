// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package llamacpp

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func writeFile(t *testing.T, path string, body []byte) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), constants.PermDirPrivate))
	require.NoError(t, os.WriteFile(path, body, constants.PermFilePrivate))
}

func TestResolveModelTopLevelFile(t *testing.T) {
	root := testutil.TempDir(t)
	writeFile(t, filepath.Join(root, "qwen3-8b-q4_k_m.gguf"), []byte("w"))

	model, err := ResolveModel(root, "qwen3-8b-q4_k_m")
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(root, "qwen3-8b-q4_k_m.gguf")}, model.Shards)
	assert.Empty(t, model.MMProj)
}

func TestResolveModelTopLevelSplit(t *testing.T) {
	root := testutil.TempDir(t)
	writeFile(t, filepath.Join(root, "big-00001-of-00002.gguf"), []byte("a"))
	writeFile(t, filepath.Join(root, "big-00002-of-00002.gguf"), []byte("b"))

	model, err := ResolveModel(root, "big-00001-of-00002")
	require.NoError(t, err)
	assert.Equal(t, []string{
		filepath.Join(root, "big-00001-of-00002.gguf"),
		filepath.Join(root, "big-00002-of-00002.gguf"),
	}, model.Shards)

	require.NoError(t, os.Remove(filepath.Join(root, "big-00002-of-00002.gguf")))
	_, err = ResolveModel(root, "big-00001-of-00002")
	require.ErrorIs(t, err, constants.ErrLlamaCppModelLayoutInvalid)
}

func TestResolveModelSubdirectory(t *testing.T) {
	root := testutil.TempDir(t)
	dir := filepath.Join(root, "gemma")
	writeFile(t, filepath.Join(dir, "gemma-00001-of-00002.gguf"), []byte("a"))
	writeFile(t, filepath.Join(dir, "gemma-00002-of-00002.gguf"), []byte("b"))
	writeFile(t, filepath.Join(dir, "mmproj-f16.gguf"), []byte("p"))
	writeFile(t, filepath.Join(dir, "mtp-gemma.gguf"), []byte("d"))
	writeFile(t, filepath.Join(dir, "README.md"), []byte("x"))

	model, err := ResolveModel(root, "gemma")
	require.NoError(t, err)
	assert.Equal(t, "gemma", model.ID)
	assert.Equal(t, []string{
		filepath.Join(dir, "gemma-00001-of-00002.gguf"),
		filepath.Join(dir, "gemma-00002-of-00002.gguf"),
		filepath.Join(dir, "mmproj-f16.gguf"),
		filepath.Join(dir, "mtp-gemma.gguf"),
	}, model.Files())
}

func TestResolveModelFailsClosed(t *testing.T) {
	root := testutil.TempDir(t)
	writeFile(t, filepath.Join(root, "two", "a.gguf"), []byte("a"))
	writeFile(t, filepath.Join(root, "two", "b.gguf"), []byte("b"))
	writeFile(t, filepath.Join(root, "stray", "s-00001-of-00002.gguf"), []byte("a"))
	writeFile(t, filepath.Join(root, "stray", "s-00002-of-00002.gguf"), []byte("b"))
	writeFile(t, filepath.Join(root, "stray", "other.gguf"), []byte("c"))
	writeFile(t, filepath.Join(root, "proj", "mmproj-a.gguf"), []byte("p"))
	writeFile(t, filepath.Join(root, "mmproj-top.gguf"), []byte("p"))

	_, err := ResolveModel(root, "two")
	require.ErrorIs(t, err, constants.ErrLlamaCppModelLayoutInvalid)
	_, err = ResolveModel(root, "stray")
	require.ErrorIs(t, err, constants.ErrLlamaCppModelLayoutInvalid)
	for _, id := range []string{"proj", "mmproj-top", "absent", "", "..", "two/a"} {
		_, err = ResolveModel(root, id)
		require.ErrorIs(t, err, constants.ErrLlamaCppModelNotFound, id)
	}
}

func TestListModels(t *testing.T) {
	root := testutil.TempDir(t)
	writeFile(t, filepath.Join(root, "solo.gguf"), []byte("a"))
	writeFile(t, filepath.Join(root, "big-00001-of-00002.gguf"), []byte("a"))
	writeFile(t, filepath.Join(root, "big-00002-of-00002.gguf"), []byte("b"))
	writeFile(t, filepath.Join(root, "mmproj-top.gguf"), []byte("p"))
	writeFile(t, filepath.Join(root, "dir", "m.gguf"), []byte("m"))
	writeFile(t, filepath.Join(root, "empty", "notes.txt"), []byte("n"))

	listed, err := ListModels(root)
	require.NoError(t, err)
	ids := make([]string, 0, len(listed))
	for _, model := range listed {
		ids = append(ids, model.ID)
	}
	assert.Equal(t, []string{"big-00001-of-00002", "dir", "solo"}, ids)
}

// ggufBuilder writes a minimal little-endian GGUF v3 header.
type ggufBuilder struct {
	kv      bytes.Buffer
	kvCount uint64
	tensors bytes.Buffer
	tensorN uint64
}

func (b *ggufBuilder) str(buf *bytes.Buffer, value string) {
	_ = binary.Write(buf, binary.LittleEndian, uint64(len(value)))
	buf.WriteString(value)
}

func (b *ggufBuilder) kvString(key, value string) {
	b.str(&b.kv, key)
	_ = binary.Write(&b.kv, binary.LittleEndian, ggufTypeString)
	b.str(&b.kv, value)
	b.kvCount++
}

func (b *ggufBuilder) kvUint32(key string, value uint32) {
	b.str(&b.kv, key)
	_ = binary.Write(&b.kv, binary.LittleEndian, ggufTypeUint32)
	_ = binary.Write(&b.kv, binary.LittleEndian, value)
	b.kvCount++
}

func (b *ggufBuilder) kvStringArray(key string, values ...string) {
	b.str(&b.kv, key)
	_ = binary.Write(&b.kv, binary.LittleEndian, ggufTypeArray)
	_ = binary.Write(&b.kv, binary.LittleEndian, ggufTypeString)
	_ = binary.Write(&b.kv, binary.LittleEndian, uint64(len(values)))
	for _, value := range values {
		b.str(&b.kv, value)
	}
	b.kvCount++
}

func (b *ggufBuilder) kvBoolArray(key string, values ...bool) {
	b.str(&b.kv, key)
	_ = binary.Write(&b.kv, binary.LittleEndian, ggufTypeArray)
	_ = binary.Write(&b.kv, binary.LittleEndian, ggufTypeBool)
	_ = binary.Write(&b.kv, binary.LittleEndian, uint64(len(values)))
	for _, value := range values {
		var raw uint8
		if value {
			raw = 1
		}
		_ = binary.Write(&b.kv, binary.LittleEndian, raw)
	}
	b.kvCount++
}

func (b *ggufBuilder) tensor(name string, dims ...uint64) {
	b.str(&b.tensors, name)
	_ = binary.Write(&b.tensors, binary.LittleEndian, uint32(len(dims)))
	for _, dim := range dims {
		_ = binary.Write(&b.tensors, binary.LittleEndian, dim)
	}
	_ = binary.Write(&b.tensors, binary.LittleEndian, uint32(0))
	_ = binary.Write(&b.tensors, binary.LittleEndian, uint64(0))
	b.tensorN++
}

func (b *ggufBuilder) bytes() []byte {
	var out bytes.Buffer
	out.WriteString(ggufMagic)
	_ = binary.Write(&out, binary.LittleEndian, uint32(3))
	_ = binary.Write(&out, binary.LittleEndian, b.tensorN)
	_ = binary.Write(&out, binary.LittleEndian, b.kvCount)
	out.Write(b.kv.Bytes())
	out.Write(b.tensors.Bytes())
	return out.Bytes()
}

func TestReadMetadataAcrossShards(t *testing.T) {
	root := testutil.TempDir(t)
	var first ggufBuilder
	first.kvString("general.architecture", "qwen3")
	first.kvStringArray("tokenizer.ggml.tokens", "a", "b", "c")
	first.kvString("general.size_label", "8B")
	first.kvUint32("general.file_type", 15)
	first.kvUint32("llama.context_length", 4096)
	first.kvUint32("qwen3.context_length", 40960)
	first.tensor("token_embd.weight", 4, 3)
	var second ggufBuilder
	second.kvUint32("split.no", 1)
	second.tensor("output.weight", 2, 5)

	firstPath := filepath.Join(root, "m-00001-of-00002.gguf")
	secondPath := filepath.Join(root, "m-00002-of-00002.gguf")
	writeFile(t, firstPath, first.bytes())
	writeFile(t, secondPath, second.bytes())

	metadata, err := ReadMetadata([]string{firstPath, secondPath})
	require.NoError(t, err)
	assert.Equal(t, Metadata{
		Architecture:   "qwen3",
		Quantization:   "Q4_K_M",
		SizeLabel:      "8B",
		ContextLength:  40960,
		ParameterCount: 22,
	}, metadata)
}

func TestReadMetadataComputesKVBytesPerTokenAndDecisionType(t *testing.T) {
	root := testutil.TempDir(t)

	// Uniform attention (Granite 4.2 8B geometry): 40 layers, 32 heads, 8 KV heads, 4096 emb -> 128 dim -> 160 KiB/tok.
	var granite ggufBuilder
	granite.kvString("general.architecture", "granite")
	granite.kvUint32("granite.block_count", 40)
	granite.kvUint32("granite.embedding_length", 4096)
	granite.kvUint32("granite.attention.head_count", 32)
	granite.kvUint32("granite.attention.head_count_kv", 8)
	granite.tensor("w", 4)
	granitePath := filepath.Join(root, "granite.gguf")
	writeFile(t, granitePath, granite.bytes())

	graniteMeta, err := ReadMetadata([]string{granitePath})
	require.NoError(t, err)
	assert.Empty(t, graniteMeta.DecisionType)
	assert.Equal(t, uint64(160<<10), graniteMeta.KVBytesPerToken)

	// Gemma-4 E2B decision controller geometry: 35 blocks, 20 shared_kv_layers -> 15 unique KV layers
	// (3 global 512/512 + 12 SWA 256/256), 1 KV head -> 18 KiB/tok.
	var e2b ggufBuilder
	e2b.kvString("general.architecture", "gemma4")
	e2b.kvString("gemma4.decision.type", "pplx-decider")
	e2b.kvUint32("gemma4.block_count", 35)
	e2b.kvUint32("gemma4.embedding_length", 1536)
	e2b.kvUint32("gemma4.attention.head_count", 8)
	e2b.kvUint32("gemma4.attention.head_count_kv", 1)
	e2b.kvUint32("gemma4.attention.key_length", 512)
	e2b.kvUint32("gemma4.attention.value_length", 512)
	e2b.kvUint32("gemma4.attention.key_length_swa", 256)
	e2b.kvUint32("gemma4.attention.value_length_swa", 256)
	e2b.kvUint32("gemma4.attention.shared_kv_layers", 20)
	pattern := make([]bool, 35)
	for i := range pattern {
		pattern[i] = (i+1)%5 != 0 // 4 SWA, 1 global repeating -> first 15 have 3 global, 12 SWA
	}
	e2b.kvBoolArray("gemma4.attention.sliding_window_pattern", pattern...)
	e2b.tensor("w", 4)
	e2bPath := filepath.Join(root, "e2b.gguf")
	writeFile(t, e2bPath, e2b.bytes())

	e2bMeta, err := ReadMetadata([]string{e2bPath})
	require.NoError(t, err)
	assert.Equal(t, "pplx-decider", e2bMeta.DecisionType)
	assert.Equal(t, uint64(18<<10), e2bMeta.KVBytesPerToken)
}

func TestReadMetadataRejectsInvalidHeaders(t *testing.T) {
	root := testutil.TempDir(t)
	var valid ggufBuilder
	valid.kvString("general.architecture", "llama")
	body := valid.bytes()

	cases := map[string][]byte{
		"magic":     append([]byte("GGUX"), body[4:]...),
		"truncated": body[:len(body)-2],
		"unsupported version": func() []byte {
			out := append([]byte(nil), body...)
			binary.LittleEndian.PutUint32(out[4:8], 1)
			return out
		}(),
		"too many tensors": func() []byte {
			b := ggufBuilder{tensorN: ggufMaxTensorCount + 1}
			return b.bytes()
		}(),
		"too many metadata keys": func() []byte {
			b := ggufBuilder{kvCount: ggufMaxKVCount + 1}
			return b.bytes()
		}(),
		"tensor element overflow": func() []byte {
			var b ggufBuilder
			b.tensor("t", math.MaxUint64, 2)
			return b.bytes()
		}(),
		"parameter count overflow": func() []byte {
			var b ggufBuilder
			b.tensor("a", math.MaxUint64)
			b.tensor("b", 1)
			return b.bytes()
		}(),
		"unsupported metadata type": func() []byte {
			var b ggufBuilder
			b.str(&b.kv, "unknown")
			_ = binary.Write(&b.kv, binary.LittleEndian, uint32(99))
			b.kvCount++
			return b.bytes()
		}(),
		"huge-string": func() []byte {
			var b ggufBuilder
			b.str(&b.kv, "general.architecture")
			_ = binary.Write(&b.kv, binary.LittleEndian, ggufTypeString)
			_ = binary.Write(&b.kv, binary.LittleEndian, uint64(ggufMaxStringBytes+1))
			b.kvCount++
			return b.bytes()
		}(),
		"zero-dims": func() []byte {
			var b ggufBuilder
			b.tensor("t")
			return b.bytes()
		}(),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(root, name+".gguf")
			writeFile(t, path, content)
			_, err := ReadMetadata([]string{path})
			require.ErrorIs(t, err, constants.ErrLlamaCppGGUFInvalid)
		})
	}
}

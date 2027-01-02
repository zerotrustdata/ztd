// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package llamacpp

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"math/bits"
	"os"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// Metadata is the model description read from GGUF headers.
type Metadata struct {
	// Architecture is general.architecture, for example "llama" or "qwen3".
	Architecture string
	// Quantization is the llama.cpp file-type name for general.file_type,
	// for example "Q4_K_M"; empty when the header does not declare one.
	Quantization string
	// SizeLabel is general.size_label, for example "8B"; empty when absent.
	SizeLabel string
	// ContextLength is <architecture>.context_length; zero when absent.
	ContextLength uint64
	// ParameterCount is the element count summed over every tensor in every shard.
	ParameterCount uint64
	// DecisionType is <architecture>.decision.type (e.g., "pplx-decider"); empty for non-decision models.
	DecisionType string
	// KVBytesPerToken is the FP16 K+V cache footprint (bytes per context token)
	// under swa_full=true derived from attention geometry and shared_kv_layers;
	// zero when the header omits the required geometry keys.
	KVBytesPerToken uint64
}

// GGUF header bounds. A header that exceeds them fails closed rather than
// driving an unbounded read.
const (
	ggufMagic          = "GGUF"
	ggufMaxKeyBytes    = 1 << 16
	ggufMaxStringBytes = 16 << 20
	ggufMaxArrayItems  = 1 << 26
	ggufMaxKVCount     = 1 << 20
	ggufMaxTensorCount = 1 << 20
	ggufMaxTensorDims  = 4
	ggufReadBufferSize = 1 << 20
)

// GGUF metadata value types.
const (
	ggufTypeUint8 uint32 = iota
	ggufTypeInt8
	ggufTypeUint16
	ggufTypeInt16
	ggufTypeUint32
	ggufTypeInt32
	ggufTypeFloat32
	ggufTypeBool
	ggufTypeString
	ggufTypeArray
	ggufTypeUint64
	ggufTypeInt64
	ggufTypeFloat64
)

// ggufFileTypes names llama.cpp's llama_ftype values.
var ggufFileTypes = map[uint64]string{
	0: "F32", 1: "F16", 2: "Q4_0", 3: "Q4_1", 7: "Q8_0", 8: "Q5_0", 9: "Q5_1",
	10: "Q2_K", 11: "Q3_K_S", 12: "Q3_K_M", 13: "Q3_K_L", 14: "Q4_K_S", 15: "Q4_K_M",
	16: "Q5_K_S", 17: "Q5_K_M", 18: "Q6_K", 19: "IQ2_XXS", 20: "IQ2_XS", 21: "Q2_K_S",
	22: "IQ3_XS", 23: "IQ3_XXS", 24: "IQ1_S", 25: "IQ4_NL", 26: "IQ3_S", 27: "IQ3_M",
	28: "IQ2_S", 29: "IQ2_M", 30: "IQ4_XS", 31: "IQ1_M", 32: "BF16", 36: "TQ1_0",
	37: "TQ2_0", 38: "MXFP4_MOE",
}

// ReadMetadata reads the model description from a model's shard headers.
// Key-value metadata comes from the first shard; tensors from every shard.
func ReadMetadata(shards []string) (Metadata, error) {
	if len(shards) == 0 {
		return Metadata{}, fmt.Errorf("llamacpp: read GGUF metadata: %w", constants.ErrMissingRequiredField)
	}
	var metadata Metadata
	for index, path := range shards {
		header, err := readGGUFHeader(path, index == 0)
		if err != nil {
			return Metadata{}, fmt.Errorf("llamacpp: read GGUF metadata %s: %w", path, err)
		}
		if index == 0 {
			metadata = header.metadata
			continue
		}
		if metadata.ParameterCount > math.MaxUint64-header.metadata.ParameterCount {
			return Metadata{}, fmt.Errorf("llamacpp: read GGUF metadata %s: parameter count overflow: %w", path, constants.ErrLlamaCppGGUFInvalid)
		}
		metadata.ParameterCount += header.metadata.ParameterCount
	}
	return metadata, nil
}

type ggufHeader struct {
	metadata Metadata
}

type ggufReader struct {
	r *bufio.Reader
}

func readGGUFHeader(path string, keepKV bool) (ggufHeader, error) {
	file, err := os.Open(path)
	if err != nil {
		return ggufHeader{}, err
	}
	defer file.Close()
	reader := ggufReader{r: bufio.NewReaderSize(file, ggufReadBufferSize)}

	magic := make([]byte, len(ggufMagic))
	if _, err := io.ReadFull(reader.r, magic); err != nil || string(magic) != ggufMagic {
		return ggufHeader{}, fmt.Errorf("magic: %w", constants.ErrLlamaCppGGUFInvalid)
	}
	version, err := reader.uint32()
	if err != nil {
		return ggufHeader{}, err
	}
	// Version 1 used 32-bit lengths; a byte-swapped version is a big-endian file.
	if version != 2 && version != 3 {
		return ggufHeader{}, fmt.Errorf("unsupported version %d: %w", version, constants.ErrLlamaCppGGUFInvalid)
	}
	tensorCount, err := reader.uint64()
	if err != nil {
		return ggufHeader{}, err
	}
	kvCount, err := reader.uint64()
	if err != nil {
		return ggufHeader{}, err
	}
	if tensorCount > ggufMaxTensorCount || kvCount > ggufMaxKVCount {
		return ggufHeader{}, fmt.Errorf("header counts out of bounds: %w", constants.ErrLlamaCppGGUFInvalid)
	}

	var header ggufHeader
	archStrings := map[string]string{}
	archInts := map[string]uint64{}
	archIntArrays := map[string][]uint64{}
	archSWAs := map[string][]bool{}
	for range kvCount {
		key, err := reader.string(ggufMaxKeyBytes)
		if err != nil {
			return ggufHeader{}, err
		}
		valueType, err := reader.uint32()
		if err != nil {
			return ggufHeader{}, err
		}
		switch {
		case keepKV && key == "general.architecture" && valueType == ggufTypeString:
			header.metadata.Architecture, err = reader.string(ggufMaxStringBytes)
		case keepKV && key == "general.size_label" && valueType == ggufTypeString:
			header.metadata.SizeLabel, err = reader.string(ggufMaxStringBytes)
		case keepKV && key == "general.file_type":
			var fileType uint64
			fileType, err = reader.unsigned(valueType)
			header.metadata.Quantization = ggufFileTypes[fileType]
		case keepKV && strings.HasSuffix(key, ".decision.type") && valueType == ggufTypeString:
			archStrings[key], err = reader.string(ggufMaxStringBytes)
		case keepKV && isGGUFKVGeometryIntKey(key) && isGGUFIntType(valueType):
			archInts[key], err = reader.unsigned(valueType)
		case keepKV && strings.HasSuffix(key, ".attention.head_count_kv") && valueType == ggufTypeArray:
			archIntArrays[key], err = reader.uintArray()
		case keepKV && strings.HasSuffix(key, ".attention.sliding_window_pattern") && valueType == ggufTypeArray:
			archSWAs[key], err = reader.boolArray()
		default:
			err = reader.skipValue(valueType)
		}
		if err != nil {
			return ggufHeader{}, err
		}
	}
	if arch := header.metadata.Architecture; arch != "" {
		header.metadata.ContextLength = archInts[arch+".context_length"]
		header.metadata.DecisionType = archStrings[arch+".decision.type"]
		header.metadata.KVBytesPerToken = computeGGUFKVBytesPerToken(arch, archInts, archIntArrays, archSWAs)
	}

	for range tensorCount {
		if _, err := reader.string(ggufMaxKeyBytes); err != nil {
			return ggufHeader{}, err
		}
		dims, err := reader.uint32()
		if err != nil {
			return ggufHeader{}, err
		}
		if dims == 0 || dims > ggufMaxTensorDims {
			return ggufHeader{}, fmt.Errorf("tensor dimensions %d: %w", dims, constants.ErrLlamaCppGGUFInvalid)
		}
		elements := uint64(1)
		for range dims {
			dim, err := reader.uint64()
			if err != nil {
				return ggufHeader{}, err
			}
			if dim != 0 && elements > math.MaxUint64/dim {
				return ggufHeader{}, fmt.Errorf("tensor size overflow: %w", constants.ErrLlamaCppGGUFInvalid)
			}
			elements *= dim
		}
		// Tensor type and data offset.
		if err := reader.skip(4 + 8); err != nil {
			return ggufHeader{}, err
		}
		if header.metadata.ParameterCount > math.MaxUint64-elements {
			return ggufHeader{}, fmt.Errorf("parameter count overflow: %w", constants.ErrLlamaCppGGUFInvalid)
		}
		header.metadata.ParameterCount += elements
	}
	return header, nil
}

func (g ggufReader) read(size int) ([]byte, error) {
	buf := make([]byte, size)
	if _, err := io.ReadFull(g.r, buf); err != nil {
		return nil, fmt.Errorf("truncated header: %w: %w", constants.ErrLlamaCppGGUFInvalid, err)
	}
	return buf, nil
}

func (g ggufReader) uint32() (uint32, error) {
	buf, err := g.read(4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(buf), nil
}

func (g ggufReader) uint64() (uint64, error) {
	buf, err := g.read(8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(buf), nil
}

func (g ggufReader) skip(size uint64) error {
	if _, err := io.CopyN(io.Discard, g.r, int64(size)); err != nil {
		return fmt.Errorf("truncated header: %w: %w", constants.ErrLlamaCppGGUFInvalid, err)
	}
	return nil
}

func (g ggufReader) string(limit uint64) (string, error) {
	length, err := g.uint64()
	if err != nil {
		return "", err
	}
	if length > limit {
		return "", fmt.Errorf("string length %d out of bounds: %w", length, constants.ErrLlamaCppGGUFInvalid)
	}
	buf, err := g.read(int(length))
	if err != nil {
		return "", err
	}
	return string(buf), nil
}

// unsigned reads a non-negative integer value of any integer type.
func (g ggufReader) unsigned(valueType uint32) (uint64, error) {
	var value int64
	switch valueType {
	case ggufTypeUint8, ggufTypeInt8:
		buf, err := g.read(1)
		if err != nil {
			return 0, err
		}
		if valueType == ggufTypeUint8 {
			return uint64(buf[0]), nil
		}
		value = int64(int8(buf[0]))
	case ggufTypeUint16, ggufTypeInt16:
		buf, err := g.read(2)
		if err != nil {
			return 0, err
		}
		if valueType == ggufTypeUint16 {
			return uint64(binary.LittleEndian.Uint16(buf)), nil
		}
		value = int64(int16(binary.LittleEndian.Uint16(buf)))
	case ggufTypeUint32, ggufTypeInt32:
		raw, err := g.uint32()
		if err != nil {
			return 0, err
		}
		if valueType == ggufTypeUint32 {
			return uint64(raw), nil
		}
		value = int64(int32(raw))
	case ggufTypeUint64, ggufTypeInt64:
		raw, err := g.uint64()
		if err != nil {
			return 0, err
		}
		if valueType == ggufTypeUint64 {
			return raw, nil
		}
		value = int64(raw)
	default:
		return 0, fmt.Errorf("value type %d is not an integer: %w", valueType, constants.ErrLlamaCppGGUFInvalid)
	}
	if value < 0 {
		return 0, fmt.Errorf("negative integer value: %w", constants.ErrLlamaCppGGUFInvalid)
	}
	return uint64(value), nil
}

func ggufScalarSize(valueType uint32) (uint64, bool) {
	switch valueType {
	case ggufTypeUint8, ggufTypeInt8, ggufTypeBool:
		return 1, true
	case ggufTypeUint16, ggufTypeInt16:
		return 2, true
	case ggufTypeUint32, ggufTypeInt32, ggufTypeFloat32:
		return 4, true
	case ggufTypeUint64, ggufTypeInt64, ggufTypeFloat64:
		return 8, true
	default:
		return 0, false
	}
}

func (g ggufReader) skipValue(valueType uint32) error {
	if size, ok := ggufScalarSize(valueType); ok {
		return g.skip(size)
	}
	switch valueType {
	case ggufTypeString:
		length, err := g.uint64()
		if err != nil {
			return err
		}
		if length > ggufMaxStringBytes {
			return fmt.Errorf("string length %d out of bounds: %w", length, constants.ErrLlamaCppGGUFInvalid)
		}
		return g.skip(length)
	case ggufTypeArray:
		itemType, err := g.uint32()
		if err != nil {
			return err
		}
		count, err := g.uint64()
		if err != nil {
			return err
		}
		if count > ggufMaxArrayItems {
			return fmt.Errorf("array length %d out of bounds: %w", count, constants.ErrLlamaCppGGUFInvalid)
		}
		if size, ok := ggufScalarSize(itemType); ok {
			return g.skip(size * count)
		}
		if itemType != ggufTypeString {
			// Nested arrays are not part of the GGUF metadata model llama.cpp writes.
			return fmt.Errorf("array item type %d: %w", itemType, constants.ErrLlamaCppGGUFInvalid)
		}
		for range count {
			if err := g.skipValue(ggufTypeString); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("value type %d: %w", valueType, constants.ErrLlamaCppGGUFInvalid)
	}
}

func isGGUFIntType(valueType uint32) bool {
	switch valueType {
	case ggufTypeUint8, ggufTypeInt8, ggufTypeUint16, ggufTypeInt16,
		ggufTypeUint32, ggufTypeInt32, ggufTypeUint64, ggufTypeInt64:
		return true
	default:
		return false
	}
}

func isGGUFKVGeometryIntKey(key string) bool {
	for _, suffix := range []string{
		".context_length",
		".block_count",
		".embedding_length",
		".attention.head_count",
		".attention.head_count_kv",
		".attention.key_length",
		".attention.value_length",
		".attention.key_length_swa",
		".attention.value_length_swa",
		".attention.shared_kv_layers",
	} {
		if strings.HasSuffix(key, suffix) {
			return true
		}
	}
	return false
}

func (g ggufReader) boolArray() ([]bool, error) {
	itemType, err := g.uint32()
	if err != nil {
		return nil, err
	}
	count, err := g.uint64()
	if err != nil {
		return nil, err
	}
	if count > ggufMaxArrayItems {
		return nil, fmt.Errorf("array length %d out of bounds: %w", count, constants.ErrLlamaCppGGUFInvalid)
	}
	if itemType != ggufTypeBool {
		if size, ok := ggufScalarSize(itemType); ok {
			return nil, g.skip(size * count)
		}
		return nil, fmt.Errorf("array item type %d: %w", itemType, constants.ErrLlamaCppGGUFInvalid)
	}
	// Bound SWA layer patterns so malformed files cannot force huge slices.
	if count > 4096 {
		return nil, g.skip(count)
	}
	raw, err := g.read(int(count))
	if err != nil {
		return nil, err
	}
	out := make([]bool, len(raw))
	for i, b := range raw {
		out[i] = b != 0
	}
	return out, nil
}

func (g ggufReader) uintArray() ([]uint64, error) {
	itemType, err := g.uint32()
	if err != nil {
		return nil, err
	}
	count, err := g.uint64()
	if err != nil {
		return nil, err
	}
	if count > ggufMaxArrayItems {
		return nil, fmt.Errorf("array length %d out of bounds: %w", count, constants.ErrLlamaCppGGUFInvalid)
	}
	if !isGGUFIntType(itemType) {
		if size, ok := ggufScalarSize(itemType); ok {
			return nil, g.skip(size * count)
		}
		return nil, fmt.Errorf("array item type %d: %w", itemType, constants.ErrLlamaCppGGUFInvalid)
	}
	// Bound per-layer arrays so malformed files cannot force huge slices.
	if count > 4096 {
		size, _ := ggufScalarSize(itemType)
		return nil, g.skip(size * count)
	}
	out := make([]uint64, count)
	for i := range out {
		v, err := g.unsigned(itemType)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

func addUint64Checked(a, b uint64) (uint64, bool) {
	sum, carry := bits.Add64(a, b, 0)
	return sum, carry == 0
}

func mulUint64Checked(a, b uint64) (uint64, bool) {
	hi, lo := bits.Mul64(a, b)
	return lo, hi == 0
}

// computeGGUFKVBytesPerToken computes the FP16 K+V cache size per token (under
// swa_full=true) from standard GGUF architecture geometry keys, including
// hybrid SSM/Attention architectures that encode attention.head_count_kv as a
// per-layer integer array (0 for non-attention layers). Returns 0 on missing
// geometry or uint64 arithmetic overflow.
func computeGGUFKVBytesPerToken(arch string, ints map[string]uint64, intArrays map[string][]uint64, swaPatterns map[string][]bool) uint64 {
	blocks := ints[arch+".block_count"]
	headCount := ints[arch+".attention.head_count"]
	if blocks == 0 || headCount == 0 {
		return 0
	}
	keyLen := ints[arch+".attention.key_length"]
	if keyLen == 0 {
		emb := ints[arch+".embedding_length"]
		if emb == 0 {
			return 0
		}
		keyLen = emb / headCount
	}
	valLen := ints[arch+".attention.value_length"]
	if valLen == 0 {
		valLen = keyLen
	}
	if keyLen == 0 || valLen == 0 {
		return 0
	}
	fullDim, ok := addUint64Checked(keyLen, valLen)
	if !ok {
		return 0
	}

	uniqueLayers := blocks
	if shared := ints[arch+".attention.shared_kv_layers"]; shared > 0 && shared < blocks {
		uniqueLayers = blocks - shared
	}

	const fp16Bytes uint64 = 2
	pattern := swaPatterns[arch+".attention.sliding_window_pattern"]
	keyLenSWA := ints[arch+".attention.key_length_swa"]
	valLenSWA := ints[arch+".attention.value_length_swa"]
	hasSWA := uint64(len(pattern)) >= uniqueLayers && (keyLenSWA > 0 || valLenSWA > 0)
	var swaDim uint64
	if hasSWA {
		if keyLenSWA == 0 {
			keyLenSWA = keyLen
		}
		if valLenSWA == 0 {
			valLenSWA = valLen
		}
		swaDim, ok = addUint64Checked(keyLenSWA, valLenSWA)
		if !ok {
			return 0
		}
	}

	if kvHeads := intArrays[arch+".attention.head_count_kv"]; len(kvHeads) > 0 {
		limit := uniqueLayers
		if uint64(len(kvHeads)) < limit {
			limit = uint64(len(kvHeads))
		}
		var total uint64
		for i := uint64(0); i < limit; i++ {
			if kvHeads[i] == 0 {
				continue
			}
			layerDim := fullDim
			if hasSWA && pattern[i] {
				layerDim = swaDim
			}
			layerElems, ok := mulUint64Checked(kvHeads[i], layerDim)
			if !ok {
				return 0
			}
			layerBytes, ok := mulUint64Checked(layerElems, fp16Bytes)
			if !ok {
				return 0
			}
			total, ok = addUint64Checked(total, layerBytes)
			if !ok {
				return 0
			}
		}
		return total
	}

	headCountKV := ints[arch+".attention.head_count_kv"]
	if headCountKV == 0 {
		headCountKV = headCount
	}
	if hasSWA {
		var swaLayers uint64
		for i := uint64(0); i < uniqueLayers; i++ {
			if pattern[i] {
				swaLayers++
			}
		}
		fullLayers := uniqueLayers - swaLayers
		fullTerm, ok := mulUint64Checked(fullLayers, fullDim)
		if !ok {
			return 0
		}
		swaTerm, ok := mulUint64Checked(swaLayers, swaDim)
		if !ok {
			return 0
		}
		sumDim, ok := addUint64Checked(fullTerm, swaTerm)
		if !ok {
			return 0
		}
		withHeads, ok := mulUint64Checked(sumDim, headCountKV)
		if !ok {
			return 0
		}
		total, ok := mulUint64Checked(withHeads, fp16Bytes)
		if !ok {
			return 0
		}
		return total
	}
	layersDim, ok := mulUint64Checked(uniqueLayers, fullDim)
	if !ok {
		return 0
	}
	withHeads, ok := mulUint64Checked(layersDim, headCountKV)
	if !ok {
		return 0
	}
	total, ok := mulUint64Checked(withHeads, fp16Bytes)
	if !ok {
		return 0
	}
	return total
}

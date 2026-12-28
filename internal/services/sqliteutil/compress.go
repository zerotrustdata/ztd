// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package sqliteutil

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"sync"

	"github.com/zerotrustdata/ztd/internal/constants"
)

const (
	maxDecompressedBytes      = 128 * 1024 * 1024
	decompressInitialMaxAlloc = 1 * 1024 * 1024
)

var gzipReaderPool sync.Pool

func Compress(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, nil
	}
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		return nil, fmt.Errorf("compress: gzip write: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("compress: gzip close: %w", err)
	}
	return buf.Bytes(), nil
}

func Decompress(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, nil
	}
	src := bytes.NewReader(data)
	var (
		reader *gzip.Reader
		err    error
	)
	if pooled := gzipReaderPool.Get(); pooled != nil {
		reader = pooled.(*gzip.Reader)
		err = reader.Reset(src)
	} else {
		reader, err = gzip.NewReader(src)
	}
	if err != nil {
		return nil, fmt.Errorf("decompress: gzip reader init: %w", err)
	}
	defer func() {
		_ = reader.Close()
		gzipReaderPool.Put(reader)
	}()

	var out bytes.Buffer
	initialCap := len(data) * 4
	if initialCap < 512 {
		initialCap = 512
	} else if initialCap > decompressInitialMaxAlloc {
		initialCap = decompressInitialMaxAlloc
	}
	out.Grow(initialCap)

	if _, err := io.Copy(&out, io.LimitReader(reader, maxDecompressedBytes+1)); err != nil {
		return nil, fmt.Errorf("decompress: gzip read: %w", err)
	}
	if out.Len() > maxDecompressedBytes {
		return nil, fmt.Errorf("decompress: payload exceeds %d byte limit: %w", maxDecompressedBytes, constants.ErrValidationFailed)
	}
	return out.Bytes(), nil
}

// gzipFrameMagic prefixes gzip-compressed payloads inside stores that hold
// both newly compressed payloads and existing uncompressed payloads (such as
// vault-sealed evaluation files and audit content columns). Starting with NUL
// prevents collisions with UTF-8 JSON and text records.
var gzipFrameMagic = []byte{0x00, 'Z', 'T', 'D', 'G', '1'}

const compressFramedMinBytes = 256

// IsFramedCompressed reports whether data carries the CompressFramed header.
func IsFramedCompressed(data []byte) bool {
	return bytes.HasPrefix(data, gzipFrameMagic)
}

// CompressFramed gzip-compresses data with a leading frame magic when doing so
// shrinks the payload (or when data already starts with the magic, so the
// round-trip is an exact bijection for every byte slice).
func CompressFramed(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return data, nil
	}
	mustFrame := bytes.HasPrefix(data, gzipFrameMagic)
	if !mustFrame && len(data) < compressFramedMinBytes {
		return data, nil
	}
	compressed, err := Compress(data)
	if err != nil {
		return nil, err
	}
	if !mustFrame && len(gzipFrameMagic)+len(compressed) >= len(data) {
		return data, nil
	}
	framed := make([]byte, len(gzipFrameMagic)+len(compressed))
	copy(framed, gzipFrameMagic)
	copy(framed[len(gzipFrameMagic):], compressed)
	return framed, nil
}

// DecompressFramed reverses CompressFramed. Payloads without the frame magic
// are returned unchanged, preserving readability of pre-existing uncompressed
// records.
func DecompressFramed(data []byte) ([]byte, error) {
	if !bytes.HasPrefix(data, gzipFrameMagic) {
		return data, nil
	}
	return Decompress(data[len(gzipFrameMagic):])
}

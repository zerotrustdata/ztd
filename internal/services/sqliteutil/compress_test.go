// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package sqliteutil

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompress(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		input   []byte
		wantErr bool
		wantNil bool
	}{
		{
			name:    "round trip",
			input:   []byte("hello world, this is some data to compress"),
			wantErr: false,
		},
		{
			name:    "nil input",
			input:   nil,
			wantErr: false,
			wantNil: true,
		},
		{
			name:    "empty input",
			input:   []byte{},
			wantErr: false,
			wantNil: true,
		},
		{
			name:    "large input",
			input:   []byte(strings.Repeat("abcdefghij", 10000)),
			wantErr: false,
		},
		{
			name: "binary data",
			input: func() []byte {
				data := make([]byte, 256)
				for i := range data {
					data[i] = byte(i)
				}
				return data
			}(),
			wantErr: false,
		},
		{
			name:    "single byte",
			input:   []byte{0x42},
			wantErr: false,
		},
		{
			name:    "all zero bytes",
			input:   make([]byte, 1024),
			wantErr: false,
		},
		{
			name:    "space character",
			input:   []byte(" "),
			wantErr: false,
		},
	}

	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			compressed, err := Compress(tt.input)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			if tt.wantNil {
				assert.Nil(t, compressed)
				return
			}

			assert.NotEmpty(t, compressed)
			assert.NotEqual(t, tt.input, compressed)

			decompressed, err := Decompress(compressed)
			require.NoError(t, err)
			assert.Equal(t, tt.input, decompressed)
		})
	}
}

func TestDecompress(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		input           []byte
		wantErr         bool
		wantNil         bool
		wantErrContains string
	}{
		{
			name:    "nil input",
			input:   nil,
			wantErr: false,
			wantNil: true,
		},
		{
			name:    "empty input",
			input:   []byte{},
			wantErr: false,
			wantNil: true,
		},
		{
			name:            "invalid gzip data",
			input:           []byte("this is not gzip data"),
			wantErr:         true,
			wantErrContains: "decompress: gzip reader init",
		},
		{
			name: "truncated data",
			input: func() []byte {
				original := []byte("some data to compress and then truncate")
				compressed, err := Compress(original)
				require.NoError(t, err)
				return compressed[:len(compressed)/2]
			}(),
			wantErr:         true,
			wantErrContains: "decompress",
		},
	}

	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			decompressed, err := Decompress(tt.input)
			if tt.wantErr {
				require.Error(t, err)
				if tt.wantErrContains != "" {
					assert.Contains(t, err.Error(), tt.wantErrContains)
				}
				return
			}
			require.NoError(t, err)

			if tt.wantNil {
				assert.Nil(t, decompressed)
				return
			}

			assert.NotNil(t, decompressed)
		})
	}
}

func TestCompress_OutputIsValidGzip(t *testing.T) {
	t.Parallel()
	compressed, err := Compress([]byte("valid gzip test"))
	require.NoError(t, err)

	assert.Equal(t, byte(0x1f), compressed[0], "gzip magic byte 0")
	assert.Equal(t, byte(0x8b), compressed[1], "gzip magic byte 1")
}

func TestCompressFramed_RoundTripAndCompatibility(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		input          []byte
		wantCompressed bool
	}{
		{
			name:           "empty",
			input:          nil,
			wantCompressed: false,
		},
		{
			name:           "small json stays unframed",
			input:          []byte(`{"small":"payload"}`),
			wantCompressed: false,
		},
		{
			name:           "compressible json shrinks with frame",
			input:          []byte(strings.Repeat(`{"kind":"evaluation_summary","status":"completed"},`, 40)),
			wantCompressed: true,
		},
		{
			name:           "literal magic prefix is still bijection",
			input:          append(append([]byte{}, gzipFrameMagic...), []byte("raw-bytes")...),
			wantCompressed: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			encoded, err := CompressFramed(tc.input)
			require.NoError(t, err)
			assert.Equal(t, tc.wantCompressed, IsFramedCompressed(encoded))
			if tc.wantCompressed && !strings.HasPrefix(tc.name, "literal") {
				assert.Less(t, len(encoded), len(tc.input))
			}
			decoded, err := DecompressFramed(encoded)
			require.NoError(t, err)
			assert.Equal(t, tc.input, decoded)
		})
	}

	// Pre-existing uncompressed data passes through DecompressFramed unchanged.
	legacy := []byte(`{"legacy":true}`)
	decoded, err := DecompressFramed(legacy)
	require.NoError(t, err)
	assert.Equal(t, legacy, decoded)

	// Corrupt framed payload fails closed.
	corrupt := append(append([]byte{}, gzipFrameMagic...), []byte("not-gzip")...)
	_, err = DecompressFramed(corrupt)
	require.Error(t, err)
}

func TestDecompress_PooledReaderConcurrentAndCorruptRecovery(t *testing.T) {
	t.Parallel()
	small := []byte(`{"id":"small","ok":true}`)
	medium := []byte(strings.Repeat("public-mirror-record-payload-", 400))
	smallGz, err := Compress(small)
	require.NoError(t, err)
	mediumGz, err := Compress(medium)
	require.NoError(t, err)

	var wg sync.WaitGroup
	errCh := make(chan error, 64)
	for worker := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 20 {
				// Interleave corrupt inputs with valid small and medium payloads so
				// pooled *gzip.Reader instances reset cleanly without cross-talk.
				if (id+i)%5 == 0 {
					if _, err := Decompress([]byte("corrupt-gzip-bytes")); err == nil {
						errCh <- fmt.Errorf("worker %d iter %d: expected corrupt error", id, i)
						return
					}
				}
				gotSmall, err := Decompress(smallGz)
				if err != nil || string(gotSmall) != string(small) {
					errCh <- fmt.Errorf("worker %d iter %d: small mismatch err=%v", id, i, err)
					return
				}
				gotMed, err := Decompress(mediumGz)
				if err != nil || string(gotMed) != string(medium) {
					errCh <- fmt.Errorf("worker %d iter %d: medium mismatch err=%v", id, i, err)
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}
}

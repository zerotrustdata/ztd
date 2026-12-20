// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEncodeCredIDMatchesRawURLEncoding(t *testing.T) {

	input := []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0xfe, 0xff}
	encoded := encodeCredID(input)
	expected := "AQIDBAX-_w"
	assert.Equal(t, expected, encoded)
}

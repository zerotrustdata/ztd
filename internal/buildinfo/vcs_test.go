// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package buildinfo

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestReadVCSStamp_ReturnsStampWithoutPanicking(t *testing.T) {
	stamp := ReadVCSStamp()
	if stamp.Present {
		assert.NotEmpty(t, stamp.Revision)
		return
	}
	assert.Empty(t, stamp.Revision)
	assert.False(t, stamp.Modified)
}

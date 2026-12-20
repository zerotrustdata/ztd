// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package models

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestNormalizeProviderModelDigest_AcceptsOllamaPrefix(t *testing.T) {
	t.Parallel()
	hexDigest := strings.Repeat("b", 64)
	normalized, err := NormalizeProviderModelDigest("sha256:" + hexDigest)
	require.NoError(t, err)
	assert.Equal(t, hexDigest, normalized)
}

func TestNormalizeProviderModelDigest_RejectsMalformedDigest(t *testing.T) {
	t.Parallel()
	_, err := NormalizeProviderModelDigest("sha256:not-a-digest")
	require.ErrorIs(t, err, constants.ErrInferenceModelRegistryInvalid)
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"log/slog"
	"testing"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewFileSvc_ReturnsNonNilService(t *testing.T) {
	svc, err := shared.NewFileSvc("", slog.Default())
	require.NoError(t, err)
	assert.NotNil(t, svc)
}

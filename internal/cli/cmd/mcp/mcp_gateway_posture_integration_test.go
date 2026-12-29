// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package mcp

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

func TestStartGatewayIfNeeded_RejectsInvalidPostureBeforeAnyWork(t *testing.T) {
	_, err := startGatewayIfNeeded(context.Background(), func(string, *slog.Logger) (fs.RuntimeFileService, error) {
		t.Fatal("file service must not be built for an invalid posture")
		return nil, nil
	}, constants.Posture("strict"))
	require.ErrorIs(t, err, constants.ErrInvalidPosture)
}

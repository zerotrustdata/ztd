// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authcmd "github.com/zerotrustdata/ztd/internal/cli/cmd/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestRunMCPAgentRun_NoArgsReturnsError(t *testing.T) {
	err := runMCPAgentRunWithOptions(context.Background(), nil, agentRunOptions{}, shared.NewFileSvc, authcmd.PanickingEnrollerFactory())
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrAgentNotFound)
	assert.Contains(t, err.Error(), "specify an agent name")
}

func TestRunMCPAgentRun_UnknownAgentReturnsError(t *testing.T) {
	err := runMCPAgentRunWithOptions(context.Background(), []string{"unknown-agent"}, agentRunOptions{}, shared.NewFileSvc, authcmd.PanickingEnrollerFactory())
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrAgentNotFound)
}

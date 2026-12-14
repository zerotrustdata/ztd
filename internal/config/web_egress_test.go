// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package config_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestLoadGateway_RejectsWebCapabilityOnEmbeddedOperator(t *testing.T) {
	t.Parallel()
	_, err := config.LoadGateway(config.GatewayOptions{
		OperatorCapabilities: constants.OperatorCapabilities{constants.OperatorCapabilityData, constants.OperatorCapabilityWeb},
		WorkDir:              testutil.TempDir(t),
		AllowTestPortZero:    true,
	})
	require.ErrorIs(t, err, constants.ErrWebCapabilityOutboundOnly)
}

func TestLoad_OutboundWebCapabilityConfigAndBudgetDefaults(t *testing.T) {
	t.Parallel()
	cfg, err := config.Load(config.LoadOptions{
		OperatorCapabilities: constants.OperatorCapabilities{constants.OperatorCapabilityWeb},
		OperatorEndpoint:     "localhost",
		WorkDir:              testutil.TempDir(t),
	})
	require.NoError(t, err)
	assert.True(t, cfg.WebEgress.Enabled)
	assert.Equal(t, constants.DefaultWebEgressBudget, cfg.WebEgress.BudgetPerRun)
	assert.True(t, cfg.EffectiveOperatorCapabilities().Has(constants.OperatorCapabilityWeb))

	replayPath := filepath.Join(testutil.TempDir(t), "replay.json")
	cfgCustom, err := config.Load(config.LoadOptions{
		OperatorCapabilities: constants.OperatorCapabilities{constants.OperatorCapabilityWeb},
		OperatorEndpoint:     "localhost",
		WorkDir:              testutil.TempDir(t),
		WebEgressBudget:      7,
		WebEgressReplayFile:  replayPath,
	})
	require.NoError(t, err)
	assert.Equal(t, 7, cfgCustom.WebEgress.BudgetPerRun)
	assert.Equal(t, replayPath, cfgCustom.WebEgress.ReplayFile)

	_, err = config.Load(config.LoadOptions{
		OperatorCapabilities: constants.OperatorCapabilities{constants.OperatorCapabilityWeb},
		OperatorEndpoint:     "localhost",
		WorkDir:              testutil.TempDir(t),
		WebEgressBudget:      -1,
	})
	require.ErrorIs(t, err, constants.ErrWebEgressBudgetInvalid)
}

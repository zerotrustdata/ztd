// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gw

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/platform"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestGatewayReExecArgs_PreserveSpectatorAndFollowingFlags(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		name := "disabled"
		if enabled {
			name = "enabled"
		}
		t.Run(name, func(t *testing.T) {
			// The public spectator is off whenever the explorer is on, so both
			// booleans are checked in each direction.
			cfg := serve.GatewayConfig{
				Posture:                    constants.PostureDoctrine,
				HTTPPort:                   18080,
				HTTPSPort:                  18443,
				EvalExplorerEnabled:        enabled,
				PublicSpectatorEnabled:     !enabled,
				PublicSpectatorPrivateAddr: "127.0.0.1:18081",
				EvalExplorerAddr:           "127.0.0.1:15173",
			}
			pm := &platform.ProcessManager{}
			args, err := pm.BuildReExecArgs(platform.OperatorStartOptions{GatewayConfig: cfg})
			require.NoError(t, err)

			cmd := gatewayStartCmd()
			require.NoError(t, cmd.ParseFlags(args[2:]))
			assert.Empty(t, cmd.Flags().Args(), "a boolean value must not become a positional argument")
			acceptUnrecoverable, err := cmd.Flags().GetBool(shared.FlagAcceptUnrecoverable)
			require.NoError(t, err)
			assert.False(t, acceptUnrecoverable, "the child must use the existing master key rather than accept unrecoverable key creation")
			explorer, err := cmd.Flags().GetBool("eval-explorer")
			require.NoError(t, err)
			assert.Equal(t, enabled, explorer, "--eval-explorer must survive background re-execution")
			spectator, err := cmd.Flags().GetBool("public-spectator")
			require.NoError(t, err)
			assert.Equal(t, !enabled, spectator, "--public-spectator must survive background re-execution")
			for flag, want := range map[string]string{
				"public-spectator-private-listen": cfg.PublicSpectatorPrivateAddr,
				"eval-explorer-listen":            cfg.EvalExplorerAddr,
			} {
				value, err := cmd.Flags().GetString(flag)
				require.NoError(t, err)
				assert.Equal(t, want, value, "--%s must survive background re-execution", flag)
			}
		})
	}
}

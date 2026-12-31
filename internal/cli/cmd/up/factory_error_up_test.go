// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package up

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/inference"
)

func TestUpAndDownCmd_FileSvcFactoryError(t *testing.T) {
	errFactory := fmt.Errorf("factory boom")

	for _, tc := range []struct {
		name  string
		build func(upDeps) func() error
	}{
		{
			name: "up",
			build: func(d upDeps) func() error {
				c := upCmdWithDeps(d)
				var buf bytes.Buffer
				c.SetOut(&buf)
				c.SetErr(&buf)
				return func() error { return c.RunE(c, nil) }
			},
		},
		{
			name: "down",
			build: func(d upDeps) func() error {
				c := downCmdWithDeps(d)
				var buf bytes.Buffer
				c.SetOut(&buf)
				c.SetErr(&buf)
				return func() error { return c.RunE(c, nil) }
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			downstreamCalled := false
			deps := upDeps{
				newFileSvc: cmdtest.FailingFileSvcFactory(errFactory),
				loadManifest: func() (*inference.ModelManifest, error) {
					downstreamCalled = true
					return inference.DefaultModelManifest()
				},
				probeHardware: func(string) inference.HardwareInfo {
					downstreamCalled = true
					return inference.HardwareInfo{}
				},
				runZTD: func(context.Context, string, ...string) (string, string, error) {
					downstreamCalled = true
					return "", "", nil
				},
			}
			err := tc.build(deps)()
			require.Error(t, err)
			require.ErrorIs(t, err, constants.ErrFileServiceInit)
			require.ErrorIs(t, err, errFactory)
			assert.False(t, downstreamCalled, "downstream dependencies must not run on file service init failure")
		})
	}
}

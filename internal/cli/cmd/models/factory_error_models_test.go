// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package modelscmd

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/inference"
)

func TestModelsSubcommands_FileSvcFactoryError(t *testing.T) {
	errFactory := fmt.Errorf("factory boom")
	tests := []struct {
		name string
		args []string
	}{
		{name: "status", args: []string{"status"}},
		{name: "pull", args: []string{"pull"}},
		{name: "verify", args: []string{"verify"}},
		{name: "import", args: []string{"import", "--bundle", "/nonexistent"}},
		{name: "prune", args: []string{"prune", "--dry-run"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manifestCalled := false
			probeCalled := false
			deps := modelsDeps{
				newFileSvc: cmdtest.FailingFileSvcFactory(errFactory),
				loadManifest: func() (*inference.ModelManifest, error) {
					manifestCalled = true
					return inference.DefaultModelManifest()
				},
				probeHardware: func(string) inference.HardwareInfo {
					probeCalled = true
					return inference.HardwareInfo{}
				},
			}
			cmd := cmdWithDeps(deps)
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs(tt.args)
			err := cmd.Execute()
			require.Error(t, err)
			require.ErrorIs(t, err, constants.ErrFileServiceInit)
			require.ErrorIs(t, err, errFactory)
			assert.False(t, manifestCalled, "downstream manifest loader must not run on file service init failure")
			assert.False(t, probeCalled, "downstream hardware prober must not run on file service init failure")
		})
	}
}

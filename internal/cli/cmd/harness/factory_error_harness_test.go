// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package harness

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

func TestHarnessCmdWithDeps_FileSvcFactoryError(t *testing.T) {
	_, cfg := cmdtest.NewCmdTestEnv(t)
	errBoom := fmt.Errorf("harness factory boom")

	cmd := cmdWithDeps(harnessDeps{
		configLoader:   cmdtest.ConfigLoaderFor(cfg),
		fileSvcFactory: cmdtest.FailingFileSvcFactory(errBoom),
		mtlsClientFactory: func(fs.RuntimeFileService, *config.Config, time.Duration) (*http.Client, error) {
			panic("downstream mTLS client factory must not be called when fileSvcFactory fails")
		},
	})
	cmd.SetArgs([]string{"proxy"})
	err := cmd.Execute()
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrFileServiceInit)
	require.ErrorIs(t, err, errBoom)
}

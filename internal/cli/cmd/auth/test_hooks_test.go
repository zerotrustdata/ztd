// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package authcmd

import (
	"context"

	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// StubRefreshClient is a test refreshClient that returns a canned result.
type StubRefreshClient struct {
	Result auth.CLISessionRefresh
	Err    error
	called bool
}

func (s *StubRefreshClient) Refresh(ctx context.Context, fileSvc fs.RuntimeFileService) (auth.CLISessionRefresh, error) {
	s.called = true
	return s.Result, s.Err
}

// Called reports whether Refresh ran.
func (s *StubRefreshClient) Called() bool { return s.called }

// StubRefreshClientFactory returns a RefreshClientFactory that always yields stub.
func StubRefreshClientFactory(stub *StubRefreshClient) RefreshClientFactory {
	return func(cfg *config.Config) refreshClient { return stub }
}

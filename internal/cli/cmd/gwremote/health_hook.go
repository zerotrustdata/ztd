// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gwremote

import (
	"testing"

	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// WithConfiguredGatewayHealthCheck stubs the configured-Gateway health check
// used by provider observation and campaign witness capture for t.
func WithConfiguredGatewayHealthCheck(t *testing.T, healthy bool) {
	t.Helper()
	original := ConfiguredGatewayHealthCheck
	ConfiguredGatewayHealthCheck = func(fs.RuntimeFileService, *config.Config) bool { return healthy }
	t.Cleanup(func() { ConfiguredGatewayHealthCheck = original })
}

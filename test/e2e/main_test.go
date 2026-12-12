// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os"
	"testing"
)

// e2eCfg is the shared configuration loaded once by TestMain from the local
// .ztd/ runtime tree. All test functions read from this variable. It is nil
// only if TestMain failed before m.Run() — in which case the suite has already
// exited non-zero.
var e2eCfg *e2eConfig

// e2eClient is the shared typed E2E client constructed once by TestMain from
// e2eCfg. It owns bounded public and mTLS HTTP clients with strict TLS
// verification.
var e2eClient *E2EClient

// TestMain loads configuration from the local .ztd/ runtime tree, performs a
// bounded HTTPS health check against the running gateway, and fails immediately
// if the platform is not reachable. It does not start, stop, restart, or
// inspect any processes. The user starts the production platform (./ztd gw start
// and ./ztd operator start) before running ./ztd test e2e.
//
// Failure semantics: E2E tests are Tier 3 and require a running platform.
// There is no opt-out. If the platform is not reachable, the suite exits
// non-zero with a concise error so a missing platform can never produce a
// false-green build with zero tests run.
func TestMain(m *testing.M) {
	cfg, err := loadE2EConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: E2E config load failed: %v\n", err)
		os.Exit(1)
	}
	e2eCfg = cfg

	client, err := newE2EClient(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "FATAL: E2E client construction failed: %v\n", err)
		os.Exit(1)
	}
	e2eClient = client

	ctx, cancel := context.WithTimeout(context.Background(), healthCheckTimeout)
	if _, err := client.GetHealth(ctx); err != nil {
		cancel()
		fmt.Fprintf(os.Stderr, "FATAL: E2E preflight failed — gateway not reachable at %s: %v\n", cfg.gatewayHTTPSURL, err)
		os.Exit(1)
	}
	cancel()

	os.Exit(m.Run())
}

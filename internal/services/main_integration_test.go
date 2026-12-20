// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package services

import (
	"os"
	"testing"

	"github.com/zerotrustdata/ztd/internal/services/inference/inferencetest/llamaserver"
)

// TestMain lets managed llama.cpp tests run this test binary as the fake
// llama-server. The hook is integration-only: the fake binds a listener
// (INV-TEST-RUN-02).
func TestMain(m *testing.M) {
	llamaserver.IfRequested()
	os.Exit(m.Run())
}

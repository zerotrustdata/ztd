// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration && race

package tests

import (
	"testing"
	"time"
)

// Under the race detector the burst checks the same contract at a size the
// detector can carry; the larger smoke cohort runs without it.
const (
	burstOperators         = 16
	burstHeartbeatInterval = 2 * time.Second
	burstTimeout           = 5 * time.Minute
)

// requireBurstBuild admits every race build: this size runs anywhere.
func requireBurstBuild(t *testing.T) {
	t.Helper()
}

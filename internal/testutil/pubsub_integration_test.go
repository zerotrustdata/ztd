// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package testutil

import (
	"testing"
)

// ---------------------------------------------------------------------------
// TestPubSubAvailable
// ---------------------------------------------------------------------------

func TestPubSubAvailable_ConnectsToLiveOperator(t *testing.T) {
	TestPubSubAvailable(t, "")
}

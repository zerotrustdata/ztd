// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package testutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNewBufferLogger_RecordsMessageAndAttributes(t *testing.T) {
	t.Parallel()

	logger, sink := NewBufferLogger(t)
	logger.Info("operator ready", "operator_id", "op-1")

	text := sink.String()
	assert.Contains(t, text, "operator ready")
	assert.Contains(t, text, "op-1")
}

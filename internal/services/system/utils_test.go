// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package system

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestRealClock_Now(t *testing.T) {
	t.Parallel()
	c := &RealClock{}
	now := c.Now()
	assert.False(t, now.IsZero())
	assert.Equal(t, time.UTC, now.Location())
}

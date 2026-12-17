// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadEach(t *testing.T) {
	t.Parallel()

	items := make([]int, 200)
	for i := range items {
		items[i] = i
	}

	t.Run("returns results in item order", func(t *testing.T) {
		t.Parallel()
		got, err := ReadEach(context.Background(), items, func(_ context.Context, item int) (int, error) {
			return item * 2, nil
		})
		require.NoError(t, err)
		require.Len(t, got, len(items))
		for i, value := range got {
			assert.Equal(t, i*2, value)
		}
	})

	t.Run("no items", func(t *testing.T) {
		t.Parallel()
		got, err := ReadEach(context.Background(), nil, func(context.Context, int) (int, error) {
			return 0, errors.New("must not be called")
		})
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("stops after a failure", func(t *testing.T) {
		t.Parallel()
		var reads atomic.Int64
		got, err := ReadEach(context.Background(), items, func(_ context.Context, item int) (int, error) {
			reads.Add(1)
			return 0, fmt.Errorf("item %d unreadable", item)
		})
		require.EqualError(t, err, "item 0 unreadable", "the first failure in item order wins")
		assert.Nil(t, got)
		assert.LessOrEqual(t, reads.Load(), int64(maxConcurrentReads), "each reader stops at its first failure")
	})

	t.Run("cancelled context", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := ReadEach(ctx, items, func(_ context.Context, item int) (int, error) {
			return item, nil
		})
		require.ErrorIs(t, err, context.Canceled)
	})
}

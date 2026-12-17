// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
)

// maxConcurrentReads bounds how many records one listing decodes at a time.
const maxConcurrentReads = 8

// ReadEach calls read once per item, several at a time, and returns the results
// in item order. The first failure in item order is returned, and no further
// items are started after any failure. A listing over thousands of run and
// campaign records spends its time decoding them, so it reads them through this.
func ReadEach[T, R any](ctx context.Context, items []T, read func(context.Context, T) (R, error)) ([]R, error) {
	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make([]R, len(items))
	errs := make([]error, len(items))
	var next atomic.Int64
	var failed atomic.Bool
	var wg sync.WaitGroup
	for range min(maxConcurrentReads, runtime.GOMAXPROCS(0), len(items)) {
		wg.Go(func() {
			for !failed.Load() {
				i := int(next.Add(1)) - 1
				if i >= len(items) {
					return
				}
				if err := readCtx.Err(); err != nil {
					errs[i] = err
					failed.Store(true)
					cancel()
					return
				}
				if results[i], errs[i] = read(readCtx, items[i]); errs[i] != nil {
					failed.Store(true)
					cancel()
				}
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return results, nil
}

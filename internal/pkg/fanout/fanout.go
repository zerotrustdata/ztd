// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package fanout is the one bounded worker pool ztd fans work out with:
// `ztd operator run` and `operator stop`, the harness's fanned-out tool calls,
// and Operator deploy staging. It has no dependencies, so any layer can use it.
package fanout

import "sync"

// Run runs dispatch for each of n jobs with at most concurrency calls in
// flight and returns the results in job order. Concurrency is clamped to
// [1, n]: below one runs the jobs one at a time. A caller that bounds its own
// fan-out passes that bound; a caller that streams results writes each one
// from dispatch, under its own lock. dispatch checks cancellation itself.
func Run[R any](n, concurrency int, dispatch func(i int) R) []R {
	results := make([]R, n)
	if n == 0 {
		return results
	}
	concurrency = min(max(concurrency, 1), n)
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				results[i] = dispatch(i)
			}
		}()
	}
	for i := range n {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return results
}

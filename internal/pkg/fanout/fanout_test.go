// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package fanout

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestRunKeepsJobOrder(t *testing.T) {
	results := Run(5, 3, func(i int) int {
		time.Sleep(time.Duration(5-i) * time.Millisecond)
		return i * i
	})
	assert.Equal(t, []int{0, 1, 4, 9, 16}, results)
}

func TestRunNeverExceedsConcurrency(t *testing.T) {
	for _, concurrency := range []int{1, 2, 4, 100} {
		var inFlight, peak atomic.Int32
		Run(12, concurrency, func(int) struct{} {
			now := inFlight.Add(1)
			for {
				seen := peak.Load()
				if now <= seen || peak.CompareAndSwap(seen, now) {
					break
				}
			}
			time.Sleep(2 * time.Millisecond)
			inFlight.Add(-1)
			return struct{}{}
		})
		assert.LessOrEqual(t, int(peak.Load()), min(concurrency, 12), "concurrency %d", concurrency)
	}
}

func TestRunBelowOneRunsOneAtATime(t *testing.T) {
	var mu sync.Mutex
	running := 0
	overlap := false
	Run(4, 0, func(int) struct{} {
		mu.Lock()
		running++
		overlap = overlap || running > 1
		mu.Unlock()
		time.Sleep(time.Millisecond)
		mu.Lock()
		running--
		mu.Unlock()
		return struct{}{}
	})
	assert.False(t, overlap)
}

func TestRunWithNoJobs(t *testing.T) {
	called := false
	results := Run(0, 4, func(int) int { called = true; return 1 })
	assert.Empty(t, results)
	assert.False(t, called)
}

func TestRunIsNotCappedBelowTheCallersBound(t *testing.T) {
	var inFlight, peak atomic.Int32
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		Run(80, 80, func(int) struct{} {
			now := inFlight.Add(1)
			for {
				seen := peak.Load()
				if now <= seen || peak.CompareAndSwap(seen, now) {
					break
				}
			}
			<-release
			return struct{}{}
		})
		close(done)
	}()
	assert.Eventually(t, func() bool { return peak.Load() == 80 }, time.Second, time.Millisecond, "every job runs at once when the caller allows it")
	close(release)
	<-done
}

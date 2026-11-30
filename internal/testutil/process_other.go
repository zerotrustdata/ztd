// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build !unix && !windows

package testutil

// ProcessAlive cannot observe processes on this platform; it reports none.
func ProcessAlive(int) bool { return false }

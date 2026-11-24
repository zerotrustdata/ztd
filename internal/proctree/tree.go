// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package proctree starts a child process as the root of a contained process
// tree and terminates, kills, and reaps that whole tree on every OS.
//
// On Unix the tree is a process group the child leads. On Windows it is a Job
// Object with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE: the child is created
// suspended and resumed only once it is inside the job, so it can start no
// process outside it. Other platforms return constants.ErrUnsupportedPlatform.
package proctree

// Options selects how the tree's root process is created.
type Options struct {
	// HideWindow creates the root process without a console window on
	// Windows (HideWindow plus CREATE_NO_WINDOW). It has no effect elsewhere.
	HideWindow bool
}

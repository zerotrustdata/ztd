// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Package drive holds the conformance ingress drivers. A driver submits one
// case attempt through one ingress and reports what that ingress answered.
// Drivers never decide pass or fail: they turn each typed answer into a
// ConformanceObservation, and the grader and the runner decide. HTTP exchanges
// are recorded by the runner, not here.
package drive

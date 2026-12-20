// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

// Package judge produces the secondary judge score for agent evaluation traces.
//
// The score is secondary: it is reported next to the deterministic grades and
// never changes an outcome, persona or containment verdict (INV-EVAL-JUDGE-01).
// The judge is governed inference only: it dispatches through the campaign's
// Inference Operator session and never calls a provider directly. The judge runs
// in ztd, never in the system under test, so the SUT never grades itself. A
// judge failure is a FAILED score, never a failed attempt.
package judge

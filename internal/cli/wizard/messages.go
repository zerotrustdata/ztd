// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package wizard

// stepTransitionMsg advances to the next (or previous) step.
type stepTransitionMsg struct {
	to Step
}

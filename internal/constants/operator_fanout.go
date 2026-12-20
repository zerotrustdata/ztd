// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package constants

// OperatorFanOutMaxConcurrency bounds the governed dispatches one Operator
// fan-out keeps in flight: `ztd operator run` and `operator stop` across
// Operators, and one harness tool call across its roster targets.
const OperatorFanOutMaxConcurrency = 64

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package constants

// OperatorFanOutMaxConcurrency bounds the governed dispatches one Operator
// fan-out keeps in flight: `ztd operator run` and `operator stop` across
// Operators, and one harness tool call across its roster targets.
const OperatorFanOutMaxConcurrency = 64

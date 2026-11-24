// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package operator

import (
	"github.com/zerotrustdata/ztd/internal/constants"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// IsConnected reports whether an Operator document from GET
// APIPaths.Operators represents a live connection: an unclaimed slot never
// does, and a claimed Operator does while it is active, bound, or stale.
func IsConnected(op *operatorv1.OperatorDocument) bool {
	if op.IsSlot && !op.Claimed {
		return false
	}
	switch constants.OperatorStatus(op.Status) {
	case constants.OperatorStatusActive, constants.OperatorStatusBound, constants.OperatorStatusStale:
		return true
	default:
		return false
	}
}

// LlamaCppEndpointDisplay renders an Operator's reported llama.cpp endpoint for
// 'ztd operator show' and the TUI details view, marking a router the Operator
// supervises itself (--inference-llamacpp-managed). It is "" when no llama.cpp
// endpoint was reported.
func LlamaCppEndpointDisplay(rc *operatorv1.OperatorRuntimeConfig) string {
	endpoint := rc.GetInferenceLlamacppEndpoint()
	if endpoint != "" && rc.GetInferenceLlamacppManaged() {
		return endpoint + " (managed)"
	}
	return endpoint
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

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

// LlamaCppEndpointDisplay renders an Operator's reported llama.cpp or ZTD
// Engine runtime for 'ztd operator show' and the TUI details view, marking a
// router the Operator supervises itself (--inference-llamacpp-managed) or
// ztd's built-in in-process ZTD Engine (--inference-engine). It is "" when no
// GGUF runtime was reported.
func LlamaCppEndpointDisplay(rc *operatorv1.OperatorRuntimeConfig) string {
	if rc.GetInferenceEngine() {
		return "ZTD Engine (in-process)"
	}
	endpoint := rc.GetInferenceLlamacppEndpoint()
	if endpoint != "" && rc.GetInferenceLlamacppManaged() {
		return endpoint + " (managed)"
	}
	return endpoint
}

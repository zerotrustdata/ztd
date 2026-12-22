// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package models

import "encoding/json"

// ProviderObservationResponse bundles the canonical provider-boundary
// observation window and durable provider-attempt record for gateway-mediated
// campaign verification reads.
type ProviderObservationResponse struct {
	Window          json.RawMessage `json:"window"`
	ProviderAttempt json.RawMessage `json:"provider_attempt"`
}

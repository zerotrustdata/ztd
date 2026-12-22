// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package models

import "encoding/json"

// ModelProvenanceResponse bundles the canonical model provenance attestation
// window for gateway-mediated campaign verification reads.
type ModelProvenanceResponse struct {
	Window json.RawMessage `json:"window"`
}

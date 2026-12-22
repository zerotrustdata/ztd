// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import "github.com/zerotrustdata/ztd/internal/services/publicdisclosure"

const (
	campaignProjectionEnvelopeHistoricalVersion = "1.0.0"
	campaignProjectionEnvelopeEnrichedVersion   = "1.2.0"
)

// ValidatePublicAssignmentRecord exposes the shared disclosure validator to
// campaign composition and export without coupling the Gateway package to the
// evaluation service package.
func ValidatePublicAssignmentRecord(envelopeVersion string, recordBytes []byte) error {
	return publicdisclosure.ValidateAssignmentRecord(envelopeVersion, recordBytes)
}

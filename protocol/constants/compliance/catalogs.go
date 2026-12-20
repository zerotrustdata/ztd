// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package complianceconstants

import (
	"bytes"
	_ "embed"
)

//go:embed assertion-catalog.json
var assertionCatalogJSON []byte

//go:embed framework-catalog.json
var frameworkCatalogJSON []byte

//go:embed fedramp-nist-crosswalk.json
var fedRAMPAndNISTCrosswalkJSON []byte

func AssertionCatalogJSON() []byte {
	return bytes.Clone(assertionCatalogJSON)
}

func FrameworkCatalogJSON() []byte {
	return bytes.Clone(frameworkCatalogJSON)
}

func FedRAMPAndNISTCrosswalkJSON() []byte {
	return bytes.Clone(fedRAMPAndNISTCrosswalkJSON)
}

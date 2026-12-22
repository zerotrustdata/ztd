// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package network

import (
	"fmt"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// LocalhostHTTPSURL returns a localhost HTTPS URL with the specified port.
func LocalhostHTTPSURL(port int) string {
	return fmt.Sprintf("https://%s:%d", constants.DefaultEndpoint, port)
}

// LocalhostHTTPURL returns a localhost HTTP URL with the specified port.
func LocalhostHTTPURL(port int) string {
	return fmt.Sprintf("http://%s:%d", constants.DefaultEndpoint, port)
}

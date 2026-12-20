// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"errors"
	"os"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func isGatewayEvidenceNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, constants.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return true
	}
	return false
}

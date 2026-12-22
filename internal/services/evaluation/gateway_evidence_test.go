// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"fmt"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
)

func TestIsGatewayEvidenceNotFound(t *testing.T) {
	t.Parallel()
	assert.True(t, isGatewayEvidenceNotFound(constants.ErrNotFound))
	assert.True(t, isGatewayEvidenceNotFound(os.ErrNotExist))
	assert.True(t, isGatewayEvidenceNotFound(fmt.Errorf("provider observation: gateway read: %w", httpclient.DecodeGatewayError(http.StatusNotFound, nil))))
	assert.False(t, isGatewayEvidenceNotFound(httpclient.DecodeGatewayError(http.StatusServiceUnavailable, []byte(`{"error":"status 404"}`))))
	assert.False(t, isGatewayEvidenceNotFound(fmt.Errorf("%w: status 404", constants.ErrHTTPStatusError)))
}

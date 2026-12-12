// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package httpclient

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestStatusError(t *testing.T) {
	err := fmt.Errorf("list approvals: %w", &StatusError{StatusCode: http.StatusUnauthorized, Body: "expired"})
	require.ErrorIs(t, err, constants.ErrHTTPStatusError)
	assert.True(t, IsUnauthorized(err))
	assert.Equal(t, "list approvals: HTTP status error: status 401: expired", err.Error())

	forbidden := &StatusError{StatusCode: http.StatusForbidden}
	require.ErrorIs(t, forbidden, constants.ErrHTTPStatusError)
	assert.False(t, IsUnauthorized(forbidden))
	assert.False(t, IsUnauthorized(constants.ErrHTTPStatusError))
}

func TestDecodeGatewayError_PreservesGatewayErrorIdentity(t *testing.T) {
	for _, sentinel := range []error{
		constants.ErrPlatformEnrollmentRequiresBootstrap,
		constants.ErrDeviceLinkKeyRequired,
		constants.ErrDeviceLinkKeyInvalid,
		constants.ErrDeviceLinkKeyExpired,
		constants.ErrDeviceLinkKeyConsumed,
		constants.ErrDeviceLinkKeyCAMismatch,
		constants.ErrDeviceLinkKeyTTLInvalid,
		constants.ErrDeviceLinkKeyCountInvalid,
		constants.ErrDeviceLinkKeyDeployUnauthorized,
		constants.ErrOperatorBindingMismatch,
		constants.ErrPublicFeedSequenceOutOfOrder,
		constants.ErrPublicFeedSnapshotNotFound,
		constants.ErrPublicFeedOutboxEquivocation,
		constants.ErrPublicFeedOutboxCorrupt,
		constants.ErrPublicFeedHashChainMismatch,
		constants.ErrCLISessionExpired,
		constants.ErrCLISessionInvalid,
		constants.ErrMTLSCertRevoked,
	} {
		t.Run(sentinel.Error(), func(t *testing.T) {
			exact := []byte(fmt.Sprintf(`{"error":%q}`, sentinel.Error()))
			require.ErrorIs(t, DecodeGatewayError(http.StatusConflict, exact), sentinel)

			detailed := []byte(fmt.Sprintf(`{"error":%q}`, sentinel.Error()+": details"))
			err := fmt.Errorf("gateway operation: %w", DecodeGatewayError(http.StatusConflict, detailed))
			require.ErrorIs(t, err, constants.ErrHTTPStatusError)
			require.ErrorIs(t, err, sentinel)

			mentioned := []byte(fmt.Sprintf(`{"error":%q}`, "unrelated: "+sentinel.Error()))
			assert.NotErrorIs(t, DecodeGatewayError(http.StatusConflict, mentioned), sentinel)
		})
	}
}

func TestDecodeGatewayError_StatusOnlyIdentity(t *testing.T) {
	require.ErrorIs(t, DecodeGatewayError(http.StatusNotFound, nil), constants.ErrNotFound)
	require.NotErrorIs(t, DecodeGatewayError(http.StatusServiceUnavailable, []byte(`{"error":"status 404"}`)), constants.ErrNotFound)
	require.NotErrorIs(t, DecodeGatewayError(http.StatusConflict, []byte("not json")), constants.ErrDeviceLinkKeyConsumed)
	assert.NotErrorIs(t, DecodeGatewayError(http.StatusConflict, nil), constants.ErrDeviceLinkKeyConsumed)
}

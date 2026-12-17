// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package httpclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// StatusError is a Gateway response with an HTTP error status. It matches
// constants.ErrHTTPStatusError with errors.Is, plus the recognized Gateway
// sentinel carried in the JSON error field; use errors.As (or
// IsUnauthorized) to branch on the status code instead of the rendered text.
type StatusError struct {
	StatusCode int
	Body       string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s: status %d: %s", constants.ErrHTTPStatusError, e.StatusCode, e.Body)
}

// Is reports whether target is constants.ErrHTTPStatusError or a recognized gateway error.
func (e *StatusError) Is(target error) bool {
	if e == nil {
		return false
	}
	if target == constants.ErrHTTPStatusError {
		return true
	}
	if target == constants.ErrNotFound && e.StatusCode == http.StatusNotFound {
		return true
	}
	if e.Body == "" {
		return false
	}
	var gwErr struct {
		Error  string `json:"error"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(e.Body), &gwErr); err != nil {
		return false
	}
	// The HTTP contract carries the failure in the error field. Decode only
	// recognized leading sentinels here so callers can use errors.Is without
	// mistaking a mention in response details for the failure itself.
	switch target {
	case constants.ErrPlatformEnrollmentRequiresBootstrap,
		constants.ErrPlatformEnrollmentSigningKeyConflict,
		constants.ErrDeviceLinkKeyRequired,
		constants.ErrDeviceLinkKeyInvalid,
		constants.ErrDeviceLinkKeyExpired,
		constants.ErrDeviceLinkKeyConsumed,
		constants.ErrDeviceLinkKeyCAMismatch,
		constants.ErrDeviceLinkKeyTTLInvalid,
		constants.ErrDeviceLinkKeyCountInvalid,
		constants.ErrDeviceLinkKeyDeployUnauthorized,
		constants.ErrOperatorBindingMismatch,
		constants.ErrMTLSCertRevoked,
		constants.ErrCLISessionExpired,
		constants.ErrCLISessionInvalid,
		constants.ErrPublicFeedSequenceOutOfOrder,
		constants.ErrPublicFeedSnapshotNotFound,
		constants.ErrPublicFeedOutboxEquivocation,
		constants.ErrPublicFeedOutboxCorrupt,
		constants.ErrPublicFeedHashChainMismatch:
		return gwErr.Error == target.Error() || strings.HasPrefix(gwErr.Error, target.Error()+": ")
	}
	return false
}

// DecodeGatewayError decodes an HTTP status and body into an error matching
// constants.ErrHTTPStatusError and any recognized gateway sentinel errors.
func DecodeGatewayError(statusCode int, body []byte) error {
	return &StatusError{
		StatusCode: statusCode,
		Body:       string(body),
	}
}

// ResponseError reads a non-2xx Gateway response body and decodes it with
// DecodeGatewayError, so callers that do not otherwise need the body keep the
// Gateway sentinel carried in its JSON error field.
func ResponseError(resp *http.Response) error {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrHTTPResponseReadFailed, err)
	}
	return DecodeGatewayError(resp.StatusCode, body)
}

// IsUnauthorized reports whether err carries a Gateway 401: the CLI session
// is expired or invalid and 'ztd auth refresh' is the recovery path.
func IsUnauthorized(err error) bool {
	var statusErr *StatusError
	return errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusUnauthorized
}

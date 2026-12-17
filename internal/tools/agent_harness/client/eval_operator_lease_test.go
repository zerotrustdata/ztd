// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package client

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/testutil"
	"github.com/zerotrustdata/ztd/internal/tools/agent_harness/config"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newLeaseTestClient(t *testing.T, cliRT http.RoundTripper, opRT http.RoundTripper) *Client {
	t.Helper()
	var cliHTTP *http.Client
	if cliRT != nil {
		cliHTTP = &http.Client{Transport: cliRT}
	}
	var opHTTP *http.Client
	if opRT != nil {
		opHTTP = &http.Client{Transport: opRT}
	}
	return &Client{
		cfg: config.Config{
			MTLSBaseURL:  "https://gateway.local:8443",
			CLISessionID: "cli-sess-lease-test",
		},
		http:    opHTTP,
		cliHTTP: cliHTTP,
	}
}

func jsonHTTPResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestEvalOperatorLeaseClient_UsesCLIIdentityAndDecodesOutcomes(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t)

	t.Run("fails closed without CLI certificate", func(t *testing.T) {
		c := newLeaseTestClient(t, nil, roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("operator transport must not be used for eval operator lease")
			return nil, nil
		}))
		_, err := c.AcquireEvalOperatorLease(ctx, models.EvalOperatorLeaseRequest{
			RunID:           "run-1",
			DataOperatorIDs: []string{"op-1"},
		})
		require.ErrorIs(t, err, constants.ErrMissingCertificate)
		err = c.ReleaseEvalOperatorLease(ctx, "run-1")
		require.ErrorIs(t, err, constants.ErrMissingCertificate)
	})

	t.Run("acquire succeeds over cliHTTP with CLI session header", func(t *testing.T) {
		expires := time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC)
		c := newLeaseTestClient(t, roundTripFunc(func(r *http.Request) (*http.Response, error) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, constants.APIPaths.EvalOperatorLeases, r.URL.Path)
			assert.Equal(t, "cli-sess-lease-test", r.Header.Get(constants.HeaderCLISessionID))
			raw, err := json.Marshal(models.EvalOperatorLeaseResponse{
				RunID:           "run-ok",
				ExpiresAt:       expires,
				DataOperatorIDs: []string{"op-1"},
			})
			require.NoError(t, err)
			return jsonHTTPResponse(http.StatusOK, string(raw)), nil
		}), roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("operator transport must not be called")
			return nil, nil
		}))
		resp, err := c.AcquireEvalOperatorLease(ctx, models.EvalOperatorLeaseRequest{
			RunID:           "run-ok",
			DataOperatorIDs: []string{"op-1"},
		})
		require.NoError(t, err)
		assert.Equal(t, "run-ok", resp.RunID)
		assert.Equal(t, expires, resp.ExpiresAt)
	})

	t.Run("acquire 409 wraps ErrEvalOperatorLedgerConflict", func(t *testing.T) {
		c := newLeaseTestClient(t, roundTripFunc(func(*http.Request) (*http.Response, error) {
			raw, _ := json.Marshal(models.EvalOperatorLeaseConflict{
				Error:            "operator op-1 busy",
				OperatorID:       "op-1",
				ConflictingRunID: "run-other",
			})
			return jsonHTTPResponse(http.StatusConflict, string(raw)), nil
		}), nil)
		_, err := c.AcquireEvalOperatorLease(ctx, models.EvalOperatorLeaseRequest{
			RunID:           "run-2",
			DataOperatorIDs: []string{"op-1"},
		})
		require.ErrorIs(t, err, constants.ErrEvalOperatorLedgerConflict)
		assert.Contains(t, err.Error(), "operator op-1 busy")
	})

	t.Run("acquire malformed 200 wraps ErrInvalidJSONResponse and cause", func(t *testing.T) {
		c := newLeaseTestClient(t, roundTripFunc(func(*http.Request) (*http.Response, error) {
			return jsonHTTPResponse(http.StatusOK, "{not-json"), nil
		}), nil)
		_, err := c.AcquireEvalOperatorLease(ctx, models.EvalOperatorLeaseRequest{
			RunID:           "run-bad-json",
			DataOperatorIDs: []string{"op-1"},
		})
		require.ErrorIs(t, err, constants.ErrInvalidJSONResponse)
		var syntaxErr *json.SyntaxError
		require.ErrorAs(t, err, &syntaxErr)
	})

	t.Run("acquire 403 wraps ErrHTTPStatusError", func(t *testing.T) {
		c := newLeaseTestClient(t, roundTripFunc(func(*http.Request) (*http.Response, error) {
			return jsonHTTPResponse(http.StatusForbidden, `{"error":"forbidden"}`), nil
		}), nil)
		_, err := c.AcquireEvalOperatorLease(ctx, models.EvalOperatorLeaseRequest{
			RunID:           "run-forbidden",
			DataOperatorIDs: []string{"op-1"},
		})
		require.ErrorIs(t, err, constants.ErrHTTPStatusError)
	})

	t.Run("release skips blank run id and escapes path segment", func(t *testing.T) {
		called := false
		c := newLeaseTestClient(t, roundTripFunc(func(r *http.Request) (*http.Response, error) {
			called = true
			assert.Equal(t, http.MethodDelete, r.Method)
			assert.Equal(t, constants.APIPaths.EvalOperatorLeasesByRun+"run%201", r.URL.EscapedPath())
			return jsonHTTPResponse(http.StatusOK, `{"run_id":"run 1","released":true}`), nil
		}), nil)
		require.NoError(t, c.ReleaseEvalOperatorLease(ctx, "   "))
		assert.False(t, called)

		require.NoError(t, c.ReleaseEvalOperatorLease(ctx, "run 1"))
		assert.True(t, called)
	})
}

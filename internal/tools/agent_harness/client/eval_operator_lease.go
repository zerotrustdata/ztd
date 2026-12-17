// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/models"
)

// AcquireEvalOperatorLease acquires or renews a Gateway-owned Operator ledger
// isolation lease for an active evaluation run. On 409 Conflict it wraps
// constants.ErrEvalOperatorLedgerConflict with the conflicting operator/run.
func (c *Client) AcquireEvalOperatorLease(ctx context.Context, req models.EvalOperatorLeaseRequest) (*models.EvalOperatorLeaseResponse, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("encode eval operator lease: %w", err)
	}
	status, raw, err := c.doWithCLI(ctx, c.auditorPersona(), http.MethodPost, c.cfg.MTLSBaseURL+constants.APIPaths.EvalOperatorLeases, payload)
	if err != nil {
		return nil, fmt.Errorf("acquire eval operator lease: %w", err)
	}
	if status == http.StatusConflict {
		var conflict models.EvalOperatorLeaseConflict
		if json.Unmarshal(raw, &conflict) == nil && strings.TrimSpace(conflict.Error) != "" {
			return nil, fmt.Errorf("%s: %w", conflict.Error, constants.ErrEvalOperatorLedgerConflict)
		}
		return nil, fmt.Errorf("acquire eval operator lease: %w", constants.ErrEvalOperatorLedgerConflict)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("acquire eval operator lease: %w: %w", constants.ErrHTTPStatusError, httpclient.DecodeGatewayError(status, raw))
	}
	var resp models.EvalOperatorLeaseResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode eval operator lease: %w: %w", constants.ErrInvalidJSONResponse, err)
	}
	return &resp, nil
}

// ReleaseEvalOperatorLease releases any Gateway-owned Operator ledger lease
// held by runID.
func (c *Client) ReleaseEvalOperatorLease(ctx context.Context, runID string) error {
	id := strings.TrimSpace(runID)
	if id == "" {
		return nil
	}
	target := c.cfg.MTLSBaseURL + constants.APIPaths.EvalOperatorLeasesByRun + url.PathEscape(id)
	status, raw, err := c.doWithCLI(ctx, c.auditorPersona(), http.MethodDelete, target, nil)
	if err != nil {
		return fmt.Errorf("release eval operator lease %s: %w", id, err)
	}
	if status != http.StatusOK && status != http.StatusNotFound {
		return fmt.Errorf("release eval operator lease %s: %w: %w", id, constants.ErrHTTPStatusError, httpclient.DecodeGatewayError(status, raw))
	}
	return nil
}

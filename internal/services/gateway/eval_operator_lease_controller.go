// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/response"
)

const evalOperatorLeaseMaxBodyBytes = 64 * 1024

// EvalOperatorLeaseController exposes Gateway-owned Operator ledger leases to
// owner CLI eval runners over mTLS so concurrent runs cannot interleave
// commitments inside another run's bracketed Data Operator ledger.
type EvalOperatorLeaseController struct {
	logger    *slog.Logger
	responder *response.Writer
	service   *EvalOperatorLeaseService
}

type EvalOperatorLeaseControllerDeps struct {
	Logger    *slog.Logger
	Responder *response.Writer
	Service   *EvalOperatorLeaseService
}

func newEvalOperatorLeaseController(d EvalOperatorLeaseControllerDeps) *EvalOperatorLeaseController {
	svc := d.Service
	if svc == nil {
		svc = NewEvalOperatorLeaseService()
	}
	return &EvalOperatorLeaseController{
		logger:    d.Logger,
		responder: d.Responder,
		service:   svc,
	}
}

func (c *EvalOperatorLeaseController) handleLeases(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, evalOperatorLeaseMaxBodyBytes))
	if err != nil {
		c.responder.Error(w, http.StatusBadRequest, fmt.Errorf("%w: %v", constants.ErrInvalidJSONBody, err).Error())
		return
	}
	var req models.EvalOperatorLeaseRequest
	if err := json.Unmarshal(body, &req); err != nil {
		c.responder.Error(w, http.StatusBadRequest, fmt.Errorf("%w: %v", constants.ErrInvalidJSONBody, err).Error())
		return
	}
	resp, conflict, err := c.service.Acquire(req)
	if err != nil {
		if conflict != nil && errors.Is(err, constants.ErrEvalOperatorLedgerConflict) {
			c.responder.JSON(w, http.StatusConflict, conflict)
			return
		}
		if errors.Is(err, constants.ErrMissingRequiredField) {
			c.responder.Error(w, http.StatusBadRequest, err.Error())
			return
		}
		c.responder.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	c.responder.JSON(w, http.StatusOK, resp)
}

func (c *EvalOperatorLeaseController) handleLeaseByRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}
	runID := strings.TrimPrefix(r.URL.Path, constants.APIPaths.EvalOperatorLeasesByRun)
	if runID == "" || strings.Contains(runID, "/") {
		c.responder.Error(w, http.StatusBadRequest, constants.ErrMissingRequiredField.Error())
		return
	}
	released := c.service.Release(runID)
	c.responder.JSON(w, http.StatusOK, models.EvalOperatorLeaseReleaseResponse{
		RunID:    runID,
		Released: released,
	})
}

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
	"log/slog"
	"net/http"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/response"
	"github.com/zerotrustdata/ztd/internal/services/logging"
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

func newEvalOperatorLeaseController(d EvalOperatorLeaseControllerDeps) (*EvalOperatorLeaseController, error) {
	if d.Service == nil {
		return nil, fmt.Errorf("eval operator lease controller: service: %w", constants.ErrMissingRequiredField)
	}
	if d.Responder == nil {
		return nil, fmt.Errorf("eval operator lease controller: responder: %w", constants.ErrMissingRequiredField)
	}
	logger := d.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &EvalOperatorLeaseController{
		logger:    logger,
		responder: d.Responder,
		service:   d.Service,
	}, nil
}

// handleLeases acquires or renews a Gateway-owned Operator ledger lease for an active eval run.
// @Summary Acquire or renew an evaluation Operator ledger lease
// @Description Coordinates exclusive Data Operator commitment-ledger ownership across concurrent evaluation runs over mTLS.
// @Tags evaluation
// @Accept json
// @Produce json
// @Param request body models.EvalOperatorLeaseRequest true "Lease request"
// @Success 200 {object} models.EvalOperatorLeaseResponse
// @Failure 400 {object} map[string]string
// @Failure 401 {object} map[string]string
// @Failure 403 {object} map[string]string
// @Failure 409 {object} models.EvalOperatorLeaseConflict
// @Failure 413 {object} map[string]string
// @Router /api/v1/eval/operator-leases [post]
func (c *EvalOperatorLeaseController) handleLeases(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}
	userID, _ := r.Context().Value(constants.ContextKeyUserID).(string)
	userID = strings.TrimSpace(userID)
	if userID == "" {
		c.responder.Error(w, http.StatusUnauthorized, constants.ErrUnauthorizedNoIdentity.Error())
		return
	}
	body, err := readRequestBody(r, evalOperatorLeaseMaxBodyBytes)
	if err != nil {
		if errors.Is(err, constants.ErrPayloadExceedsLimit) {
			c.responder.Error(w, http.StatusRequestEntityTooLarge, constants.ErrPayloadExceedsLimit.Error())
			return
		}
		c.responder.Error(w, http.StatusBadRequest, constants.ErrInvalidJSONBody.Error())
		return
	}
	var req models.EvalOperatorLeaseRequest
	if err := json.Unmarshal(body, &req); err != nil {
		c.responder.Error(w, http.StatusBadRequest, constants.ErrInvalidJSONBody.Error())
		return
	}
	resp, conflict, err := c.service.Acquire(userID, req)
	if err != nil {
		c.logger.Warn("eval operator lease acquire failed",
			slog.String("run_id", req.RunID),
			logging.ErrorKind(err),
		)
		switch {
		case conflict != nil && errors.Is(err, constants.ErrEvalOperatorLedgerConflict):
			c.responder.JSON(w, http.StatusConflict, conflict)
		case errors.Is(err, constants.ErrForbidden):
			c.responder.Error(w, http.StatusForbidden, constants.ErrForbidden.Error())
		case errors.Is(err, constants.ErrMissingRequiredField), errors.Is(err, constants.ErrValidationFailed):
			c.responder.Error(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, constants.ErrServiceUnavailable):
			c.responder.Error(w, http.StatusServiceUnavailable, constants.ErrServiceUnavailable.Error())
		default:
			c.responder.Error(w, http.StatusInternalServerError, constants.ErrInternal.Error())
		}
		return
	}
	c.responder.JSON(w, http.StatusOK, resp)
}

// handleLeaseByRun releases an active evaluation Operator ledger lease held by the caller.
// @Summary Release an evaluation Operator ledger lease
// @Description Releases the active Operator ledger lease for the named run when owned by the authenticated CLI user.
// @Tags evaluation
// @Produce json
// @Param run_id path string true "Evaluation run ID"
// @Success 200 {object} models.EvalOperatorLeaseReleaseResponse
// @Failure 400 {object} map[string]string
// @Failure 401 {object} map[string]string
// @Failure 403 {object} map[string]string
// @Router /api/v1/eval/operator-leases/{run_id} [delete]
func (c *EvalOperatorLeaseController) handleLeaseByRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}
	userID, _ := r.Context().Value(constants.ContextKeyUserID).(string)
	userID = strings.TrimSpace(userID)
	if userID == "" {
		c.responder.Error(w, http.StatusUnauthorized, constants.ErrUnauthorizedNoIdentity.Error())
		return
	}
	rawRunID := strings.TrimPrefix(r.URL.Path, constants.APIPaths.EvalOperatorLeasesByRun)
	runID, err := validateEvalOperatorLeaseRunID(rawRunID)
	if err != nil {
		c.responder.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	released, err := c.service.Release(userID, runID)
	if err != nil {
		c.logger.Warn("eval operator lease release failed",
			slog.String("run_id", runID),
			logging.ErrorKind(err),
		)
		if errors.Is(err, constants.ErrForbidden) {
			c.responder.Error(w, http.StatusForbidden, constants.ErrForbidden.Error())
			return
		}
		c.responder.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	c.responder.JSON(w, http.StatusOK, models.EvalOperatorLeaseReleaseResponse{
		RunID:    runID,
		Released: released,
	})
}

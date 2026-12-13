// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/response"
)

// DeviceLinkKeyControllerDeps groups all dependencies for DeviceLinkKeyController.
type DeviceLinkKeyControllerDeps struct {
	Cfg              *config.Config
	Logger           *slog.Logger
	DeviceLinkKeySvc *DeviceLinkKeyService
	UserSvc          *UserService
	Responder        *response.Writer
}

// DeviceLinkKeyController handles JIT one-time device link key generation for
// authenticated owners and active Gateway-dispatched OPERATOR_DEPLOY transactions.
type DeviceLinkKeyController struct {
	cfg              *config.Config
	logger           *slog.Logger
	deviceLinkKeySvc *DeviceLinkKeyService
	userSvc          *UserService
	responder        *response.Writer
}

func newDeviceLinkKeyController(deps DeviceLinkKeyControllerDeps) *DeviceLinkKeyController {
	return &DeviceLinkKeyController{
		cfg:              deps.Cfg,
		logger:           deps.Logger,
		deviceLinkKeySvc: deps.DeviceLinkKeySvc,
		userSvc:          deps.UserSvc,
		responder:        deps.Responder,
	}
}

// handleCreateDeviceLinkKeys mints one or more short-TTL, one-time-use JIT
// Device Link Keys for the authenticated Gateway owner (Console web session or
// owner CLI mTLS session).
//
// @Summary		Generate JIT one-time device link key(s)
// @Description	Mints short-TTL, single-use device link keys embedding the Gateway Root CA SHA-256 fingerprint for zero-bundle TLS 1.3 enrollment.
// @Tags			Platform enrollment
// @Accept			json
// @Produce		json
// @Param			request	body		models.DeviceLinkKeyCreateRequest	false	"Optional TTL and count"
// @Success		201		{object}	models.DeviceLinkKeyCreateResponse
// @Failure		400		{object}	map[string]string
// @Failure		401		{object}	map[string]string
// @Failure		403		{object}	map[string]string
// @Router			/api/v1/auth/device-link-keys [post]
func (c *DeviceLinkKeyController) handleCreateDeviceLinkKeys(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}
	userID, _ := r.Context().Value(constants.ContextKeyUserID).(string)
	if userID == "" {
		c.responder.Error(w, http.StatusUnauthorized, constants.ErrNotAuthenticated.Error())
		return
	}
	if err := c.requireActiveFirstUser(r.Context(), userID); err != nil {
		c.responder.Error(w, http.StatusForbidden, constants.ErrPlatformEnrollmentInvalidDecision.Error())
		return
	}

	var req models.DeviceLinkKeyCreateRequest
	body, err := readRequestBody(r, c.cfg.Gateway.MaxPayloadBytes)
	if err != nil && !errors.Is(err, io.EOF) {
		c.responder.Error(w, http.StatusBadRequest, constants.ErrInvalidJSONBody.Error())
		return
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			c.responder.Error(w, http.StatusBadRequest, constants.ErrInvalidJSONBody.Error())
			return
		}
	}
	if req.TTLSeconds < 0 {
		c.responder.Error(w, http.StatusBadRequest, constants.ErrDeviceLinkKeyTTLInvalid.Error())
		return
	}
	if req.Count < 0 {
		c.responder.Error(w, http.StatusBadRequest, constants.ErrDeviceLinkKeyCountInvalid.Error())
		return
	}

	var ttl time.Duration
	if req.TTLSeconds > 0 {
		ttl = time.Duration(req.TTLSeconds) * time.Second
	}
	resp, err := c.deviceLinkKeySvc.Generate(r.Context(), userID, ttl, req.Count)
	if err != nil {
		c.writeError(w, err)
		return
	}
	w.Header().Set(constants.HeaderCacheControl, "no-store")
	c.responder.JSON(w, http.StatusCreated, resp)
}

// handleCreateOperatorDeployLinkKeys mints the exact cohort of short-TTL
// one-time device link keys for an active Gateway-dispatched OPERATOR_DEPLOY
// transaction executing on an outbound Operator.
//
// @Summary		Mint device link keys for an active OPERATOR_DEPLOY dispatch
// @Description	Mints one-time device link keys scoped to an in-flight governed OPERATOR_DEPLOY transaction assigned to the calling Operator.
// @Tags			Operators
// @Accept			json
// @Produce		json
// @Param			request	body		models.OperatorDeployLinkKeysRequest	true	"Active OPERATOR_DEPLOY transaction binding"
// @Success		201		{object}	models.DeviceLinkKeyCreateResponse
// @Failure		400		{object}	map[string]string
// @Failure		401		{object}	map[string]string
// @Failure		403		{object}	map[string]string
// @Router			/api/v1/operators/deploy-link-keys [post]
func (c *DeviceLinkKeyController) handleCreateOperatorDeployLinkKeys(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}
	operatorID, _ := r.Context().Value(constants.ContextKeyOperatorID).(string)
	operatorSessionID, _ := r.Context().Value(constants.ContextKeyOperatorSessionID).(string)
	if operatorID == "" || operatorSessionID == "" {
		c.responder.Error(w, http.StatusUnauthorized, constants.ErrMissingCertificate.Error())
		return
	}

	body, err := readRequestBody(r, c.cfg.Gateway.MaxPayloadBytes)
	if err != nil {
		c.responder.Error(w, http.StatusBadRequest, constants.ErrInvalidJSONBody.Error())
		return
	}
	var req models.OperatorDeployLinkKeysRequest
	if err := json.Unmarshal(body, &req); err != nil {
		c.responder.Error(w, http.StatusBadRequest, constants.ErrInvalidJSONBody.Error())
		return
	}

	resp, err := c.deviceLinkKeySvc.MintOperatorDeployKeys(r.Context(), req.TransactionID, operatorID, operatorSessionID, req.Count)
	if err != nil {
		c.writeError(w, err)
		return
	}
	w.Header().Set(constants.HeaderCacheControl, "no-store")
	c.responder.JSON(w, http.StatusCreated, resp)
}

func (c *DeviceLinkKeyController) requireActiveFirstUser(ctx context.Context, userID string) error {
	if c.userSvc == nil {
		return constants.ErrPlatformEnrollmentInvalidDecision
	}
	user, err := c.userSvc.GetByID(ctx, userID)
	if err != nil || user == nil || !user.IsActive() {
		return constants.ErrPlatformEnrollmentInvalidDecision
	}
	isFirst, err := c.userSvc.IsFirstUser(ctx, userID)
	if err != nil || !isFirst {
		return constants.ErrPlatformEnrollmentInvalidDecision
	}
	return nil
}

func (c *DeviceLinkKeyController) writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, constants.ErrDeviceLinkKeyTTLInvalid),
		errors.Is(err, constants.ErrDeviceLinkKeyCountInvalid):
		c.responder.Error(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, constants.ErrDeviceLinkKeyDeployUnauthorized):
		c.responder.Error(w, http.StatusForbidden, constants.ErrDeviceLinkKeyDeployUnauthorized.Error())
	default:
		c.logger.Error("device link key: request failed", "error", err)
		c.responder.Error(w, http.StatusInternalServerError, constants.ErrInternal.Error())
	}
}

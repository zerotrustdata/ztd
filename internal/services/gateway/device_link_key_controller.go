// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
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
// @Param			request	body		models.DeviceLinkKeyCreateRequest	false	"Optional TTL, count, and scope"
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
	if len(bytes.TrimSpace(body)) > 0 {
		if err := decodeStrictJSON(body, &req); err != nil {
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
	resp, err := c.deviceLinkKeySvc.GenerateScoped(r.Context(), userID, ttl, req.Count, req.DeviceLinkKeyScope)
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
	if err := decodeStrictJSON(body, &req); err != nil {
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

func decodeStrictJSON[T any](body []byte, dst *T) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing json.RawMessage
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return constants.ErrInvalidJSONBody
	}
	return nil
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
		errors.Is(err, constants.ErrDeviceLinkKeyCountInvalid),
		errors.Is(err, constants.ErrDeviceLinkKeyScopeInvalid):
		c.responder.Error(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, constants.ErrDeviceLinkKeyDeployUnauthorized):
		c.responder.Error(w, http.StatusForbidden, err.Error())
	default:
		c.logger.Error("device link key: request failed", "error", err)
		c.responder.Error(w, http.StatusInternalServerError, constants.ErrInternal.Error())
	}
}

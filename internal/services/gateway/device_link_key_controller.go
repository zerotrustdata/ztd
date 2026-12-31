// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/certs"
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
	Posture          constants.Posture
}

// DeviceLinkKeyController handles JIT one-time device link key generation for
// authenticated owners, enrolled inference apps, and active Gateway-dispatched
// OPERATOR_DEPLOY transactions.
type DeviceLinkKeyController struct {
	cfg              *config.Config
	logger           *slog.Logger
	deviceLinkKeySvc *DeviceLinkKeyService
	userSvc          *UserService
	responder        *response.Writer
	posture          constants.Posture
}

func newDeviceLinkKeyController(deps DeviceLinkKeyControllerDeps) *DeviceLinkKeyController {
	posture := deps.Posture
	if posture == "" {
		posture = constants.PostureDoctrine
	}
	return &DeviceLinkKeyController{
		cfg:              deps.Cfg,
		logger:           deps.Logger,
		deviceLinkKeySvc: deps.DeviceLinkKeySvc,
		userSvc:          deps.UserSvc,
		responder:        deps.Responder,
		posture:          posture,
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
	resp, err := c.deviceLinkKeySvc.GenerateScoped(r.Context(), userID, "", ttl, req.Count, req.DeviceLinkKeyScope, c.posture)
	if err != nil {
		c.writeError(w, err)
		return
	}
	w.Header().Set(constants.HeaderCacheControl, "no-store")
	c.responder.JSON(w, http.StatusCreated, resp)
}

// handleCreateInferenceInvite mints a single, short-TTL, inference-only scoped
// Operator invite token for a platform-enrolled application workload over mTLS.
// The Gateway hard-clamps component_kind=operator and capabilities=["inference"]
// so an app can never mint data, observer, or CLI link keys.
//
// @Summary		Mint a scoped inference-only Operator invite token
// @Description	Platform-internal app mTLS endpoint that mints one short-TTL, inference-only Device Link Key and compact invite token (`ztd_inv1_...`) optionally correlated by external_binding_id.
// @Tags			inference
// @Accept			json
// @Produce		json
// @Param			request	body		models.InferenceInviteCreateRequest	false	"Optional TTL, external_binding_id, and auto_approve"
// @Success		201		{object}	models.InferenceInviteCreateResponse
// @Failure		400		{object}	map[string]string
// @Failure		401		{object}	map[string]string
// @Failure		403		{object}	map[string]string
// @Router			/api/v1/inference/invites [post]
func (c *DeviceLinkKeyController) handleCreateInferenceInvite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}
	appID, userID, ok := requireAppIdentity(c.responder, w, r)
	if !ok {
		return
	}
	if err := c.requireActiveFirstUser(r.Context(), userID); err != nil {
		c.responder.Error(w, http.StatusForbidden, constants.ErrPlatformEnrollmentInvalidDecision.Error())
		return
	}

	var req models.InferenceInviteCreateRequest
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

	var ttl time.Duration
	if req.TTLSeconds > 0 {
		ttl = time.Duration(req.TTLSeconds) * time.Second
	}
	scope := models.DeviceLinkKeyScope{
		AllowedComponentKind: models.PlatformComponentOperator,
		AllowedCapabilities:  constants.OperatorCapabilities{constants.OperatorCapabilityInference},
		ExternalBindingID:    strings.TrimSpace(req.ExternalBindingID),
		AutoApprove:          req.AutoApprove,
	}

	minted, err := c.deviceLinkKeySvc.GenerateScoped(r.Context(), userID, appID, ttl, 1, scope, c.posture)
	if err != nil {
		c.writeError(w, err)
		return
	}

	endpoint, port := c.resolveInviteEndpoint(r, req.Endpoint, req.Port)
	inviteToken, err := certs.FormatOperatorInvite(certs.OperatorInvite{
		Endpoint:     endpoint,
		Port:         port,
		LinkKey:      minted.Key,
		Capabilities: constants.OperatorCapabilities{constants.OperatorCapabilityInference},
	})
	if err != nil {
		c.writeError(w, err)
		return
	}

	joinCmd := fmt.Sprintf("%s operator join %s --models ~/models", constants.LocalBinaryName, inviteToken)
	w.Header().Set(constants.HeaderCacheControl, "no-store")
	c.responder.JSON(w, http.StatusCreated, models.InferenceInviteCreateResponse{
		KeyID:             minted.KeyID,
		LinkKey:           minted.Key,
		InviteToken:       inviteToken,
		Endpoint:          endpoint,
		Port:              port,
		Capabilities:      constants.OperatorCapabilities{constants.OperatorCapabilityInference},
		ExternalBindingID: scope.ExternalBindingID,
		AutoApprove:       scope.AutoApprove,
		ExpiresAt:         minted.ExpiresAt,
		TTLSeconds:        minted.TTLSeconds,
		RootCAFingerprint: minted.RootCAFingerprint,
		JoinCommand:       joinCmd,
	})
}

func (c *DeviceLinkKeyController) resolveInviteEndpoint(r *http.Request, overrideHost string, overridePort int) (string, int) {
	if h := strings.TrimSpace(overrideHost); h != "" {
		port := overridePort
		if port <= 0 {
			port = c.defaultHTTPSPort()
		}
		return h, port
	}
	if c.cfg != nil && strings.TrimSpace(c.cfg.Gateway.PublicBaseURL) != "" {
		if parsed, err := url.Parse(strings.TrimSpace(c.cfg.Gateway.PublicBaseURL)); err == nil && parsed.Hostname() != "" {
			port := overridePort
			if port <= 0 && parsed.Port() != "" {
				if p, pErr := strconv.Atoi(parsed.Port()); pErr == nil && p > 0 {
					port = p
				}
			}
			if port <= 0 {
				port = c.defaultHTTPSPort()
			}
			return parsed.Hostname(), port
		}
	}
	host := strings.TrimSpace(r.Host)
	port := overridePort
	if idx := strings.LastIndex(host, ":"); idx > 0 && !strings.Contains(host[idx+1:], "]") {
		if p, err := strconv.Atoi(host[idx+1:]); err == nil && p > 0 && port <= 0 {
			port = p
		}
		host = host[:idx]
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		host = "localhost"
	}
	if port <= 0 {
		port = c.defaultHTTPSPort()
	}
	return host, port
}

func (c *DeviceLinkKeyController) defaultHTTPSPort() int {
	if c.cfg != nil && c.cfg.Gateway.HTTPSPort > 0 {
		return c.cfg.Gateway.HTTPSPort
	}
	return constants.Ports.OperatorHttps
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
		errors.Is(err, constants.ErrDeviceLinkKeyCountInvalid),
		errors.Is(err, constants.ErrDeviceLinkKeyScopeInvalid),
		errors.Is(err, constants.ErrInviteTokenInvalid):
		c.responder.Error(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, constants.ErrDeviceLinkKeyDeployUnauthorized),
		errors.Is(err, constants.ErrDeviceLinkKeyAutoApproveForbidden):
		c.responder.Error(w, http.StatusForbidden, err.Error())
	default:
		c.logger.Error("device link key: request failed", "error", err)
		c.responder.Error(w, http.StatusInternalServerError, constants.ErrInternal.Error())
	}
}

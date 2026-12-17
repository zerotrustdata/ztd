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
	"strings"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/response"
	"github.com/zerotrustdata/ztd/internal/services/logging"
)

// evalManageUserLookup is the narrow user-ownership check interface satisfied
// by *UserService.
type evalManageUserLookup interface {
	GetByID(ctx context.Context, userID string) (*models.User, error)
	IsFirstUser(ctx context.Context, userID string) (bool, error)
}

// EvalManageControllerDeps groups dependencies for EvalManageController.
type EvalManageControllerDeps struct {
	Cfg       *config.Config
	Logger    *slog.Logger
	ManageSvc *EvalManageService
	UserSvc   evalManageUserLookup
	Responder *response.Writer
}

// EvalManageController exposes owner-authenticated HTTP routes for managing
// `ztd eval` workflows from the ztd web console and owner CLI.
type EvalManageController struct {
	cfg       *config.Config
	logger    *slog.Logger
	manageSvc *EvalManageService
	userSvc   evalManageUserLookup
	responder *response.Writer
}

func newEvalManageController(deps EvalManageControllerDeps) *EvalManageController {
	return &EvalManageController{
		cfg:       deps.Cfg,
		logger:    deps.Logger,
		manageSvc: deps.ManageSvc,
		userSvc:   deps.UserSvc,
		responder: deps.Responder,
	}
}

func (c *EvalManageController) requireOwner(w http.ResponseWriter, r *http.Request) bool {
	userID, _ := r.Context().Value(constants.ContextKeyUserID).(string)
	userID = strings.TrimSpace(userID)
	if userID == "" {
		c.responder.Error(w, http.StatusUnauthorized, constants.ErrNotAuthenticated.Error())
		return false
	}
	if err := c.requireActiveFirstUser(r.Context(), userID); err != nil {
		c.responder.Error(w, http.StatusForbidden, constants.ErrForbidden.Error())
		return false
	}
	if c.manageSvc == nil {
		c.responder.Error(w, http.StatusServiceUnavailable, constants.ErrEvalManageUnavailable.Error())
		return false
	}
	return true
}

func (c *EvalManageController) requireActiveFirstUser(ctx context.Context, userID string) error {
	if c.userSvc == nil {
		return constants.ErrForbidden
	}
	user, err := c.userSvc.GetByID(ctx, userID)
	if err != nil || user == nil || !user.IsActive() {
		return constants.ErrForbidden
	}
	isFirst, err := c.userSvc.IsFirstUser(ctx, userID)
	if err != nil || !isFirst {
		return constants.ErrForbidden
	}
	return nil
}

func (c *EvalManageController) maxBodyBytes() int64 {
	const minEvalBodyBytes int64 = 16 * 1024 * 1024 // allow inline suite/JSONL payloads
	if c.cfg != nil && c.cfg.Gateway.MaxPayloadBytes > minEvalBodyBytes {
		return c.cfg.Gateway.MaxPayloadBytes
	}
	return minEvalBodyBytes
}

func (c *EvalManageController) writeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, constants.ErrEvalManageCommandRequired),
		errors.Is(err, constants.ErrEvalManageCommandUnknown),
		errors.Is(err, constants.ErrEvalManageFlagUnknown),
		errors.Is(err, constants.ErrEvalManageFlagInvalid),
		errors.Is(err, constants.ErrEvalManageArgsInvalid),
		errors.Is(err, constants.ErrEvalManageInlineFileInvalid):
		c.responder.Error(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, constants.ErrEvalManageTaskNotFound):
		c.responder.Error(w, http.StatusNotFound, err.Error())
	case errors.Is(err, constants.ErrEvalManageTaskRunning),
		errors.Is(err, constants.ErrEvalManageTaskNotRunning):
		c.responder.Error(w, http.StatusConflict, err.Error())
	case errors.Is(err, constants.ErrEvalManageUnavailable):
		c.responder.Error(w, http.StatusServiceUnavailable, err.Error())
	default:
		if c.logger != nil {
			c.logger.Error("eval manage: request failed", "error_kind", logging.ErrorKind(err))
		}
		c.responder.Error(w, http.StatusInternalServerError, constants.ErrInternal.Error())
	}
}

// handleCatalog returns the full `ztd eval` command catalog.
//
// @Summary		Get eval command catalog
// @Description	Returns the complete allowlisted catalog of `ztd eval` command groups, leaf commands, flags, and inline-file slots.
// @Tags			Eval Management
// @Produce		json
// @Success		200	{object}	models.EvalCommandCatalog
// @Failure		401	{object}	map[string]string
// @Failure		403	{object}	map[string]string
// @Router			/api/v1/eval/manage/catalog [get]
func (c *EvalManageController) handleCatalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}
	if !c.requireOwner(w, r) {
		return
	}
	c.responder.JSON(w, http.StatusOK, c.manageSvc.Catalog())
}

// handleExec executes one allowlisted `ztd eval` command synchronously.
//
// @Summary		Execute eval command synchronously
// @Description	Validates and runs an allowlisted `ztd eval` command synchronously, returning structured JSON (when supported) plus stdout/stderr.
// @Tags			Eval Management
// @Accept			json
// @Produce		json
// @Param			request	body		models.EvalCommandRequest	true	"Eval command execution request"
// @Success		200		{object}	models.EvalExecResponse
// @Failure		400		{object}	map[string]string
// @Failure		401		{object}	map[string]string
// @Failure		403		{object}	map[string]string
// @Router			/api/v1/eval/manage/exec [post]
func (c *EvalManageController) handleExec(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}
	if !c.requireOwner(w, r) {
		return
	}
	var req models.EvalCommandRequest
	body, err := readRequestBody(r, c.maxBodyBytes())
	if err != nil {
		c.responder.Error(w, http.StatusBadRequest, constants.ErrInvalidJSONBody.Error())
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		c.responder.Error(w, http.StatusBadRequest, constants.ErrInvalidJSONBody.Error())
		return
	}
	resp, err := c.manageSvc.Exec(r.Context(), req)
	if err != nil {
		c.writeError(w, err)
		return
	}
	w.Header().Set(constants.HeaderCacheControl, "no-store")
	c.responder.JSON(w, http.StatusOK, resp)
}

// handleTasks lists managed background eval tasks (GET) or launches a new one (POST).
//
// @Summary		List or start background eval tasks
// @Description	GET lists active and recent Gateway-managed eval tasks. POST validates and launches a `ztd eval` command as a background task.
// @Tags			Eval Management
// @Accept			json
// @Produce		json
// @Param			request	body		models.EvalCommandRequest	false	"Eval task launch request (POST)"
// @Success		200		{object}	models.EvalTaskListResponse
// @Success		202		{object}	models.EvalTaskSummary
// @Failure		400		{object}	map[string]string
// @Failure		401		{object}	map[string]string
// @Failure		403		{object}	map[string]string
// @Router			/api/v1/eval/manage/tasks [get]
// @Router			/api/v1/eval/manage/tasks [post]
func (c *EvalManageController) handleTasks(w http.ResponseWriter, r *http.Request) {
	if !c.requireOwner(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		c.responder.JSON(w, http.StatusOK, models.EvalTaskListResponse{
			Tasks: c.manageSvc.ListTasks(),
		})
	case http.MethodPost:
		var req models.EvalCommandRequest
		body, err := readRequestBody(r, c.maxBodyBytes())
		if err != nil {
			c.responder.Error(w, http.StatusBadRequest, constants.ErrInvalidJSONBody.Error())
			return
		}
		if err := json.Unmarshal(body, &req); err != nil {
			c.responder.Error(w, http.StatusBadRequest, constants.ErrInvalidJSONBody.Error())
			return
		}
		summary, err := c.manageSvc.StartTask(r.Context(), req)
		if err != nil {
			c.writeError(w, err)
			return
		}
		w.Header().Set(constants.HeaderCacheControl, "no-store")
		c.responder.JSON(w, http.StatusAccepted, summary)
	default:
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
	}
}

// handleTaskByID serves per-task detail, cancellation, and deletion:
//
//	GET    /api/v1/eval/manage/tasks/{id}
//	DELETE /api/v1/eval/manage/tasks/{id}
//	POST   /api/v1/eval/manage/tasks/{id}/cancel
//
// @Summary		Inspect, cancel, or delete a background eval task
// @Description	GET returns live stdout/stderr and parsed JSON result; POST .../cancel requests graceful interrupt or forced kill; DELETE removes a finished task.
// @Tags			Eval Management
// @Accept			json
// @Produce		json
// @Param			id		path		string						true	"Eval task ID"
// @Param			request	body		models.EvalTaskCancelRequest	false	"Optional cancel flags (POST .../cancel)"
// @Success		200		{object}	models.EvalTaskDetail
// @Failure		401		{object}	map[string]string
// @Failure		403		{object}	map[string]string
// @Failure		404		{object}	map[string]string
// @Failure		409		{object}	map[string]string
// @Router			/api/v1/eval/manage/tasks/{id} [get]
// @Router			/api/v1/eval/manage/tasks/{id} [delete]
// @Router			/api/v1/eval/manage/tasks/{id}/cancel [post]
func (c *EvalManageController) handleTaskByID(w http.ResponseWriter, r *http.Request) {
	if !c.requireOwner(w, r) {
		return
	}
	remainder := strings.TrimPrefix(r.URL.Path, constants.APIPaths.EvalManageTasksByID)
	remainder = strings.Trim(remainder, "/")
	if remainder == "" {
		c.responder.Error(w, http.StatusNotFound, constants.ErrEvalManageTaskNotFound.Error())
		return
	}
	parts := strings.Split(remainder, "/")
	taskID := parts[0]
	if taskID == "" {
		c.responder.Error(w, http.StatusNotFound, constants.ErrEvalManageTaskNotFound.Error())
		return
	}

	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		detail, err := c.manageSvc.GetTask(taskID)
		if err != nil {
			c.writeError(w, err)
			return
		}
		w.Header().Set(constants.HeaderCacheControl, "no-store")
		c.responder.JSON(w, http.StatusOK, detail)

	case len(parts) == 1 && r.Method == http.MethodDelete:
		if err := c.manageSvc.DeleteTask(r.Context(), taskID); err != nil {
			c.writeError(w, err)
			return
		}
		c.responder.JSON(w, http.StatusOK, models.EvalTaskDeleteResponse{Deleted: true})

	case len(parts) == 2 && parts[1] == "cancel" && r.Method == http.MethodPost:
		var req models.EvalTaskCancelRequest
		body, err := readRequestBody(r, 4096)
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
		summary, err := c.manageSvc.CancelTask(taskID, req.Force)
		if err != nil {
			c.writeError(w, err)
			return
		}
		c.responder.JSON(w, http.StatusOK, summary)

	case len(parts) == 2 && parts[1] == "cancel":
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())

	case len(parts) == 1:
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())

	default:
		c.responder.Error(w, http.StatusNotFound, constants.ErrNotFound.Error())
	}
}

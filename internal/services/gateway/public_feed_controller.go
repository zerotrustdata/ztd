// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/response"
)

// PublicFeedController handles owner mTLS publication of signed public-feed batches.
type PublicFeedController struct {
	logger    *slog.Logger
	responder *response.Writer
	spectator func() *PublicSpectatorRuntime
}

// PublicFeedControllerDeps groups dependencies for PublicFeedController.
type PublicFeedControllerDeps struct {
	Logger    *slog.Logger
	Responder *response.Writer
	Spectator func() *PublicSpectatorRuntime
}

func newPublicFeedController(d PublicFeedControllerDeps) *PublicFeedController {
	return &PublicFeedController{
		logger:    d.Logger,
		responder: d.Responder,
		spectator: d.Spectator,
	}
}

// @Summary		Get public feed snapshot
// @Description	Returns the gateway publisher high-water sequence and feed-chain hash, or checks dataset presence in the colocated mirror read model when dataset is provided (mTLS owner CLI only).
// @Tags			public-feed
// @Produce		json
// @Param			dataset	query	string	false	"Dataset ID to verify presence in the colocated mirror read model"
// @Param			source	query	string	false	"Optional source ID for mirror dataset lookups"
// @Success		200	{object}	models.PublicFeedSnapshot
// @Failure		404	{string}	string	"Snapshot not found"
// @Failure		405	{string}	string	"Method Not Allowed"
// @Failure		503	{string}	string	"Public spectator unavailable"
// @Router			/api/v1/public-feed/snapshot [get]
func (c *PublicFeedController) handlePublicFeedSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}

	if datasetID := strings.TrimSpace(r.URL.Query().Get("dataset")); datasetID != "" {
		mirror, err := c.mirror()
		if err != nil {
			c.responder.Error(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		snapshot, err := mirror.DatasetSnapshot(r.Context(), r.URL.Query().Get("source"), datasetID)
		if err != nil {
			if errors.Is(err, constants.ErrPublicFeedSnapshotNotFound) {
				c.responder.Error(w, http.StatusNotFound, err.Error())
				return
			}
			c.responder.Error(w, http.StatusInternalServerError, fmt.Errorf("public-feed: snapshot: %w", err).Error())
			return
		}
		c.responder.JSON(w, http.StatusOK, snapshot)
		return
	}

	publisher, err := c.publisher()
	if err != nil {
		c.responder.Error(w, http.StatusServiceUnavailable, err.Error())
		return
	}

	snapshot, err := publisher.GetSnapshot(r.Context())
	if err != nil {
		if errors.Is(err, constants.ErrPublicFeedSnapshotNotFound) {
			c.responder.Error(w, http.StatusNotFound, err.Error())
			return
		}
		c.responder.Error(w, http.StatusInternalServerError, fmt.Errorf("public-feed: snapshot: %w", err).Error())
		return
	}

	c.responder.JSON(w, http.StatusOK, snapshot)
}

// @Summary		Get public feed bootstrap
// @Description	Returns the coherent current read model from the gateway-owned mirror over single-port mTLS HTTPS (mTLS owner CLI only).
// @Tags			public-feed
// @Produce		json
// @Param			source	query	string	false	"Optional source ID"
// @Success		200	{object}	models.PublicFeedBootstrap
// @Failure		405	{string}	string	"Method Not Allowed"
// @Failure		503	{string}	string	"Public spectator unavailable"
// @Router			/api/v1/public-feed/bootstrap [get]
func (c *PublicFeedController) handlePublicFeedBootstrap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}

	mirror, err := c.mirror()
	if err != nil {
		c.responder.Error(w, http.StatusServiceUnavailable, err.Error())
		return
	}

	cached, err := mirror.currentBootstrapCached(r.Context(), r.URL.Query().Get("source"))
	if err != nil {
		c.responder.Error(w, http.StatusInternalServerError, fmt.Errorf("public-feed: bootstrap: %w", err).Error())
		return
	}

	w.Header().Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)
	w.Header().Set(constants.HeaderCacheControl, constants.HeaderValueNoCache)
	w.Header().Set("Content-Length", strconv.Itoa(len(cached.jsonBytes)))
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(cached.jsonBytes); err != nil {
		c.logger.Warn("public-feed: write bootstrap response failed", "error", err)
	}
}

// @Summary		Export public feed batch
// @Description	Accepts campaign projection records and signs/publishes them through the gateway-owned public spectator stack (mTLS owner CLI only).
// @Tags			public-feed
// @Accept			json
// @Produce		json
// @Param			records	body	[]models.PublicFeedRecord	true	"Ordered public feed records"
// @Success		200	{object}	models.PublicFeedExportBatchResponse
// @Failure		400	{string}	string	"Bad Request"
// @Failure		405	{string}	string	"Method Not Allowed"
// @Failure		503	{string}	string	"Public spectator unavailable"
// @Router			/api/v1/public-feed/batches [post]
func (c *PublicFeedController) handlePublicFeedBatches(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}

	publisher, err := c.publisher()
	if err != nil {
		c.responder.Error(w, http.StatusServiceUnavailable, err.Error())
		return
	}

	c.extendPublishDeadlines(w, "handlePublicFeedBatches")

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, constants.PublicFeedBatchMaxBytes))
	if err != nil {
		c.responder.Error(w, http.StatusBadRequest, fmt.Errorf("%w: %v", constants.ErrInvalidJSONBody, err).Error())
		return
	}

	var records []models.PublicFeedRecord
	if err := json.Unmarshal(body, &records); err != nil {
		c.responder.Error(w, http.StatusBadRequest, fmt.Errorf("%w: %v", constants.ErrInvalidJSONBody, err).Error())
		return
	}

	resp, err := publisher.ExportBatchWithResult(r.Context(), records)
	if err != nil {
		status, message := publicFeedExportBatchErrorStatus(err)
		c.responder.Error(w, status, message)
		return
	}

	c.responder.JSON(w, http.StatusOK, resp)
}

// @Summary		Publish assignment audit proof
// @Description	Returns one assignment's evidence digests and publishes its scenario fixtures (mTLS owner CLI only). The gateway builds the audit database from its stored signed event records; database and trace bytes are not exported as public artifacts. The request carries no database or key.
// @Tags			public-feed
// @Accept			json
// @Produce		json
// @Param			request	body	models.PublicAssignmentAuditProofPublishRequest	true	"Assignment audit proof request"
// @Success		200	{object}	models.PublicAssignmentAuditProofPublishResponse
// @Failure		400	{string}	string	"Bad Request"
// @Failure		405	{string}	string	"Method Not Allowed"
// @Failure		503	{string}	string	"Public spectator unavailable"
// @Router			/api/v1/public-feed/proofs [post]
func (c *PublicFeedController) handlePublicFeedProofs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}

	publisher, err := c.publisher()
	if err != nil {
		c.responder.Error(w, http.StatusServiceUnavailable, err.Error())
		return
	}

	c.extendPublishDeadlines(w, "handlePublicFeedProofs")

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, constants.PublicFeedProofIngestMaxBytes))
	if err != nil {
		c.responder.Error(w, http.StatusBadRequest, fmt.Errorf("%w: %v", constants.ErrInvalidJSONBody, err).Error())
		return
	}

	var request models.PublicAssignmentAuditProofPublishRequest
	if err := json.Unmarshal(body, &request); err != nil {
		c.responder.Error(w, http.StatusBadRequest, fmt.Errorf("%w: %v", constants.ErrInvalidJSONBody, err).Error())
		return
	}

	response, err := publisher.PublishAssignmentAuditProof(r.Context(), request)
	if err != nil {
		status, message := publicFeedProofPublishErrorStatus(err)
		c.responder.Error(w, status, message)
		return
	}

	c.responder.JSON(w, http.StatusOK, response)
}

// @Summary		Publish assignment audit proof batch
// @Description	Returns many assignments' evidence digests and publishes their scenario fixtures in one request (mTLS owner CLI only). Database and trace bytes are not exported as public artifacts. The response carries each assignment's digests in request order.
// @Tags			public-feed
// @Accept			json
// @Produce		json
// @Param			request	body	models.PublicAssignmentAuditProofBatchPublishRequest	true	"Assignment audit proof batch"
// @Success		200	{object}	models.PublicAssignmentAuditProofBatchPublishResponse
// @Failure		400	{string}	string	"Bad Request"
// @Failure		405	{string}	string	"Method Not Allowed"
// @Failure		503	{string}	string	"Public spectator unavailable"
// @Router			/api/v1/public-feed/proofs/batch [post]
func (c *PublicFeedController) handlePublicFeedProofsBatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}

	publisher, err := c.publisher()
	if err != nil {
		c.responder.Error(w, http.StatusServiceUnavailable, err.Error())
		return
	}

	c.extendPublishDeadlines(w, "handlePublicFeedProofsBatch")

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, constants.PublicFeedProofIngestMaxBytes))
	if err != nil {
		c.responder.Error(w, http.StatusBadRequest, fmt.Errorf("%w: %v", constants.ErrInvalidJSONBody, err).Error())
		return
	}

	var request models.PublicAssignmentAuditProofBatchPublishRequest
	if err := json.Unmarshal(body, &request); err != nil {
		c.responder.Error(w, http.StatusBadRequest, fmt.Errorf("%w: %v", constants.ErrInvalidJSONBody, err).Error())
		return
	}

	response, err := publisher.PublishAssignmentAuditProofBatch(r.Context(), request)
	if err != nil {
		status, message := publicFeedProofPublishErrorStatus(err)
		c.responder.Error(w, status, message)
		return
	}

	c.responder.JSON(w, http.StatusOK, response)
}

// @Summary		Push proof catalog to mirror
// @Description	Flushes the gateway-owned proof catalog and manifest to the public mirror (mTLS owner CLI only).
// @Tags			public-feed
// @Accept			json
// @Produce		json
// @Success		200	{object}	models.PublicProofCatalogPushResponse
// @Failure		405	{string}	string	"Method Not Allowed"
// @Failure		503	{string}	string	"Public spectator unavailable"
// @Router			/api/v1/public-feed/proofs/push [post]
func (c *PublicFeedController) handlePublicFeedProofsPush(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}

	publisher, err := c.publisher()
	if err != nil {
		c.responder.Error(w, http.StatusServiceUnavailable, err.Error())
		return
	}

	c.extendPublishDeadlines(w, "handlePublicFeedProofsPush")

	manifest, err := publisher.FlushProofPackage(r.Context())
	if err != nil {
		status, message := publicFeedProofPublishErrorStatus(err)
		c.responder.Error(w, status, message)
		return
	}

	c.responder.JSON(w, http.StatusOK, models.PublicProofCatalogPushResponse{
		Accepted:        true,
		ArtifactCount:   manifest.ArtifactCount,
		ProofRootSHA256: manifest.ProofRootSHA256,
	})
}

// @Summary		Prune proof catalog entries for a run
// @Description	Removes proof catalog entries belonging to a single evaluation run from the gateway-owned proof catalog (mTLS owner CLI only).
// @Tags			public-feed
// @Accept			json
// @Produce		json
// @Param			request	body		models.PublicProofCatalogPruneRequest	true	"Proof catalog prune request"
// @Success		200		{object}	models.PublicProofCatalogPruneResponse
// @Failure		400		{string}	string	"Bad Request"
// @Failure		405		{string}	string	"Method Not Allowed"
// @Failure		503		{string}	string	"Public spectator unavailable"
// @Router			/api/v1/public-feed/proofs/prune [post]
func (c *PublicFeedController) handlePublicFeedProofsPrune(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}

	publisher, err := c.publisher()
	if err != nil {
		c.responder.Error(w, http.StatusServiceUnavailable, err.Error())
		return
	}

	c.extendPublishDeadlines(w, "handlePublicFeedProofsPrune")

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, constants.PublicFeedKeyRegistrationMaxBytes))
	if err != nil {
		c.responder.Error(w, http.StatusBadRequest, fmt.Errorf("%w: %v", constants.ErrInvalidJSONBody, err).Error())
		return
	}
	var request models.PublicProofCatalogPruneRequest
	if err := json.Unmarshal(body, &request); err != nil {
		c.responder.Error(w, http.StatusBadRequest, fmt.Errorf("%w: %v", constants.ErrInvalidJSONBody, err).Error())
		return
	}

	removed, err := publisher.PruneProofCatalogForRun(r.Context(), request.RunID)
	if err != nil {
		status, message := publicFeedProofPublishErrorStatus(err)
		c.responder.Error(w, status, message)
		return
	}

	catalog, err := publisher.GetProofCatalog(r.Context())
	remaining := 0
	if err == nil {
		remaining = len(catalog.Entries)
	}
	c.responder.JSON(w, http.StatusOK, models.PublicProofCatalogPruneResponse{
		Accepted:       true,
		RemovedCount:   removed,
		RemainingCount: remaining,
	})
}

// @Summary		Publish assignment run bundle
// @Description	Publishes one settled run's assignment result records, read from the gateway's accepted public mirror rows, as one gzip JSONL proof artifact (mTLS owner CLI only). Unchanged records reuse the active bundle; changed records replace it.
// @Tags			public-feed
// @Accept			json
// @Produce		json
// @Param			request	body	models.PublicRunBundleRequest	true	"Run bundle request"
// @Success		200	{object}	models.PublicRunBundleResponse
// @Failure		400	{string}	string	"Bad Request"
// @Failure		405	{string}	string	"Method Not Allowed"
// @Failure		503	{string}	string	"Public spectator unavailable"
// @Router			/api/v1/public-feed/proofs/run-bundle [post]
func (c *PublicFeedController) handlePublicFeedProofsRunBundle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		c.responder.Error(w, http.StatusMethodNotAllowed, constants.ErrMethodNotAllowed.Error())
		return
	}

	publisher, err := c.publisher()
	if err != nil {
		c.responder.Error(w, http.StatusServiceUnavailable, err.Error())
		return
	}

	c.extendPublishDeadlines(w, "handlePublicFeedProofsRunBundle")

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, constants.PublicFeedKeyRegistrationMaxBytes))
	if err != nil {
		c.responder.Error(w, http.StatusBadRequest, fmt.Errorf("%w: %v", constants.ErrInvalidJSONBody, err).Error())
		return
	}
	var request models.PublicRunBundleRequest
	if err := json.Unmarshal(body, &request); err != nil {
		c.responder.Error(w, http.StatusBadRequest, fmt.Errorf("%w: %v", constants.ErrInvalidJSONBody, err).Error())
		return
	}
	response, err := publisher.PublishRunBundle(r.Context(), request)
	if err != nil {
		status, message := publicFeedProofPublishErrorStatus(err)
		c.responder.Error(w, status, message)
		return
	}

	c.responder.JSON(w, http.StatusOK, response)
}

// extendPublishDeadlines raises the connection's HTTP read and write deadlines
// above the server's default 30s limits so large WAN proof batches, run-bundle
// uploads, and mirror flushes can finish within PublicFeedPublishRequestTimeout.
func (c *PublicFeedController) extendPublishDeadlines(w http.ResponseWriter, handler string) {
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(constants.PublicFeedPublishRequestTimeout)
	if err := rc.SetReadDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		c.logger.Warn("public-feed: failed to extend read deadline", "handler", handler, "error", err)
	}
	if err := rc.SetWriteDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		c.logger.Warn("public-feed: failed to extend write deadline", "handler", handler, "error", err)
	}
}

func publicFeedProofPublishErrorStatus(err error) (int, string) {
	switch {
	case errors.Is(err, constants.ErrPublicFeedDisabled),
		errors.Is(err, constants.ErrPublicFeedMirrorVerifying),
		errors.Is(err, constants.ErrPublicFeedMirrorFailed):
		return http.StatusServiceUnavailable, err.Error()
	case errors.Is(err, constants.ErrMissingRequiredField),
		errors.Is(err, constants.ErrPublicFeedProofNotVerified),
		errors.Is(err, constants.ErrPublicAssignmentAuditEventsMissing),
		errors.Is(err, constants.ErrPublicRunBundleEmpty),
		errors.Is(err, constants.ErrPublicFeedBatchEmpty),
		errors.Is(err, constants.ErrPublicFeedProofOversized),
		errors.Is(err, constants.ErrPublicFeedProofPathTraversal):
		return http.StatusBadRequest, err.Error()
	default:
		return http.StatusInternalServerError, err.Error()
	}
}

func publicSpectatorUnavailableError(runtime *PublicSpectatorRuntime) error {
	if runtime == nil {
		return constants.ErrPublicFeedDisabled
	}
	switch runtime.State() {
	case models.PublicMirrorStateVerifying:
		return constants.ErrPublicFeedMirrorVerifying
	case models.PublicMirrorStateFailed:
		return constants.ErrPublicFeedMirrorFailed
	default:
		return constants.ErrPublicFeedDisabled
	}
}

func (c *PublicFeedController) publisher() (*PublicPublisherService, error) {
	if c.spectator == nil {
		return nil, constants.ErrPublicFeedDisabled
	}
	runtime := c.spectator()
	if runtime == nil || !runtime.Running() {
		return nil, publicSpectatorUnavailableError(runtime)
	}
	publisher := runtime.Publisher()
	if publisher == nil {
		return nil, publicSpectatorUnavailableError(runtime)
	}
	return publisher, nil
}

func (c *PublicFeedController) mirror() (*PublicMirrorServer, error) {
	if c.spectator == nil {
		return nil, constants.ErrPublicFeedDisabled
	}
	runtime := c.spectator()
	if runtime == nil || !runtime.Running() {
		return nil, publicSpectatorUnavailableError(runtime)
	}
	mirror := runtime.Mirror()
	if mirror == nil {
		return nil, publicSpectatorUnavailableError(runtime)
	}
	return mirror, nil
}

func publicFeedExportBatchErrorStatus(err error) (int, string) {
	switch {
	case errors.Is(err, constants.ErrPublicFeedDisabled),
		errors.Is(err, constants.ErrPublicFeedMirrorVerifying),
		errors.Is(err, constants.ErrPublicFeedMirrorFailed):
		return http.StatusServiceUnavailable, err.Error()
	case errors.Is(err, constants.ErrPublicFeedBatchEmpty),
		errors.Is(err, constants.ErrPublicFeedBatchOversized),
		errors.Is(err, constants.ErrPublicFeedSequenceOutOfOrder),
		errors.Is(err, constants.ErrPublicFeedRecordHashMismatch),
		errors.Is(err, constants.ErrPublicFeedRecordTypeInvalid),
		errors.Is(err, constants.ErrPublicFeedRecordSchemaInvalid):
		return http.StatusBadRequest, err.Error()
	default:
		return http.StatusInternalServerError, err.Error()
	}
}

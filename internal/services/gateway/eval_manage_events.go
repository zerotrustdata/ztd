// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/logging"
)

// EvaluationsChangePublisher pushes ztd.v1.platform.evaluations.changed to a
// user's web sessions when a managed eval task or the progress of one of their
// campaigns changes, so the console re-reads on the event instead of polling.
//
// The event is an invalidation, not a record: it names what changed and
// carries no results. A failed push is logged and never fails the work that
// caused it, and the event is ephemeral, so a console that missed one
// reconciles by re-reading when its stream reconnects.
type EvaluationsChangePublisher struct {
	docStore  *DocumentStoreService
	userSvc   *UserService
	publisher *SSEEventPublisher
	logger    *slog.Logger
}

// NewEvaluationsChangePublisher creates a publisher that resolves web sessions
// from docStore and the platform owner from userSvc.
func NewEvaluationsChangePublisher(docStore *DocumentStoreService, userSvc *UserService, publisher *SSEEventPublisher, logger *slog.Logger) *EvaluationsChangePublisher {
	return &EvaluationsChangePublisher{docStore: docStore, userSvc: userSvc, publisher: publisher, logger: logger}
}

// TaskChanged announces that a managed eval task started, wrote output,
// finished, or was removed. Only the platform owner manages eval tasks, so the
// event goes to the owner's web sessions.
func (p *EvaluationsChangePublisher) TaskChanged(ctx context.Context, taskID string) {
	payload := models.EvaluationsChangedPayload{Subject: models.EvaluationsChangedTasks, TaskID: taskID}
	ownerID, err := p.userSvc.FirstUserID(ctx)
	if err != nil {
		p.logger.Warn("evaluations changed event not delivered: resolve owner", "subject", payload.Subject, "error_kind", logging.ErrorKind(err))
		return
	}
	p.announce(ctx, ownerID, payload)
}

// CampaignProgressed announces that an assignment of userID's campaign started
// or reached a terminal result.
func (p *EvaluationsChangePublisher) CampaignProgressed(ctx context.Context, userID, campaignID string) {
	p.announce(ctx, userID, models.EvaluationsChangedPayload{Subject: models.EvaluationsChangedRuns, CampaignID: campaignID})
}

func (p *EvaluationsChangePublisher) announce(ctx context.Context, userID string, payload models.EvaluationsChangedPayload) {
	if userID == "" {
		return
	}
	if err := p.publish(ctx, userID, payload); err != nil {
		p.logger.Warn("evaluations changed event not delivered", "subject", payload.Subject, "user_id", userID, "error_kind", logging.ErrorKind(err))
	}
}

// publish emits the event to every unexpired web session of userID. Sessions
// are delivered independently; the returned error joins every failure.
func (p *EvaluationsChangePublisher) publish(ctx context.Context, userID string, payload models.EvaluationsChangedPayload) error {
	webSessionIDs, err := ownerWebSessionIDs(ctx, p.docStore, userID)
	if err != nil {
		return fmt.Errorf("resolve web sessions of %s: %w", userID, err)
	}
	payload.Timestamp = time.Now().UTC()
	var errs []error
	for _, webSessionID := range webSessionIDs {
		route := SSERoute{UserID: userID, WebSessionID: webSessionID}
		if err := p.publisher.PublishEphemeral(route, string(constants.EventPlatformEvaluationsChanged), payload); err != nil {
			errs = append(errs, fmt.Errorf("web session %s: %w", webSessionID, err))
		}
	}
	return errors.Join(errs...)
}

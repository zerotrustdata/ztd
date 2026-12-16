//go:build integration

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestEvaluationsChanged_ReachesOnlyTheRightWebSessions(t *testing.T) {
	store := newDocumentStoreService(t)
	logger := testutil.NewTestLogger()
	ws := NewGatewayWebSocketHandler(logger)
	users := NewUserService(store, logger)
	publisher := NewEvaluationsChangePublisher(store, users, NewSSEEventPublisher(nil, ws), logger)

	owner, err := users.CreateUser(t.Context())
	require.NoError(t, err)
	member, err := users.CreateUser(t.Context())
	require.NoError(t, err)
	putWebSession(t, store, "web-owner", owner.ID, time.Hour)
	putWebSession(t, store, "web-expired", owner.ID, -time.Minute)
	putWebSession(t, store, "web-member", member.ID, time.Hour)
	ownerTap := tapWebSession(t, ws, "web-owner")
	expiredTap := tapWebSession(t, ws, "web-expired")
	memberTap := tapWebSession(t, ws, "web-member")

	publisher.TaskChanged(t.Context(), "eval-1")
	publisher.CampaignProgressed(t.Context(), member.ID, "campaign-1")

	received := func(tap *liveTap) []models.EvaluationsChangedPayload {
		payloads := ephemeralPayloads[models.EvaluationsChangedPayload](t, tap, constants.EventPlatformEvaluationsChanged)
		for i := range payloads {
			assert.False(t, payloads[i].Timestamp.IsZero())
			payloads[i].Timestamp = time.Time{}
		}
		return payloads
	}
	assert.Equal(t, []models.EvaluationsChangedPayload{{Subject: models.EvaluationsChangedTasks, TaskID: "eval-1"}}, received(ownerTap))
	assert.Equal(t, []models.EvaluationsChangedPayload{{Subject: models.EvaluationsChangedRuns, CampaignID: "campaign-1"}}, received(memberTap))
	assert.Empty(t, received(expiredTap))
}

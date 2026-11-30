// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package pubsub

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	pubsubtest "github.com/zerotrustdata/ztd/internal/services/pubsub/pubsubtest"
	"github.com/zerotrustdata/ztd/internal/services/scrubbing"
	storage "github.com/zerotrustdata/ztd/internal/services/storage"
	"github.com/zerotrustdata/ztd/internal/services/storage/storagetest"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestLlamaCppMaintenanceService_ConstructorRejectsMissingCollaborators(t *testing.T) {
	cfg := testutil.NewTestConfig(t)
	logger := testutil.NewTestLogger()
	client := pubsubtest.NewMockOperatorPubSubClient()
	scrubber := newEgressScrubber(t, true)
	eventsStore := storagetest.NewTestEventsStore(t)

	tests := []struct {
		name        string
		cfg         *config.Config
		client      PubSubClient
		scrubber    *scrubbing.ScrubbingService
		eventsStore *storage.LocalFirstEventsStore
		source      ModelStageSource
		wantErr     error
	}{
		{name: "nil config", client: client, scrubber: scrubber, eventsStore: eventsStore, wantErr: constants.ErrMissingRequiredField},
		{name: "nil results publisher", cfg: cfg, scrubber: scrubber, eventsStore: eventsStore, wantErr: constants.ErrMissingRequiredField},
		{name: "nil scrubber", cfg: cfg, client: client, eventsStore: eventsStore, wantErr: constants.ErrEgressScrubberUnavailable},
		{name: "disabled scrubber", cfg: cfg, client: client, scrubber: newEgressScrubber(t, false), eventsStore: eventsStore, wantErr: constants.ErrEgressScrubberUnavailable},
		{name: "nil local-first events store", cfg: cfg, client: client, scrubber: scrubber, wantErr: constants.ErrLocalFirstEventsStoreRequired},
		{name: "plain-http stage origin", cfg: cfg, client: client, scrubber: scrubber, eventsStore: eventsStore, source: ModelStageSource{Origin: "http://127.0.0.1:1"}, wantErr: constants.ErrModelStageInsecureRedirect},
	}
	for _, tt := range tests {
		t.Run("rejects "+tt.name, func(t *testing.T) {
			svc, err := NewLlamaCppMaintenanceService(tt.cfg, logger, tt.client, tt.scrubber, tt.eventsStore, nil, nil, tt.source)
			require.ErrorIs(t, err, tt.wantErr)
			assert.Nil(t, svc)
		})
	}

	t.Run("accepts every collaborator without a managed runtime", func(t *testing.T) {
		svc, err := NewLlamaCppMaintenanceService(cfg, logger, client, scrubber, eventsStore, nil, nil, ModelStageSource{})
		require.NoError(t, err)
		assert.NotNil(t, svc)
	})
}

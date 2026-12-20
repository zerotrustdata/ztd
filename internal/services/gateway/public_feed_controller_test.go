// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/response"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

type testPublicFeedProjection struct {
	SchemaVersion string `json:"schema_version"`
	Kind          string `json:"kind"`
	DatasetID     string `json:"dataset_id"`
	QualityState  string `json:"quality_state"`
	ObservedAt    string `json:"observed_at"`
}

func testPublicFeedProjectionBytes(t *testing.T) []byte {
	t.Helper()
	body, err := json.Marshal(testPublicFeedProjection{
		SchemaVersion: "1.3.0",
		Kind:          "catalog_snapshot",
		DatasetID:     "test-dataset",
		QualityState:  "live_in_progress",
		ObservedAt:    "2026-09-21T00:00:00Z",
	})
	require.NoError(t, err)
	return body
}

func TestPublicFeedControllerHandlePublicFeedBatches_RejectsWhenSpectatorUnavailable(t *testing.T) {
	logger := testutil.NewTestLogger()
	controller := newPublicFeedController(PublicFeedControllerDeps{
		Logger:    logger,
		Responder: response.NewWriter(logger),
		Spectator: func() *PublicSpectatorRuntime { return nil },
	})

	req := httptest.NewRequest(http.MethodPost, constants.APIPaths.PublicFeedBatches, bytes.NewReader([]byte("[]")))
	rr := httptest.NewRecorder()
	controller.handlePublicFeedBatches(rr, req)

	assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
}

func TestPublicFeedControllerHandlePublicFeedBatches_RejectsNonPost(t *testing.T) {
	logger := testutil.NewTestLogger()
	controller := newPublicFeedController(PublicFeedControllerDeps{
		Logger:    logger,
		Responder: response.NewWriter(logger),
		Spectator: func() *PublicSpectatorRuntime { return nil },
	})

	req := httptest.NewRequest(http.MethodGet, constants.APIPaths.PublicFeedBatches, nil)
	rr := httptest.NewRecorder()
	controller.handlePublicFeedBatches(rr, req)

	assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
}

func TestPublicFeedControllerHandlePublicFeedBootstrap_RejectsUnavailableAndNonGet(t *testing.T) {
	logger := testutil.NewTestLogger()
	controller := newPublicFeedController(PublicFeedControllerDeps{
		Logger:    logger,
		Responder: response.NewWriter(logger),
		Spectator: func() *PublicSpectatorRuntime { return nil },
	})

	postReq := httptest.NewRequest(http.MethodPost, constants.APIPaths.PublicFeedBootstrap, nil)
	postRR := httptest.NewRecorder()
	controller.handlePublicFeedBootstrap(postRR, postReq)
	assert.Equal(t, http.StatusMethodNotAllowed, postRR.Code)

	getReq := httptest.NewRequest(http.MethodGet, constants.APIPaths.PublicFeedBootstrap, nil)
	getRR := httptest.NewRecorder()
	controller.handlePublicFeedBootstrap(getRR, getReq)
	assert.Equal(t, http.StatusServiceUnavailable, getRR.Code)
}

func TestAssignOrValidateBatchSequences(t *testing.T) {
	t.Parallel()

	// All-zero sequences are assigned contiguously from nextSequence.
	auto := []models.PublicFeedRecord{{Sequence: 0}, {Sequence: 0}, {Sequence: 0}}
	require.NoError(t, assignOrValidateBatchSequences(auto, 42))
	assert.Equal(t, int64(42), auto[0].Sequence)
	assert.Equal(t, int64(43), auto[1].Sequence)
	assert.Equal(t, int64(44), auto[2].Sequence)

	// Explicit matching sequences pass unchanged.
	explicit := []models.PublicFeedRecord{{Sequence: 10}, {Sequence: 11}}
	require.NoError(t, assignOrValidateBatchSequences(explicit, 10))
	assert.Equal(t, int64(10), explicit[0].Sequence)
	assert.Equal(t, int64(11), explicit[1].Sequence)

	// Mixed zero/explicit, negative, and out-of-order sequences fail closed.
	for _, bad := range [][]models.PublicFeedRecord{
		{{Sequence: 0}, {Sequence: 43}},
		{{Sequence: 10}, {Sequence: 0}},
		{{Sequence: -1}},
		{{Sequence: 9}, {Sequence: 10}},
		{{Sequence: 10}, {Sequence: 12}},
	} {
		require.ErrorIs(t, assignOrValidateBatchSequences(bad, 10), constants.ErrPublicFeedSequenceOutOfOrder)
	}
}

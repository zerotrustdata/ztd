// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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

func TestPublicFeedControllerHandlePublicFeedBatches_AcceptsBatch(t *testing.T) {
	fileSvc := newProducerFileSvc(t)
	logger := testutil.NewTestLogger()
	ks := newTestKeystore(t, fileSvc, logger)
	runtime, err := NewPublicSpectatorRuntime(PublicSpectatorConfig{
		Enabled:              true,
		PrivateListenAddress: "127.0.0.1:0",
		PublicListenAddress:  "127.0.0.1:0",
		SourceID:             "test-source",
	}, fileSvc, ks, logger)
	require.NoError(t, err)
	require.NoError(t, runtime.Start(t.Context()))

	controller := newPublicFeedController(PublicFeedControllerDeps{
		Logger:    logger,
		Responder: response.NewWriter(logger),
		Spectator: func() *PublicSpectatorRuntime { return runtime },
	})

	recordBytes := testPublicFeedProjectionBytes(t)
	recordHash := sha256.Sum256(recordBytes)
	record := models.PublicFeedRecord{
		Sequence:    1,
		RecordType:  models.PublicFeedRecordTypeProjection,
		RecordHash:  hex.EncodeToString(recordHash[:]),
		RecordBytes: string(recordBytes),
	}
	body, err := json.Marshal([]models.PublicFeedRecord{record})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, constants.APIPaths.PublicFeedBatches, bytes.NewReader(body))
	rr := httptest.NewRecorder()
	controller.handlePublicFeedBatches(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	var resp models.PublicFeedExportBatchResponse
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &resp))
	assert.Equal(t, int64(1), resp.HighWaterSequence)
	assert.NotEmpty(t, resp.FeedChainHash)

	require.NoError(t, runtime.Stop(t.Context()))
}

func TestPublicFeedControllerHandlePublicFeedBatches_RejectsUnknownEventKind(t *testing.T) {
	fileSvc := newProducerFileSvc(t)
	logger := testutil.NewTestLogger()
	ks := newTestKeystore(t, fileSvc, logger)
	runtime, err := NewPublicSpectatorRuntime(PublicSpectatorConfig{
		Enabled:              true,
		PrivateListenAddress: "127.0.0.1:0",
		PublicListenAddress:  "127.0.0.1:0",
		SourceID:             "test-source",
	}, fileSvc, ks, logger)
	require.NoError(t, err)
	require.NoError(t, runtime.Start(t.Context()))

	recordBytes := []byte(`{"kind":"heartbeat"}`)
	recordHash := sha256.Sum256(recordBytes)
	body, err := json.Marshal([]models.PublicFeedRecord{{
		Sequence:    1,
		RecordType:  models.PublicFeedRecordTypeEvent,
		RecordHash:  hex.EncodeToString(recordHash[:]),
		RecordBytes: string(recordBytes),
	}})
	require.NoError(t, err)

	controller := newPublicFeedController(PublicFeedControllerDeps{
		Logger:    testutil.NewTestLogger(),
		Responder: response.NewWriter(testutil.NewTestLogger()),
		Spectator: func() *PublicSpectatorRuntime { return runtime },
	})
	req := httptest.NewRequest(http.MethodPost, constants.APIPaths.PublicFeedBatches, bytes.NewReader(body))
	rr := httptest.NewRecorder()
	controller.handlePublicFeedBatches(rr, req)

	assert.Equal(t, http.StatusBadRequest, rr.Code)
	require.NoError(t, runtime.Stop(t.Context()))
}

func TestPublicFeedControllerHandlePublicFeedSnapshot_ReturnsHighWater(t *testing.T) {
	fileSvc := newProducerFileSvc(t)
	logger := testutil.NewTestLogger()
	ks := newTestKeystore(t, fileSvc, logger)
	runtime, err := NewPublicSpectatorRuntime(PublicSpectatorConfig{
		Enabled:              true,
		PrivateListenAddress: "127.0.0.1:0",
		PublicListenAddress:  "127.0.0.1:0",
		SourceID:             "test-source",
	}, fileSvc, ks, logger)
	require.NoError(t, err)
	require.NoError(t, runtime.Start(t.Context()))

	controller := newPublicFeedController(PublicFeedControllerDeps{
		Logger:    logger,
		Responder: response.NewWriter(logger),
		Spectator: func() *PublicSpectatorRuntime { return runtime },
	})

	recordBytes := testPublicFeedProjectionBytes(t)
	recordHash := sha256.Sum256(recordBytes)
	record := models.PublicFeedRecord{
		Sequence:    1,
		RecordType:  models.PublicFeedRecordTypeProjection,
		RecordHash:  hex.EncodeToString(recordHash[:]),
		RecordBytes: string(recordBytes),
	}
	body, err := json.Marshal([]models.PublicFeedRecord{record})
	require.NoError(t, err)

	postReq := httptest.NewRequest(http.MethodPost, constants.APIPaths.PublicFeedBatches, bytes.NewReader(body))
	postRR := httptest.NewRecorder()
	controller.handlePublicFeedBatches(postRR, postReq)
	require.Equal(t, http.StatusOK, postRR.Code)

	getReq := httptest.NewRequest(http.MethodGet, constants.APIPaths.PublicFeedSnapshot, nil)
	getRR := httptest.NewRecorder()
	controller.handlePublicFeedSnapshot(getRR, getReq)
	require.Equal(t, http.StatusOK, getRR.Code)

	var snapshot models.PublicFeedSnapshot
	require.NoError(t, json.Unmarshal(getRR.Body.Bytes(), &snapshot))
	assert.Equal(t, int64(1), snapshot.HighWaterSequence)
	assert.NotEmpty(t, snapshot.FeedChainHash)

	require.NoError(t, runtime.Stop(t.Context()))
}

func TestPublicFeedControllerHandlePublicFeedSnapshot_DatasetLookup(t *testing.T) {
	fileSvc := newProducerFileSvc(t)
	logger := testutil.NewTestLogger()
	ks := newTestKeystore(t, fileSvc, logger)
	runtime, err := NewPublicSpectatorRuntime(PublicSpectatorConfig{
		Enabled:              true,
		PrivateListenAddress: "127.0.0.1:0",
		PublicListenAddress:  "127.0.0.1:0",
		SourceID:             "test-source",
	}, fileSvc, ks, logger)
	require.NoError(t, err)
	require.NoError(t, runtime.Start(t.Context()))
	t.Cleanup(func() { _ = runtime.Stop(t.Context()) })

	controller := newPublicFeedController(PublicFeedControllerDeps{
		Logger:    logger,
		Responder: response.NewWriter(logger),
		Spectator: func() *PublicSpectatorRuntime { return runtime },
	})

	recordBytes := testPublicFeedProjectionBytes(t)
	recordHash := sha256.Sum256(recordBytes)
	body, err := json.Marshal([]models.PublicFeedRecord{{
		Sequence:    1,
		RecordType:  models.PublicFeedRecordTypeProjection,
		RecordHash:  hex.EncodeToString(recordHash[:]),
		RecordBytes: string(recordBytes),
	}})
	require.NoError(t, err)

	postReq := httptest.NewRequest(http.MethodPost, constants.APIPaths.PublicFeedBatches, bytes.NewReader(body))
	postRR := httptest.NewRecorder()
	controller.handlePublicFeedBatches(postRR, postReq)
	require.Equal(t, http.StatusOK, postRR.Code)

	presentReq := httptest.NewRequest(http.MethodGet, constants.APIPaths.PublicFeedSnapshot+"?dataset=test-dataset", nil)
	presentRR := httptest.NewRecorder()
	controller.handlePublicFeedSnapshot(presentRR, presentReq)
	require.Equal(t, http.StatusOK, presentRR.Code)
	var snapshot models.PublicFeedSnapshot
	require.NoError(t, json.Unmarshal(presentRR.Body.Bytes(), &snapshot))
	assert.Equal(t, "test-dataset", snapshot.DatasetID)
	assert.Equal(t, int64(1), snapshot.HighWaterSequence)

	absentReq := httptest.NewRequest(http.MethodGet, constants.APIPaths.PublicFeedSnapshot+"?dataset=missing-dataset", nil)
	absentRR := httptest.NewRecorder()
	controller.handlePublicFeedSnapshot(absentRR, absentReq)
	assert.Equal(t, http.StatusNotFound, absentRR.Code)

	bootReq := httptest.NewRequest(http.MethodGet, constants.APIPaths.PublicFeedBootstrap, nil)
	bootRR := httptest.NewRecorder()
	controller.handlePublicFeedBootstrap(bootRR, bootReq)
	require.Equal(t, http.StatusOK, bootRR.Code)
	var bootstrap models.PublicFeedBootstrap
	require.NoError(t, json.Unmarshal(bootRR.Body.Bytes(), &bootstrap))
	assert.Equal(t, int64(1), bootstrap.Snapshot.HighWaterSequence)
	assert.Equal(t, "test-source", bootstrap.Snapshot.SourceID)
}

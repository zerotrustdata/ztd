// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

// refusingAfterFirstBatchExporter accepts its first batch and, while refuse
// is set, refuses every later one.
type refusingAfterFirstBatchExporter struct {
	batchRecordingCampaignFeedExporter
	refuse bool
}

func (e *refusingAfterFirstBatchExporter) ExportBatch(ctx context.Context, records []CampaignPublicFeedRecord) error {
	if e.refuse && len(e.batches) > 0 {
		return constants.ErrGatewayUnhealthy
	}
	return e.batchRecordingCampaignFeedExporter.ExportBatch(ctx, records)
}

// quoteDenseFeedRequests returns count requests whose bodies each hold
// quoteCount escaped quotes, so the batch request body is about twice their
// raw size.
func quoteDenseFeedRequests(t *testing.T, runID string, count, quoteCount int) []campaignFeedPublishRequest {
	t.Helper()
	padding := strings.Repeat(`"`, quoteCount)
	requests := make([]campaignFeedPublishRequest, count)
	for index := range requests {
		body, err := json.Marshal(map[string]string{"padding": padding})
		require.NoError(t, err)
		requests[index] = campaignFeedPublishRequest{
			IdempotencyKey: fmt.Sprintf("%s:record-%03d", runID, index),
			RecordType:     models.PublicFeedRecordTypeProjection,
			Body:           body,
		}
	}
	return requests
}

// batchRequestBodyBytes is the size of the JSON array of wire records that the
// Gateway batch endpoint reads for one batch.
func batchRequestBodyBytes(t *testing.T, batch []CampaignPublicFeedRecord) int {
	t.Helper()
	wire := make([]models.PublicFeedRecord, len(batch))
	for index, record := range batch {
		wire[index] = models.PublicFeedRecord{Sequence: record.Sequence, RecordType: record.RecordType, RecordHash: record.RecordHash, RecordBytes: record.RecordBytes}
	}
	body, err := json.Marshal(wire)
	require.NoError(t, err)
	return len(body)
}

// Each accepted batch is recorded before the next is sent, so a retry after a
// refused batch resends only the records the feed does not hold. Batches are
// bounded by their encoded request body, not the raw record bytes.
func TestExportFeedRecords_RecordsEachAcceptedBatchBeforeTheNext(t *testing.T) {
	ctx := context.Background()
	const runID = "run-batching"
	// 60 records of ~40 KB raw is ~2.4 MB, under the 4 MiB bound; their
	// encoded request body is ~4.8 MB, so they need two batches.
	requests := quoteDenseFeedRequests(t, runID, 60, 20_000)
	exporter := &refusingAfterFirstBatchExporter{refuse: true}
	state := NewMemoryCampaignPublicationStateStore()
	coordinator := NewCampaignPublicationCoordinator(nil, newCampaignRuntimeFileService(t), state, exporter)

	_, err := coordinator.exportFeedRecords(ctx, runID, requests)
	require.ErrorIs(t, err, constants.ErrGatewayUnhealthy)
	require.Len(t, exporter.batches, 1, "the first batch is accepted before the refusal")
	firstBatch := len(exporter.batches[0])
	require.Less(t, firstBatch, len(requests))

	saved, err := state.Load(ctx, runID)
	require.NoError(t, err)
	assert.Len(t, saved.PublishedIdempotency, firstBatch, "the accepted batch is recorded")
	assert.Equal(t, exporter.batches[0][firstBatch-1].Sequence, saved.LastPublishedSequence)

	exporter.refuse = false
	published, err := coordinator.exportFeedRecords(ctx, runID, requests)
	require.NoError(t, err)
	assert.Equal(t, len(requests)-firstBatch, published, "the retry sends only the unrecorded records")

	total := 0
	for _, batch := range exporter.batches {
		assert.LessOrEqual(t, batchRequestBodyBytes(t, batch), constants.PublicFeedBatchMaxBytes)
		total += len(batch)
	}
	assert.Equal(t, len(requests), total, "no record is exported twice")
	saved, err = state.Load(ctx, runID)
	require.NoError(t, err)
	assert.Len(t, saved.PublishedIdempotency, len(requests))
}

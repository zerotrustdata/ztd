// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

func campaignMirrorDatasetID(runID string) string {
	return constants.PublicLiveDatasetPrefix + runID
}

func mirrorProjectionMatchesCampaignRun(item models.PublicFeedObject, runID string) bool {
	if runID == "" {
		return false
	}
	datasetID := campaignMirrorDatasetID(runID)
	if id, ok := item.StringField("dataset_id"); ok && id == datasetID {
		return true
	}
	if id, ok := item.StringField("run_id"); ok && id == runID {
		return true
	}
	if key, ok := item.StringField("idempotency_key"); ok && strings.HasPrefix(key, runID+":") {
		return true
	}
	if recordBytes, ok := item["record"]; ok {
		var record models.PublicFeedObject
		if err := json.Unmarshal(recordBytes, &record); err == nil {
			if id, ok := record.StringField("run_id"); ok && id == runID {
				return true
			}
			if id, ok := record.StringField("dataset_id"); ok && id == datasetID {
				return true
			}
		}
	}
	return false
}

type publicMirrorWithdrawnNested struct {
	DatasetID string `json:"dataset_id"`
	RunID     string `json:"run_id"`
}

type publicMirrorWithdrawnEnvelope struct {
	DatasetID      string                       `json:"dataset_id"`
	RunID          string                       `json:"run_id"`
	IdempotencyKey string                       `json:"idempotency_key"`
	Record         *publicMirrorWithdrawnNested `json:"record"`
}

func mirrorIdempotencyKeyWithdrawn(withdrawn map[string]bool, key string) bool {
	if key == "" || len(withdrawn) == 0 {
		return false
	}
	if runID, _, ok := strings.Cut(key, ":"); ok && withdrawn[campaignMirrorDatasetID(runID)] {
		return true
	}
	for withdrawnDatasetID := range withdrawn {
		if !strings.HasPrefix(withdrawnDatasetID, constants.PublicLiveDatasetPrefix) {
			continue
		}
		runID := strings.TrimPrefix(withdrawnDatasetID, constants.PublicLiveDatasetPrefix)
		if runID != "" && strings.HasPrefix(key, runID+":") {
			return true
		}
	}
	return false
}

func mirrorProjectionWithdrawn(withdrawn map[string]bool, item models.PublicFeedObject) bool {
	if len(withdrawn) == 0 {
		return false
	}
	if datasetID, ok := item.StringField("dataset_id"); ok && withdrawn[datasetID] {
		return true
	}
	if runID, ok := item.StringField("run_id"); ok && withdrawn[campaignMirrorDatasetID(runID)] {
		return true
	}
	if key, ok := item.StringField("idempotency_key"); ok && mirrorIdempotencyKeyWithdrawn(withdrawn, key) {
		return true
	}
	if recordBytes, ok := item["record"]; ok {
		var nested publicMirrorWithdrawnNested
		if err := json.Unmarshal(recordBytes, &nested); err == nil {
			if nested.DatasetID != "" && withdrawn[nested.DatasetID] {
				return true
			}
			if nested.RunID != "" && withdrawn[campaignMirrorDatasetID(nested.RunID)] {
				return true
			}
		}
	}
	return false
}

// mirrorWithdrawalDigest is the SHA-256 over the source's sorted withdrawn
// dataset IDs, or the zero hash when nothing is withdrawn.
func mirrorWithdrawalDigest(withdrawn map[string]bool) string {
	if len(withdrawn) == 0 {
		return constants.PublicFeedZeroHashHex
	}
	ids := make([]string, 0, len(withdrawn))
	for id, isWithdrawn := range withdrawn {
		if isWithdrawn {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return constants.PublicFeedZeroHashHex
	}
	sort.Strings(ids)
	sum := sha256.Sum256([]byte(strings.Join(ids, "\n")))
	return hex.EncodeToString(sum[:])
}

func mirrorRecordWithdrawn(withdrawn map[string]bool, record models.PublicFeedRecord) bool {
	if len(withdrawn) == 0 {
		return false
	}
	var env publicMirrorWithdrawnEnvelope
	if err := json.Unmarshal([]byte(record.RecordBytes), &env); err != nil {
		return false
	}
	if env.DatasetID != "" && withdrawn[env.DatasetID] {
		return true
	}
	if env.RunID != "" && withdrawn[campaignMirrorDatasetID(env.RunID)] {
		return true
	}
	if env.Record != nil {
		if env.Record.DatasetID != "" && withdrawn[env.Record.DatasetID] {
			return true
		}
		if env.Record.RunID != "" && withdrawn[campaignMirrorDatasetID(env.Record.RunID)] {
			return true
		}
	}
	return mirrorIdempotencyKeyWithdrawn(withdrawn, env.IdempotencyKey)
}

// WithdrawCampaignDataset hides one live campaign dataset from anonymous mirror
// reads without mutating the signed batch chain.
func (m *PublicMirrorServer) WithdrawCampaignDataset(ctx context.Context, runID string) error {
	if m == nil || runID == "" {
		return fmt.Errorf("public mirror: withdraw campaign dataset: %w", constants.ErrMissingRequiredField)
	}
	datasetID := campaignMirrorDatasetID(runID)
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.mu.RLock()
	sourceID := m.activeSourceIDLocked()
	m.mu.RUnlock()
	if sourceID == "" {
		return nil
	}
	next := m.currentSourceSummary(sourceID)
	if next.WithdrawnDatasetIDs[datasetID] {
		return nil
	}
	withdrawn := make(map[string]bool, len(next.WithdrawnDatasetIDs)+1)
	for id, isWithdrawn := range next.WithdrawnDatasetIDs {
		withdrawn[id] = isWithdrawn
	}
	withdrawn[datasetID] = true
	next.WithdrawnDatasetIDs = withdrawn
	if err := m.store.withdrawDataset(ctx, next, datasetID); err != nil {
		return fmt.Errorf("public mirror: withdraw campaign dataset %s: %w", runID, err)
	}
	m.mu.Lock()
	m.sources[sourceID] = &next
	m.mu.Unlock()
	m.withdrawDatasetFromReadModels(sourceID, datasetID, next.WithdrawnDatasetIDs, next.HighWaterSequence)
	m.requestSnapshotResync(sourceID)
	return nil
}

// CampaignDatasetWithdrawn reports whether one live campaign dataset is hidden
// from anonymous mirror reads.
func (m *PublicMirrorServer) CampaignDatasetWithdrawn(runID string) bool {
	if m == nil || runID == "" {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	summary := m.sources[m.activeSourceIDLocked()]
	if summary == nil {
		return false
	}
	return summary.WithdrawnDatasetIDs[campaignMirrorDatasetID(runID)]
}

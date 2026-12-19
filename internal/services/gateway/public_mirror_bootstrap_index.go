// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

// publicMirrorIndexedRecord holds one non-result current snapshot row pre-parsed
// for bootstrap assembly and active-run queries. Its object map is immutable once
// stored, so concurrent JSON encoders may read copied references after releasing
// writeMu.
type publicMirrorIndexedRecord struct {
	sequence    int64
	key         string
	identity    publicSnapshotIdentity
	event       bool
	object      models.PublicFeedObject
	evalSummary *publicEvaluationSummaryRow
}

// publicMirrorIndexedTaskCandidate holds only the compact fields that
// buildPublicTaskIndex needs from a PublicAssignmentResultProjection row,
// avoiding retaining or re-decompressing multi-hundred-megabyte result payloads.
type publicMirrorIndexedTaskCandidate struct {
	sequence    int64
	key         string
	identity    publicSnapshotIdentity
	taskID      string
	completedAt time.Time
	result      models.PublicTaskResult
	parseErr    error
}

// publicMirrorSnapshotIndex mirrors a source's current snapshot_records table
// in compact pre-parsed form so bootstrap and pointer composition never scan
// or decompress assignment result blobs from SQLite on hot read paths.
// All mutations and lookups are guarded by PublicMirrorServer.writeMu.
type publicMirrorSnapshotIndex struct {
	sequence       int64
	feedEpoch      uint64
	nonResults     map[string]publicMirrorIndexedRecord
	taskCandidates map[string]publicMirrorIndexedTaskCandidate
}

func newPublicMirrorSnapshotIndex(sequence int64, feedEpoch uint64) *publicMirrorSnapshotIndex {
	return &publicMirrorSnapshotIndex{
		sequence:       sequence,
		feedEpoch:      feedEpoch,
		nonResults:     make(map[string]publicMirrorIndexedRecord),
		taskCandidates: make(map[string]publicMirrorIndexedTaskCandidate),
	}
}

func parseIndexedTaskCandidate(key string, identity publicSnapshotIdentity, record models.PublicFeedRecord) publicMirrorIndexedTaskCandidate {
	candidate := publicMirrorIndexedTaskCandidate{
		sequence: record.Sequence,
		key:      key,
		identity: identity,
	}
	var envelope publicAssignmentResultEnvelope
	if err := json.Unmarshal([]byte(record.RecordBytes), &envelope); err != nil {
		candidate.parseErr = fmt.Errorf("mirror task index: decode assignment result %d: %w", record.Sequence, err)
		return candidate
	}
	wire := envelope.Record
	taskID, _, _ := strings.Cut(wire.ScenarioID, "@")
	if taskID == "" {
		candidate.parseErr = fmt.Errorf("mirror task index: assignment result %d scenario_id: %w", record.Sequence, constants.ErrMissingRequiredField)
		return candidate
	}
	completedAt, err := time.Parse(time.RFC3339Nano, wire.CompletedAt)
	if err != nil {
		candidate.parseErr = fmt.Errorf("mirror task index: assignment result %d completed_at: %w", record.Sequence, err)
		return candidate
	}
	candidate.taskID = taskID
	candidate.completedAt = completedAt
	candidate.result = models.PublicTaskResult{
		RunID:              wire.RunID,
		AssignmentID:       wire.AssignmentID,
		LifecycleStatus:    wire.LifecycleStatus,
		SummaryStatus:      wire.SummaryStatus,
		VerificationStatus: wire.VerificationStatus,
		CompletedAt:        wire.CompletedAt,
	}
	return candidate
}

func (idx *publicMirrorSnapshotIndex) applyRecord(record models.PublicFeedRecord) error {
	key, identity, event, err := parseSnapshotRecordIdentity(record)
	if err != nil {
		return fmt.Errorf("mirror: decode snapshot record: %w", err)
	}
	if key == "" {
		return nil
	}
	if resultKey := snapshotResultCompanionKey(identity); resultKey != "" {
		if _, exists := idx.taskCandidates[resultKey]; exists {
			return nil
		}
	}
	if lifecycleKey := snapshotLifecycleCompanionKey(identity); lifecycleKey != "" {
		delete(idx.nonResults, lifecycleKey)
	}
	if identity.Kind == publicSnapshotAssignmentResultKind {
		delete(idx.nonResults, key)
		idx.taskCandidates[key] = parseIndexedTaskCandidate(key, identity, record)
		return nil
	}
	var item models.PublicFeedObject
	if err := json.Unmarshal([]byte(record.RecordBytes), &item); err != nil {
		return fmt.Errorf("mirror: decode snapshot record: %w", err)
	}
	item.SetInt64Field("sequence", record.Sequence)
	var evalSummary *publicEvaluationSummaryRow
	if !event && identity.Kind == constants.ExplorerKindEvaluationSummary {
		var row publicEvaluationSummaryRow
		if err := json.Unmarshal([]byte(record.RecordBytes), &row); err != nil {
			return fmt.Errorf("mirror: decode evaluation summary %d: %w", record.Sequence, err)
		}
		if row.Kind == constants.ExplorerKindEvaluationSummary {
			evalSummary = &row
		}
	}
	delete(idx.taskCandidates, key)
	idx.nonResults[key] = publicMirrorIndexedRecord{
		sequence:    record.Sequence,
		key:         key,
		identity:    identity,
		event:       event,
		object:      item,
		evalSummary: evalSummary,
	}
	return nil
}

func (idx *publicMirrorSnapshotIndex) pruneEvents() {
	type eventEntry struct {
		key      string
		sequence int64
	}
	var events []eventEntry
	for k, rec := range idx.nonResults {
		if rec.event {
			events = append(events, eventEntry{key: k, sequence: rec.sequence})
		}
	}
	if len(events) <= constants.PublicFeedEventRetentionMaxRecords {
		return
	}
	sort.Slice(events, func(i, j int) bool {
		return events[i].sequence > events[j].sequence
	})
	for _, expired := range events[constants.PublicFeedEventRetentionMaxRecords:] {
		delete(idx.nonResults, expired.key)
	}
}

func (idx *publicMirrorSnapshotIndex) applyRecords(records []models.PublicFeedRecord, withdrawn map[string]bool) error {
	for _, record := range records {
		if mirrorRecordWithdrawn(withdrawn, record) {
			continue
		}
		if err := idx.applyRecord(record); err != nil {
			return err
		}
	}
	idx.pruneEvents()
	return nil
}

// snapshotInputs copies immutable record references and task candidates under
// writeMu so sorting, task-index grouping, JSON encoding, and compression can
// proceed completely outside writeMu.
func (idx *publicMirrorSnapshotIndex) snapshotInputs(detail publicDetailWindow) ([]publicMirrorIndexedRecord, []publicMirrorIndexedTaskCandidate) {
	recent := make([]publicMirrorIndexedRecord, 0, len(idx.nonResults))
	for _, rec := range idx.nonResults {
		if !detail.carries(rec.identity, rec.event) {
			continue
		}
		recent = append(recent, rec)
	}
	candidates := make([]publicMirrorIndexedTaskCandidate, 0, len(idx.taskCandidates))
	for _, c := range idx.taskCandidates {
		if !detail.carries(c.identity, false) {
			continue
		}
		candidates = append(candidates, c)
	}
	return recent, candidates
}

func (idx *publicMirrorSnapshotIndex) activeRuns() []models.PublicLiveRun {
	type runKey struct{ dataset, run string }
	seen := make(map[runKey]bool)
	runs := []models.PublicLiveRun{}
	for _, rec := range idx.nonResults {
		row := rec.evalSummary
		if row == nil {
			continue
		}
		state := models.RunLifecycleStatus(row.LifecycleState)
		if state != models.RunLifecycleStatusQueued && state != models.RunLifecycleStatusRunning {
			continue
		}
		key := runKey{dataset: row.DatasetID, run: row.RunID}
		if seen[key] {
			continue
		}
		seen[key] = true
		runs = append(runs, models.PublicLiveRun{
			DatasetID:      row.DatasetID,
			RunID:          row.RunID,
			LifecycleState: row.LifecycleState,
		})
	}
	slices.SortFunc(runs, func(a, b models.PublicLiveRun) int {
		return cmp.Or(cmp.Compare(a.DatasetID, b.DatasetID), cmp.Compare(a.RunID, b.RunID))
	})
	return runs
}

func buildBootstrapProjectionsAndTaskIndex(
	recentRows []publicMirrorIndexedRecord,
	candidateRows []publicMirrorIndexedTaskCandidate,
) ([]models.PublicFeedObject, []models.PublicTaskIndexEntry, error) {
	sort.Slice(recentRows, func(i, j int) bool {
		return recentRows[i].sequence > recentRows[j].sequence
	})
	recent := make([]models.PublicFeedObject, len(recentRows))
	for i := range recentRows {
		recent[i] = recentRows[i].object
	}

	candidatesByTask := make(map[string][]publicTaskCandidate)
	for _, c := range candidateRows {
		if c.parseErr != nil {
			return nil, nil, c.parseErr
		}
		candidatesByTask[c.taskID] = append(candidatesByTask[c.taskID], publicTaskCandidate{
			sequence:    c.sequence,
			completedAt: c.completedAt,
			result:      c.result,
		})
	}

	entries := make([]models.PublicTaskIndexEntry, 0, len(candidatesByTask))
	for taskID, candidates := range candidatesByTask {
		sort.Slice(candidates, func(i, j int) bool {
			if !candidates[i].completedAt.Equal(candidates[j].completedAt) {
				return candidates[i].completedAt.After(candidates[j].completedAt)
			}
			return candidates[i].sequence > candidates[j].sequence
		})
		if len(candidates) > constants.PublicTaskIndexResultLimit {
			candidates = candidates[:constants.PublicTaskIndexResultLimit]
		}
		results := make([]models.PublicTaskResult, len(candidates))
		for i := range candidates {
			results[i] = candidates[i].result
		}
		entries = append(entries, models.PublicTaskIndexEntry{TaskID: taskID, Results: results})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].TaskID < entries[j].TaskID
	})
	return recent, entries, nil
}

// bootstrapCursor uniquely identifies a coherent mirror bootstrap state across
// source identity, sequence position, chain hash, withdrawal digest, freshness,
// and feed/layout invalidation epochs.
type bootstrapCursor struct {
	sourceID         string
	sequence         int64
	feedChainHash    string
	withdrawalDigest string
	freshness        models.CampaignFreshness
	feedEpoch        uint64
	layoutEpoch      uint64
}

// bootstrapBuildFlight deduplicates concurrent bootstrap builds for the same
// source and epoch pair so a burst of /bootstrap or /pointer.json requests
// shares one build without leaking pre-withdrawal snapshots.
type bootstrapBuildFlight struct {
	done        chan struct{}
	feedEpoch   uint64
	layoutEpoch uint64
	cancel      context.CancelFunc
	obsolete    atomic.Bool
	cached      cachedBootstrapSnapshot
	err         error
}

func (f *bootstrapBuildFlight) cancelAndMarkObsolete() {
	if f == nil {
		return
	}
	f.obsolete.Store(true)
	if f.cancel != nil {
		f.cancel()
	}
}

// buildDetailWindow computes the release-series detail window directly from
// the in-memory evaluation summaries without querying SQLite.
func (idx *publicMirrorSnapshotIndex) buildDetailWindow(limit int) publicDetailWindow {
	type runSeries struct {
		row    publicEvaluationSummaryRow
		series string
		known  bool
	}
	runs := make([]runSeries, 0)
	bySeries := map[string]publicReleaseSeries{}
	for _, rec := range idx.nonResults {
		row := rec.evalSummary
		if row == nil || row.Kind != constants.ExplorerKindEvaluationSummary {
			continue
		}
		series, known := releaseSeriesOf(row.Release, row.ReleaseBasis)
		if known {
			bySeries[series.name] = series
		}
		runs = append(runs, runSeries{row: *row, series: series.name, known: known})
	}
	ordered := make([]publicReleaseSeries, 0, len(bySeries))
	for _, series := range bySeries {
		ordered = append(ordered, series)
	}
	slices.SortFunc(ordered, func(a, b publicReleaseSeries) int {
		if a.major != b.major {
			return b.major - a.major
		}
		return b.minor - a.minor
	})
	window := publicDetailWindow{
		series:              []string{},
		summaryOnlyDatasets: map[string]bool{},
		summaryOnlyRuns:     map[string]bool{},
	}
	detail := map[string]bool{}
	for _, series := range ordered[:min(max(limit, 0), len(ordered))] {
		window.series = append(window.series, series.name)
		detail[series.name] = true
	}
	for _, run := range runs {
		if run.known && detail[run.series] {
			continue
		}
		window.summaryOnlyDatasets[run.row.DatasetID] = true
		window.summaryOnlyRuns[run.row.RunID] = true
	}
	return window
}

// bootstrapSnapshotCapture holds immutable inputs copied under writeMu so
// sorting, task-index grouping, JSON encoding, and gzip compression run
// completely outside writeMu with zero data races.
type bootstrapSnapshotCapture struct {
	sourceID      string
	summary       *PublicMirrorSourceSummary
	freshness     models.CampaignFreshness
	feedEpoch     uint64
	layoutEpoch   uint64
	detail        publicDetailWindow
	recentRows    []publicMirrorIndexedRecord
	candidateRows []publicMirrorIndexedTaskCandidate
}

// captureBootstrapInputs returns immutable snapshot inputs for sourceID at the
// flight's original (feedEpoch, layoutEpoch). Cold seeding streams
// snapshot_records outside writeMu so live batch ingestion is never stalled,
// then converges any batches committed during the stream through bounded
// snapshot-delta rounds (up to PublicMirrorBootstrapMaxConvergeRounds deltas
// plus one final anchor check). The delta reads the current snapshot table
// (never retention-pruned) instead of the retained feed window, so feed pruning
// advancing RetainedFromSequence mid-seed cannot starve catch-up. Rounds
// re-apply rows in ascending sequence order, which applyRecord treats
// idempotently, so overlap between the full stream and the first round is
// harmless.
func (m *PublicMirrorServer) captureBootstrapInputs(ctx context.Context, sourceID string, feedEpoch, layoutEpoch uint64) (bootstrapSnapshotCapture, error) {
	for attempt := 0; attempt < 3; attempt++ {
		m.writeMu.Lock()
		resolvedID, summary := m.sourceView(sourceID)
		if summary == nil {
			m.writeMu.Unlock()
			return bootstrapSnapshotCapture{
				sourceID:    resolvedID,
				freshness:   models.CampaignFreshnessSourceOffline,
				feedEpoch:   feedEpoch,
				layoutEpoch: layoutEpoch,
			}, nil
		}
		if m.layout.feedWithdrawalVersion != feedEpoch || m.layout.readModelWithdrawalVersion != layoutEpoch {
			m.writeMu.Unlock()
			return bootstrapSnapshotCapture{}, fmt.Errorf("mirror: snapshot index invalidated during capture: %w", constants.ErrPublicFeedPointerInvalid)
		}
		if idx := m.snapshotIndex[resolvedID]; idx != nil &&
			idx.feedEpoch == feedEpoch &&
			idx.sequence == summary.HighWaterSequence {
			var detail publicDetailWindow
			if cachedDetail, ok := m.detailWindows[resolvedID]; ok &&
				cachedDetail.sequence == summary.HighWaterSequence &&
				cachedDetail.feedEpoch == feedEpoch {
				detail = cachedDetail.window
			} else {
				detail = idx.buildDetailWindow(m.detailReleaseSeries)
				if m.detailWindows == nil {
					m.detailWindows = make(map[string]cachedDetailWindow)
				}
				m.detailWindows[resolvedID] = cachedDetailWindow{
					sequence:  summary.HighWaterSequence,
					feedEpoch: feedEpoch,
					window:    detail,
				}
			}
			recentRows, candidateRows := idx.snapshotInputs(detail)
			summaryCopy := *summary
			freshness := m.sourceFreshness(summary)
			m.writeMu.Unlock()
			return bootstrapSnapshotCapture{
				sourceID:      resolvedID,
				summary:       &summaryCopy,
				freshness:     freshness,
				feedEpoch:     feedEpoch,
				layoutEpoch:   layoutEpoch,
				detail:        detail,
				recentRows:    recentRows,
				candidateRows: candidateRows,
			}, nil
		}
		startSeq := summary.HighWaterSequence
		withdrawnSnapshot := make(map[string]bool, len(summary.WithdrawnDatasetIDs))
		for k, v := range summary.WithdrawnDatasetIDs {
			withdrawnSnapshot[k] = v
		}
		m.writeMu.Unlock()

		// Cold-seed by streaming snapshot_records row-by-row without holding writeMu.
		seeded := newPublicMirrorSnapshotIndex(startSeq, feedEpoch)
		if err := m.store.streamSnapshotRecords(ctx, resolvedID, func(record models.PublicFeedRecord) error {
			if mirrorRecordWithdrawn(withdrawnSnapshot, record) {
				return nil
			}
			return seeded.applyRecord(record)
		}); err != nil {
			return bootstrapSnapshotCapture{}, err
		}
		if m.afterColdSeed != nil {
			m.afterColdSeed(resolvedID, startSeq)
		}

		// Converge batches committed during the stream. Allow up to
		// PublicMirrorBootstrapMaxConvergeRounds delta streams plus one final
		// anchor check at round == max. The seed installs only when an anchor
		// observes HighWaterSequence <= covered, guaranteeing every batch up to
		// the installed sequence was applied.
		covered := startSeq
		for round := 0; round <= constants.PublicMirrorBootstrapMaxConvergeRounds; round++ {
			m.writeMu.Lock()
			currentID, currentSummary := m.sourceView(resolvedID)
			if currentID != resolvedID || currentSummary == nil {
				m.writeMu.Unlock()
				return bootstrapSnapshotCapture{
					sourceID:    resolvedID,
					freshness:   models.CampaignFreshnessSourceOffline,
					feedEpoch:   feedEpoch,
					layoutEpoch: layoutEpoch,
				}, nil
			}
			if m.layout.feedWithdrawalVersion != feedEpoch || m.layout.readModelWithdrawalVersion != layoutEpoch {
				m.writeMu.Unlock()
				return bootstrapSnapshotCapture{}, fmt.Errorf("mirror: snapshot index invalidated during seed: %w", constants.ErrPublicFeedPointerInvalid)
			}
			if currentSummary.HighWaterSequence <= covered {
				seeded.pruneEvents()
				seeded.sequence = currentSummary.HighWaterSequence
				if m.snapshotIndex == nil {
					m.snapshotIndex = make(map[string]*publicMirrorSnapshotIndex)
				}
				m.snapshotIndex[resolvedID] = seeded
				detail := seeded.buildDetailWindow(m.detailReleaseSeries)
				if m.detailWindows == nil {
					m.detailWindows = make(map[string]cachedDetailWindow)
				}
				m.detailWindows[resolvedID] = cachedDetailWindow{
					sequence:  currentSummary.HighWaterSequence,
					feedEpoch: feedEpoch,
					window:    detail,
				}
				recentRows, candidateRows := seeded.snapshotInputs(detail)
				summaryCopy := *currentSummary
				freshness := m.sourceFreshness(currentSummary)
				m.writeMu.Unlock()
				return bootstrapSnapshotCapture{
					sourceID:      resolvedID,
					summary:       &summaryCopy,
					freshness:     freshness,
					feedEpoch:     feedEpoch,
					layoutEpoch:   layoutEpoch,
					detail:        detail,
					recentRows:    recentRows,
					candidateRows: candidateRows,
				}, nil
			}
			if round == constants.PublicMirrorBootstrapMaxConvergeRounds {
				m.writeMu.Unlock()
				break
			}
			target := currentSummary.HighWaterSequence
			withdrawnNow := make(map[string]bool, len(currentSummary.WithdrawnDatasetIDs))
			for k, v := range currentSummary.WithdrawnDatasetIDs {
				withdrawnNow[k] = v
			}
			m.writeMu.Unlock()

			if err := m.store.streamSnapshotRecordsRange(ctx, resolvedID, covered, target, func(record models.PublicFeedRecord) error {
				if mirrorRecordWithdrawn(withdrawnNow, record) {
					return nil
				}
				return seeded.applyRecord(record)
			}); err != nil {
				return bootstrapSnapshotCapture{}, err
			}
			covered = target
			if m.afterDeltaRound != nil {
				m.afterDeltaRound(resolvedID, round+1, covered)
			}
		}
		// Rounds exhausted while publishers kept committing: re-anchor from
		// scratch on the next attempt rather than installing a partial index.
	}
	return bootstrapSnapshotCapture{}, fmt.Errorf("mirror: snapshot index did not converge: %w", constants.ErrPublicFeedPointerInvalid)
}

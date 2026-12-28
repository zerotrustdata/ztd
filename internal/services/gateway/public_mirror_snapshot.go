// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/sqliteutil"
)

// publicSnapshotIdentity reads only the identity header of a versioned public
// projection. The complete payload stays byte-for-byte under its signature.
type publicSnapshotIdentity struct {
	Kind         string `json:"kind"`
	DatasetID    string `json:"dataset_id"`
	RunID        string `json:"run_id"`
	AssignmentID string `json:"assignment_id"`
	VariantID    string `json:"variant_id"`
	Role         string `json:"role"`
	SuiteID      string `json:"suite_id"`
	EventID      string `json:"event_id"`
}

// publicSnapshotIdentityEnvelope decodes both flat projections and wrapped
// assignment projections in a single JSON pass without copying the nested
// record payload into a json.RawMessage for a second unmarshal.
type publicSnapshotIdentityEnvelope struct {
	publicSnapshotIdentity
	MessageType string                  `json:"message_type"`
	Record      *publicSnapshotIdentity `json:"record"`
}

// publicSnapshotAssignmentResultKind is the identity kind of a versioned
// assignment result projection. Those rows are served per run, not in bootstrap.
const publicSnapshotAssignmentResultKind = "PublicAssignmentResultProjection"

func parseSnapshotRecordIdentity(record models.PublicFeedRecord) (key string, identity publicSnapshotIdentity, event bool, err error) {
	if record.RecordType != models.PublicFeedRecordTypeProjection && record.RecordType != models.PublicFeedRecordTypeEvent {
		return "", publicSnapshotIdentity{}, false, nil
	}
	var env publicSnapshotIdentityEnvelope
	if err := json.Unmarshal([]byte(record.RecordBytes), &env); err != nil {
		return "", publicSnapshotIdentity{}, false, fmt.Errorf("mirror snapshot: decode identity: %w", err)
	}
	id := env.publicSnapshotIdentity
	if env.MessageType != "" {
		if env.Record == nil {
			return "", publicSnapshotIdentity{}, false, fmt.Errorf("mirror snapshot: decode assignment identity: %w", constants.ErrInvalidJSONBody)
		}
		assignment := *env.Record
		assignment.Kind = env.MessageType
		assignment.DatasetID = campaignMirrorDatasetID(assignment.RunID)
		id = assignment
	}
	event = id.EventID != ""
	parts := []string{id.Kind, id.DatasetID, id.RunID, id.AssignmentID, id.VariantID, id.Role, id.SuiteID}
	if event {
		parts = []string{"event", id.DatasetID, id.RunID, id.AssignmentID, id.EventID}
	}
	encoded, err := json.Marshal(parts)
	if err != nil {
		return "", publicSnapshotIdentity{}, false, fmt.Errorf("mirror snapshot: encode identity: %w", err)
	}
	return string(encoded), id, event, nil
}

func snapshotLifecycleCompanionKey(identity publicSnapshotIdentity) string {
	if identity.Kind == publicSnapshotAssignmentResultKind {
		parts := []string{"PublicAssignmentLifecycleRecord", identity.DatasetID, identity.RunID, identity.AssignmentID, identity.VariantID, identity.Role, identity.SuiteID}
		encoded, _ := json.Marshal(parts)
		return string(encoded)
	}
	return ""
}

func snapshotResultCompanionKey(identity publicSnapshotIdentity) string {
	if identity.Kind == "PublicAssignmentLifecycleRecord" {
		parts := []string{publicSnapshotAssignmentResultKind, identity.DatasetID, identity.RunID, identity.AssignmentID, identity.VariantID, identity.Role, identity.SuiteID}
		encoded, _ := json.Marshal(parts)
		return string(encoded)
	}
	return ""
}

// updatePublicSnapshot runs in the signed-feed append transaction. Only the
// changed entities and a bounded activity tail are touched, never old revisions.
// snapshot_batches stores only the signed batch header (including record_hashes
// and signature, without duplicated record bodies), gzip-compressed.
func updatePublicSnapshot(ctx context.Context, tx *sql.Tx, batch models.PublicFeedBatch) error {
	header := batch
	header.Records = nil
	encoded, err := json.Marshal(header)
	if err != nil {
		return fmt.Errorf("mirror snapshot: encode signed batch header: %w", err)
	}
	compressedHeader, err := sqliteutil.Compress(encoded)
	if err != nil {
		return fmt.Errorf("mirror snapshot: compress signed batch header: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO snapshot_batches (source_id, first_sequence, batch_header_gzip) VALUES (?, ?, ?)`, batch.SourceID, batch.FirstSequence, compressedHeader); err != nil {
		return err
	}
	obsolete := map[int64]bool{batch.FirstSequence: true}
	selectStmt, err := tx.PrepareContext(ctx, `SELECT first_sequence FROM snapshot_records WHERE source_id = ? AND record_key = ?`)
	if err != nil {
		return err
	}
	defer selectStmt.Close()

	deleteStmt, err := tx.PrepareContext(ctx, `DELETE FROM snapshot_records WHERE source_id = ? AND record_key = ?`)
	if err != nil {
		return err
	}
	defer deleteStmt.Close()

	insertStmt, err := tx.PrepareContext(ctx, `INSERT INTO snapshot_records
		(source_id, record_key, dataset_id, sequence, first_sequence, is_event, record_type, record_hash, record_bytes)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(source_id, record_key) DO UPDATE SET
		sequence=excluded.sequence, first_sequence=excluded.first_sequence,
		record_type=excluded.record_type, record_hash=excluded.record_hash, record_bytes=excluded.record_bytes`)
	if err != nil {
		return err
	}
	defer insertStmt.Close()

	for _, record := range batch.Records {
		key, identity, event, err := parseSnapshotRecordIdentity(record)
		if err != nil {
			return err
		}
		if key == "" {
			continue
		}
		if resultKey := snapshotResultCompanionKey(identity); resultKey != "" {
			var resultFirst int64
			err := selectStmt.QueryRowContext(ctx, batch.SourceID, resultKey).Scan(&resultFirst)
			if err == nil {
				// Terminal result projection already exists for this assignment; do not retain superseded lifecycle row.
				continue
			}
		}
		if lifecycleKey := snapshotLifecycleCompanionKey(identity); lifecycleKey != "" {
			var lifecycleFirst int64
			err := selectStmt.QueryRowContext(ctx, batch.SourceID, lifecycleKey).Scan(&lifecycleFirst)
			if err == nil {
				obsolete[lifecycleFirst] = true
				if _, err := deleteStmt.ExecContext(ctx, batch.SourceID, lifecycleKey); err != nil {
					return err
				}
			}
		}
		var previous int64
		err = selectStmt.QueryRowContext(ctx, batch.SourceID, key).Scan(&previous)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			obsolete[previous] = true
		}
		compressedRecord, err := sqliteutil.CompressFramed([]byte(record.RecordBytes))
		if err != nil {
			return fmt.Errorf("mirror snapshot: compress record %s@%d: %w", batch.SourceID, record.Sequence, err)
		}
		if _, err := insertStmt.ExecContext(ctx,
			batch.SourceID, key, identity.DatasetID, record.Sequence, batch.FirstSequence, event, record.RecordType, record.RecordHash, compressedRecord); err != nil {
			return err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT first_sequence, record_key FROM snapshot_records WHERE source_id = ? AND is_event = 1 ORDER BY sequence DESC LIMIT -1 OFFSET ?`, batch.SourceID, constants.PublicFeedEventRetentionMaxRecords)
	if err != nil {
		return err
	}
	defer rows.Close()
	var expired []string
	for rows.Next() {
		var first int64
		var key string
		if err := rows.Scan(&first, &key); err != nil {
			return err
		}
		obsolete[first] = true
		expired = append(expired, key)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return err
	}
	if len(expired) > 0 {
		delStmt, err := tx.PrepareContext(ctx, `DELETE FROM snapshot_records WHERE source_id = ? AND record_key = ?`)
		if err != nil {
			return err
		}
		defer delStmt.Close()
		for _, key := range expired {
			if _, err := delStmt.ExecContext(ctx, batch.SourceID, key); err != nil {
				return err
			}
		}
	}
	if len(obsolete) > 0 {
		delBatchStmt, err := tx.PrepareContext(ctx, `DELETE FROM snapshot_batches WHERE source_id = ? AND first_sequence = ? AND NOT EXISTS
			(SELECT 1 FROM snapshot_records r WHERE r.source_id = snapshot_batches.source_id AND r.first_sequence = snapshot_batches.first_sequence)`)
		if err != nil {
			return err
		}
		defer delBatchStmt.Close()
		for first := range obsolete {
			if _, err := delBatchStmt.ExecContext(ctx, batch.SourceID, first); err != nil {
				return err
			}
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO snapshot_heads VALUES (?, ?) ON CONFLICT(source_id) DO UPDATE SET high_water_sequence=excluded.high_water_sequence`, batch.SourceID, batch.LastSequence)
	return err
}

// snapshotDatasetPresent reports whether the current read model holds a catalog
// snapshot of datasetID. It seeks the record key prefix that
// parseSnapshotRecordIdentity writes, so it costs one index lookup.
func (s *PublicMirrorStore) snapshotDatasetPresent(ctx context.Context, sourceID, datasetID string) (bool, error) {
	encoded, err := json.Marshal([]string{constants.ExplorerKindCatalogSnapshot, datasetID})
	if err != nil {
		return false, fmt.Errorf("mirror snapshot: encode dataset key: %w", err)
	}
	// `["kind","dataset"` followed by the identity's next JSON array separator.
	prefix := string(encoded[:len(encoded)-1])
	var present bool
	if err := s.db.QueryRowWithRetry(ctx, `SELECT EXISTS(SELECT 1 FROM snapshot_records
		WHERE source_id = ? AND record_key >= ? AND record_key < ?)`,
		sourceID, prefix+",", prefix+"-").Scan(&present); err != nil {
		return false, fmt.Errorf("mirror snapshot: read dataset: %w", err)
	}
	return present, nil
}

// snapshotRecordsOfKind returns the current records of one kind. It seeks the
// record key prefix that parseSnapshotRecordIdentity writes, so it reads only
// those rows.
func (s *PublicMirrorStore) snapshotRecordsOfKind(ctx context.Context, sourceID, kind string) ([]models.PublicFeedRecord, error) {
	encoded, err := json.Marshal([]string{kind})
	if err != nil {
		return nil, fmt.Errorf("mirror snapshot: encode kind key: %w", err)
	}
	// `["kind"` followed by the identity's next JSON array separator.
	prefix := string(encoded[:len(encoded)-1])
	records, err := sqliteutil.MaterializeRows(ctx, s.db, `SELECT sequence, record_type, record_hash, record_bytes FROM snapshot_records r
		WHERE source_id = ? AND record_key >= ? AND record_key < ?
		AND NOT EXISTS (SELECT 1 FROM withdrawn_datasets w WHERE w.source_id = r.source_id AND w.dataset_id = r.dataset_id)`,
		[]interface{}{sourceID, prefix + ",", prefix + "-"}, scanPublicMirrorRecord)
	if err != nil {
		return nil, fmt.Errorf("mirror snapshot: read %s records: %w", kind, err)
	}
	return records, nil
}

// snapshotDatasetsSince returns the distinct non-empty dataset IDs of current
// records with a sequence above after. It reads only the sequence index.
func (s *PublicMirrorStore) snapshotDatasetsSince(ctx context.Context, sourceID string, after int64) ([]string, error) {
	datasets, err := sqliteutil.MaterializeRows(ctx, s.db, `SELECT DISTINCT dataset_id FROM snapshot_records
		WHERE source_id = ? AND sequence > ? AND dataset_id != '' ORDER BY dataset_id`,
		[]interface{}{sourceID, after}, func(rows *sql.Rows) (string, error) {
			var datasetID string
			err := rows.Scan(&datasetID)
			return datasetID, err
		})
	if err != nil {
		return nil, fmt.Errorf("mirror snapshot: read datasets since %d: %w", after, err)
	}
	return datasets, nil
}

func (s *PublicMirrorStore) snapshotRecords(ctx context.Context, sourceID string) ([]models.PublicFeedRecord, error) {
	records, err := sqliteutil.MaterializeRows(ctx, s.db, `SELECT sequence, record_type, record_hash, record_bytes FROM snapshot_records r
		WHERE source_id = ? AND NOT EXISTS (SELECT 1 FROM withdrawn_datasets w WHERE w.source_id = r.source_id AND w.dataset_id = r.dataset_id)
		ORDER BY sequence`, []interface{}{sourceID}, scanPublicMirrorRecord)
	if err != nil {
		return nil, fmt.Errorf("mirror snapshot: read current records: %w", err)
	}
	if records == nil {
		records = []models.PublicFeedRecord{}
	}
	return records, nil
}

// streamSnapshotRecords scans current snapshot rows in ascending sequence order
// and passes each decoded record to fn without materializing the entire table
// into a single slice.
func (s *PublicMirrorStore) streamSnapshotRecords(ctx context.Context, sourceID string, fn func(models.PublicFeedRecord) error) error {
	rows, err := s.db.QueryWithRetry(ctx, `SELECT sequence, record_type, record_hash, record_bytes FROM snapshot_records r
		WHERE source_id = ? AND NOT EXISTS (SELECT 1 FROM withdrawn_datasets w WHERE w.source_id = r.source_id AND w.dataset_id = r.dataset_id)
		ORDER BY sequence`, sourceID)
	if err != nil {
		return fmt.Errorf("mirror snapshot: stream current records: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		record, err := scanPublicMirrorRecord(rows)
		if err != nil {
			return fmt.Errorf("mirror snapshot: scan current record: %w", err)
		}
		if err := fn(record); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("mirror snapshot: iterate current records: %w", err)
	}
	return nil
}

// streamSnapshotRecordsRange scans current snapshot rows with sequence in
// (after, through] in ascending order. Unlike the retained feed window, the
// current snapshot table is never retention-pruned, so a cold seed can catch up
// across this range even while feed pruning advances RetainedFromSequence.
func (s *PublicMirrorStore) streamSnapshotRecordsRange(ctx context.Context, sourceID string, after, through int64, fn func(models.PublicFeedRecord) error) error {
	if through <= after {
		return nil
	}
	rows, err := s.db.QueryWithRetry(ctx, `SELECT sequence, record_type, record_hash, record_bytes FROM snapshot_records r
		WHERE source_id = ? AND r.sequence > ? AND r.sequence <= ?
		AND NOT EXISTS (SELECT 1 FROM withdrawn_datasets w WHERE w.source_id = r.source_id AND w.dataset_id = r.dataset_id)
		ORDER BY sequence`, sourceID, after, through)
	if err != nil {
		return fmt.Errorf("mirror snapshot: stream current records range: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		record, err := scanPublicMirrorRecord(rows)
		if err != nil {
			return fmt.Errorf("mirror snapshot: scan current record: %w", err)
		}
		if err := fn(record); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("mirror snapshot: iterate current records range: %w", err)
	}
	return nil
}

// initializePublicSnapshots validates retained history and snapshots fail-closed.
// Existing snapshots are verified, never silently rebuilt over corruption or data loss.
func (s *PublicMirrorStore) initializePublicSnapshots(ctx context.Context) error {
	return s.initializePublicSnapshotsWithVerified(ctx, nil, nil)
}

func (s *PublicMirrorStore) initializePublicSnapshotsWithVerified(ctx context.Context, verifiedFeedBatches map[string]map[int64]verifiedFeedBatchDigest, onStage func(stage string)) error {
	if onStage != nil {
		onStage("snapshots")
	}
	s.logger.Info("Public mirror verification stage", "stage", "snapshots")
	state, err := s.loadState(ctx)
	if err != nil {
		return err
	}
	for sourceID, summary := range state.sources {
		var head int64
		err := s.db.QueryRowWithRetry(ctx, `SELECT high_water_sequence FROM snapshot_heads WHERE source_id = ?`, sourceID).Scan(&head)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return publicMirrorCorrupt("snapshot initialization marker missing for %s", sourceID)
			}
			return err
		}
		if head != summary.HighWaterSequence {
			return publicMirrorCorrupt("snapshot cursor mismatch for %s", sourceID)
		}
	}
	return s.verifyPublicSnapshotsWithVerified(ctx, state.keys, verifiedFeedBatches)
}

// Snapshot verification retains identities and authenticated hashes, never the
// payload history. SQL pages are fully closed before the next query.
func (s *PublicMirrorStore) verifyPublicSnapshots(ctx context.Context, keys PublicMirrorKeys) error {
	return s.verifyPublicSnapshotsWithVerified(ctx, keys, nil)
}

func (s *PublicMirrorStore) verifyPublicSnapshotsWithVerified(ctx context.Context, keys PublicMirrorKeys, verifiedFeedBatches map[string]map[int64]verifiedFeedBatchDigest) error {
	sources, err := sqliteutil.MaterializeRows(ctx, s.db, `SELECT source_id FROM snapshot_batches UNION SELECT source_id FROM snapshot_records`, nil, func(rows *sql.Rows) (string, error) {
		var source string
		return source, rows.Scan(&source)
	})
	if err != nil {
		return fmt.Errorf("mirror snapshot: read sources: %w", err)
	}
	for _, source := range sources {
		var sourceVerified map[int64]verifiedFeedBatchDigest
		if verifiedFeedBatches != nil {
			sourceVerified = verifiedFeedBatches[source]
		}
		if err := s.verifyPublicSnapshot(ctx, source, keys, sourceVerified); err != nil {
			return err
		}
	}
	return nil
}

func (s *PublicMirrorStore) verifyPublicSnapshot(ctx context.Context, source string, keys PublicMirrorKeys, verifiedFeedBatches map[int64]verifiedFeedBatchDigest) error {
	type verifiedBatch struct {
		first        int64
		last         int64
		recordHashes []string
		referenced   atomic.Bool
	}
	type rawSnapshotBatch struct {
		storedSource string
		first        int64
		compressed   []byte
	}
	batchesByFirst := make(map[int64]*verifiedBatch)
	var after int64
	firstPage := true
	started := time.Now()
	lastProgress := started
	verified := 0
	for {
		query := `SELECT source_id, first_sequence, batch_header_gzip FROM snapshot_batches WHERE source_id = ?`
		args := []interface{}{source}
		if !firstPage {
			query += ` AND first_sequence > ?`
			args = append(args, after)
		}
		query += ` ORDER BY first_sequence LIMIT ?`
		args = append(args, publicMirrorVerifyPageBatches)
		rawBatches, err := sqliteutil.MaterializeRows(ctx, s.db, query, args, func(rows *sql.Rows) (rawSnapshotBatch, error) {
			var row rawSnapshotBatch
			return row, rows.Scan(&row.storedSource, &row.first, &row.compressed)
		})
		if err != nil {
			return fmt.Errorf("%w: read signed snapshot: %w", constants.ErrPublicFeedMirrorStoreCorrupt, err)
		}
		if len(rawBatches) == 0 {
			break
		}

		pageVerified := make([]*verifiedBatch, len(rawBatches))
		workers := publicMirrorVerifyWorkers(len(rawBatches))
		workCtx, cancel := context.WithCancel(ctx)
		var (
			cursor   atomic.Int64
			total    = int64(len(rawBatches))
			firstErr error
			errOnce  sync.Once
			wg       sync.WaitGroup
		)
		recordErr := func(err error) {
			if err == nil {
				return
			}
			errOnce.Do(func() {
				firstErr = err
				cancel()
			})
		}

		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					if err := workCtx.Err(); err != nil {
						recordErr(err)
						return
					}
					idx := cursor.Add(1) - 1
					if idx >= total {
						return
					}
					row := rawBatches[idx]
					raw, err := sqliteutil.Decompress(row.compressed)
					if err != nil {
						recordErr(publicMirrorCorrupt("decompress snapshot batch header: %v", err))
						return
					}
					var batch models.PublicFeedBatch
					if err := decodePublicMirrorJSON(string(raw), &batch); err != nil {
						recordErr(fmt.Errorf("%w: read signed snapshot: %w", constants.ErrPublicFeedMirrorStoreCorrupt, err))
						return
					}
					if batch.SourceID != row.storedSource || batch.FirstSequence != row.first {
						recordErr(publicMirrorCorrupt("snapshot batch identity mismatch"))
						return
					}
					key, found := keys.Registry[publicMirrorKeyRegistryID(batch.SourceID, batch.SigningKeyID)]
					if !found || len(batch.Records) != 0 || int64(len(batch.RecordHashes)) != batch.LastSequence-batch.FirstSequence+1 {
						recordErr(publicMirrorCorrupt("invalid signed snapshot batch %s@%d", batch.SourceID, batch.FirstSequence))
						return
					}
					// If Stage 1 already verified the exact ML-DSA-65 signature
					// over this batch's content hash and signing key, checking
					// computeBatchContentHash binds every decoded field and
					// record hash to that signature without repeating ML-DSA-65.
					if prior, ok := verifiedFeedBatches[batch.FirstSequence]; ok &&
						batch.ContentHash == prior.contentHash &&
						batch.SigningKeyID == prior.signingKeyID &&
						batch.Signature == prior.signature {
						if computeBatchContentHash(batch) != prior.contentHash {
							recordErr(publicMirrorCorrupt("invalid signed snapshot batch %s@%d", batch.SourceID, batch.FirstSequence))
							return
						}
					} else if verifyBatchSignature(batch, key) != nil {
						recordErr(publicMirrorCorrupt("invalid signed snapshot batch %s@%d", batch.SourceID, batch.FirstSequence))
						return
					}
					pageVerified[idx] = &verifiedBatch{
						first:        batch.FirstSequence,
						last:         batch.LastSequence,
						recordHashes: batch.RecordHashes,
					}
				}
			}()
		}
		wg.Wait()
		cancel()
		if firstErr != nil {
			return firstErr
		}
		for _, vb := range pageVerified {
			batchesByFirst[vb.first] = vb
		}
		after = rawBatches[len(rawBatches)-1].first
		firstPage = false
		verified += len(rawBatches)
		if time.Since(lastProgress) >= time.Second {
			s.logger.Info("Public mirror verification progress", "stage", "snapshots", "batches", verified, "elapsed", time.Since(started))
			lastProgress = time.Now()
		}
	}

	var afterKey string
	firstPage = true
	var eventCount atomic.Int64
	type rawSnapshotRow struct {
		key, dataset, recordHash string
		recordType               models.PublicFeedRecordType
		event                    bool
		first, sequence          int64
		compressed               []byte
	}
	for {
		query := `SELECT record_key, dataset_id, is_event, first_sequence, sequence, record_type, record_hash, record_bytes FROM snapshot_records WHERE source_id = ?`
		args := []interface{}{source}
		if !firstPage {
			query += ` AND record_key > ?`
			args = append(args, afterKey)
		}
		query += ` ORDER BY record_key LIMIT ?`
		args = append(args, publicMirrorReadPageRecords)
		rows, err := sqliteutil.MaterializeRows(ctx, s.db, query, args, func(rows *sql.Rows) (rawSnapshotRow, error) {
			var p rawSnapshotRow
			if err := rows.Scan(&p.key, &p.dataset, &p.event, &p.first, &p.sequence, &p.recordType, &p.recordHash, &p.compressed); err != nil {
				return p, err
			}
			return p, nil
		})
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}

		workers := publicMirrorVerifyWorkers(len(rows))
		workCtx, cancel := context.WithCancel(ctx)
		var (
			cursor   atomic.Int64
			total    = int64(len(rows))
			firstErr error
			errOnce  sync.Once
			wg       sync.WaitGroup
		)
		recordErr := func(err error) {
			if err == nil {
				return
			}
			errOnce.Do(func() {
				firstErr = err
				cancel()
			})
		}

		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					if err := workCtx.Err(); err != nil {
						recordErr(err)
						return
					}
					idx := cursor.Add(1) - 1
					if idx >= total {
						return
					}
					p := rows[idx]
					rawBytes, err := sqliteutil.DecompressFramed(p.compressed)
					if err != nil {
						recordErr(publicMirrorCorrupt("decompress snapshot row: %v", err))
						return
					}
					hash := sha256.Sum256(rawBytes)
					if p.recordHash != hex.EncodeToString(hash[:]) {
						recordErr(publicMirrorCorrupt("snapshot row hash mismatch"))
						return
					}
					batch, found := batchesByFirst[p.first]
					if !found || p.sequence < batch.first || p.sequence > batch.last {
						recordErr(publicMirrorCorrupt("snapshot row references unknown signed batch"))
						return
					}
					if batch.recordHashes[p.sequence-batch.first] != p.recordHash {
						recordErr(publicMirrorCorrupt("snapshot row differs from signed batch hash"))
						return
					}
					key, identity, event, err := parseSnapshotRecordIdentity(models.PublicFeedRecord{
						Sequence:    p.sequence,
						RecordType:  p.recordType,
						RecordHash:  p.recordHash,
						RecordBytes: string(rawBytes),
					})
					if err != nil || key == "" || key != p.key || identity.DatasetID != p.dataset || event != p.event {
						recordErr(publicMirrorCorrupt("snapshot row identity differs from signed payload"))
						return
					}
					batch.referenced.Store(true)
					if p.event {
						eventCount.Add(1)
					}
				}
			}()
		}
		wg.Wait()
		cancel()
		if firstErr != nil {
			return firstErr
		}
		afterKey = rows[len(rows)-1].key
		firstPage = false
	}
	if eventCount.Load() > constants.PublicFeedEventRetentionMaxRecords {
		return publicMirrorCorrupt("snapshot event tail exceeds retention bound")
	}
	for first, batch := range batchesByFirst {
		if !batch.referenced.Load() {
			return publicMirrorCorrupt("snapshot current records missing for batch %s@%d", source, first)
		}
	}
	return nil
}

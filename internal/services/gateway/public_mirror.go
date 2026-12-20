// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/mldsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/logging"
	"github.com/zerotrustdata/ztd/internal/services/publicdisclosure"
)

// publicMirrorReadPageRecords bounds how many records one read handler pulls
// from the store per query while filtering withdrawn or off-kind records.
const publicMirrorReadPageRecords = 256

// PublicMirrorConfig configures trust for proxy-provided visitor identity and
// the public detail window. An empty trusted-proxy set disables forwarded
// visitor identity entirely.
type PublicMirrorConfig struct {
	TrustedProxyCIDRs []string
	// DetailReleaseSeries is how many of the newest release series the layout
	// carries in full. Zero selects constants.PublicDetailReleaseSeriesDefault.
	DetailReleaseSeries int
}

// PublicMirrorServer is the hermetic reference mirror HTTP server. It accepts
// signed append-only batches from the Gateway outbound publisher at the
// authenticated ingest endpoint and serves anonymous read-only endpoints for
// public browsers: bootstrap, snapshot, cursor-paginated history, and
// content-addressed proof downloads.
//
// The mirror verifies every batch signature, hash chain, and sequence ordering
// before accepting. It tracks a high-water sequence and feed-chain hash per
// source. Key rotation is supported via revocation records. The mirror exposes
// no mutation, eval-launch, approval, producer, audit, filesystem, pub/sub,
// MCP, A2A, or tool route.
//
// Memory holds only bounded state: per-source summaries and the key registry.
// Records, batches, and proofs live in the PublicMirrorStore and are read per
// request, bounded by the summary high-water mark the reader observed.
//
// This implementation is the reference for the OpenDevOps.ai conformance
// suite. A production mirror (Cloudflare Workers, Supabase, or equivalent)
// must pass the same conformance tests.
type PublicMirrorServer struct {
	mu     sync.RWMutex
	logger *slog.Logger
	store  *PublicMirrorStore

	// writeMu serializes every durable mutation so each one computes its next
	// state from the latest committed state and orders live SSE broadcasts.
	writeMu sync.Mutex

	activeSourceID string
	sources        map[string]*PublicMirrorSourceSummary
	keys           PublicMirrorKeys

	// sseSubscribers tracks active anonymous SSE streams for live broadcast.
	sseSubscribers      map[*mirrorSSESubscriber]struct{}
	streamsClosed       bool
	maxSSEQueueSize     int
	maxSSEReplayRecords int
	maxSSESubscribers   int
	sseKeepalive        time.Duration

	// lifecycleCtx and bgWG own bounded background bootstrap builds so shutdown
	// cancels and joins every goroutine before the store closes (INV-CODE-07).
	lifecycleCtx    context.Context
	lifecycleCancel context.CancelFunc
	bgWG            sync.WaitGroup

	// ingestAuthToken is the shared secret for ingest authentication. If
	// empty, ingest authentication is disabled (test mode).
	ingestAuthToken string

	maxRetainedBatches     int
	maxRetainedRecordBytes int64

	// defaultPageSize is the default cursor page size.
	defaultPageSize int

	// maxPageSize is the maximum cursor page size.
	maxPageSize int

	now                      func() time.Time
	freshnessDelayed         time.Duration
	freshnessStale           time.Duration
	freshnessOffline         time.Duration
	anonymousRateMax         int
	anonymousRateWindow      time.Duration
	anonymousRateClients     map[string]publicMirrorRateWindow
	anonymousRateExpirations []publicMirrorRateExpiry
	anonymousRateExpiryHead  int
	trustedProxyNetworks     []*net.IPNet
	bootstrapCache           map[string]cachedBootstrapSnapshot
	bootstrapBuildMu         sync.Mutex
	bootstrapClosed          bool
	bootstrapBuilds          map[string]*bootstrapBuildFlight
	// bootstrapFailures is guarded by bootstrapBuildMu and backs off
	// persistently failing builds.
	bootstrapFailures map[string]publicBootstrapFailureState
	snapshotIndex     map[string]*publicMirrorSnapshotIndex
	// detailReleaseSeries bounds the release series carried in full.
	// detailWindows caches each source's window under writeMu.
	detailReleaseSeries int
	detailWindows       map[string]cachedDetailWindow
	// layout holds the public pointer and retained read model state.
	layout publicMirrorLayoutCache

	// Optional deterministic test hooks. Nil in production; when configured by
	// tests before starting requests, each hook runs outside writeMu,
	// bootstrapBuildMu, and pointerMu.
	afterBootstrapCapture         func(sourceID string, captured bootstrapSnapshotCapture)
	beforeBootstrapWait           func(sourceID string, flight *bootstrapBuildFlight)
	afterLayoutState              func(sourceID string, state PublicLayoutState)
	onBootstrapBuildStart         func(sourceID string, buildCtx context.Context, feedEpoch, layoutEpoch uint64)
	beforeBootstrapFlightComplete func(sourceID string, feedEpoch, layoutEpoch uint64, buildErr error)
	afterColdSeed                 func(sourceID string, covered int64)
	afterDeltaRound               func(sourceID string, round int, covered int64)
}

type cachedBootstrapSnapshot struct {
	cursor               bootstrapCursor
	retainedFromSequence int64
	// detailSeries is the read model's detail_release_series.
	detailSeries []string
	etag         string
	jsonBytes    []byte
	gzipBytes    []byte
}

// matchesCursor reports whether c matches target across every field of the
// coherent bootstrap cursor.
func (c cachedBootstrapSnapshot) matchesCursor(target bootstrapCursor) bool {
	return c.cursor == target
}

// satisfiesCursor reports whether a completed flight result c is valid to
// return to a reader that observed want before waiting and now observes
// current under writeMu. Any withdrawal, epoch change, source change,
// freshness change, or result older than want is rejected so a reader never
// receives an older flight's snapshot or pre-withdrawal data, while a reader
// whose own flight finished while ordinary batches appended stays linearizable.
func (c cachedBootstrapSnapshot) satisfiesCursor(want, current bootstrapCursor) bool {
	if c.cursor.sourceID != current.sourceID ||
		c.cursor.feedEpoch != current.feedEpoch ||
		c.cursor.layoutEpoch != current.layoutEpoch ||
		c.cursor.withdrawalDigest != current.withdrawalDigest ||
		c.cursor.freshness != current.freshness {
		return false
	}
	if c.cursor.sequence < want.sequence || c.cursor.sequence > current.sequence {
		return false
	}
	if c.cursor.sequence == want.sequence && c.cursor.feedChainHash != want.feedChainHash {
		return false
	}
	if c.cursor.sequence == current.sequence && c.cursor.feedChainHash != current.feedChainHash {
		return false
	}
	return true
}

// publicBootstrapFailureState tracks consecutive bootstrap build failures for
// one source so a persistently failing build backs off instead of restarting
// on every reader request. Guarded by bootstrapBuildMu.
type publicBootstrapFailureState struct {
	consecutive int
	lastAttempt time.Time
	lastErr     error
}

type publicMirrorRateWindow struct {
	StartedAt time.Time
	Count     int
}

type publicMirrorRateExpiry struct {
	ClientID  string
	StartedAt time.Time
}

// mirrorSSESubscriber represents one active anonymous SSE connection.
type mirrorSSESubscriber struct {
	sourceID  string
	ch        chan models.PublicFeedRecord
	resync    chan struct{}
	done      chan struct{}
	closed    bool
	truncated bool
	mu        sync.Mutex
}

// send delivers a record to the subscriber's channel. If the buffer is full,
// the oldest queued record is dropped and the subscriber is flagged truncated
// so the next read emits a truncation sentinel.
func (s *mirrorSSESubscriber) send(record models.PublicFeedRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	select {
	case s.ch <- record:
	default:
		select {
		case <-s.ch:
		default:
		}
		select {
		case s.ch <- record:
		default:
		}
		s.truncated = true
	}
}

func (s *mirrorSSESubscriber) consumeTruncated() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	truncated := s.truncated
	s.truncated = false
	return truncated
}

func (s *mirrorSSESubscriber) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	if s.done != nil {
		close(s.done)
	}
	close(s.ch)
}

// NewPublicMirrorServer creates a new reference mirror server with default
// limits over an open, verified store. The caller owns the store and closes
// it after the server stops. Source public keys are registered via
// RegisterSourceKey before starting ingest.
func NewPublicMirrorServer(logger *slog.Logger, store *PublicMirrorStore, cfg PublicMirrorConfig) (*PublicMirrorServer, error) {
	if store == nil {
		return nil, fmt.Errorf("public mirror: %w: store", constants.ErrMissingRequiredField)
	}
	trustedProxyNetworks, err := parseTrustedProxyCIDRs(cfg.TrustedProxyCIDRs)
	if err != nil {
		return nil, err
	}
	detailReleaseSeries := cfg.DetailReleaseSeries
	if detailReleaseSeries == 0 {
		detailReleaseSeries = constants.PublicDetailReleaseSeriesDefault
	}
	if detailReleaseSeries < 0 {
		return nil, fmt.Errorf("public mirror: detail release series %d: %w", detailReleaseSeries, constants.ErrPublicFeedDetailWindowConfig)
	}
	state, err := store.loadState(context.Background())
	if err != nil {
		return nil, fmt.Errorf("public mirror: load store: %w", err)
	}
	lifecycleCtx, lifecycleCancel := context.WithCancel(context.Background())
	return &PublicMirrorServer{
		logger:                   logger,
		store:                    store,
		activeSourceID:           state.activeSourceID,
		sources:                  state.sources,
		keys:                     state.keys,
		sseSubscribers:           make(map[*mirrorSSESubscriber]struct{}),
		maxSSEQueueSize:          constants.PublicFeedSSEQueueSize,
		maxSSEReplayRecords:      constants.PublicFeedSSEReplayMaxRecords,
		maxSSESubscribers:        constants.PublicFeedSSEMaxSubscribers,
		sseKeepalive:             time.Duration(constants.PublicFeedSSEKeepaliveSeconds) * time.Second,
		lifecycleCtx:             lifecycleCtx,
		lifecycleCancel:          lifecycleCancel,
		maxRetainedBatches:       constants.PublicFeedMirrorRetainedBatches,
		maxRetainedRecordBytes:   constants.PublicFeedMirrorRetainedRecordBytes,
		defaultPageSize:          20,
		maxPageSize:              500,
		now:                      time.Now,
		freshnessDelayed:         time.Duration(constants.PublicFeedFreshnessDelayedSeconds) * time.Second,
		freshnessStale:           time.Duration(constants.PublicFeedFreshnessStaleSeconds) * time.Second,
		freshnessOffline:         time.Duration(constants.PublicFeedFreshnessOfflineSeconds) * time.Second,
		anonymousRateMax:         constants.PublicFeedAnonymousRatePerWindow,
		anonymousRateWindow:      time.Duration(constants.PublicFeedAnonymousRateWindowSecs) * time.Second,
		anonymousRateClients:     make(map[string]publicMirrorRateWindow),
		anonymousRateExpirations: make([]publicMirrorRateExpiry, 0),
		trustedProxyNetworks:     trustedProxyNetworks,
		bootstrapCache:           make(map[string]cachedBootstrapSnapshot),
		detailReleaseSeries:      detailReleaseSeries,
	}, nil
}

// SetIngestAuthToken sets the shared secret for ingest authentication. If
// set, ingest requests must carry an Authorization: Bearer <token> header.
func (m *PublicMirrorServer) SetIngestAuthToken(token string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ingestAuthToken = token
}

// SetMaxSSEQueueSize sets the bounded SSE queue size per subscriber.
func (m *PublicMirrorServer) SetMaxSSEQueueSize(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.maxSSEQueueSize = n
}

// SetMaxSSEReplayRecords sets the bounded SSE backlog replay size per connect.
func (m *PublicMirrorServer) SetMaxSSEReplayRecords(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.maxSSEReplayRecords = n
}

// SetMaxSSESubscribers sets the maximum concurrent SSE connections admitted.
func (m *PublicMirrorServer) SetMaxSSESubscribers(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.maxSSESubscribers = n
}

// CloseStreams closes every active SSE subscriber, prevents new SSE or
// background bootstrap builds from starting, and joins in-flight builds so
// HTTP server shutdown drains cleanly before the store closes (INV-CODE-07).
func (m *PublicMirrorServer) CloseStreams() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.streamsClosed = true
	subscribers := make([]*mirrorSSESubscriber, 0, len(m.sseSubscribers))
	for sub := range m.sseSubscribers {
		subscribers = append(subscribers, sub)
		delete(m.sseSubscribers, sub)
	}
	m.mu.Unlock()
	for _, sub := range subscribers {
		sub.close()
	}
	m.bootstrapBuildMu.Lock()
	m.bootstrapClosed = true
	for _, flight := range m.bootstrapBuilds {
		flight.cancelAndMarkObsolete()
	}
	m.bootstrapBuilds = nil
	m.bootstrapBuildMu.Unlock()
	if m.lifecycleCancel != nil {
		m.lifecycleCancel()
	}
	m.bgWG.Wait()
}

func (m *PublicMirrorServer) addSSESubscriber(sourceID string) (*mirrorSSESubscriber, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.streamsClosed || len(m.sseSubscribers) >= m.maxSSESubscribers {
		return nil, false
	}
	queueSize := m.maxSSEQueueSize
	if queueSize <= 0 {
		queueSize = constants.PublicFeedSSEQueueSize
	}
	subscriber := &mirrorSSESubscriber{
		sourceID: sourceID,
		ch:       make(chan models.PublicFeedRecord, queueSize),
		resync:   make(chan struct{}, 1),
		done:     make(chan struct{}),
	}
	m.sseSubscribers[subscriber] = struct{}{}
	return subscriber, true
}

func (m *PublicMirrorServer) removeSSESubscriber(subscriber *mirrorSSESubscriber) {
	m.mu.Lock()
	delete(m.sseSubscribers, subscriber)
	m.mu.Unlock()
	subscriber.close()
}

// requestSnapshotResync asks every open SSE stream of one source to send a
// fresh snapshot, for state changes that append no record (such as dataset
// withdrawal).
func (m *PublicMirrorServer) requestSnapshotResync(sourceID string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for sub := range m.sseSubscribers {
		if sub.sourceID != sourceID {
			continue
		}
		select {
		case sub.resync <- struct{}{}:
		default:
		}
	}
}

func (m *PublicMirrorServer) SetMaxRetainedBatches(maxBatches int) error {
	if maxBatches <= 0 {
		return constants.ErrPublicFeedRetentionConfig
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.maxRetainedBatches = maxBatches
	return nil
}

func (m *PublicMirrorServer) SetMaxRetainedRecordBytes(maxBytes int64) error {
	if maxBytes <= 0 {
		return constants.ErrPublicFeedRetentionConfig
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.maxRetainedRecordBytes = maxBytes
	return nil
}

func (m *PublicMirrorServer) SetFreshnessWindows(delayed, stale, offline time.Duration) error {
	if delayed <= 0 || stale <= delayed || offline <= stale {
		return constants.ErrPublicFeedFreshnessConfig
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.freshnessDelayed = delayed
	m.freshnessStale = stale
	m.freshnessOffline = offline
	return nil
}

func (m *PublicMirrorServer) SetAnonymousReadRateLimit(maxRequests int, window time.Duration) error {
	if maxRequests <= 0 || window <= 0 {
		return constants.ErrPublicFeedRateLimitConfig
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.anonymousRateMax = maxRequests
	m.anonymousRateWindow = window
	m.anonymousRateClients = make(map[string]publicMirrorRateWindow)
	m.anonymousRateExpirations = nil
	m.anonymousRateExpiryHead = 0
	return nil
}

// activeSourceIDLocked returns the active source, falling back to the lowest
// known source ID. The caller holds m.mu.
func (m *PublicMirrorServer) activeSourceIDLocked() string {
	if m.activeSourceID != "" {
		return m.activeSourceID
	}
	active := ""
	for sourceID := range m.sources {
		if active == "" || sourceID < active {
			active = sourceID
		}
	}
	return active
}

// sourceView resolves a requested source (or the active source when empty)
// and returns its current immutable summary, nil when the mirror has none.
func (m *PublicMirrorServer) sourceView(requested string) (string, *PublicMirrorSourceSummary) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sourceID := requested
	if sourceID == "" {
		sourceID = m.activeSourceIDLocked()
	}
	return sourceID, m.sources[sourceID]
}

// RegisterSourceKey registers a public key for a source deployment. The
// mirror accepts batches signed by this key until it is revoked.
func (m *PublicMirrorServer) RegisterSourceKey(ctx context.Context, sourceID, keyID string, pubKey *mldsa.PublicKey) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	if _, ok := pqcrypto.IsMLDSA65PublicKey(pubKey); !ok {
		return constants.ErrPublicFeedKeyRegistration
	}
	registryID := publicMirrorKeyRegistryID(sourceID, keyID)
	key := pubKey
	if err := m.store.putSourceKey(ctx, registryID, key, sourceID); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := m.keys.clone()
	keys.Registry[registryID] = key
	m.keys = keys
	m.activeSourceID = sourceID
	return nil
}

// RevokeSourceKey revokes a signing key for a source deployment. Subsequent
// batches signed by the revoked key are rejected with revoked_key.
func (m *PublicMirrorServer) RevokeSourceKey(ctx context.Context, sourceID, keyID string) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	registryID := publicMirrorKeyRegistryID(sourceID, keyID)
	revokedAt := time.Now().UTC()
	if err := m.store.revokeKey(ctx, registryID, revokedAt); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := m.keys.clone()
	keys.Revoked[registryID] = revokedAt
	m.keys = keys
	return nil
}

// SetSourceFreshness sets the freshness label for a source deployment. Used
// by tests to simulate stale, stopped, or offline sources.
func (m *PublicMirrorServer) SetSourceFreshness(ctx context.Context, sourceID string, freshness models.CampaignFreshness) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	next := m.currentSourceSummary(sourceID)
	next.Freshness = freshness
	if err := m.store.putSourceSummary(ctx, next); err != nil {
		return err
	}
	m.mu.Lock()
	m.sources[sourceID] = &next
	m.mu.Unlock()
	return nil
}

// currentSourceSummary copies the current summary of one source, or a fresh
// summary when the mirror has none. The caller holds m.writeMu.
func (m *PublicMirrorServer) currentSourceSummary(sourceID string) PublicMirrorSourceSummary {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if current, ok := m.sources[sourceID]; ok {
		return *current
	}
	return newPublicMirrorSourceSummary(sourceID)
}

// computeBatchContentHash recomputes the SHA-256 content hash over the
// canonical batch fields (excluding signature). This must match the
// publisher's computation exactly.
func computeBatchContentHash(batch models.PublicFeedBatch) string {
	h := sha256.New()
	h.Write([]byte(batch.ProtocolVersion))
	h.Write([]byte(batch.SchemaVersion))
	h.Write([]byte(batch.SourceID))
	_, _ = fmt.Fprintf(h, "%d", batch.FirstSequence)
	_, _ = fmt.Fprintf(h, "%d", batch.LastSequence)
	h.Write([]byte(batch.PreviousBatchHash))
	for _, rh := range batch.RecordHashes {
		h.Write([]byte(rh))
	}
	h.Write([]byte(batch.GeneratedAt.UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(h.Sum(nil))
}

// verifyBatchSignature verifies the ML-DSA-65 signature over the content hash.
func verifyBatchSignature(batch models.PublicFeedBatch, pubKey *mldsa.PublicKey) error {
	computed := computeBatchContentHash(batch)
	if computed != batch.ContentHash {
		return constants.ErrPublicFeedContentHashMismatch
	}
	contentHashBytes, err := hex.DecodeString(batch.ContentHash)
	if err != nil {
		return fmt.Errorf("mirror: decode content hash: %w", err)
	}
	sigBytes, err := hex.DecodeString(batch.Signature)
	if err != nil {
		return fmt.Errorf("mirror: decode signature: %w", err)
	}
	if !pqcrypto.Verify(pubKey, contentHashBytes, sigBytes) {
		return constants.ErrPublicFeedSignatureInvalid
	}
	return nil
}

// validateBatch performs all ingest validation layers: signature, content
// hash, hash chain, sequence ordering, duplicate sequence, oversized batch,
// revoked key, unknown key, and record hash verification. Returns a typed
// rejection reason on failure. A batch identical to one already accepted
// validates cleanly so publisher retries are idempotent.
func (m *PublicMirrorServer) validateBatch(ctx context.Context, batch models.PublicFeedBatch) (models.PublicFeedIngestRejectionReason, error) {
	if len(batch.Records) == 0 {
		return models.PublicFeedIngestRejectionOversizedBatch, constants.ErrPublicFeedBatchEmpty
	}
	if len(batch.Records) > constants.PublicFeedBatchMaxRecords {
		return models.PublicFeedIngestRejectionOversizedBatch, constants.ErrPublicFeedBatchOversized
	}
	if batch.FirstSequence <= 0 || batch.LastSequence < batch.FirstSequence || batch.LastSequence-batch.FirstSequence+1 != int64(len(batch.Records)) || len(batch.RecordHashes) != len(batch.Records) {
		return models.PublicFeedIngestRejectionSequenceOutOfOrder, constants.ErrPublicFeedSequenceOutOfOrder
	}
	var totalBytes int
	for _, r := range batch.Records {
		totalBytes += len(r.RecordBytes)
	}
	if totalBytes > constants.PublicFeedBatchMaxBytes {
		return models.PublicFeedIngestRejectionOversizedBatch, constants.ErrPublicFeedBatchOversized
	}

	m.mu.RLock()
	keys := m.keys
	summary := m.sources[batch.SourceID]
	m.mu.RUnlock()
	registryID := publicMirrorKeyRegistryID(batch.SourceID, batch.SigningKeyID)
	pubKey, keyKnown := keys.Registry[registryID]
	_, isRevoked := keys.Revoked[registryID]

	if !keyKnown {
		return models.PublicFeedIngestRejectionUnknownKey, constants.ErrPublicFeedUnknownKey
	}

	if err := verifyBatchSignature(batch, pubKey); err != nil {
		if err == constants.ErrPublicFeedContentHashMismatch {
			return models.PublicFeedIngestRejectionHashChainMismatch, err
		}
		return models.PublicFeedIngestRejectionSignatureInvalid, err
	}

	// Verify each record hash.
	for index, r := range batch.Records {
		if r.Sequence != batch.FirstSequence+int64(index) || r.RecordHash != batch.RecordHashes[index] {
			return models.PublicFeedIngestRejectionSequenceOutOfOrder, constants.ErrPublicFeedSequenceOutOfOrder
		}
		computed := sha256.Sum256([]byte(r.RecordBytes))
		if hex.EncodeToString(computed[:]) != r.RecordHash {
			return models.PublicFeedIngestRejectionSignatureInvalid, constants.ErrPublicFeedRecordHashMismatch
		}
		if err := publicdisclosure.ValidatePublicFeedRecord(r.RecordType, []byte(r.RecordBytes)); err != nil {
			return models.PublicFeedIngestRejectionSignatureInvalid, fmt.Errorf("public mirror: validate record: %w", err)
		}
	}
	if _, err := validatePublicKeyRevocations(batch, keys); err != nil {
		return models.PublicFeedIngestRejectionSignatureInvalid, err
	}

	// A batch at or below the high-water mark is a retry when it matches the
	// retained batch at the same position, else equivocation or a duplicate.
	var accepted publicMirrorBatchHeader
	var acceptedFound bool
	if summary != nil && batch.FirstSequence <= summary.HighWaterSequence {
		header, found, err := m.store.batchHeader(ctx, batch.SourceID, batch.FirstSequence)
		if err != nil {
			return models.PublicFeedIngestRejectionSignatureInvalid, err
		}
		accepted, acceptedFound = header, found && header.LastSequence == batch.LastSequence
		if acceptedFound && accepted.ContentHash == batch.ContentHash {
			return "", nil
		}
	}
	if isRevoked {
		return models.PublicFeedIngestRejectionRevokedKey, constants.ErrPublicFeedRevokedKey
	}

	// Sequence and hash chain validation.
	if summary != nil && batch.FirstSequence <= summary.HighWaterSequence {
		if acceptedFound {
			return models.PublicFeedIngestRejectionEquivocation, constants.ErrPublicFeedEquivocation
		}
		return models.PublicFeedIngestRejectionDuplicateSequence, constants.ErrPublicFeedDuplicateSequence
	}
	if summary != nil && batch.PreviousBatchHash != summary.FeedChainHash {
		return models.PublicFeedIngestRejectionHashChainMismatch, constants.ErrPublicFeedHashChainMismatch
	}
	if summary == nil && batch.PreviousBatchHash != constants.PublicFeedZeroHashHex {
		return models.PublicFeedIngestRejectionHashChainMismatch, constants.ErrPublicFeedHashChainMismatch
	}

	return "", nil
}

func validatePublicKeyRevocations(batch models.PublicFeedBatch, keys PublicMirrorKeys) ([]models.PublicKeyRevocationRecord, error) {
	revocations := make([]models.PublicKeyRevocationRecord, 0, 1)
	for _, record := range batch.Records {
		if record.RecordType != models.PublicFeedRecordTypeKeyRevocation {
			continue
		}
		if len(revocations) != 0 {
			return nil, constants.ErrPublicFeedKeyRevocation
		}
		decoder := json.NewDecoder(strings.NewReader(record.RecordBytes))
		decoder.DisallowUnknownFields()
		var revocation models.PublicKeyRevocationRecord
		if err := decoder.Decode(&revocation); err != nil {
			return nil, fmt.Errorf("%w: decode: %v", constants.ErrPublicFeedKeyRevocation, err)
		}
		var trailing json.RawMessage
		if err := decoder.Decode(&trailing); err != io.EOF {
			return nil, fmt.Errorf("%w: trailing JSON", constants.ErrPublicFeedKeyRevocation)
		}
		if revocation.SourceID != batch.SourceID || revocation.RevokedKeyID != batch.SigningKeyID || revocation.NewKeyID == "" || revocation.NewKeyID == revocation.RevokedKeyID || revocation.RevokedAt.IsZero() {
			return nil, constants.ErrPublicFeedKeyRevocation
		}
		oldKey, oldKeyKnown := keys.Registry[publicMirrorKeyRegistryID(revocation.SourceID, revocation.RevokedKeyID)]
		_, newKeyKnown := keys.Registry[publicMirrorKeyRegistryID(revocation.SourceID, revocation.NewKeyID)]
		if !oldKeyKnown || !newKeyKnown {
			return nil, constants.ErrPublicFeedKeyRevocation
		}
		signature, err := hex.DecodeString(revocation.RevocationSignature)
		if err != nil || len(signature) != pqcrypto.SignatureSize {
			return nil, constants.ErrPublicFeedKeyRevocation
		}
		signingBytes, err := publicKeyRevocationSigningBytes(revocation)
		if err != nil || !pqcrypto.Verify(oldKey, signingBytes, signature) {
			return nil, constants.ErrPublicFeedKeyRevocation
		}
		revocations = append(revocations, revocation)
	}
	return revocations, nil
}

// sourceFreshness derives one source's freshness label. The caller must not
// hold m.mu.
func (m *PublicMirrorServer) sourceFreshness(summary *PublicMirrorSourceSummary) models.CampaignFreshness {
	if summary.Freshness == models.CampaignFreshnessIntentionallyStopped || summary.Freshness == models.CampaignFreshnessSafetyStopped {
		return summary.Freshness
	}
	if summary.LastAcceptedAt.IsZero() {
		return models.CampaignFreshnessSourceOffline
	}
	m.mu.RLock()
	delayed, stale, offline := m.freshnessDelayed, m.freshnessStale, m.freshnessOffline
	m.mu.RUnlock()
	age := m.now().UTC().Sub(summary.LastAcceptedAt)
	switch {
	case age >= offline:
		return models.CampaignFreshnessSourceOffline
	case age >= stale:
		return models.CampaignFreshnessStale
	case age >= delayed:
		return models.CampaignFreshnessDelayed
	default:
		return models.CampaignFreshnessActive
	}
}

// acceptBatch durably appends a validated batch. Re-submitting an accepted
// batch is a no-op.
func (m *PublicMirrorServer) acceptBatch(ctx context.Context, batch models.PublicFeedBatch) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.mu.RLock()
	keys := m.keys
	maxRetainedBatches := m.maxRetainedBatches
	maxRetainedRecordBytes := m.maxRetainedRecordBytes
	m.mu.RUnlock()
	revocations, err := validatePublicKeyRevocations(batch, keys)
	if err != nil {
		return err
	}
	next := m.currentSourceSummary(batch.SourceID)
	if batch.FirstSequence <= next.HighWaterSequence {
		header, found, err := m.store.batchHeader(ctx, batch.SourceID, batch.FirstSequence)
		if err != nil {
			return err
		}
		if found && header.LastSequence == batch.LastSequence && header.ContentHash == batch.ContentHash {
			return nil
		}
	}
	if batch.FirstSequence != next.HighWaterSequence+1 || batch.PreviousBatchHash != next.FeedChainHash {
		return constants.ErrPublicFeedHashChainMismatch
	}
	next.HighWaterSequence = batch.LastSequence
	next.FeedChainHash = batch.ContentHash
	next.BatchCount++
	next.RetainedBatchCount++
	next.RetainedRecordCount += len(batch.Records)
	for _, r := range batch.Records {
		next.RetainedRecordBytes += int64(len(r.RecordBytes))
	}
	next.LastAcceptedAt = m.now().UTC()
	next.Freshness = models.CampaignFreshnessActive
	stored, err := m.store.appendBatch(ctx, batch, next, revocations, maxRetainedBatches, maxRetainedRecordBytes)
	if err != nil {
		return err
	}
	if idx := m.snapshotIndex[batch.SourceID]; idx != nil {
		if idx.feedEpoch == m.layout.feedWithdrawalVersion && idx.sequence == batch.FirstSequence-1 {
			if err := idx.applyRecords(batch.Records, stored.WithdrawnDatasetIDs); err != nil {
				delete(m.snapshotIndex, batch.SourceID)
			} else {
				idx.sequence = batch.LastSequence
			}
		} else {
			delete(m.snapshotIndex, batch.SourceID)
		}
	}

	m.mu.Lock()
	m.sources[batch.SourceID] = &stored
	if len(revocations) > 0 {
		updated := m.keys.clone()
		for _, revocation := range revocations {
			updated.Revoked[publicMirrorKeyRegistryID(revocation.SourceID, revocation.RevokedKeyID)] = revocation.RevokedAt
		}
		m.keys = updated
	}
	subscribers := make([]*mirrorSSESubscriber, 0, len(m.sseSubscribers))
	for sub := range m.sseSubscribers {
		if sub.sourceID == batch.SourceID {
			subscribers = append(subscribers, sub)
		}
	}
	m.mu.Unlock()
	if len(subscribers) > 0 {
		for _, record := range batch.Records {
			if mirrorRecordWithdrawn(stored.WithdrawnDatasetIDs, record) {
				continue
			}
			for _, sub := range subscribers {
				sub.send(record)
			}
		}
	}
	return nil
}

// IngestHandler returns the handler for the private ingest listener. It serves
// only the token-authenticated publisher routes: batch ingest, source key
// registration, proof ingest, and the proof root lookup. No anonymous read
// route is mounted here, and ingest routes never carry CORS headers.
func (m *PublicMirrorServer) IngestHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/ingest", m.handleIngest)
	mux.HandleFunc("/keys/register", m.handleKeyRegistration)
	mux.HandleFunc("/proof-ingest", m.handleProofIngest)
	mux.HandleFunc("/proof-root", m.handleProofRoot)
	return mux
}

// PublicHandler returns the handler for the public read listener. It serves
// only the anonymous read routes (rate limited, CORS enabled); no ingest or
// mutation route is mounted here.
func (m *PublicMirrorServer) PublicHandler() http.Handler {
	return m.withCORS(m.publicReadMux())
}

func (m *PublicMirrorServer) publicReadMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/bootstrap", m.handleBootstrap)
	mux.Handle("/snapshot", m.withGzip(http.HandlerFunc(m.handleSnapshot)))
	mux.Handle("/history", m.withGzip(http.HandlerFunc(m.handleHistory)))
	mux.HandleFunc("/stream", m.handleStream)
	mux.HandleFunc("/"+constants.PublicLayoutRunsPrefix, m.handleLayoutArtifact)
	mux.HandleFunc("/"+constants.PublicLayoutFixturesPrefix, m.handleLayoutArtifact)
	mux.HandleFunc("/"+constants.PublicLayoutPointerKey, m.handleLayoutPointer)
	mux.HandleFunc("/"+constants.PublicLayoutReadModelPrefix, m.handleLayoutReadModel)
	mux.HandleFunc("/"+constants.PublicLayoutHistoryPrefix, m.handleLayoutHistory)
	mux.HandleFunc("/"+constants.PublicLayoutLiveStatusKey, m.handleLayoutLiveStatus)
	mux.HandleFunc("/"+constants.PublicLayoutLiveRunsPrefix, m.handleLayoutLiveRun)
	return mux
}

type gzipResponseWriter struct {
	http.ResponseWriter
	writer      *gzip.Writer
	statusCode  int
	wroteHeader bool
}

func (w *gzipResponseWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.statusCode = code
	w.wroteHeader = true
	if code == http.StatusNotModified || code == http.StatusNoContent {
		w.Header().Del("Content-Encoding")
		w.ResponseWriter.WriteHeader(code)
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *gzipResponseWriter) Write(body []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.statusCode == http.StatusNotModified || w.statusCode == http.StatusNoContent {
		return 0, nil
	}
	return w.writer.Write(body)
}

func (m *PublicMirrorServer) withGzip(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add(constants.HeaderVary, "Accept-Encoding")
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		writer := gzip.NewWriter(w)
		gw := &gzipResponseWriter{ResponseWriter: w, writer: writer}
		next.ServeHTTP(gw, r)
		if gw.statusCode != http.StatusNotModified && gw.statusCode != http.StatusNoContent {
			if err := writer.Close(); err != nil {
				m.logResponseError("mirror: close gzip response", err)
			}
		}
	})
}

func publicMirrorAnonymousReadPath(requestPath string) bool {
	switch requestPath {
	case "/bootstrap", "/snapshot", "/history", "/stream":
		return true
	default:
		return publicMirrorLayoutReadPath(requestPath)
	}
}

func parseTrustedProxyCIDRs(values []string) ([]*net.IPNet, error) {
	networks := make([]*net.IPNet, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			return nil, fmt.Errorf("public mirror: trusted proxy CIDR is empty: %w", constants.ErrPublicFeedTrustedProxyConfig)
		}
		_, network, err := net.ParseCIDR(value)
		if err != nil {
			return nil, fmt.Errorf("public mirror: parse trusted proxy CIDR %q: %w: %v", value, constants.ErrPublicFeedTrustedProxyConfig, err)
		}
		networks = append(networks, network)
	}
	return networks, nil
}

func (m *PublicMirrorServer) publicMirrorClientID(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	remoteIP := net.ParseIP(host)
	if remoteIP != nil && m.isTrustedProxy(remoteIP) {
		connectingIPs := r.Header.Values("CF-Connecting-IP")
		if len(connectingIPs) == 1 {
			connectingIP := net.ParseIP(strings.TrimSpace(connectingIPs[0]))
			if isValidPublicMirrorClientIP(connectingIP) {
				return connectingIP.String()
			}
		}
	}
	return host
}

func (m *PublicMirrorServer) isTrustedProxy(remoteIP net.IP) bool {
	for _, network := range m.trustedProxyNetworks {
		if network.Contains(remoteIP) {
			return true
		}
	}
	return false
}

func isValidPublicMirrorClientIP(ip net.IP) bool {
	return ip != nil && ip.IsGlobalUnicast() && !ip.IsLoopback() && !ip.IsUnspecified() && !ip.IsMulticast()
}

func (m *PublicMirrorServer) allowAnonymousRead(r *http.Request) bool {
	host := m.publicMirrorClientID(r)
	// Rate windows live only in memory. Keep the monotonic clock reading so a
	// wall-clock correction cannot hold a client inside an expired window.
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireAnonymousRateWindows(now)
	window, ok := m.anonymousRateClients[host]
	if ok && !now.Before(window.StartedAt.Add(m.anonymousRateWindow)) {
		delete(m.anonymousRateClients, host)
		ok = false
	}
	if !ok {
		if len(m.anonymousRateClients) >= constants.PublicFeedAnonymousRateMaxClients {
			return false
		}
		window = publicMirrorRateWindow{StartedAt: now, Count: 1}
		m.anonymousRateClients[host] = window
		m.anonymousRateExpirations = append(m.anonymousRateExpirations, publicMirrorRateExpiry{ClientID: host, StartedAt: now})
		return true
	}
	if window.Count >= m.anonymousRateMax {
		return false
	}
	window.Count++
	m.anonymousRateClients[host] = window
	return true
}

func (m *PublicMirrorServer) expireAnonymousRateWindows(now time.Time) {
	for m.anonymousRateExpiryHead < len(m.anonymousRateExpirations) {
		expiry := m.anonymousRateExpirations[m.anonymousRateExpiryHead]
		if now.Before(expiry.StartedAt.Add(m.anonymousRateWindow)) {
			break
		}
		m.anonymousRateExpiryHead++
		window, ok := m.anonymousRateClients[expiry.ClientID]
		if ok && window.StartedAt.Equal(expiry.StartedAt) {
			delete(m.anonymousRateClients, expiry.ClientID)
		}
	}
	if m.anonymousRateExpiryHead == 0 {
		return
	}
	if m.anonymousRateExpiryHead*2 < len(m.anonymousRateExpirations) && m.anonymousRateExpiryHead < 1024 {
		return
	}
	remaining := m.anonymousRateExpirations[m.anonymousRateExpiryHead:]
	m.anonymousRateExpirations = append([]publicMirrorRateExpiry(nil), remaining...)
	m.anonymousRateExpiryHead = 0
}

// withCORS wraps the handler with CORS headers for anonymous read endpoints
// only. Ingest routes are server-to-server and never carry CORS headers.
func (m *PublicMirrorServer) withCORS(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if publicMirrorAnonymousReadPath(r.URL.Path) {
			w.Header().Set(constants.HeaderAccessControlAllowOrigin, "*")
			w.Header().Set(constants.HeaderAccessControlAllowMethods, "GET, OPTIONS")
			w.Header().Set(constants.HeaderAccessControlAllowHeaders, constants.HeaderContentType+", "+constants.HeaderLastEventID+", If-None-Match")
			w.Header().Set("Access-Control-Expose-Headers", "ETag")
			w.Header().Set(constants.HeaderAccessControlMaxAge, "86400")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodGet && publicMirrorAnonymousReadPath(r.URL.Path) && !m.allowAnonymousRead(r) {
			w.Header().Set("Retry-After", strconv.Itoa(int(m.anonymousRateWindow.Seconds())))
			http.Error(w, constants.ErrPublicFeedRateLimited.Error(), http.StatusTooManyRequests)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// ingestAuthorized checks the request's bearer token against the configured
// ingest token. An unconfigured token rejects every request: the mirror never
// admits ingest or proof traffic without a shared secret.
func (m *PublicMirrorServer) ingestAuthorized(r *http.Request) error {
	m.mu.RLock()
	token := m.ingestAuthToken
	m.mu.RUnlock()
	if token == "" {
		m.logger.Warn("mirror: ingest token is not configured; rejecting request", "path", r.URL.Path)
		return fmt.Errorf("mirror ingest: %w", constants.ErrPublicFeedIngestTokenRequired)
	}
	provided := r.Header.Get(constants.HeaderAuthorization)
	expected := constants.BearerScheme + token
	if subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
		return constants.ErrPublicFeedIngestUnauthorized
	}
	return nil
}

func (m *PublicMirrorServer) handleKeyRegistration(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := m.ingestAuthorized(r); err != nil {
		m.writeJSON(w, http.StatusUnauthorized, models.PublicKeyRegistrationResponse{Accepted: false})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, constants.PublicFeedKeyRegistrationMaxBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request models.PublicKeyRegistrationRequest
	if err := decoder.Decode(&request); err != nil {
		m.writeJSON(w, http.StatusBadRequest, models.PublicKeyRegistrationResponse{Accepted: false})
		return
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		m.writeJSON(w, http.StatusBadRequest, models.PublicKeyRegistrationResponse{Accepted: false})
		return
	}
	if err := m.admitSourceKey(r.Context(), request); err != nil {
		m.logger.Warn("mirror: key registration rejected", "source_id", request.SourceID, "error", err)
		m.writeJSON(w, http.StatusBadRequest, models.PublicKeyRegistrationResponse{Accepted: false})
		return
	}
	m.writeJSON(w, http.StatusOK, models.PublicKeyRegistrationResponse{Accepted: true})
}

func (m *PublicMirrorServer) admitSourceKey(ctx context.Context, request models.PublicKeyRegistrationRequest) error {
	publicKey, err := pqcrypto.ParsePublicKeyHex(request.PublicKey)
	if err != nil || request.SourceID == "" || request.CurrentKeyID == "" || request.NewKeyID == "" || request.NewKeyID == request.CurrentKeyID {
		return constants.ErrPublicFeedKeyRegistration
	}
	if request.NewKeyID != pqcrypto.KeyID(publicKey) {
		return constants.ErrPublicFeedKeyRegistration
	}
	signature, err := hex.DecodeString(request.Signature)
	if err != nil || len(signature) != pqcrypto.SignatureSize {
		return constants.ErrPublicFeedKeyRegistration
	}
	signingBytes, err := publicKeyRegistrationSigningBytes(request)
	if err != nil {
		return fmt.Errorf("%w: encode request: %v", constants.ErrPublicFeedKeyRegistration, err)
	}
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.mu.RLock()
	keys := m.keys
	m.mu.RUnlock()
	currentRegistryID := publicMirrorKeyRegistryID(request.SourceID, request.CurrentKeyID)
	currentKey, ok := keys.Registry[currentRegistryID]
	if !ok || !pqcrypto.Verify(currentKey, signingBytes, signature) {
		return constants.ErrPublicFeedKeyRegistration
	}
	newRegistryID := publicMirrorKeyRegistryID(request.SourceID, request.NewKeyID)
	if existing, exists := keys.Registry[newRegistryID]; exists {
		if !existing.Equal(publicKey) {
			return constants.ErrPublicFeedEquivocation
		}
		return nil
	}
	if _, revoked := keys.Revoked[currentRegistryID]; revoked {
		return constants.ErrPublicFeedRevokedKey
	}
	key := publicKey
	if err := m.store.putSourceKey(ctx, newRegistryID, key, ""); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	updated := m.keys.clone()
	updated.Registry[newRegistryID] = key
	m.keys = updated
	return nil
}

// sourceIngestResponse reports one source's accepted chain position.
func (m *PublicMirrorServer) sourceIngestResponse(sourceID string, resp models.PublicIngestResponse) models.PublicIngestResponse {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if summary := m.sources[sourceID]; summary != nil {
		resp.SourceID = sourceID
		resp.HighWaterSequence = summary.HighWaterSequence
		resp.FeedChainHash = summary.FeedChainHash
		resp.BatchCount = summary.BatchCount
	}
	return resp
}

// handleIngest handles POST /ingest — the authenticated ingest endpoint.
func (m *PublicMirrorServer) handleIngest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Authenticate.
	if err := m.ingestAuthorized(r); err != nil {
		resp := models.PublicIngestResponse{Accepted: false, RejectionReason: models.PublicFeedIngestRejectionSignatureInvalid}
		m.writeJSON(w, http.StatusUnauthorized, resp)
		return
	}

	var req models.PublicIngestRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		resp := models.PublicIngestResponse{Accepted: false, RejectionReason: models.PublicFeedIngestRejectionSignatureInvalid}
		m.writeJSON(w, http.StatusBadRequest, resp)
		return
	}

	reason, err := m.validateBatch(r.Context(), req.Batch)
	if err != nil {
		m.logger.Warn("mirror: ingest rejected", "source_id", req.Batch.SourceID, "reason", reason, "error", err)
		resp := m.sourceIngestResponse(req.Batch.SourceID, models.PublicIngestResponse{Accepted: false, RejectionReason: reason})
		m.writeJSON(w, http.StatusOK, resp)
		return
	}

	if err := m.acceptBatch(r.Context(), req.Batch); err != nil {
		m.logger.Error("mirror: persist accepted batch", "source_id", req.Batch.SourceID, "error", err)
		resp := models.PublicIngestResponse{Accepted: false}
		m.writeJSON(w, http.StatusInternalServerError, resp)
		return
	}

	m.writeJSON(w, http.StatusOK, m.sourceIngestResponse(req.Batch.SourceID, models.PublicIngestResponse{Accepted: true}))
}

func (m *PublicMirrorServer) handleProofIngest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := m.ingestAuthorized(r); err != nil {
		m.writeJSON(w, http.StatusUnauthorized, models.PublicProofIngestResponse{Accepted: false})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, constants.PublicFeedProofIngestMaxBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request models.PublicProofIngestRequest
	if err := decoder.Decode(&request); err != nil {
		m.writeJSON(w, http.StatusBadRequest, models.PublicProofIngestResponse{Accepted: false})
		return
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); err != io.EOF {
		m.writeJSON(w, http.StatusBadRequest, models.PublicProofIngestResponse{Accepted: false})
		return
	}
	if err := m.storeProofPackage(r.Context(), request); err != nil {
		var missing *publicProofMissingArtifactsError
		if errors.As(err, &missing) {
			m.writeJSON(w, http.StatusBadRequest, models.PublicProofIngestResponse{Accepted: false, MissingArtifactIDs: missing.artifactIDs})
			return
		}
		m.logger.Warn("mirror: proof ingest rejected", "source_id", request.SourceID, "error", err)
		m.writeJSON(w, http.StatusBadRequest, models.PublicProofIngestResponse{Accepted: false})
		return
	}
	root := request.Manifest.ProofRootSHA256
	if request.Segment != nil {
		root = request.Segment.ProofRootSHA256
	}
	m.writeJSON(w, http.StatusOK, models.PublicProofIngestResponse{
		Accepted:      true,
		ArtifactCount: len(request.Artifacts),
		ProofRoot:     root,
	})
}

// publicProofMissingArtifactsError names the manifest artifacts a proof
// ingest neither carried inline nor found stored, so the publisher can resend
// exactly those.
type publicProofMissingArtifactsError struct {
	artifactIDs []string
}

func (e *publicProofMissingArtifactsError) Error() string {
	return fmt.Sprintf("%v: %d artifacts", constants.ErrPublicFeedProofArtifactsMissing, len(e.artifactIDs))
}

func (e *publicProofMissingArtifactsError) Unwrap() error {
	return constants.ErrPublicFeedProofArtifactsMissing
}

// storeProofPackage verifies a signed proof manifest or segment and the artifacts it
// carries inline, then stores them.
func (m *PublicMirrorServer) storeProofPackage(ctx context.Context, request models.PublicProofIngestRequest) error {
	if request.Segment != nil {
		if request.Manifest.SchemaVersion != "" {
			return constants.ErrPublicFeedProofSegmentInvalid
		}
		return m.storeProofSegment(ctx, request.SourceID, *request.Segment, request.Artifacts)
	}
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.mu.RLock()
	keys := m.keys
	m.mu.RUnlock()
	if index, _, err := m.store.proofSegmentHead(ctx, request.SourceID, 0); err != nil {
		return err
	} else if index != 0 {
		return constants.ErrPublicFeedProofSegmentInvalid
	}

	manifest := request.Manifest
	if err := validatePublicProofManifest(request.SourceID, manifest, keys, true); err != nil {
		return err
	}
	if len(request.Artifacts) > manifest.ArtifactCount {
		return constants.ErrPublicFeedProofCatalogMismatch
	}
	artifactIDs := make([]string, len(manifest.Artifacts))
	for index, entry := range manifest.Artifacts {
		artifactIDs[index] = entry.ArtifactID
	}
	storedSizes, err := m.store.proofArtifactSizes(ctx, artifactIDs)
	if err != nil {
		return err
	}
	if err := validatePublicProofEntryList(manifest.Artifacts, request.Artifacts, storedSizes); err != nil {
		return err
	}
	if err := m.store.putProofPackage(ctx, request.SourceID, manifest, request.Artifacts, storedSizes); err != nil {
		return err
	}
	// A full manifest can remove artifacts without a withdrawal segment.
	// Invalidate layout read models and flights while retaining the feed snapshot index.
	m.discardLayoutReadModels()
	return nil
}

func (m *PublicMirrorServer) storeProofSegment(ctx context.Context, sourceID string, segment models.PublicProofManifestSegment, artifacts []models.PublicProofIngestArtifact) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.mu.RLock()
	keys := m.keys
	m.mu.RUnlock()

	if err := validatePublicProofSegment(sourceID, segment, keys, true); err != nil {
		return err
	}

	lastIndex, lastRoot, err := m.store.proofSegmentHead(ctx, sourceID, 0)
	if err != nil {
		return err
	}
	if segment.SegmentIndex <= lastIndex {
		_, existingRoot, err := m.store.proofSegmentHead(ctx, sourceID, segment.SegmentIndex)
		if err != nil {
			return err
		}
		if existingRoot == segment.ProofRootSHA256 {
			return nil
		}
		return constants.ErrPublicFeedProofSegmentEquivocation
	}
	if segment.SegmentIndex != lastIndex+1 {
		return constants.ErrPublicFeedProofSegmentOutOfOrder
	}
	if segment.PreviousRoot != lastRoot {
		return constants.ErrPublicFeedProofSegmentLinkMismatch
	}

	artifactIDs := make([]string, len(segment.Entries))
	for index, entry := range segment.Entries {
		artifactIDs[index] = entry.ArtifactID
	}
	storedSizes, err := m.store.proofArtifactSizes(ctx, artifactIDs)
	if err != nil {
		return err
	}
	if err := validatePublicProofEntryList(segment.Entries, artifacts, storedSizes); err != nil {
		return err
	}
	if err := m.store.putProofSegment(ctx, sourceID, segment, artifacts, storedSizes); err != nil {
		return err
	}
	if len(segment.WithdrawnArtifactIDs) > 0 {
		m.discardLayoutReadModels()
	}
	return nil
}

func validatePublicProofSegment(sourceID string, segment models.PublicProofManifestSegment, keys PublicMirrorKeys, rejectRevoked bool) error {
	keyRegistryID := publicMirrorKeyRegistryID(sourceID, segment.SigningKeyID)
	if _, revoked := keys.Revoked[keyRegistryID]; rejectRevoked && revoked {
		return constants.ErrPublicFeedRevokedKey
	}
	key, ok := keys.Registry[keyRegistryID]
	if !ok {
		return constants.ErrPublicFeedUnknownKey
	}
	return models.VerifyPublicProofSegment(sourceID, segment, key)
}

// validatePublicProofManifest verifies a proof manifest's shape, signing key,
// recomputed proof root, and root signature.
func validatePublicProofManifest(sourceID string, manifest models.PublicProofManifest, keys PublicMirrorKeys, rejectRevoked bool) error {
	if sourceID == "" || !manifest.VerificationOK || manifest.SegmentIndex != 0 || manifest.SchemaVersion != constants.PublicProofManifestSchemaVersion {
		return constants.ErrPublicFeedProofManifestInvalid
	}
	if manifest.ArtifactCount <= 0 || manifest.ArtifactCount > constants.PublicFeedProofMaxArtifacts || manifest.ArtifactCount != len(manifest.Artifacts) {
		return constants.ErrPublicFeedProofCatalogMismatch
	}
	keyRegistryID := publicMirrorKeyRegistryID(sourceID, manifest.SigningKeyID)
	if _, revoked := keys.Revoked[keyRegistryID]; rejectRevoked && revoked {
		return constants.ErrPublicFeedRevokedKey
	}
	key, ok := keys.Registry[keyRegistryID]
	if !ok {
		return constants.ErrPublicFeedUnknownKey
	}
	computedRoot := computePublicProofRootHash(manifest)
	if computedRoot != manifest.ProofRootSHA256 {
		return constants.ErrPublicFeedProofManifestInvalid
	}
	rootBytes, err := hex.DecodeString(manifest.ProofRootSHA256)
	if err != nil || len(rootBytes) != sha256.Size {
		return constants.ErrPublicFeedProofManifestInvalid
	}
	signature, err := hex.DecodeString(manifest.Signature)
	if err != nil || !pqcrypto.Verify(key, rootBytes, signature) {
		return constants.ErrPublicFeedSignatureInvalid
	}
	return nil
}

func validatePublicProofEntryList(entries []models.PublicProofCatalogEntry, inline []models.PublicProofIngestArtifact, storedSizes map[string]int64) error {
	inlineArtifacts := make(map[string][]byte, len(inline))
	for _, artifact := range inline {
		if artifact.ArtifactID == "" {
			return constants.ErrPublicFeedProofHashMismatch
		}
		if _, duplicate := inlineArtifacts[artifact.ArtifactID]; duplicate {
			return constants.ErrPublicFeedProofCatalogMismatch
		}
		inlineArtifacts[artifact.ArtifactID] = artifact.Content
	}
	referenced := make(map[string]bool, len(entries))
	var missing []string
	for _, entry := range entries {
		if referenced[entry.ArtifactID] || !validPublicProofArtifactID(entry.ArtifactID) || entry.ByteSize < 0 {
			return constants.ErrPublicFeedProofCatalogMismatch
		}
		if entry.Classification != models.PublicFeedProofClassificationPublicSafe || entry.ArtifactID != entry.SHA256 {
			return constants.ErrPublicFeedProofCatalogMismatch
		}
		if !safePublicProofFilename(entry.Filename) || entry.ImmutableURL != "/proofs/"+entry.ArtifactID {
			return constants.ErrPublicFeedProofPathTraversal
		}
		referenced[entry.ArtifactID] = true
		content, ok := inlineArtifacts[entry.ArtifactID]
		if !ok {
			size, stored := storedSizes[entry.ArtifactID]
			if !stored {
				missing = append(missing, entry.ArtifactID)
				continue
			}
			if size > constants.PublicFeedMaxArtifactBytes || size != entry.ByteSize {
				return constants.ErrPublicFeedProofSizeMismatch
			}
			continue
		}
		if len(content) > constants.PublicFeedMaxArtifactBytes || int64(len(content)) != entry.ByteSize {
			return constants.ErrPublicFeedProofSizeMismatch
		}
		hash := sha256.Sum256(content)
		if entry.SHA256 != hex.EncodeToString(hash[:]) {
			return constants.ErrPublicFeedProofHashMismatch
		}
	}
	for artifactID := range inlineArtifacts {
		if !referenced[artifactID] {
			return constants.ErrPublicFeedProofCatalogMismatch
		}
	}
	if len(missing) > 0 {
		return &publicProofMissingArtifactsError{artifactIDs: missing}
	}
	return nil
}

func safePublicProofFilename(filename string) bool {
	if filename == "" || path.IsAbs(filename) || strings.Contains(filename, "\\") {
		return false
	}
	cleaned := path.Clean(filename)
	return cleaned == filename && cleaned != "." && cleaned != ".." && path.Base(cleaned) == cleaned
}

// writeStoreUnavailable reports a mirror store read failure as a 500. A read
// whose client canceled it is logged at debug and answered with nothing.
func (m *PublicMirrorServer) writeStoreUnavailable(w http.ResponseWriter, r *http.Request, message string, err error) {
	// A read the client abandoned did not fail in the store: there is no one
	// to answer, and it is not an operational error.
	if errors.Is(err, context.Canceled) && errors.Is(r.Context().Err(), context.Canceled) {
		m.logger.Debug(message+": client canceled the request", "path", r.URL.Path)
		return
	}
	m.logger.Error(message, "error", err)
	http.Error(w, "mirror store unavailable", http.StatusInternalServerError)
}

// handleBootstrap handles GET /bootstrap — the coherent current read model.
func (m *PublicMirrorServer) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cached, err := m.currentBootstrapCached(r.Context(), r.URL.Query().Get("source"))
	if err != nil {
		m.writeStoreUnavailable(w, r, "mirror: read current snapshot", err)
		return
	}
	w.Header().Set(constants.HeaderVary, "Accept-Encoding")
	w.Header().Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)
	w.Header().Set(constants.HeaderCacheControl, "public, max-age=0, must-revalidate")
	if cached.etag != "" {
		w.Header().Set("ETag", cached.etag)
		if ifNoneMatch := r.Header.Get("If-None-Match"); ifNoneMatch != "" && strings.Trim(ifNoneMatch, "W/") == strings.Trim(cached.etag, "W/") {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	body := cached.jsonBytes
	if strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		body = cached.gzipBytes
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(body); err != nil {
		m.logResponseError("mirror: write bootstrap response", err)
	}
}

// currentBootstrap returns the decoded view for internal callers.
func (m *PublicMirrorServer) currentBootstrap(ctx context.Context, requestedSource string) (models.PublicFeedBootstrap, error) {
	cached, err := m.currentBootstrapCached(ctx, requestedSource)
	if err != nil {
		return models.PublicFeedBootstrap{}, err
	}
	var bootstrap models.PublicFeedBootstrap
	if err := json.Unmarshal(cached.jsonBytes, &bootstrap); err != nil {
		return models.PublicFeedBootstrap{}, fmt.Errorf("mirror: decode cached bootstrap: %w", err)
	}
	return bootstrap, nil
}

// currentBootstrapCursorLocked captures the source's coherent cursor under
// writeMu. It returns false when the source has no accepted batch.
func (m *PublicMirrorServer) currentBootstrapCursorLocked(requestedSource string) (bootstrapCursor, *PublicMirrorSourceSummary, bool) {
	sourceID, summary := m.sourceView(requestedSource)
	if summary == nil {
		return bootstrapCursor{
			sourceID:    sourceID,
			freshness:   models.CampaignFreshnessSourceOffline,
			feedEpoch:   m.layout.feedWithdrawalVersion,
			layoutEpoch: m.layout.readModelWithdrawalVersion,
		}, nil, false
	}
	return bootstrapCursor{
		sourceID:         sourceID,
		sequence:         summary.HighWaterSequence,
		feedChainHash:    summary.FeedChainHash,
		withdrawalDigest: mirrorWithdrawalDigest(summary.WithdrawnDatasetIDs),
		freshness:        m.sourceFreshness(summary),
		feedEpoch:        m.layout.feedWithdrawalVersion,
		layoutEpoch:      m.layout.readModelWithdrawalVersion,
	}, summary, true
}

// isBootstrapClosed reports whether CloseStreams has closed bootstrap flights.
func (m *PublicMirrorServer) isBootstrapClosed() bool {
	m.bootstrapBuildMu.Lock()
	defer m.bootstrapBuildMu.Unlock()
	return m.bootstrapClosed
}

// publicBootstrapBackoff returns how long a source with the given consecutive
// failure count must wait before another bootstrap build attempt may start.
func publicBootstrapBackoff(consecutive int) time.Duration {
	if consecutive <= 0 {
		return 0
	}
	backoff := time.Second << min(consecutive-1, 6)
	maxBackoff := time.Duration(constants.PublicMirrorBootstrapFailureBackoffMaxSeconds) * time.Second
	if backoff > maxBackoff {
		return maxBackoff
	}
	return backoff
}

// startBootstrapFlightLocked returns the in-flight build for sourceID at
// (feedEpoch, layoutEpoch), starting one when none is running. The caller holds
// writeMu and bootstrapBuildMu (lock order: writeMu -> bootstrapBuildMu). It
// returns nil when the server is closed. A flight for an older epoch pair is
// cancelled and marked obsolete; its goroutine still finishes through bgWG but
// can neither install cache nor update failure backoff state. An existing
// non-obsolete flight at a strictly newer epoch is never cancelled or replaced.
func (m *PublicMirrorServer) startBootstrapFlightLocked(sourceID string, feedEpoch, layoutEpoch uint64) *bootstrapBuildFlight {
	if m.bootstrapClosed {
		return nil
	}
	if flight, inFlight := m.bootstrapBuilds[sourceID]; inFlight {
		if !flight.obsolete.Load() {
			if flight.feedEpoch == feedEpoch && flight.layoutEpoch == layoutEpoch {
				return flight
			}
			if flight.layoutEpoch > layoutEpoch || flight.feedEpoch > feedEpoch {
				return flight
			}
		}
		flight.cancelAndMarkObsolete()
	}
	baseCtx := m.lifecycleCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	// The budget is only a safety valve for a wedged build: reader request
	// contexts bound how long anyone waits, and a cold seed must be able to
	// finish under sustained publish load instead of dying mid-stream.
	buildCtx, cancel := context.WithTimeout(baseCtx, time.Duration(constants.PublicMirrorBootstrapBuildBudgetSeconds)*time.Second)
	flight := &bootstrapBuildFlight{
		done:        make(chan struct{}),
		feedEpoch:   feedEpoch,
		layoutEpoch: layoutEpoch,
		cancel:      cancel,
	}
	if m.bootstrapBuilds == nil {
		m.bootstrapBuilds = make(map[string]*bootstrapBuildFlight)
	}
	m.bootstrapBuilds[sourceID] = flight
	m.bgWG.Add(1)
	go func(f *bootstrapBuildFlight, sid string, ctx context.Context, fe, le uint64) {
		defer m.bgWG.Done()
		defer f.cancel()
		if m.onBootstrapBuildStart != nil {
			m.onBootstrapBuildStart(sid, ctx, fe, le)
		}
		cached, err := m.buildBootstrapFromIndex(ctx, sid, fe, le)
		if m.beforeBootstrapFlightComplete != nil {
			m.beforeBootstrapFlightComplete(sid, fe, le, err)
		}
		f.cached = cached
		f.err = err
		m.bootstrapBuildMu.Lock()
		if m.bootstrapBuilds[sid] == f {
			delete(m.bootstrapBuilds, sid)
			if !f.obsolete.Load() {
				if m.bootstrapFailures == nil {
					m.bootstrapFailures = make(map[string]publicBootstrapFailureState)
				}
				if err != nil {
					failure := m.bootstrapFailures[sid]
					failure.consecutive++
					failure.lastAttempt = m.now()
					failure.lastErr = err
					m.bootstrapFailures[sid] = failure
				} else {
					delete(m.bootstrapFailures, sid)
				}
			}
		}
		m.bootstrapBuildMu.Unlock()
		close(f.done)
	}(flight, sourceID, buildCtx, feedEpoch, layoutEpoch)
	return flight
}

// currentBootstrapCached returns a coherent mirror bootstrap snapshot using
// the incremental in-memory snapshot index and per-source singleflight
// coalescing so concurrent readers never stampede SQLite or stall writeMu.
//
// Readers always wait for a build that satisfies the cursor they observed
// (validating source, sequence, chain hash, withdrawal digest, freshness, and
// feed/layout epochs), preserving read-after-write consistency for publishers
// and explorers. Cold seeds converge through snapshot-delta rounds that are
// immune to feed retention pruning, the build budget is a safety valve rather
// than a per-request kill, and consecutive failures back off exponentially so a
// persistently failing build fails fast instead of pinning CPU on every
// request.
func (m *PublicMirrorServer) currentBootstrapCached(ctx context.Context, requestedSource string) (cachedBootstrapSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return cachedBootstrapSnapshot{}, err
	}
	var floorCursor bootstrapCursor
	hasFloor := false
	for attempt := 0; attempt < 4; attempt++ {
		if err := ctx.Err(); err != nil {
			return cachedBootstrapSnapshot{}, err
		}
		m.writeMu.Lock()
		wantCursor, summary, ok := m.currentBootstrapCursorLocked(requestedSource)
		if !ok || summary == nil {
			sourceID := wantCursor.sourceID
			// One read model per source until its first batch, so the digest a pointer
			// names stays servable.
			if cached, exists := m.layout.offlineBootstraps[sourceID]; exists {
				m.writeMu.Unlock()
				return cached, nil
			}
			bootstrap := models.PublicFeedBootstrap{
				SchemaVersion:       constants.PublicReadModelSchemaVersion,
				ProtocolVersion:     constants.PublicFeedProtocolVersion,
				Snapshot:            offlinePublicMirrorSnapshot(sourceID),
				SourceFreshness:     models.CampaignFreshnessSourceOffline,
				RecentProjections:   []models.PublicFeedObject{},
				TaskIndex:           []models.PublicTaskIndexEntry{},
				DetailReleaseSeries: []string{},
				GeneratedAt:         time.Now().UTC(),
			}
			cached, err := buildCachedBootstrap(bootstrap, sourceID, nil, models.CampaignFreshnessSourceOffline, wantCursor.feedEpoch, wantCursor.layoutEpoch)
			if err != nil {
				m.writeMu.Unlock()
				return cachedBootstrapSnapshot{}, err
			}
			if m.layout.offlineBootstraps == nil {
				m.layout.offlineBootstraps = make(map[string]cachedBootstrapSnapshot)
			}
			m.layout.offlineBootstraps[sourceID] = cached
			m.writeMu.Unlock()
			return cached, nil
		}

		if cached, hit := m.bootstrapCache[wantCursor.sourceID]; hit && cached.matchesCursor(wantCursor) {
			m.writeMu.Unlock()
			return cached, nil
		}

		// Anchor the caller's initial linearizability floor within the same
		// source, epochs, and withdrawal digest so retries under sustained
		// ordinary writes do not chase a moving sequence target and starve.
		if !hasFloor ||
			floorCursor.sourceID != wantCursor.sourceID ||
			floorCursor.feedEpoch != wantCursor.feedEpoch ||
			floorCursor.layoutEpoch != wantCursor.layoutEpoch ||
			floorCursor.withdrawalDigest != wantCursor.withdrawalDigest {
			floorCursor = wantCursor
			hasFloor = true
		} else {
			floorCursor.freshness = wantCursor.freshness
		}

		// Acquire bootstrapBuildMu while still holding writeMu (same lock order
		// as discardLayoutReadModels: writeMu -> bootstrapBuildMu) so no
		// withdrawal can interleave between reading wantCursor's epochs and
		// registering or joining the flight.
		m.bootstrapBuildMu.Lock()
		if m.bootstrapClosed {
			m.bootstrapBuildMu.Unlock()
			m.writeMu.Unlock()
			return cachedBootstrapSnapshot{}, context.Canceled
		}
		if failure, failed := m.bootstrapFailures[wantCursor.sourceID]; failed && failure.consecutive > 0 && failure.lastErr != nil {
			if backoff := publicBootstrapBackoff(failure.consecutive); m.now().Sub(failure.lastAttempt) < backoff {
				err := failure.lastErr
				m.bootstrapBuildMu.Unlock()
				m.writeMu.Unlock()
				return cachedBootstrapSnapshot{}, fmt.Errorf("mirror: bootstrap build backing off after %d consecutive failure(s): %w", failure.consecutive, err)
			}
		}
		flight := m.startBootstrapFlightLocked(wantCursor.sourceID, wantCursor.feedEpoch, wantCursor.layoutEpoch)
		m.bootstrapBuildMu.Unlock()
		m.writeMu.Unlock()

		if flight == nil {
			return cachedBootstrapSnapshot{}, context.Canceled
		}
		if m.beforeBootstrapWait != nil {
			m.beforeBootstrapWait(wantCursor.sourceID, flight)
		}

		select {
		case <-flight.done:
			if flight.obsolete.Load() {
				if m.isBootstrapClosed() {
					return cachedBootstrapSnapshot{}, context.Canceled
				}
				continue
			}
			if flight.err != nil {
				return cachedBootstrapSnapshot{}, flight.err
			}
			m.writeMu.Lock()
			currentCursor, currentSummary, currentOK := m.currentBootstrapCursorLocked(wantCursor.sourceID)
			m.writeMu.Unlock()
			if !currentOK || currentSummary == nil || !flight.cached.satisfiesCursor(floorCursor, currentCursor) {
				continue
			}
			return flight.cached, nil
		case <-ctx.Done():
			return cachedBootstrapSnapshot{}, ctx.Err()
		}
	}
	return cachedBootstrapSnapshot{}, fmt.Errorf("mirror: bootstrap build invalidated by concurrent withdrawal: %w", constants.ErrPublicFeedPointerInvalid)
}

func (m *PublicMirrorServer) buildBootstrapFromIndex(ctx context.Context, sourceID string, feedEpoch, layoutEpoch uint64) (cachedBootstrapSnapshot, error) {
	captured, err := m.captureBootstrapInputs(ctx, sourceID, feedEpoch, layoutEpoch)
	if err != nil {
		return cachedBootstrapSnapshot{}, err
	}
	if captured.summary == nil {
		return cachedBootstrapSnapshot{}, fmt.Errorf("mirror: source offline during build: %w", constants.ErrPublicFeedPointerInvalid)
	}
	if m.afterBootstrapCapture != nil {
		m.afterBootstrapCapture(captured.sourceID, captured)
	}
	recent, taskIndex, err := buildBootstrapProjectionsAndTaskIndex(captured.recentRows, captured.candidateRows)
	if err != nil {
		return cachedBootstrapSnapshot{}, err
	}
	result := models.PublicFeedBootstrap{
		SchemaVersion:       constants.PublicReadModelSchemaVersion,
		ProtocolVersion:     constants.PublicFeedProtocolVersion,
		Snapshot:            m.snapshotOf(captured.sourceID, captured.summary),
		SourceFreshness:     captured.freshness,
		RecentProjections:   recent,
		TaskIndex:           taskIndex,
		DetailReleaseSeries: captured.detail.series,
		GeneratedAt:         time.Now().UTC(),
	}
	result.Snapshot.Freshness = captured.freshness
	cachedResult, err := buildCachedBootstrap(result, captured.sourceID, captured.summary, captured.freshness, captured.feedEpoch, captured.layoutEpoch)
	if err != nil {
		return cachedBootstrapSnapshot{}, err
	}

	m.writeMu.Lock()
	currentCursor, currentSummary, ok := m.currentBootstrapCursorLocked(captured.sourceID)
	if ok && currentSummary != nil && cachedResult.matchesCursor(currentCursor) {
		if m.bootstrapCache == nil {
			m.bootstrapCache = make(map[string]cachedBootstrapSnapshot)
		}
		m.bootstrapCache[captured.sourceID] = cachedResult
	}
	m.writeMu.Unlock()
	return cachedResult, nil
}

func buildCachedBootstrap(
	bootstrap models.PublicFeedBootstrap,
	sourceID string,
	summary *PublicMirrorSourceSummary,
	freshness models.CampaignFreshness,
	feedEpoch, layoutEpoch uint64,
) (cachedBootstrapSnapshot, error) {
	var jsonBuffer bytes.Buffer
	if err := json.NewEncoder(&jsonBuffer).Encode(bootstrap); err != nil {
		return cachedBootstrapSnapshot{}, fmt.Errorf("mirror: encode bootstrap snapshot: %w", err)
	}
	jsonBytes := jsonBuffer.Bytes()
	var gzipBuffer bytes.Buffer
	gzipWriter, err := gzip.NewWriterLevel(&gzipBuffer, gzip.BestSpeed)
	if err != nil {
		return cachedBootstrapSnapshot{}, fmt.Errorf("mirror: compress bootstrap snapshot: %w", err)
	}
	if _, err := gzipWriter.Write(jsonBytes); err != nil {
		_ = gzipWriter.Close()
		return cachedBootstrapSnapshot{}, fmt.Errorf("mirror: compress bootstrap snapshot: %w", err)
	}
	if err := gzipWriter.Close(); err != nil {
		return cachedBootstrapSnapshot{}, fmt.Errorf("mirror: finish compressed bootstrap snapshot: %w", err)
	}
	cached := cachedBootstrapSnapshot{
		cursor: bootstrapCursor{
			sourceID:    sourceID,
			freshness:   freshness,
			feedEpoch:   feedEpoch,
			layoutEpoch: layoutEpoch,
		},
		detailSeries: bootstrap.DetailReleaseSeries,
		jsonBytes:    jsonBytes,
		gzipBytes:    gzipBuffer.Bytes(),
	}
	if summary != nil {
		cached.cursor.sequence = summary.HighWaterSequence
		cached.retainedFromSequence = summary.RetainedFromSequence
		cached.cursor.feedChainHash = summary.FeedChainHash
		cached.cursor.withdrawalDigest = mirrorWithdrawalDigest(summary.WithdrawnDatasetIDs)
		bodyDigest := sha256.Sum256(jsonBytes)
		cached.etag = fmt.Sprintf(`W/"%s:%d:%s:%s:%s:%s"`, sourceID, cached.cursor.sequence, cached.cursor.feedChainHash, cached.cursor.withdrawalDigest, freshness, hex.EncodeToString(bodyDigest[:]))
	}
	return cached, nil
}

// handleSnapshot handles GET /snapshot — current high-water sequence and
// feed-chain hash.
func (m *PublicMirrorServer) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sourceID, summary := m.sourceView(r.URL.Query().Get("source"))
	if datasetID := r.URL.Query().Get("dataset"); datasetID != "" {
		m.handleSnapshotDataset(w, r, sourceID, summary, datasetID)
		return
	}
	if summary == nil {
		m.writeJSON(w, http.StatusOK, offlinePublicMirrorSnapshot(sourceID))
		return
	}

	if sequenceText := r.URL.Query().Get("sequence"); sequenceText != "" {
		sequence, err := strconv.ParseInt(sequenceText, 10, 64)
		if err != nil || sequence <= 0 {
			http.Error(w, constants.ErrPublicFeedSnapshotNotFound.Error(), http.StatusNotFound)
			return
		}
		contentHash, later, found, err := m.store.batchAnchor(r.Context(), sourceID, sequence, summary.HighWaterSequence)
		if err != nil {
			m.writeStoreUnavailable(w, r, "mirror: read snapshot anchor", err)
			return
		}
		if !found {
			http.Error(w, constants.ErrPublicFeedSnapshotNotFound.Error(), http.StatusNotFound)
			return
		}
		anchor := m.snapshotOf(sourceID, summary)
		anchor.HighWaterSequence = sequence
		anchor.FeedChainHash = contentHash
		anchor.BatchCount = summary.BatchCount - later
		m.writeJSON(w, http.StatusOK, anchor)
		return
	}

	m.writeJSON(w, http.StatusOK, m.snapshotOf(sourceID, summary))
}

// DatasetSnapshot reports whether the current read model holds a catalog
// snapshot of datasetID. The read model outlives replay-history retention, so
// the answer does not depend on how much the source has published since. A
// withdrawn or unknown dataset returns ErrPublicFeedSnapshotNotFound.
func (m *PublicMirrorServer) DatasetSnapshot(ctx context.Context, requestedSource, datasetID string) (models.PublicFeedSnapshot, error) {
	sourceID, summary := m.sourceView(requestedSource)
	return m.datasetSnapshotForSummary(ctx, sourceID, summary, datasetID)
}

func (m *PublicMirrorServer) datasetSnapshotForSummary(ctx context.Context, sourceID string, summary *PublicMirrorSourceSummary, datasetID string) (models.PublicFeedSnapshot, error) {
	if summary == nil || summary.WithdrawnDatasetIDs[datasetID] {
		return models.PublicFeedSnapshot{}, constants.ErrPublicFeedSnapshotNotFound
	}
	present, err := m.store.snapshotDatasetPresent(ctx, sourceID, datasetID)
	if err != nil {
		return models.PublicFeedSnapshot{}, err
	}
	if !present {
		return models.PublicFeedSnapshot{}, constants.ErrPublicFeedSnapshotNotFound
	}
	snapshot := m.snapshotOf(sourceID, summary)
	snapshot.DatasetID = datasetID
	return snapshot, nil
}

// handleSnapshotDataset answers whether the current read model holds a catalog
// snapshot of datasetID. The read model outlives replay-history retention, so
// the answer does not depend on how much the source has published since. A
// withdrawn or unknown dataset is not found.
func (m *PublicMirrorServer) handleSnapshotDataset(w http.ResponseWriter, r *http.Request, sourceID string, summary *PublicMirrorSourceSummary, datasetID string) {
	snapshot, err := m.datasetSnapshotForSummary(r.Context(), sourceID, summary, datasetID)
	if err != nil {
		if errors.Is(err, constants.ErrPublicFeedSnapshotNotFound) {
			http.Error(w, constants.ErrPublicFeedSnapshotNotFound.Error(), http.StatusNotFound)
			return
		}
		m.writeStoreUnavailable(w, r, "mirror: read snapshot dataset", err)
		return
	}
	m.writeJSON(w, http.StatusOK, snapshot)
}

// handleHistory handles GET /history — cursor-paginated page of public
// records. The cursor is the last sequence number seen; the response
// returns records after the cursor up to the page limit. Optional kind and
// dataset parameters keep only records whose top-level kind and dataset_id
// match, so a single-dataset lookup never pages the whole feed.
func (m *PublicMirrorServer) handleHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cursorStr := r.URL.Query().Get("cursor")
	limitStr := r.URL.Query().Get("limit")
	recordKind := r.URL.Query().Get("kind")
	datasetID := r.URL.Query().Get("dataset")

	limit := m.defaultPageSize
	if limitStr != "" {
		if n, err := strconv.Atoi(limitStr); err == nil && n > 0 {
			limit = n
			if limit > m.maxPageSize {
				limit = m.maxPageSize
			}
		}
	}
	cursor := int64(0)
	if cursorStr != "" {
		if n, err := strconv.ParseInt(cursorStr, 10, 64); err == nil {
			cursor = n
		}
	}

	sourceID, summary := m.sourceView(r.URL.Query().Get("source"))
	if summary == nil {
		m.writeJSON(w, http.StatusOK, models.PublicFeedCursorPage{
			ProtocolVersion: constants.PublicFeedProtocolVersion,
			Items:           []models.PublicFeedObject{},
			HasMore:         false,
			Limit:           limit,
		})
		return
	}

	items := []models.PublicFeedObject{}
	var lastSeq int64
	hasMore := false
	pageSize := max(limit+1, publicMirrorReadPageRecords)
	after := cursor
scan:
	for {
		var records []models.PublicFeedRecord
		var err error
		if recordKind != "" || datasetID != "" {
			records, err = m.store.filteredRecordsAfter(r.Context(), sourceID, after, summary.HighWaterSequence, recordKind, datasetID, pageSize)
		} else {
			records, err = m.store.recordsAfter(r.Context(), sourceID, after, summary.HighWaterSequence, pageSize)
		}
		if err != nil {
			m.writeStoreUnavailable(w, r, "mirror: read history", err)
			return
		}
		for _, rec := range records {
			item, ok := publicHistoryItem(rec, summary.WithdrawnDatasetIDs)
			if !ok {
				continue
			}
			if recordKind != "" {
				kind, ok := item.StringField("kind")
				if !ok || kind != recordKind {
					continue
				}
			}
			if datasetID != "" {
				id, ok := item.StringField("dataset_id")
				if !ok || id != datasetID {
					continue
				}
			}
			if len(items) >= limit {
				hasMore = true
				break scan
			}
			items = append(items, item)
			lastSeq = rec.Sequence
		}
		if len(records) < pageSize {
			break
		}
		after = records[len(records)-1].Sequence
	}

	nextCursor := ""
	if hasMore {
		nextCursor = strconv.FormatInt(lastSeq, 10)
	}

	m.writeJSON(w, http.StatusOK, models.PublicFeedCursorPage{
		ProtocolVersion: constants.PublicFeedProtocolVersion,
		Items:           items,
		Cursor:          nextCursor,
		HasMore:         hasMore,
		Limit:           limit,
	})
}

// handleStream handles GET /stream — anonymous replayable Server-Sent Events
// stream of accepted public feed records. Never wrapped in gzip so every
// record flushes immediately to the client.
func (m *PublicMirrorServer) handleStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	requestedSource := r.URL.Query().Get("source")
	sinceIDStr := r.URL.Query().Get("since_id")
	if sinceIDStr == "" {
		sinceIDStr = r.Header.Get(constants.HeaderLastEventID)
	}
	sinceID := int64(0)
	if sinceIDStr != "" {
		if n, err := strconv.ParseInt(sinceIDStr, 10, 64); err == nil && n > 0 {
			sinceID = n
		}
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	w.Header().Set(constants.HeaderContentType, "text/event-stream")
	w.Header().Set(constants.HeaderCacheControl, "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	sourceID, summary := m.sourceView(requestedSource)
	var sub *mirrorSSESubscriber
	if summary != nil {
		var accepted bool
		sub, accepted = m.addSSESubscriber(sourceID)
		if !accepted {
			_ = sseWriteSentinel(w, flusher, "error", "stream capacity reached")
			return
		}
		defer m.removeSSESubscriber(sub)
		// Re-read after subscribing so every record accepted from here on is
		// either replayed below or delivered live without gaps.
		_, summary = m.sourceView(sourceID)
	}

	// Send initial snapshot event first.
	if summary == nil {
		if err := sseWriteEvent(w, flusher, "snapshot", offlinePublicMirrorSnapshot(sourceID)); err != nil {
			m.logResponseError("mirror: write stream snapshot", err)
			return
		}
	} else {
		if err := sseWriteEvent(w, flusher, "snapshot", m.snapshotOf(sourceID, summary)); err != nil {
			m.logResponseError("mirror: write stream snapshot", err)
			return
		}
	}

	// Replay retained records through the snapshot, oldest first, bounded so
	// reconnects do not replay the full retained feed over SSE.
	skipThrough := sinceID
	if summary != nil {
		m.mu.RLock()
		maxReplay := m.maxSSEReplayRecords
		m.mu.RUnlock()
		if maxReplay <= 0 {
			maxReplay = constants.PublicFeedSSEReplayMaxRecords
		}
		skipThrough = max(sinceID, summary.HighWaterSequence)
		if sinceID > 0 && summary.RetainedFromSequence > 1 && sinceID < summary.RetainedFromSequence-1 {
			if err := sseWriteSentinel(w, flusher, "truncated", "retention limit reached"); err != nil {
				m.logResponseError("mirror: write stream retention truncated", err)
				return
			}
		} else {
			truncated, err := m.replayRecords(r.Context(), w, flusher, sourceID, summary, sinceID, maxReplay)
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					// Client disconnects (broken pipe, connection reset) are logged at
					// debug level by logResponseError, not as errors.
					m.logResponseError("mirror: replay stream records", err)
					_ = sseWriteSentinel(w, flusher, "error", "replay unavailable")
				}
				return
			}
			if truncated {
				if err := sseWriteSentinel(w, flusher, "truncated", "replay limit reached"); err != nil {
					m.logResponseError("mirror: write stream truncated", err)
					return
				}
			}
		}
	}

	if sub == nil {
		_ = sseWriteSentinel(w, flusher, "error", "source not found")
		return
	}

	m.mu.RLock()
	keepaliveInterval := m.sseKeepalive
	m.mu.RUnlock()
	if keepaliveInterval <= 0 {
		keepaliveInterval = time.Duration(constants.PublicFeedSSEKeepaliveSeconds) * time.Second
	}

	ctx := r.Context()
	keepalive := time.NewTicker(keepaliveInterval)
	defer keepalive.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.done:
			_ = sseWriteSentinel(w, flusher, "error", "stream closed")
			return
		case <-keepalive.C:
			if err := sseWriteComment(w, flusher); err != nil {
				m.logResponseError("mirror: write stream keepalive", err)
				return
			}
		case <-sub.resync:
			_, current := m.sourceView(sourceID)
			var err error
			if current == nil {
				err = sseWriteEvent(w, flusher, "snapshot", offlinePublicMirrorSnapshot(sourceID))
			} else {
				err = sseWriteEvent(w, flusher, "snapshot", m.snapshotOf(sourceID, current))
			}
			if err != nil {
				m.logResponseError("mirror: write stream resync snapshot", err)
				return
			}
		case rec, open := <-sub.ch:
			select {
			case <-sub.done:
				_ = sseWriteSentinel(w, flusher, "error", "stream closed")
				return
			default:
			}
			if !open {
				_ = sseWriteSentinel(w, flusher, "error", "stream closed")
				return
			}
			if sub.consumeTruncated() {
				if err := sseWriteSentinel(w, flusher, "truncated", "subscriber buffer overflow"); err != nil {
					m.logResponseError("mirror: write stream overflow", err)
					return
				}
			}
			if rec.Sequence <= skipThrough {
				continue
			}
			_, current := m.sourceView(sourceID)
			if current != nil && len(current.WithdrawnDatasetIDs) > 0 && mirrorRecordWithdrawn(current.WithdrawnDatasetIDs, rec) {
				skipThrough = rec.Sequence
				continue
			}
			skipThrough = rec.Sequence
			if err := sseWriteRecord(w, flusher, rec); err != nil {
				m.logResponseError("mirror: write stream record", err)
				return
			}
		}
	}
}

func (m *PublicMirrorServer) replayRecords(ctx context.Context, w http.ResponseWriter, flusher http.Flusher, sourceID string, summary *PublicMirrorSourceSummary, sinceID int64, maxReplay int) (bool, error) {
	sent := 0
	after := sinceID
	for {
		records, err := m.store.recordsAfter(ctx, sourceID, after, summary.HighWaterSequence, publicMirrorReadPageRecords)
		if err != nil {
			return false, err
		}
		for _, rec := range records {
			if mirrorRecordWithdrawn(summary.WithdrawnDatasetIDs, rec) {
				continue
			}
			if maxReplay > 0 && sent >= maxReplay {
				return true, nil
			}
			if err := sseWriteRecord(w, flusher, rec); err != nil {
				return false, err
			}
			sent++
		}
		if len(records) < publicMirrorReadPageRecords {
			return false, nil
		}
		after = records[len(records)-1].Sequence
	}
}

type publicMirrorSentinelPayload struct {
	Reason string `json:"reason"`
}

func sseWriteEvent(w http.ResponseWriter, flusher http.Flusher, eventType string, payload any) error { //nolint:unparam // Keep eventType parameter for SSE event kinds.
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, string(data)); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func sseWriteRecord(w http.ResponseWriter, flusher http.Flusher, rec models.PublicFeedRecord) error {
	payload := rec.RecordBytes
	if strings.ContainsAny(payload, "\r\n") {
		var compacted bytes.Buffer
		if err := json.Compact(&compacted, []byte(payload)); err == nil {
			payload = compacted.String()
		} else {
			payload = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(payload)
		}
	}
	if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", rec.Sequence, rec.RecordType, payload); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func sseWriteSentinel(w http.ResponseWriter, flusher http.Flusher, sentinelType, reason string) error {
	payload, err := json.Marshal(publicMirrorSentinelPayload{Reason: reason})
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", sentinelType, string(payload)); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func sseWriteComment(w http.ResponseWriter, flusher http.Flusher) error {
	if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

// publicHistoryItem decodes one retained record into a history item with its
// sequence and record_type set. It reports false for a malformed record or one
// whose dataset is withdrawn. /history and the layout history pages share it.
func publicHistoryItem(rec models.PublicFeedRecord, withdrawn map[string]bool) (models.PublicFeedObject, bool) {
	var item models.PublicFeedObject
	if err := json.Unmarshal([]byte(rec.RecordBytes), &item); err != nil {
		return nil, false
	}
	if mirrorProjectionWithdrawn(withdrawn, item) {
		return nil, false
	}
	item.SetInt64Field("sequence", rec.Sequence)
	item["record_type"] = json.RawMessage(strconv.Quote(string(rec.RecordType)))
	return item, true
}

// resolveProofManifestSource returns the source whose proof manifest a read
// serves: the requested one, else the active source's, else the lowest.
func (m *PublicMirrorServer) resolveProofManifestSource(ctx context.Context, requested string) (string, bool, error) {
	if requested != "" {
		return requested, true, nil
	}
	m.mu.RLock()
	active := m.activeSourceIDLocked()
	m.mu.RUnlock()
	return m.store.proofManifestSourceID(ctx, active)
}

func (m *PublicMirrorServer) handleProofRoot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := m.ingestAuthorized(r); err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	sourceID := r.URL.Query().Get("source")
	if sourceID == "" {
		http.Error(w, "source is required", http.StatusBadRequest)
		return
	}
	summary, found, err := m.store.proofSummary(r.Context(), sourceID)
	if err != nil {
		m.writeStoreUnavailable(w, r, "mirror: read proof root", err)
		return
	}
	if !found {
		http.Error(w, "proof manifest not found", http.StatusNotFound)
		return
	}
	m.writeJSON(w, http.StatusOK, models.PublicProofRootResponse{
		SourceID:        sourceID,
		SegmentIndex:    summary.SegmentIndex,
		ProofRootSHA256: summary.ProofRootSHA256,
		ArtifactCount:   summary.ArtifactCount,
	})
}

func (m *PublicMirrorServer) serveProofArtifact(w http.ResponseWriter, r *http.Request, artifactID string) {
	artifact, found, err := m.store.proofArtifact(r.Context(), artifactID)
	if err != nil {
		m.writeStoreUnavailable(w, r, "mirror: read proof artifact", err)
		return
	}
	if !found {
		http.Error(w, "proof not found", http.StatusNotFound)
		return
	}
	file, err := m.store.openProofArtifact(r.Context(), artifactID)
	if err != nil {
		m.writeStoreUnavailable(w, r, "mirror: open proof artifact", err)
		return
	}
	defer file.Close()

	// Verify hash before serving.
	hash := sha256.New()
	hashed, err := io.Copy(hash, file)
	if err != nil {
		m.writeStoreUnavailable(w, r, "mirror: read proof artifact", err)
		return
	}
	if hashed != artifact.ByteSize || hex.EncodeToString(hash.Sum(nil)) != artifactID {
		http.Error(w, "proof hash mismatch", http.StatusInternalServerError)
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		m.writeStoreUnavailable(w, r, "mirror: rewind proof artifact", err)
		return
	}

	if artifact.Entry != nil {
		w.Header().Set(constants.HeaderContentType, artifact.Entry.MediaType)
		w.Header().Set(constants.HeaderContentDisposition, fmt.Sprintf("attachment; filename=\"%s\"", artifact.Entry.Filename))
	} else {
		w.Header().Set(constants.HeaderContentType, constants.HeaderValueOctetStream)
	}
	w.Header().Set(constants.HeaderCacheControl, "public, max-age=31536000, immutable")
	w.Header().Set(constants.HeaderContentLength, strconv.FormatInt(artifact.ByteSize, 10))
	if _, err := io.CopyN(w, file, artifact.ByteSize); err != nil {
		m.logResponseError("mirror: write proof response", err)
	}
}

// offlinePublicMirrorSnapshot is the snapshot of a source the mirror has
// never accepted a batch from.
func offlinePublicMirrorSnapshot(sourceID string) models.PublicFeedSnapshot {
	return models.PublicFeedSnapshot{
		ProtocolVersion:   constants.PublicFeedProtocolVersion,
		SourceID:          sourceID,
		HighWaterSequence: 0,
		FeedChainHash:     constants.PublicFeedZeroHashHex,
		BatchCount:        0,
		WithdrawalDigest:  constants.PublicFeedZeroHashHex,
		GeneratedAt:       time.Now().UTC(),
		Freshness:         models.CampaignFreshnessSourceOffline,
	}
}

// snapshotOf returns the snapshot of one accepted source summary. The caller
// must not hold m.mu.
func (m *PublicMirrorServer) snapshotOf(sourceID string, summary *PublicMirrorSourceSummary) models.PublicFeedSnapshot {
	return models.PublicFeedSnapshot{
		ProtocolVersion:   constants.PublicFeedProtocolVersion,
		SourceID:          sourceID,
		HighWaterSequence: summary.HighWaterSequence,
		FeedChainHash:     summary.FeedChainHash,
		BatchCount:        summary.BatchCount,
		WithdrawalDigest:  mirrorWithdrawalDigest(summary.WithdrawnDatasetIDs),
		GeneratedAt:       time.Now().UTC(),
		Freshness:         m.sourceFreshness(summary),
	}
}

// writeJSON writes a JSON response with the given status code.
func (m *PublicMirrorServer) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set(constants.HeaderContentType, constants.HeaderValueApplicationJSON)
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		m.logResponseError("mirror: encode JSON response", err)
	}
}

func (m *PublicMirrorServer) logResponseError(message string, err error) {
	level := slog.LevelError
	if logging.IsClientDisconnect(err) {
		level = slog.LevelDebug
	}
	m.logger.Log(context.Background(), level, message, logging.ErrorKind(err))
}

// GetSourceState returns one source's chain position and retained record
// count for testing. Returns zero values if the source is unknown.
func (m *PublicMirrorServer) GetSourceState(sourceID string) (highWater int64, feedChainHash string, batchCount int, recordCount int) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	summary, ok := m.sources[sourceID]
	if !ok {
		return 0, "", 0, 0
	}
	return summary.HighWaterSequence, summary.FeedChainHash, summary.BatchCount, summary.RetainedRecordCount
}

// InjectBatch directly stores a batch without validation. Used by tests that
// need to set up mirror state without going through the ingest endpoint.
func (m *PublicMirrorServer) InjectBatch(ctx context.Context, batch models.PublicFeedBatch) error {
	return m.acceptBatch(ctx, batch)
}

// ingest to ensure records are visible before reading.
func (m *PublicMirrorServer) FlushForTests() {
	// The acceptBatch method commits to the store and updates state
	// synchronously, so no flush is needed. This method exists for future
	// async paths.
	_ = context.Background()
}

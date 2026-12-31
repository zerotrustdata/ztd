// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/certs"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/marshaler"
	"github.com/zerotrustdata/ztd/internal/models"
)

// RootCAPEMProvider supplies the Gateway's current Root CA PEM for binding and
// verifying Device Link Keys.
type RootCAPEMProvider interface {
	RootCAPEM() ([]byte, error)
}

type operatorDeployLinkKeyGrant struct {
	operatorID        string
	operatorSessionID string
	userID            string
	hostCount         int
	minted            bool
}

// DeviceLinkKeyService manages JIT, short-TTL, one-time-use Device Link Keys.
// Only the SHA-256 secret digest is stored at rest; the raw key is returned
// once to the minting owner (or authorized OPERATOR_DEPLOY executor) and
// atomically consumed when an enrollment request is created.
type DeviceLinkKeyService struct {
	db     *DocumentStoreService
	pki    RootCAPEMProvider
	logger *slog.Logger
	clock  func() time.Time

	mu           sync.Mutex
	deployGrants map[string]*operatorDeployLinkKeyGrant
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	running      bool
}

// NewDeviceLinkKeyService constructs a DeviceLinkKeyService.
func NewDeviceLinkKeyService(docStore *DocumentStoreService, pki RootCAPEMProvider, logger *slog.Logger) *DeviceLinkKeyService {
	if logger == nil {
		logger = slog.Default()
	}
	return &DeviceLinkKeyService{
		db:           docStore,
		pki:          pki,
		logger:       logger,
		clock:        time.Now,
		deployGrants: make(map[string]*operatorDeployLinkKeyGrant),
	}
}

// StartCleanup starts background pruning of expired and consumed device link keys.
func (s *DeviceLinkKeyService) StartCleanup(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return
	}
	cleanupCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.running = true
	s.wg.Add(1)
	go s.runCleanup(cleanupCtx)
}

// StopCleanup stops background pruning and waits for completion.
func (s *DeviceLinkKeyService) StopCleanup() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.running = false
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *DeviceLinkKeyService) runCleanup(ctx context.Context) {
	defer s.wg.Done()
	ticker := time.NewTicker(constants.DeviceLinkKeyCleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.CleanupExpired(ctx); err != nil {
				s.logger.Warn("device link key: cleanup failed", "error", err)
			}
		}
	}
}

// AuthorizeOperatorDeploy grants a single in-flight ACTION_TYPE_OPERATOR_DEPLOY
// transaction permission for its target Operator to mint exactly hostCount
// one-time device link keys. The caller must defer the returned release func.
func (s *DeviceLinkKeyService) AuthorizeOperatorDeploy(txID, operatorID, operatorSessionID, userID string, hostCount int) func() {
	if txID == "" || operatorID == "" || hostCount <= 0 {
		return func() {}
	}
	s.mu.Lock()
	s.deployGrants[txID] = &operatorDeployLinkKeyGrant{
		operatorID:        operatorID,
		operatorSessionID: operatorSessionID,
		userID:            userID,
		hostCount:         hostCount,
	}
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.deployGrants, txID)
		s.mu.Unlock()
	}
}

// MintOperatorDeployKeys mints one batch of device link keys for an active
// Gateway-dispatched ACTION_TYPE_OPERATOR_DEPLOY transaction.
func (s *DeviceLinkKeyService) MintOperatorDeployKeys(ctx context.Context, txID, operatorID, operatorSessionID string, count int) (*models.DeviceLinkKeyCreateResponse, error) {
	if txID == "" || operatorID == "" || count <= 0 {
		return nil, constants.ErrDeviceLinkKeyDeployUnauthorized
	}
	s.mu.Lock()
	grant, ok := s.deployGrants[txID]
	if !ok || grant.minted || grant.operatorID != operatorID || grant.operatorSessionID != operatorSessionID || grant.hostCount != count {
		s.mu.Unlock()
		return nil, constants.ErrDeviceLinkKeyDeployUnauthorized
	}
	grant.minted = true
	userID := grant.userID
	s.mu.Unlock()

	return s.generateScoped(ctx, userID, "", txID, constants.DeviceLinkKeyDefaultTTL, count, models.DeviceLinkKeyScope{}, constants.PostureDoctrine)
}

// Generate mints count one-time device link keys with the given TTL (0 selects
// constants.DeviceLinkKeyDefaultTTL; count 0 selects 1).
func (s *DeviceLinkKeyService) Generate(ctx context.Context, userID string, ttl time.Duration, count int) (*models.DeviceLinkKeyCreateResponse, error) {
	return s.generateScoped(ctx, userID, "", "", ttl, count, models.DeviceLinkKeyScope{}, constants.PostureDoctrine)
}

// GenerateScoped mints count one-time device link keys pinned to an immutable
// Gateway-enforced scope validated against posture.
func (s *DeviceLinkKeyService) GenerateScoped(ctx context.Context, userID, issuedByAppID string, ttl time.Duration, count int, scope models.DeviceLinkKeyScope, posture constants.Posture) (*models.DeviceLinkKeyCreateResponse, error) {
	return s.generateScoped(ctx, userID, issuedByAppID, "", ttl, count, scope, posture)
}

func (s *DeviceLinkKeyService) generateScoped(ctx context.Context, userID, issuedByAppID, txID string, ttl time.Duration, count int, scope models.DeviceLinkKeyScope, posture constants.Posture) (*models.DeviceLinkKeyCreateResponse, error) {
	if s == nil || s.db == nil || s.pki == nil {
		return nil, constants.ErrServiceUnavailable
	}
	normalizedScope, err := scope.NormalizeAndValidate(posture)
	if err != nil {
		return nil, err
	}
	if ttl == 0 {
		ttl = constants.DeviceLinkKeyDefaultTTL
	}
	if ttl < constants.DeviceLinkKeyMinTTL || ttl > constants.DeviceLinkKeyMaxTTL {
		return nil, constants.ErrDeviceLinkKeyTTLInvalid
	}
	if count == 0 {
		count = 1
	}
	if count < 0 || count > constants.PlatformEnrollmentMaxLiveOperatorRequests {
		return nil, constants.ErrDeviceLinkKeyCountInvalid
	}

	rootPEM, err := s.pki.RootCAPEM()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrPKILoadRootCA, err)
	}
	rootFP, err := certs.RootCAFingerprintFromPEM(rootPEM)
	if err != nil {
		return nil, err
	}
	rootFPHex := hex.EncodeToString(rootFP[:])

	now := s.clock().UTC()
	expiresAt := now.Add(ttl)
	issued := make([]models.DeviceLinkKeyIssued, 0, count)
	collection := marshaler.CollectionName(constants.CollectionDeviceLinkKeys)

	for i := 0; i < count; i++ {
		rawKey, parsed, genErr := certs.NewDeviceLinkKey(rootPEM)
		if genErr != nil {
			return nil, genErr
		}
		record := models.DeviceLinkKeyRecord{
			KeyID:              parsed.KeyID(),
			SecretHash:         parsed.SecretHashHex(),
			RootCAFingerprint:  rootFPHex,
			CreatedByUserID:    userID,
			IssuedByAppID:      issuedByAppID,
			TransactionID:      txID,
			DeviceLinkKeyScope: normalizedScope,
			CreatedAt:          now,
			ExpiresAt:          expiresAt,
			Consumed:           false,
		}
		data, marshalErr := json.Marshal(record)
		if marshalErr != nil {
			return nil, fmt.Errorf("%w: %w", constants.ErrDeviceLinkKeyPersistenceFailed, marshalErr)
		}
		if setErr := s.db.DocSet(ctx, collection, record.SecretHash, data); setErr != nil {
			return nil, fmt.Errorf("%w: %w", constants.ErrDeviceLinkKeyPersistenceFailed, setErr)
		}
		issued = append(issued, models.DeviceLinkKeyIssued{
			KeyID:     record.KeyID,
			LinkKey:   rawKey,
			ExpiresAt: expiresAt,
		})
	}

	resp := &models.DeviceLinkKeyCreateResponse{
		ExpiresAt:         expiresAt,
		TTLSeconds:        int(ttl / time.Second),
		RootCAFingerprint: rootFPHex,
		Keys:              issued,
	}
	if len(issued) == 1 {
		resp.Key = issued[0].LinkKey
		resp.KeyID = issued[0].KeyID
	}

	s.logger.Info("Generated JIT device link key(s)",
		"user_id", userID,
		"count", count,
		"ttl_seconds", resp.TTLSeconds,
		"first_key_id", issued[0].KeyID,
	)
	return resp, nil
}

// ValidateAndConsume verifies rawLinkKey against the Gateway's live Root CA,
// TTL, and single-use state, and atomically marks it consumed. When
// consumerBinding is non-empty (such as an enrollment request's token hash or
// CSR digest), an identical retry by the same bound requester before expiry is
// idempotent so transient network drops before request persistence can recover,
// while any other requester or unbound replay fails with ErrDeviceLinkKeyConsumed.
func (s *DeviceLinkKeyService) ValidateAndConsume(ctx context.Context, rawLinkKey, consumerKind, consumerBinding string) (*models.DeviceLinkKeyRecord, error) {
	if s == nil || s.db == nil || s.pki == nil {
		return nil, constants.ErrServiceUnavailable
	}
	if strings.TrimSpace(rawLinkKey) == "" {
		return nil, constants.ErrDeviceLinkKeyRequired
	}
	parsed, err := certs.ParseDeviceLinkKey(rawLinkKey)
	if err != nil {
		return nil, err
	}

	rootPEM, err := s.pki.RootCAPEM()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrPKILoadRootCA, err)
	}
	liveRootFP, err := certs.RootCAFingerprintFromPEM(rootPEM)
	if err != nil {
		return nil, err
	}
	if parsed.RootCAFingerprint != liveRootFP {
		return nil, constants.ErrDeviceLinkKeyCAMismatch
	}

	secretHash := parsed.SecretHashHex()
	collection := marshaler.CollectionName(constants.CollectionDeviceLinkKeys)
	doc, err := s.db.DocGet(ctx, collection, secretHash)
	if err != nil {
		if errors.Is(err, constants.ErrNotFound) {
			return nil, constants.ErrDeviceLinkKeyInvalid
		}
		return nil, fmt.Errorf("%w: %w", constants.ErrDeviceLinkKeyPersistenceFailed, err)
	}
	if doc == nil {
		return nil, constants.ErrDeviceLinkKeyInvalid
	}

	var record models.DeviceLinkKeyRecord
	if err := doc.DecodeData(&record); err != nil {
		return nil, constants.ErrDeviceLinkKeyInvalid
	}
	now := s.clock().UTC()
	if record.Consumed {
		if consumerBinding != "" &&
			record.ConsumedByKind == consumerKind &&
			constantTimeEqual(record.ConsumedByBinding, consumerBinding) &&
			now.Before(record.ExpiresAt) {
			return &record, nil
		}
		return nil, constants.ErrDeviceLinkKeyConsumed
	}
	if !now.Before(record.ExpiresAt) {
		return nil, constants.ErrDeviceLinkKeyExpired
	}

	updateBytes, err := json.Marshal(struct {
		Consumed          bool   `json:"consumed"`
		ConsumedAt        string `json:"consumed_at"`
		ConsumedByKind    string `json:"consumed_by_kind"`
		ConsumedByBinding string `json:"consumed_by_binding,omitempty"`
	}{
		Consumed:          true,
		ConsumedAt:        now.Format(time.RFC3339Nano),
		ConsumedByKind:    consumerKind,
		ConsumedByBinding: consumerBinding,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrDeviceLinkKeyPersistenceFailed, err)
	}

	applied, err := s.db.DocConditionalUpdate(ctx, collection, secretHash, updateBytes, "consumed", 0)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrDeviceLinkKeyPersistenceFailed, err)
	}
	if !applied {
		return nil, constants.ErrDeviceLinkKeyConsumed
	}

	record.Consumed = true
	record.ConsumedAt = &now
	record.ConsumedByKind = consumerKind
	record.ConsumedByBinding = consumerBinding
	s.logger.Info("Consumed JIT device link key",
		"key_id", record.KeyID,
		"consumer_kind", consumerKind,
	)
	return &record, nil
}

// CleanupExpired deletes expired device link key records past a short grace
// window so recently expired keys still return ErrDeviceLinkKeyExpired rather
// than ErrDeviceLinkKeyInvalid during troubleshooting.
func (s *DeviceLinkKeyService) CleanupExpired(ctx context.Context) error {
	if s == nil || s.db == nil {
		return nil
	}
	collection := marshaler.CollectionName(constants.CollectionDeviceLinkKeys)
	docs, err := s.db.DocQuery(ctx, collection, nil, "", 0)
	if err != nil {
		return err
	}
	cutoff := s.clock().UTC().Add(-constants.DeviceLinkKeyMaxTTL)
	for _, doc := range docs {
		var record models.DeviceLinkKeyRecord
		if err := doc.DecodeData(&record); err != nil {
			_ = s.db.DocDelete(ctx, collection, doc.ID)
			continue
		}
		if record.ExpiresAt.Before(cutoff) {
			_ = s.db.DocDelete(ctx, collection, doc.ID)
		}
	}
	return nil
}

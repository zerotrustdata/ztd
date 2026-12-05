// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/httpclient"
	"github.com/zerotrustdata/ztd/internal/marshaler"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
	"github.com/zerotrustdata/ztd/internal/services/sqliteutil"
	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
)

// ConsensusStoreService provides ConsensusPolicy CRUD operations.
type ConsensusStoreService struct {
	db        *sqliteutil.DB
	logger    *slog.Logger
	docSvc    *DocumentStoreService
	signerSvc *SignerStoreService
}

// NewConsensusStoreService creates a new consensus store service.
// docSvc is the shared DocumentStoreService instance from CanonicalDBService.
func NewConsensusStoreService(db *sqliteutil.DB, logger *slog.Logger, docSvc *DocumentStoreService, signerSvc *SignerStoreService) *ConsensusStoreService {
	return &ConsensusStoreService{
		db:        db,
		logger:    logger,
		docSvc:    docSvc,
		signerSvc: signerSvc,
	}
}

// GetConsensus retrieves a ConsensusPolicy by ID from the database.
func (s *ConsensusStoreService) GetConsensus(ctx context.Context, id string) (*models.ConsensusPolicy, error) {
	doc, err := s.docSvc.DocGet(ctx, marshaler.CollectionName(constants.CollectionConsensus), id)
	if err != nil {
		return nil, fmt.Errorf("consensus store: get: %w", err)
	}
	if doc == nil {
		return nil, nil
	}

	var policy models.ConsensusPolicy
	if err := doc.DecodeData(&policy); err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrDocumentStoreUnmarshalData, err)
	}
	policy.ID = doc.ID

	return &policy, nil
}

// GetBoundConsensusApp retrieves the single bound consensus application policy.
func (s *ConsensusStoreService) GetBoundConsensusApp(ctx context.Context) (*models.ConsensusPolicy, error) {
	return s.GetConsensus(ctx, string(constants.DocIDConsensusBinding))
}

// GetConsensusPolicy implements governance.L2ConsensusPolicyStore by loading
// the ConsensusPolicy via GetConsensus (or GetBoundConsensusApp) and adapting it to the generic
// L2ConsensusPolicy struct.
func (s *ConsensusStoreService) GetConsensusPolicy(ctx context.Context, id string) (*governance.L2ConsensusPolicy, error) {
	policy, err := s.GetConsensus(ctx, id)
	if err != nil {
		return nil, err
	}
	if policy == nil && (id == "" || id == string(constants.DocIDConsensusBinding)) {
		policy, err = s.GetBoundConsensusApp(ctx)
		if err != nil {
			return nil, err
		}
	}
	if policy == nil {
		return nil, nil
	}
	return &governance.L2ConsensusPolicy{
		MemberKeyIDs:    policy.MemberAppIDs,
		Quorum:          policy.Quorum,
		RequireDistinct: policy.RequireDistinct,
		Enabled:         policy.Enabled,
	}, nil
}

// OperatorL2Trust snapshots consensus set id and the enabled member keys for
// an Operator enrollment bundle; the Operator verifies L2 votes against it
// in memory. If id is omitted or empty, it resolves the bound consensus app.
func (s *ConsensusStoreService) OperatorL2Trust(ctx context.Context, id ...string) (*models.OperatorL2Trust, error) {
	var policy *models.ConsensusPolicy
	var err error
	if len(id) > 0 && id[0] != "" {
		policy, err = s.GetConsensus(ctx, id[0])
	} else {
		policy, err = s.GetBoundConsensusApp(ctx)
	}
	if err != nil || policy == nil {
		return nil, err
	}
	if !policy.Enabled {
		return &models.OperatorL2Trust{
			BindingVersion: policy.BindingVersion,
			ConsensusSetID: policy.ID,
			Enabled:        false,
		}, nil
	}
	trust := &models.OperatorL2Trust{
		BindingVersion:  policy.BindingVersion,
		ConsensusSetID:  policy.ID,
		MemberKeyIDs:    policy.MemberAppIDs,
		Quorum:          policy.Quorum,
		RequireDistinct: policy.RequireDistinct,
		Enabled:         policy.Enabled,
	}
	for _, keyID := range policy.MemberAppIDs {
		pub, err := s.signerSvc.GetTrustedSigner(ctx, keyID)
		if err != nil {
			return nil, fmt.Errorf("consensus store: operator trust: %w", err)
		}
		if pub == nil {
			continue
		}
		trust.Signers = append(trust.Signers, models.OperatorSigner{KeyID: keyID, PublicKeyHex: pqcrypto.EncodePublicKeyHex(pub)})
	}
	return trust, nil
}

// ConsensusVoteRouter reports whether a Tribunal member's vote on bound would
// reach an Inference Operator now, without dispatching it.
// *TribunalConsensusDeliberator satisfies it.
type ConsensusVoteRouter interface {
	VoteRoute(ctx context.Context, bound *models.ConsensusPolicy, memberAppID string) error
}

// ConsensusReadiness reports which members of the bound consensus can vote on
// this host. A Tribunal member is usable only when its signer is enabled, its
// sealed key is present, and router resolves its vote to an active Inference
// Operator that serves the binding's model provider, as the vote dispatch
// would. A nil router routes no vote, so a Tribunal binding is not ready.
func (s *ConsensusStoreService) ConsensusReadiness(ctx context.Context, signer ConsensusMemberSigner, router ConsensusVoteRouter) (models.ConsensusReadiness, error) {
	policy, err := s.GetBoundConsensusApp(ctx)
	if err != nil {
		return models.ConsensusReadiness{}, fmt.Errorf("consensus store: readiness: %w", err)
	}
	if policy == nil || !policy.Enabled {
		return models.ConsensusReadiness{}, nil
	}
	provider, err := policy.ConsensusProvider()
	if err != nil {
		return models.ConsensusReadiness{}, fmt.Errorf("consensus store: readiness: policy %q: %w", policy.ID, err)
	}
	readiness := models.ConsensusReadiness{
		Bound:               true,
		Provider:            provider,
		Quorum:              policy.Quorum,
		ModelTag:            policy.ModelTag,
		ModelDigest:         policy.ModelDigest,
		ModelProviderClass:  policy.ModelProviderClass,
		InferenceOperatorID: policy.InferenceOperatorID,
		Members:             make([]models.ConsensusMemberReadiness, 0, len(policy.MemberAppIDs)),
	}
	tribunal := provider == constants.ConsensusProviderTribunal
	if tribunal {
		readiness.VoteKind = policy.EffectiveVoteKind()
	}
	var routeReason constants.ConsensusNotReadyReason
	for _, appID := range policy.MemberAppIDs {
		pub, err := s.signerSvc.GetTrustedSigner(ctx, appID)
		if err != nil {
			return models.ConsensusReadiness{}, fmt.Errorf("consensus store: readiness: signer %s: %w", appID, err)
		}
		member := models.ConsensusMemberReadiness{AppID: appID, SignerEnabled: pub != nil}
		if tribunal && signer != nil {
			member.LocalKey = signer.HasKey(appID)
		}
		if tribunal && member.SignerEnabled && member.LocalKey {
			reason, err := consensusVoteRouteReason(ctx, router, policy, appID)
			if err != nil {
				return models.ConsensusReadiness{}, fmt.Errorf("consensus store: readiness: member %s: %w", appID, err)
			}
			member.VoteRouted = reason == ""
			if routeReason == "" {
				routeReason = reason
			}
		}
		if member.SignerEnabled && (!tribunal || (member.LocalKey && member.VoteRouted)) {
			readiness.Usable++
		}
		readiness.Members = append(readiness.Members, member)
	}
	readiness.Ready = readiness.Usable >= readiness.Quorum
	if !readiness.Ready {
		readiness.NotReady = routeReason
		if readiness.NotReady == "" {
			readiness.NotReady = constants.ConsensusNotReadySigners
		}
	}
	return readiness, nil
}

// consensusVoteRouteReason is the not-ready reason for memberAppID's vote
// route, or empty when the vote routes. A failure that is not a routing
// outcome (a store error) is returned, not reported as a reason.
func consensusVoteRouteReason(ctx context.Context, router ConsensusVoteRouter, policy *models.ConsensusPolicy, memberAppID string) (constants.ConsensusNotReadyReason, error) {
	if router == nil {
		return constants.ConsensusNotReadyVoteOperator, nil
	}
	err := router.VoteRoute(ctx, policy, memberAppID)
	switch {
	case err == nil:
		return "", nil
	case errors.Is(err, constants.ErrConsensusAppNotEnrolled):
		return constants.ConsensusNotReadyMemberOwner, nil
	case errors.Is(err, constants.ErrInferenceOperatorAmbiguous):
		return constants.ConsensusNotReadyVoteOperatorAmbiguous, nil
	case errors.Is(err, constants.ErrInferenceOperatorNotFound), errors.Is(err, constants.ErrInferenceOperatorNotCapable):
		return constants.ConsensusNotReadyVoteOperator, nil
	default:
		return "", err
	}
}

// ConsensusAppDeliberator dispatches the GovernanceEnvelope to the bound consensus application's HTTPS endpoint.
// It accepts and returns the Gateway's canonical protojson envelope wire and exchanges
// binary protobuf with the application.
type ConsensusAppDeliberator struct {
	store             *ConsensusStoreService
	httpClient        *http.Client
	httpClientFactory func(appID string) (*http.Client, error)
}

// NewConsensusAppDeliberator creates a new deliberator backed by the bound consensus app.
func (s *ConsensusStoreService) NewConsensusAppDeliberator(httpClient *http.Client) mcp.L2ConsensusDeliberator {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: httpclient.DefaultTimeout}
	}
	return &ConsensusAppDeliberator{
		store:      s,
		httpClient: httpClient,
	}
}

// NewConsensusAppDeliberatorWithClientFactory creates a deliberator whose
// client is selected from the bound primary application identity. The factory
// is called after the current binding is loaded for each request.
func (s *ConsensusStoreService) NewConsensusAppDeliberatorWithClientFactory(factory func(appID string) (*http.Client, error)) mcp.L2ConsensusDeliberator {
	return &ConsensusAppDeliberator{store: s, httpClientFactory: factory}
}

// Deliberate sends the envelope to the bound consensus app and verifies the returned envelope carries a ConsensusProof.
func (d *ConsensusAppDeliberator) Deliberate(ctx context.Context, envelopeBytes []byte) (*governance.ConsensusDeliberation, error) {
	bound, err := d.store.GetBoundConsensusApp(ctx)
	if err != nil {
		return nil, err
	}
	if bound == nil || !bound.Enabled || strings.TrimSpace(bound.EndpointURL) == "" {
		return nil, constants.ErrTxL2ConsensusNotConfigured
	}
	if err := models.ValidateConsensusEndpoint(bound.EndpointURL); err != nil {
		return nil, fmt.Errorf("consensus deliberation endpoint: %w", err)
	}

	// Callers hold the envelope in the Gateway's canonical protojson wire form;
	// the consensus application speaks protobuf (INV-CON-VOTE-03), so the
	// transcoding is owned here, in both directions.
	var outgoing commonv1.GovernanceEnvelope
	if err := protojson.Unmarshal(envelopeBytes, &outgoing); err != nil {
		return nil, fmt.Errorf("consensus deliberation: decode envelope: %w: %w", constants.ErrTxInvalidEnvelope, err)
	}
	body, err := proto.Marshal(&outgoing)
	if err != nil {
		return nil, fmt.Errorf("consensus deliberation: encode envelope: %w", err)
	}

	httpClient := d.httpClient
	if d.httpClientFactory != nil {
		primaryAppID := bound.PrimaryAppID()
		if primaryAppID == "" {
			return nil, constants.ErrConsensusAppNotEnrolled
		}
		httpClient, err = d.httpClientFactory(primaryAppID)
		if err != nil {
			return nil, fmt.Errorf("create consensus application HTTPS client: %w", err)
		}
	}
	if httpClient == nil {
		return nil, constants.ErrInternal
	}
	// The bound endpoint is the identity the Operator trusts. Every client
	// source, including factory-built clients, is pinned here so none can
	// re-enable redirects.
	httpClient = httpclient.WithoutRedirects(httpClient, constants.ErrConsensusEndpointInvalid)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, bound.EndpointURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create consensus deliberation request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-protobuf")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("consensus deliberation request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("consensus deliberation failed with status %d: %s", resp.StatusCode, string(respBody))
	}

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read consensus response: %w", err)
	}

	var updated commonv1.GovernanceEnvelope
	if err := proto.Unmarshal(respBytes, &updated); err != nil {
		return nil, fmt.Errorf("unmarshal consensus envelope response: %w", err)
	}
	if updated.GetGovernance() == nil || updated.GetGovernance().GetL2() == nil || len(updated.GetGovernance().GetL2().GetVotes()) == 0 {
		return nil, constants.ErrTxL2SignatureMissing
	}
	// Dispatch publishes this response while keying screening and the receipt
	// wait on the envelope it sent, so the application may add L2 votes only.
	if !sameEnvelopeExceptL2(&outgoing, &updated) {
		return nil, constants.ErrTxL2EnvelopeAltered
	}

	deliberated, err := protojson.Marshal(&updated)
	if err != nil {
		return nil, fmt.Errorf("encode deliberated envelope: %w", err)
	}
	return &governance.ConsensusDeliberation{Envelope: deliberated}, nil
}

// sameEnvelopeExceptL2 reports whether two envelopes are equal once their L2
// metadata is removed.
func sameEnvelopeExceptL2(sent, returned *commonv1.GovernanceEnvelope) bool {
	return proto.Equal(withoutL2(sent), withoutL2(returned))
}

func withoutL2(env *commonv1.GovernanceEnvelope) *commonv1.GovernanceEnvelope {
	stripped := proto.Clone(env).(*commonv1.GovernanceEnvelope)
	if gov := stripped.GetGovernance(); gov != nil {
		gov.L2 = nil
		if proto.Size(gov) == 0 {
			stripped.Governance = nil
		}
	}
	return stripped
}

// AddConsensus adds or updates a ConsensusPolicy in the database.
// Validation at write time, fail-closed:
// - Consensus ID is non-empty and contains only alphanumeric, hyphens, underscores
// - Quorum >= 1
// - Quorum <= len(MemberAppIDs)
// - Every MemberAppID resolves to an enabled TrustedSigner
// - No duplicate member IDs
// - New consensus must be created with Enabled=true (updates may disable)
func (s *ConsensusStoreService) AddConsensus(ctx context.Context, policy models.ConsensusPolicy) error {
	if policy.Provider == string(constants.ConsensusProviderTribunal) {
		if policy.EndpointURL != "" {
			return constants.ErrConsensusTribunalEndpointSet
		}
	} else if policy.EndpointURL != "" || policy.ID == string(constants.DocIDConsensusBinding) {
		if err := models.ValidateConsensusEndpoint(policy.EndpointURL); err != nil {
			return err
		}
	}
	if policy.ID == "" {
		return fmt.Errorf("%w: consensus ID", constants.ErrMissingRequiredField)
	}
	if !isValidConsensusID(policy.ID) {
		return fmt.Errorf("%w: %s", constants.ErrConsensusInvalidID, policy.ID)
	}
	if len(policy.MemberAppIDs) == 0 {
		return fmt.Errorf("%w: consensus member_app_ids", constants.ErrMissingRequiredField)
	}
	if policy.Quorum < 1 {
		return fmt.Errorf("%w: quorum must be >= 1", constants.ErrConstraintViolation)
	}
	if policy.Quorum > len(policy.MemberAppIDs) {
		return fmt.Errorf("%w: quorum cannot exceed member count", constants.ErrConstraintViolation)
	}

	// Check for duplicate member IDs
	memberSet := make(map[string]bool)
	for _, appID := range policy.MemberAppIDs {
		if appID == "" {
			return fmt.Errorf("%w: member_app_ids cannot contain empty strings", constants.ErrConstraintViolation)
		}
		if memberSet[appID] {
			return fmt.Errorf("%w: duplicate member_app_id: %s", constants.ErrConstraintViolation, appID)
		}
		memberSet[appID] = true
	}

	// Verify every member ID resolves to an enabled TrustedSigner
	for _, appID := range policy.MemberAppIDs {
		pubKey, err := s.signerSvc.GetTrustedSigner(ctx, appID)
		if err != nil {
			return fmt.Errorf("%w: failed to verify signer %s: %v", constants.ErrConstraintViolation, appID, err)
		}
		if pubKey == nil {
			return fmt.Errorf("%w: member_app_id %s is not an enabled trusted signer", constants.ErrConstraintViolation, appID)
		}
	}

	// Existence check: prevent silent overwrite of existing consensus.
	// - New consensus must be created with Enabled=true.
	// - Existing consensus may only be updated via Enabled=false (disable path).
	// - Overwriting an existing consensus with Enabled=true is rejected.
	existing, err := s.GetConsensus(ctx, policy.ID)
	if err != nil {
		return fmt.Errorf("%w: failed to check existing consensus: %w", constants.ErrConstraintViolation, err)
	}
	if existing != nil {
		if policy.Enabled {
			return fmt.Errorf("%w: consensus %s", constants.ErrAlreadyExists, policy.ID)
		}
	} else {
		if !policy.Enabled {
			return constants.ErrConsensusMustBeEnabled
		}
	}

	if policy.CreatedAt.IsZero() {
		policy.CreatedAt = time.Now().UTC()
	}
	policy.UpdatedAt = time.Now().UTC()

	data, err := json.Marshal(policy)
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrDocumentStoreMarshalDocument, err)
	}

	return s.docSvc.DocSet(ctx, marshaler.CollectionName(constants.CollectionConsensus), policy.ID, data)
}

// ListConsensus returns all ConsensusPolicies in the database.
func (s *ConsensusStoreService) ListConsensus(ctx context.Context) ([]models.ConsensusPolicy, error) {
	docs, err := s.docSvc.DocQuery(ctx, marshaler.CollectionName(constants.CollectionConsensus), nil, "id", 0)
	if err != nil {
		return nil, fmt.Errorf("consensus store: list: %w", err)
	}

	results := make([]models.ConsensusPolicy, 0, len(docs))
	for _, doc := range docs {
		var policy models.ConsensusPolicy
		if err := doc.DecodeData(&policy); err != nil {
			s.logger.Warn("failed to decode consensus document", "error", err)
			continue
		}
		// id is not in the data map usually, so we set it from doc.ID
		policy.ID = doc.ID
		results = append(results, policy)
	}
	return results, nil
}

// DeleteConsensus removes a ConsensusPolicy from the database.
func (s *ConsensusStoreService) DeleteConsensus(ctx context.Context, id string) (bool, error) {
	return s.docSvc.DocDeleteWithResult(ctx, marshaler.CollectionName(constants.CollectionConsensus), id)
}

// ClearConsensusBinding removes a ConsensusPolicy binding from the database.
// If id is empty, it defaults to the bound consensus document (DocIDConsensusBinding).
func (s *ConsensusStoreService) ClearConsensusBinding(ctx context.Context, id string) error {
	target := id
	if target == "" {
		target = string(constants.DocIDConsensusBinding)
	}
	_, err := s.docSvc.DocDeleteWithResult(ctx, marshaler.CollectionName(constants.CollectionConsensus), target)
	return err
}

// isValidConsensusID validates that a consensus ID contains only allowed characters.
// Allowed: letters, digits, hyphens, and underscores. Must be non-empty.
func isValidConsensusID(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

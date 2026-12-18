// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

const (
	defaultEvalOperatorLeaseTTL  = models.DefaultEvalOperatorLeaseTTLSeconds * time.Second
	minEvalOperatorLeaseTTL      = 10 * time.Second
	maxEvalOperatorLeaseTTL      = 600 * time.Second
	maxEvalOperatorLeaseRunIDLen = 256
	maxEvalOperatorLeaseDataOps  = 256
	maxEvalOperatorLeaseEntries  = 1024
)

type evalOperatorLeaseEntry struct {
	runID               string
	ownerUserID         string
	dataOperatorIDs     []string
	inferenceOperatorID string
	judgeOperatorID     string
	tribunalOperatorID  string
	expiresAt           time.Time
}

type operatorWriterRole struct {
	operatorID string
	role       string
}

func (e evalOperatorLeaseEntry) writerRoles() []operatorWriterRole {
	roles := make([]operatorWriterRole, 0, len(e.dataOperatorIDs)+3)
	for _, id := range e.dataOperatorIDs {
		roles = append(roles, operatorWriterRole{operatorID: id, role: models.EvalOperatorLeaseRoleData})
	}
	if e.tribunalOperatorID != "" {
		roles = append(roles, operatorWriterRole{operatorID: e.tribunalOperatorID, role: models.EvalOperatorLeaseRoleTribunal})
	}
	if e.inferenceOperatorID != "" {
		roles = append(roles, operatorWriterRole{operatorID: e.inferenceOperatorID, role: models.EvalOperatorLeaseRoleInference})
	}
	if e.judgeOperatorID != "" && e.judgeOperatorID != e.inferenceOperatorID {
		roles = append(roles, operatorWriterRole{operatorID: e.judgeOperatorID, role: models.EvalOperatorLeaseRoleJudge})
	}
	return roles
}

// EvalOperatorLeaseService coordinates active evaluation run ledger isolation
// across all CLI and Console runners talking to one Gateway.
//
// Every Operator in a run's Data Roster has its commitment ledger bracketed
// across each assignment (memberLedger.verify). Another concurrent run writing
// to that Operator's ledger — whether as Data, Inference, Judge, or L2 Tribunal
// — injects unclaimed commitments inside the bracket and produces
// INVALID_EVIDENCE. Acquiring a lease fails closed before scheduling or
// execution whenever such an overlap exists.
type EvalOperatorLeaseService struct {
	mu     sync.Mutex
	leases map[string]evalOperatorLeaseEntry
	now    func() time.Time
}

// NewEvalOperatorLeaseService creates a Gateway-owned lease registry.
func NewEvalOperatorLeaseService() *EvalOperatorLeaseService {
	return &EvalOperatorLeaseService{
		leases: make(map[string]evalOperatorLeaseEntry),
		now:    time.Now,
	}
}

func validateEvalOperatorLeaseRunID(raw string) (string, error) {
	runID := strings.TrimSpace(raw)
	if runID == "" {
		return "", fmt.Errorf("eval operator lease run_id: %w", constants.ErrMissingRequiredField)
	}
	if len(runID) > maxEvalOperatorLeaseRunIDLen || strings.ContainsAny(runID, "/\\\r\n\t\x00") {
		return "", fmt.Errorf("eval operator lease run_id: %w", constants.ErrValidationFailed)
	}
	return runID, nil
}

// Acquire acquires or renews the ledger lease for req.RunID on behalf of
// ownerUserID. When an active lease already exists for req.RunID under a
// different ownerUserID, Acquire fails closed with constants.ErrForbidden.
func (s *EvalOperatorLeaseService) Acquire(ownerUserID string, req models.EvalOperatorLeaseRequest) (models.EvalOperatorLeaseResponse, *models.EvalOperatorLeaseConflict, error) {
	runID, err := validateEvalOperatorLeaseRunID(req.RunID)
	if err != nil {
		return models.EvalOperatorLeaseResponse{}, nil, err
	}
	owner := strings.TrimSpace(ownerUserID)
	dataIDs := normalizeOperatorIDList(req.DataOperatorIDs)
	if len(dataIDs) == 0 {
		return models.EvalOperatorLeaseResponse{}, nil, fmt.Errorf("eval operator lease data_operator_ids: %w", constants.ErrMissingRequiredField)
	}
	if len(dataIDs) > maxEvalOperatorLeaseDataOps {
		return models.EvalOperatorLeaseResponse{}, nil, fmt.Errorf("eval operator lease data_operator_ids exceeds %d: %w", maxEvalOperatorLeaseDataOps, constants.ErrValidationFailed)
	}
	if req.TTLSeconds < 0 {
		return models.EvalOperatorLeaseResponse{}, nil, fmt.Errorf("eval operator lease ttl_seconds must be non-negative: %w", constants.ErrValidationFailed)
	}
	ttl := defaultEvalOperatorLeaseTTL
	if req.TTLSeconds > 0 {
		ttl = time.Duration(req.TTLSeconds) * time.Second
		if ttl < minEvalOperatorLeaseTTL {
			ttl = minEvalOperatorLeaseTTL
		}
		if ttl > maxEvalOperatorLeaseTTL {
			ttl = maxEvalOperatorLeaseTTL
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now().UTC()
	s.pruneExpiredLocked(now)

	if existing, ok := s.leases[runID]; ok {
		if existing.ownerUserID != "" && existing.ownerUserID != owner {
			return models.EvalOperatorLeaseResponse{}, nil, fmt.Errorf("eval operator lease %s: %w", runID, constants.ErrForbidden)
		}
	} else if len(s.leases) >= maxEvalOperatorLeaseEntries {
		return models.EvalOperatorLeaseResponse{}, nil, fmt.Errorf("eval operator lease registry full: %w", constants.ErrServiceUnavailable)
	}

	incoming := evalOperatorLeaseEntry{
		runID:               runID,
		ownerUserID:         owner,
		dataOperatorIDs:     dataIDs,
		inferenceOperatorID: strings.TrimSpace(req.InferenceOperatorID),
		judgeOperatorID:     strings.TrimSpace(req.JudgeOperatorID),
		tribunalOperatorID:  strings.TrimSpace(req.TribunalOperatorID),
		expiresAt:           now.Add(ttl),
	}

	// Evaluate conflicts in deterministic run_id order.
	existingIDs := make([]string, 0, len(s.leases))
	for id := range s.leases {
		if id != runID {
			existingIDs = append(existingIDs, id)
		}
	}
	sort.Strings(existingIDs)

	for _, id := range existingIDs {
		existing := s.leases[id]
		if conflict := checkEvalOperatorLeaseConflict(existing, incoming); conflict != nil {
			return models.EvalOperatorLeaseResponse{}, conflict, fmt.Errorf("%s: %w", conflict.Error, constants.ErrEvalOperatorLedgerConflict)
		}
	}

	s.leases[runID] = incoming
	return models.EvalOperatorLeaseResponse{
		RunID:               incoming.runID,
		ExpiresAt:           incoming.expiresAt,
		DataOperatorIDs:     slices.Clone(incoming.dataOperatorIDs),
		InferenceOperatorID: incoming.inferenceOperatorID,
		JudgeOperatorID:     incoming.judgeOperatorID,
		TribunalOperatorID:  incoming.tribunalOperatorID,
	}, nil, nil
}

// Release releases the lease held by runID if owned by ownerUserID. Attempting
// to release another owner's active lease fails closed with constants.ErrForbidden.
func (s *EvalOperatorLeaseService) Release(ownerUserID, runID string) (bool, error) {
	id, err := validateEvalOperatorLeaseRunID(runID)
	if err != nil {
		return false, err
	}
	owner := strings.TrimSpace(ownerUserID)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneExpiredLocked(s.now().UTC())
	existing, existed := s.leases[id]
	if !existed {
		return false, nil
	}
	if existing.ownerUserID != "" && existing.ownerUserID != owner {
		return false, fmt.Errorf("eval operator lease %s: %w", id, constants.ErrForbidden)
	}
	delete(s.leases, id)
	return true, nil
}

func (s *EvalOperatorLeaseService) pruneExpiredLocked(now time.Time) {
	for id, lease := range s.leases {
		if !lease.expiresAt.After(now) {
			delete(s.leases, id)
		}
	}
}

func checkEvalOperatorLeaseConflict(existing, incoming evalOperatorLeaseEntry) *models.EvalOperatorLeaseConflict {
	// Rule 1: incoming's bracketed Data Operators cannot be written to by existing in any role.
	for _, dataOp := range incoming.dataOperatorIDs {
		for _, w := range existing.writerRoles() {
			if w.operatorID == dataOp {
				return newLeaseConflict(dataOp, existing.runID, w.role, models.EvalOperatorLeaseRoleData)
			}
		}
	}
	// Rule 2: incoming's non-data writers cannot write to existing's bracketed Data Operators.
	for _, w := range incoming.writerRoles() {
		if w.role == models.EvalOperatorLeaseRoleData {
			continue
		}
		if slices.Contains(existing.dataOperatorIDs, w.operatorID) {
			return newLeaseConflict(w.operatorID, existing.runID, models.EvalOperatorLeaseRoleData, w.role)
		}
	}
	return nil
}

func newLeaseConflict(operatorID, conflictingRunID, conflictingRole, requestedRole string) *models.EvalOperatorLeaseConflict {
	msg := fmt.Sprintf(
		"operator %s cannot serve %s while run %s holds it for %s (commitment ledger bracketing requires an isolated Data Operator)",
		operatorID, requestedRole, conflictingRunID, conflictingRole,
	)
	return &models.EvalOperatorLeaseConflict{
		Error:            msg,
		OperatorID:       operatorID,
		ConflictingRunID: conflictingRunID,
		ConflictingRole:  conflictingRole,
		RequestedRole:    requestedRole,
	}
}

func normalizeOperatorIDList(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, id := range raw {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || slices.Contains(out, trimmed) {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

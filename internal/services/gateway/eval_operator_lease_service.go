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
	defaultEvalOperatorLeaseTTL = 120 * time.Second
	minEvalOperatorLeaseTTL     = 10 * time.Second
	maxEvalOperatorLeaseTTL     = 600 * time.Second
)

type evalOperatorLeaseEntry struct {
	runID               string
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
		roles = append(roles, operatorWriterRole{operatorID: id, role: "data"})
	}
	if e.tribunalOperatorID != "" {
		roles = append(roles, operatorWriterRole{operatorID: e.tribunalOperatorID, role: "tribunal"})
	}
	if e.judgeOperatorID != "" {
		roles = append(roles, operatorWriterRole{operatorID: e.judgeOperatorID, role: "judge"})
	}
	if e.inferenceOperatorID != "" {
		roles = append(roles, operatorWriterRole{operatorID: e.inferenceOperatorID, role: "inference"})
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

// Acquire acquires or renews the ledger lease for req.RunID.
func (s *EvalOperatorLeaseService) Acquire(req models.EvalOperatorLeaseRequest) (models.EvalOperatorLeaseResponse, *models.EvalOperatorLeaseConflict, error) {
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		return models.EvalOperatorLeaseResponse{}, nil, fmt.Errorf("eval operator lease run_id: %w", constants.ErrMissingRequiredField)
	}
	dataIDs := normalizeOperatorIDList(req.DataOperatorIDs)
	if len(dataIDs) == 0 {
		return models.EvalOperatorLeaseResponse{}, nil, fmt.Errorf("eval operator lease data_operator_ids: %w", constants.ErrMissingRequiredField)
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

	incoming := evalOperatorLeaseEntry{
		runID:               runID,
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

// Release releases the lease held by runID, if present.
func (s *EvalOperatorLeaseService) Release(runID string) bool {
	id := strings.TrimSpace(runID)
	if id == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneExpiredLocked(s.now().UTC())
	_, existed := s.leases[id]
	delete(s.leases, id)
	return existed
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
				return newLeaseConflict(dataOp, existing.runID, w.role, "data")
			}
		}
	}
	// Rule 2: incoming's non-data writers cannot write to existing's bracketed Data Operators.
	for _, w := range incoming.writerRoles() {
		if w.role == "data" {
			continue
		}
		if slices.Contains(existing.dataOperatorIDs, w.operatorID) {
			return newLeaseConflict(w.operatorID, existing.runID, "data", w.role)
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

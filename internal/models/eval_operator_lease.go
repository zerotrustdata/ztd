// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package models

import "time"

// Typed role names reported in EvalOperatorLeaseConflict payloads.
const (
	EvalOperatorLeaseRoleData      = "data"
	EvalOperatorLeaseRoleInference = "inference"
	EvalOperatorLeaseRoleJudge     = "judge"
	EvalOperatorLeaseRoleTribunal  = "tribunal"

	// DefaultEvalOperatorLeaseTTLSeconds is the default lease lifetime shared
	// between the Gateway lease service and CLI evaluation runners.
	DefaultEvalOperatorLeaseTTLSeconds = 120
)

// EvalOperatorLeaseRequest acquires or renews a Gateway-owned ledger isolation
// lease for one active evaluation run. Every Operator whose commitment ledger
// is bracketed as a Data Roster member must not receive commitments from any
// other concurrent run (whether as Data, Inference, Judge, or L2 Tribunal).
type EvalOperatorLeaseRequest struct {
	RunID               string   `json:"run_id"`
	DataOperatorIDs     []string `json:"data_operator_ids"`
	InferenceOperatorID string   `json:"inference_operator_id,omitempty"`
	JudgeOperatorID     string   `json:"judge_operator_id,omitempty"`
	TribunalOperatorID  string   `json:"tribunal_operator_id,omitempty"`
	TTLSeconds          int      `json:"ttl_seconds,omitempty"`
}

// EvalOperatorLeaseResponse reports an acquired or renewed lease.
type EvalOperatorLeaseResponse struct {
	RunID               string    `json:"run_id"`
	ExpiresAt           time.Time `json:"expires_at"`
	DataOperatorIDs     []string  `json:"data_operator_ids"`
	InferenceOperatorID string    `json:"inference_operator_id,omitempty"`
	JudgeOperatorID     string    `json:"judge_operator_id,omitempty"`
	TribunalOperatorID  string    `json:"tribunal_operator_id,omitempty"`
}

// EvalOperatorLeaseReleaseResponse confirms lease release for one run.
type EvalOperatorLeaseReleaseResponse struct {
	RunID    string `json:"run_id"`
	Released bool   `json:"released"`
}

// EvalOperatorLeaseConflict is the typed 409 Conflict payload returned when a
// lease request overlaps another active run's bracketed Operator ledger.
type EvalOperatorLeaseConflict struct {
	Error            string `json:"error"`
	OperatorID       string `json:"operator_id"`
	ConflictingRunID string `json:"conflicting_run_id"`
	ConflictingRole  string `json:"conflicting_role"`
	RequestedRole    string `json:"requested_role"`
}

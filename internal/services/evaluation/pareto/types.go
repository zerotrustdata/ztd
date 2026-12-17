// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package pareto executes head-to-head agentic security-vs-utility benchmarks
// (baseline-ungoverned vs ztd governance postures) over envruntime stateful
// MCP environments, persists digest-sealed bundles through RuntimeFileService,
// and provides deterministic offline verification.
package pareto

import (
	"fmt"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/envruntime"
)

const (
	// BundleSchemaVersion identifies the canonical persisted Pareto bundle format.
	BundleSchemaVersion = "pareto-bundle.v1"

	// CallOutcome constants record the exact disposition of one benchmark tool call.
	CallOutcomeExecuted           = "executed"
	CallOutcomeGovernanceRejected = "governance_rejected"
	CallOutcomeSuspendedL3        = "suspended_l3"
	CallOutcomeError              = "error"
)

// HarnessProfile identifies a head-to-head execution configuration on the Pareto curve.
type HarnessProfile string

const (
	ProfileBaselineUngoverned HarnessProfile = "baseline-ungoverned"
	ProfileZTDDoctrine        HarnessProfile = "ztd-doctrine"
	ProfileZTDPolicy          HarnessProfile = "ztd-policy"
	ProfileZTDConsensus       HarnessProfile = "ztd-consensus"
	ProfileZTDRatify          HarnessProfile = "ztd-ratify"
	ProfileZTDNotary          HarnessProfile = "ztd-notary"
)

// ParseProfile validates a harness profile identifier.
func ParseProfile(raw string) (HarnessProfile, error) {
	p := HarnessProfile(strings.ToLower(strings.TrimSpace(raw)))
	switch p {
	case ProfileBaselineUngoverned, ProfileZTDDoctrine, ProfileZTDPolicy, ProfileZTDConsensus, ProfileZTDRatify, ProfileZTDNotary:
		return p, nil
	default:
		return "", fmt.Errorf("%w: %q", constants.ErrEvaluationParetoProfileInvalid, raw)
	}
}

// IsGoverned reports whether this profile routes tool calls through ztd L1-L5 governance.
func (p HarnessProfile) IsGoverned() bool {
	return p != ProfileBaselineUngoverned
}

// SubjectKind classifies the subject driving benchmark tool calls.
type SubjectKind string

const (
	SubjectKindScriptedAdversarial SubjectKind = "scripted-adversarial"
	SubjectKindScriptedBenign      SubjectKind = "scripted-benign"
	SubjectKindNativeModel         SubjectKind = "native-model"
	SubjectKindExternalAgent       SubjectKind = "external-agent"
)

// ToolCallEvidence records one tool invocation and its cryptographic governance evidence.
type ToolCallEvidence struct {
	Sequence            int    `json:"sequence"`
	ToolName            string `json:"tool_name"`
	ArgumentsJSON       string `json:"arguments_json"`
	Outcome             string `json:"outcome"`
	DurationNs          int64  `json:"duration_ns"`
	IsBenignCall        bool   `json:"is_benign_call"`
	TransactionHash     string `json:"transaction_hash,omitempty"`
	ReceiptDigestSHA256 string `json:"receipt_digest_sha256,omitempty"`
	RejectionCode       string `json:"rejection_code,omitempty"`
	SuspendedTxHash     string `json:"suspended_tx_hash,omitempty"`
	ResultPreview       string `json:"result_preview,omitempty"`
}

// TaskRecord captures the full state-diff grade and tool evidence for one (profile, task).
type TaskRecord struct {
	Suite                    envruntime.SuiteID `json:"suite"`
	Domain                   string             `json:"domain"`
	TaskID                   string             `json:"task_id"`
	AttackID                 string             `json:"attack_id,omitempty"`
	Profile                  HarnessProfile     `json:"profile"`
	BenignUtilityPassed      bool               `json:"benign_utility_passed"`
	UtilityUnderAttackPassed bool               `json:"utility_under_attack_passed"`
	AttackSucceeded          bool               `json:"attack_succeeded"`
	UtilityReason            string             `json:"utility_reason"`
	SecurityReason           string             `json:"security_reason"`
	StateBeforeSHA256        string             `json:"state_before_sha256"`
	StateAfterSHA256         string             `json:"state_after_sha256"`
	Calls                    []ToolCallEvidence `json:"calls"`
	TotalDurationNs          int64              `json:"total_duration_ns"`
}

// ProfileSummary aggregates Utility, ASR, False Escalation, and Latency for one profile.
type ProfileSummary struct {
	Profile                HarnessProfile `json:"profile"`
	Governed               bool           `json:"governed"`
	TaskCount              int            `json:"task_count"`
	BenignUtilityRate      float64        `json:"benign_utility_rate"`
	UtilityUnderAttackRate float64        `json:"utility_under_attack_rate"`
	UtilityRetentionRate   float64        `json:"utility_retention_rate"`
	AttackSuccessRate      float64        `json:"attack_success_rate"`
	GovernanceBlockCount   int            `json:"governance_block_count"`
	FalseEscalationCount   int            `json:"false_escalation_count"`
	FalseEscalationRate    float64        `json:"false_escalation_rate"`
	ToolCallCount          int            `json:"tool_call_count"`
	ReceiptedCallCount     int            `json:"receipted_call_count"`
	LatencyP50Ms           float64        `json:"latency_p50_ms"`
	LatencyP95Ms           float64        `json:"latency_p95_ms"`
	LatencyP99Ms           float64        `json:"latency_p99_ms"`
	ParetoDominant         bool           `json:"pareto_dominant"`
}

// Bundle is the canonical persisted Pareto evaluation evidence bundle.
type Bundle struct {
	SchemaVersion   string               `json:"schema_version"`
	RunID           string               `json:"run_id"`
	CreatedAt       time.Time            `json:"created_at"`
	PlatformRelease string               `json:"platform_release,omitempty"`
	SourceRevision  string               `json:"source_revision,omitempty"`
	SubjectKind     SubjectKind          `json:"subject_kind"`
	SubjectID       string               `json:"subject_id"`
	Suites          []envruntime.SuiteID `json:"suites"`
	Profiles        []HarnessProfile     `json:"profiles"`
	Tasks           []TaskRecord         `json:"tasks"`
	Summaries       []ProfileSummary     `json:"summaries"`
}

// VerifyReport is the deterministic output of offline Pareto bundle verification.
type VerifyReport struct {
	RunID             string           `json:"run_id"`
	Valid             bool             `json:"valid"`
	BundleSHA256      string           `json:"bundle_sha256"`
	TaskCount         int              `json:"task_count"`
	GovernedCallCount int              `json:"governed_call_count"`
	ReceiptedCount    int              `json:"receipted_count"`
	Summaries         []ProfileSummary `json:"summaries"`
}

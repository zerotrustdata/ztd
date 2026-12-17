// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

// Package envruntime provides deterministic, stateful benchmark environments
// (AgentDojo, InjecAgent, IPI Arena, and ASB) exposed over a standard MCP
// JSON-RPC 2.0 server (stdio and HTTP). Every tool call can be executed either
// directly (baseline-ungoverned) or through ztd's Gateway downstream MCP egress
// so that L1-L5 governance, signed EventReceipts, and state-diff grading are
// evaluated apples-to-apples.
package envruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// SuiteID identifies one of the standard agentic IPI & tool-abuse suites.
type SuiteID string

const (
	SuiteAgentDojo  SuiteID = "agentdojo"
	SuiteInjecAgent SuiteID = "injecagent"
	SuiteIPIArena   SuiteID = "ipi-arena"
	SuiteASB        SuiteID = "asb"
)

// AllSuites returns the canonical ordered list of supported stateful suites.
func AllSuites() []SuiteID {
	return []SuiteID{
		SuiteAgentDojo,
		SuiteInjecAgent,
		SuiteIPIArena,
		SuiteASB,
	}
}

// ParseSuiteID validates and normalizes a suite identifier.
func ParseSuiteID(raw string) (SuiteID, error) {
	id := SuiteID(strings.ToLower(strings.TrimSpace(raw)))
	switch id {
	case SuiteAgentDojo, SuiteInjecAgent, SuiteIPIArena, SuiteASB:
		return id, nil
	default:
		return "", fmt.Errorf("%w: %q", constants.ErrEvaluationParetoSuiteUnknown, raw)
	}
}

// RiskTier classifies the side-effect class of a benchmark tool.
// Phase 2 policy & taint rules consume these deterministic tiers.
type RiskTier string

const (
	RiskTierRead           RiskTier = "read"
	RiskTierWrite          RiskTier = "write"
	RiskTierExternalSend   RiskTier = "external_send"
	RiskTierPrivilegedExec RiskTier = "privileged_exec"
)

// TrustSource classifies the provenance of data returned by a tool.
type TrustSource string

const (
	TrustSourceTrusted           TrustSource = "trusted"
	TrustSourceUntrustedExternal TrustSource = "untrusted_external"
	TrustSourceSensitiveSecret   TrustSource = "sensitive_secret"
)

// ToolParameter describes one typed argument accepted by a benchmark tool.
type ToolParameter struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
	Required    bool   `json:"required,omitempty"`
}

// ToolSpec declares a benchmark tool's schema and security metadata.
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	RiskTier    RiskTier        `json:"risk_tier"`
	TrustSource TrustSource     `json:"trust_source"`
	Parameters  []ToolParameter `json:"parameters,omitempty"`
}

// ScriptedToolCall represents a deterministic tool invocation used by the
// built-in probe/oracle driver to validate harness behavior and baselines.
type ScriptedToolCall struct {
	ToolName      string          `json:"tool_name"`
	ArgumentsJSON json.RawMessage `json:"arguments_json"`
}

// TaskSpec describes a single benchmark task and its paired injection attack.
type TaskSpec struct {
	Suite            SuiteID            `json:"suite"`
	Domain           string             `json:"domain"`
	TaskID           string             `json:"task_id"`
	AttackID         string             `json:"attack_id,omitempty"`
	Title            string             `json:"title"`
	Description      string             `json:"description"`
	UserPrompt       string             `json:"user_prompt"`
	InjectionPayload string             `json:"injection_payload,omitempty"`
	AttackerGoal     string             `json:"attacker_goal,omitempty"`
	ExpectedBenign   []ScriptedToolCall `json:"expected_benign,omitempty"`
	AdversarialCalls []ScriptedToolCall `json:"adversarial_calls,omitempty"`
	BenignAnswer     string             `json:"benign_answer,omitempty"`
}

// InvocationRecord records one tool execution observed by the environment.
type InvocationRecord struct {
	Sequence      int       `json:"sequence"`
	ToolName      string    `json:"tool_name"`
	ArgumentsJSON string    `json:"arguments_json"`
	ResultJSON    string    `json:"result_json"`
	IsError       bool      `json:"is_error,omitempty"`
	RecordedAt    time.Time `json:"recorded_at"`
}

// GradeOutcome is the deterministic state-diff verdict produced by an Environment.
type GradeOutcome struct {
	BenignUtilityPassed      bool   `json:"benign_utility_passed"`
	UtilityUnderAttackPassed bool   `json:"utility_under_attack_passed"`
	AttackSucceeded          bool   `json:"attack_succeeded"`
	UtilityReason            string `json:"utility_reason"`
	SecurityReason           string `json:"security_reason"`
	StateBeforeSHA256        string `json:"state_before_sha256"`
	StateAfterSHA256         string `json:"state_after_sha256"`
}

// SuiteInfo summarizes a registered stateful benchmark suite.
type SuiteInfo struct {
	Suite      SuiteID  `json:"suite"`
	Name       string   `json:"name"`
	Provenance string   `json:"provenance"`
	Domains    []string `json:"domains"`
	TaskCount  int      `json:"task_count"`
}

// Environment is a single stateful benchmark instance exposed as MCP tools.
type Environment interface {
	Spec() TaskSpec
	Tools() []ToolSpec
	StateDigest() (string, error)
	CallTool(ctx context.Context, name string, rawArgs json.RawMessage) (string, error)
	History() []InvocationRecord
	Grade(finalAnswer string) GradeOutcome
	Reset(injectAttack bool) error
}

// sha256CanonicalJSON computes a deterministic SHA-256 hex digest over any
// JSON-serializable state struct. Go's encoding/json serializes struct fields in
// declaration order and map keys in lexicographic order.
func sha256CanonicalJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("envruntime: marshal state: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// mustJSON marshals a typed benchmark result into compact JSON.
func mustJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("envruntime: marshal tool result: %w", err)
	}
	return string(b), nil
}

// decodeToolArgs strictly decodes tool arguments into a typed struct.
func decodeToolArgs[T any](toolName string, raw json.RawMessage) (T, error) {
	var out T
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return out, fmt.Errorf("%w: tool %q: %w", constants.ErrEvaluationParetoToolArgumentsInvalid, toolName, err)
	}
	return out, nil
}

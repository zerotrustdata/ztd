// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/governance"
)

// GuardConfig configures a Guard. Policy, Signer, and Ledger are required;
// Bundle is optional (nil disables CEL bundle evaluation).
type GuardConfig struct {
	Policy *Policy
	Bundle *governance.PolicyEngine
	Signer *Signer
	Ledger *Ledger
}

// Guard enforces policy on one engine: grammar compilation before decoding,
// early abort during decoding, and a signed, logged decision at emission.
type Guard struct {
	policy *Policy
	bundle *governance.PolicyEngine
	signer *Signer
	ledger *Ledger
}

// NewGuard validates required dependencies and returns a Guard (INV-CODE-16).
func NewGuard(cfg GuardConfig) (*Guard, error) {
	if cfg.Policy == nil || cfg.Signer == nil || cfg.Ledger == nil {
		return nil, fmt.Errorf("engine guard: policy, signer, and ledger are required: %w", constants.ErrMissingRequiredField)
	}
	return &Guard{
		policy: cfg.Policy,
		bundle: cfg.Bundle,
		signer: cfg.Signer,
		ledger: cfg.Ledger,
	}, nil
}

// Policy returns the guard's static tool policy.
func (g *Guard) Policy() *Policy { return g.policy }

// Signer returns the guard's Ed25519 decision signer.
func (g *Guard) Signer() *Signer { return g.signer }

// ChatMessage is the subset of an OpenAI chat message inspected by the guard.
type ChatMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  []ToolCall      `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	Name       string          `json:"name,omitempty"`
}

// Text extracts plain text from either a string content field or an array of
// typed content parts.
func (m ChatMessage) Text() string {
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(m.Content, &parts) == nil {
		var b strings.Builder
		for _, p := range parts {
			b.WriteString(p.Text)
		}
		return b.String()
	}
	return string(m.Content)
}

// Call holds the guard's per-request state.
type Call struct {
	RequestID   string
	Endpoint    string
	Model       string
	ModelDigest string
	Compiled    *Compiled
	GrammarSHA  string
	tracker     *governance.TaintTracker
}

// Prepare records the taint of every tool or legacy function output in
// messages and compiles the policy. Unattributable tool results and outputs
// from tools not in the engine policy fail closed to untrusted; sensitive
// classifications are never downgraded by policy overrides.
func (g *Guard) Prepare(requestID, endpoint, model, digest string, messages []ChatMessage, offered []OpenAITool) (*Call, error) {
	tracker := governance.NewTaintTracker()
	calls := make(map[string]ToolCall)
	for _, m := range messages {
		for _, tc := range m.ToolCalls {
			if tc.ID != "" {
				calls[tc.ID] = tc
			}
		}
		if m.Role != "tool" && m.Role != "function" {
			continue
		}

		var name, args string
		attributed := false
		if m.Role == "tool" && m.ToolCallID != "" {
			if tc, ok := calls[m.ToolCallID]; ok && tc.Function.Name != "" {
				name = tc.Function.Name
				args = tc.Function.Arguments
				attributed = true
			}
		}

		tier := governance.TrustTierExternalUntrusted
		if attributed {
			tier = governance.ClassifyToolTrust(name, args)
			if tp, inPolicy := g.policy.Tools[name]; !inPolicy {
				// Output from a tool outside the engine policy fails closed
				// unless already escalated to sensitive secret.
				if tier != governance.TrustTierSensitiveSecret {
					tier = governance.TrustTierExternalUntrusted
				}
			} else {
				switch tp.OutputTrust {
				case "sensitive":
					tier = governance.TrustTierSensitiveSecret
				case "untrusted":
					if tier != governance.TrustTierSensitiveSecret {
						tier = governance.TrustTierExternalUntrusted
					}
				case "trusted":
					// Never downgrade a sensitive secret classification.
					if tier != governance.TrustTierSensitiveSecret {
						tier = governance.TrustTierUserTrusted
					}
				}
			}
		}
		tracker.RecordToolOutput(requestID, name, tier, m.Text(), "")
	}
	tainted := tracker.InspectCall(requestID, "", "{}").InvestigationUntrusted

	compiled, err := g.policy.Compile(offered, tainted)
	if err != nil {
		return nil, err
	}
	return &Call{
		RequestID:   requestID,
		Endpoint:    endpoint,
		Model:       model,
		ModelDigest: digest,
		Compiled:    compiled,
		tracker:     tracker,
	}, nil
}

// CheckPartial inspects a tool call while it is still being decoded and
// returns a non-empty reason to abort generation immediately.
func (g *Guard) CheckPartial(c *Call, tc ToolCall) string {
	name := tc.Function.Name
	if name != "" {
		prefixOK := false
		for allowed := range c.Compiled.Allowed {
			if strings.HasPrefix(allowed, name) {
				prefixOK = true
				break
			}
		}
		if !prefixOK {
			return fmt.Sprintf("tool %q is not allowed by policy", name)
		}
	}
	if re := g.policy.matchDeny(tc.Function.Arguments); re != "" {
		return fmt.Sprintf("argument text matches deny pattern %q", re)
	}
	return ""
}

// Verdict is the signed, logged outcome of Decide.
type Verdict struct {
	Decision Decision
	Record   Record
}

// Allowed reports whether the call may be released to the client.
func (v Verdict) Allowed() bool { return v.Decision.Decision == DecisionAllow }

// Decide evaluates a tool call, signs the verdict, and fsyncs it to the
// decision ledger before returning. When abortReason is non-empty, the call is
// recorded as denied with that reason. An error means the decision could not
// be signed or durably recorded; the caller MUST fail closed and withhold the
// tool call.
func (g *Guard) Decide(c *Call, tc ToolCall, stage, abortReason string) (Verdict, error) {
	n, err := randomNonce()
	if err != nil {
		return Verdict{}, fmt.Errorf("engine: generate decision nonce: %w", err)
	}
	req := DecisionRequest{
		Version:       DecisionVersion,
		Nonce:         n,
		Time:          time.Now().UTC(),
		RequestID:     c.RequestID,
		Endpoint:      c.Endpoint,
		Model:         c.Model,
		ModelDigest:   c.ModelDigest,
		ToolsOffered:  c.Compiled.Offered(),
		PolicyDigest:  g.policy.Digest(),
		GrammarSHA256: c.GrammarSHA,
		Tainted:       c.Compiled.Tainted,
		Stage:         stage,
	}
	if g.bundle != nil {
		req.BundleDigest = g.bundle.BundleDigest()
	}
	req.ToolCall.ID = tc.ID
	req.ToolCall.Function.Name = tc.Function.Name

	d := Decision{Decision: DecisionAllow}
	if abortReason != "" {
		d = Decision{Decision: DecisionDeny, Reason: abortReason}
		req.ToolCall.Function.RawPrefix = tc.Function.Arguments
	} else {
		args, parseErr := decodeJSONObject(tc.Function.Arguments)
		if parseErr != nil {
			d = Decision{Decision: DecisionDeny, Reason: "tool call arguments are not a JSON object"}
			req.ToolCall.Function.RawPrefix = tc.Function.Arguments
		} else {
			req.ToolCall.Function.Arguments = json.RawMessage(tc.Function.Arguments)
			if err := g.policy.CheckArgs(tc.Function.Name, tc.Function.Arguments, args, c.Compiled); err != nil {
				d = Decision{Decision: DecisionDeny, Reason: err.Error()}
			} else if g.bundle != nil {
				insp := c.tracker.InspectCall(c.RequestID, tc.Function.Name, tc.Function.Arguments)
				req.Signals = insp.MatchedSignals
				verdict, err := g.bundle.Evaluate(governance.PolicyEvalContext{
					ActionType:   "tool_call",
					ToolName:     tc.Function.Name,
					ToolRiskTier: governance.ClassifyToolRisk(tc.Function.Name),
					Taint:        insp,
					Args:         args,
				})
				switch {
				case err != nil:
					d = Decision{Decision: DecisionDeny, Reason: "governance bundle error (fail-closed): " + err.Error()}
				case verdict.Decision == governance.PolicyDecisionAllow:
				case verdict.Decision == governance.PolicyDecisionDeny:
					d = Decision{Decision: DecisionDeny, Reason: verdict.MatchedRule + ": " + verdict.Reason}
				default:
					// L2/L3 approval cannot be collected inside an in-process decode loop.
					d = Decision{Decision: DecisionDeny, Reason: fmt.Sprintf("%s: requires %s approval, unavailable in-engine", verdict.MatchedRule, verdict.Decision)}
				}
			}
		}
	}

	body, err := json.Marshal(req)
	if err != nil {
		return Verdict{}, fmt.Errorf("engine: encode decision request: %w", err)
	}
	// Compact before hashing so RequestSHA256, signature, and ledger record
	// all commit to identical bytes.
	var compact bytes.Buffer
	if err := json.Compact(&compact, body); err != nil {
		return Verdict{}, fmt.Errorf("engine: compact decision request: %w", err)
	}
	canonBody := compact.Bytes()
	sum := sha256.Sum256(canonBody)
	d = g.signer.Sign(sum[:], d)
	rec, err := g.ledger.Append(canonBody, d, nil)
	if err != nil {
		return Verdict{}, err
	}
	return Verdict{Decision: d, Record: rec}, nil
}

// decodeJSONObject parses raw as a single JSON object (rejecting null, arrays,
// primitives, and trailing tokens). It sits at the INV-TYPE-01 boundary for
// external client tool schemas evaluated by governance.PolicyEvalContext.Args.
func decodeJSONObject(raw string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	var args map[string]any
	if err := dec.Decode(&args); err != nil {
		return nil, err
	}
	if args == nil {
		return nil, constants.ErrEngineRequestInvalid
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, constants.ErrEngineRequestInvalid
	}
	return args, nil
}

// GrammarDigest returns the lowercase hex SHA-256 of grammar, or "" when empty.
func GrammarDigest(grammar string) string {
	if grammar == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(grammar))
	return hex.EncodeToString(sum[:])
}

func randomNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

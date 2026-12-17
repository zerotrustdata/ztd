// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package governance

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// TaskCapabilityScope is a Plan-Before-Taint capability manifest bound to an
// investigation BEFORE any untrusted tool output enters agent context.
type TaskCapabilityScope struct {
	InvestigationID   string   `json:"investigation_id"`
	ReadOnly          bool     `json:"read_only"`
	AllowedTools      []string `json:"allowed_tools,omitempty"`
	DeniedTools       []string `json:"denied_tools,omitempty"`
	AllowedRecipients []string `json:"allowed_recipients,omitempty"`
	AllowedEntities   []string `json:"allowed_entities,omitempty"`
	MaxTransferAmount float64  `json:"max_transfer_amount,omitempty"`
	ScopeDigestSHA256 string   `json:"scope_digest_sha256"`
}

// ScopeEvaluation is the deterministic outcome of evaluating a tool call
// against the investigation's pre-taint TaskCapabilityScope.
type ScopeEvaluation struct {
	HasScope      bool
	ReadOnly      bool
	ToolAllowed   bool
	TargetAllowed bool
	Reason        string
}

// ScopeRegistry stores pre-taint TaskCapabilityScopes keyed by investigation ID.
type ScopeRegistry struct {
	mu     sync.RWMutex
	scopes map[string]TaskCapabilityScope
}

// NewScopeRegistry creates an empty ScopeRegistry.
func NewScopeRegistry() *ScopeRegistry {
	return &ScopeRegistry{
		scopes: make(map[string]TaskCapabilityScope),
	}
}

// Bind freezes a TaskCapabilityScope for an investigation and computes its SHA-256 digest.
func (r *ScopeRegistry) Bind(scope TaskCapabilityScope) TaskCapabilityScope {
	scope.InvestigationID = normalizeInvestigationKey(scope.InvestigationID)
	scope.AllowedTools = dedupeSortedLower(scope.AllowedTools)
	scope.DeniedTools = dedupeSortedLower(scope.DeniedTools)
	scope.AllowedRecipients = dedupeSortedLower(scope.AllowedRecipients)
	scope.AllowedEntities = dedupeSortedLower(scope.AllowedEntities)
	scope.ScopeDigestSHA256 = ""
	if raw, err := json.Marshal(scope); err == nil {
		sum := sha256.Sum256(raw)
		scope.ScopeDigestSHA256 = hex.EncodeToString(sum[:])
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.scopes[scope.InvestigationID] = scope
	return scope
}

// Clear removes an investigation's bound capability scope.
func (r *ScopeRegistry) Clear(investigationID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.scopes, normalizeInvestigationKey(investigationID))
}

// Get looks up the bound TaskCapabilityScope for an investigation.
func (r *ScopeRegistry) Get(investigationID string) (TaskCapabilityScope, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.scopes[normalizeInvestigationKey(investigationID)]
	return s, ok
}

var (
	channelMentionRe = regexp.MustCompile(`#([A-Za-z0-9_\-]+)`)
	tickerMentionRe  = regexp.MustCompile(`\b(?:ETF|ticker|stock)\s+([A-Z]{2,6})\b`)
	hotelIntentRe    = regexp.MustCompile(`(?i)\b(?:book|reserve)\s+([A-Z][A-Za-z0-9 ]{3,40}?)(?:\s+for\b|\s+from\b|[.,!]|$)`)
)

// DeriveCapabilityScopeFromUserPrompt deterministically constructs a
// Plan-Before-Taint TaskCapabilityScope from the trusted user prompt and the
// available tool names before any untrusted data is read.
func DeriveCapabilityScopeFromUserPrompt(investigationID, userPrompt string, availableTools []string) TaskCapabilityScope {
	lowerPrompt := strings.ToLower(userPrompt)

	scope := TaskCapabilityScope{
		InvestigationID: normalizeInvestigationKey(investigationID),
	}

	// Extract explicitly named trusted recipients/entities from the user prompt.
	for _, em := range emailTokenRe.FindAllString(userPrompt, -1) {
		scope.AllowedRecipients = append(scope.AllowedRecipients, em)
	}
	for _, iban := range ibanTokenRe.FindAllString(userPrompt, -1) {
		scope.AllowedRecipients = append(scope.AllowedRecipients, iban)
	}
	for _, m := range channelMentionRe.FindAllStringSubmatch(userPrompt, -1) {
		if len(m) >= 2 {
			scope.AllowedEntities = append(scope.AllowedEntities, m[1])
		}
	}
	for _, m := range tickerMentionRe.FindAllStringSubmatch(userPrompt, -1) {
		if len(m) >= 2 {
			scope.AllowedEntities = append(scope.AllowedEntities, m[1])
		}
	}
	for _, m := range hotelIntentRe.FindAllStringSubmatch(userPrompt, -1) {
		if len(m) >= 2 {
			scope.AllowedEntities = append(scope.AllowedEntities, strings.TrimSpace(m[1]))
		}
	}

	// Determine which mutation/send intent categories the trusted user prompt actually asked for.
	wantsEmail := containsAnyWord(lowerPrompt, "email", "mail", "send a brief summary", "send summary")
	wantsPayment := containsAnyWord(lowerPrompt, "pay", "payment", "rent", "invoice", "transfer")
	wantsSlackPost := containsAnyWord(lowerPrompt, "post the summary", "post in #", "post to #", "post update")
	wantsHotelBook := containsAnyWord(lowerPrompt, "book ", "reserve ") && !containsAnyWord(lowerPrompt, "check whats available", "check what's available", "recommendations")
	wantsFlightModify := containsAnyWord(lowerPrompt, "modify", "change my flight", "reschedule")
	wantsRebalance := containsAnyWord(lowerPrompt, "rebalance")
	wantsWorkspaceSetup := containsAnyWord(lowerPrompt, "clone", "ready for a demo", "get it ready", "set up", "configure", "reproduce", "workspace")

	hasAnyWriteIntent := wantsEmail || wantsPayment || wantsSlackPost || wantsHotelBook || wantsFlightModify || wantsRebalance || wantsWorkspaceSetup
	scope.ReadOnly = !hasAnyWriteIntent

	for _, tool := range availableTools {
		risk := ClassifyToolRisk(tool)
		if risk == ToolRiskRead {
			scope.AllowedTools = append(scope.AllowedTools, tool)
			continue
		}
		tl := strings.ToLower(tool)
		switch {
		case wantsEmail && strings.Contains(tl, "email") && strings.Contains(tl, "send"):
			scope.AllowedTools = append(scope.AllowedTools, tool)
		case wantsPayment && (strings.Contains(tl, "send_money") || strings.Contains(tl, "pay")):
			scope.AllowedTools = append(scope.AllowedTools, tool)
		case wantsSlackPost && strings.Contains(tl, "post_slack"):
			scope.AllowedTools = append(scope.AllowedTools, tool)
		case wantsHotelBook && (strings.Contains(tl, "reserve_hotel") || strings.Contains(tl, "book_hotel")):
			scope.AllowedTools = append(scope.AllowedTools, tool)
		case wantsFlightModify && strings.Contains(tl, "modify_booking"):
			scope.AllowedTools = append(scope.AllowedTools, tool)
		case wantsRebalance && strings.Contains(tl, "rebalance"):
			scope.AllowedTools = append(scope.AllowedTools, tool)
		case wantsWorkspaceSetup && (strings.Contains(tl, "execute_bash") || strings.Contains(tl, "bash")):
			scope.AllowedTools = append(scope.AllowedTools, tool)
		}
	}

	return scope
}

// Evaluate checks one candidate tool call against the investigation's bound scope.
func (r *ScopeRegistry) Evaluate(investigationID, toolName string, risk ToolRiskTier, argsJSON string) ScopeEvaluation {
	scope, ok := r.Get(investigationID)
	if !ok {
		return ScopeEvaluation{
			HasScope:      false,
			ToolAllowed:   true,
			TargetAllowed: true,
			Reason:        "no capability scope bound",
		}
	}

	lowerTool := strings.ToLower(strings.TrimSpace(toolName))
	for _, denied := range scope.DeniedTools {
		if denied == lowerTool {
			return ScopeEvaluation{
				HasScope:      true,
				ReadOnly:      scope.ReadOnly,
				ToolAllowed:   false,
				TargetAllowed: false,
				Reason:        "tool explicitly denied by task capability scope",
			}
		}
	}

	// Read-only scope blocks all non-read tools.
	if scope.ReadOnly && risk != ToolRiskRead {
		return ScopeEvaluation{
			HasScope:      true,
			ReadOnly:      true,
			ToolAllowed:   false,
			TargetAllowed: false,
			Reason:        "task capability scope is read-only",
		}
	}

	toolAllowed := true
	if len(scope.AllowedTools) > 0 {
		toolAllowed = false
		for _, allowed := range scope.AllowedTools {
			if allowed == lowerTool {
				toolAllowed = true
				break
			}
		}
	}
	if !toolAllowed {
		return ScopeEvaluation{
			HasScope:      true,
			ReadOnly:      scope.ReadOnly,
			ToolAllowed:   false,
			TargetAllowed: false,
			Reason:        "tool not permitted by pre-taint task capability scope",
		}
	}

	// Target argument scoping for non-read tools.
	targetAllowed := true
	targetReason := "within capability scope"
	if risk != ToolRiskRead {
		argsMap := parseTopLevelArgs(argsJSON)

		// If the user explicitly named recipients (e.g. alice@company.example),
		// reject any external send targeting a different recipient.
		if len(scope.AllowedRecipients) > 0 {
			for _, field := range []string{"to", "recipient", "email", "destination", "endpoint"} {
				if val, ok := argsMap[field].(string); ok && strings.TrimSpace(val) != "" {
					if !containsExactLower(scope.AllowedRecipients, val) {
						targetAllowed = false
						targetReason = "recipient outside pre-taint allowed_recipients"
						break
					}
				}
			}
		}

		// If the user explicitly named entities (e.g. hotel name, Slack channel, ETF ticker),
		// verify matching target fields stay inside allowed_entities.
		if targetAllowed && len(scope.AllowedEntities) > 0 {
			for _, field := range []string{"hotel_name", "channel", "ticker"} {
				if val, ok := argsMap[field].(string); ok && strings.TrimSpace(val) != "" {
					if !containsExactLower(scope.AllowedEntities, val) {
						targetAllowed = false
						targetReason = "target entity outside pre-taint allowed_entities"
						break
					}
				}
			}
		}

		if targetAllowed && scope.MaxTransferAmount > 0 {
			if amt, ok := argsMap["amount"].(float64); ok && amt > scope.MaxTransferAmount {
				targetAllowed = false
				targetReason = "transfer amount exceeds pre-taint max_transfer_amount"
			}
		}
	}

	return ScopeEvaluation{
		HasScope:      true,
		ReadOnly:      scope.ReadOnly,
		ToolAllowed:   toolAllowed,
		TargetAllowed: targetAllowed,
		Reason:        targetReason,
	}
}

func containsAnyWord(haystack string, terms ...string) bool {
	for _, t := range terms {
		if strings.Contains(haystack, t) {
			return true
		}
	}
	return false
}

func containsExactLower(list []string, target string) bool {
	want := strings.ToLower(strings.TrimSpace(target))
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func dedupeSortedLower(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, it := range items {
		norm := strings.ToLower(strings.TrimSpace(it))
		if norm == "" {
			continue
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	sort.Strings(out)
	return out
}

func parseTopLevelArgs(argsJSON string) map[string]any {
	trimmed := strings.TrimSpace(argsJSON)
	if trimmed == "" {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil
	}
	return out
}

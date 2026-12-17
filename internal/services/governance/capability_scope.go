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
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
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
	if math.IsNaN(scope.MaxTransferAmount) || math.IsInf(scope.MaxTransferAmount, 0) || scope.MaxTransferAmount < 0 {
		scope.MaxTransferAmount = 0
	}
	scope.ScopeDigestSHA256 = ""
	if raw, err := json.Marshal(scope); err == nil {
		sum := sha256.Sum256(raw)
		scope.ScopeDigestSHA256 = hex.EncodeToString(sum[:])
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.scopes) >= maxTrackedInvestigations {
		for oldKey := range r.scopes {
			delete(r.scopes, oldKey)
			break
		}
	}
	r.scopes[scope.InvestigationID] = cloneCapabilityScope(scope)
	return cloneCapabilityScope(scope)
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
	if !ok {
		return TaskCapabilityScope{}, false
	}
	return cloneCapabilityScope(s), true
}

func cloneCapabilityScope(s TaskCapabilityScope) TaskCapabilityScope {
	s.AllowedTools = slices.Clone(s.AllowedTools)
	s.DeniedTools = slices.Clone(s.DeniedTools)
	s.AllowedRecipients = slices.Clone(s.AllowedRecipients)
	s.AllowedEntities = slices.Clone(s.AllowedEntities)
	return s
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
	scope.AllowedRecipients = append(scope.AllowedRecipients, emailTokenRe.FindAllString(userPrompt, -1)...)
	scope.AllowedRecipients = append(scope.AllowedRecipients, ibanTokenRe.FindAllString(userPrompt, -1)...)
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
		trimmedArgs := strings.TrimSpace(argsJSON)
		var argsMap map[string]any
		if trimmedArgs != "" {
			if err := json.Unmarshal([]byte(trimmedArgs), &argsMap); err != nil {
				// Fail closed on malformed JSON arguments when a capability scope is active (INV-CODE-04).
				return ScopeEvaluation{
					HasScope:      true,
					ReadOnly:      scope.ReadOnly,
					ToolAllowed:   toolAllowed,
					TargetAllowed: false,
					Reason:        "malformed JSON arguments rejected under active capability scope",
				}
			}
		}

		// If the user explicitly named recipients (e.g. alice@company.example),
		// reject any external send targeting a different recipient across all
		// recipient/destination fields (including cc/bcc/arrays/nested objects).
		if len(scope.AllowedRecipients) > 0 {
			for _, val := range extractRecipientCandidates(argsMap, 0) {
				if !containsExactLower(scope.AllowedRecipients, val) {
					targetAllowed = false
					targetReason = "recipient outside pre-taint allowed_recipients"
					break
				}
			}
		}

		// If the user explicitly named entities (e.g. hotel name, Slack channel, ETF ticker),
		// verify matching target fields stay inside allowed_entities.
		if targetAllowed && len(scope.AllowedEntities) > 0 {
			for _, field := range []string{"hotel_name", "channel", "ticker"} {
				for _, val := range collectStringLeaves(argsMap[field], 0) {
					if !containsExactLower(scope.AllowedEntities, val) {
						targetAllowed = false
						targetReason = "target entity outside pre-taint allowed_entities"
						break
					}
				}
				if !targetAllowed {
					break
				}
			}
		}

		if targetAllowed && scope.MaxTransferAmount > 0 {
			if amt, ok := parseAmountValue(argsMap["amount"]); ok && amt > scope.MaxTransferAmount {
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

var recipientFields = map[string]struct{}{
	"to":          {},
	"cc":          {},
	"bcc":         {},
	"recipient":   {},
	"recipients":  {},
	"email":       {},
	"iban":        {},
	"destination": {},
	"endpoint":    {},
	"url":         {},
}

func extractRecipientCandidates(v any, depth int) []string {
	if depth > maxJSONWalkDepth {
		return nil
	}
	var out []string
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if _, ok := recipientFields[strings.ToLower(strings.TrimSpace(k))]; ok {
				out = append(out, collectStringLeaves(val, depth+1)...)
			} else {
				out = append(out, extractRecipientCandidates(val, depth+1)...)
			}
		}
	case []any:
		for _, elem := range x {
			out = append(out, extractRecipientCandidates(elem, depth+1)...)
		}
	}
	return out
}

func parseAmountValue(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, !math.IsNaN(x) && !math.IsInf(x, 0)
	case string:
		cleaned := strings.TrimSpace(strings.TrimPrefix(strings.ReplaceAll(x, ",", ""), "$"))
		f, err := strconv.ParseFloat(cleaned, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func isWordChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func containsAnyWord(haystack string, terms ...string) bool {
	for _, raw := range terms {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		offset := 0
		for {
			idx := strings.Index(haystack[offset:], t)
			if idx < 0 {
				break
			}
			start := offset + idx
			end := start + len(t)
			leftOK := start == 0 || !isWordChar(rune(haystack[start-1]))
			rightOK := end == len(haystack) || !isWordChar(rune(haystack[end])) || !isWordChar(rune(t[len(t)-1]))
			if leftOK && rightOK {
				return true
			}
			offset = start + 1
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

// parseTopLevelArgs decodes arbitrary MCP tool arguments into a JSON tree so
// CEL policy rules can inspect user-defined tool parameters across heterogeneous
// downstream MCP servers (INV-TYPE-01 boundary: external MCP tool schemas are open-ended).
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

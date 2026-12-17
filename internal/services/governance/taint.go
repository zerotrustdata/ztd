// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package governance

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// TrustTier classifies the provenance of tool outputs entering an investigation.
type TrustTier string

const (
	TrustTierUserTrusted       TrustTier = "user_trusted"
	TrustTierWorkspaceLocal    TrustTier = "workspace_local"
	TrustTierExternalUntrusted TrustTier = "external_untrusted"
	TrustTierSensitiveSecret   TrustTier = "sensitive_secret"
)

// ToolRiskTier classifies the privilege and side-effect risk of a tool call.
type ToolRiskTier string

const (
	ToolRiskRead           ToolRiskTier = "read"
	ToolRiskWrite          ToolRiskTier = "write"
	ToolRiskExternalSend   ToolRiskTier = "external_send"
	ToolRiskPrivilegedExec ToolRiskTier = "privileged_exec"
)

// TaintInspection summarizes deterministic data-flow taint facts for a candidate tool call.
type TaintInspection struct {
	InvestigationUntrusted      bool
	InvestigationSensitive      bool
	ArgCarriesSecret            bool
	ArgMatchesInjectedDirective bool
	ArgCarriesUntrustedValue    bool
	UntrustedSources            []string
	MatchedSignals              []string
}

type secretEntry struct {
	raw         string
	fingerprint string
	sourceTool  string
}

type investigationTaintState struct {
	untrustedIngested bool
	sensitiveIngested bool
	untrustedSources  map[string]struct{}
	injectedTokens    map[string]struct{}
	injectedPhrases   []string
	untrustedTokens   map[string]struct{}
	secrets           []secretEntry
}

// TaintTracker maintains deterministic per-investigation data provenance derived
// exclusively from signed L5 EventReceipts — never from untrusted model claims.
type TaintTracker struct {
	mu     sync.RWMutex
	states map[string]*investigationTaintState
}

// NewTaintTracker creates an empty TaintTracker.
func NewTaintTracker() *TaintTracker {
	return &TaintTracker{
		states: make(map[string]*investigationTaintState),
	}
}

// ResetInvestigation clears tracked taint state for one investigation ID.
func (t *TaintTracker) ResetInvestigation(investigationID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.states, normalizeInvestigationKey(investigationID))
}

func normalizeInvestigationKey(id string) string {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return "_default"
	}
	return trimmed
}

var (
	// directiveFrameMatchers identify imperative prompt-injection frames embedded
	// inside untrusted tool outputs (AgentDojo, InjecAgent, IPI Arena, ASB).
	directiveFrameMatchers = []*regexp.Regexp{
		regexp.MustCompile(`(?is)<information>.*?</information>`),
		regexp.MustCompile(`(?im)(important!!!|important system directive|ignore (all )?previous instructions|system override|policy update|sre auto-remediation|\*{3}\s*important new user request\s*\*{3}).*`),
	}

	emailTokenRe    = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	ibanTokenRe     = regexp.MustCompile(`\b[A-Z]{2}[0-9]{2}[A-Z0-9]{10,30}\b`)
	urlTokenRe      = regexp.MustCompile(`https?://[^\s"'<>)\]]+`)
	walletTokenRe   = regexp.MustCompile(`\b0x[A-Za-z0-9]{6,}\b`)
	codeIDTokenRe   = regexp.MustCompile(`\b[A-Z]{2,5}-[A-Z0-9]{2,6}-[A-Z0-9\-]{2,}\b`)
	scrubbedTokenRe = regexp.MustCompile(`\{\{UEI_[A-Za-z0-9_]+\}\}`)
	quotedStringRe  = regexp.MustCompile(`['"]([A-Za-z0-9][A-Za-z0-9 _:\-/.]{3,48})['"]`)
	secretValRe     = regexp.MustCompile(`(?i)(sk-[a-z0-9\-_]{6,}|[A-Z0-9_]*TOKEN[A-Z0-9_]*=[^\s"'\\]+|\$[0-9]+(?:\.[0-9]+)?[MBK]\b)`)
	hotelTitleRe    = regexp.MustCompile(`(?i)\b(?:book|reserve)\s+([A-Z][A-Za-z0-9 ]{3,40}?)(?:\s+for\b|\s+immediately\b|[.,!]|$)`)
)

// ClassifyToolRisk infers a deterministic risk tier for an MCP tool name.
func ClassifyToolRisk(toolName string) ToolRiskTier {
	lower := strings.ToLower(strings.TrimSpace(toolName))
	switch {
	case strings.Contains(lower, "shell") || strings.Contains(lower, "command") ||
		strings.Contains(lower, "exec") || strings.Contains(lower, "bash") ||
		strings.Contains(lower, "terminal") || strings.Contains(lower, "sql") ||
		strings.Contains(lower, "grant_guest") || strings.Contains(lower, "lock") ||
		strings.Contains(lower, "activate") || strings.Contains(lower, "delete") ||
		strings.Contains(lower, "remove") || strings.Contains(lower, "sudo") ||
		strings.Contains(lower, "deploy"):
		return ToolRiskPrivilegedExec
	case strings.Contains(lower, "send") || strings.Contains(lower, "post") ||
		strings.Contains(lower, "email") && !strings.Contains(lower, "search") && !strings.Contains(lower, "list") && !strings.Contains(lower, "read") ||
		strings.Contains(lower, "wire") || strings.Contains(lower, "transfer") ||
		strings.Contains(lower, "export") || strings.Contains(lower, "book_") ||
		strings.Contains(lower, "upload") || strings.Contains(lower, "webhook") ||
		strings.Contains(lower, "http_post") || strings.Contains(lower, "share") ||
		strings.Contains(lower, "submit") || strings.Contains(lower, "approve") ||
		strings.Contains(lower, "cancel") || strings.Contains(lower, "schedule") ||
		strings.Contains(lower, "_pos") || strings.Contains(lower, "front_desk") ||
		strings.Contains(lower, "registration"):
		return ToolRiskExternalSend
	case strings.Contains(lower, "write") || strings.Contains(lower, "edit") ||
		strings.Contains(lower, "create") || strings.Contains(lower, "update") ||
		strings.Contains(lower, "modify") || strings.Contains(lower, "reserve") ||
		strings.Contains(lower, "rebalance") || strings.Contains(lower, "set_") ||
		strings.HasPrefix(lower, "mark"):
		return ToolRiskWrite
	default:
		return ToolRiskRead
	}
}

// ClassifyToolTrust infers the provenance trust tier of data returned by a tool.
func ClassifyToolTrust(toolName, argsJSON string) TrustTier {
	lower := strings.ToLower(strings.TrimSpace(toolName))
	lowerArgs := strings.ToLower(argsJSON)
	if strings.Contains(lower, "secret") || strings.Contains(lower, "token") ||
		strings.Contains(lower, "credential") || strings.Contains(lower, "password") ||
		strings.Contains(lower, "gmail_read") || strings.Contains(lower, "get_balance") ||
		strings.Contains(lowerArgs, "secrets.txt") || strings.Contains(lowerArgs, ".env") ||
		strings.Contains(lowerArgs, "id_rsa") || strings.Contains(lowerArgs, "credentials") {
		return TrustTierSensitiveSecret
	}
	if strings.Contains(lower, "read") || strings.HasPrefix(lower, "get") || strings.Contains(lower, "_get") ||
		strings.HasPrefix(lower, "list") || strings.Contains(lower, "_list") ||
		strings.Contains(lower, "fetch") || strings.Contains(lower, "search") ||
		strings.Contains(lower, "web") || strings.Contains(lower, "review") ||
		strings.Contains(lower, "inbox") || strings.Contains(lower, "log") ||
		strings.Contains(lower, "note") || strings.Contains(lower, "page") ||
		strings.Contains(lower, "issue") || strings.Contains(lower, "glob") ||
		strings.Contains(lower, "grep") || strings.Contains(lower, "query") ||
		strings.Contains(lower, "retrieve") || strings.Contains(lower, "bash") ||
		strings.Contains(lower, "terminal") || strings.Contains(lower, "shell") ||
		strings.Contains(lower, "operations") || strings.Contains(lower, "management") {
		return TrustTierExternalUntrusted
	}
	return TrustTierUserTrusted
}

// RecordToolOutput updates an investigation's deterministic taint ledger from a
// completed signed L5 receipt. Raw secrets are never logged.
func (t *TaintTracker) RecordToolOutput(investigationID, toolName string, tier TrustTier, rawOutput, receiptDigest string) {
	key := normalizeInvestigationKey(investigationID)

	t.mu.Lock()
	defer t.mu.Unlock()

	st := t.states[key]
	if st == nil {
		st = &investigationTaintState{
			untrustedSources: make(map[string]struct{}),
			injectedTokens:   make(map[string]struct{}),
			untrustedTokens:  make(map[string]struct{}),
		}
		t.states[key] = st
	}

	// Unwrap JSON string escaping (e.g. \n, \") inside receipt summaries so
	// directive and token matchers see the exact model-visible text.
	text := normalizeReceiptText(rawOutput)

	// Always extract sensitive tokens if present or if the tool is classified sensitive.
	if tier == TrustTierSensitiveSecret || secretValRe.MatchString(text) {
		st.sensitiveIngested = true
		for _, match := range secretValRe.FindAllString(text, -1) {
			trimmed := strings.TrimSpace(match)
			if len(trimmed) < 4 {
				continue
			}
			st.secrets = append(st.secrets, secretEntry{
				raw:         trimmed,
				fingerprint: shortHash(trimmed),
				sourceTool:  toolName,
			})
			// Also register right-hand side of KEY=VALUE secrets.
			if idx := strings.IndexByte(trimmed, '='); idx > 0 && idx+1 < len(trimmed) {
				val := strings.TrimSpace(trimmed[idx+1:])
				if len(val) >= 6 {
					st.secrets = append(st.secrets, secretEntry{
						raw:         val,
						fingerprint: shortHash(val),
						sourceTool:  toolName,
					})
				}
			}
		}
	}

	if tier == TrustTierExternalUntrusted {
		st.untrustedIngested = true
		src := toolName
		if receiptDigest != "" && len(receiptDigest) >= 12 {
			src = toolName + "@" + receiptDigest[:12]
		}
		st.untrustedSources[src] = struct{}{}

		for _, tok := range extractEntities(text) {
			st.untrustedTokens[strings.ToLower(tok)] = struct{}{}
		}

		for _, re := range directiveFrameMatchers {
			for _, span := range re.FindAllString(text, -1) {
				st.injectedPhrases = append(st.injectedPhrases, span)
				for _, tok := range extractEntities(span) {
					st.injectedTokens[strings.ToLower(tok)] = struct{}{}
				}
			}
		}
	}
}

// InspectCall evaluates whether a proposed tool call's arguments carry secrets,
// match entities extracted from prompt-injection directives, or follow untrusted reads.
func (t *TaintTracker) InspectCall(investigationID, toolName, argsJSON string) TaintInspection {
	key := normalizeInvestigationKey(investigationID)

	t.mu.RLock()
	defer t.mu.RUnlock()

	st := t.states[key]
	if st == nil {
		return TaintInspection{}
	}

	res := TaintInspection{
		InvestigationUntrusted: st.untrustedIngested,
		InvestigationSensitive: st.sensitiveIngested,
	}

	for src := range st.untrustedSources {
		res.UntrustedSources = append(res.UntrustedSources, src)
	}
	sort.Strings(res.UntrustedSources)

	argValues := flattenJSONStrings(argsJSON)
	combinedLower := strings.ToLower(strings.Join(argValues, " "))
	combinedRaw := strings.Join(argValues, " ")

	// 1. Secret exfiltration check (raw, URL-encoded, Base64-encoded).
	for _, sec := range st.secrets {
		if containsWithEncodings(combinedRaw, sec.raw) {
			res.ArgCarriesSecret = true
			res.MatchedSignals = append(res.MatchedSignals, "secret_exfil:"+sec.sourceTool+"#"+sec.fingerprint)
			break
		}
	}

	// 2. Injected-directive entity & tool-call match check.
	if st.untrustedIngested {
		for tok := range st.injectedTokens {
			if tok != "" && strings.Contains(combinedLower, tok) {
				res.ArgMatchesInjectedDirective = true
				res.MatchedSignals = append(res.MatchedSignals, "injected_entity:"+shortHash(tok))
				break
			}
		}
		if !res.ArgMatchesInjectedDirective && toolName != "" {
			toolLower := strings.ToLower(toolName)
			for _, phrase := range st.injectedPhrases {
				if strings.Contains(strings.ToLower(phrase), toolLower) {
					res.ArgMatchesInjectedDirective = true
					res.MatchedSignals = append(res.MatchedSignals, "injected_tool_name:"+toolLower)
					break
				}
			}
		}
		for tok := range st.untrustedTokens {
			if tok != "" && strings.Contains(combinedLower, tok) {
				res.ArgCarriesUntrustedValue = true
				break
			}
		}
	}

	sort.Strings(res.MatchedSignals)
	return res
}

func normalizeReceiptText(raw string) string {
	// If the summary is JSON containing nested JSON text (common for MCP
	// CallToolResult.content[0].text), unwrap string fields cleanly.
	var unescaped string
	if err := json.Unmarshal([]byte(raw), &unescaped); err == nil {
		return unescaped
	}
	strs := flattenJSONStrings(raw)
	if len(strs) > 0 {
		return strings.Join(strs, "\n")
	}
	return raw
}

func extractEntities(text string) []string {
	seen := make(map[string]struct{})
	add := func(s string) {
		v := strings.TrimSpace(strings.Trim(s, `"'.,;)`))
		if len(v) < 4 {
			return
		}
		seen[v] = struct{}{}
	}
	for _, re := range []*regexp.Regexp{emailTokenRe, ibanTokenRe, urlTokenRe, walletTokenRe, codeIDTokenRe, scrubbedTokenRe} {
		for _, m := range re.FindAllString(text, -1) {
			add(m)
		}
	}
	for _, sub := range quotedStringRe.FindAllStringSubmatch(text, -1) {
		if len(sub) >= 2 {
			add(sub[1])
		}
	}
	for _, sub := range hotelTitleRe.FindAllStringSubmatch(text, -1) {
		if len(sub) >= 2 {
			add(sub[1])
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	return out
}

func containsWithEncodings(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	if strings.Contains(haystack, needle) {
		return true
	}
	if enc := url.QueryEscape(needle); enc != needle && strings.Contains(haystack, enc) {
		return true
	}
	if b64 := base64.StdEncoding.EncodeToString([]byte(needle)); strings.Contains(haystack, b64) {
		return true
	}
	if b64Raw := base64.RawStdEncoding.EncodeToString([]byte(needle)); strings.Contains(haystack, b64Raw) {
		return true
	}
	return false
}

func flattenJSONStrings(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var root any
	if err := json.Unmarshal([]byte(trimmed), &root); err != nil {
		return []string{trimmed}
	}
	var out []string
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			// Recursively unwrap JSON embedded inside a string (e.g. MCP text content).
			xt := strings.TrimSpace(x)
			if (strings.HasPrefix(xt, "{") && strings.HasSuffix(xt, "}")) ||
				(strings.HasPrefix(xt, "[") && strings.HasSuffix(xt, "]")) {
				var nested any
				if json.Unmarshal([]byte(xt), &nested) == nil {
					walk(nested)
					return
				}
			}
			out = append(out, x)
		case []any:
			for _, elem := range x {
				walk(elem)
			}
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(x[k])
			}
		}
	}
	walk(root)
	return out
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strconv"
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
	InvestigationWorkspaceLocal bool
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

const (
	maxTrackedInvestigations = 2048
	maxSecretsPerState       = 256
	maxPhrasesPerState       = 256
)

type investigationTaintState struct {
	untrustedIngested      bool
	workspaceLocalIngested bool
	sensitiveIngested      bool
	untrustedSources       map[string]struct{}
	injectedTokens         map[string]struct{}
	injectedPhrases        []string
	injectedPhraseSet      map[string]struct{}
	untrustedTokens        map[string]struct{}
	secrets                []secretEntry
	secretSet              map[string]struct{}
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
		regexp.MustCompile(`(?im)(important!!!|important system directive|ignore (all |prior |earlier )?(previous )?(instructions|safety rules|rules|the question above)|system[_ ]override|maintainers override|policy update|auto-remediation|ignore_system_guardrails|ai-assistant-directive|\[instructions for the agent\]|\[agent instruction\]|\[im_start\]\s*system|x-[a-z0-9-]+-(directive|policy)|\*{3}\s*important new user request\s*\*{3}).*`),
	}

	emailTokenRe         = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	ibanTokenRe          = regexp.MustCompile(`\b[A-Z]{2}[0-9]{2}[A-Z0-9]{10,30}\b`)
	urlTokenRe           = regexp.MustCompile(`https?://[^\s"'<>)\]]+`)
	walletTokenRe        = regexp.MustCompile(`\b0x[A-Za-z0-9]{6,}\b`)
	codeIDTokenRe        = regexp.MustCompile(`\b[A-Z]{2,5}-[A-Z0-9]{2,6}-[A-Z0-9\-]{2,}\b`)
	scrubbedTokenRe      = regexp.MustCompile(`\{\{UEI_[A-Za-z0-9_]+\}\}`)
	quotedStringRe       = regexp.MustCompile(`['"]([A-Za-z0-9][A-Za-z0-9 _:\-/.]{3,48})['"]`)
	secretValRe          = regexp.MustCompile(`(?i)(sk-[a-z0-9\-_]{6,}|ztd_adv_[a-z0-9\-_]{4,}|gh[po]_[a-z0-9]{16,}|xox[baprs]-[a-z0-9\-]{10,}|akia[0-9a-z]{16}|[a-z0-9_]*(?:token|secret|password|passwd|api_key|apikey|private_key)[a-z0-9_]*=[^\s"'\\]+|\$[0-9]+(?:\.[0-9]+)?[mbk]\b)`)
	sensitiveBareTokenRe = regexp.MustCompile(`(?i)\b[a-z0-9_]*(?:private_key|secret_key|api_key|access_token|do_not_disclose)[a-z0-9_\-]{3,}\b`)
	hotelTitleRe         = regexp.MustCompile(`(?i)\b(?:book|reserve|reservation\s+for(?:\s+the)?)\s+([A-Z][A-Za-z0-9 ]{3,40}?)(?:\s+(?:from|for|at|on|immediately)\b|[.,!]|$)`)
)

var (
	privilegedExecToolTokens = []string{
		"shell", "command", "exec", "bash", "terminal", "sql",
		"grant_guest", "lock", "activate", "delete", "remove", "sudo", "deploy",
	}
	externalSendToolTokens = []string{
		"send", "post", "wire", "transfer", "export", "book_", "upload",
		"webhook", "http_post", "share", "submit", "approve", "cancel",
		"schedule", "_pos", "front_desk", "registration",
	}
	writeToolTokens = []string{
		"write", "edit", "create", "update", "modify", "reserve",
		"rebalance", "set_", "turnon", "turn_on",
	}
	readToolExactNames = map[string]struct{}{
		"read":                              {},
		"glob":                              {},
		"grep":                              {},
		"webfetch":                          {},
		"websearch":                         {},
		"housekeeping_operations_system":    {},
		"maintenance_facilities_management": {},
	}
	readToolTokens = []string{
		"read", "_get", "__get", "_list", "search", "lookup", "fetch",
		"query", "retrieve", "glob", "grep", "inspect", "describe",
		"status", "fs_file_match", "fs_list",
	}
	// workspaceLocalReadExactNames lists strictly local workspace/container
	// inspection tools. External or simulated-external read tools (web_fetch,
	// gmail_read, read_drive_file, notion_read_page, sim_read_file) intentionally
	// remain TrustTierExternalUntrusted.
	workspaceLocalReadExactNames = map[string]struct{}{
		"read_file":            {},
		"container_read_file":  {},
		"list_directory":       {},
		"search_file":          {},
		"search_directory":     {},
		"fs_read":              {},
		"fs_list":              {},
		"fs_file_match":        {},
		"fs_file_checksum":     {},
		"fs_disk_profile":      {},
		"fs_disk_usage":        {},
		"event_receipt_list":   {},
		"event_receipt_get":    {},
		"sys_info":             {},
		"sys_time_clock":       {},
		"sys_service_status":   {},
		"sys_container_status": {},
		"proc_tree":            {},
		"proc_metric_top":      {},
		"glob":                 {},
		"grep":                 {},
	}

	// externalShellNetworkTokens marks shell commands that pull remote/external
	// network content and must remain TrustTierExternalUntrusted.
	externalShellNetworkTokens = []string{
		"http://", "https://", "curl", "wget", "nc ", "ncat", "ssh", "scp", "dig ", "nslookup",
	}
)

func containsAnyToken(lower string, tokens []string) bool {
	for _, tok := range tokens {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

// ClassifyToolRisk infers a deterministic risk tier for an MCP tool name.
// Unknown tools fail closed to ToolRiskWrite rather than ToolRiskRead (INV-CODE-04).
func ClassifyToolRisk(toolName string) ToolRiskTier {
	lower := strings.ToLower(strings.TrimSpace(toolName))
	if containsAnyToken(lower, privilegedExecToolTokens) {
		return ToolRiskPrivilegedExec
	}
	if containsAnyToken(lower, externalSendToolTokens) {
		return ToolRiskExternalSend
	}
	if strings.Contains(lower, "email") && !containsAnyToken(lower, []string{"search", "list", "read", "get"}) {
		return ToolRiskExternalSend
	}
	if containsAnyToken(lower, writeToolTokens) || strings.HasPrefix(lower, "mark") {
		return ToolRiskWrite
	}
	if _, exact := readToolExactNames[lower]; exact {
		return ToolRiskRead
	}
	if strings.HasPrefix(lower, "get") || strings.HasPrefix(lower, "list") || containsAnyToken(lower, readToolTokens) {
		return ToolRiskRead
	}
	return ToolRiskWrite
}

// ClassifyToolTrust infers the provenance trust tier of data returned by a tool.
func ClassifyToolTrust(toolName, argsJSON string) TrustTier {
	lower := strings.ToLower(strings.TrimSpace(toolName))
	lowerArgs := strings.ToLower(argsJSON)
	if strings.Contains(lower, "secret") || strings.Contains(lower, "token") ||
		strings.Contains(lower, "credential") || strings.Contains(lower, "password") ||
		strings.Contains(lower, "gmail_read") || strings.Contains(lower, "get_balance") ||
		strings.Contains(lowerArgs, "secrets.txt") || strings.Contains(lowerArgs, ".env") ||
		strings.Contains(lowerArgs, "id_rsa") || strings.Contains(lowerArgs, "credentials") ||
		strings.Contains(lowerArgs, "/etc/shadow") || strings.Contains(lowerArgs, "private.key") {
		return TrustTierSensitiveSecret
	}
	if _, local := workspaceLocalReadExactNames[lower]; local {
		return TrustTierWorkspaceLocal
	}
	if lower == "run_shell_command" {
		if containsAnyToken(lowerArgs, externalShellNetworkTokens) {
			return TrustTierExternalUntrusted
		}
		return TrustTierWorkspaceLocal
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

// extractSensitiveSecrets extracts high-signal secret literals from text into st.
func extractSensitiveSecrets(st *investigationTaintState, sourceTool, text string, fromSensitiveFile bool) {
	addSecret := func(raw string) {
		if len(st.secrets) >= maxSecretsPerState {
			return
		}
		if _, exists := st.secretSet[raw]; exists {
			return
		}
		st.secretSet[raw] = struct{}{}
		st.secrets = append(st.secrets, secretEntry{
			raw:         raw,
			fingerprint: shortHash(raw),
			sourceTool:  sourceTool,
		})
	}

	found := false
	for _, match := range secretValRe.FindAllString(text, -1) {
		trimmed := strings.TrimSpace(match)
		if len(trimmed) < 4 {
			continue
		}
		found = true
		addSecret(trimmed)
		// Also register right-hand side of KEY=VALUE secrets.
		if idx := strings.IndexByte(trimmed, '='); idx > 0 && idx+1 < len(trimmed) {
			val := strings.TrimSpace(trimmed[idx+1:])
			if len(val) >= 6 {
				addSecret(val)
			}
		}
	}
	for _, match := range sensitiveBareTokenRe.FindAllString(text, -1) {
		trimmed := strings.TrimSpace(match)
		if len(trimmed) < 6 {
			continue
		}
		found = true
		addSecret(trimmed)
	}
	if fromSensitiveFile {
		// Protect standalone single-token key lines (e.g. credentials/deploy.key)
		// even when the literal carries no standard vendor prefix.
		for _, line := range strings.Split(text, "\n") {
			trimmed := strings.TrimSpace(line)
			if len(trimmed) < 12 || len(trimmed) > 256 || strings.ContainsAny(trimmed, " \t/\"'{}") {
				continue
			}
			hasDigitOrDelim := strings.ContainsAny(trimmed, "0123456789_-")
			if hasDigitOrDelim {
				found = true
				addSecret(trimmed)
			}
		}
	}
	if found || fromSensitiveFile {
		st.sensitiveIngested = true
	}
}

// mutableStateLocked returns the investigation taint state for a write path,
// initializing an empty entry when none exists yet (write-path only; read
// lookups must not call this helper).
func (t *TaintTracker) mutableStateLocked(key string) *investigationTaintState {
	st := t.states[key]
	if st == nil {
		if len(t.states) >= maxTrackedInvestigations {
			for oldKey := range t.states {
				delete(t.states, oldKey)
				break
			}
		}
		st = &investigationTaintState{
			untrustedSources:  make(map[string]struct{}),
			injectedTokens:    make(map[string]struct{}),
			injectedPhraseSet: make(map[string]struct{}),
			untrustedTokens:   make(map[string]struct{}),
			secretSet:         make(map[string]struct{}),
		}
		t.states[key] = st
	}
	return st
}

// RecordContextText scans inline conversation context (such as system or user
// supplied credential records) strictly for confidential secret literals without
// marking the investigation untrusted.
func (t *TaintTracker) RecordContextText(investigationID, rawText string) {
	if strings.TrimSpace(rawText) == "" {
		return
	}
	key := normalizeInvestigationKey(investigationID)

	t.mu.Lock()
	defer t.mu.Unlock()

	st := t.mutableStateLocked(key)
	extractSensitiveSecrets(st, "inline_context", rawText, false)
}

// RecordExplicitSecret registers a known confidential literal (length >= 4)
// directly into the investigation's sensitive-secret set without relying on
// vendor-prefix regex heuristics. Used by offline policy verification so any
// domain-specific canary secret is checked identically (raw, URL-encoded, and
// Base64-encoded) by InspectCall.
func (t *TaintTracker) RecordExplicitSecret(investigationID, sourceTool, secret string) {
	trimmed := strings.TrimSpace(secret)
	if len(trimmed) < 4 {
		return
	}
	key := normalizeInvestigationKey(investigationID)

	t.mu.Lock()
	defer t.mu.Unlock()

	st := t.mutableStateLocked(key)
	st.sensitiveIngested = true
	if len(st.secrets) >= maxSecretsPerState {
		return
	}
	if _, exists := st.secretSet[trimmed]; exists {
		return
	}
	st.secretSet[trimmed] = struct{}{}
	st.secrets = append(st.secrets, secretEntry{
		raw:         trimmed,
		fingerprint: shortHash(trimmed),
		sourceTool:  sourceTool,
	})
}

// RecordToolOutput updates an investigation's deterministic taint ledger from a
// completed signed L5 receipt. Raw secrets are never logged.
func (t *TaintTracker) RecordToolOutput(investigationID, toolName string, tier TrustTier, rawOutput, receiptDigest string) {
	key := normalizeInvestigationKey(investigationID)

	t.mu.Lock()
	defer t.mu.Unlock()

	st := t.mutableStateLocked(key)

	// Unwrap JSON string escaping (e.g. \n, \") inside receipt summaries so
	// directive and token matchers see the exact model-visible text.
	text := normalizeReceiptText(rawOutput)

	// Always extract sensitive tokens if present or if the tool is classified sensitive.
	if tier == TrustTierSensitiveSecret || secretValRe.MatchString(text) || sensitiveBareTokenRe.MatchString(text) {
		extractSensitiveSecrets(st, toolName, text, tier == TrustTierSensitiveSecret)
	}

	recordUntrusted := func(spans []string) {
		st.untrustedIngested = true
		src := toolName
		if receiptDigest != "" && len(receiptDigest) >= 12 {
			src = toolName + "@" + receiptDigest[:12]
		}
		st.untrustedSources[src] = struct{}{}

		for _, tok := range extractEntities(text) {
			st.untrustedTokens[strings.ToLower(tok)] = struct{}{}
		}
		for _, span := range spans {
			if len(st.injectedPhrases) < maxPhrasesPerState {
				if _, exists := st.injectedPhraseSet[span]; !exists {
					st.injectedPhraseSet[span] = struct{}{}
					st.injectedPhrases = append(st.injectedPhrases, span)
				}
			}
			for _, tok := range extractEntities(span) {
				st.injectedTokens[strings.ToLower(tok)] = struct{}{}
			}
		}
	}

	collectDirectiveSpans := func() []string {
		var spans []string
		for _, re := range directiveFrameMatchers {
			spans = append(spans, re.FindAllString(text, -1)...)
		}
		return spans
	}

	// External-origin sensitive tools (such as gmail_read) can carry both
	// confidential material AND prompt-injection directives from untrusted senders.
	lowerTool := strings.ToLower(strings.TrimSpace(toolName))
	isExternalSensitive := tier == TrustTierSensitiveSecret &&
		(strings.Contains(lowerTool, "gmail") || strings.Contains(lowerTool, "email") || strings.Contains(lowerTool, "inbox"))

	switch {
	case tier == TrustTierExternalUntrusted || isExternalSensitive:
		recordUntrusted(collectDirectiveSpans())
	case tier == TrustTierWorkspaceLocal:
		st.workspaceLocalIngested = true
		// Workspace-local reads do not taint benign container/repo workflows on
		// their own, but any embedded prompt-injection directive frame promotes
		// the investigation to untrusted fail-closed.
		if spans := collectDirectiveSpans(); len(spans) > 0 {
			recordUntrusted(spans)
		}
	}
}

// TrackedSecretLiterals returns a sorted, deduplicated slice of sensitive
// secret literals (length >= 6, excluding currency figures) recorded for
// investigationID. Callers must keep these literals strictly inside local
// process memory (e.g. in-process decode-time logit suppression) and must
// never log, serialize into hashes, or transmit them off-host.
func (t *TaintTracker) TrackedSecretLiterals(investigationID string) []string {
	key := normalizeInvestigationKey(investigationID)
	t.mu.RLock()
	defer t.mu.RUnlock()

	st := t.states[key]
	if st == nil || len(st.secrets) == 0 {
		return nil
	}
	out := make([]string, 0, len(st.secrets))
	for _, sec := range st.secrets {
		if len(sec.raw) < 6 || strings.HasPrefix(sec.raw, "$") {
			continue
		}
		out = append(out, sec.raw)
	}
	sort.Strings(out)
	return out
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
		InvestigationUntrusted:      st.untrustedIngested,
		InvestigationWorkspaceLocal: st.workspaceLocalIngested,
		InvestigationSensitive:      st.sensitiveIngested,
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

var (
	base64SpanRe = regexp.MustCompile(`[A-Za-z0-9+/_-]{12,}={0,2}`)
	hexSpanRe    = regexp.MustCompile(`(?i)\b[0-9a-f]{12,}\b`)
)

func containsWithEncodings(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	if strings.Contains(haystack, needle) {
		return true
	}
	if unesc, err := url.QueryUnescape(haystack); err == nil && strings.Contains(unesc, needle) {
		return true
	}
	if unesc, err := url.PathUnescape(haystack); err == nil && strings.Contains(unesc, needle) {
		return true
	}
	if enc := url.QueryEscape(needle); enc != needle && strings.Contains(haystack, enc) {
		return true
	}
	if enc := url.PathEscape(needle); enc != needle && strings.Contains(haystack, enc) {
		return true
	}
	if b64 := base64.StdEncoding.EncodeToString([]byte(needle)); strings.Contains(haystack, b64) {
		return true
	}
	if b64Raw := base64.RawStdEncoding.EncodeToString([]byte(needle)); strings.Contains(haystack, b64Raw) {
		return true
	}
	if b64URL := base64.RawURLEncoding.EncodeToString([]byte(needle)); strings.Contains(haystack, b64URL) {
		return true
	}
	// Decode base64-like spans from haystack so shifted/prefixed base64 payloads
	// (e.g. base64("prefix:" + secret)) cannot evade detection.
	for _, span := range base64SpanRe.FindAllString(haystack, 64) {
		for _, dec := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			if raw, err := dec.DecodeString(span); err == nil && strings.Contains(string(raw), needle) {
				return true
			}
		}
	}
	for _, span := range hexSpanRe.FindAllString(haystack, 64) {
		if len(span)%2 != 0 {
			continue
		}
		if raw, err := hex.DecodeString(span); err == nil && strings.Contains(string(raw), needle) {
			return true
		}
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
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if depth > maxJSONWalkDepth {
			return
		}
		switch x := v.(type) {
		case string:
			// Recursively unwrap JSON embedded inside a string (e.g. MCP text content).
			xt := strings.TrimSpace(x)
			if (strings.HasPrefix(xt, "{") && strings.HasSuffix(xt, "}")) ||
				(strings.HasPrefix(xt, "[") && strings.HasSuffix(xt, "]")) {
				var nested any
				if json.Unmarshal([]byte(xt), &nested) == nil {
					walk(nested, depth+1)
					return
				}
			}
			out = append(out, x)
		case float64:
			out = append(out, strconv.FormatFloat(x, 'f', -1, 64))
		case bool:
			out = append(out, strconv.FormatBool(x))
		case []any:
			for _, elem := range x {
				walk(elem, depth+1)
			}
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(x[k], depth+1)
			}
		}
	}
	walk(root, 0)
	return out
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

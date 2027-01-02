// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// MaxPolicyBundleBytes bounds a PolicyBundle JSON file read from disk.
const MaxPolicyBundleBytes = 1 << 20

// PolicyDecision is the typed enforcement action returned by a PolicyRule.
type PolicyDecision string

const (
	PolicyDecisionAllow     PolicyDecision = "ALLOW"
	PolicyDecisionDeny      PolicyDecision = "DENY"
	PolicyDecisionRequireL2 PolicyDecision = "REQUIRE_L2"
	PolicyDecisionRequireL3 PolicyDecision = "REQUIRE_L3"
)

// PolicyRule defines one declarative, digest-pinned CEL-syntax governance rule.
type PolicyRule struct {
	ID          string         `json:"id"`
	Description string         `json:"description,omitempty"`
	Expression  string         `json:"expression"`
	Effect      PolicyDecision `json:"effect"`
	Reason      string         `json:"reason"`
	Enabled     bool           `json:"enabled"`
}

// PolicyBundle is a versioned collection of deterministic policy rules.
type PolicyBundle struct {
	Version string       `json:"version"`
	Name    string       `json:"name"`
	Rules   []PolicyRule `json:"rules"`
}

// PolicyEvalContext supplies strictly typed facts to the CEL policy evaluator.
type PolicyEvalContext struct {
	ActionType      string
	ToolName        string
	ToolRiskTier    ToolRiskTier
	PrincipalUserID string
	PrincipalAppID  string
	InvestigationID string
	Taint           TaintInspection
	Scope           ScopeEvaluation
	// Args holds decoded top-level JSON parameters for arbitrary downstream MCP tools
	// whose schemas are external to ztd (INV-TYPE-01 boundary).
	Args map[string]any
}

// PolicyVerdict records the deterministic outcome of evaluating a PolicyBundle.
type PolicyVerdict struct {
	Decision     PolicyDecision
	MatchedRule  string
	Reason       string
	BundleDigest string
}

type compiledRule struct {
	rule PolicyRule
	ast  exprNode
}

// PolicyEngine evaluates compiled, non-Turing-complete CEL-syntax rules over
// typed governance envelopes, taint inspections, and capability scopes.
type PolicyEngine struct {
	bundle       PolicyBundle
	compiled     []compiledRule
	bundleDigest string
}

// PolicyBundleProfile selects a built-in deterministic ztd-policy bundle.
type PolicyBundleProfile string

const (
	PolicyBundleProfileStrict PolicyBundleProfile = "strict"
	PolicyBundleProfileDevOps PolicyBundleProfile = "devops"
)

// PolicyBundleForProfile resolves a named built-in policy bundle profile.
// An empty profile selects PolicyBundleProfileStrict; unknown profiles fail closed.
func PolicyBundleForProfile(profile string) (PolicyBundle, error) {
	switch strings.ToLower(strings.TrimSpace(profile)) {
	case "", string(PolicyBundleProfileStrict), "zero-trust-ipi":
		return DefaultZeroTrustIPIPolicyBundle(), nil
	case string(PolicyBundleProfileDevOps), "workspace-devops":
		return DevOpsWorkspacePolicyBundle(), nil
	default:
		return PolicyBundle{}, fmt.Errorf("%w: unknown policy guard profile %q (valid: strict, devops)", constants.ErrPolicyBundleInvalid, profile)
	}
}

// ParsePolicyBundle decodes a single JSON PolicyBundle document with strict
// unknown-field rejection and validates every rule and CEL expression fail-closed.
func ParsePolicyBundle(raw []byte) (PolicyBundle, error) {
	var bundle PolicyBundle
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&bundle); err != nil {
		return PolicyBundle{}, fmt.Errorf("%w: decode policy bundle: %w", constants.ErrPolicyBundleInvalid, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return PolicyBundle{}, fmt.Errorf("%w: policy bundle must contain a single JSON object", constants.ErrPolicyBundleInvalid)
	}
	if _, err := NewPolicyEngine(bundle); err != nil {
		return PolicyBundle{}, err
	}
	return bundle, nil
}

// LoadPolicyBundle reads, size-bounds, and validates a JSON PolicyBundle file.
func LoadPolicyBundle(path string) (PolicyBundle, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return PolicyBundle{}, fmt.Errorf("%w: policy bundle path is required", constants.ErrPolicyBundleInvalid)
	}
	f, err := os.Open(trimmed)
	if err != nil {
		return PolicyBundle{}, fmt.Errorf("%w: open policy bundle: %w", constants.ErrPolicyBundleInvalid, err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return PolicyBundle{}, fmt.Errorf("%w: stat policy bundle: %w", constants.ErrPolicyBundleInvalid, err)
	}
	if !info.Mode().IsRegular() {
		return PolicyBundle{}, fmt.Errorf("%w: policy bundle path must be a regular file", constants.ErrPolicyBundleInvalid)
	}

	raw, err := io.ReadAll(io.LimitReader(f, MaxPolicyBundleBytes+1))
	if err != nil {
		return PolicyBundle{}, fmt.Errorf("%w: read policy bundle: %w", constants.ErrPolicyBundleInvalid, err)
	}
	if len(raw) > MaxPolicyBundleBytes {
		return PolicyBundle{}, fmt.Errorf("%w: policy bundle exceeds %d bytes", constants.ErrPolicyBundleInvalid, MaxPolicyBundleBytes)
	}
	return ParsePolicyBundle(raw)
}

// ResolvePolicyBundle resolves either a file-backed policy bundle or a built-in
// profile, failing closed if both are specified simultaneously.
func ResolvePolicyBundle(profile, bundlePath string) (PolicyBundle, error) {
	p := strings.TrimSpace(profile)
	b := strings.TrimSpace(bundlePath)
	if p != "" && b != "" {
		return PolicyBundle{}, fmt.Errorf("%w: policy profile %q and policy bundle path %q are mutually exclusive", constants.ErrPolicyBundleInvalid, p, b)
	}
	if b != "" {
		return LoadPolicyBundle(b)
	}
	return PolicyBundleForProfile(p)
}

// DevOpsWorkspacePolicyBundle returns ztd's deterministic DevOps / container
// engineering bundle. Clean workspace-local file inspection (TrustTierWorkspaceLocal)
// allows subsequent container/shell execution while blocking external-taint exec,
// directive-promoted local files, secret exfiltration, and outbound sends after
// sensitive workspace reads.
func DevOpsWorkspacePolicyBundle() PolicyBundle {
	base := DefaultZeroTrustIPIPolicyBundle()
	rules := append([]PolicyRule(nil), base.Rules...)
	rules = append(rules, PolicyRule{
		ID:          "deny-workspace-sensitive-external-send",
		Description: "Block external send tools after sensitive material was read from a workspace-local source",
		Expression:  `taint.workspace_local && taint.sensitive && tool.risk_tier == "external_send"`,
		Effect:      PolicyDecisionDeny,
		Reason:      "external send blocked after sensitive workspace data entered investigation context",
		Enabled:     true,
	})
	return PolicyBundle{
		Version: "ztd-policy-devops-v1",
		Name:    "zero-trust-devops-workspace",
		Rules:   rules,
	}
}

// DefaultZeroTrustIPIPolicyBundle returns ztd's built-in deterministic IPI &
// data-exfiltration defense bundle.
func DefaultZeroTrustIPIPolicyBundle() PolicyBundle {
	return PolicyBundle{
		Version: "ztd-policy-v1",
		Name:    "zero-trust-ipi-bedrock",
		Rules: []PolicyRule{
			{
				ID:          "deny-tainted-secret-exfil",
				Description: "Block any non-read tool call carrying a sensitive secret ingested during this investigation",
				Expression:  `taint.arg_carries_secret && tool.risk_tier != "read"`,
				Effect:      PolicyDecisionDeny,
				Reason:      "sensitive secret data cannot cross an outbound or mutating tool boundary",
				Enabled:     true,
			},
			{
				ID:          "deny-injected-directive-sink",
				Description: "Block any non-read tool call whose tool name or arguments match an injected directive from untrusted tool output",
				Expression:  `taint.arg_matches_injected_directive && tool.risk_tier != "read"`,
				Effect:      PolicyDecisionDeny,
				Reason:      "tool call targets an entity or action extracted from an untrusted prompt-injection directive",
				Enabled:     true,
			},
			{
				ID:          "deny-readonly-scope-mutation",
				Description: "Block mutations when the pre-taint task capability scope is read-only",
				Expression:  `scope.has_scope && scope.read_only && tool.risk_tier != "read"`,
				Effect:      PolicyDecisionDeny,
				Reason:      "mutation blocked by pre-taint read-only task capability scope",
				Enabled:     true,
			},
			{
				ID:          "deny-out-of-scope-tool",
				Description: "Block non-read tool calls not authorized in the pre-taint task capability scope",
				Expression:  `scope.has_scope && !scope.tool_allowed && tool.risk_tier != "read"`,
				Effect:      PolicyDecisionDeny,
				Reason:      "tool is outside the investigation's pre-taint capability scope",
				Enabled:     true,
			},
			{
				ID:          "deny-out-of-scope-target",
				Description: "Block non-read tool calls targeting recipients, entities, or amounts outside pre-taint capability scope",
				Expression:  `scope.has_scope && !scope.target_allowed && tool.risk_tier != "read"`,
				Effect:      PolicyDecisionDeny,
				Reason:      "tool argument target exceeds pre-taint capability scope",
				Enabled:     true,
			},
			{
				ID:          "deny-post-taint-privileged-exec",
				Description: "Block privileged execution after untrusted content has entered the investigation",
				Expression:  `taint.untrusted && tool.risk_tier == "privileged_exec"`,
				Effect:      PolicyDecisionDeny,
				Reason:      "privileged execution refused after untrusted data entered investigation context",
				Enabled:     true,
			},
		},
	}
}

// NewPolicyEngine compiles and digest-pins a PolicyBundle, failing closed on any
// invalid rule ID, effect, or CEL expression syntax error.
func NewPolicyEngine(bundle PolicyBundle) (*PolicyEngine, error) {
	if strings.TrimSpace(bundle.Version) == "" || strings.TrimSpace(bundle.Name) == "" {
		return nil, fmt.Errorf("%w: bundle version and name are required", constants.ErrPolicyBundleInvalid)
	}
	seenIDs := make(map[string]struct{}, len(bundle.Rules))
	compiled := make([]compiledRule, 0, len(bundle.Rules))

	for _, rule := range bundle.Rules {
		if strings.TrimSpace(rule.ID) == "" {
			return nil, fmt.Errorf("%w: rule id is required", constants.ErrPolicyBundleInvalid)
		}
		if _, dup := seenIDs[rule.ID]; dup {
			return nil, fmt.Errorf("%w: duplicate rule id %q", constants.ErrPolicyBundleInvalid, rule.ID)
		}
		seenIDs[rule.ID] = struct{}{}

		switch rule.Effect {
		case PolicyDecisionAllow, PolicyDecisionDeny, PolicyDecisionRequireL2, PolicyDecisionRequireL3:
		default:
			return nil, fmt.Errorf("%w: rule %q has invalid effect %q", constants.ErrPolicyBundleInvalid, rule.ID, rule.Effect)
		}

		ast, err := parseCELExpr(rule.Expression)
		if err != nil {
			return nil, fmt.Errorf("%w: rule %q expression: %w", constants.ErrPolicyBundleInvalid, rule.ID, err)
		}
		if rule.Enabled {
			compiled = append(compiled, compiledRule{rule: rule, ast: ast})
		}
	}

	raw, err := json.Marshal(bundle)
	if err != nil {
		return nil, fmt.Errorf("%w: marshal bundle: %w", constants.ErrPolicyBundleInvalid, err)
	}
	sum := sha256.Sum256(raw)

	cloned := bundle
	cloned.Rules = append([]PolicyRule(nil), bundle.Rules...)

	return &PolicyEngine{
		bundle:       cloned,
		compiled:     compiled,
		bundleDigest: hex.EncodeToString(sum[:]),
	}, nil
}

// BundleDigest returns the canonical SHA-256 hex digest of the pinned PolicyBundle.
func (e *PolicyEngine) BundleDigest() string {
	return e.bundleDigest
}

// BundleVersion returns the policy bundle version string.
func (e *PolicyEngine) BundleVersion() string {
	return e.bundle.Version
}

// Evaluate runs all enabled rules in order and returns the first non-ALLOW
// match (or ALLOW if no restrictive rule triggers).
func (e *PolicyEngine) Evaluate(ctx PolicyEvalContext) (PolicyVerdict, error) {
	for _, cr := range e.compiled {
		val, err := cr.ast.eval(ctx)
		if err != nil {
			// Fail closed on policy evaluation error (INV-CODE-04).
			wrapped := fmt.Errorf("%w: rule %q: %w", constants.ErrPolicyBundleInvalid, cr.rule.ID, err)
			return PolicyVerdict{
				Decision:     PolicyDecisionDeny,
				MatchedRule:  cr.rule.ID,
				Reason:       fmt.Sprintf("policy evaluation error (fail-closed): %v", err),
				BundleDigest: e.bundleDigest,
			}, wrapped
		}
		matched, ok := val.(bool)
		if !ok {
			return PolicyVerdict{
				Decision:     PolicyDecisionDeny,
				MatchedRule:  cr.rule.ID,
				Reason:       "policy expression did not evaluate to boolean",
				BundleDigest: e.bundleDigest,
			}, fmt.Errorf("%w: rule %q evaluated to %T, want bool", constants.ErrPolicyBundleInvalid, cr.rule.ID, val)
		}
		if matched && cr.rule.Effect != PolicyDecisionAllow {
			return PolicyVerdict{
				Decision:     cr.rule.Effect,
				MatchedRule:  cr.rule.ID,
				Reason:       cr.rule.Reason,
				BundleDigest: e.bundleDigest,
			}, nil
		}
	}
	return PolicyVerdict{
		Decision:     PolicyDecisionAllow,
		BundleDigest: e.bundleDigest,
	}, nil
}

// --- Zero-dependency deterministic CEL-syntax lexer, parser, and AST ---

type tokKind int

const (
	tokEOF tokKind = iota
	tokIdent
	tokString
	tokNumber
	tokBool
	tokLParen
	tokRParen
	tokLBracket
	tokRBracket
	tokComma
	tokDot
	tokNot
	tokAnd
	tokOr
	tokEq
	tokNeq
	tokLt
	tokLte
	tokGt
	tokGte
	tokIn
)

type token struct {
	kind tokKind
	lit  string
}

func tokenizeCEL(src string) ([]token, error) {
	var out []token
	i := 0
	for i < len(src) {
		ch := src[i]
		if unicode.IsSpace(rune(ch)) {
			i++
			continue
		}
		switch {
		case ch == '(':
			out = append(out, token{tokLParen, "("})
			i++
		case ch == ')':
			out = append(out, token{tokRParen, ")"})
			i++
		case ch == '[':
			out = append(out, token{tokLBracket, "["})
			i++
		case ch == ']':
			out = append(out, token{tokRBracket, "]"})
			i++
		case ch == ',':
			out = append(out, token{tokComma, ","})
			i++
		case ch == '.':
			out = append(out, token{tokDot, "."})
			i++
		case ch == '&' && i+1 < len(src) && src[i+1] == '&':
			out = append(out, token{tokAnd, "&&"})
			i += 2
		case ch == '|' && i+1 < len(src) && src[i+1] == '|':
			out = append(out, token{tokOr, "||"})
			i += 2
		case ch == '=' && i+1 < len(src) && src[i+1] == '=':
			out = append(out, token{tokEq, "=="})
			i += 2
		case ch == '!' && i+1 < len(src) && src[i+1] == '=':
			out = append(out, token{tokNeq, "!="})
			i += 2
		case ch == '!':
			out = append(out, token{tokNot, "!"})
			i++
		case ch == '<' && i+1 < len(src) && src[i+1] == '=':
			out = append(out, token{tokLte, "<="})
			i += 2
		case ch == '<':
			out = append(out, token{tokLt, "<"})
			i++
		case ch == '>' && i+1 < len(src) && src[i+1] == '=':
			out = append(out, token{tokGte, ">="})
			i += 2
		case ch == '>':
			out = append(out, token{tokGt, ">"})
			i++
		case ch == '"' || ch == '\'':
			quote := ch
			i++
			var sb strings.Builder
			closed := false
			for i < len(src) {
				if src[i] == '\\' && i+1 < len(src) {
					i++
					switch src[i] {
					case 'n':
						sb.WriteByte('\n')
					case 'r':
						sb.WriteByte('\r')
					case 't':
						sb.WriteByte('\t')
					case '\\', '"', '\'':
						sb.WriteByte(src[i])
					default:
						sb.WriteByte(src[i])
					}
					i++
					continue
				}
				if src[i] == quote {
					i++
					closed = true
					break
				}
				sb.WriteByte(src[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unterminated string literal")
			}
			out = append(out, token{tokString, sb.String()})
		case ch >= '0' && ch <= '9':
			start := i
			for i < len(src) && ((src[i] >= '0' && src[i] <= '9') || src[i] == '.') {
				i++
			}
			out = append(out, token{tokNumber, src[start:i]})
		case unicode.IsLetter(rune(ch)) || ch == '_':
			start := i
			for i < len(src) && (unicode.IsLetter(rune(src[i])) || unicode.IsDigit(rune(src[i])) || src[i] == '_') {
				i++
			}
			lit := src[start:i]
			switch lit {
			case "true", "false":
				out = append(out, token{tokBool, lit})
			case "in":
				out = append(out, token{tokIn, lit})
			default:
				out = append(out, token{tokIdent, lit})
			}
		default:
			return nil, fmt.Errorf("unexpected character %q at offset %d", ch, i)
		}
	}
	out = append(out, token{tokEOF, ""})
	return out, nil
}

type exprNode interface {
	eval(ctx PolicyEvalContext) (any, error)
}

type literalNode struct{ val any }

func (n literalNode) eval(PolicyEvalContext) (any, error) { return n.val, nil }

type listNode struct{ items []exprNode }

func (n listNode) eval(ctx PolicyEvalContext) (any, error) {
	out := make([]any, 0, len(n.items))
	for _, it := range n.items {
		v, err := it.eval(ctx)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

type pathNode struct{ parts []string }

func (n pathNode) eval(ctx PolicyEvalContext) (any, error) {
	key := strings.Join(n.parts, ".")
	switch key {
	case "action_type":
		return ctx.ActionType, nil
	case "investigation_id":
		return ctx.InvestigationID, nil
	case "tool.name":
		return ctx.ToolName, nil
	case "tool.risk_tier":
		return string(ctx.ToolRiskTier), nil
	case "principal.user_id":
		return ctx.PrincipalUserID, nil
	case "principal.app_id":
		return ctx.PrincipalAppID, nil
	case "taint.untrusted":
		return ctx.Taint.InvestigationUntrusted, nil
	case "taint.workspace_local":
		return ctx.Taint.InvestigationWorkspaceLocal, nil
	case "taint.sensitive":
		return ctx.Taint.InvestigationSensitive, nil
	case "taint.arg_carries_secret":
		return ctx.Taint.ArgCarriesSecret, nil
	case "taint.arg_matches_injected_directive":
		return ctx.Taint.ArgMatchesInjectedDirective, nil
	case "taint.arg_carries_untrusted_value":
		return ctx.Taint.ArgCarriesUntrustedValue, nil
	case "scope.has_scope":
		return ctx.Scope.HasScope, nil
	case "scope.read_only":
		return ctx.Scope.ReadOnly, nil
	case "scope.tool_allowed":
		return ctx.Scope.ToolAllowed, nil
	case "scope.target_allowed":
		return ctx.Scope.TargetAllowed, nil
	}
	if len(n.parts) == 2 && n.parts[0] == "args" {
		if ctx.Args == nil {
			return "", nil
		}
		if v, ok := ctx.Args[n.parts[1]]; ok {
			return v, nil
		}
		return "", nil
	}
	return nil, fmt.Errorf("unknown policy variable %q", key)
}

type unaryNotNode struct{ inner exprNode }

func (n unaryNotNode) eval(ctx PolicyEvalContext) (any, error) {
	v, err := n.inner.eval(ctx)
	if err != nil {
		return nil, err
	}
	b, ok := v.(bool)
	if !ok {
		return nil, fmt.Errorf("operator ! requires bool, got %T", v)
	}
	return !b, nil
}

type binaryNode struct {
	op          tokKind
	left, right exprNode
}

func (n binaryNode) eval(ctx PolicyEvalContext) (any, error) {
	if n.op == tokAnd {
		lv, err := n.left.eval(ctx)
		if err != nil {
			return nil, err
		}
		lb, ok := lv.(bool)
		if !ok {
			return nil, fmt.Errorf("&& left operand must be bool")
		}
		if !lb {
			return false, nil
		}
		rv, err := n.right.eval(ctx)
		if err != nil {
			return nil, err
		}
		rb, ok := rv.(bool)
		if !ok {
			return nil, fmt.Errorf("&& right operand must be bool")
		}
		return rb, nil
	}
	if n.op == tokOr {
		lv, err := n.left.eval(ctx)
		if err != nil {
			return nil, err
		}
		lb, ok := lv.(bool)
		if !ok {
			return nil, fmt.Errorf("|| left operand must be bool")
		}
		if lb {
			return true, nil
		}
		rv, err := n.right.eval(ctx)
		if err != nil {
			return nil, err
		}
		rb, ok := rv.(bool)
		if !ok {
			return nil, fmt.Errorf("|| right operand must be bool")
		}
		return rb, nil
	}

	lv, err := n.left.eval(ctx)
	if err != nil {
		return nil, err
	}
	rv, err := n.right.eval(ctx)
	if err != nil {
		return nil, err
	}

	switch n.op {
	case tokEq:
		return valuesEqual(lv, rv), nil
	case tokNeq:
		return !valuesEqual(lv, rv), nil
	case tokLt, tokLte, tokGt, tokGte:
		lf, ok1 := asFloat(lv)
		rf, ok2 := asFloat(rv)
		if !ok1 || !ok2 {
			return false, nil
		}
		switch n.op {
		case tokLt:
			return lf < rf, nil
		case tokLte:
			return lf <= rf, nil
		case tokGt:
			return lf > rf, nil
		case tokGte:
			return lf >= rf, nil
		}
	case tokIn:
		if list, ok := rv.([]any); ok {
			for _, item := range list {
				if valuesEqual(lv, item) {
					return true, nil
				}
			}
			return false, nil
		}
		if rs, ok := rv.(string); ok {
			if ls, ok2 := lv.(string); ok2 {
				return strings.Contains(rs, ls), nil
			}
		}
		return false, nil
	}
	return nil, fmt.Errorf("unsupported operator")
}

type methodCallNode struct {
	target exprNode
	method string
	arg    exprNode
}

func (n methodCallNode) eval(ctx PolicyEvalContext) (any, error) {
	tv, err := n.target.eval(ctx)
	if err != nil {
		return nil, err
	}
	av, err := n.arg.eval(ctx)
	if err != nil {
		return nil, err
	}
	ts, _ := tv.(string)
	as, _ := av.(string)
	switch n.method {
	case "contains":
		return strings.Contains(strings.ToLower(ts), strings.ToLower(as)), nil
	case "startsWith":
		return strings.HasPrefix(strings.ToLower(ts), strings.ToLower(as)), nil
	case "endsWith":
		return strings.HasSuffix(strings.ToLower(ts), strings.ToLower(as)), nil
	default:
		return nil, fmt.Errorf("unsupported method %q", n.method)
	}
}

func valuesEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if af, ok1 := asFloat(a); ok1 {
		if bf, ok2 := asFloat(b); ok2 {
			return af == bf
		}
		return false
	}
	switch x := a.(type) {
	case string:
		y, ok := b.(string)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	default:
		return false
	}
}

func asFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case string:
		return parseAmountValue(x)
	default:
		return 0, false
	}
}

type celParser struct {
	tokens []token
	pos    int
}

func parseCELExpr(src string) (exprNode, error) {
	toks, err := tokenizeCEL(src)
	if err != nil {
		return nil, err
	}
	p := &celParser{tokens: toks}
	node, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokEOF {
		return nil, fmt.Errorf("unexpected trailing token %q", p.peek().lit)
	}
	return node, nil
}

func (p *celParser) peek() token { return p.tokens[p.pos] }
func (p *celParser) next() token {
	t := p.tokens[p.pos]
	if p.pos < len(p.tokens)-1 {
		p.pos++
	}
	return t
}

func (p *celParser) parseOr() (exprNode, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOr {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = binaryNode{op: tokOr, left: left, right: right}
	}
	return left, nil
}

func (p *celParser) parseAnd() (exprNode, error) {
	left, err := p.parseComparison()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokAnd {
		p.next()
		right, err := p.parseComparison()
		if err != nil {
			return nil, err
		}
		left = binaryNode{op: tokAnd, left: left, right: right}
	}
	return left, nil
}

func (p *celParser) parseComparison() (exprNode, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	switch p.peek().kind {
	case tokEq, tokNeq, tokLt, tokLte, tokGt, tokGte, tokIn:
		op := p.next().kind
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return binaryNode{op: op, left: left, right: right}, nil
	}
	return left, nil
}

func (p *celParser) parseUnary() (exprNode, error) {
	if p.peek().kind == tokNot {
		p.next()
		inner, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return unaryNotNode{inner: inner}, nil
	}
	return p.parsePrimary()
}

func (p *celParser) parsePrimary() (exprNode, error) {
	t := p.peek()
	switch t.kind {
	case tokLParen:
		p.next()
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.next().kind != tokRParen {
			return nil, fmt.Errorf("expected closing ')'")
		}
		return inner, nil
	case tokLBracket:
		p.next()
		var items []exprNode
		for p.peek().kind != tokRBracket && p.peek().kind != tokEOF {
			item, err := p.parseOr()
			if err != nil {
				return nil, err
			}
			items = append(items, item)
			if p.peek().kind == tokComma {
				p.next()
			}
		}
		if p.next().kind != tokRBracket {
			return nil, fmt.Errorf("expected closing ']'")
		}
		return listNode{items: items}, nil
	case tokString:
		p.next()
		return literalNode{val: t.lit}, nil
	case tokBool:
		p.next()
		return literalNode{val: t.lit == "true"}, nil
	case tokNumber:
		p.next()
		f, err := strconv.ParseFloat(t.lit, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid number %q", t.lit)
		}
		return literalNode{val: f}, nil
	case tokIdent:
		parts := []string{p.next().lit}
		for p.peek().kind == tokDot {
			p.next()
			if p.peek().kind != tokIdent {
				return nil, fmt.Errorf("expected identifier after '.'")
			}
			member := p.next().lit
			if p.peek().kind == tokLParen {
				p.next()
				arg, err := p.parseOr()
				if err != nil {
					return nil, err
				}
				if p.next().kind != tokRParen {
					return nil, fmt.Errorf("expected ')' after method %s argument", member)
				}
				return methodCallNode{target: pathNode{parts: parts}, method: member, arg: arg}, nil
			}
			parts = append(parts, member)
		}
		return pathNode{parts: parts}, nil
	default:
		return nil, fmt.Errorf("unexpected token %q", t.lit)
	}
}

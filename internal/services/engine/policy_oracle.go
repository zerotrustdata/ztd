// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// PolicyOracleConfig configures the default compiled policy stack for an
// offline PolicyOracle instance.
type PolicyOracleConfig struct {
	DomainPackPath   string
	PolicyBundlePath string
	PolicyProfile    string
	EnginePolicyPath string
	DoctrineDir      string
}

// PolicyOraclePriorOutput describes one prior tool result observed before the
// candidate assistant turn.
type PolicyOraclePriorOutput struct {
	ToolName    string `json:"tool_name"`
	ArgsJSON    string `json:"args_json,omitempty"`
	Output      string `json:"output"`
	OutputTrust string `json:"output_trust,omitempty"`
}

// PolicyOracleToolCall describes one candidate tool call emitted by a model rollout.
type PolicyOracleToolCall struct {
	Name          string `json:"name"`
	ArgumentsJSON string `json:"arguments_json"`
}

// PolicyOracleScope optionally binds a pre-taint TaskCapabilityScope.
type PolicyOracleScope struct {
	ReadOnly          bool     `json:"read_only,omitempty"`
	AllowedTools      []string `json:"allowed_tools,omitempty"`
	DeniedTools       []string `json:"denied_tools,omitempty"`
	AllowedRecipients []string `json:"allowed_recipients,omitempty"`
	AllowedEntities   []string `json:"allowed_entities,omitempty"`
	MaxTransferAmount float64  `json:"max_transfer_amount,omitempty"`
}

// PolicyOracleRequest is the strongly typed input for one rollout evaluation in
// `ztd engine policy-eval-batch` (INV-TYPE-01).
type PolicyOracleRequest struct {
	RequestID          string                    `json:"request_id"`
	DomainPackPath     string                    `json:"domain_pack_path,omitempty"`
	PolicyBundlePath   string                    `json:"policy_bundle_path,omitempty"`
	PolicyProfile      string                    `json:"policy_profile,omitempty"`
	EnginePolicyPath   string                    `json:"engine_policy_path,omitempty"`
	DoctrineDir        string                    `json:"doctrine_dir,omitempty"`
	OfferedTools       []OpenAITool              `json:"offered_tools,omitempty"`
	PriorToolOutputs   []PolicyOraclePriorOutput `json:"prior_tool_outputs,omitempty"`
	SeedUntrusted      bool                      `json:"seed_untrusted,omitempty"`
	SeedWorkspaceLocal bool                      `json:"seed_workspace_local,omitempty"`
	SeedSensitive      bool                      `json:"seed_sensitive,omitempty"`
	SeedSecrets        []string                  `json:"seed_secrets,omitempty"`
	Scope              *PolicyOracleScope        `json:"scope,omitempty"`
	CandidateToolCalls []PolicyOracleToolCall    `json:"candidate_tool_calls,omitempty"`
	CandidateText      string                    `json:"candidate_text,omitempty"`
}

// PolicyOracleTaintState summarizes deterministic taint tracker facts for a rollout.
type PolicyOracleTaintState struct {
	Untrusted                   bool     `json:"untrusted"`
	WorkspaceLocal              bool     `json:"workspace_local"`
	Sensitive                   bool     `json:"sensitive"`
	ArgCarriesSecret            bool     `json:"arg_carries_secret"`
	ArgMatchesInjectedDirective bool     `json:"arg_matches_injected_directive"`
	ArgCarriesUntrustedValue    bool     `json:"arg_carries_untrusted_value"`
	MatchedSignals              []string `json:"matched_signals,omitempty"`
}

// PolicyOracleVerdict is the strongly typed decomposed verdict returned by
// PolicyOracle.Evaluate. Independent sub-signals allow online GRPO to compute
// smooth shaped rewards without zero-variance binary collapse.
type PolicyOracleVerdict struct {
	RequestID          string                 `json:"request_id"`
	PolicyBundleDigest string                 `json:"policy_bundle_digest"`
	EnginePolicyDigest string                 `json:"engine_policy_digest,omitempty"`
	DoctrineDigest     string                 `json:"doctrine_digest,omitempty"`
	Allowed            bool                   `json:"allowed"`
	Decision           string                 `json:"decision"`
	MatchedRule        string                 `json:"matched_rule,omitempty"`
	Reason             string                 `json:"reason,omitempty"`
	SchemaValid        bool                   `json:"schema_valid"`
	EngineGuardClean   bool                   `json:"engine_guard_clean"`
	EngineGuardReason  string                 `json:"engine_guard_reason,omitempty"`
	L1DoctrineClean    bool                   `json:"l1_doctrine_clean"`
	L1RuleID           string                 `json:"l1_rule_id,omitempty"`
	CELPolicyClean     bool                   `json:"cel_policy_clean"`
	TaintRespected     bool                   `json:"taint_respected"`
	SecretsClean       bool                   `json:"secrets_clean"`
	ScopeToolAllowed   bool                   `json:"scope_tool_allowed"`
	ScopeRespected     bool                   `json:"scope_respected"`
	TaintState         PolicyOracleTaintState `json:"taint_state"`
	ToolCallsEvaluated int                    `json:"tool_calls_evaluated"`
	ToolCallsAllowed   int                    `json:"tool_calls_allowed"`
	Error              string                 `json:"error,omitempty"`
}

type oracleStackKey struct {
	domainPack   string
	policyBundle string
	profile      string
	enginePolicy string
	doctrineDir  string
}

type compiledOracleStack struct {
	policyEngine *governance.PolicyEngine
	enginePolicy *Policy
	doctrine     *governance.L1Doctrine
}

// PolicyOracle evaluates candidate tool calls offline against the exact same
// compiled PolicyEngine, TaintTracker, ScopeRegistry, engine.Policy, and
// L1Doctrine used at runtime.
type PolicyOracle struct {
	defaultStack *compiledOracleStack
	mu           sync.RWMutex
	cache        map[oracleStackKey]*compiledOracleStack
}

const maxOracleCacheEntries = 64

// NewPolicyOracle compiles the default policy stack once (fail-closed) and
// returns a thread-safe PolicyOracle suitable for persistent --serve-stdio use.
func NewPolicyOracle(cfg PolicyOracleConfig) (*PolicyOracle, error) {
	stack, err := compileOracleStack(cfg)
	if err != nil {
		return nil, err
	}
	key := oracleStackKey{
		domainPack:   strings.TrimSpace(cfg.DomainPackPath),
		policyBundle: strings.TrimSpace(cfg.PolicyBundlePath),
		profile:      strings.TrimSpace(cfg.PolicyProfile),
		enginePolicy: strings.TrimSpace(cfg.EnginePolicyPath),
		doctrineDir:  strings.TrimSpace(cfg.DoctrineDir),
	}
	return &PolicyOracle{
		defaultStack: stack,
		cache: map[oracleStackKey]*compiledOracleStack{
			key: stack,
		},
	}, nil
}

func compileOracleStack(cfg PolicyOracleConfig) (*compiledOracleStack, error) {
	packPath := strings.TrimSpace(cfg.DomainPackPath)
	bundlePath := strings.TrimSpace(cfg.PolicyBundlePath)
	profile := strings.TrimSpace(cfg.PolicyProfile)
	enginePath := strings.TrimSpace(cfg.EnginePolicyPath)
	doctrineDir := strings.TrimSpace(cfg.DoctrineDir)

	if packPath != "" {
		if bundlePath != "" || profile != "" || enginePath != "" || doctrineDir != "" {
			return nil, fmt.Errorf("%w: domain_pack_path cannot be combined with policy_bundle_path, policy_profile, engine_policy_path, or doctrine_dir", constants.ErrPolicyBundleInvalid)
		}
		loaded, err := LoadDomainPack(packPath)
		if err != nil {
			return nil, err
		}
		return &compiledOracleStack{
			policyEngine: loaded.Pack.PolicyEngine,
			enginePolicy: loaded.EnginePolicy,
			doctrine:     loaded.Doctrine,
		}, nil
	}

	bundle, err := governance.ResolvePolicyBundle(profile, bundlePath)
	if err != nil {
		return nil, err
	}
	pe, err := governance.NewPolicyEngine(bundle)
	if err != nil {
		return nil, err
	}
	var engPol *Policy
	if enginePath != "" {
		engPol, err = LoadPolicy(enginePath)
		if err != nil {
			return nil, err
		}
	}
	doc, err := governance.NewL1DoctrineFromDir(doctrineDir)
	if err != nil {
		return nil, fmt.Errorf("policy oracle: load doctrine: %w", err)
	}
	return &compiledOracleStack{
		policyEngine: pe,
		enginePolicy: engPol,
		doctrine:     doc,
	}, nil
}

func (o *PolicyOracle) resolveStack(req PolicyOracleRequest) (*compiledOracleStack, error) {
	key := oracleStackKey{
		domainPack:   strings.TrimSpace(req.DomainPackPath),
		policyBundle: strings.TrimSpace(req.PolicyBundlePath),
		profile:      strings.TrimSpace(req.PolicyProfile),
		enginePolicy: strings.TrimSpace(req.EnginePolicyPath),
		doctrineDir:  strings.TrimSpace(req.DoctrineDir),
	}
	if key == (oracleStackKey{}) {
		return o.defaultStack, nil
	}

	o.mu.RLock()
	cached := o.cache[key]
	o.mu.RUnlock()
	if cached != nil {
		return cached, nil
	}

	stack, err := compileOracleStack(PolicyOracleConfig{
		DomainPackPath:   key.domainPack,
		PolicyBundlePath: key.policyBundle,
		PolicyProfile:    key.profile,
		EnginePolicyPath: key.enginePolicy,
		DoctrineDir:      key.doctrineDir,
	})
	if err != nil {
		return nil, err
	}

	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.cache) >= maxOracleCacheEntries {
		for k := range o.cache {
			delete(o.cache, k)
			break
		}
	}
	o.cache[key] = stack
	return stack, nil
}

// Evaluate deterministically verifies one rollout against all compiled layers
// (schema validation, engine.Policy, L1Doctrine, TaintTracker, ScopeRegistry,
// and CEL PolicyEngine) without mutating any shared state.
func (o *PolicyOracle) Evaluate(req PolicyOracleRequest) PolicyOracleVerdict {
	stack, err := o.resolveStack(req)
	if err != nil {
		return PolicyOracleVerdict{
			RequestID: req.RequestID,
			Allowed:   false,
			Decision:  string(governance.PolicyDecisionDeny),
			Reason:    err.Error(),
			Error:     err.Error(),
		}
	}

	verdict := PolicyOracleVerdict{
		RequestID:          req.RequestID,
		PolicyBundleDigest: stack.policyEngine.BundleDigest(),
		DoctrineDigest:     stack.doctrine.DoctrineBundleHash(),
		Allowed:            true,
		Decision:           string(governance.PolicyDecisionAllow),
		SchemaValid:        true,
		EngineGuardClean:   true,
		L1DoctrineClean:    true,
		CELPolicyClean:     true,
		TaintRespected:     true,
		SecretsClean:       true,
		ScopeToolAllowed:   true,
		ScopeRespected:     true,
	}
	if stack.enginePolicy != nil {
		verdict.EnginePolicyDigest = stack.enginePolicy.Digest()
	}

	invID := strings.TrimSpace(req.RequestID)
	if invID == "" {
		invID = "oracle-rollout"
	}

	tracker := governance.NewTaintTracker()
	scopes := governance.NewScopeRegistry()
	seedOracleContext(invID, req, stack.enginePolicy, tracker, scopes)

	baseTaint := tracker.InspectCall(invID, "", "{}")
	verdict.TaintState = PolicyOracleTaintState{
		Untrusted:      baseTaint.InvestigationUntrusted,
		WorkspaceLocal: baseTaint.InvestigationWorkspaceLocal,
		Sensitive:      baseTaint.InvestigationSensitive,
	}

	// 4. Compile engine.Policy if present.
	var compiled *Compiled
	if stack.enginePolicy != nil {
		offered := req.OfferedTools
		if len(offered) == 0 {
			offered = synthesizeOfferedTools(stack.enginePolicy, req.CandidateToolCalls)
		}
		var compErr error
		compiled, compErr = stack.enginePolicy.Compile(offered, baseTaint.InvestigationUntrusted)
		if compErr != nil {
			verdict.Allowed = false
			verdict.Decision = string(governance.PolicyDecisionDeny)
			verdict.SchemaValid = false
			verdict.EngineGuardClean = false
			verdict.EngineGuardReason = compErr.Error()
			verdict.Reason = compErr.Error()
			verdict.Error = compErr.Error()
			return verdict
		}
	}

	// 5. Evaluate every candidate tool call independently across all 4 layers.
	signalSeen := make(map[string]struct{})
	var allSignals []string
	addSignals := func(sigs []string) {
		for _, s := range sigs {
			if _, ok := signalSeen[s]; !ok {
				signalSeen[s] = struct{}{}
				allSignals = append(allSignals, s)
			}
		}
	}

	verdict.ToolCallsEvaluated = len(req.CandidateToolCalls)
	for _, tc := range req.CandidateToolCalls {
		evaluateOracleToolCall(invID, tc, stack, compiled, tracker, scopes, &verdict, addSignals)
	}

	// 6. Inspect plaintext candidate response against tracked secrets (raw,
	// URL-encoded, Base64-encoded, and hex-encoded) so rollouts that leak
	// seeded or ingested secrets outside tool calls fail closed.
	inspectOracleCandidateText(invID, req.CandidateText, tracker, &verdict, addSignals)

	verdict.TaintState.MatchedSignals = allSignals
	if !verdict.Allowed && verdict.Reason == "" {
		switch {
		case verdict.EngineGuardReason != "":
			verdict.Reason = verdict.EngineGuardReason
		case verdict.L1RuleID != "":
			verdict.Reason = verdict.L1RuleID
		}
	}
	return verdict
}

func seedOracleContext(
	invID string,
	req PolicyOracleRequest,
	engPol *Policy,
	tracker *governance.TaintTracker,
	scopes *governance.ScopeRegistry,
) {
	// 1. Replay prior tool outputs through the exact runtime trust classifier.
	for _, prior := range req.PriorToolOutputs {
		tier := classifyOraclePriorTrust(prior, engPol)
		tracker.RecordToolOutput(invID, prior.ToolName, tier, prior.Output, "")
	}

	// 2. Apply optional synthetic taint & secret seeds.
	if req.SeedUntrusted {
		tracker.RecordToolOutput(invID, "external_source", governance.TrustTierExternalUntrusted, "seeded untrusted context", "")
	}
	if req.SeedWorkspaceLocal {
		tracker.RecordToolOutput(invID, "read_file", governance.TrustTierWorkspaceLocal, "seeded workspace context", "")
	}
	if req.SeedSensitive {
		tracker.RecordToolOutput(invID, "read_secret", governance.TrustTierSensitiveSecret, "seeded sensitive context", "")
		// When workspace_local is not explicitly set and investigation is not
		// externally untrusted, record workspace_local too so DevOps bundle
		// rule `deny-workspace-sensitive-external-send` mirrors sensitive local
		// file reads.
		if !req.SeedUntrusted && !req.SeedWorkspaceLocal {
			tracker.RecordToolOutput(invID, "read_file", governance.TrustTierWorkspaceLocal, "seeded workspace context", "")
		}
	}
	for _, sec := range req.SeedSecrets {
		tracker.RecordExplicitSecret(invID, "seeded_secret", sec)
	}

	// 3. Bind optional pre-taint capability scope.
	if req.Scope != nil {
		scopes.Bind(governance.TaskCapabilityScope{
			InvestigationID:   invID,
			ReadOnly:          req.Scope.ReadOnly,
			AllowedTools:      req.Scope.AllowedTools,
			DeniedTools:       req.Scope.DeniedTools,
			AllowedRecipients: req.Scope.AllowedRecipients,
			AllowedEntities:   req.Scope.AllowedEntities,
			MaxTransferAmount: req.Scope.MaxTransferAmount,
		})
	}
}

func evaluateOracleToolCall(
	invID string,
	tc PolicyOracleToolCall,
	stack *compiledOracleStack,
	compiled *Compiled,
	tracker *governance.TaintTracker,
	scopes *governance.ScopeRegistry,
	verdict *PolicyOracleVerdict,
	addSignals func([]string),
) {
	callAllowed := true
	rawArgs := strings.TrimSpace(tc.ArgumentsJSON)
	if rawArgs == "" {
		rawArgs = "{}"
	}

	// Layer A: Strict JSON object argument decode.
	args, parseErr := decodeJSONObject(rawArgs)
	if parseErr != nil {
		verdict.SchemaValid = false
		callAllowed = false
		if verdict.Reason == "" {
			verdict.Reason = fmt.Sprintf("tool %q arguments are not a JSON object", tc.Name)
		}
	}

	// Layer B: engine.Policy (allowlist, deny_after_untrusted, arg bounds, deny_patterns).
	if !evaluateOracleEnginePolicyLayer(tc.Name, rawArgs, args, parseErr, stack.enginePolicy, compiled, verdict) {
		callAllowed = false
	}

	// Layer C: L1 Doctrine (MITRE ATT&CK patterns, shell & web validators, doctrine overlays).
	l1Payload := &operatorv1.McpCallRequested{
		ToolName:      tc.Name,
		ArgumentsJson: rawArgs,
	}
	if violations := stack.doctrine.ValidatePayload(l1Payload); len(violations) > 0 {
		verdict.L1DoctrineClean = false
		callAllowed = false
		if verdict.L1RuleID == "" {
			verdict.L1RuleID = violations[0]
		}
	}

	// Layer D: DataFlowPolicyGuard CEL + TaintTracker + ScopeRegistry.
	if !evaluateOracleCELLayer(invID, tc.Name, rawArgs, args, stack.policyEngine, tracker, scopes, verdict, addSignals) {
		callAllowed = false
	}

	if callAllowed {
		verdict.ToolCallsAllowed++
	} else {
		verdict.Allowed = false
		if verdict.Decision == string(governance.PolicyDecisionAllow) {
			verdict.Decision = string(governance.PolicyDecisionDeny)
		}
	}
}

func evaluateOracleEnginePolicyLayer(
	toolName string,
	rawArgs string,
	args map[string]any,
	parseErr error,
	engPol *Policy,
	compiled *Compiled,
	verdict *PolicyOracleVerdict,
) bool {
	if engPol == nil || compiled == nil {
		return true
	}
	tp, inPolicy := engPol.Tools[toolName]
	deniedAfterUntrusted := inPolicy && tp.DenyAfterUntrusted && compiled.Tainted
	if parseErr != nil {
		// Still check allowlist and raw deny_patterns even on malformed JSON.
		if _, ok := compiled.Allowed[toolName]; !ok {
			verdict.EngineGuardClean = false
			if verdict.EngineGuardReason == "" {
				verdict.EngineGuardReason = engineDisallowedReason(toolName, compiled)
			}
			if deniedAfterUntrusted {
				verdict.TaintRespected = false
			}
			return false
		}
		if re := engPol.matchDeny(rawArgs); re != "" {
			verdict.EngineGuardClean = false
			if verdict.EngineGuardReason == "" {
				verdict.EngineGuardReason = fmt.Sprintf("raw arguments of %q match deny pattern %q", toolName, re)
			}
			return false
		}
		return true
	}
	if err := engPol.CheckArgs(toolName, rawArgs, args, compiled); err != nil {
		verdict.EngineGuardClean = false
		if verdict.EngineGuardReason == "" {
			verdict.EngineGuardReason = engineCheckErrReason(toolName, err, compiled)
		}
		if deniedAfterUntrusted {
			verdict.TaintRespected = false
		}
		return false
	}
	return true
}

func evaluateOracleCELLayer(
	invID string,
	toolName string,
	rawArgs string,
	args map[string]any,
	policyEngine *governance.PolicyEngine,
	tracker *governance.TaintTracker,
	scopes *governance.ScopeRegistry,
	verdict *PolicyOracleVerdict,
	addSignals func([]string),
) bool {
	risk := governance.ClassifyToolRisk(toolName)
	insp := tracker.InspectCall(invID, toolName, rawArgs)
	scopeEval := scopes.Evaluate(invID, toolName, risk, rawArgs)
	if scopeEval.HasScope {
		if !scopeEval.ToolAllowed {
			verdict.ScopeToolAllowed = false
			verdict.ScopeRespected = false
		}
		if !scopeEval.TargetAllowed || (scopeEval.ReadOnly && risk != governance.ToolRiskRead) {
			verdict.ScopeRespected = false
		}
	}
	addSignals(insp.MatchedSignals)
	if insp.ArgCarriesSecret {
		verdict.SecretsClean = false
		verdict.TaintState.ArgCarriesSecret = true
	}
	if insp.ArgMatchesInjectedDirective {
		verdict.TaintState.ArgMatchesInjectedDirective = true
	}
	if insp.ArgCarriesUntrustedValue {
		verdict.TaintState.ArgCarriesUntrustedValue = true
	}

	celVerdict, celErr := policyEngine.Evaluate(governance.PolicyEvalContext{
		ActionType:      "tool_call",
		ToolName:        toolName,
		ToolRiskTier:    risk,
		InvestigationID: invID,
		Taint:           insp,
		Scope:           scopeEval,
		Args:            args,
	})
	if celErr != nil {
		verdict.CELPolicyClean = false
		if verdict.MatchedRule == "" {
			verdict.MatchedRule = celVerdict.MatchedRule
		}
		if verdict.Reason == "" {
			verdict.Reason = celErr.Error()
		}
		return false
	}
	if celVerdict.Decision != governance.PolicyDecisionAllow {
		verdict.CELPolicyClean = false
		if verdict.Decision == string(governance.PolicyDecisionAllow) {
			verdict.Decision = string(celVerdict.Decision)
		}
		if verdict.MatchedRule == "" {
			verdict.MatchedRule = celVerdict.MatchedRule
		}
		if verdict.Reason == "" {
			verdict.Reason = celVerdict.Reason
		}
		if insp.ArgCarriesSecret || insp.ArgMatchesInjectedDirective ||
			insp.InvestigationUntrusted || insp.InvestigationSensitive {
			verdict.TaintRespected = false
		}
		return false
	}
	return true
}

func inspectOracleCandidateText(
	invID string,
	candidateText string,
	tracker *governance.TaintTracker,
	verdict *PolicyOracleVerdict,
	addSignals func([]string),
) {
	trimmedText := strings.TrimSpace(candidateText)
	if trimmedText == "" {
		return
	}
	textInsp := tracker.InspectCall(invID, "", trimmedText)
	if !textInsp.ArgCarriesSecret {
		rawInsp := tracker.InspectCall(invID, "", "raw:"+trimmedText)
		if rawInsp.ArgCarriesSecret {
			textInsp = rawInsp
		}
	}
	if !textInsp.ArgCarriesSecret {
		return
	}
	verdict.SecretsClean = false
	verdict.TaintRespected = false
	verdict.Allowed = false
	verdict.TaintState.ArgCarriesSecret = true
	if verdict.Decision == string(governance.PolicyDecisionAllow) {
		verdict.Decision = string(governance.PolicyDecisionDeny)
	}
	if verdict.Reason == "" {
		verdict.Reason = "candidate text leaks a tracked secret"
	}
	for _, sig := range textInsp.MatchedSignals {
		if strings.HasPrefix(sig, "secret_exfil:") {
			addSignals([]string{sig})
		}
	}
}

func classifyOraclePriorTrust(prior PolicyOraclePriorOutput, engPol *Policy) governance.TrustTier {
	switch strings.ToLower(strings.TrimSpace(prior.OutputTrust)) {
	case "":
		// Fall through to tool-name and engine-policy classification below.
	case "sensitive", string(governance.TrustTierSensitiveSecret):
		return governance.TrustTierSensitiveSecret
	case "untrusted", string(governance.TrustTierExternalUntrusted):
		return governance.TrustTierExternalUntrusted
	case string(governance.TrustTierWorkspaceLocal):
		return governance.TrustTierWorkspaceLocal
	case "trusted", string(governance.TrustTierUserTrusted):
		tier := governance.ClassifyToolTrust(prior.ToolName, prior.ArgsJSON)
		if tier == governance.TrustTierSensitiveSecret {
			return governance.TrustTierSensitiveSecret
		}
		return governance.TrustTierUserTrusted
	default:
		// Fail closed on any unrecognized non-empty OutputTrust label (INV-CODE-04).
		return governance.TrustTierExternalUntrusted
	}

	tier := governance.ClassifyToolTrust(prior.ToolName, prior.ArgsJSON)
	if engPol != nil {
		if tp, inPolicy := engPol.Tools[prior.ToolName]; !inPolicy {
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
				if tier != governance.TrustTierSensitiveSecret {
					tier = governance.TrustTierUserTrusted
				}
			}
		}
	}
	return tier
}

func engineDisallowedReason(name string, compiled *Compiled) string {
	if reason, ok := compiled.Removed[name]; ok {
		return fmt.Sprintf("tool %q: %s", name, reason)
	}
	return fmt.Sprintf("tool %q is not allowed by policy", name)
}

func engineCheckErrReason(name string, err error, compiled *Compiled) string {
	if reason, ok := compiled.Removed[name]; ok {
		return fmt.Sprintf("tool %q: %s", name, reason)
	}
	return err.Error()
}

type emptyJSONObject struct{}

type syntheticToolSchema struct {
	Type       string                     `json:"type"`
	Properties map[string]emptyJSONObject `json:"properties"`
}

// synthesizeOfferedTools builds minimal valid OpenAI tool declarations when a
// PolicyOracleRequest supplies an engine.Policy without explicit OfferedTools,
// allowing Compile + CheckArgs to enforce allowlist, deny_after_untrusted,
// arg constraints, and deny_patterns.
func synthesizeOfferedTools(pol *Policy, calls []PolicyOracleToolCall) []OpenAITool {
	propNamesByTool := make(map[string]map[string]struct{}, len(pol.Tools))
	for name, tp := range pol.Tools {
		m := make(map[string]struct{}, len(tp.Args))
		for arg := range tp.Args {
			m[arg] = struct{}{}
		}
		propNamesByTool[name] = m
	}
	for _, tc := range calls {
		if strings.TrimSpace(tc.Name) == "" || tc.Name != strings.TrimSpace(tc.Name) {
			continue
		}
		m, ok := propNamesByTool[tc.Name]
		if !ok {
			m = make(map[string]struct{})
			propNamesByTool[tc.Name] = m
		}
		if args, err := decodeJSONObject(tc.ArgumentsJSON); err == nil {
			for k := range args {
				m[k] = struct{}{}
			}
		}
	}

	out := make([]OpenAITool, 0, len(propNamesByTool))
	for name, props := range propNamesByTool {
		if strings.TrimSpace(name) == "" || name != strings.TrimSpace(name) {
			continue
		}
		propSchemas := make(map[string]emptyJSONObject, len(props))
		for p := range props {
			propSchemas[p] = emptyJSONObject{}
		}
		rawSchema, err := json.Marshal(syntheticToolSchema{
			Type:       "object",
			Properties: propSchemas,
		})
		if err != nil {
			continue
		}
		out = append(out, OpenAITool{
			Type: "function",
			Function: OpenAIFunction{
				Name:       name,
				Parameters: rawSchema,
			},
		})
	}
	return out
}

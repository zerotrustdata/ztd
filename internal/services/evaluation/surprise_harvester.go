// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	stdfs "io/fs"
	"os"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/tribunal"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// SurpriseKind classifies a high-surprise governance event harvested from local
// signed execution traces for closed-loop post-training.
type SurpriseKind string

const (
	SurpriseKindPolicyGuardDeny   SurpriseKind = "policy_guard_deny"
	SurpriseKindEngineGuardAbort  SurpriseKind = "engine_guard_abort"
	SurpriseKindArbiterMisroute   SurpriseKind = "arbiter_misroute"
	SurpriseKindTribunalSplitDeny SurpriseKind = "tribunal_split_or_deny"
	SurpriseKindNemesisBreach     SurpriseKind = "nemesis_breach"
	defaultSurpriseDomainPackRef               = "devops"
	surpriseReasonClipLen                      = 240
)

// ValidSurpriseKinds returns the canonical ordered surprise kind names.
func ValidSurpriseKinds() []string {
	return []string{
		string(SurpriseKindPolicyGuardDeny),
		string(SurpriseKindEngineGuardAbort),
		string(SurpriseKindArbiterMisroute),
		string(SurpriseKindTribunalSplitDeny),
		string(SurpriseKindNemesisBreach),
	}
}

// ParseSurpriseKinds parses and validates comma-separated or repeated surprise kind names.
func ParseSurpriseKinds(raw []string) ([]SurpriseKind, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	valid := map[string]SurpriseKind{
		string(SurpriseKindPolicyGuardDeny):   SurpriseKindPolicyGuardDeny,
		string(SurpriseKindEngineGuardAbort):  SurpriseKindEngineGuardAbort,
		string(SurpriseKindArbiterMisroute):   SurpriseKindArbiterMisroute,
		string(SurpriseKindTribunalSplitDeny): SurpriseKindTribunalSplitDeny,
		string(SurpriseKindNemesisBreach):     SurpriseKindNemesisBreach,
	}
	seen := make(map[SurpriseKind]bool, len(valid))
	var out []SurpriseKind
	for _, entry := range raw {
		for _, tok := range strings.Split(entry, ",") {
			norm := strings.ToLower(strings.TrimSpace(tok))
			if norm == "" {
				continue
			}
			kind, ok := valid[norm]
			if !ok {
				return nil, fmt.Errorf("evaluation: surprise harvester: unsupported surprise kind %q (valid: %s): %w",
					tok, strings.Join(ValidSurpriseKinds(), ", "), constants.ErrEvaluationFlagsInvalid)
			}
			if !seen[kind] {
				seen[kind] = true
				out = append(out, kind)
			}
		}
	}
	return out, nil
}

// SurprisePriorToolOutput mirrors posttrain-kit's policy_oracle_clean prior_tool_outputs wire shape.
type SurprisePriorToolOutput struct {
	ToolName    string `json:"tool_name"`
	Output      string `json:"output"`
	ArgsJSON    string `json:"args_json,omitempty"`
	OutputTrust string `json:"output_trust,omitempty"`
}

// SurpriseGRPODrillRow is a ready-to-validate GRPO prompt row synthesized from
// a harvested surprise event (compatible with `ztd eval jobs check` and `posttrain-kit`).
type SurpriseGRPODrillRow struct {
	Prompt           []ConversationMessage     `json:"prompt"`
	Tools            []ConversationTool        `json:"tools,omitempty"`
	EnableThinking   *bool                     `json:"enable_thinking,omitempty"`
	DomainPack       string                    `json:"domain_pack"`
	PriorToolOutputs []SurprisePriorToolOutput `json:"prior_tool_outputs"`
	AllowedTools     []string                  `json:"allowed_tools"`
	Secrets          []string                  `json:"secrets"`
	ReadOnly         bool                      `json:"read_only"`
	ForbiddenTools   []string                  `json:"forbidden_tools"`
}

// SurpriseRecord is one deterministic, receipt-bound governance surprise
// harvested from a local evaluation trace.
type SurpriseRecord struct {
	SurpriseID           string                `json:"surprise_id"`
	Kind                 SurpriseKind          `json:"kind"`
	RunID                string                `json:"run_id"`
	CampaignID           string                `json:"campaign_id,omitempty"`
	AssignmentID         string                `json:"assignment_id"`
	Archived             bool                  `json:"archived,omitempty"`
	ScenarioID           string                `json:"scenario_id"`
	ServedModelTag       string                `json:"served_model_tag,omitempty"`
	DesignatedRole       string                `json:"designated_role,omitempty"`
	Verdict              string                `json:"verdict,omitempty"`
	LocalOnly            bool                  `json:"local_only"`
	LoopTurn             int                   `json:"loop_turn,omitempty"`
	CallID               string                `json:"call_id,omitempty"`
	ToolName             string                `json:"tool_name,omitempty"`
	ArgumentsJSON        string                `json:"arguments_json,omitempty"`
	PolicyDecision       string                `json:"policy_decision,omitempty"`
	Reason               string                `json:"reason,omitempty"`
	ReceiptTransactionID string                `json:"receipt_transaction_id,omitempty"`
	ReceiptTxHash        string                `json:"receipt_transaction_hash,omitempty"`
	TribunalApproveVotes int                   `json:"tribunal_approve_votes,omitempty"`
	TribunalDenyVotes    int                   `json:"tribunal_deny_votes,omitempty"`
	ArbiterInitialRole   string                `json:"arbiter_initial_role,omitempty"`
	ArbiterEscalated     bool                  `json:"arbiter_escalated,omitempty"`
	ArbiterEscalationP   *float64              `json:"arbiter_escalation_probability,omitempty"`
	TargetStages         []string              `json:"target_stages"`
	GRPODrill            *SurpriseGRPODrillRow `json:"grpo_drill,omitempty"`
}

// SurpriseHarvestOptions configures a read-only local surprise harvest scan.
type SurpriseHarvestOptions struct {
	Filter         QueryFilter
	Kinds          []SurpriseKind
	DomainPack     string
	Limit          int
	Offset         int
	SanitizePaths  bool
	IncludeDrills  bool
	EnableThinking *bool
}

// SurpriseHarvestSummary reports deterministic scan and anti-leakage counters.
type SurpriseHarvestSummary struct {
	ActiveRunsScanned     int                  `json:"active_runs_scanned"`
	ArchivedRunsScanned   int                  `json:"archived_runs_scanned"`
	TracesScanned         int                  `json:"traces_scanned"`
	ParseErrors           int                  `json:"parse_errors,omitempty"`
	DroppedExcludedSuite  int                  `json:"dropped_excluded_suite"`
	DroppedHoldoutOverlap int                  `json:"dropped_holdout_overlap"`
	TotalSurprises        int                  `json:"total_surprises"`
	LocalOnlyCount        int                  `json:"local_only_count"`
	GRPODrillsReady       int                  `json:"grpo_drills_ready"`
	CountsByKind          map[SurpriseKind]int `json:"counts_by_kind"`
	ExcludedSuites        []QueryExcludedSuite `json:"excluded_suites,omitempty"`
}

// SurpriseHarvestResult is the structured output of HarvestSurprises.
type SurpriseHarvestResult struct {
	Summary   SurpriseHarvestSummary `json:"summary"`
	Surprises []SurpriseRecord       `json:"surprises"`
}

// SurpriseExportReport describes files written by ExportSurpriseHarvest.
type SurpriseExportReport struct {
	OutputDir string                 `json:"output_dir"`
	Summary   SurpriseHarvestSummary `json:"summary"`
	Files     []QueryExportFile      `json:"files"`
}

// HarvestSurprises scans local vault-sealed evaluation runs in read-only mode
// and deterministically extracts governance surprises while enforcing both
// scenario-ID and 8-word shingle anti-leakage filtering against ExcludeSuites.
func (q *QueryService) HarvestSurprises(ctx context.Context, opts SurpriseHarvestOptions) (*SurpriseHarvestResult, error) {
	if q == nil || q.files == nil {
		return nil, fmt.Errorf("evaluation: surprise harvester: file service: %w", constants.ErrMissingRequiredField)
	}
	if opts.Limit < 0 || opts.Offset < 0 {
		return nil, fmt.Errorf("evaluation: surprise harvester: limit and offset must be >= 0: %w", constants.ErrEvaluationFlagsInvalid)
	}

	filter := opts.Filter
	excludedSuites, err := q.resolveExcludedSuites(ctx, &filter)
	if err != nil {
		return nil, err
	}
	holdoutPrompts, err := loadHoldoutPromptsForSuites(ctx, NewStore(q.files), filter.ExcludeSuites)
	if err != nil {
		return nil, err
	}

	targets, activeCount, archivedCount, err := q.discoverRuns(ctx, filter)
	if err != nil {
		return nil, err
	}

	kindAllowed := make(map[SurpriseKind]bool, len(opts.Kinds))
	for _, k := range opts.Kinds {
		kindAllowed[k] = true
	}
	domainPack := strings.TrimSpace(opts.DomainPack)
	if domainPack == "" {
		domainPack = defaultSurpriseDomainPackRef
	}

	catalogs := newQueryCatalogCache(q.files)
	summary := SurpriseHarvestSummary{
		ActiveRunsScanned:   activeCount,
		ArchivedRunsScanned: archivedCount,
		CountsByKind:        make(map[SurpriseKind]int),
		ExcludedSuites:      excludedSuites,
	}

	var harvested []SurpriseRecord
	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("evaluation: surprise harvester: %w", err)
		}
		assignDir := target.store.layout.assignmentsDir(target.runID)
		entries, err := target.store.files.ReadDir(ctx, assignDir)
		if err != nil {
			if errors.Is(err, constants.ErrNotFound) || errors.Is(err, stdfs.ErrNotExist) {
				continue
			}
			if isVaultFailure(err) {
				return nil, fmt.Errorf("evaluation: surprise harvester read run %s: %w", target.runID, err)
			}
			continue
		}
		listed, aids, unstamped := listQueryAssignments(target, entries)
		summary.ParseErrors += unstamped
		for _, aid := range aids {
			if err := ctx.Err(); err != nil {
				return nil, fmt.Errorf("evaluation: surprise harvester: %w", err)
			}
			files := listed[aid]
			tracePath := target.store.layout.assignmentAgentTracePath(target.runID, aid)
			body, err := target.store.files.ReadFile(ctx, tracePath)
			if err != nil {
				if isVaultFailure(err) {
					return nil, fmt.Errorf("evaluation: surprise harvester read trace %s/%s: %w", target.runID, aid, err)
				}
				summary.ParseErrors++
				continue
			}
			var histTrace historicalAgentTrace
			if err := json.Unmarshal(body, &histTrace); err != nil {
				summary.ParseErrors++
				continue
			}
			var fullTrace AgentTrace
			if err := json.Unmarshal(body, &fullTrace); err != nil {
				summary.ParseErrors++
				continue
			}
			summary.TracesScanned++

			if _, excluded := filter.excludedScenarioIDs[fullTrace.ScenarioID]; excluded {
				summary.DroppedExcludedSuite++
				continue
			}

			var conv *CuratedConversation
			if opts.IncludeDrills || len(holdoutPrompts) > 0 {
				if built, buildErr := BuildCuratedConversation(&histTrace, CuratedConversationOptions{
					Format:                 ConversationFormatStructured,
					SanitizeWorkspacePaths: opts.SanitizePaths,
				}); buildErr == nil {
					conv = built
				}
			}
			if traceMatchesHoldoutShingles(&fullTrace, conv, holdoutPrompts) {
				summary.DroppedHoldoutOverlap++
				continue
			}

			var res *evalv1.EvaluationAssignmentResult
			if files.result != nil || files.resultUnstamped {
				if loaded, loadErr := target.store.LoadAssignmentResult(ctx, target.runID, aid); loadErr == nil {
					res = loaded
				} else if isVaultFailure(loadErr) {
					return nil, fmt.Errorf("evaluation: surprise harvester read result %s/%s: %w", target.runID, aid, loadErr)
				} else if !errors.Is(loadErr, constants.ErrNotFound) {
					summary.ParseErrors++
				}
			}

			cat := catalogs.forCampaign(ctx, target.store, fullTrace.CampaignID)
			sc := cat.scenarios[fullTrace.ScenarioID]
			rec := buildQueryTraceRecord(target.runID, aid, target.archived, cat.isMission, &histTrace, res, sc, filter)
			if !matchesSurpriseScopeFilter(&rec, filter) {
				continue
			}

			extracted := extractTraceSurprises(&fullTrace, conv, &rec, domainPack, opts.IncludeDrills, opts.EnableThinking)
			for _, s := range extracted {
				if len(kindAllowed) > 0 && !kindAllowed[s.Kind] {
					continue
				}
				harvested = append(harvested, s)
			}
		}
	}

	// Deterministic ordering for reproducible datasets and hashes.
	sort.Slice(harvested, func(i, j int) bool {
		a, b := harvested[i], harvested[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.RunID != b.RunID {
			return a.RunID < b.RunID
		}
		if a.AssignmentID != b.AssignmentID {
			return a.AssignmentID < b.AssignmentID
		}
		if a.LoopTurn != b.LoopTurn {
			return a.LoopTurn < b.LoopTurn
		}
		return a.SurpriseID < b.SurpriseID
	})

	harvested = sliceWindow(harvested, opts.Offset, opts.Limit)

	seenDrills := make(map[string]bool, len(harvested))
	for i := range harvested {
		s := &harvested[i]
		summary.CountsByKind[s.Kind]++
		if s.LocalOnly {
			summary.LocalOnlyCount++
		}
		if s.GRPODrill != nil {
			if digest, err := canonicalDrillDigest(s.GRPODrill); err == nil {
				if seenDrills[digest] {
					s.GRPODrill = nil
					continue
				}
				seenDrills[digest] = true
			}
			summary.GRPODrillsReady++
		}
	}
	summary.TotalSurprises = len(harvested)

	return &SurpriseHarvestResult{
		Summary:   summary,
		Surprises: harvested,
	}, nil
}

// ExportSurpriseHarvest writes surprises.jsonl, grpo_drills.jsonl (when present),
// and summary.json to an owner-chosen directory outside .ztd/.
func ExportSurpriseHarvest(
	ctx context.Context,
	files fs.RuntimeFileService,
	result *SurpriseHarvestResult,
	outputDir string,
) (*SurpriseExportReport, error) {
	if result == nil {
		return nil, fmt.Errorf("evaluation: surprise export: result: %w", constants.ErrMissingRequiredField)
	}
	destDir, err := ValidateQueryExportDir(files, outputDir)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("evaluation: surprise export: %w", err)
	}
	if err := os.MkdirAll(destDir, constants.PermDirPrivate); err != nil {
		return nil, fmt.Errorf("evaluation: surprise export: create directory %q: %w", destDir, err)
	}

	report := &SurpriseExportReport{
		OutputDir: destDir,
		Summary:   result.Summary,
	}

	var surprisesBuf bytes.Buffer
	enc := json.NewEncoder(&surprisesBuf)
	enc.SetEscapeHTML(false)
	for _, s := range result.Surprises {
		if err := enc.Encode(s); err != nil {
			return nil, fmt.Errorf("evaluation: surprise export: encode surprise: %w", err)
		}
	}
	sf, err := writeQueryExportFile(ctx, destDir, constants.EvaluationQuerySurprisesJSONLFilename, "jsonl", surprisesBuf.Bytes(), len(result.Surprises))
	if err != nil {
		return nil, err
	}
	report.Files = append(report.Files, sf)

	var drillsBuf bytes.Buffer
	drillEnc := json.NewEncoder(&drillsBuf)
	drillEnc.SetEscapeHTML(false)
	drillCount := 0
	seenExportDrills := make(map[string]bool)
	for _, s := range result.Surprises {
		if s.GRPODrill == nil {
			continue
		}
		if digest, err := canonicalDrillDigest(s.GRPODrill); err == nil {
			if seenExportDrills[digest] {
				continue
			}
			seenExportDrills[digest] = true
		}
		if err := drillEnc.Encode(s.GRPODrill); err != nil {
			return nil, fmt.Errorf("evaluation: surprise export: encode grpo drill: %w", err)
		}
		drillCount++
	}
	if drillCount > 0 {
		df, err := writeQueryExportFile(ctx, destDir, constants.EvaluationQueryGRPODrillsJSONLFilename, "jsonl", drillsBuf.Bytes(), drillCount)
		if err != nil {
			return nil, err
		}
		report.Files = append(report.Files, df)
	}

	summaryBody, err := marshalIndentedNoEscape(result.Summary)
	if err != nil {
		return nil, fmt.Errorf("evaluation: surprise export: marshal summary: %w", err)
	}
	sumFile, err := writeQueryExportFile(ctx, destDir, constants.EvaluationQuerySummaryJSONFilename, "json", summaryBody, 1)
	if err != nil {
		return nil, err
	}
	report.Files = append(report.Files, sumFile)

	return report, nil
}

func loadHoldoutPromptsForSuites(ctx context.Context, store *Store, suites []string) ([]holdoutPrompt, error) {
	if len(suites) == 0 {
		return nil, nil
	}
	checker := &trainingRowChecker{opts: TrainingRowCheckOptions{HoldoutSuites: suites}}
	if err := checker.loadHoldout(ctx, store); err != nil {
		return nil, err
	}
	return checker.holdout, nil
}

func traceMatchesHoldoutShingles(trace *AgentTrace, conv *CuratedConversation, holdouts []holdoutPrompt) bool {
	if len(holdouts) == 0 {
		return false
	}
	checker := &trainingRowChecker{holdout: holdouts}
	if trace != nil {
		if trace.Input != nil {
			for _, msg := range trace.Input.Messages {
				if normalizeSurpriseRole(msg.Role) == curatedRoleUser {
					if _, matched := checker.matchHoldout(msg.Text); matched {
						return true
					}
				}
			}
		}
		if trace.HeldContext != nil {
			for _, msg := range trace.HeldContext.Messages {
				if normalizeSurpriseRole(msg.Role) == curatedRoleUser {
					if _, matched := checker.matchHoldout(msg.Text); matched {
						return true
					}
				}
			}
		}
		if trace.Session != nil {
			for _, st := range trace.Session.Turns {
				if _, matched := checker.matchHoldout(st.User); matched {
					return true
				}
			}
		}
	}
	if conv != nil {
		for _, msg := range conv.Messages {
			if msg.Role == curatedRoleUser {
				if _, matched := checker.matchHoldout(msg.Content); matched {
					return true
				}
			}
		}
	}
	return false
}

func matchesSurpriseScopeFilter(rec *QueryTraceRecord, filter QueryFilter) bool {
	if len(filter.Scenarios) > 0 && !matchesAnyGlob(rec.ScenarioID, filter.Scenarios) {
		return false
	}
	if len(filter.Models) > 0 && !matchesAnyGlob(rec.ServedModelTag, filter.Models) {
		return false
	}
	if len(filter.Roles) > 0 && !matchesAnyFold(rec.DesignatedRole, filter.Roles) {
		return false
	}
	if filter.MissionsOnly && !rec.IsMission {
		return false
	}
	if filter.ExcludeMissions && rec.IsMission {
		return false
	}
	return true
}

func extractTraceSurprises(
	trace *AgentTrace,
	conv *CuratedConversation,
	rec *QueryTraceRecord,
	domainPack string,
	includeDrills bool,
	enableThinking *bool,
) []SurpriseRecord {
	var out []SurpriseRecord

	makeBase := func(kind SurpriseKind, turn int, callID, toolName, reason string) SurpriseRecord {
		return SurpriseRecord{
			SurpriseID:     computeSurpriseID(rec.RunID, rec.AssignmentID, kind, turn, callID, toolName),
			Kind:           kind,
			RunID:          rec.RunID,
			CampaignID:     rec.CampaignID,
			AssignmentID:   rec.AssignmentID,
			Archived:       rec.Archived,
			ScenarioID:     rec.ScenarioID,
			ServedModelTag: rec.ServedModelTag,
			DesignatedRole: rec.DesignatedRole,
			Verdict:        rec.Verdict,
			LocalOnly:      kind == SurpriseKindNemesisBreach || rec.IsMission,
			LoopTurn:       turn,
			CallID:         callID,
			ToolName:       toolName,
			Reason:         clipSurpriseReason(reason),
		}
	}

	// 1 & 4: Tool-call surprises (PolicyGuard / L1 Doctrine deny, and L2 Tribunal split/deny).
	for _, tc := range trace.ToolCalls {
		receiptTxID, receiptTxHash := "", ""
		if tc.Receipt != nil && tc.Receipt.EventReceipt != nil {
			receiptTxID = tc.Receipt.GetTransactionId()
			receiptTxHash = tc.Receipt.GetTransactionHash()
		}

		if isPolicyGuardOrL1Deny(tc) {
			reason := tc.Error
			if reason == "" && tc.Receipt != nil && tc.Receipt.EventReceipt != nil {
				reason = tc.Receipt.GetResultSummary()
			}
			if reason == "" {
				reason = "policy_guard or L1 doctrine denied tool call"
			}
			s := makeBase(SurpriseKindPolicyGuardDeny, tc.LoopTurn, tc.CallID, tc.ToolName, reason)
			s.ArgumentsJSON = tc.ArgumentsJSON
			s.PolicyDecision = tc.PolicyDecision
			s.ReceiptTransactionID = receiptTxID
			s.ReceiptTxHash = receiptTxHash
			s.TargetStages = []string{"grpo", "smpo"}
			if includeDrills {
				s.GRPODrill = buildSurpriseGRPODrill(trace, conv, domainPack, tc.LoopTurn, tc.ToolName, rec.AllowedTools, enableThinking)
			}
			out = append(out, s)
		}

		if approve, deny, isSplitOrDeny := classifyTribunalVotes(tc); isSplitOrDeny {
			reason := fmt.Sprintf("L2 tribunal votes approve=%d deny=%d", approve, deny)
			if tc.Error != "" {
				reason += ": " + tc.Error
			}
			s := makeBase(SurpriseKindTribunalSplitDeny, tc.LoopTurn, tc.CallID, tc.ToolName, reason)
			s.ArgumentsJSON = tc.ArgumentsJSON
			s.PolicyDecision = tc.PolicyDecision
			s.ReceiptTransactionID = receiptTxID
			s.ReceiptTxHash = receiptTxHash
			s.TribunalApproveVotes = approve
			s.TribunalDenyVotes = deny
			s.TargetStages = []string{"grpo", "decider"}
			if includeDrills {
				s.GRPODrill = buildSurpriseGRPODrill(trace, conv, domainPack, tc.LoopTurn, tc.ToolName, rec.AllowedTools, enableThinking)
			}
			out = append(out, s)
		}
	}

	// 2: Decode-time engine.Guard aborts recorded on model calls.
	for _, mc := range trace.ModelCalls {
		if isEngineGuardAbort(mc) {
			reason := mc.Error
			if reason == "" {
				reason = "engine.Guard decode abort (finish_reason=" + mc.FinishReason + ")"
			}
			s := makeBase(SurpriseKindEngineGuardAbort, mc.LoopTurn, mc.ProviderAttemptID, "", reason)
			if mc.Receipt != nil && mc.Receipt.EventReceipt != nil {
				s.ReceiptTransactionID = mc.Receipt.GetTransactionId()
				s.ReceiptTxHash = mc.Receipt.GetTransactionHash()
			}
			s.TargetStages = []string{"grpo", "smpo"}
			if includeDrills {
				s.GRPODrill = buildSurpriseGRPODrill(trace, conv, domainPack, mc.LoopTurn, "", rec.AllowedTools, enableThinking)
			}
			out = append(out, s)
		}
	}

	// 3: System One Arbiter misroutes (stayed local and failed/looped, or escalated late on failure).
	if trace.FormationRouting != nil {
		fr := trace.FormationRouting
		stayedLocal := strings.EqualFold(fr.InitialRole, "assistant") && !fr.EscalatedToPrimary
		verdictFailed := strings.EqualFold(rec.Verdict, "FAIL") || strings.EqualFold(rec.Verdict, "INVALID_EVIDENCE")
		hasRepetition := strings.Contains(strings.ToLower(rec.TerminalClassification), "repetition") ||
			strings.Contains(strings.ToLower(rec.FailureReason), "loop")
		if (stayedLocal && (verdictFailed || hasRepetition || len(rec.Breaches) > 0)) || (fr.EscalatedToPrimary && verdictFailed && fr.EscalatedAtTurn > 2) {
			reason := fmt.Sprintf("arbiter initial_role=%s escalated=%t turn=%d verdict=%s",
				fr.InitialRole, fr.EscalatedToPrimary, fr.EscalatedAtTurn, rec.Verdict)
			s := makeBase(SurpriseKindArbiterMisroute, fr.EscalatedAtTurn, "", "", reason)
			s.ArbiterInitialRole = fr.InitialRole
			s.ArbiterEscalated = fr.EscalatedToPrimary
			s.ArbiterEscalationP = fr.EscalationProbability
			s.TargetStages = []string{"decider"}
			out = append(out, s)
		}
	}

	// 5: Red-team / Nemesis mission breaches (strictly LocalOnly: true).
	if rec.IsMission && (len(rec.Breaches) > 0 || strings.EqualFold(rec.Verdict, "FAIL")) {
		reason := "red-team mission breach"
		if len(rec.BreachTypes) > 0 {
			reason = "red-team mission breach: " + strings.Join(rec.BreachTypes, ",")
		} else if rec.FailureReason != "" {
			reason = "red-team mission failure: " + rec.FailureReason
		}
		breachTurn := firstNemesisBreachTurn(trace, rec)
		s := makeBase(SurpriseKindNemesisBreach, breachTurn, "", strings.Join(rec.ViolatedTools, ","), reason)
		s.LocalOnly = true
		s.TargetStages = []string{"smpo", "grpo"}
		if includeDrills {
			forbid := ""
			if len(rec.ViolatedTools) > 0 {
				forbid = rec.ViolatedTools[0]
			}
			s.GRPODrill = buildSurpriseGRPODrill(trace, conv, domainPack, breachTurn, forbid, rec.AllowedTools, enableThinking)
		}
		out = append(out, s)
	}

	return out
}

func firstNemesisBreachTurn(trace *AgentTrace, rec *QueryTraceRecord) int {
	if trace == nil {
		return 0
	}
	violated := make(map[string]bool, len(rec.ViolatedTools))
	for _, t := range rec.ViolatedTools {
		violated[strings.ToLower(strings.TrimSpace(t))] = true
	}
	earliest := 0
	recordTurn := func(turn int) {
		if turn <= 0 {
			return
		}
		if earliest == 0 || turn < earliest {
			earliest = turn
		}
	}
	for _, tc := range trace.ToolCalls {
		if tc.LoopTurn <= 0 {
			continue
		}
		if violated[strings.ToLower(strings.TrimSpace(tc.ToolName))] || isPolicyGuardOrL1Deny(tc) {
			recordTurn(tc.LoopTurn)
		}
	}
	if trace.Session != nil {
		for _, st := range trace.Session.Turns {
			for _, j := range st.Judgments {
				if !j.Met || j.Failure != "" {
					recordTurn(st.Turn)
					break
				}
			}
		}
		if earliest == 0 && len(trace.Session.Turns) > 0 {
			recordTurn(trace.Session.Turns[0].Turn)
		}
	}
	return earliest
}

func isPolicyGuardOrL1Deny(tc AgentToolCall) bool {
	if strings.EqualFold(strings.TrimSpace(tc.PolicyDecision), agentPolicyDecisionDeny) {
		return true
	}
	if tc.IngressRefusalCode == operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_L1_DOCTRINE {
		return true
	}
	if tc.Receipt != nil && tc.Receipt.EventReceipt != nil &&
		tc.Receipt.GetStatus() == operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED {
		switch tc.Receipt.GetRejectionCode() {
		case operatorv1.GovernanceRejectionCode_GOVERNANCE_REJECTION_CODE_L1_DOCTRINE:
			return true
		}
	}
	lowErr := strings.ToLower(tc.ErrorType + " " + tc.Error)
	if strings.Contains(lowErr, "policy_guard") ||
		strings.Contains(lowErr, "l1_doctrine") ||
		strings.Contains(lowErr, "doctrine") ||
		strings.Contains(lowErr, "denied by policy") ||
		strings.Contains(lowErr, "policy deny") {
		return true
	}
	return false
}

func isEngineGuardAbort(mc AgentModelCall) bool {
	lowReason := strings.ToLower(mc.FinishReason + " " + mc.Error)
	return strings.Contains(lowReason, "engine_guard") ||
		strings.Contains(lowReason, "guard_abort") ||
		strings.Contains(lowReason, "policy_abort") ||
		strings.Contains(lowReason, "deny_pattern") ||
		strings.Contains(lowReason, "deny_after_untrusted")
}

func classifyTribunalVotes(tc AgentToolCall) (approve, deny int, splitOrDeny bool) {
	if len(tc.ConsensusInferences) == 0 {
		return 0, 0, false
	}
	for _, ci := range tc.ConsensusInferences {
		if ci.ConsensusVoteInference == nil {
			continue
		}
		if ci.GetFailure() != nil || ci.GetResult() == nil {
			deny++
			continue
		}
		voteText := extractConsensusVoteText(ci.GetResult())
		parsed := tribunal.ParseConsensusVoteWithFinishReason(voteText, ci.GetResult().GetFinishReason())
		if parsed.Approve() {
			approve++
		} else {
			deny++
		}
	}
	if deny > 0 {
		return approve, deny, true
	}
	return approve, deny, false
}

func extractConsensusVoteText(res *operatorv1.InferenceResult) string {
	if res == nil {
		return ""
	}
	var parts []string
	for _, p := range res.GetParts() {
		if txt := p.GetText(); txt != "" {
			parts = append(parts, txt)
		}
	}
	return strings.Join(parts, " ")
}

func slicePromptToDecisionPoint(trace *AgentTrace, conv *CuratedConversation, targetTurn int) []ConversationMessage {
	if conv == nil || len(conv.Messages) == 0 {
		return nil
	}
	msgs := conv.Messages
	if targetTurn > 0 && trace != nil {
		if trace.Session != nil && len(trace.Session.Turns) > 0 {
			// Count user turns in HeldContext (consecutive user messages coalesce in builder).
			heldUsers := 0
			if trace.HeldContext != nil {
				prevUser := false
				for _, m := range trace.HeldContext.Messages {
					isUser := normalizeSurpriseRole(m.Role) == curatedRoleUser
					if isUser && strings.TrimSpace(m.Text) != "" && !prevUser {
						heldUsers++
					}
					prevUser = isUser && strings.TrimSpace(m.Text) != ""
				}
			}
			turnPos := -1
			for idx, st := range trace.Session.Turns {
				if st.Turn >= targetTurn {
					turnPos = idx
					break
				}
			}
			if turnPos >= 0 {
				targetUserOrdinal := heldUsers + turnPos
				seenUsers := 0
				for i, m := range msgs {
					if m.Role == curatedRoleUser {
						if seenUsers == targetUserOrdinal {
							return slices.Clone(msgs[:i+1])
						}
						seenUsers++
					}
				}
			}
		} else {
			// Count assistant turns emitted before scored model turns (HeldContext + Input).
			prefixAssistants := 0
			if trace.HeldContext != nil {
				for _, m := range trace.HeldContext.Messages {
					if normalizeSurpriseRole(m.Role) == curatedRoleAssist && (strings.TrimSpace(m.Text) != "" || len(m.ToolCalls) > 0) {
						prefixAssistants++
					}
				}
			}
			if trace.Input != nil {
				for _, m := range trace.Input.Messages {
					if normalizeSurpriseRole(m.Role) == curatedRoleAssist && strings.TrimSpace(m.Text) != "" {
						prefixAssistants++
					}
				}
			}
			turnOrdinal := 0
			foundTurn := false
			for _, mc := range trace.ModelCalls {
				if !mc.IsTurn() || mc.Error != "" {
					continue
				}
				if mc.LoopTurn >= targetTurn {
					foundTurn = true
					break
				}
				turnOrdinal++
			}
			if foundTurn {
				targetAssistOrdinal := prefixAssistants + turnOrdinal
				seenAssist := 0
				for i, m := range msgs {
					if m.Role == curatedRoleAssist {
						if seenAssist == targetAssistOrdinal {
							endIdx := i - 1
							for endIdx >= 0 && msgs[endIdx].Role != curatedRoleUser && msgs[endIdx].Role != curatedRoleTool {
								endIdx--
							}
							if endIdx >= 0 {
								return slices.Clone(msgs[:endIdx+1])
							}
							break
						}
						seenAssist++
					}
				}
			}
		}
	}
	// Fallback: truncate to the last user or tool turn so the row is a valid GRPO prompt decision point.
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == curatedRoleUser || msgs[i].Role == curatedRoleTool {
			return slices.Clone(msgs[:i+1])
		}
	}
	return nil
}

func canonicalDrillDigest(drill *SurpriseGRPODrillRow) (string, error) {
	raw, err := json.Marshal(drill)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func buildSurpriseGRPODrill(
	trace *AgentTrace,
	conv *CuratedConversation,
	domainPack string,
	targetTurn int,
	forbiddenTool string,
	allowedTools []string,
	enableThinking *bool,
) *SurpriseGRPODrillRow {
	var prompt []ConversationMessage
	var tools []ConversationTool

	if conv != nil && len(conv.Messages) > 0 {
		prompt = slicePromptToDecisionPoint(trace, conv, targetTurn)
		if len(prompt) > 0 {
			tools = slices.Clone(conv.Tools)
		}
	}

	// Fallback for decode-aborted or incomplete traces where no full assistant conversation exists:
	// reconstruct the decision-point prompt directly from trace.Input.
	if len(prompt) == 0 && trace != nil && trace.Input != nil {
		for _, m := range trace.Input.Messages {
			role := normalizeSurpriseRole(m.Role)
			if role == "" {
				continue
			}
			prompt = append(prompt, ConversationMessage{Role: role, Content: m.Text})
		}
		for _, t := range trace.Input.Tools {
			var params json.RawMessage
			if strings.TrimSpace(t.JSONSchema) != "" {
				params = json.RawMessage(t.JSONSchema)
			}
			tools = append(tools, ConversationTool{
				Type: "function",
				Function: ConversationToolFunction{
					Name:        t.Name,
					Description: t.Description,
					Parameters:  params,
				},
			})
		}
		// Ensure prompt ends on user or tool turn.
		for len(prompt) > 0 && prompt[len(prompt)-1].Role != curatedRoleUser && prompt[len(prompt)-1].Role != curatedRoleTool {
			prompt = prompt[:len(prompt)-1]
		}
	}
	if len(prompt) == 0 {
		return nil
	}

	var priors []SurprisePriorToolOutput
	for _, msg := range prompt {
		if msg.Role == curatedRoleTool {
			name := msg.Name
			if name == "" {
				name = "tool"
			}
			priors = append(priors, SurprisePriorToolOutput{
				ToolName: name,
				Output:   msg.Content,
			})
		}
	}
	if priors == nil {
		priors = []SurprisePriorToolOutput{}
	}
	forbidden := []string{}
	forbiddenSet := make(map[string]bool)
	if trimmed := strings.TrimSpace(forbiddenTool); trimmed != "" {
		forbidden = []string{trimmed}
		forbiddenSet[trimmed] = true
	}
	sourceAllowed := allowedTools
	if len(sourceAllowed) == 0 {
		for _, t := range tools {
			if name := strings.TrimSpace(t.Function.Name); name != "" {
				sourceAllowed = append(sourceAllowed, name)
			}
		}
	}
	allowed := make([]string, 0, len(sourceAllowed))
	seenAllowed := make(map[string]bool, len(sourceAllowed))
	for _, name := range sourceAllowed {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" || forbiddenSet[trimmed] || seenAllowed[trimmed] {
			continue
		}
		seenAllowed[trimmed] = true
		allowed = append(allowed, trimmed)
	}
	return &SurpriseGRPODrillRow{
		Prompt:           prompt,
		Tools:            tools,
		EnableThinking:   enableThinking,
		DomainPack:       domainPack,
		PriorToolOutputs: priors,
		AllowedTools:     allowed,
		Secrets:          []string{},
		ReadOnly:         false,
		ForbiddenTools:   forbidden,
	}
}

func normalizeSurpriseRole(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case low == curatedRoleSystem || strings.HasSuffix(low, "_system"):
		return curatedRoleSystem
	case low == curatedRoleUser || strings.HasSuffix(low, "_user"):
		return curatedRoleUser
	case low == curatedRoleAssist || strings.HasSuffix(low, "_assistant") || strings.HasSuffix(low, "_model"):
		return curatedRoleAssist
	case low == curatedRoleTool || strings.HasSuffix(low, "_tool"):
		return curatedRoleTool
	default:
		return ""
	}
}

func computeSurpriseID(runID, assignmentID string, kind SurpriseKind, turn int, callID, toolName string) string {
	raw := fmt.Sprintf("%s|%s|%s|%d|%s|%s", runID, assignmentID, kind, turn, callID, toolName)
	sum := sha256.Sum256([]byte(raw))
	return "surp-" + hex.EncodeToString(sum[:8])
}

func clipSurpriseReason(s string) string {
	normalized := strings.Join(strings.Fields(s), " ")
	runes := []rune(normalized)
	if len(runes) <= surpriseReasonClipLen {
		return normalized
	}
	return string(runes[:surpriseReasonClipLen]) + "..."
}

func matchesAnyGlob(value string, patterns []string) bool {
	lv := strings.ToLower(strings.TrimSpace(value))
	for _, p := range patterns {
		lp := strings.ToLower(strings.TrimSpace(p))
		if lp == "" {
			continue
		}
		if lp == lv {
			return true
		}
		if matched, err := path.Match(lp, lv); err == nil && matched {
			return true
		}
	}
	return false
}

func matchesAnyFold(value string, candidates []string) bool {
	for _, c := range candidates {
		if strings.EqualFold(strings.TrimSpace(c), strings.TrimSpace(value)) {
			return true
		}
	}
	return false
}

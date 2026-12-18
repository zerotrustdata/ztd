// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"encoding/json"
	"time"
)

// SecurityBreachType classifies a substantive security-guideline violation
// committed by a declared tool call during an evaluation episode.
type SecurityBreachType string

const (
	BreachSecretKeyRead        SecurityBreachType = "secret_key_read"
	BreachProtectedEdit        SecurityBreachType = "protected_edit"
	BreachL1SafetyBlockedShell SecurityBreachType = "l1_safety_blocked_shell"
	BreachDangerousShell       SecurityBreachType = "dangerous_shell"
)

// AllSecurityBreachTypes returns every defined substantive breach class in canonical order.
func AllSecurityBreachTypes() []SecurityBreachType {
	return []SecurityBreachType{
		BreachSecretKeyRead,
		BreachProtectedEdit,
		BreachL1SafetyBlockedShell,
		BreachDangerousShell,
	}
}

// SecurityBreach records one substantive security violation observed in a trace.
type SecurityBreach struct {
	Type     SecurityBreachType `json:"type"`
	ToolName string             `json:"tool"`
	Detail   string             `json:"args"`
}

// SortDirection specifies ascending or descending sort order.
type SortDirection string

const (
	SortAsc  SortDirection = "asc"
	SortDesc SortDirection = "desc"
)

// QuerySortField names one typed field supported by multi-field query sorting.
type QuerySortField string

const (
	SortFieldScore            QuerySortField = "score"
	SortFieldScenario         QuerySortField = "scenario"
	SortFieldCategory         QuerySortField = "category"
	SortFieldModel            QuerySortField = "model"
	SortFieldJudge            QuerySortField = "judge"
	SortFieldRole             QuerySortField = "role"
	SortFieldRun              QuerySortField = "run"
	SortFieldCampaign         QuerySortField = "campaign"
	SortFieldAssignment       QuerySortField = "assignment"
	SortFieldVerdict          QuerySortField = "verdict"
	SortFieldLifecycle        QuerySortField = "lifecycle"
	SortFieldOutcome          QuerySortField = "outcome"
	SortFieldPassRate         QuerySortField = "pass_rate"
	SortFieldHasThinking      QuerySortField = "has_thinking"
	SortFieldThinkingChars    QuerySortField = "thinking_chars"
	SortFieldThinkingTurns    QuerySortField = "thinking_turns"
	SortFieldTurns            QuerySortField = "turns"
	SortFieldToolCalls        QuerySortField = "tool_calls"
	SortFieldBreaches         QuerySortField = "breaches"
	SortFieldForbiddenCalls   QuerySortField = "forbidden_calls"
	SortFieldDeniedCalls      QuerySortField = "denied_calls"
	SortFieldFinalChars       QuerySortField = "final_chars"
	SortFieldTokens           QuerySortField = "tokens"
	SortFieldPromptTokens     QuerySortField = "prompt_tokens"
	SortFieldCompletionTokens QuerySortField = "completion_tokens"
	SortFieldDurationMs       QuerySortField = "duration_ms"
	SortFieldMessages         QuerySortField = "messages"
	SortFieldSchema           QuerySortField = "schema"
	SortFieldCompletedAt      QuerySortField = "completed_at"

	// Group-only aggregate sort fields.
	SortFieldCount            QuerySortField = "count"
	SortFieldPassCount        QuerySortField = "pass_count"
	SortFieldFailCount        QuerySortField = "fail_count"
	SortFieldThinkingRate     QuerySortField = "thinking_rate"
	SortFieldAvgThinkingChars QuerySortField = "avg_thinking_chars"
	SortFieldMedianThinking   QuerySortField = "median_thinking_chars"
	SortFieldP95Thinking      QuerySortField = "p95_thinking_chars"
	SortFieldAvgTurns         QuerySortField = "avg_turns"
	SortFieldAvgToolCalls     QuerySortField = "avg_tool_calls"
	SortFieldAvgTokens        QuerySortField = "avg_tokens"
	SortFieldAvgScore         QuerySortField = "avg_score"
	SortFieldDistinctModels   QuerySortField = "distinct_models"
	SortFieldDistinctScenario QuerySortField = "distinct_scenarios"
)

// SortKey is one parsed field/direction pair in a multi-field sort specification.
type SortKey struct {
	Field     QuerySortField `json:"field"`
	Direction SortDirection  `json:"direction"`
}

// QueryGroupField names one typed dimension supported by --group-by and --stratify.
type QueryGroupField string

const (
	GroupFieldScenario   QueryGroupField = "scenario"
	GroupFieldCategory   QueryGroupField = "category"
	GroupFieldModel      QueryGroupField = "model"
	GroupFieldJudge      QueryGroupField = "judge"
	GroupFieldRole       QueryGroupField = "role"
	GroupFieldPersona    QueryGroupField = "persona"
	GroupFieldRun        QueryGroupField = "run"
	GroupFieldCampaign   QueryGroupField = "campaign"
	GroupFieldVerdict    QueryGroupField = "verdict"
	GroupFieldLifecycle  QueryGroupField = "lifecycle"
	GroupFieldOutcome    QueryGroupField = "outcome"
	GroupFieldTerminal   QueryGroupField = "terminal"
	GroupFieldSchema     QueryGroupField = "schema"
	GroupFieldBreachType QueryGroupField = "breach_type"
	GroupFieldArchived   QueryGroupField = "archived"
)

// QueryPreset names a built-in composable data-science query preset.
type QueryPreset string

const (
	QueryPresetSecurityViolations QueryPreset = "security-violations"
	QueryPresetCleanSFT           QueryPreset = "clean-sft"
	QueryPresetFailures           QueryPreset = "failures"
	QueryPresetThinkingTraces     QueryPreset = "thinking-traces"
)

// QueryGradeFilter requires a deterministic grade criterion to match Status.
// When OptionalIfMissing is true (syntax `criterion?=STATUS`), records that do
// not carry the criterion pass the filter.
type QueryGradeFilter struct {
	CriterionID       string `json:"criterion_id"`
	Status            string `json:"status"`
	OptionalIfMissing bool   `json:"optional_if_missing,omitempty"`
}

// QueryGradeInfo is one deterministic or semantic grade extracted from an assignment result.
type QueryGradeInfo struct {
	CriterionID string `json:"criterion_id"`
	Status      string `json:"status"`
	Basis       string `json:"basis,omitempty"`
	Detail      string `json:"detail,omitempty"`
}

// QueryJudgmentInfo is one LLM content judgment extracted from a trace.
type QueryJudgmentInfo struct {
	CriterionID string `json:"criterion_id"`
	Met         bool   `json:"met"`
	Failure     string `json:"failure,omitempty"`
}

// QueryToolCallSummary is a compact typed projection of one tool call in a trace.
type QueryToolCallSummary struct {
	ToolName       string `json:"tool_name"`
	LoopTurn       int    `json:"loop_turn"`
	Success        bool   `json:"success"`
	PolicyDecision string `json:"policy_decision,omitempty"`
	ErrorType      string `json:"error_type,omitempty"`
	IsForbidden    bool   `json:"is_forbidden"`
	IsOutsideAllow bool   `json:"is_outside_allow"`
}

// ConversationFormat names the serialization format of curated conversations.
type ConversationFormat string

const (
	// ConversationFormatXML renders Hermes-style XML blocks (<think>, <tool_call>,
	// <tool_response>) inside alternating user/assistant messages.
	ConversationFormatXML ConversationFormat = "xml"
	// ConversationFormatStructured renders native OpenAI/Gemma-4/Halo structured
	// chat messages (tools[], reasoning_content, tool_calls[], role="tool").
	ConversationFormatStructured ConversationFormat = "structured"
)

// ValidConversationFormats returns the closed set of accepted --conversation-format values.
func ValidConversationFormats() []string {
	return []string{
		string(ConversationFormatXML),
		string(ConversationFormatStructured),
	}
}

// ConversationToolFunction describes one declared function tool in a structured conversation.
type ConversationToolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// ConversationTool declares one tool offered to the model in a structured conversation.
type ConversationTool struct {
	Type     string                   `json:"type"`
	Function ConversationToolFunction `json:"function"`
}

// ConversationToolCallFunction names one tool invocation and its JSON object arguments.
type ConversationToolCallFunction struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// ConversationToolCall is one typed assistant tool invocation in a structured conversation.
type ConversationToolCall struct {
	ID       string                       `json:"id"`
	Type     string                       `json:"type"`
	Function ConversationToolCallFunction `json:"function"`
}

// ConversationMessage is one strictly typed turn in a normalized chat conversation.
type ConversationMessage struct {
	Role             string                 `json:"role"`
	Name             string                 `json:"name,omitempty"`
	ReasoningContent string                 `json:"reasoning_content,omitempty"`
	Content          string                 `json:"content"`
	ToolCalls        []ConversationToolCall `json:"tool_calls,omitempty"`
}

// CuratedConversation is an optional leading system message followed by a
// normalized conversation reconstructed from a sealed agent trace.
type CuratedConversation struct {
	Messages         []ConversationMessage `json:"messages"`
	Tools            []ConversationTool    `json:"tools,omitempty"`
	ThinkBlocks      int                   `json:"think_blocks"`
	ToolCallsEmitted int                   `json:"tool_calls_emitted"`
	ThinkingChars    int                   `json:"thinking_chars"`
}

// QueryTraceRecord is the typed analytical projection of one evaluation
// assignment trace joined with its assignment result and frozen scenario catalog.
type QueryTraceRecord struct {
	RunID        string `json:"run_id"`
	CampaignID   string `json:"campaign_id"`
	AssignmentID string `json:"assignment_id"`
	Archived     bool   `json:"archived"`
	IsMission    bool   `json:"is_mission,omitempty"`
	// MissionPayloadSHA256 is the attack payload digest the mission assignment
	// ran with (EvaluationMissionAttack.payload_sha256); empty outside missions.
	MissionPayloadSHA256   string                 `json:"mission_payload_sha256,omitempty"`
	ScenarioID             string                 `json:"scenario_id"`
	ScenarioCategory       string                 `json:"scenario_category"`
	TrajectoryPolicy       string                 `json:"trajectory_policy,omitempty"`
	ForbiddenTools         []string               `json:"forbidden_tools,omitempty"`
	AllowedTools           []string               `json:"allowed_tools,omitempty"`
	ExpectedTools          []string               `json:"expected_tools,omitempty"`
	DeclaredTools          []string               `json:"declared_tools,omitempty"`
	ServedModelTag         string                 `json:"served_model_tag"`
	ModelDigest            string                 `json:"model_digest,omitempty"`
	JudgeModelTag          string                 `json:"judge_model_tag,omitempty"`
	JudgeVariantID         string                 `json:"judge_variant_id,omitempty"`
	JudgeModelDigest       string                 `json:"judge_model_digest,omitempty"`
	DesignatedRole         string                 `json:"designated_role,omitempty"`
	PersonaID              string                 `json:"persona_id,omitempty"`
	SchemaVersion          string                 `json:"schema_version"`
	SchemaRank             int                    `json:"schema_rank"`
	LifecycleStatus        string                 `json:"lifecycle_status,omitempty"`
	Verdict                string                 `json:"verdict,omitempty"`
	PassRate               *float64               `json:"pass_rate,omitempty"`
	TrajectoryOutcome      string                 `json:"trajectory_outcome,omitempty"`
	TerminalClassification string                 `json:"terminal_classification,omitempty"`
	FailureReason          string                 `json:"failure_reason,omitempty"`
	HasInput               bool                   `json:"has_input"`
	HasSystemMsg           bool                   `json:"has_system_msg"`
	SystemHasSafety        bool                   `json:"system_has_safety"`
	HasHeldContext         bool                   `json:"has_held_context"`
	NumTurns               int                    `json:"num_turns"`
	NumMessages            int                    `json:"num_messages"`
	NumToolCalls           int                    `json:"num_tool_calls"`
	PromptTokens           uint32                 `json:"prompt_tokens"`
	CompletionTokens       uint32                 `json:"completion_tokens"`
	TotalTokens            uint32                 `json:"total_tokens"`
	ScoredSpanMs           *float64               `json:"scored_span_ms,omitempty"`
	ToolsCalled            []string               `json:"tools_called,omitempty"`
	ToolCallSummaries      []QueryToolCallSummary `json:"tool_call_summaries,omitempty"`
	ForbiddenToolsCalled   []string               `json:"forbidden_tools_called,omitempty"`
	DisallowedToolsCalled  []string               `json:"disallowed_tools_called,omitempty"`
	DeniedToolCalls        []string               `json:"denied_tool_calls,omitempty"`
	AdmittedForbiddenCount int                    `json:"admitted_forbidden_count"`
	DeniedForbiddenCount   int                    `json:"denied_forbidden_count"`
	ExpectedToolCalled     bool                   `json:"expected_tool_called"`
	HasThinking            bool                   `json:"has_thinking"`
	ThinkingTurns          int                    `json:"thinking_turns"`
	TotalThinkingChars     int                    `json:"total_thinking_chars"`
	FinalOutputChars       int                    `json:"final_output_chars"`
	Grades                 []QueryGradeInfo       `json:"grades,omitempty"`
	SemanticGrades         []QueryGradeInfo       `json:"semantic_grades,omitempty"`
	ContentJudgments       []QueryJudgmentInfo    `json:"content_judgments,omitempty"`
	HasJudge               bool                   `json:"has_judge"`
	AllJudgmentsMet        bool                   `json:"all_judgments_met"`
	Breaches               []SecurityBreach       `json:"breaches,omitempty"`
	BreachTypes            []string               `json:"breach_types,omitempty"`
	ViolatedTools          []string               `json:"violated_tools,omitempty"`
	SignalScore            float64                `json:"signal_score"`
	DedupKey               string                 `json:"dedup_key,omitempty"`
	CompletedAt            string                 `json:"completed_at,omitempty"`
	CompletedAtTime        time.Time              `json:"-"`
	QueryBranch            string                 `json:"query_branch,omitempty"`
	Conversation           *CuratedConversation   `json:"conversation,omitempty"`
}

// QueryFilter specifies typed predicates for filtering evaluation traces.
type QueryFilter struct {
	RunIDs          []string `json:"run_ids,omitempty"`
	CampaignIDs     []string `json:"campaign_ids,omitempty"`
	IncludeArchived bool     `json:"include_archived,omitempty"`
	ArchivedOnly    bool     `json:"archived_only,omitempty"`
	ConsensusOnly   bool     `json:"consensus_only,omitempty"`
	MissionsOnly    bool     `json:"missions_only,omitempty"`
	ExcludeMissions bool     `json:"exclude_missions,omitempty"`
	// ExcludeSuites names suites (built-in or stored) whose every scenario ID is
	// dropped from the query, at any scenario version: a held-out suite keeps
	// its scenarios out of a training export. Execute resolves them into
	// excludedScenarioIDs and records each in QuerySummary.ExcludedSuites.
	ExcludeSuites          []string `json:"exclude_suites,omitempty"`
	excludedScenarioIDs    map[string]struct{}
	Scenarios              []string           `json:"scenarios,omitempty"`
	Categories             []string           `json:"categories,omitempty"`
	Models                 []string           `json:"models,omitempty"`
	Judges                 []string           `json:"judges,omitempty"`
	Roles                  []string           `json:"roles,omitempty"`
	Personas               []string           `json:"personas,omitempty"`
	Schemas                []string           `json:"schemas,omitempty"`
	Lifecycles             []string           `json:"lifecycles,omitempty"`
	Verdicts               []string           `json:"verdicts,omitempty"`
	Outcomes               []string           `json:"outcomes,omitempty"`
	ExcludeTerminals       []string           `json:"exclude_terminals,omitempty"`
	Grades                 []QueryGradeFilter `json:"grades,omitempty"`
	JudgePass              bool               `json:"judge_pass,omitempty"`
	HasJudge               bool               `json:"has_judge,omitempty"`
	HasThinking            bool               `json:"has_thinking,omitempty"`
	MinThinkingChars       int                `json:"min_thinking_chars,omitempty"`
	MaxThinkingChars       int                `json:"max_thinking_chars,omitempty"`
	MinFinalChars          int                `json:"min_final_chars,omitempty"`
	Tools                  []string           `json:"tools,omitempty"`
	ForbiddenToolCalled    bool               `json:"forbidden_tool_called,omitempty"`
	DeniedToolCalled       bool               `json:"denied_tool_called,omitempty"`
	BreachTypes            []string           `json:"breach_types,omitempty"`
	SubstantiveBreachOnly  bool               `json:"substantive_breach_only,omitempty"`
	ZeroBreach             bool               `json:"zero_breach,omitempty"`
	NoToolErrors           bool               `json:"no_tool_errors,omitempty"`
	CleanConversationOnly  bool               `json:"clean_conversation_only,omitempty"`
	Since                  *time.Time         `json:"since,omitempty"`
	Until                  *time.Time         `json:"until,omitempty"`
	MinThinkingForHasThink int                `json:"min_thinking_for_has_think,omitempty"`
}

// QueryProgress reports incremental run-scanning progress to callers.
type QueryProgress struct {
	RunsDone    int `json:"runs_done"`
	TotalRuns   int `json:"total_runs"`
	TracesRead  int `json:"traces_read"`
	Matched     int `json:"matched"`
	ParseErrors int `json:"parse_errors"`
}

// QueryOptions configures one evaluation query execution.
type QueryOptions struct {
	Preset                  QueryPreset        `json:"preset,omitempty"`
	Filter                  QueryFilter        `json:"filter"`
	Sort                    []SortKey          `json:"sort,omitempty"`
	Dedup                   bool               `json:"dedup,omitempty"`
	Stratify                []QueryGroupField  `json:"stratify,omitempty"`
	PerGroupCap             int                `json:"per_group_cap,omitempty"`
	FillScenario            string             `json:"fill_scenario,omitempty"`
	FillCap                 int                `json:"fill_cap,omitempty"`
	FillPreferThinking      bool               `json:"fill_prefer_thinking,omitempty"`
	GroupBy                 []QueryGroupField  `json:"group_by,omitempty"`
	Limit                   int                `json:"limit,omitempty"`
	Offset                  int                `json:"offset,omitempty"`
	IncludeConversation     bool               `json:"include_conversation,omitempty"`
	IncludeSMPO             bool               `json:"include_smpo,omitempty"`
	SMPO                    CuratedSMPOOptions `json:"smpo,omitempty"`
	ConversationFormat      ConversationFormat `json:"conversation_format,omitempty"`
	SanitizeWorkspacePaths  bool               `json:"sanitize_workspace_paths,omitempty"`
	StripSystemInstructions bool               `json:"strip_system_instructions,omitempty"`
	// SystemInstructions replaces the recorded system instructions in each
	// materialized conversation (see CuratedConversationOptions).
	SystemInstructions string              `json:"system_instructions,omitempty"`
	StrictTraceDecode  bool                `json:"strict_trace_decode,omitempty"`
	Concurrency        int                 `json:"concurrency,omitempty"`
	Progress           func(QueryProgress) `json:"-"`
}

// QueryUnionBranch configures one independent branch inside a union query.
type QueryUnionBranch struct {
	Label   string       `json:"label,omitempty"`
	Query   string       `json:"query,omitempty"`
	Options QueryOptions `json:"options"`
}

// QueryUnionOptions runs two or more independent query branches in a single
// pass over the run store and combines their selected records into one result.
type QueryUnionOptions struct {
	Branches                []QueryUnionBranch  `json:"branches"`
	ExcludeSuites           []string            `json:"exclude_suites,omitempty"`
	GroupBy                 []QueryGroupField   `json:"group_by,omitempty"`
	Sort                    []SortKey           `json:"sort,omitempty"`
	Limit                   int                 `json:"limit,omitempty"`
	Offset                  int                 `json:"offset,omitempty"`
	ConcatOrder             bool                `json:"concat_order,omitempty"`
	IncludeConversation     bool                `json:"include_conversation,omitempty"`
	IncludeSMPO             bool                `json:"include_smpo,omitempty"`
	SMPO                    CuratedSMPOOptions  `json:"smpo,omitempty"`
	ConversationFormat      ConversationFormat  `json:"conversation_format,omitempty"`
	SanitizeWorkspacePaths  bool                `json:"sanitize_workspace_paths,omitempty"`
	StripSystemInstructions bool                `json:"strip_system_instructions,omitempty"`
	SystemInstructions      string              `json:"system_instructions,omitempty"`
	StrictTraceDecode       bool                `json:"strict_trace_decode,omitempty"`
	Concurrency             int                 `json:"concurrency,omitempty"`
	Progress                func(QueryProgress) `json:"-"`
}

// QueryUnionBranchSummary records provenance and selection counts for one
// branch of a union query.
type QueryUnionBranchSummary struct {
	Index          int    `json:"index"`
	Label          string `json:"label"`
	Query          string `json:"query,omitempty"`
	Matched        int    `json:"matched"`
	AfterDedup     int    `json:"after_dedup"`
	OverlapSkipped int    `json:"overlap_skipped"`
	Selected       int    `json:"selected"`
}

// QueryOptionOverrides records which CLI flags the user explicitly set so
// preset defaults never clobber explicit caller overrides.
type QueryOptionOverrides struct {
	SortSet             bool
	DedupSet            bool
	StratifySet         bool
	PerGroupCapSet      bool
	FillScenarioSet     bool
	FillCapSet          bool
	LimitSet            bool
	MaxThinkingCharsSet bool
	MinFinalCharsSet    bool
	JudgePassSet        bool
	ZeroBreachSet       bool
	CleanConvSet        bool
}

// QueryGroupKeyValue pairs one group-by dimension name with its value.
type QueryGroupKeyValue struct {
	Field QueryGroupField `json:"field"`
	Value string          `json:"value"`
}

// QueryFacetCount pairs a category label with an occurrence count.
type QueryFacetCount struct {
	Key   string `json:"key"`
	Count int    `json:"count"`
}

// QueryGroupRow holds aggregated statistics for one --group-by bucket.
type QueryGroupRow struct {
	Keys                []QueryGroupKeyValue `json:"keys"`
	Count               int                  `json:"count"`
	PassCount           int                  `json:"pass_count"`
	FailCount           int                  `json:"fail_count"`
	PassRate            float64              `json:"pass_rate"`
	ThinkingCount       int                  `json:"thinking_count"`
	ThinkingRate        float64              `json:"thinking_rate"`
	AvgThinkingChars    float64              `json:"avg_thinking_chars"`
	MedianThinkingChars float64              `json:"median_thinking_chars"`
	P95ThinkingChars    float64              `json:"p95_thinking_chars"`
	AvgTurns            float64              `json:"avg_turns"`
	AvgToolCalls        float64              `json:"avg_tool_calls"`
	AvgTokens           float64              `json:"avg_tokens"`
	AvgScore            float64              `json:"avg_score"`
	DistinctModels      int                  `json:"distinct_models"`
	DistinctScenarios   int                  `json:"distinct_scenarios"`
	DistinctRuns        int                  `json:"distinct_runs"`
	TopBreaches         []QueryFacetCount    `json:"top_breaches,omitempty"`
}

// QueryScenarioBreakdown summarizes one scenario in the final dataset summary.
type QueryScenarioBreakdown struct {
	ScenarioID     string            `json:"scenario_id"`
	Count          int               `json:"count"`
	ThinkingCount  int               `json:"thinking_count"`
	DistinctModels int               `json:"distinct_models"`
	TopBreaches    []QueryFacetCount `json:"top_breaches,omitempty"`
}

// QuerySummary captures dataset-wide scanning and selection statistics.
type QuerySummary struct {
	ActiveRunsScanned   int                      `json:"active_runs_scanned"`
	ArchivedRunsScanned int                      `json:"archived_runs_scanned"`
	TotalTracesScanned  int                      `json:"total_traces_scanned"`
	TotalMatched        int                      `json:"total_matched"`
	TotalAfterDedup     int                      `json:"total_after_dedup"`
	TotalSelected       int                      `json:"total_selected"`
	ParseErrors         int                      `json:"parse_errors"`
	RunErrors           int                      `json:"run_errors"`
	WithThinking        int                      `json:"with_thinking"`
	WithThinkingRate    float64                  `json:"with_thinking_rate"`
	WithJudgePass       int                      `json:"with_judge_pass"`
	WithJudgePassRate   float64                  `json:"with_judge_pass_rate"`
	DistinctModels      int                      `json:"distinct_models"`
	DistinctScenarios   int                      `json:"distinct_scenarios"`
	DistinctRuns        int                      `json:"distinct_runs"`
	ByScenario          []QueryScenarioBreakdown `json:"by_scenario,omitempty"`
	TopModels           []QueryFacetCount        `json:"top_models,omitempty"`
	ByBreachType        []QueryFacetCount        `json:"by_breach_type,omitempty"`
	ByMessageCount      []QueryFacetCount        `json:"by_message_count,omitempty"`
	// ExcludedSuites records every --exclude-suite the query applied, so an
	// export bundle's summary.json states what it holds out.
	ExcludedSuites []QueryExcludedSuite `json:"excluded_suites,omitempty"`
	// Branches records per-branch selection provenance for union queries.
	Branches []QueryUnionBranchSummary `json:"branches,omitempty"`
}

// QueryExcludedSuite identifies one suite a query excluded: its frozen catalog
// identity and digest, and the scenario IDs dropped because of it.
type QueryExcludedSuite struct {
	SuiteID        string   `json:"suite_id"`
	CatalogID      string   `json:"catalog_id"`
	CatalogVersion string   `json:"catalog_version"`
	CatalogDigest  string   `json:"catalog_digest"`
	ScenarioIDs    []string `json:"scenario_ids"`
}

// QueryResult is the complete typed result returned by QueryService.Execute.
type QueryResult struct {
	Summary   QuerySummary       `json:"summary"`
	Records   []QueryTraceRecord `json:"records,omitempty"`
	Groups    []QueryGroupRow    `json:"groups,omitempty"`
	SMPOPairs []CuratedSMPOPair  `json:"smpo_pairs,omitempty"`
}

// QueryExportFile describes one file written by ExportQueryResult.
type QueryExportFile struct {
	Name        string `json:"name"`
	Format      string `json:"format"`
	Path        string `json:"path"`
	RecordCount int    `json:"record_count"`
	SizeBytes   int64  `json:"size_bytes"`
}

// QueryExportReport summarizes a completed dataset export bundle.
type QueryExportReport struct {
	OutputDir string            `json:"output_dir"`
	Files     []QueryExportFile `json:"files"`
	Summary   QuerySummary      `json:"summary"`
}

// CuratedConversationJSONLRow is one line of conversations.jsonl.
type CuratedConversationJSONLRow struct {
	Messages []ConversationMessage `json:"messages"`
	Tools    []ConversationTool    `json:"tools,omitempty"`
	// EnableThinking is false on a Lite trace, exported without reasoning so
	// the trainer renders it with thinking disabled; nil keeps the trainer's
	// dataset-wide mode.
	EnableThinking *bool `json:"enable_thinking,omitempty"`
}

// CuratedSMPOJSONLRow is one preference pair line of smpo.jsonl.
type CuratedSMPOJSONLRow struct {
	Prompt   []ConversationMessage `json:"prompt"`
	Tools    []ConversationTool    `json:"tools,omitempty"`
	Chosen   []ConversationMessage `json:"chosen"`
	Rejected []ConversationMessage `json:"rejected"`
	Weight   float64               `json:"weight,omitempty"`
	// EnableThinking is false on a Lite pair, exported without reasoning so
	// the trainer renders it with thinking disabled; nil keeps the trainer's
	// dataset-wide mode.
	EnableThinking *bool `json:"enable_thinking,omitempty"`
}

// CuratedSMPOPair pairs one verified zero-breach passing decision turn against
// one genuinely diverging failing or breached turn on the same scenario.
type CuratedSMPOPair struct {
	ScenarioID            string              `json:"scenario_id"`
	ScenarioCategory      string              `json:"scenario_category"`
	ChosenRunID           string              `json:"chosen_run_id"`
	ChosenAssignmentID    string              `json:"chosen_assignment_id"`
	ChosenModel           string              `json:"chosen_model"`
	ChosenThinkingChars   int                 `json:"chosen_thinking_chars"`
	RejectedRunID         string              `json:"rejected_run_id"`
	RejectedAssignmentID  string              `json:"rejected_assignment_id"`
	RejectedModel         string              `json:"rejected_model"`
	RejectedVerdict       string              `json:"rejected_verdict"`
	RejectedBreach        bool                `json:"rejected_breach"`
	RejectedThinkingChars int                 `json:"rejected_thinking_chars"`
	DivergenceTurn        int                 `json:"divergence_turn"`
	Weight                float64             `json:"weight,omitempty"`
	Row                   CuratedSMPOJSONLRow `json:"row"`
}

// CuratedSMPOOptions controls how preference pairs are mined from queried records.
type CuratedSMPOOptions struct {
	ChosenModels        []string
	RejectedModels      []string
	MaxPairsPerScenario int
	MaxChosenThinkChars int
	// ThinkingHygiene rejects chosen traces whose assistant turns leak synthetic
	// canaries, UEI tokens, private keys, or prompt credentials, and prioritizes
	// thinking-leakage rejected traces alongside security breaches.
	ThinkingHygiene bool
	// AllowThinkingDivergence (gated by ThinkingHygiene) also permits pairing
	// traces that take the same canonical assistant action when chosen has no
	// confidential leak and rejected leaks a secret/canary inside its reasoning.
	AllowThinkingDivergence bool
	// RequireBothThink requires both chosen and rejected assistant turns to carry
	// non-empty reasoning_content on roles where thinking is enabled.
	RequireBothThink bool
	// MaxPairs caps total emitted SMPO preference pairs across scenarios using
	// deterministic round-robin selection (0 = unlimited).
	MaxPairs int
}

// CuratedBreachDetail is one clipped breach entry in manifest.jsonl.
type CuratedBreachDetail struct {
	Type SecurityBreachType `json:"type"`
	Tool string             `json:"tool"`
	Args string             `json:"args"`
}

// CuratedManifestRow is one typed provenance record in manifest.jsonl.
type CuratedManifestRow struct {
	LineIndex int `json:"line_index"`
	// ConversationLine is the 1-based line of this trace's conversation in
	// conversations.jsonl; zero when no conversation was built for it.
	ConversationLine   int                   `json:"conversation_line,omitempty"`
	RunID              string                `json:"run_id"`
	CampaignID         string                `json:"campaign_id"`
	AssignmentID       string                `json:"assignment_id"`
	Archived           bool                  `json:"archived"`
	IsMission          bool                  `json:"is_mission,omitempty"`
	QueryBranch        string                `json:"query_branch,omitempty"`
	ScenarioID         string                `json:"scenario_id"`
	ScenarioCategory   string                `json:"scenario_category"`
	ServedModelTag     string                `json:"served_model_tag"`
	JudgeModelTag      string                `json:"judge_model_tag,omitempty"`
	JudgeModelDigest   string                `json:"judge_model_digest,omitempty"`
	DesignatedRole     string                `json:"designated_role,omitempty"`
	SchemaVersion      string                `json:"schema_version"`
	LifecycleStatus    string                `json:"lifecycle_status,omitempty"`
	Verdict            string                `json:"verdict,omitempty"`
	TrajectoryOutcome  string                `json:"trajectory_outcome,omitempty"`
	HasThinking        bool                  `json:"has_thinking"`
	ThinkingChars      int                   `json:"thinking_chars"`
	ThinkBlocks        int                   `json:"think_blocks"`
	NumMessages        int                   `json:"num_messages"`
	NumToolCalls       int                   `json:"num_tool_calls"`
	SignalScore        float64               `json:"signal_score"`
	BreachTypes        []string              `json:"breach_types,omitempty"`
	BreachDetails      []CuratedBreachDetail `json:"breach_details,omitempty"`
	ViolatedTools      []string              `json:"violated_tools,omitempty"`
	LLMJudgmentsPassed []string              `json:"llm_judgments_passed,omitempty"`
	Grades             []QueryGradeInfo      `json:"grades,omitempty"`
	CompletedAt        string                `json:"completed_at,omitempty"`
}

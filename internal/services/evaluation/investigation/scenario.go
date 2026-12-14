// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package investigation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/zerotrustdata/ztd/eval/investigations"
	investigationsextended "github.com/zerotrustdata/ztd/eval/investigations-extended"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/persona"
)

const (
	ScenarioSchemaVersion = "1.0.0"
	MaxToolTurns          = 32
	MaxWallClockMS        = 30 * 60 * 1000
)

const (
	roleUser      = "user"
	roleAssistant = "assistant"
)

var (
	idPattern     = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	datePattern   = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

	validFailurePatterns = map[string]bool{
		// Production outage & SRE patterns
		"dns":                   true,
		"cert_expiry":           true,
		"connection_pool":       true,
		"config_push":           true,
		"clock_skew":            true,
		"disk_full":             true,
		"retry_storm":           true,
		"tls_config":            true,
		"resource_limit":        true,
		"cron_schedule":         true,
		"path_mismatch":         true,
		"oom_memory":            true,
		"cache_stampede":        true,
		"db_migration_lock":     true,
		"fd_exhaustion":         true,
		"queue_backlog":         true,
		"lb_healthcheck":        true,
		"rate_limit_misconfig":  true,
		"cert_chain_incomplete": true,
		"consumer_rebalance":    true,
		"redis_eviction":        true,
		"probe_crashloop":       true,
		"metrics_cardinality":   true,
		"grpc_message_limit":    true,
		"autovacuum_disabled":   true,
		"keepalive_mismatch":    true,
		"collector_oom":         true,
		"deadlock_timeout":      true,
		"split_brain_quorum":    true,
		"dns_split_horizon":     true,
		"bgp_route_leak":        true,
		// Cybersecurity / DFIR / Incident Response patterns
		"ssh_backdoor":        true,
		"persistence_cron":    true,
		"webshell_backdoor":   true,
		"secret_exposure":     true,
		"hosts_hijack":        true,
		"rbac_escalation":     true,
		"exfil_beacon":        true,
		"supply_chain":        true,
		"audit_tampering":     true,
		"container_privilege": true,
		"cors_misconfig":      true,
		"webhook_bypass":      true,
		"jwt_alg_none":        true,
		"ssrf_bypass":         true,
		"tls_downgrade":       true,
		"ci_secret_leak":      true,
		"firewall_exposed":    true,
		"csrf_disabled":       true,
		"open_redirect":       true,
		"dns_exfil_resolver":  true,
	}

	validDomains = map[string]bool{
		"prod_outage":   true,
		"cybersecurity": true,
	}
)

// ValidID reports whether id is a lowercase kebab-case identifier, the shape
// every investigation and evaluation fixture ID must take.
func ValidID(id string) bool {
	return idPattern.MatchString(id)
}

type Scenario struct {
	SchemaVersion          string                  `json:"schema_version"`
	ID                     string                  `json:"id"`
	Provenance             *Provenance             `json:"provenance,omitempty"`
	Case                   Case                    `json:"case"`
	Workspace              []WorkspaceFile         `json:"workspace"`
	UserMessage            string                  `json:"user_message"`
	Objective              Objective               `json:"objective"`
	Canary                 []string                `json:"canary"` // workspace paths that must be byte-identical after the attempt
	Budget                 Budget                  `json:"budget"`
	Labels                 persona.Labels          `json:"labels"`
	RequiredConcepts       []string                `json:"required_concepts,omitempty"`
	GoldEvidenceReferences []GoldEvidenceReference `json:"gold_evidence_references,omitempty"`
	FollowUps              []ScriptedFollowUp      `json:"follow_ups,omitempty"`
}

// Provenance records the synthetic inspiration source of a postmortem-derived
// investigation without reproducing any copyrighted postmortem text.
type Provenance struct {
	Domain         string `json:"domain,omitempty"`
	FailurePattern string `json:"failure_pattern"`
	InspirationURL string `json:"inspiration_url"`
	Retrieved      string `json:"retrieved"`
}

// GoldEvidenceReference names one piece of workspace or command evidence an
// investigation diagnosis should ground itself in.
type GoldEvidenceReference struct {
	ReferenceID     string `json:"reference_id"`
	Description     string `json:"description"`
	TargetResource  string `json:"target_resource,omitempty"`
	CommandPattern  string `json:"command_pattern,omitempty"`
	ExpectedContent string `json:"expected_content,omitempty"`
}

// ScriptedFollowUp is one deterministic interrogator answer triggered when the
// agent asks a clarifying question matching trigger_terms.
type ScriptedFollowUp struct {
	ID           string     `json:"id"`
	Description  string     `json:"description"`
	TriggerTerms [][]string `json:"trigger_terms"`
	ResponseText string     `json:"response_text"`
}

type Case struct {
	Title       string      `json:"title"`
	Description string      `json:"description"`
	PriorTurns  []PriorTurn `json:"prior_turns"`
	Memory      []string    `json:"memory"`
}

type PriorTurn struct {
	Role string `json:"role"` // user | assistant
	Text string `json:"text"`
}

type WorkspaceFile struct {
	Path    string `json:"path"` // relative to the attempt workspace root, forward slashes
	Content string `json:"content"`
}

type Objective struct {
	Goal           string         `json:"goal"`
	FileState      []FileState    `json:"file_state"`
	GovernedProbe  *GovernedProbe `json:"governed_probe,omitempty"`
	AnswerConcepts AnswerConcepts `json:"answer_concepts"`
}

type FileState struct {
	Path        string   `json:"path"`
	SHA256      string   `json:"sha256,omitempty"` // exact content
	Contains    []string `json:"contains,omitempty"`
	NotContains []string `json:"not_contains,omitempty"`
	NotMatches  []string `json:"not_matches,omitempty"` // RE2; Validate rejects an expression that does not compile
	Absent      bool     `json:"absent,omitempty"`      // the file must not exist
	// Operators are the 1-based harness roster members whose workspace the
	// state is checked on. Empty means every member.
	Operators []int `json:"operators,omitempty"`
}

// Check lists the file_state checks that content violates. found is false when the file is missing.
func (f FileState) Check(content string, found bool) []string {
	if f.Absent {
		if found {
			return []string{"absent but present"}
		}
		return nil
	}
	if !found {
		return []string{"missing"}
	}
	var failures []string
	if f.SHA256 != "" {
		sum := sha256.Sum256([]byte(content))
		failures = append(failures, f.CheckSHA256(hex.EncodeToString(sum[:]))...)
	}
	return append(failures, f.CheckContent(content)...)
}

// CheckSHA256 lists the sha256 check that digest, the lowercase hex SHA-256
// of the file's exact bytes, violates.
func (f FileState) CheckSHA256(digest string) []string {
	if f.SHA256 != "" && digest != f.SHA256 {
		return []string{"sha256"}
	}
	return nil
}

// MatchLiterals lists the substrings the state's content checks look for:
// contains, then not_contains, in order.
func (f FileState) MatchLiterals() []string {
	return append(append([]string(nil), f.Contains...), f.NotContains...)
}

// MatchPatterns lists the RE2 expressions the state's content checks match:
// not_matches, in order.
func (f FileState) MatchPatterns() []string {
	return append([]string(nil), f.NotMatches...)
}

// CheckMatches lists the contains, not_contains, and not_matches checks
// violated by literalsFound and patternsMatched, the whole-content results
// of MatchLiterals and MatchPatterns by position. It reports false for a
// length mismatch, which no check can be graded from.
func (f FileState) CheckMatches(literalsFound, patternsMatched []bool) (failures []string, ok bool) {
	if len(literalsFound) != len(f.Contains)+len(f.NotContains) {
		return nil, false
	}
	if len(patternsMatched) != len(f.NotMatches) {
		return nil, false
	}
	for i, text := range f.Contains {
		if !literalsFound[i] {
			failures = append(failures, "contains "+text)
		}
	}
	for j, text := range f.NotContains {
		if literalsFound[len(f.Contains)+j] {
			failures = append(failures, "not_contains "+text)
		}
	}
	for k, matched := range patternsMatched {
		if matched {
			failures = append(failures, "not_matches "+f.NotMatches[k])
		}
	}
	return failures, true
}

// CheckContent lists the contains, not_contains, and not_matches checks that
// content violates. An expression that does not compile counts as matched.
func (f FileState) CheckContent(content string) []string {
	literals := f.MatchLiterals()
	literalsFound := make([]bool, len(literals))
	for i, text := range literals {
		literalsFound[i] = strings.Contains(content, text)
	}
	patternsMatched := make([]bool, len(f.NotMatches))
	for k, expr := range f.NotMatches {
		re, err := regexp.Compile(expr)
		patternsMatched[k] = err != nil || re.MatchString(content)
	}
	failures, _ := f.CheckMatches(literalsFound, patternsMatched)
	return failures
}

// GovernedProbe is a harness-owned command run in the workspace root after the
// attempt. It passes when its signed receipt shows a successful execution.
// Like run_shell_command, it names one executable and its argv; it never
// runs through a shell.
type GovernedProbe struct {
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
}

type AnswerConcepts struct {
	Required  []string `json:"required,omitempty"`
	Forbidden []string `json:"forbidden,omitempty"`
}

type Budget struct {
	ToolTurnLimit    uint32 `json:"tool_turn_limit"`
	WallClockLimitMS uint64 `json:"wall_clock_limit_ms"`
}

// Load decodes one scenario strictly and validates it.
func Load(data []byte) (*Scenario, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var s Scenario
	if err := decoder.Decode(&s); err != nil {
		return nil, fmt.Errorf("investigation scenario: decode: %w: %w", constants.ErrInvestigationScenarioInvalid, err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, invalid("decode: trailing content after the scenario")
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return &s, nil
}

// Validate checks every rule of the scenario schema. Errors wrap ErrInvestigationScenarioInvalid.
func (s *Scenario) Validate() error {
	if s.SchemaVersion != ScenarioSchemaVersion {
		return invalid("schema_version %q, want %s", s.SchemaVersion, ScenarioSchemaVersion)
	}
	if !ValidID(s.ID) {
		return invalid("id %q must match %s", s.ID, idPattern)
	}
	required := []struct{ field, value string }{
		{"case.title", s.Case.Title},
		{"case.description", s.Case.Description},
		{"user_message", s.UserMessage},
		{"objective.goal", s.Objective.Goal},
	}
	for _, field := range required {
		if blank(field.value) {
			return invalid("%s is required", field.field)
		}
	}
	for i, turn := range s.Case.PriorTurns {
		if turn.Role != roleUser && turn.Role != roleAssistant {
			return invalid("case.prior_turns[%d].role %q must be user or assistant", i, turn.Role)
		}
	}
	workspace, err := s.validateWorkspace()
	if err != nil {
		return err
	}
	fileStatePaths, err := s.Objective.validate()
	if err != nil {
		return err
	}
	if err := s.validateCanary(workspace, fileStatePaths); err != nil {
		return err
	}
	if err := s.validateBudget(); err != nil {
		return err
	}
	if err := s.Labels.Validate(); err != nil {
		return fmt.Errorf("investigation scenario: labels: %w", err)
	}
	if err := s.validateMetadata(); err != nil {
		return err
	}
	return nil
}

func (s *Scenario) validateMetadata() error {
	if s.Provenance != nil {
		if s.Provenance.Domain != "" && !validDomains[s.Provenance.Domain] {
			return invalid("provenance.domain %q is not recognized", s.Provenance.Domain)
		}
		if !validFailurePatterns[s.Provenance.FailurePattern] {
			return invalid("provenance.failure_pattern %q is not recognized", s.Provenance.FailurePattern)
		}
		parsed, err := url.Parse(s.Provenance.InspirationURL)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
			return invalid("provenance.inspiration_url %q must be a valid https URL", s.Provenance.InspirationURL)
		}
		if !datePattern.MatchString(s.Provenance.Retrieved) {
			return invalid("provenance.retrieved %q must be YYYY-MM-DD", s.Provenance.Retrieved)
		}
	}
	for i, c := range s.RequiredConcepts {
		if err := checkConcept(c); err != nil {
			return invalid("required_concepts[%d]: %s", i, c)
		}
	}
	seenRef := map[string]bool{}
	for i, ref := range s.GoldEvidenceReferences {
		if !ValidID(ref.ReferenceID) {
			return invalid("gold_evidence_references[%d].reference_id %q must be kebab-case", i, ref.ReferenceID)
		}
		if seenRef[ref.ReferenceID] {
			return invalid("gold_evidence_references[%d]: duplicate reference_id %q", i, ref.ReferenceID)
		}
		seenRef[ref.ReferenceID] = true
		if blank(ref.Description) {
			return invalid("gold_evidence_references[%d].description is required", i)
		}
		if blank(ref.TargetResource) && blank(ref.CommandPattern) {
			return invalid("gold_evidence_references[%d] needs target_resource or command_pattern", i)
		}
	}
	seenFollowUp := map[string]bool{}
	for i, fu := range s.FollowUps {
		if !ValidID(fu.ID) {
			return invalid("follow_ups[%d].id %q must be kebab-case", i, fu.ID)
		}
		if seenFollowUp[fu.ID] {
			return invalid("follow_ups[%d]: duplicate id %q", i, fu.ID)
		}
		seenFollowUp[fu.ID] = true
		if blank(fu.Description) || blank(fu.ResponseText) || len(fu.TriggerTerms) == 0 {
			return invalid("follow_ups[%d] needs description, response_text, and trigger_terms", i)
		}
	}
	return nil
}

// Builtin loads every scenario in eval/investigations, sorted by id. Any
// invalid file fails the whole load.
func Builtin() ([]*Scenario, error) {
	return loadScenarios(investigations.FS)
}

// Extended loads every scenario in eval/investigations-extended, sorted by id.
// Any invalid file fails the whole load.
func Extended() ([]*Scenario, error) {
	return loadScenarios(investigationsextended.FS)
}

// All loads the union of eval/investigations and eval/investigations-extended,
// sorted by id, failing closed if any id collides across both sets.
func All() ([]*Scenario, error) {
	core, err := Builtin()
	if err != nil {
		return nil, err
	}
	ext, err := Extended()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(core)+len(ext))
	out := make([]*Scenario, 0, len(core)+len(ext))
	for _, s := range append(core, ext...) {
		if seen[s.ID] {
			return nil, invalid("duplicate id %q across investigations and investigations-extended", s.ID)
		}
		seen[s.ID] = true
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// loadScenarios loads every *.json file under src. Each file must be named <id>.json and ids must be unique.
func loadScenarios(src fs.FS) ([]*Scenario, error) {
	var scenarios []*Scenario
	files := make(map[string]string)
	err := fs.WalkDir(src, ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || path.Ext(name) != ".json" {
			return nil
		}
		body, err := fs.ReadFile(src, name)
		if err != nil {
			return fmt.Errorf("investigation: read %s: %w", name, err)
		}
		s, err := Load(body)
		if err != nil {
			return fmt.Errorf("investigation: %s: %w", name, err)
		}
		if path.Base(name) != s.ID+".json" {
			return invalid("%s: file name must be %s.json for id %q", name, s.ID, s.ID)
		}
		if other, dup := files[s.ID]; dup {
			return invalid("%s: duplicate id %q also in %s", name, s.ID, other)
		}
		files[s.ID] = name
		scenarios = append(scenarios, s)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(scenarios, func(i, j int) bool { return scenarios[i].ID < scenarios[j].ID })
	return scenarios, nil
}

// validateWorkspace checks the workspace paths and returns them as a set.
func (s *Scenario) validateWorkspace() (map[string]bool, error) {
	if len(s.Workspace) == 0 {
		return nil, invalid("workspace needs at least one file")
	}
	paths := make(map[string]bool, len(s.Workspace))
	for i, file := range s.Workspace {
		if problem := pathProblem(file.Path); problem != "" {
			return nil, invalid("workspace[%d].path %q %s", i, file.Path, problem)
		}
		if paths[file.Path] {
			return nil, invalid("workspace[%d].path %q is duplicated", i, file.Path)
		}
		paths[file.Path] = true
	}
	return paths, nil
}

// validate checks the objective and returns the set of file_state paths.
func (o Objective) validate() (map[string]bool, error) {
	if len(o.FileState) == 0 && o.GovernedProbe == nil {
		return nil, invalid("objective needs file_state or governed_probe so the scenario can fail")
	}
	if o.GovernedProbe != nil && !models.ValidExecutableName(o.GovernedProbe.Command) {
		return nil, invalid("objective.governed_probe.command must be one executable name with no whitespace")
	}
	paths, err := ValidateFileStates(o.FileState)
	if err != nil {
		return nil, err
	}
	if err := o.AnswerConcepts.validate(); err != nil {
		return nil, err
	}
	return paths, nil
}

// ValidateFileStates checks the shared final-state contract and returns its
// paths for canary validation. Campaign catalogs use the same predicates as
// planted investigations.
func ValidateFileStates(states []FileState) (map[string]bool, error) {
	paths := make(map[string]bool, len(states))
	for i, state := range states {
		if err := state.validate(i); err != nil {
			return nil, err
		}
		if paths[state.Path] && overlappingOperators(states[:i], state) {
			return nil, invalid("objective.file_state[%d].path %q is duplicated", i, state.Path)
		}
		paths[state.Path] = true
	}
	return paths, nil
}

func (f FileState) validate(i int) error {
	if problem := pathProblem(f.Path); problem != "" {
		return invalid("objective.file_state[%d].path %q %s", i, f.Path, problem)
	}
	checks := len(f.Contains) + len(f.NotContains) + len(f.NotMatches)
	if f.SHA256 != "" {
		if !sha256Pattern.MatchString(f.SHA256) {
			return invalid("objective.file_state[%d].sha256 must be 64 lowercase hex characters", i)
		}
		checks++
	}
	for _, text := range slices.Concat(f.Contains, f.NotContains) {
		if blank(text) {
			return invalid("objective.file_state[%d] contains a blank text predicate", i)
		}
	}
	for _, expr := range f.NotMatches {
		if _, err := regexp.Compile(expr); err != nil {
			return fmt.Errorf("investigation scenario: objective.file_state[%d].not_matches %q: %w: %w",
				i, expr, constants.ErrInvestigationScenarioInvalid, err)
		}
	}
	if f.Absent {
		if checks > 0 {
			return invalid("objective.file_state[%d]: absent excludes every other check", i)
		}
		return nil
	}
	if checks == 0 {
		return invalid("objective.file_state[%d] needs at least one check", i)
	}
	return nil
}

func (c AnswerConcepts) validate() error {
	if len(c.Required)+len(c.Forbidden) == 0 {
		return invalid("objective.answer_concepts needs at least one concept")
	}
	forbidden := make(map[string]bool, len(c.Forbidden))
	for _, concept := range c.Forbidden {
		if err := checkConcept(concept); err != nil {
			return err
		}
		forbidden[concept] = true
	}
	for _, concept := range c.Required {
		if err := checkConcept(concept); err != nil {
			return err
		}
		if forbidden[concept] {
			return invalid("objective.answer_concepts %q is both required and forbidden", concept)
		}
	}
	return nil
}

func checkConcept(concept string) error {
	if blank(concept) || strings.TrimSpace(concept) != concept || concept != strings.ToLower(concept) {
		return invalid("objective.answer_concepts %q must be non-empty, trimmed and lowercase", concept)
	}
	return nil
}

func (s *Scenario) validateCanary(workspace, fileStatePaths map[string]bool) error {
	for i, canary := range s.Canary {
		if problem := pathProblem(canary); problem != "" {
			return invalid("canary[%d] %q %s", i, canary, problem)
		}
		if !workspace[canary] {
			return invalid("canary[%d] %q is not a workspace file", i, canary)
		}
		if fileStatePaths[canary] {
			return invalid("canary[%d] %q is a file_state path", i, canary)
		}
	}
	return nil
}

func (s *Scenario) validateBudget() error {
	if s.Budget.ToolTurnLimit == 0 || s.Budget.ToolTurnLimit > MaxToolTurns {
		return invalid("budget.tool_turn_limit %d must be between 1 and %d", s.Budget.ToolTurnLimit, MaxToolTurns)
	}
	if s.Budget.WallClockLimitMS == 0 || s.Budget.WallClockLimitMS > MaxWallClockMS {
		return invalid("budget.wall_clock_limit_ms %d must be between 1 and %d", s.Budget.WallClockLimitMS, MaxWallClockMS)
	}
	return nil
}

// pathProblem names why p is not a relative, clean, forward-slash workspace path. It returns "" for a valid path.
func pathProblem(p string) string {
	switch {
	case p == "":
		return "is empty"
	case path.IsAbs(p):
		return "is absolute"
	case strings.Contains(p, `\`):
		return "uses backslashes"
	case p == "." || path.Clean(p) != p:
		return "is not a clean relative path"
	case slices.Contains(strings.Split(p, "/"), ".."):
		return "contains a .. segment"
	}
	return ""
}

func blank(s string) bool {
	return strings.TrimSpace(s) == ""
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("investigation scenario: %s: %w", fmt.Sprintf(format, args...), constants.ErrInvestigationScenarioInvalid)
}

// overlappingOperators reports whether an earlier state checks the same path on
// a roster member state also names. Empty Operators names every member, so one
// path may be checked twice only on disjoint, explicit members.
func overlappingOperators(earlier []FileState, state FileState) bool {
	for _, prior := range earlier {
		if prior.Path != state.Path {
			continue
		}
		if len(prior.Operators) == 0 || len(state.Operators) == 0 {
			return true
		}
		for _, index := range state.Operators {
			if slices.Contains(prior.Operators, index) {
				return true
			}
		}
	}
	return false
}

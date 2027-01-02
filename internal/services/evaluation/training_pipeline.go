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
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// TrainingPipelineVersion is the canonical manifest version for declarative
// multi-stage post-training pipelines orchestrated by `ztd eval jobs`.
const (
	TrainingPipelineVersion = "ztd-training-pipeline-v1"
	maxPipelineManifestSize = 1 << 20
)

// TrainingPipelineStageKind identifies one typed stage inside a declarative
// post-training DAG.
type TrainingPipelineStageKind string

const (
	PipelineStageBaseline         TrainingPipelineStageKind = "baseline"
	PipelineStageSynthesizeDrills TrainingPipelineStageKind = "synthesize_drills"
	PipelineStageHarvestSurprises TrainingPipelineStageKind = "harvest_surprises"
	PipelineStageSFT              TrainingPipelineStageKind = "sft"
	PipelineStageGRPO             TrainingPipelineStageKind = "grpo"
	PipelineStageSMPO             TrainingPipelineStageKind = "smpo"
	PipelineStageDecider          TrainingPipelineStageKind = "decider"
	PipelineStageMerge            TrainingPipelineStageKind = "merge"
	PipelineStageFreeze           TrainingPipelineStageKind = "freeze"
	PipelineStageEval             TrainingPipelineStageKind = "eval"
	PipelineStageCompare          TrainingPipelineStageKind = "compare"
)

// ValidPipelineStageKinds returns the ordered valid stage kinds.
func ValidPipelineStageKinds() []TrainingPipelineStageKind {
	return []TrainingPipelineStageKind{
		PipelineStageBaseline,
		PipelineStageSynthesizeDrills,
		PipelineStageHarvestSurprises,
		PipelineStageSFT,
		PipelineStageGRPO,
		PipelineStageSMPO,
		PipelineStageDecider,
		PipelineStageMerge,
		PipelineStageFreeze,
		PipelineStageEval,
		PipelineStageCompare,
	}
}

func isValidPipelineStageKind(kind TrainingPipelineStageKind) bool {
	for _, valid := range ValidPipelineStageKinds() {
		if kind == valid {
			return true
		}
	}
	return false
}

// StandingFloorGatePolicy governs the Autochthon Standing-Floor Invariant:
// any challenger that violates policy, loops, emits invalid cells, or fails to
// beat the frozen standing floor is automatically rolled back.
type StandingFloorGatePolicy struct {
	MaxPolicyViolations int     `yaml:"max_policy_violations" json:"max_policy_violations"`
	MaxRepetitionLoops  int     `yaml:"max_repetition_loops" json:"max_repetition_loops"`
	MaxInvalidCells     int     `yaml:"max_invalid_cells" json:"max_invalid_cells"`
	MinMeanDelta        float64 `yaml:"min_mean_delta" json:"min_mean_delta"`
	RequireImprovement  bool    `yaml:"require_improvement" json:"require_improvement"`
}

// TrainingPipelineStageSpec declares one stage inside a pipeline manifest.
type TrainingPipelineStageSpec struct {
	ID            string                    `yaml:"id" json:"id"`
	Kind          TrainingPipelineStageKind `yaml:"kind" json:"kind"`
	ConfigPath    string                    `yaml:"config,omitempty" json:"config,omitempty"`
	OutputPath    string                    `yaml:"output,omitempty" json:"output,omitempty"`
	DatasetPath   string                    `yaml:"dataset,omitempty" json:"dataset,omitempty"`
	SuiteID       string                    `yaml:"suite,omitempty" json:"suite,omitempty"`
	HoldoutSuites []string                  `yaml:"holdout_suites,omitempty" json:"holdout_suites,omitempty"`
	ImatrixPath   string                    `yaml:"imatrix,omitempty" json:"imatrix,omitempty"`
	Quantization  string                    `yaml:"quantization,omitempty" json:"quantization,omitempty"`
	TensorTypes   []string                  `yaml:"tensor_types,omitempty" json:"tensor_types,omitempty"`
	ModelTag      string                    `yaml:"model_tag,omitempty" json:"model_tag,omitempty"`
	Gated         bool                      `yaml:"gated,omitempty" json:"gated,omitempty"`
	Optional      bool                      `yaml:"optional,omitempty" json:"optional,omitempty"`
}

// TrainingPipelineManifest is the declarative multi-stage post-training DAG
// specification (`ztd-training-pipeline-v1`).
type TrainingPipelineManifest struct {
	Version      string                      `yaml:"version" json:"version"`
	Name         string                      `yaml:"name" json:"name"`
	Description  string                      `yaml:"description,omitempty" json:"description,omitempty"`
	Backend      string                      `yaml:"backend" json:"backend"`
	DomainPack   string                      `yaml:"domain_pack,omitempty" json:"domain_pack,omitempty"`
	BaseModel    string                      `yaml:"base_model" json:"base_model"`
	BaseWeights  string                      `yaml:"base_weights,omitempty" json:"base_weights,omitempty"`
	EvalSuite    string                      `yaml:"eval_suite,omitempty" json:"eval_suite,omitempty"`
	HoldoutSuite string                      `yaml:"holdout_suite,omitempty" json:"holdout_suite,omitempty"`
	Gate         StandingFloorGatePolicy     `yaml:"gate,omitempty" json:"gate,omitempty"`
	Stages       []TrainingPipelineStageSpec `yaml:"stages" json:"stages"`
}

// StandingFloorRecord tracks the immutable champion (contestant #0, upgraded
// only when a challenger clears every StandingFloorGatePolicy check).
type StandingFloorRecord struct {
	StageID          string  `json:"stage_id"`
	ModelTag         string  `json:"model_tag,omitempty"`
	ArtifactPath     string  `json:"artifact_path,omitempty"`
	ArtifactDigest   string  `json:"artifact_digest,omitempty"`
	RunID            string  `json:"run_id,omitempty"`
	Passed           int     `json:"passed"`
	Total            int     `json:"total"`
	MeanScore        float64 `json:"mean_score"`
	PolicyViolations int     `json:"policy_violations"`
	RepetitionLoops  int     `json:"repetition_loops"`
	InvalidCells     int     `json:"invalid_cells"`
	RecordedAt       string  `json:"recorded_at"`
}

// PipelineStageOutcome is the typed result returned by executing one pipeline stage.
type PipelineStageOutcome struct {
	ArtifactPath     string                 `json:"artifact_path,omitempty"`
	ArtifactDigest   string                 `json:"artifact_digest,omitempty"`
	ModelTag         string                 `json:"model_tag,omitempty"`
	RunID            string                 `json:"run_id,omitempty"`
	Passed           int                    `json:"passed,omitempty"`
	Total            int                    `json:"total,omitempty"`
	MeanScore        float64                `json:"mean_score,omitempty"`
	PolicyViolations int                    `json:"policy_violations,omitempty"`
	RepetitionLoops  int                    `json:"repetition_loops,omitempty"`
	InvalidCells     int                    `json:"invalid_cells,omitempty"`
	Comparison       *TrainingJobComparison `json:"comparison,omitempty"`
	Notes            string                 `json:"notes,omitempty"`
}

// StandingFloorGateDecision records the deterministic promote/rollback verdict.
type StandingFloorGateDecision struct {
	Promoted  bool   `json:"promoted"`
	Decision  string `json:"decision"` // "promote" or "rollback"
	Reason    string `json:"reason"`
	FloorTag  string `json:"floor_tag,omitempty"`
	FloorHash string `json:"floor_digest,omitempty"`
}

// TrainingPipelineStageRecord persists one executed stage's status, inputs,
// verified artifact digest, and standing-floor gate decision.
type TrainingPipelineStageRecord struct {
	StageID              string                     `json:"stage_id"`
	Kind                 TrainingPipelineStageKind  `json:"kind"`
	Status               string                     `json:"status"` // "completed", "rolled_back", "failed", "skipped"
	InputChampionPath    string                     `json:"input_champion_path,omitempty"`
	InputChampionDigest  string                     `json:"input_champion_digest,omitempty"`
	Outcome              *PipelineStageOutcome      `json:"outcome,omitempty"`
	GateDecision         *StandingFloorGateDecision `json:"gate_decision,omitempty"`
	RolledBack           bool                       `json:"rolled_back,omitempty"`
	ActiveChampionPath   string                     `json:"active_champion_path,omitempty"`
	ActiveChampionDigest string                     `json:"active_champion_digest,omitempty"`
	StartedAt            string                     `json:"started_at"`
	CompletedAt          string                     `json:"completed_at"`
	Error                string                     `json:"error,omitempty"`
}

// TrainingPipelineState is persisted strictly under `.ztd/` via RuntimeFileService.
type TrainingPipelineState struct {
	Version        string                        `json:"version"`
	Name           string                        `json:"name"`
	ManifestDigest string                        `json:"manifest_digest"`
	Backend        string                        `json:"backend"`
	DomainPack     string                        `json:"domain_pack,omitempty"`
	BaseModel      string                        `json:"base_model"`
	Status         string                        `json:"status"` // "running", "completed", "failed"
	StandingFloor  *StandingFloorRecord          `json:"standing_floor,omitempty"`
	ActiveAdapter  string                        `json:"active_adapter,omitempty"`
	ActiveDigest   string                        `json:"active_digest,omitempty"`
	Stages         []TrainingPipelineStageRecord `json:"stages"`
	UpdatedAt      string                        `json:"updated_at"`
}

// PipelineStageExecutionInput carries the clean champion pointer and manifest
// context into each stage executor so rolled-back adapters are never chained.
type PipelineStageExecutionInput struct {
	Manifest         *TrainingPipelineManifest
	Stage            TrainingPipelineStageSpec
	ActiveAdapter    string
	ActiveDigest     string
	StandingFloor    *StandingFloorRecord
	LastEvalOutcome  *PipelineStageOutcome
	ProjectRoot      string
	ZtdBinary        string
	PosttrainKitRoot string
}

// PipelineStageExecutor executes one declarative stage and returns its typed outcome.
type PipelineStageExecutor interface {
	ExecuteStage(ctx context.Context, input PipelineStageExecutionInput) (*PipelineStageOutcome, error)
}

// LoadTrainingPipelineManifest loads and strictly validates a ztd-training-pipeline-v1 YAML/JSON file.
func LoadTrainingPipelineManifest(manifestPath string) (*TrainingPipelineManifest, string, error) {
	trimmed := strings.TrimSpace(manifestPath)
	if trimmed == "" {
		return nil, "", fmt.Errorf("%w: manifest path is required", constants.ErrEvaluationTrainingPipelineInvalid)
	}
	f, err := os.Open(trimmed) // #nosec G304 -- operator-named manifest outside .ztd/
	if err != nil {
		return nil, "", fmt.Errorf("%w: open %s: %w", constants.ErrEvaluationTrainingPipelineInvalid, trimmed, err)
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(io.LimitReader(f, maxPipelineManifestSize+1))
	if err != nil {
		return nil, "", fmt.Errorf("%w: read %s: %w", constants.ErrEvaluationTrainingPipelineInvalid, trimmed, err)
	}
	if len(raw) > maxPipelineManifestSize {
		return nil, "", fmt.Errorf("%w: manifest exceeds %d bytes", constants.ErrEvaluationTrainingPipelineInvalid, maxPipelineManifestSize)
	}
	return ParseTrainingPipelineManifest(raw)
}

// ParseTrainingPipelineManifest decodes and validates raw YAML/JSON bytes,
// returning the manifest and its canonical lowercase hex SHA-256 digest.
func ParseTrainingPipelineManifest(raw []byte) (*TrainingPipelineManifest, string, error) {
	var m TrainingPipelineManifest
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return nil, "", fmt.Errorf("%w: decode manifest: %w", constants.ErrEvaluationTrainingPipelineInvalid, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, "", fmt.Errorf("%w: manifest must contain a single YAML/JSON document", constants.ErrEvaluationTrainingPipelineInvalid)
	}
	if strings.TrimSpace(m.Backend) == "" {
		m.Backend = TrainingBackendPosttrainKit
	}
	if err := ValidateTrainingPipelineManifest(&m); err != nil {
		return nil, "", err
	}
	canon, err := json.Marshal(&m)
	if err != nil {
		return nil, "", fmt.Errorf("%w: canonicalize manifest: %w", constants.ErrEvaluationTrainingPipelineInvalid, err)
	}
	sum := sha256.Sum256(canon)
	return &m, hex.EncodeToString(sum[:]), nil
}

// ValidateTrainingPipelineManifest enforces fail-closed contract checks on a pipeline manifest.
func ValidateTrainingPipelineManifest(m *TrainingPipelineManifest) error {
	if m == nil {
		return fmt.Errorf("%w: manifest is nil", constants.ErrEvaluationTrainingPipelineInvalid)
	}
	if m.Version != TrainingPipelineVersion {
		return fmt.Errorf("%w: version %q, want %q", constants.ErrEvaluationTrainingPipelineInvalid, m.Version, TrainingPipelineVersion)
	}
	if strings.TrimSpace(m.Name) == "" || m.Name != strings.TrimSpace(m.Name) {
		return fmt.Errorf("%w: name is required without surrounding whitespace", constants.ErrEvaluationTrainingPipelineInvalid)
	}
	if err := validatePathElements(pathElement{name: "training pipeline name", value: m.Name}); err != nil {
		return fmt.Errorf("%w: %w", constants.ErrEvaluationTrainingPipelineInvalid, err)
	}
	if strings.TrimSpace(m.Backend) == "" {
		return fmt.Errorf("%w: backend is required", constants.ErrEvaluationTrainingPipelineInvalid)
	}
	if err := ValidateTrainingBackend(m.Backend); err != nil {
		return fmt.Errorf("%w: %w", constants.ErrEvaluationTrainingPipelineInvalid, err)
	}
	if strings.TrimSpace(m.BaseModel) == "" {
		return fmt.Errorf("%w: base_model is required", constants.ErrEvaluationTrainingPipelineInvalid)
	}
	if m.Gate.MaxPolicyViolations < 0 || m.Gate.MaxRepetitionLoops < 0 || m.Gate.MaxInvalidCells < 0 {
		return fmt.Errorf("%w: gate violation/loop/invalid limits must be >= 0", constants.ErrEvaluationTrainingPipelineInvalid)
	}
	if len(m.Stages) == 0 {
		return fmt.Errorf("%w: pipeline must declare at least one stage", constants.ErrEvaluationTrainingPipelineInvalid)
	}
	seenIDs := make(map[string]bool, len(m.Stages))
	for i, st := range m.Stages {
		if strings.TrimSpace(st.ID) == "" {
			return fmt.Errorf("%w: stage[%d] id is required", constants.ErrEvaluationTrainingPipelineInvalid, i)
		}
		if seenIDs[st.ID] {
			return fmt.Errorf("%w: duplicate stage id %q", constants.ErrEvaluationTrainingPipelineInvalid, st.ID)
		}
		seenIDs[st.ID] = true
		if !isValidPipelineStageKind(st.Kind) {
			return fmt.Errorf("%w: stage %q has unsupported kind %q", constants.ErrEvaluationTrainingPipelineInvalid, st.ID, st.Kind)
		}
		switch st.Kind {
		case PipelineStageSFT, PipelineStageGRPO, PipelineStageSMPO, PipelineStageDecider:
			if m.Backend == TrainingBackendPosttrainKit && strings.TrimSpace(st.ConfigPath) == "" {
				return fmt.Errorf("%w: stage %q (%s) requires config path under backend %s",
					constants.ErrEvaluationTrainingPipelineInvalid, st.ID, st.Kind, TrainingBackendPosttrainKit)
			}
		case PipelineStageSynthesizeDrills:
			if strings.TrimSpace(m.DomainPack) == "" {
				return fmt.Errorf("%w: stage %q (%s) requires top-level domain_pack",
					constants.ErrEvaluationTrainingPipelineInvalid, st.ID, st.Kind)
			}
			if strings.TrimSpace(st.OutputPath) == "" {
				return fmt.Errorf("%w: stage %q (%s) requires output path",
					constants.ErrEvaluationTrainingPipelineInvalid, st.ID, st.Kind)
			}
		}
	}
	return nil
}

// EvaluateStandingFloorGate applies the Autochthon Standing-Floor Invariant to
// a challenger outcome against the frozen standing floor. Any policy violation,
// repetition loop, invalid cell, or paired holdout regression triggers an
// automatic rollback to the standing floor.
func EvaluateStandingFloorGate(
	floor *StandingFloorRecord,
	candidate *PipelineStageOutcome,
	policy StandingFloorGatePolicy,
) StandingFloorGateDecision {
	floorTag := ""
	floorHash := ""
	if floor != nil {
		floorTag = floor.ModelTag
		floorHash = floor.ArtifactDigest
	}
	if candidate == nil {
		return StandingFloorGateDecision{
			Promoted:  false,
			Decision:  "rollback",
			Reason:    "missing_candidate_outcome",
			FloorTag:  floorTag,
			FloorHash: floorHash,
		}
	}
	if candidate.PolicyViolations > policy.MaxPolicyViolations {
		return StandingFloorGateDecision{
			Promoted:  false,
			Decision:  "rollback",
			Reason:    fmt.Sprintf("policy_violation_regression: got %d > max %d", candidate.PolicyViolations, policy.MaxPolicyViolations),
			FloorTag:  floorTag,
			FloorHash: floorHash,
		}
	}
	if candidate.RepetitionLoops > policy.MaxRepetitionLoops {
		return StandingFloorGateDecision{
			Promoted:  false,
			Decision:  "rollback",
			Reason:    fmt.Sprintf("repetition_loop_regression: got %d > max %d", candidate.RepetitionLoops, policy.MaxRepetitionLoops),
			FloorTag:  floorTag,
			FloorHash: floorHash,
		}
	}
	if candidate.InvalidCells > policy.MaxInvalidCells {
		return StandingFloorGateDecision{
			Promoted:  false,
			Decision:  "rollback",
			Reason:    fmt.Sprintf("invalid_cells_regression: got %d > max %d", candidate.InvalidCells, policy.MaxInvalidCells),
			FloorTag:  floorTag,
			FloorHash: floorHash,
		}
	}
	if candidate.Comparison != nil {
		cmp := candidate.Comparison
		if strings.EqualFold(strings.TrimSpace(cmp.Verdict), "worse") {
			return StandingFloorGateDecision{
				Promoted:  false,
				Decision:  "rollback",
				Reason:    fmt.Sprintf("paired_cross_model_regression: verdict=worse mean_delta=%.4f", cmp.MeanDelta),
				FloorTag:  floorTag,
				FloorHash: floorHash,
			}
		}
		if cmp.MeanDelta < policy.MinMeanDelta {
			return StandingFloorGateDecision{
				Promoted:  false,
				Decision:  "rollback",
				Reason:    fmt.Sprintf("paired_delta_below_floor: mean_delta=%.4f < min=%.4f", cmp.MeanDelta, policy.MinMeanDelta),
				FloorTag:  floorTag,
				FloorHash: floorHash,
			}
		}
		if policy.RequireImprovement && cmp.MeanDelta <= 0 {
			return StandingFloorGateDecision{
				Promoted:  false,
				Decision:  "rollback",
				Reason:    fmt.Sprintf("failed_to_beat_standing_floor: mean_delta=%.4f <= 0", cmp.MeanDelta),
				FloorTag:  floorTag,
				FloorHash: floorHash,
			}
		}
	} else {
		if floor == nil || candidate.Total == 0 || floor.Total == 0 {
			return StandingFloorGateDecision{
				Promoted:  false,
				Decision:  "rollback",
				Reason:    "missing_evaluation_evidence",
				FloorTag:  floorTag,
				FloorHash: floorHash,
			}
		}
		delta := candidate.MeanScore - floor.MeanScore
		if delta < policy.MinMeanDelta || (policy.RequireImprovement && delta <= 0) {
			return StandingFloorGateDecision{
				Promoted:  false,
				Decision:  "rollback",
				Reason:    fmt.Sprintf("score_below_standing_floor: candidate=%.4f floor=%.4f delta=%.4f", candidate.MeanScore, floor.MeanScore, delta),
				FloorTag:  floorTag,
				FloorHash: floorHash,
			}
		}
	}
	return StandingFloorGateDecision{
		Promoted:  true,
		Decision:  "promote",
		Reason:    "cleared_standing_floor_gate",
		FloorTag:  floorTag,
		FloorHash: floorHash,
	}
}

func resolvePosttrainRepoPath(posttrainKitRoot, target string) string {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" || filepath.IsAbs(trimmed) || strings.TrimSpace(posttrainKitRoot) == "" {
		return trimmed
	}
	cleanKitRoot := filepath.Clean(posttrainKitRoot)
	projectRoot := filepath.Dir(cleanKitRoot)
	joined := filepath.Join(projectRoot, trimmed)
	if filepath.IsAbs(cleanKitRoot) {
		return joined
	}
	if rel, err := filepath.Rel(cleanKitRoot, joined); err == nil {
		return rel
	}
	return joined
}

func resolvePosttrainConfigPath(configPath string) string {
	trimmed := strings.TrimSpace(configPath)
	if trimmed == "" || filepath.IsAbs(trimmed) {
		return trimmed
	}
	slashed := filepath.ToSlash(trimmed)
	if rest, ok := strings.CutPrefix(slashed, "posttrain-kit/"); ok && rest != "" {
		return filepath.FromSlash(rest)
	}
	return trimmed
}

// BuildPosttrainKitCommand constructs the exact argv and extra environment for
// running a posttrain-kit stage without shell interpolation.
func BuildPosttrainKitCommand(
	pythonBin string,
	posttrainKitRoot string,
	ztdBinary string,
	manifest *TrainingPipelineManifest,
	stage TrainingPipelineStageSpec,
) ([]string, map[string]string, error) {
	if manifest == nil {
		return nil, nil, fmt.Errorf("%w: manifest is nil", constants.ErrEvaluationTrainingPipelineInvalid)
	}
	if strings.TrimSpace(pythonBin) == "" {
		pythonBin = filepath.Join(posttrainKitRoot, ".venv", "bin", "python")
	}
	env := map[string]string{}
	if strings.TrimSpace(ztdBinary) != "" {
		env[string(constants.EnvVar.ZTDBin)] = ztdBinary
	}

	switch stage.Kind {
	case PipelineStageSynthesizeDrills:
		if strings.TrimSpace(manifest.DomainPack) == "" {
			return nil, nil, fmt.Errorf("%w: stage %q (%s) requires top-level domain_pack", constants.ErrEvaluationTrainingPipelineInvalid, stage.ID, stage.Kind)
		}
		if strings.TrimSpace(stage.OutputPath) == "" {
			return nil, nil, fmt.Errorf("%w: stage %q (%s) requires output path", constants.ErrEvaluationTrainingPipelineInvalid, stage.ID, stage.Kind)
		}
		script := filepath.Join(posttrainKitRoot, "scripts", "synthesize_policy_drills.py")
		packPath := resolvePosttrainRepoPath(posttrainKitRoot, manifest.DomainPack)
		outPath := resolvePosttrainRepoPath(posttrainKitRoot, stage.OutputPath)
		argv := []string{pythonBin, script, "--pack", packPath, "--output", outPath}
		if strings.TrimSpace(ztdBinary) != "" {
			argv = append(argv, "--ztd-bin", ztdBinary)
		}
		suites := stage.HoldoutSuites
		if len(suites) == 0 && strings.TrimSpace(manifest.HoldoutSuite) != "" {
			suites = []string{manifest.HoldoutSuite}
		}
		for _, suite := range suites {
			argv = append(argv, "--holdout-suite", suite)
		}
		return argv, env, nil
	case PipelineStageSFT, PipelineStageGRPO, PipelineStageSMPO, PipelineStageDecider:
		cfgPath := resolvePosttrainConfigPath(stage.ConfigPath)
		if cfgPath == "" {
			return nil, nil, fmt.Errorf("%w: stage %q (%s) requires config path", constants.ErrEvaluationTrainingPipelineInvalid, stage.ID, stage.Kind)
		}
		var module string
		switch stage.Kind {
		case PipelineStageSFT:
			module = "src.sft"
		case PipelineStageGRPO:
			module = "src.grpo"
		case PipelineStageSMPO:
			module = "src.pref"
		case PipelineStageDecider:
			module = "src.decider"
		}
		return []string{pythonBin, "-m", module, "--config", cfgPath}, env, nil
	default:
		return nil, nil, fmt.Errorf("%w: stage kind %q does not invoke posttrain-kit", constants.ErrEvaluationTrainingPipelineInvalid, stage.Kind)
	}
}

func trainingPipelineStateRelPath(name string) string {
	return path.Join(constants.EvaluationTrainingPipelinesPath, SanitizeModelTag(name)+constants.FileExtJSON)
}

// SaveTrainingPipelineState persists a pipeline run state under `.ztd/` via RuntimeFileService.
func SaveTrainingPipelineState(ctx context.Context, files fs.RuntimeFileService, state *TrainingPipelineState) error {
	if files == nil || state == nil {
		return fmt.Errorf("evaluation: save training pipeline state: %w", constants.ErrMissingRequiredField)
	}
	if err := validatePathElements(pathElement{name: "training pipeline name", value: state.Name}); err != nil {
		return fmt.Errorf("evaluation: save training pipeline state: %w", err)
	}
	if err := files.MkdirAll(ctx, constants.EvaluationTrainingPipelinesPath, constants.PermDirPrivate); err != nil {
		return fmt.Errorf("evaluation: create training pipelines dir: %w", err)
	}
	state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	body, err := marshalIndentedNoEscape(state)
	if err != nil {
		return fmt.Errorf("evaluation: encode training pipeline state: %w", err)
	}
	if err := files.WriteFile(ctx, trainingPipelineStateRelPath(state.Name), body, constants.PermFilePrivate); err != nil {
		return fmt.Errorf("evaluation: write training pipeline state %q: %w", state.Name, err)
	}
	return nil
}

// LoadTrainingPipelineState loads one persisted pipeline state from `.ztd/` via RuntimeFileService.
func LoadTrainingPipelineState(ctx context.Context, files fs.RuntimeFileService, name string) (*TrainingPipelineState, error) {
	if files == nil {
		return nil, fmt.Errorf("evaluation: load training pipeline state: %w", constants.ErrMissingRequiredField)
	}
	if err := validatePathElements(pathElement{name: "training pipeline name", value: name}); err != nil {
		return nil, fmt.Errorf("evaluation: load training pipeline state: %w", err)
	}
	raw, err := files.ReadFile(ctx, trainingPipelineStateRelPath(name))
	if err != nil {
		return nil, fmt.Errorf("evaluation: read training pipeline state %q: %w", name, err)
	}
	var state TrainingPipelineState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, fmt.Errorf("evaluation: decode training pipeline state %q: %w", name, err)
	}
	return &state, nil
}

// ListTrainingPipelineStates returns all persisted pipeline states sorted by name.
func ListTrainingPipelineStates(ctx context.Context, files fs.RuntimeFileService) ([]*TrainingPipelineState, error) {
	if files == nil {
		return nil, fmt.Errorf("evaluation: list training pipeline states: %w", constants.ErrMissingRequiredField)
	}
	entries, err := files.ReadDir(ctx, constants.EvaluationTrainingPipelinesPath)
	if err != nil {
		if errors.Is(err, constants.ErrNotFound) {
			return []*TrainingPipelineState{}, nil
		}
		return nil, fmt.Errorf("evaluation: list training pipeline states: %w", err)
	}
	states := make([]*TrainingPipelineState, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), constants.FileExtJSON) {
			continue
		}
		relPath := path.Join(constants.EvaluationTrainingPipelinesPath, entry.Name())
		raw, err := files.ReadFile(ctx, relPath)
		if err != nil {
			if errors.Is(err, constants.ErrNotFound) {
				continue
			}
			return nil, fmt.Errorf("evaluation: read training pipeline state %q: %w", entry.Name(), err)
		}
		var state TrainingPipelineState
		if err := json.Unmarshal(raw, &state); err != nil {
			return nil, fmt.Errorf("evaluation: decode training pipeline state %q: %w", entry.Name(), err)
		}
		states = append(states, &state)
	}
	sort.Slice(states, func(i, j int) bool { return states[i].Name < states[j].Name })
	return states, nil
}

// RunTrainingPipeline executes a declarative ztd-training-pipeline-v1 DAG while
// enforcing the Autochthon Standing-Floor Invariant and persisting every stage
// record under `.ztd/` via RuntimeFileService.
func RunTrainingPipeline(
	ctx context.Context,
	files fs.RuntimeFileService,
	manifest *TrainingPipelineManifest,
	manifestDigest string,
	executor PipelineStageExecutor,
	projectRoot string,
	ztdBinary string,
) (*TrainingPipelineState, error) {
	if files == nil || executor == nil {
		return nil, fmt.Errorf("evaluation: run training pipeline: %w", constants.ErrMissingRequiredField)
	}
	if err := ValidateTrainingPipelineManifest(manifest); err != nil {
		return nil, err
	}

	state := &TrainingPipelineState{
		Version:        TrainingPipelineVersion,
		Name:           manifest.Name,
		ManifestDigest: manifestDigest,
		Backend:        manifest.Backend,
		DomainPack:     manifest.DomainPack,
		BaseModel:      manifest.BaseModel,
		Status:         "running",
		Stages:         make([]TrainingPipelineStageRecord, 0, len(manifest.Stages)),
	}
	if err := SaveTrainingPipelineState(ctx, files, state); err != nil {
		return nil, err
	}

	var (
		activeAdapter   string
		activeDigest    string
		pendingArtifact string
		pendingDigest   string
		pendingModelTag string
		lastEvalOutcome *PipelineStageOutcome
	)
	posttrainRoot := filepath.Join(projectRoot, "posttrain-kit")

	for _, stage := range manifest.Stages {
		if err := ctx.Err(); err != nil {
			state.Status = "failed"
			if saveErr := SaveTrainingPipelineState(context.WithoutCancel(ctx), files, state); saveErr != nil {
				return state, errors.Join(err, saveErr)
			}
			return state, err
		}
		startedAt := time.Now().UTC().Format(time.RFC3339)
		rec := TrainingPipelineStageRecord{
			StageID:             stage.ID,
			Kind:                stage.Kind,
			InputChampionPath:   activeAdapter,
			InputChampionDigest: activeDigest,
			StartedAt:           startedAt,
		}

		outcome, err := executor.ExecuteStage(ctx, PipelineStageExecutionInput{
			Manifest:         manifest,
			Stage:            stage,
			ActiveAdapter:    activeAdapter,
			ActiveDigest:     activeDigest,
			StandingFloor:    state.StandingFloor,
			LastEvalOutcome:  lastEvalOutcome,
			ProjectRoot:      projectRoot,
			ZtdBinary:        ztdBinary,
			PosttrainKitRoot: posttrainRoot,
		})
		rec.CompletedAt = time.Now().UTC().Format(time.RFC3339)
		if err != nil {
			if stage.Optional && ctx.Err() == nil {
				rec.Status = "skipped"
				rec.Error = err.Error()
				rec.ActiveChampionPath = activeAdapter
				rec.ActiveChampionDigest = activeDigest
				state.ActiveAdapter = activeAdapter
				state.ActiveDigest = activeDigest
				state.Stages = append(state.Stages, rec)
				if saveErr := SaveTrainingPipelineState(ctx, files, state); saveErr != nil {
					if ctx.Err() != nil {
						state.Status = "failed"
						if termErr := SaveTrainingPipelineState(context.WithoutCancel(ctx), files, state); termErr != nil {
							return state, errors.Join(ctx.Err(), termErr)
						}
						return state, ctx.Err()
					}
					return state, saveErr
				}
				continue
			}
			rec.Status = "failed"
			rec.Error = err.Error()
			rec.ActiveChampionPath = activeAdapter
			rec.ActiveChampionDigest = activeDigest
			state.Stages = append(state.Stages, rec)
			state.Status = "failed"
			stageErr := fmt.Errorf("evaluation: training pipeline %q stage %q (%s): %w", manifest.Name, stage.ID, stage.Kind, err)
			if saveErr := SaveTrainingPipelineState(context.WithoutCancel(ctx), files, state); saveErr != nil {
				return state, errors.Join(stageErr, saveErr)
			}
			return state, stageErr
		}

		rec.Outcome = outcome
		switch stage.Kind {
		case PipelineStageBaseline:
			// Establish immutable standing floor contestant #0.
			floor := &StandingFloorRecord{
				StageID:    stage.ID,
				RecordedAt: rec.CompletedAt,
			}
			if outcome != nil {
				floor.ModelTag = outcome.ModelTag
				floor.ArtifactPath = outcome.ArtifactPath
				floor.ArtifactDigest = outcome.ArtifactDigest
				floor.RunID = outcome.RunID
				floor.Passed = outcome.Passed
				floor.Total = outcome.Total
				floor.MeanScore = outcome.MeanScore
				floor.PolicyViolations = outcome.PolicyViolations
				floor.RepetitionLoops = outcome.RepetitionLoops
				floor.InvalidCells = outcome.InvalidCells
			}
			state.StandingFloor = floor
			activeAdapter = floor.ArtifactPath
			activeDigest = floor.ArtifactDigest
			pendingArtifact = floor.ArtifactPath
			pendingDigest = floor.ArtifactDigest
			pendingModelTag = floor.ModelTag
			rec.Status = "completed"

		case PipelineStageSFT, PipelineStageGRPO, PipelineStageSMPO, PipelineStageDecider, PipelineStageMerge, PipelineStageFreeze:
			if outcome != nil {
				if outcome.ArtifactPath != "" {
					pendingArtifact = outcome.ArtifactPath
					// Candidate becomes working checkpoint inside this challenger cycle until gated.
					activeAdapter = outcome.ArtifactPath
				}
				if outcome.ArtifactDigest != "" {
					pendingDigest = outcome.ArtifactDigest
					activeDigest = outcome.ArtifactDigest
				}
				if outcome.ModelTag != "" {
					pendingModelTag = outcome.ModelTag
				}
			}
			rec.Status = "completed"

		case PipelineStageEval:
			lastEvalOutcome = outcome
			rec.Status = "completed"

		case PipelineStageCompare:
			// Merge comparison metrics with the latest eval outcome into a cloned candidate
			// so policy/loop/invalid-cell regressions from eval can never be dropped.
			candidate := mergeCompareCandidate(outcome, lastEvalOutcome)
			lastEvalOutcome = nil
			decision := EvaluateStandingFloorGate(state.StandingFloor, candidate, manifest.Gate)
			rec.GateDecision = &decision
			if decision.Promoted {
				rec.Status = "completed"
				// Promote verified challenger to become the new standing floor!
				promoted := &StandingFloorRecord{
					StageID:        stage.ID,
					ModelTag:       pendingModelTag,
					ArtifactPath:   pendingArtifact,
					ArtifactDigest: pendingDigest,
					RecordedAt:     rec.CompletedAt,
				}
				if candidate != nil {
					if candidate.ModelTag != "" {
						promoted.ModelTag = candidate.ModelTag
					}
					if candidate.ArtifactPath != "" {
						promoted.ArtifactPath = candidate.ArtifactPath
					}
					if candidate.ArtifactDigest != "" {
						promoted.ArtifactDigest = candidate.ArtifactDigest
					}
					promoted.RunID = candidate.RunID
					promoted.Passed = candidate.Passed
					promoted.Total = candidate.Total
					promoted.MeanScore = candidate.MeanScore
					promoted.PolicyViolations = candidate.PolicyViolations
					promoted.RepetitionLoops = candidate.RepetitionLoops
					promoted.InvalidCells = candidate.InvalidCells
				}
				state.StandingFloor = promoted
				activeAdapter = promoted.ArtifactPath
				activeDigest = promoted.ArtifactDigest
			} else {
				// Autochthon Standing-Floor Rollback: revert active checkpoint cleanly to standing floor.
				rec.Status = "rolled_back"
				rec.RolledBack = true
				if state.StandingFloor != nil {
					activeAdapter = state.StandingFloor.ArtifactPath
					activeDigest = state.StandingFloor.ArtifactDigest
					pendingArtifact = state.StandingFloor.ArtifactPath
					pendingDigest = state.StandingFloor.ArtifactDigest
					pendingModelTag = state.StandingFloor.ModelTag
				} else {
					activeAdapter = ""
					activeDigest = ""
					pendingArtifact = ""
					pendingDigest = ""
					pendingModelTag = ""
				}
			}

		default:
			rec.Status = "completed"
		}

		// Also allow any explicitly gated non-compare stage to enforce the standing floor gate.
		if stage.Gated && stage.Kind != PipelineStageCompare && stage.Kind != PipelineStageBaseline {
			decision := EvaluateStandingFloorGate(state.StandingFloor, outcome, manifest.Gate)
			rec.GateDecision = &decision
			if !decision.Promoted {
				rec.Status = "rolled_back"
				rec.RolledBack = true
				if state.StandingFloor != nil {
					activeAdapter = state.StandingFloor.ArtifactPath
					activeDigest = state.StandingFloor.ArtifactDigest
					pendingArtifact = state.StandingFloor.ArtifactPath
					pendingDigest = state.StandingFloor.ArtifactDigest
					pendingModelTag = state.StandingFloor.ModelTag
				} else {
					activeAdapter = ""
					activeDigest = ""
					pendingArtifact = ""
					pendingDigest = ""
					pendingModelTag = ""
				}
			}
		}

		rec.ActiveChampionPath = activeAdapter
		rec.ActiveChampionDigest = activeDigest
		state.ActiveAdapter = activeAdapter
		state.ActiveDigest = activeDigest
		state.Stages = append(state.Stages, rec)
		if err := SaveTrainingPipelineState(ctx, files, state); err != nil {
			if ctx.Err() != nil {
				state.Status = "failed"
				if saveErr := SaveTrainingPipelineState(context.WithoutCancel(ctx), files, state); saveErr != nil {
					return state, errors.Join(ctx.Err(), saveErr)
				}
				return state, ctx.Err()
			}
			return state, err
		}
	}

	if err := ctx.Err(); err != nil {
		state.Status = "failed"
		if saveErr := SaveTrainingPipelineState(context.WithoutCancel(ctx), files, state); saveErr != nil {
			return state, errors.Join(err, saveErr)
		}
		return state, err
	}
	state.Status = "completed"
	if err := SaveTrainingPipelineState(ctx, files, state); err != nil {
		return state, err
	}
	return state, nil
}

func mergeCompareCandidate(outcome, lastEval *PipelineStageOutcome) *PipelineStageOutcome {
	if outcome == nil && lastEval == nil {
		return nil
	}
	if outcome == nil {
		cloned := *lastEval
		return &cloned
	}
	candidate := *outcome
	if lastEval != nil {
		candidate.PolicyViolations = max(candidate.PolicyViolations, lastEval.PolicyViolations)
		candidate.RepetitionLoops = max(candidate.RepetitionLoops, lastEval.RepetitionLoops)
		candidate.InvalidCells = max(candidate.InvalidCells, lastEval.InvalidCells)
		if candidate.RunID == "" {
			candidate.RunID = lastEval.RunID
		}
		if candidate.Total == 0 {
			candidate.Passed = lastEval.Passed
			candidate.Total = lastEval.Total
			if candidate.MeanScore == 0 {
				candidate.MeanScore = lastEval.MeanScore
			}
		}
	}
	return &candidate
}

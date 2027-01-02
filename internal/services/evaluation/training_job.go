// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// Training job step kinds. Each matrix cell executes train -> merge -> freeze ->
// eval -> compare sequentially after the optional baseline step.
const (
	TrainingJobStepBaseline = "baseline"
	TrainingJobStepTrain    = "train"
	TrainingJobStepMerge    = "merge"
	TrainingJobStepFreeze   = "freeze"
	TrainingJobStepEval     = "eval"
	TrainingJobStepCompare  = "compare"
)

// TrainingMatrixCell is one (epochs, rank) cell in a training job sweep.
type TrainingMatrixCell struct {
	Epochs int `json:"epochs"`
	Rank   int `json:"rank"`
}

// Training backend selectors for ztd eval jobs.
const (
	TrainingBackendLegacy       = "legacy"
	TrainingBackendPosttrainKit = "posttrain-kit"
)

// ValidateTrainingBackend rejects unknown training job backends.
func ValidateTrainingBackend(backend string) error {
	switch strings.TrimSpace(backend) {
	case "", TrainingBackendLegacy, TrainingBackendPosttrainKit:
		return nil
	default:
		return fmt.Errorf("evaluation: unsupported training backend %q (want %q or %q): %w",
			backend, TrainingBackendLegacy, TrainingBackendPosttrainKit, constants.ErrEvaluationFlagsInvalid)
	}
}

// TrainingJobDefinition is the persisted specification of a sequential LoRA
// training and evaluation job.
type TrainingJobDefinition struct {
	Name                         string               `json:"name"`
	Backend                      string               `json:"backend,omitempty"`
	DomainPack                   string               `json:"domain_pack,omitempty"`
	BaseModel                    string               `json:"base_model"`
	TrialPrefix                  string               `json:"trial_prefix"`
	DataDirs                     []string             `json:"data_dirs"`
	OutputDir                    string               `json:"output_dir"`
	SuiteID                      string               `json:"suite_id"`
	JudgeTag                     string               `json:"judge_tag"`
	JudgeDisableThinking         bool                 `json:"judge_disable_thinking,omitempty"`
	JudgeDecisionMode            bool                 `json:"judge_decision_mode,omitempty"`
	JudgeDecisionThreshold       float64              `json:"judge_decision_threshold,omitempty"`
	JudgeDecisionAllowHosted     bool                 `json:"judge_decision_allow_hosted,omitempty"`
	JudgeDecisionUncertainLow    float64              `json:"judge_decision_uncertain_low,omitempty"`
	JudgeDecisionUncertainHigh   float64              `json:"judge_decision_uncertain_high,omitempty"`
	JudgeEscalateTag             string               `json:"judge_escalate_tag,omitempty"`
	JudgeEscalateDisableThinking bool                 `json:"judge_escalate_disable_thinking,omitempty"`
	Cells                        []TrainingMatrixCell `json:"cells"`
	LearningRate                 float64              `json:"learning_rate"`
	MaxLength                    int                  `json:"max_length"`
	Seed                         uint64               `json:"seed"`
	GradAccum                    int                  `json:"grad_accum,omitempty"`
	LoraTargets                  string               `json:"lora_targets,omitempty"`
	Objective                    string               `json:"objective,omitempty"`
	SMPOBeta                     float64              `json:"smpo_beta,omitempty"`
	SMPOTargetMargin             float64              `json:"smpo_target_margin,omitempty"`
	SMPOLossType                 string               `json:"smpo_loss_type,omitempty"`
	SMPOSFTRatio                 float64              `json:"smpo_sft_ratio,omitempty"`
	SMPOReference                string               `json:"smpo_reference,omitempty"`
	SMPOThoughtWeight            float64              `json:"smpo_thought_weight,omitempty"`
	SMPOIgnorePairWeights        bool                 `json:"smpo_ignore_pair_weights,omitempty"`
	CudaMemFraction              float64              `json:"cuda_mem_fraction,omitempty"`
	EnableThinking               string               `json:"enable_thinking,omitempty"`
	No4Bit                       bool                 `json:"no_4bit,omitempty"`
	MaxThinkingChars             int                  `json:"max_thinking_chars,omitempty"`
	AllowSimulatedTools          bool                 `json:"allow_simulated_tools,omitempty"`
	CheckThinkingHygiene         bool                 `json:"check_thinking_hygiene,omitempty"`
	BaselineRunID                string               `json:"baseline_run_id,omitempty"`
	SkipBaseline                 bool                 `json:"skip_baseline,omitempty"`
	Publish                      bool                 `json:"publish"`
	InferenceSession             string               `json:"inference_session,omitempty"`
	DataOperators                []string             `json:"data_operators,omitempty"`
	LlamaCppEndpoint             string               `json:"llamacpp_endpoint,omitempty"`
	LlamaCppModelRoot            string               `json:"llamacpp_model_root,omitempty"`
	LlamaCppRoot                 string               `json:"llama_cpp_root,omitempty"`
	ExportLoraBin                string               `json:"export_lora_bin,omitempty"`
	// BaseWeights is the Hugging Face checkpoint directory of the served base
	// model. When set, each cell trains it in 4-bit (QLoRA) instead of the
	// dequantized served GGUF, and the baseline and every trial are built by
	// one chain: merge (no adapter for the baseline), convert to a bf16 GGUF,
	// and quantize with Quantization. The baseline then scores the m0 model
	// that chain builds, so base and trial differ only by the adapter.
	BaseWeights        string   `json:"base_weights,omitempty"`
	Quantization       string   `json:"quantization,omitempty"`
	LlamaQuantizeBin   string   `json:"llama_quantize_bin,omitempty"`
	Imatrix            string   `json:"imatrix,omitempty"`
	TokenEmbeddingType string   `json:"token_embedding_type,omitempty"`
	TensorTypes        []string `json:"tensor_types,omitempty"`
	Soup               []string `json:"soup,omitempty"`
	SaveMergedHF       string   `json:"save_merged_hf,omitempty"`
}

// TrainingBaselineTag returns the router model ID of a base-weights job's m0
// model: the base checkpoint through the trials' convert and quantize chain
// with no adapter.
func TrainingBaselineTag(prefix string) string {
	return SanitizeModelTag(prefix) + "-m0"
}

// TrainingJobComparison captures cross-model comparison metrics against the
// job's baseline run.
type TrainingJobComparison struct {
	BaseCompleted  int     `json:"base_completed"`
	BasePassed     int     `json:"base_passed"`
	BaseCells      int     `json:"base_cells"`
	BaseMeanScore  float64 `json:"base_mean_score"`
	TrialCompleted int     `json:"trial_completed"`
	TrialPassed    int     `json:"trial_passed"`
	TrialCells     int     `json:"trial_cells"`
	TrialMeanScore float64 `json:"trial_mean_score"`
	Improvements   int     `json:"improvements"`
	Regressions    int     `json:"regressions"`
	// Paired per-item view (scenario in role, repetitions pooled): the mean
	// pass-rate delta with its 95% interval, the exact sign test, and the
	// verdict (better, worse or inconclusive) the two agree on.
	PairedItems   int     `json:"paired_items"`
	MeanDelta     float64 `json:"mean_delta"`
	DeltaCI95Low  float64 `json:"delta_ci95_low"`
	DeltaCI95High float64 `json:"delta_ci95_high"`
	SignTestP     float64 `json:"sign_test_p"`
	Verdict       string  `json:"verdict"`
}

// TrainingJobStep records one sequential step inside a training job execution.
type TrainingJobStep struct {
	ID           string                `json:"id"`
	Kind         string                `json:"kind"`
	CellIndex    int                   `json:"cell_index"`
	Epochs       int                   `json:"epochs,omitempty"`
	Rank         int                   `json:"rank,omitempty"`
	TrialTag     string                `json:"trial_tag,omitempty"`
	Status       string                `json:"status"`
	CampaignID   string                `json:"campaign_id,omitempty"`
	RunID        string                `json:"run_id,omitempty"`
	OutputDir    string                `json:"output_dir,omitempty"`
	MergedGGUF   string                `json:"merged_gguf,omitempty"`
	FailureClass ExecutionFailureClass `json:"failure_class,omitempty"`
	Error        string                `json:"error,omitempty"`
}

// TrainingCellSummary aggregates training and trial-eval outcomes for one cell.
type TrainingCellSummary struct {
	Epochs      int                    `json:"epochs"`
	Rank        int                    `json:"rank"`
	TrialTag    string                 `json:"trial_tag"`
	OutputDir   string                 `json:"output_dir"`
	Examples    int                    `json:"examples,omitempty"`
	Skipped     int                    `json:"skipped,omitempty"`
	Steps       int                    `json:"steps,omitempty"`
	FinalLoss   string                 `json:"final_loss,omitempty"`
	TrainSHA256 string                 `json:"train_sha256,omitempty"`
	TrialRunID  string                 `json:"trial_run_id,omitempty"`
	Comparison  *TrainingJobComparison `json:"comparison,omitempty"`
}

// TrainingJobExecution is one run (or resumed run) of a TrainingJobDefinition.
type TrainingJobExecution struct {
	ID            string                `json:"id"`
	StartedAt     time.Time             `json:"started_at"`
	BaselineRunID string                `json:"baseline_run_id,omitempty"`
	Steps         []TrainingJobStep     `json:"steps"`
	Cells         []TrainingCellSummary `json:"cells"`
}

// TrainingJob holds a saved training workflow definition and its executions.
type TrainingJob struct {
	TrainingJobDefinition
	Executions []TrainingJobExecution `json:"executions"`
}

func trainingJobPath(name string) string {
	return path.Join(constants.EvaluationTrainingJobsPath, name+constants.FileExtJSON)
}

// SanitizeModelTag replaces router-disallowed characters (/, \, :) with hyphens
// so merged GGUF names remain valid single-component model IDs.
func SanitizeModelTag(raw string) string {
	replacer := strings.NewReplacer("/", "-", "\\", "-", ":", "-")
	return strings.Trim(replacer.Replace(strings.TrimSpace(raw)), "-")
}

// TrainingCellTrialTag returns the llama.cpp router model ID for a cell.
func TrainingCellTrialTag(prefix string, cell TrainingMatrixCell) string {
	return fmt.Sprintf("%s-e%d-r%d", SanitizeModelTag(prefix), cell.Epochs, cell.Rank)
}

// TrainingCellOutputDir returns the per-cell output directory under the job's
// root output directory.
func TrainingCellOutputDir(root string, cell TrainingMatrixCell) string {
	return filepath.Join(root, fmt.Sprintf("e%d-r%d", cell.Epochs, cell.Rank))
}

// BuildTrainingJobSteps expands a TrainingJobDefinition into its ordered
// sequential execution steps and cell summaries.
func BuildTrainingJobSteps(def TrainingJobDefinition) ([]TrainingJobStep, []TrainingCellSummary) {
	steps := make([]TrainingJobStep, 0, 3+len(def.Cells)*5)
	if !def.SkipBaseline && strings.TrimSpace(def.BaselineRunID) == "" {
		baseline := TrainingJobStep{
			ID:         "baseline",
			Kind:       TrainingJobStepBaseline,
			CellIndex:  -1,
			Status:     RolloutStepPending,
			CampaignID: fmt.Sprintf("lora-%s-base", SanitizeModelTag(def.TrialPrefix)),
		}
		if strings.TrimSpace(def.BaseWeights) != "" {
			m0 := TrainingBaselineTag(def.TrialPrefix)
			baseline.TrialTag = m0
			steps = append(steps,
				TrainingJobStep{
					ID:        "m0:merge",
					Kind:      TrainingJobStepMerge,
					CellIndex: -1,
					TrialTag:  m0,
					Status:    RolloutStepPending,
					OutputDir: filepath.Join(def.OutputDir, "m0"),
				},
				TrainingJobStep{
					ID:        "m0:freeze",
					Kind:      TrainingJobStepFreeze,
					CellIndex: -1,
					TrialTag:  m0,
					Status:    RolloutStepPending,
				},
			)
		}
		steps = append(steps, baseline)
	}
	cells := make([]TrainingCellSummary, len(def.Cells))
	for i, cell := range def.Cells {
		trialTag := TrainingCellTrialTag(def.TrialPrefix, cell)
		cellOut := TrainingCellOutputDir(def.OutputDir, cell)
		cellKey := fmt.Sprintf("e%d-r%d", cell.Epochs, cell.Rank)
		cells[i] = TrainingCellSummary{
			Epochs:    cell.Epochs,
			Rank:      cell.Rank,
			TrialTag:  trialTag,
			OutputDir: cellOut,
		}
		steps = append(steps,
			TrainingJobStep{
				ID:        cellKey + ":train",
				Kind:      TrainingJobStepTrain,
				CellIndex: i,
				Epochs:    cell.Epochs,
				Rank:      cell.Rank,
				TrialTag:  trialTag,
				Status:    RolloutStepPending,
				OutputDir: cellOut,
			},
			TrainingJobStep{
				ID:        cellKey + ":merge",
				Kind:      TrainingJobStepMerge,
				CellIndex: i,
				Epochs:    cell.Epochs,
				Rank:      cell.Rank,
				TrialTag:  trialTag,
				Status:    RolloutStepPending,
				OutputDir: cellOut,
			},
			TrainingJobStep{
				ID:        cellKey + ":freeze",
				Kind:      TrainingJobStepFreeze,
				CellIndex: i,
				Epochs:    cell.Epochs,
				Rank:      cell.Rank,
				TrialTag:  trialTag,
				Status:    RolloutStepPending,
			},
			TrainingJobStep{
				ID:         cellKey + ":eval",
				Kind:       TrainingJobStepEval,
				CellIndex:  i,
				Epochs:     cell.Epochs,
				Rank:       cell.Rank,
				TrialTag:   trialTag,
				Status:     RolloutStepPending,
				CampaignID: "lora-" + trialTag,
			},
			TrainingJobStep{
				ID:        cellKey + ":compare",
				Kind:      TrainingJobStepCompare,
				CellIndex: i,
				Epochs:    cell.Epochs,
				Rank:      cell.Rank,
				TrialTag:  trialTag,
				Status:    RolloutStepPending,
			},
		)
	}
	return steps, cells
}

func validateTrainingJobDefinition(def TrainingJobDefinition) error {
	if err := validatePathElements(pathElement{name: "training job name", value: def.Name}); err != nil {
		return err
	}
	if err := ValidateTrainingBackend(def.Backend); err != nil {
		return fmt.Errorf("training job %q: %w", def.Name, err)
	}
	if strings.TrimSpace(def.BaseModel) == "" {
		return fmt.Errorf("training job %q requires a base model: %w", def.Name, constants.ErrMissingRequiredField)
	}
	if SanitizeModelTag(def.TrialPrefix) == "" {
		return fmt.Errorf("training job %q requires a trial prefix: %w", def.Name, constants.ErrEvaluationFlagsInvalid)
	}
	if len(def.DataDirs) == 0 {
		return fmt.Errorf("training job %q needs at least one --data bundle: %w", def.Name, constants.ErrEvaluationTrainingDataInvalid)
	}
	if strings.TrimSpace(def.OutputDir) == "" {
		return fmt.Errorf("training job %q requires --output-dir: %w", def.Name, constants.ErrEvaluationFlagsInvalid)
	}
	if len(def.Cells) == 0 {
		return fmt.Errorf("training job %q needs at least one (epochs, rank) cell: %w", def.Name, constants.ErrEvaluationFlagsInvalid)
	}
	seenCells := make(map[TrainingMatrixCell]bool, len(def.Cells))
	for _, cell := range def.Cells {
		if cell.Epochs < 1 || cell.Rank < 1 {
			return fmt.Errorf("training job %q cell epochs and rank must be positive: %w", def.Name, constants.ErrEvaluationFlagsInvalid)
		}
		if seenCells[cell] {
			return fmt.Errorf("training job %q has duplicate cell e%d-r%d: %w", def.Name, cell.Epochs, cell.Rank, constants.ErrEvaluationFlagsInvalid)
		}
		seenCells[cell] = true
	}
	if def.LearningRate <= 0 || def.MaxLength < 1 {
		return fmt.Errorf("training job %q learning-rate and max-length must be positive: %w", def.Name, constants.ErrEvaluationFlagsInvalid)
	}
	if err := ValidateLoraTargets(strings.TrimSpace(def.LoraTargets)); err != nil {
		return fmt.Errorf("training job %q: %w", def.Name, err)
	}
	if err := ValidateTrainingObjective(strings.TrimSpace(def.Objective)); err != nil {
		return fmt.Errorf("training job %q: %w", def.Name, err)
	}
	if err := ValidateSMPOLossType(strings.TrimSpace(def.SMPOLossType)); err != nil {
		return fmt.Errorf("training job %q: %w", def.Name, err)
	}
	if err := ValidateSMPOReference(strings.TrimSpace(def.SMPOReference)); err != nil {
		return fmt.Errorf("training job %q: %w", def.Name, err)
	}
	if err := ValidateEnableThinking(strings.TrimSpace(def.EnableThinking)); err != nil {
		return fmt.Errorf("training job %q: %w", def.Name, err)
	}
	if err := ValidateSoupTerms(def.Soup); err != nil {
		return fmt.Errorf("training job %q: %w", def.Name, err)
	}
	for _, tt := range def.TensorTypes {
		if strings.TrimSpace(tt) == "" {
			return fmt.Errorf("training job %q --tensor-type entries must be non-empty: %w", def.Name, constants.ErrEvaluationFlagsInvalid)
		}
	}
	if def.SMPOBeta < 0 || def.SMPOTargetMargin < 0 || def.SMPOSFTRatio < 0 {
		return fmt.Errorf("training job %q SMPO hyperparameters must be non-negative: %w", def.Name, constants.ErrEvaluationFlagsInvalid)
	}
	if def.MaxThinkingChars < 0 {
		return fmt.Errorf("training job %q --max-thinking-chars must be >= 0: %w", def.Name, constants.ErrEvaluationFlagsInvalid)
	}
	if def.BaselineRunID != "" {
		if err := validatePathElements(runIDElement(def.BaselineRunID)); err != nil {
			return err
		}
	}
	if strings.TrimSpace(def.BaseWeights) != "" {
		if !filepath.IsAbs(def.BaseWeights) {
			return fmt.Errorf("training job %q --base-weights must be an absolute directory: %w", def.Name, constants.ErrEvaluationFlagsInvalid)
		}
		if strings.TrimSpace(def.Quantization) == "" {
			return fmt.Errorf("training job %q with --base-weights requires a quantization type: %w", def.Name, constants.ErrEvaluationFlagsInvalid)
		}
		// A baseline scored outside this job's merge chain differs from every
		// trial by more than the adapter.
		if def.BaselineRunID != "" {
			return fmt.Errorf("training job %q: --baseline-run cannot be combined with --base-weights, which scores its own m0 baseline: %w", def.Name, constants.ErrEvaluationFlagsInvalid)
		}
	}
	return nil
}

func validateTrainingJob(job *TrainingJob) error {
	if job == nil {
		return fmt.Errorf("evaluation: training job: %w", constants.ErrMissingRequiredField)
	}
	if err := validateTrainingJobDefinition(job.TrainingJobDefinition); err != nil {
		return err
	}
	seenExecutions := make(map[string]bool, len(job.Executions))
	for _, execution := range job.Executions {
		if err := validatePathElements(pathElement{name: "training execution ID", value: execution.ID}); err != nil {
			return err
		}
		if seenExecutions[execution.ID] || len(execution.Steps) == 0 {
			return fmt.Errorf("evaluation: duplicate or empty training job execution: %w", constants.ErrEvaluationFlagsInvalid)
		}
		seenExecutions[execution.ID] = true
		for _, step := range execution.Steps {
			switch step.Status {
			case RolloutStepPending, RolloutStepRunning, RolloutStepSucceeded, RolloutStepFailed, RolloutStepStopped, RolloutStepSkipped:
			default:
				return fmt.Errorf("evaluation: unknown training step status %q: %w", step.Status, constants.ErrEvaluationFlagsInvalid)
			}
		}
	}
	return nil
}

// LockTrainingJobs acquires the writer lock guarding training job definitions
// and active sequential executions.
func LockTrainingJobs(ctx context.Context, fileSvc fs.RuntimeFileService) (io.Closer, error) {
	return tryLockEvalFile(ctx, fileSvc, constants.EvaluationTrainingJobsLockRelPath, "lock training jobs", "evaluation: another training job operation is in progress; retry when it finishes")
}

// LoadTrainingJob loads one named training job from the runtime store.
func LoadTrainingJob(ctx context.Context, files fs.RuntimeFileService, name string) (*TrainingJob, error) {
	if files == nil {
		return nil, fmt.Errorf("evaluation: load training job: %w", constants.ErrMissingRequiredField)
	}
	if err := validatePathElements(pathElement{name: "training job name", value: name}); err != nil {
		return nil, err
	}
	body, err := files.ReadFile(ctx, trainingJobPath(name))
	if err != nil {
		return nil, fmt.Errorf("evaluation: load training job %q: %w", name, err)
	}
	var job TrainingJob
	if err := json.Unmarshal(body, &job); err != nil {
		return nil, fmt.Errorf("evaluation: decode training job %q: %w", name, err)
	}
	if job.Name != name {
		return nil, fmt.Errorf("evaluation: training job name mismatch: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if err := validateTrainingJob(&job); err != nil {
		return nil, err
	}
	return &job, nil
}

// SaveTrainingJob atomically persists a training job under the training job lock.
func SaveTrainingJob(ctx context.Context, files fs.RuntimeFileService, job *TrainingJob) error {
	if files == nil || job == nil {
		return fmt.Errorf("evaluation: save training job: %w", constants.ErrMissingRequiredField)
	}
	if err := validateTrainingJob(job); err != nil {
		return err
	}
	body, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return fmt.Errorf("evaluation: encode training job: %w", err)
	}
	if err := files.WriteFile(ctx, trainingJobPath(job.Name), body, constants.PermFilePrivate); err != nil {
		return fmt.Errorf("evaluation: save training job %q: %w", job.Name, err)
	}
	return nil
}

// DeleteTrainingJob deletes a saved training job definition and history.
func DeleteTrainingJob(ctx context.Context, files fs.RuntimeFileService, name string) error {
	if _, err := LoadTrainingJob(ctx, files, name); err != nil {
		return err
	}
	if err := files.Remove(ctx, trainingJobPath(name)); err != nil {
		return fmt.Errorf("evaluation: delete training job %q: %w", name, err)
	}
	return nil
}

// ListTrainingJobs returns all saved training jobs sorted by name.
func ListTrainingJobs(ctx context.Context, files fs.RuntimeFileService) ([]TrainingJob, error) {
	if files == nil {
		return nil, fmt.Errorf("evaluation: list training jobs: %w", constants.ErrMissingRequiredField)
	}
	entries, err := files.ReadDir(ctx, constants.EvaluationTrainingJobsPath)
	if errors.Is(err, constants.ErrNotFound) {
		return []TrainingJob{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("evaluation: list training jobs: %w", err)
	}
	jobs := make([]TrainingJob, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), constants.FileExtJSON) {
			continue
		}
		job, err := LoadTrainingJob(ctx, files, strings.TrimSuffix(entry.Name(), constants.FileExtJSON))
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, *job)
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].Name < jobs[j].Name })
	return jobs, nil
}

var (
	trainExamplesPattern = regexp.MustCompile(`(\d+) (?:assistant-turn|preference-pair) examples \((\d+) over \d+ tokens skipped\)`)
	trainStepLossPattern = regexp.MustCompile(`epoch \d+/\d+ step (\d+)/(\d+) loss ([0-9.]+) lr `)
)

// ParseTrainingLogMetrics extracts example counts, total optimizer steps, and
// final loss from scripts/lora.py stderr output.
func ParseTrainingLogMetrics(logText string) (examples, skipped, steps int, finalLoss string) {
	if m := trainExamplesPattern.FindStringSubmatch(logText); len(m) == 3 {
		examples, _ = strconv.Atoi(m[1])
		skipped, _ = strconv.Atoi(m[2])
	}
	matches := trainStepLossPattern.FindAllStringSubmatch(logText, -1)
	if len(matches) > 0 {
		last := matches[len(matches)-1]
		steps, _ = strconv.Atoi(last[2])
		finalLoss = last[3]
	}
	return examples, skipped, steps, finalLoss
}

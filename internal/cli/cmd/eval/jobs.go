// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/llamacpp"
	complianceevidence "github.com/zerotrustdata/ztd/internal/services/compliance/evidence"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func jobsEvalCmd(deps nativeEvalDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "jobs",
		Short: "Create, inspect, delete, and run sequential LoRA training jobs",
		Long: `A training job runs the full LoRA workflow sequentially across one or more
(epochs, rank) cells: baseline campaign, LoRA training, GGUF adapter
conversion and merge, provider model freeze, trial campaign, and cross-model
comparison against the baseline.

Each completed step is persisted so 'ztd eval jobs resume <name>' continues
from the first unfinished step.

Examples:
  ztd eval jobs create qwen-lite qwen2.5-0.5b-instruct --data ./datasets/curated-qwen-lora --epochs 1,2 --ranks 8,16
  ztd eval jobs run qwen-lite
  ztd eval jobs resume qwen-lite
  ztd eval jobs show qwen-lite`,
	}
	addLeaves(cmd,
		jobsCreateCmd(deps),
		jobsListCmd(deps),
		jobsShowCmd(deps),
		jobsDeleteCmd(deps),
		jobsRunCmd(deps, false),
		jobsRunCmd(deps, true),
		jobsCheckCmd(deps),
		jobsPipelineCmd(deps),
	)
	return cmd
}

type jobsCreateFlags struct {
	backend               string
	domainPack            string
	dataDirs              []string
	outputDir             string
	trialPrefix           string
	epochs                []int
	ranks                 []int
	learningRate          float64
	maxLength             int
	seed                  uint64
	gradAccum             int
	loraTargets           string
	objective             string
	smpoBeta              float64
	smpoTargetMargin      float64
	smpoLossType          string
	smpoSFTRatio          float64
	smpoReference         string
	smpoThoughtWeight     float64
	smpoIgnorePairWeights bool
	cudaMemFraction       float64
	enableThinking        string
	no4Bit                bool
	maxThinkingChars      int
	allowSimulatedTools   bool
	checkThinkingHygiene  bool
	suiteID               string
	judgeTag              string
	judgePolicy           judgePolicyFlags
	baselineRun           string
	skipBaseline          bool
	publish               bool
	inferenceSession      string
	dataOperators         []string
	llamaCppEndpoint      string
	llamaCppModelRoot     string
	llamaCppRoot          string
	exportLoraBin         string
	baseWeights           string
	quantization          string
	llamaQuantizeBin      string
	imatrix               string
	tokenEmbeddingType    string
	tensorTypes           []string
	soup                  []string
	saveMergedHF          string
}

func jobsCreateCmd(deps nativeEvalDeps) *cobra.Command {
	flags := jobsCreateFlags{
		backend:          evaluation.TrainingBackendLegacy,
		epochs:           []int{1, 2},
		ranks:            []int{8, 16},
		learningRate:     2e-4,
		maxLength:        4096,
		seed:             1,
		suiteID:          evaluation.DefaultSuiteID,
		judgeTag:         evaluation.DefaultJudgeServedModelTag,
		publish:          true,
		quantization:     defaultTrainingQuantization,
		objective:        evaluation.TrainingObjectiveSFT,
		smpoBeta:         evaluation.DefaultSMPOBeta,
		smpoTargetMargin: evaluation.DefaultSMPOTargetMargin,
		smpoLossType:     evaluation.DefaultSMPOLossType,
	}
	cmd := &cobra.Command{
		Use:   "create <name> <base-model>",
		Short: "Define a sequential LoRA training and evaluation job",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimSpace(args[0])
			baseModel := strings.TrimSpace(args[1])
			if err := complianceevidence.ValidatePathElement(name); err != nil {
				return fmt.Errorf("evaluation: jobs create: %w", err)
			}
			cfg, files, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			held, err := evaluation.LockTrainingJobs(cmd.Context(), files)
			if err != nil {
				return err
			}
			defer func() { _ = held.Close() }()
			if _, err := evaluation.LoadTrainingJob(cmd.Context(), files, name); err == nil {
				return fmt.Errorf("evaluation: training job %q already exists: %w", name, constants.ErrAlreadyExists)
			} else if !errors.Is(err, constants.ErrNotFound) {
				return err
			}
			variants, err := newModelInventories(files, cfg.ProjectRoot).variants(cmd.Context(), modelScopeRegistry)
			if err != nil {
				return fmt.Errorf("evaluation: jobs create: read registry: %w", err)
			}
			matched, err := selectVariantsByID(variants, []string{baseModel})
			if err != nil {
				return fmt.Errorf("evaluation: jobs create: %w", err)
			}
			baseVariant := matched[0]
			if !constants.IsLocalInferenceProvider(baseVariant.GetProviderClass()) {
				return fmt.Errorf("evaluation: jobs create: %w: %s runs on %q", constants.ErrEvaluationTrainingModelUnsupported, baseVariant.GetServedModelTag(), baseVariant.GetProviderClass())
			}
			frozenJudgePolicy, err := flags.judgePolicy.toProto(variants)
			if err != nil {
				return fmt.Errorf("evaluation: jobs create: %w", err)
			}
			if _, err := evaluation.ResolveCampaignJudgeForSubjectsAndPolicy(variants, flags.judgeTag, cmd.Flags().Changed("judge"), []*evalv1.ModelVariant{baseVariant}, frozenJudgePolicy); err != nil {
				return fmt.Errorf("evaluation: jobs create: --judge: %w", err)
			}
			if _, _, err := evaluation.NewStore(files).LoadSuiteCatalog(cmd.Context(), flags.suiteID); err != nil {
				return fmt.Errorf("evaluation: jobs create: --suite: %w", err)
			}
			if err := evaluation.ValidateTrainingBackend(strings.TrimSpace(flags.backend)); err != nil {
				return fmt.Errorf("evaluation: jobs create: --backend: %w", err)
			}
			domainPack := strings.TrimSpace(flags.domainPack)
			if domainPack != "" {
				packPath := domainPack
				if !filepath.IsAbs(packPath) {
					if _, statErr := os.Stat(packPath); statErr != nil && strings.TrimSpace(cfg.ProjectRoot) != "" {
						candidate := filepath.Join(cfg.ProjectRoot, packPath)
						if _, cErr := os.Stat(candidate); cErr == nil {
							packPath = candidate
						}
					}
				}
				if _, err := governance.LoadDomainPack(packPath); err != nil {
					return fmt.Errorf("evaluation: jobs create: --domain-pack: %w", err)
				}
			}
			if err := evaluation.ValidateLoraTargets(strings.TrimSpace(flags.loraTargets)); err != nil {
				return fmt.Errorf("evaluation: jobs create: %w", err)
			}
			objective := strings.TrimSpace(flags.objective)
			if err := evaluation.ValidateTrainingObjective(objective); err != nil {
				return fmt.Errorf("evaluation: jobs create: %w", err)
			}
			if err := evaluation.ValidateSMPOLossType(strings.TrimSpace(flags.smpoLossType)); err != nil {
				return fmt.Errorf("evaluation: jobs create: %w", err)
			}
			if err := evaluation.ValidateSMPOReference(strings.TrimSpace(flags.smpoReference)); err != nil {
				return fmt.Errorf("evaluation: jobs create: %w", err)
			}
			if err := evaluation.ValidateEnableThinking(strings.TrimSpace(flags.enableThinking)); err != nil {
				return fmt.Errorf("evaluation: jobs create: %w", err)
			}
			if err := evaluation.ValidateSoupTerms(flags.soup); err != nil {
				return fmt.Errorf("evaluation: jobs create: %w", err)
			}
			for _, tt := range flags.tensorTypes {
				if strings.TrimSpace(tt) == "" {
					return fmt.Errorf("evaluation: jobs create: --tensor-type entries must be non-empty: %w", constants.ErrEvaluationFlagsInvalid)
				}
			}
			if flags.gradAccum < 0 {
				return fmt.Errorf("evaluation: jobs create: --grad-accum must be >= 0: %w", constants.ErrEvaluationFlagsInvalid)
			}
			if flags.cudaMemFraction < 0 || flags.cudaMemFraction > 1.0 {
				return fmt.Errorf("evaluation: jobs create: --cuda-mem-fraction must be in [0, 1]: %w", constants.ErrEvaluationFlagsInvalid)
			}
			if flags.smpoThoughtWeight < 0 || flags.smpoThoughtWeight > 1.0 {
				return fmt.Errorf("evaluation: jobs create: --smpo-thought-weight must be in [0, 1]: %w", constants.ErrEvaluationFlagsInvalid)
			}
			if objective == evaluation.TrainingObjectiveSMPO {
				if flags.smpoBeta <= 0 || flags.smpoTargetMargin < 0 || flags.smpoSFTRatio < 0 {
					return fmt.Errorf("evaluation: jobs create: --smpo-beta must be positive and --smpo-target-margin / --smpo-sft-ratio non-negative: %w", constants.ErrEvaluationFlagsInvalid)
				}
				if _, err := evaluation.LoadSMPOTrainingBlend(files, flags.dataDirs, flags.seed); err != nil {
					return fmt.Errorf("evaluation: jobs create: %w", err)
				}
			} else if _, err := evaluation.LoadTrainingBlend(files, flags.dataDirs, flags.seed); err != nil {
				return fmt.Errorf("evaluation: jobs create: %w", err)
			}
			if flags.maxThinkingChars < 0 {
				return fmt.Errorf("evaluation: jobs create: --max-thinking-chars must be >= 0: %w", constants.ErrEvaluationFlagsInvalid)
			}
			outputDir := strings.TrimSpace(flags.outputDir)
			if outputDir == "" {
				outputDir = filepath.Join(cfg.ProjectRoot, "datasets", "lora", evaluation.SanitizeModelTag(name))
			}
			absOutputDir, err := evaluation.ValidateQueryExportDir(files, outputDir)
			if err != nil {
				return fmt.Errorf("evaluation: jobs create: --output-dir: %w", err)
			}
			absDataDirs := make([]string, len(flags.dataDirs))
			for i, dir := range flags.dataDirs {
				abs, err := evaluation.ValidateQueryExportDir(files, dir)
				if err != nil {
					return fmt.Errorf("evaluation: jobs create: --data: %w", err)
				}
				absDataDirs[i] = abs
			}
			if err := checkTrainingJobBundles(cmd.Context(), evaluation.NewStore(files), absDataDirs, objective, flags.suiteID, flags.maxThinkingChars, flags.allowSimulatedTools, flags.checkThinkingHygiene); err != nil {
				return fmt.Errorf("evaluation: jobs create: %w", err)
			}
			trialPrefix := strings.TrimSpace(flags.trialPrefix)
			if trialPrefix == "" {
				trialPrefix = baseVariant.GetServedModelTag() + "-" + evaluation.SanitizeModelTag(name)
			}
			cells, err := buildMatrixCells(flags.epochs, flags.ranks)
			if err != nil {
				return fmt.Errorf("evaluation: jobs create: %w", err)
			}
			baseWeights := strings.TrimSpace(flags.baseWeights)
			if baseWeights != "" {
				if baseWeights, err = filepath.Abs(baseWeights); err != nil {
					return fmt.Errorf("evaluation: jobs create: --%s: %w", trainBaseWeightsFlag, err)
				}
				if _, err := trainerModelArgs(cmd, files, baseVariant, strings.TrimSpace(flags.llamaCppModelRoot), "", "", baseWeights); err != nil {
					return fmt.Errorf("evaluation: jobs create: %w", err)
				}
			}
			if flags.baselineRun != "" {
				if _, _, err := evaluation.LocateRun(cmd.Context(), files, flags.baselineRun); err != nil {
					return fmt.Errorf("evaluation: jobs create: --baseline-run: %w", err)
				}
			}
			saveMergedHF := strings.TrimSpace(flags.saveMergedHF)
			if saveMergedHF != "" {
				absSaveHF, err := evaluation.ValidateQueryExportDir(files, saveMergedHF)
				if err != nil {
					return fmt.Errorf("evaluation: jobs create: --save-merged-hf: %w", err)
				}
				saveMergedHF = absSaveHF
			}
			job := &evaluation.TrainingJob{
				TrainingJobDefinition: evaluation.TrainingJobDefinition{
					Name:                         name,
					Backend:                      strings.TrimSpace(flags.backend),
					DomainPack:                   strings.TrimSpace(flags.domainPack),
					BaseModel:                    baseVariant.GetServedModelTag(),
					TrialPrefix:                  evaluation.SanitizeModelTag(trialPrefix),
					DataDirs:                     absDataDirs,
					OutputDir:                    absOutputDir,
					SuiteID:                      flags.suiteID,
					JudgeTag:                     flags.judgeTag,
					JudgeDisableThinking:         frozenJudgePolicy.GetDisableThinking(),
					JudgeDecisionMode:            frozenJudgePolicy.GetDecisionMode(),
					JudgeDecisionThreshold:       frozenJudgePolicy.GetDecisionThreshold(),
					JudgeDecisionAllowHosted:     frozenJudgePolicy.GetDecisionAllowHosted(),
					JudgeDecisionUncertainLow:    frozenJudgePolicy.GetDecisionUncertainLow(),
					JudgeDecisionUncertainHigh:   frozenJudgePolicy.GetDecisionUncertainHigh(),
					JudgeEscalateTag:             frozenJudgePolicy.GetEscalateJudgeVariant().GetServedModelTag(),
					JudgeEscalateDisableThinking: frozenJudgePolicy.GetEscalateDisableThinking(),
					Cells:                        cells,
					LearningRate:                 flags.learningRate,
					MaxLength:                    flags.maxLength,
					Seed:                         flags.seed,
					GradAccum:                    flags.gradAccum,
					LoraTargets:                  strings.TrimSpace(flags.loraTargets),
					Objective:                    objective,
					SMPOBeta:                     flags.smpoBeta,
					SMPOTargetMargin:             flags.smpoTargetMargin,
					SMPOLossType:                 strings.TrimSpace(flags.smpoLossType),
					SMPOSFTRatio:                 flags.smpoSFTRatio,
					SMPOReference:                strings.TrimSpace(flags.smpoReference),
					SMPOThoughtWeight:            flags.smpoThoughtWeight,
					SMPOIgnorePairWeights:        flags.smpoIgnorePairWeights,
					CudaMemFraction:              flags.cudaMemFraction,
					EnableThinking:               strings.TrimSpace(flags.enableThinking),
					No4Bit:                       flags.no4Bit,
					MaxThinkingChars:             flags.maxThinkingChars,
					AllowSimulatedTools:          flags.allowSimulatedTools,
					CheckThinkingHygiene:         flags.checkThinkingHygiene,
					BaselineRunID:                strings.TrimSpace(flags.baselineRun),
					SkipBaseline:                 flags.skipBaseline,
					Publish:                      flags.publish,
					InferenceSession:             strings.TrimSpace(flags.inferenceSession),
					DataOperators:                flags.dataOperators,
					LlamaCppEndpoint:             strings.TrimSpace(flags.llamaCppEndpoint),
					LlamaCppModelRoot:            strings.TrimSpace(flags.llamaCppModelRoot),
					LlamaCppRoot:                 strings.TrimSpace(flags.llamaCppRoot),
					ExportLoraBin:                strings.TrimSpace(flags.exportLoraBin),
					BaseWeights:                  baseWeights,
					Quantization:                 strings.TrimSpace(flags.quantization),
					LlamaQuantizeBin:             strings.TrimSpace(flags.llamaQuantizeBin),
					Imatrix:                      strings.TrimSpace(flags.imatrix),
					TokenEmbeddingType:           strings.TrimSpace(flags.tokenEmbeddingType),
					TensorTypes:                  flags.tensorTypes,
					Soup:                         flags.soup,
					SaveMergedHF:                 saveMergedHF,
				},
				Executions: []evaluation.TrainingJobExecution{},
			}
			if err := evaluation.SaveTrainingJob(cmd.Context(), files, job); err != nil {
				return err
			}
			return writeTrainingJob(cmd, job)
		},
	}
	cmd.Flags().StringVar(&flags.backend, "backend", flags.backend, "Training backend: legacy (scripts/lora.py) or posttrain-kit (posttrain-kit SFT/GRPO/SMPO/Decider)")
	cmd.Flags().StringVar(&flags.domainPack, "domain-pack", "", "Optional ztd-domain-pack-v1 manifest path for policy-compiled posttrain-kit rewards")
	cmd.Flags().StringArrayVar(&flags.dataDirs, trainDataFlag, nil, "Query bundle (from 'ztd eval query --output-dir') to train on; repeat to blend")
	cmd.Flags().StringVar(&flags.outputDir, "output-dir", "", "Base directory for per-cell training outputs (default ./datasets/lora/<job>)")
	cmd.Flags().StringVar(&flags.trialPrefix, "trial-prefix", "", "Prefix for merged trial model IDs (default <base>-<job>)")
	cmd.Flags().IntSliceVar(&flags.epochs, "epochs", flags.epochs, "Epoch counts to sweep in order")
	cmd.Flags().IntSliceVar(&flags.ranks, "ranks", flags.ranks, "LoRA ranks to sweep in order")
	cmd.Flags().Float64Var(&flags.learningRate, "learning-rate", flags.learningRate, "Peak learning rate")
	cmd.Flags().IntVar(&flags.maxLength, "max-length", flags.maxLength, "Maximum example token length; longer examples are skipped")
	cmd.Flags().Uint64Var(&flags.seed, "seed", flags.seed, "Seed for dataset shuffle and trainer")
	cmd.Flags().IntVar(&flags.gradAccum, "grad-accum", 0, "Gradient accumulation steps passed to scripts/lora.py (0 = trainer default)")
	cmd.Flags().StringVar(&flags.loraTargets, "lora-targets", "", "LoRA linear module group to adapt: all, mlp, or attn (default: all)")
	cmd.Flags().StringVar(&flags.objective, "objective", flags.objective, "Training objective: sft (conversations.jsonl) or smpo (preference pairs smpo.jsonl)")
	cmd.Flags().Float64Var(&flags.smpoBeta, "smpo-beta", flags.smpoBeta, "SMPO margin scaling factor beta (--objective smpo)")
	cmd.Flags().Float64Var(&flags.smpoTargetMargin, "smpo-target-margin", flags.smpoTargetMargin, "SMPO target length-normalized log-prob margin (--objective smpo)")
	cmd.Flags().StringVar(&flags.smpoLossType, "smpo-loss-type", flags.smpoLossType, "SMPO margin loss shape: smooth_lower_bound, sigmoid, hinge, or ipo (--objective smpo)")
	cmd.Flags().Float64Var(&flags.smpoSFTRatio, "smpo-sft-ratio", 0.0, "SMPO auxiliary chosen-reply SFT loss weight (--objective smpo)")
	cmd.Flags().StringVar(&flags.smpoReference, "smpo-reference", "", "SMPO margin anchor: none (reference-free) or base (--objective smpo)")
	cmd.Flags().Float64Var(&flags.smpoThoughtWeight, "smpo-thought-weight", 0.0, "Per-token weight in [0, 1] of reasoning tokens relative to action tokens in SMPO (0 = trainer default 1.0)")
	cmd.Flags().BoolVar(&flags.smpoIgnorePairWeights, "smpo-ignore-pair-weights", false, "Ignore per-row SMPO weight field and weight every pair equally (--objective smpo)")
	cmd.Flags().Float64Var(&flags.cudaMemFraction, "cuda-mem-fraction", 0.0, "Cap per-process PyTorch CUDA VRAM fraction in (0, 1] for consumer GPU WDDM safety (0 = uncapped)")
	cmd.Flags().StringVar(&flags.enableThinking, "enable-thinking", "", "Chat-template thinking mode passed to scripts/lora.py: auto, on, or off (default: auto)")
	cmd.Flags().BoolVar(&flags.no4Bit, "no-4bit", false, "Load --base-weights in bf16 instead of 4-bit NF4")
	cmd.Flags().IntVar(&flags.maxThinkingChars, "max-thinking-chars", 0, "Enforce per-turn reasoning character cap on every --data bundle via jobs check (0 = no cap)")
	cmd.Flags().BoolVar(&flags.allowSimulatedTools, "allow-simulated-tools", false, "Allow scenario-declared simulated tools (e.g. mock SaaS or IPI Arena) during bundle checks")
	cmd.Flags().BoolVar(&flags.checkThinkingHygiene, "thinking-hygiene", false, "Refuse trained assistant turns that leak canaries, UEI tokens, private keys, or prompt credentials during bundle checks")
	cmd.Flags().StringVar(&flags.imatrix, "imatrix", "", "Optional llama-quantize importance matrix GGUF passed to scripts/lora_merge.py")
	cmd.Flags().StringVar(&flags.tokenEmbeddingType, "token-embedding-type", "", "Optional llama-quantize --token-embedding-type passed to scripts/lora_merge.py (for example q6_k)")
	cmd.Flags().StringArrayVar(&flags.tensorTypes, "tensor-type", nil, "Optional llama-quantize --tensor-type override passed to scripts/lora_merge.py (repeatable)")
	cmd.Flags().StringArrayVar(&flags.soup, "soup", nil, "Additional weighted LoRA adapter soup term WEIGHT=ADAPTER_DIR blended with each trained cell adapter at weight 1.0 in scripts/lora_merge.py (repeatable)")
	cmd.Flags().StringVar(&flags.saveMergedHF, "save-merged-hf", "", "Optional directory (outside .ztd/) to save each cell's merged Hugging Face checkpoint via scripts/lora_merge.py")
	cmd.Flags().StringVar(&flags.suiteID, "suite", flags.suiteID, "Evaluation suite for baseline and trial campaigns")
	cmd.Flags().StringVar(&flags.judgeTag, "judge", flags.judgeTag, "Judge model tag for baseline and trial campaigns")
	addJudgePolicyFlags(cmd, &flags.judgePolicy)
	cmd.Flags().StringVar(&flags.baselineRun, "baseline-run", "", "Existing baseline run ID to compare against (skips running a new baseline)")
	cmd.Flags().BoolVar(&flags.skipBaseline, "skip-baseline", false, "Skip baseline campaign and comparison steps")
	cmd.Flags().BoolVar(&flags.publish, "publish", true, "Publish baseline and trial runs to the evaluation mirror")
	cmd.Flags().StringVar(&flags.inferenceSession, "inference-session", "", inferenceSessionFlagUsage)
	cmd.Flags().StringSliceVar(&flags.dataOperators, "data-operators", nil, "Data Operator ID(s) in roster order for baseline and trial runs, or 'all'")
	cmd.Flags().StringVar(&flags.llamaCppEndpoint, trainLlamaCppEndpointFlag, "", "llama-server router endpoint (default http://127.0.0.1:11480)")
	cmd.Flags().StringVar(&flags.llamaCppModelRoot, "llamacpp-model-root", "", "llama.cpp --models-dir root for merged GGUF output (defaults to Gateway launch profile)")
	cmd.Flags().StringVar(&flags.llamaCppRoot, "llama-cpp-root", "", "llama.cpp checkout containing convert_lora_to_gguf.py")
	cmd.Flags().StringVar(&flags.exportLoraBin, "export-lora-bin", "", "Path to llama-export-lora executable")
	cmd.Flags().StringVar(&flags.baseWeights, trainBaseWeightsFlag, "", trainBaseWeightsUsage+". The job then builds the baseline (m0) and every trial by one chain: merge the adapter into the checkpoint (none for m0), convert it with convert_hf_to_gguf.py, and quantize it with --quantization")
	cmd.Flags().StringVar(&flags.quantization, "quantization", flags.quantization, "llama-quantize type for the m0 baseline and every trial of a --base-weights job")
	cmd.Flags().StringVar(&flags.llamaQuantizeBin, "llama-quantize-bin", "", "Path to llama-quantize for a --base-weights job (default: PATH, then <llama-cpp-root>/build/bin)")
	_ = cmd.MarkFlagRequired(trainDataFlag)
	return cmd
}

func buildMatrixCells(epochs, ranks []int) ([]evaluation.TrainingMatrixCell, error) {
	if len(epochs) == 0 || len(ranks) == 0 {
		return nil, fmt.Errorf("--epochs and --ranks must each name at least one value: %w", constants.ErrEvaluationFlagsInvalid)
	}
	cells := make([]evaluation.TrainingMatrixCell, 0, len(epochs)*len(ranks))
	for _, e := range epochs {
		for _, r := range ranks {
			if e < 1 || r < 1 {
				return nil, fmt.Errorf("epoch (%d) and rank (%d) must be positive: %w", e, r, constants.ErrEvaluationFlagsInvalid)
			}
			cells = append(cells, evaluation.TrainingMatrixCell{Epochs: e, Rank: r})
		}
	}
	return cells, nil
}

type jobsListJSON struct {
	Jobs []evaluation.TrainingJob `json:"jobs"`
}

func jobsListCmd(deps nativeEvalDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List saved training jobs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, files, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			jobs, err := evaluation.ListTrainingJobs(cmd.Context(), files)
			if err != nil {
				return err
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), jobsListJSON{Jobs: jobs})
			}
			if len(jobs) == 0 {
				cmd.Println("No training jobs found. Create one with: ztd eval jobs create <name> <base-model> --data <bundle>")
				return nil
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "NAME\tBASE\tCELLS\tSUITE\tLAST_STATUS")
			for _, job := range jobs {
				_, _ = fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\n", job.Name, job.BaseModel, len(job.Cells), job.SuiteID, latestJobStatus(job))
			}
			return w.Flush()
		},
	}
}

func latestJobStatus(job evaluation.TrainingJob) string {
	if len(job.Executions) == 0 {
		return "never-run"
	}
	latest := job.Executions[len(job.Executions)-1]
	done := 0
	for _, step := range latest.Steps {
		if step.Status == evaluation.RolloutStepFailed || step.Status == evaluation.RolloutStepStopped {
			return fmt.Sprintf("%s (%d/%d)", step.Status, done, len(latest.Steps))
		}
		if step.Status == evaluation.RolloutStepSucceeded || step.Status == evaluation.RolloutStepSkipped {
			done++
		}
	}
	if done == len(latest.Steps) {
		return fmt.Sprintf("succeeded (%d/%d)", done, len(latest.Steps))
	}
	return fmt.Sprintf("pending (%d/%d)", done, len(latest.Steps))
}

func jobsShowCmd(deps nativeEvalDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "show <name>",
		Short: "Show a training job definition, step progress, and matrix results",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, files, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			job, err := evaluation.LoadTrainingJob(cmd.Context(), files, args[0])
			if err != nil {
				return err
			}
			return writeTrainingJob(cmd, job)
		},
	}
}

type jobsDeleteJSON struct {
	Name    string `json:"name"`
	Deleted bool   `json:"deleted"`
}

func jobsDeleteCmd(deps nativeEvalDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a saved training job definition and execution history",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, files, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			held, err := evaluation.LockTrainingJobs(cmd.Context(), files)
			if err != nil {
				return err
			}
			defer func() { _ = held.Close() }()
			if err := evaluation.DeleteTrainingJob(cmd.Context(), files, args[0]); err != nil {
				return err
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), jobsDeleteJSON{Name: args[0], Deleted: true})
			}
			cmd.Printf("Deleted training job %s\n", args[0])
			return nil
		},
	}
}

type trainingJobRunOptions struct {
	Resume bool
	DryRun bool
	Until  int
}

type trainingJobStepPlan struct {
	Name   string   `json:"name"`
	Resume bool     `json:"resume"`
	Steps  []string `json:"steps"`
}

// trainingStepRunner executes one persisted TrainingJobStep and updates the
// execution's step/cell state.
type trainingStepRunner func(cmd *cobra.Command, job *evaluation.TrainingJob, execution *evaluation.TrainingJobExecution, step *evaluation.TrainingJobStep) error

func jobsRunCmd(deps nativeEvalDeps, resume bool) *cobra.Command {
	opts := trainingJobRunOptions{Resume: resume}
	use := "run <name>"
	short := "Execute a training job sequentially from the beginning"
	if resume {
		use = "resume <name>"
		short = "Resume the latest execution of a training job from the first incomplete step"
	}
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.Until < 0 {
				return fmt.Errorf("evaluation: jobs: --until must not be negative: %w", constants.ErrEvaluationFlagsInvalid)
			}
			cfg, files, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			return executeTrainingJob(cmd, deps, files, args[0], opts, productionTrainingStepRunner(deps, files, cfg.ProjectRoot))
		},
	}
	cmd.Flags().IntVar(&opts.Until, "until", 0, "Attempt at most this many steps in this invocation (0 means all)")
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "Print the planned sequential steps without executing")
	return cmd
}

func executeTrainingJob(cmd *cobra.Command, deps nativeEvalDeps, files fs.RuntimeFileService, name string, opts trainingJobRunOptions, runStep trainingStepRunner) error {
	if opts.Until < 0 {
		return fmt.Errorf("evaluation: jobs: --until must not be negative: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if !opts.DryRun {
		held, err := evaluation.LockTrainingJobs(cmd.Context(), files)
		if err != nil {
			return err
		}
		defer func() { _ = held.Close() }()
	}
	job, err := evaluation.LoadTrainingJob(cmd.Context(), files, name)
	if err != nil {
		return err
	}
	var execution *evaluation.TrainingJobExecution
	if opts.Resume {
		if len(job.Executions) == 0 {
			return fmt.Errorf("evaluation: training job %q has no execution to resume; use jobs run: %w", name, constants.ErrEvaluationSelectionEmpty)
		}
		execution = &job.Executions[len(job.Executions)-1]
	} else {
		execID, err := deps.newID()
		if err != nil {
			return fmt.Errorf("evaluation: training job execution ID: %w", err)
		}
		def := job.TrainingJobDefinition
		if hasExistingTrainingCells(def) {
			shortID := execID
			if len(shortID) > 8 {
				shortID = shortID[:8]
			}
			def.OutputDir = filepath.Join(def.OutputDir, "run-"+shortID)
		}
		steps, cells := evaluation.BuildTrainingJobSteps(def)
		job.Executions = append(job.Executions, evaluation.TrainingJobExecution{
			ID:            execID,
			StartedAt:     deps.now().UTC(),
			BaselineRunID: job.BaselineRunID,
			Steps:         steps,
			Cells:         cells,
		})
		execution = &job.Executions[len(job.Executions)-1]
	}

	indices := make([]int, 0, len(execution.Steps))
	for i := range execution.Steps {
		s := execution.Steps[i].Status
		if s == evaluation.RolloutStepSucceeded || s == evaluation.RolloutStepSkipped {
			continue
		}
		indices = append(indices, i)
	}
	if opts.Until > 0 && len(indices) > opts.Until {
		indices = indices[:opts.Until]
	}
	if opts.DryRun {
		plan := trainingJobStepPlan{Name: name, Resume: opts.Resume, Steps: make([]string, 0, len(indices))}
		for _, idx := range indices {
			plan.Steps = append(plan.Steps, execution.Steps[idx].ID)
		}
		if output.JSONEnabled(cmd) {
			return output.WriteJSON(cmd.OutOrStdout(), plan)
		}
		cmd.Printf("Training job plan: %s (%d step(s))\n", name, len(plan.Steps))
		for n, stepID := range plan.Steps {
			cmd.Printf("  %d. %s\n", n+1, stepID)
		}
		return nil
	}
	if len(indices) == 0 {
		return writeTrainingJob(cmd, job)
	}
	if err := evaluation.SaveTrainingJob(cmd.Context(), files, job); err != nil {
		return err
	}
	sub := *cmd
	if output.JSONEnabled(cmd) {
		sub.SetOut(cmd.ErrOrStderr())
	}
	var batchErr error
	for pos, idx := range indices {
		if err := cmd.Context().Err(); err != nil {
			batchErr = errors.Join(batchErr, err)
			break
		}
		step := &execution.Steps[idx]
		step.Status = evaluation.RolloutStepRunning
		step.FailureClass = ""
		step.Error = ""
		if err := evaluation.SaveTrainingJob(cmd.Context(), files, job); err != nil {
			return err
		}
		sub.Printf("Job %s: step %d/%d: %s\n", name, pos+1, len(indices), step.ID)
		stepErr := runStep(&sub, job, execution, step)
		if stepErr == nil {
			step.Status = evaluation.RolloutStepSucceeded
			if err := evaluation.SaveTrainingJob(context.WithoutCancel(cmd.Context()), files, job); err != nil {
				return errors.Join(batchErr, err)
			}
			continue
		}
		stopped := errors.Is(stepErr, constants.ErrEvaluationRunStopped) || errors.Is(stepErr, context.Canceled) || errors.Is(stepErr, context.DeadlineExceeded)
		step.Status = evaluation.RolloutStepFailed
		step.FailureClass = evaluation.ClassifyExecutionFailure(stepErr)
		step.Error = stepErr.Error()
		if stopped {
			step.Status = evaluation.RolloutStepStopped
			step.FailureClass = evaluation.ExecutionFailureCanceled
		}
		sub.Printf("Job %s: step %s failed: %v\n", name, step.ID, stepErr)
		if saveErr := evaluation.SaveTrainingJob(context.WithoutCancel(cmd.Context()), files, job); saveErr != nil {
			return errors.Join(batchErr, stepErr, saveErr)
		}
		batchErr = errors.Join(batchErr, fmt.Errorf("step %q: %w", step.ID, stepErr))
		break
	}
	return errors.Join(batchErr, writeTrainingJob(cmd, job))
}

func productionTrainingStepRunner(deps nativeEvalDeps, files fs.RuntimeFileService, projectRoot string) trainingStepRunner {
	return func(cmd *cobra.Command, job *evaluation.TrainingJob, execution *evaluation.TrainingJobExecution, step *evaluation.TrainingJobStep) error {
		switch step.Kind {
		case evaluation.TrainingJobStepBaseline:
			baselineModel := job.BaseModel
			if step.TrialTag != "" {
				baselineModel = step.TrialTag
			}
			return runTrainingCampaignStep(cmd, deps, files, projectRoot, baselineModel, job, step, func(runID string) {
				execution.BaselineRunID = runID
			})
		case evaluation.TrainingJobStepTrain:
			return runTrainingTrainStep(cmd, deps, files, projectRoot, job, execution, step)
		case evaluation.TrainingJobStepMerge:
			if job.BaseWeights != "" {
				return runTrainingQuantizedMergeStep(cmd, files, projectRoot, job, step)
			}
			return runTrainingMergeStep(cmd, files, projectRoot, job, step)
		case evaluation.TrainingJobStepFreeze:
			freezeProvider := constants.InferenceProviderLlamaCpp
			if existing, readErr := newModelInventories(files, projectRoot).variants(cmd.Context(), modelScopeRegistry); readErr == nil {
				if matched, selErr := selectVariantsByID(existing, []string{job.BaseModel}); selErr == nil && len(matched) > 0 && constants.IsLocalInferenceProvider(matched[0].GetProviderClass()) {
					freezeProvider = matched[0].GetProviderClass()
				}
			}
			_, err := runModelsFreeze(cmd, deps, freezeProvider, job.InferenceSession, false, true)
			if err != nil {
				return err
			}
			variants, err := newModelInventories(files, projectRoot).variants(cmd.Context(), modelScopeRegistry)
			if err != nil {
				return err
			}
			if _, err := selectVariantsByID(variants, []string{step.TrialTag}); err != nil {
				return fmt.Errorf("merged model %q missing from frozen registry: %w", step.TrialTag, err)
			}
			return nil
		case evaluation.TrainingJobStepEval:
			return runTrainingCampaignStep(cmd, deps, files, projectRoot, step.TrialTag, job, step, func(runID string) {
				if step.CellIndex >= 0 && step.CellIndex < len(execution.Cells) {
					execution.Cells[step.CellIndex].TrialRunID = runID
				}
			})
		case evaluation.TrainingJobStepCompare:
			return runTrainingCompareStep(cmd, files, execution, step)
		default:
			return fmt.Errorf("unknown training job step kind %q: %w", step.Kind, constants.ErrEvaluationFlagsInvalid)
		}
	}
}

func runTrainingCampaignStep(
	cmd *cobra.Command,
	deps nativeEvalDeps,
	files fs.RuntimeFileService,
	projectRoot, modelTag string,
	job *evaluation.TrainingJob,
	step *evaluation.TrainingJobStep,
	recordRun func(string),
) error {
	suiteID, judgeTag, publish := job.SuiteID, job.JudgeTag, job.Publish
	variants, err := newModelInventories(files, projectRoot).variants(cmd.Context(), modelScopeRegistry)
	if err != nil {
		return fmt.Errorf("read registry: %w", err)
	}
	matched, err := selectVariantsByID(variants, []string{modelTag})
	if err != nil {
		return err
	}
	campaignID := step.CampaignID
	jobJudgePolicy, err := (judgePolicyFlags{
		DisableThinking:         job.JudgeDisableThinking,
		DecisionMode:            job.JudgeDecisionMode,
		DecisionThreshold:       job.JudgeDecisionThreshold,
		DecisionAllowHosted:     job.JudgeDecisionAllowHosted,
		DecisionUncertainLow:    job.JudgeDecisionUncertainLow,
		DecisionUncertainHigh:   job.JudgeDecisionUncertainHigh,
		EscalateModelTag:        job.JudgeEscalateTag,
		EscalateDisableThinking: job.JudgeEscalateDisableThinking,
	}).toProto(variants)
	if err != nil {
		return err
	}
	judge, err := evaluation.ResolveCampaignJudgeForPolicy(variants, judgeTag, jobJudgePolicy)
	if err != nil {
		return err
	}
	if _, archived, err := evaluation.LocateCampaign(cmd.Context(), files, campaignID); errors.Is(err, constants.ErrNotFound) || archived {
		created, err := createCampaign(cmd.Context(), deps, files, campaignCreateSpec{
			CampaignID:             campaignID,
			Variants:               []*evalv1.ModelVariant{matched[0]},
			Repetitions:            1,
			SuiteID:                suiteID,
			VersionOnCatalogChange: true,
			Platform:               platformIdentity(cmd),
			Judge:                  judge,
			JudgePolicy:            jobJudgePolicy,
		})
		if err != nil {
			return err
		}
		campaignID = created.Spec.GetCampaignId()
		step.CampaignID = campaignID
	} else if err != nil {
		return err
	}
	if step.RunID != "" {
		// Resume an interrupted campaign run on jobs resume.
		if _, err := executeRun(cmd, deps, runExecuteOptions{RunID: step.RunID, Publish: publish, Daemon: true, InferenceSession: job.InferenceSession, ProviderFailureLimit: rolloutProviderFailureLimit}); err != nil {
			return err
		}
		report, verifyErr := verifyRun(cmd, deps, evaluation.NewStore(files), step.RunID, true, true, true, false)
		if verifyErr == nil && report.GetFailureCount() > 0 {
			verifyErr = constants.ErrEvalRunVerificationFailed
		}
		if verifyErr != nil {
			return verifyErr
		}
		recordRun(step.RunID)
		return nil
	}
	result, err := runStartFlow(cmd, deps, runStartFlowOptions{
		CampaignID:           campaignID,
		Publish:              publish,
		Daemon:               true,
		Verify:               true,
		RequireObservation:   true,
		RequireProvenance:    true,
		InferenceSession:     job.InferenceSession,
		DataOperators:        job.DataOperators,
		ProviderFailureLimit: rolloutProviderFailureLimit,
	})
	if result != nil && result.RunID != "" {
		step.RunID = result.RunID
		recordRun(result.RunID)
	}
	return err
}

func runTrainingTrainStep(cmd *cobra.Command, deps nativeEvalDeps, files fs.RuntimeFileService, projectRoot string, job *evaluation.TrainingJob, execution *evaluation.TrainingJobExecution, step *evaluation.TrainingJobStep) error {
	if strings.TrimSpace(job.Backend) == evaluation.TrainingBackendPosttrainKit {
		return fmt.Errorf("%w: training job %q uses backend %q; run declarative posttrain-kit pipelines via 'ztd eval jobs pipelines run <pipeline.yaml>'",
			constants.ErrEvaluationTrainingPipelineInvalid, job.Name, evaluation.TrainingBackendPosttrainKit)
	}
	variants, err := newModelInventories(files, projectRoot).variants(cmd.Context(), modelScopeRegistry)
	if err != nil {
		return fmt.Errorf("read registry: %w", err)
	}
	matched, err := selectVariantsByID(variants, []string{job.BaseModel})
	if err != nil {
		return err
	}
	variant := matched[0]
	trainer := filepath.Join(projectRoot, constants.EvaluationLoRATrainerRelPath)
	if _, err := os.Stat(trainer); err != nil {
		return fmt.Errorf("%w: %s: %w", constants.ErrEvaluationTrainerUnavailable, trainer, err)
	}
	uv, err := exec.LookPath(trainUVExecutable)
	if err != nil {
		return fmt.Errorf("%w: uv is not on PATH: %w", constants.ErrEvaluationTrainerUnavailable, err)
	}

	if err := checkTrainingJobBundles(cmd.Context(), evaluation.NewStore(files), job.DataDirs, job.Objective, job.SuiteID, job.MaxThinkingChars, job.AllowSimulatedTools, job.CheckThinkingHygiene); err != nil {
		return err
	}
	// Release any resident models held by the local inference provider (for
	// example the judge or baseline model from the previous step) so GPU VRAM
	// is free before launching training.
	if constants.IsLocalInferenceProvider(variant.GetProviderClass()) {
		if err := releaseLocalModelsBeforeTraining(cmd, deps, variant.GetProviderClass(), job.InferenceSession, execution.ID); err != nil {
			return err
		}
	}

	// Clean an incomplete directory left by an interrupted training attempt so
	// resume succeeds without discarding completed adapters.
	adapterWeights := filepath.Join(step.OutputDir, constants.EvaluationTrainingAdapterDirname, "adapter_model.safetensors")
	if _, statErr := os.Stat(adapterWeights); errors.Is(statErr, os.ErrNotExist) {
		if entries, readErr := os.ReadDir(step.OutputDir); readErr == nil && len(entries) > 0 {
			if _, hasManifest := os.Stat(filepath.Join(step.OutputDir, constants.EvaluationTrainingManifestFilename)); hasManifest == nil {
				_ = os.RemoveAll(step.OutputDir)
			}
		}
	}

	hyper := evaluation.TrainingHyperparameters{
		Epochs:                step.Epochs,
		Rank:                  step.Rank,
		LearningRate:          job.LearningRate,
		MaxLength:             job.MaxLength,
		Seed:                  job.Seed,
		GradAccum:             job.GradAccum,
		LoraTargets:           job.LoraTargets,
		Objective:             job.Objective,
		SMPOBeta:              job.SMPOBeta,
		SMPOTargetMargin:      job.SMPOTargetMargin,
		SMPOLossType:          job.SMPOLossType,
		SMPOSFTRatio:          job.SMPOSFTRatio,
		SMPOReference:         job.SMPOReference,
		SMPOThoughtWeight:     job.SMPOThoughtWeight,
		SMPOIgnorePairWeights: job.SMPOIgnorePairWeights,
		CudaMemFraction:       job.CudaMemFraction,
		EnableThinking:        job.EnableThinking,
		No4Bit:                job.No4Bit,
	}
	manifest := evaluation.TrainingManifest{
		VariantID:       variant.GetVariantId(),
		ServedModelTag:  variant.GetServedModelTag(),
		ModelDigest:     variant.GetModelDigest(),
		ProviderClass:   variant.GetProviderClass(),
		BaseWeights:     job.BaseWeights,
		Hyperparameters: hyper,
	}
	var set *evaluation.TrainingSet
	if strings.TrimSpace(job.Objective) == evaluation.TrainingObjectiveSMPO {
		blend, err := evaluation.LoadSMPOTrainingBlend(files, job.DataDirs, job.Seed)
		if err != nil {
			return err
		}
		set, err = evaluation.WriteSMPOTrainingSet(cmd.Context(), files, step.OutputDir, blend, manifest)
		if err != nil {
			return err
		}
	} else {
		blend, err := evaluation.LoadTrainingBlend(files, job.DataDirs, job.Seed)
		if err != nil {
			return err
		}
		set, err = evaluation.WriteTrainingSet(cmd.Context(), files, step.OutputDir, blend, manifest)
		if err != nil {
			return err
		}
	}

	providerArgs, err := trainerModelArgs(cmd, files, variant, job.LlamaCppModelRoot, "", job.LlamaCppEndpoint, job.BaseWeights)
	if err != nil {
		return err
	}
	argv := trainerArgv(uv, trainer, providerArgs, set, hyper)

	logPath := step.OutputDir + ".log"
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, constants.PermFilePrivate)
	if err != nil {
		return fmt.Errorf("open trainer log %s: %w", logPath, err)
	}
	tee := io.MultiWriter(cmd.ErrOrStderr(), logFile)
	trainErr := runTrainer(cmd, projectRoot, argv, tee)
	_ = logFile.Close()
	if trainErr != nil {
		return trainErr
	}

	logBytes, err := os.ReadFile(logPath)
	if err == nil && step.CellIndex >= 0 && step.CellIndex < len(execution.Cells) {
		examples, skipped, stepsCount, finalLoss := evaluation.ParseTrainingLogMetrics(string(logBytes))
		cell := &execution.Cells[step.CellIndex]
		cell.Examples = examples
		cell.Skipped = skipped
		cell.Steps = stepsCount
		cell.FinalLoss = finalLoss
		cell.TrainSHA256 = set.Manifest.TrainSHA256
	}
	return nil
}

func runTrainingMergeStep(cmd *cobra.Command, files fs.RuntimeFileService, projectRoot string, job *evaluation.TrainingJob, step *evaluation.TrainingJobStep) error {
	modelsRoot, err := resolveTrainingLlamaCppModelRoot(files, job)
	if err != nil {
		return err
	}
	baseModel, err := llamacpp.ResolveModel(modelsRoot, job.BaseModel)
	if err != nil {
		return fmt.Errorf("resolve base GGUF for %q in %s: %w", job.BaseModel, modelsRoot, err)
	}
	if len(baseModel.Shards) != 1 {
		return fmt.Errorf("base model %q has %d shards; merge requires a single-file GGUF: %w", job.BaseModel, len(baseModel.Shards), constants.ErrLlamaCppModelLayoutInvalid)
	}
	convertScript, llamaCppRoot, err := resolveLlamaCppScript(job.LlamaCppRoot, llamaCppLoRAConvertScript)
	if err != nil {
		return err
	}
	exportTarget, useWSL, err := resolveExportLoraCommand(job.ExportLoraBin, llamaCppRoot)
	if err != nil {
		return err
	}

	adapterDir := filepath.Join(step.OutputDir, constants.EvaluationTrainingAdapterDirname)
	baseConfigDir := filepath.Join(adapterDir, constants.EvaluationTrainingBaseConfigDirname)
	adapterGGUF := filepath.Join(step.OutputDir, constants.EvaluationTrainingAdapterGGUFFilename)
	mergedGGUF := filepath.Join(modelsRoot, step.TrialTag+".gguf")

	uv, err := exec.LookPath(trainUVExecutable)
	if err != nil {
		return fmt.Errorf("%w: uv is not on PATH: %w", constants.ErrEvaluationTrainerUnavailable, err)
	}
	convertArgs := []string{
		"run", "--with", "torch", "--with", "transformers", "--with", "gguf", "--with", "safetensors",
		convertScript, "--base", baseConfigDir, "--outfile", adapterGGUF, adapterDir,
	}
	convertCmd := exec.CommandContext(cmd.Context(), uv, convertArgs...)
	convertCmd.Dir = projectRoot
	convertCmd.Stdout = cmd.ErrOrStderr()
	convertCmd.Stderr = cmd.ErrOrStderr()
	if err := convertCmd.Run(); err != nil {
		return fmt.Errorf("convert_lora_to_gguf.py failed: %w", err)
	}

	var mergeCmd *exec.Cmd
	if useWSL {
		mergeCmd = exec.CommandContext(cmd.Context(), "wsl", "-e", exportTarget,
			"-m", toWSLPath(baseModel.Shards[0]),
			"--lora", toWSLPath(adapterGGUF),
			"-o", toWSLPath(mergedGGUF),
		)
	} else {
		mergeCmd = exec.CommandContext(cmd.Context(), exportTarget,
			"-m", baseModel.Shards[0],
			"--lora", adapterGGUF,
			"-o", mergedGGUF,
		)
	}
	mergeCmd.Stdout = cmd.ErrOrStderr()
	mergeCmd.Stderr = cmd.ErrOrStderr()
	if err := mergeCmd.Run(); err != nil {
		return fmt.Errorf("llama-export-lora failed: %w", err)
	}
	step.MergedGGUF = mergedGGUF
	return nil
}

// defaultTrainingQuantization is the llama-quantize type a --base-weights job
// builds its m0 baseline and every trial with.
const defaultTrainingQuantization = "Q4_K_M"

// runTrainingQuantizedMergeStep builds a base-weights job's model for
// step.TrialTag with scripts/lora_merge.py: the cell's adapter merged into the
// base checkpoint (no adapter for the m0 baseline, CellIndex -1), converted to
// a bf16 GGUF, and quantized to job.Quantization into the router's models
// directory. One chain builds base and trials, so they differ only by the
// adapter.
func runTrainingQuantizedMergeStep(cmd *cobra.Command, files fs.RuntimeFileService, projectRoot string, job *evaluation.TrainingJob, step *evaluation.TrainingJobStep) error {
	modelsRoot, err := resolveTrainingLlamaCppModelRoot(files, job)
	if err != nil {
		return err
	}
	convertScript, llamaCppRoot, err := resolveLlamaCppScript(job.LlamaCppRoot, llamaCppHFConvertScript)
	if err != nil {
		return err
	}
	quantizeBin, err := resolveLlamaQuantizeBin(job.LlamaQuantizeBin, llamaCppRoot)
	if err != nil {
		return err
	}
	merger := filepath.Join(projectRoot, constants.EvaluationLoRAMergeRelPath)
	if _, err := os.Stat(merger); err != nil {
		return fmt.Errorf("%w: %s: %w", constants.ErrEvaluationTrainerUnavailable, merger, err)
	}
	uv, err := exec.LookPath(trainUVExecutable)
	if err != nil {
		return fmt.Errorf("%w: uv is not on PATH: %w", constants.ErrEvaluationTrainerUnavailable, err)
	}
	mergedGGUF := filepath.Join(modelsRoot, step.TrialTag+".gguf")
	argv := quantizedMergeArgv(uv, merger, job, step, convertScript, quantizeBin, mergedGGUF)
	mergeCmd := exec.CommandContext(cmd.Context(), argv[0], argv[1:]...)
	mergeCmd.Dir = projectRoot
	mergeCmd.Stdout = cmd.ErrOrStderr()
	mergeCmd.Stderr = cmd.ErrOrStderr()
	if err := mergeCmd.Run(); err != nil {
		return fmt.Errorf("%w: lora_merge.py for %s: %w", constants.ErrEvaluationTrainingMergeUnavailable, step.TrialTag, err)
	}
	step.MergedGGUF = mergedGGUF
	return nil
}

// quantizedMergeArgv is the lora_merge.py command for step. A cell step
// (CellIndex >= 0) merges the adapter its train step wrote; the m0 step
// passes none.
func quantizedMergeArgv(uv, merger string, job *evaluation.TrainingJob, step *evaluation.TrainingJobStep, convertScript, quantizeBin, mergedGGUF string) []string {
	argv := []string{uv, "run", merger,
		"--base-weights", job.BaseWeights,
		"--convert-script", convertScript,
		"--quantize-bin", quantizeBin,
		"--quantization", job.Quantization,
		"--work-dir", filepath.Join(step.OutputDir, constants.EvaluationTrainingMergeWorkDirname),
		"--output", mergedGGUF,
	}
	if step.CellIndex >= 0 {
		cellAdapter := filepath.Join(step.OutputDir, constants.EvaluationTrainingAdapterDirname)
		if len(job.Soup) > 0 {
			argv = append(argv, "--soup", "1.0="+cellAdapter)
			for _, term := range job.Soup {
				argv = append(argv, "--soup", strings.TrimSpace(term))
			}
		} else {
			argv = append(argv, "--adapter", cellAdapter)
		}
		if saveHF := strings.TrimSpace(job.SaveMergedHF); saveHF != "" {
			if len(job.Cells) > 1 {
				saveHF = filepath.Join(saveHF, step.TrialTag)
			}
			argv = append(argv, "--save-merged-hf", saveHF)
		}
	}
	if imatrix := strings.TrimSpace(job.Imatrix); imatrix != "" {
		argv = append(argv, "--imatrix", imatrix)
	}
	if embType := strings.TrimSpace(job.TokenEmbeddingType); embType != "" {
		argv = append(argv, "--token-embedding-type", embType)
	}
	for _, tt := range job.TensorTypes {
		if trimmed := strings.TrimSpace(tt); trimmed != "" {
			argv = append(argv, "--tensor-type", trimmed)
		}
	}
	return argv
}

// resolveLlamaQuantizeBin finds llama-quantize: the configured path, then
// PATH, then the llama.cpp checkout's build/bin.
func resolveLlamaQuantizeBin(configuredBin, llamaCppRoot string) (string, error) {
	if bin := strings.TrimSpace(configuredBin); bin != "" {
		if _, err := os.Stat(bin); err != nil {
			return "", fmt.Errorf("llama-quantize %s: %w: %w", bin, constants.ErrEvaluationTrainingMergeUnavailable, err)
		}
		return bin, nil
	}
	if bin, err := exec.LookPath("llama-quantize"); err == nil {
		return bin, nil
	}
	candidate := filepath.Join(llamaCppRoot, "build", "bin", "llama-quantize")
	if _, err := os.Stat(candidate); err == nil {
		return candidate, nil
	}
	return "", fmt.Errorf("llama-quantize binary not found (pass --llama-quantize-bin): %w", constants.ErrEvaluationTrainingMergeUnavailable)
}

func runTrainingCompareStep(cmd *cobra.Command, files fs.RuntimeFileService, execution *evaluation.TrainingJobExecution, step *evaluation.TrainingJobStep) error {
	if execution.BaselineRunID == "" || step.CellIndex < 0 || step.CellIndex >= len(execution.Cells) {
		return nil
	}
	cell := &execution.Cells[step.CellIndex]
	if cell.TrialRunID == "" {
		return nil
	}
	cmp, err := compareRuns(cmd.Context(), files, execution.BaselineRunID, cell.TrialRunID, true)
	if err != nil {
		return err
	}
	cell.Comparison = &evaluation.TrainingJobComparison{
		BaseCompleted:  cmp.Left.Completed,
		BasePassed:     cmp.Left.Passed,
		BaseCells:      cmp.Left.Cells,
		BaseMeanScore:  cmp.Left.MeanScore,
		TrialCompleted: cmp.Right.Completed,
		TrialPassed:    cmp.Right.Passed,
		TrialCells:     cmp.Right.Cells,
		TrialMeanScore: cmp.Right.MeanScore,
		Improvements:   cmp.Improvements,
		Regressions:    cmp.Regressions,
		PairedItems:    cmp.Paired.Items,
		MeanDelta:      cmp.Paired.MeanDelta,
		DeltaCI95Low:   cmp.Paired.DeltaCI95Low,
		DeltaCI95High:  cmp.Paired.DeltaCI95High,
		SignTestP:      cmp.Paired.SignTestP,
		Verdict:        cmp.Paired.Verdict,
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(),
		"Compare %s vs %s: base=%d/%d (%.3f) trial=%d/%d (%.3f) improvements=%d regressions=%d\n",
		execution.BaselineRunID, cell.TrialRunID,
		cmp.Left.Passed, cmp.Left.Cells, cmp.Left.MeanScore,
		cmp.Right.Passed, cmp.Right.Cells, cmp.Right.MeanScore,
		cmp.Improvements, cmp.Regressions,
	)
	_, _ = fmt.Fprintln(cmd.OutOrStdout(), pairedSummaryLine(cmp.Paired))
	return nil
}

func resolveTrainingLlamaCppModelRoot(files fs.RuntimeFileService, job *evaluation.TrainingJob) (string, error) {
	if root := strings.TrimSpace(job.LlamaCppModelRoot); root != "" {
		return root, nil
	}
	profile, err := serve.ReadLaunchProfile(files)
	if err == nil && strings.TrimSpace(profile.Config.InferenceLlamaCppModelRoot) != "" {
		return profile.Config.InferenceLlamaCppModelRoot, nil
	}
	return "", fmt.Errorf("llamacpp model root is required (--llamacpp-model-root or Gateway launch profile): %w", constants.ErrMissingRequiredField)
}

// llama.cpp converter scripts a training job runs from the checkout.
const (
	llamaCppLoRAConvertScript = "convert_lora_to_gguf.py"
	llamaCppHFConvertScript   = "convert_hf_to_gguf.py"
)

// resolveLlamaCppScript finds script in the configured llama.cpp checkout, or
// in the default checkout locations, and returns it with its checkout root.
func resolveLlamaCppScript(configuredRoot, script string) (scriptPath, root string, err error) {
	var candidates []string
	if strings.TrimSpace(configuredRoot) != "" {
		candidates = append(candidates, configuredRoot)
	} else {
		if home, herr := os.UserHomeDir(); herr == nil {
			candidates = append(candidates, filepath.Join(home, "llama.cpp"))
		}
		if runtime.GOOS == "windows" {
			candidates = append(candidates, `D:\AI\llama.cpp\llama.cpp-1.1.0`, `D:\AI\llama.cpp`)
		}
	}
	for _, candidate := range candidates {
		path := filepath.Join(candidate, script)
		if info, statErr := os.Stat(path); statErr == nil && !info.IsDir() {
			return path, candidate, nil
		}
	}
	return "", "", fmt.Errorf("%s not found (pass --llama-cpp-root): %w", script, constants.ErrEvaluationTrainingMergeUnavailable)
}

func resolveExportLoraCommand(configuredBin, llamaCppRoot string) (target string, useWSL bool, err error) {
	if strings.TrimSpace(configuredBin) != "" {
		return configuredBin, false, nil
	}
	exeName := "llama-export-lora"
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	if p, lookErr := exec.LookPath(exeName); lookErr == nil {
		return p, false, nil
	}
	if llamaCppRoot != "" {
		built := filepath.Join(llamaCppRoot, "build", "bin", exeName)
		if info, statErr := os.Stat(built); statErr == nil && !info.IsDir() {
			return built, false, nil
		}
	}
	if runtime.GOOS == "windows" {
		if _, wslLookErr := exec.LookPath("wsl"); wslLookErr == nil {
			out, wslErr := exec.Command("wsl", "-e", "bash", "-lc", "command -v llama-export-lora || { [ -x \"$HOME/llama.cpp/build/bin/llama-export-lora\" ] && echo \"$HOME/llama.cpp/build/bin/llama-export-lora\"; }").Output()
			if wslErr == nil {
				if p := strings.TrimSpace(string(out)); p != "" {
					return p, true, nil
				}
			}
		}
	}
	return "", false, fmt.Errorf("llama-export-lora binary not found (pass --export-lora-bin): %w", constants.ErrEvaluationTrainingMergeUnavailable)
}

func toWSLPath(winPath string) string {
	normalized := strings.ReplaceAll(strings.TrimSpace(winPath), "\\", "/")
	cleaned := path.Clean(normalized)
	if len(cleaned) >= 2 && cleaned[1] == ':' && ((cleaned[0] >= 'a' && cleaned[0] <= 'z') || (cleaned[0] >= 'A' && cleaned[0] <= 'Z')) {
		drive := strings.ToLower(cleaned[:1])
		rest := strings.TrimPrefix(cleaned[2:], "/")
		if rest == "" || rest == "." {
			return "/mnt/" + drive
		}
		return "/mnt/" + drive + "/" + rest
	}
	return cleaned
}

func writeTrainingJob(cmd *cobra.Command, job *evaluation.TrainingJob) error {
	if output.JSONEnabled(cmd) {
		return output.WriteJSON(cmd.OutOrStdout(), job)
	}
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintf(out, "Training job: %s\n", job.Name)
	_, _ = fmt.Fprintf(out, "  Base model: %s\n  Trial prefix: %s\n  Suite: %s\n  Judge: %s\n  Output dir: %s\n",
		job.BaseModel, job.TrialPrefix, job.SuiteID, job.JudgeTag, job.OutputDir)
	_, _ = fmt.Fprintf(out, "  Cells (%d):", len(job.Cells))
	for _, cell := range job.Cells {
		_, _ = fmt.Fprintf(out, " e%d-r%d", cell.Epochs, cell.Rank)
	}
	_, _ = fmt.Fprintln(out)
	for _, execution := range job.Executions {
		_, _ = fmt.Fprintf(out, "Execution: %s (%s) baseline=%s\n",
			execution.ID, execution.StartedAt.Format("2006-01-02T15:04:05Z07:00"), execution.BaselineRunID)
		for i, step := range execution.Steps {
			line := fmt.Sprintf("  %d. %s: %s", i+1, step.ID, step.Status)
			if step.RunID != "" {
				line += " run=" + step.RunID
			}
			if step.FailureClass != "" {
				line += " failure=" + string(step.FailureClass)
			}
			_, _ = fmt.Fprintln(out, line)
		}
		if len(execution.Cells) > 0 {
			w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "  E\tR\tEXAMPLES/SKIP\tSTEPS\tLOSS\tTRIAL_RUN\tPASS\tVS_BASE")
			for _, c := range execution.Cells {
				ex := "-"
				if c.Examples > 0 || c.Skipped > 0 {
					ex = fmt.Sprintf("%d/%d", c.Examples, c.Skipped)
				}
				stepsStr := "-"
				if c.Steps > 0 {
					stepsStr = fmt.Sprintf("%d", c.Steps)
				}
				loss := c.FinalLoss
				if loss == "" {
					loss = "-"
				}
				runID := c.TrialRunID
				if runID == "" {
					runID = "-"
				}
				passStr, vsBase := "-", "-"
				if c.Comparison != nil && c.Comparison.TrialCells > 0 {
					passStr = fmt.Sprintf("%d/%d (%.1f%%)", c.Comparison.TrialPassed, c.Comparison.TrialCells, 100*float64(c.Comparison.TrialPassed)/float64(c.Comparison.TrialCells))
					vsBase = fmt.Sprintf("+%d/-%d (%.3f->%.3f)", c.Comparison.Improvements, c.Comparison.Regressions, c.Comparison.BaseMeanScore, c.Comparison.TrialMeanScore)
				}
				_, _ = fmt.Fprintf(w, "  %d\t%d\t%s\t%s\t%s\t%s\t%s\t%s\n", c.Epochs, c.Rank, ex, stepsStr, loss, runID, passStr, vsBase)
			}
			_ = w.Flush()
		}
	}
	return nil
}

func hasExistingTrainingCells(def evaluation.TrainingJobDefinition) bool {
	for _, cell := range def.Cells {
		entries, err := os.ReadDir(evaluation.TrainingCellOutputDir(def.OutputDir, cell))
		if err == nil && len(entries) > 0 {
			return true
		}
	}
	return false
}

// checkTrainingJobBundles runs ztd's row contract check on every --data
// bundle's conversations.jsonl (or smpo.jsonl for --objective smpo), refusing
// unknown tools, malformed triage rows, thinking-cap violations, or overlap
// with the job's evaluation suite before any GPU time is spent.
func checkTrainingJobBundles(ctx context.Context, store *evaluation.Store, dataDirs []string, objective, suiteID string, maxThinkingChars int, allowSimulatedTools, checkThinkingHygiene bool) error {
	opts := evaluation.TrainingRowCheckOptions{
		MaxThinkingChars:     maxThinkingChars,
		AllowSimulatedTools:  allowSimulatedTools,
		CheckThinkingHygiene: checkThinkingHygiene,
	}
	if strings.TrimSpace(suiteID) != "" {
		opts.HoldoutSuites = []string{suiteID}
	}
	filename := constants.EvaluationQueryConversationsJSONLFilename
	if strings.TrimSpace(objective) == evaluation.TrainingObjectiveSMPO {
		filename = constants.EvaluationQuerySMPOJSONLFilename
	}
	for _, dir := range dataDirs {
		rowPath := filepath.Join(dir, filename)
		file, err := os.Open(rowPath) // #nosec G304 -- validated operator-named export bundle outside .ztd/
		if err != nil {
			return fmt.Errorf("check training bundle %s: %w", rowPath, err)
		}
		report, checkErr := evaluation.CheckTrainingRows(ctx, store, rowPath, file, opts)
		_ = file.Close()
		if checkErr != nil {
			return checkErr
		}
		if !report.Passed() {
			detail := ""
			if len(report.Examples) > 0 {
				ex := report.Examples[0]
				detail = fmt.Sprintf(" (first: line %d [%s] %s)", ex.Line, ex.Kind, ex.Detail)
			}
			return fmt.Errorf("training bundle %s has %d invalid row(s)%s: %w", rowPath, report.RowsWithProblems, detail, constants.ErrEvaluationTrainingDataInvalid)
		}
	}
	return nil
}

// releaseLocalModelsBeforeTraining unloads every resident model from the local
// inference provider through ztd's governed release path so GPU VRAM is free
// before scripts/lora.py loads the model for training.
func releaseLocalModelsBeforeTraining(cmd *cobra.Command, deps nativeEvalDeps, providerClass, inferenceSession, executionID string) error {
	env, err := resolveGovernedModelMaintenanceSession(cmd, deps, inferenceSession, []string{providerClass})
	if err != nil {
		return fmt.Errorf("release local models before training: %w", err)
	}
	residency, err := evaluation.NewProviderModelResidency(env.ModelDispatcher, env.Maintenance.TargetOperatorSessionID, env.Maintenance.NewID)
	if err != nil {
		return fmt.Errorf("release local models before training: %w", err)
	}
	runID := "training-job"
	if strings.TrimSpace(executionID) != "" {
		runID = "training-job-" + strings.TrimSpace(executionID)
	}
	released, err := residency.ReleaseAllExcept(cmd.Context(), evaluation.ModelResidencyRelease{RunID: runID})
	if err != nil {
		return fmt.Errorf("release local models before training: %w", err)
	}
	if len(released) > 0 {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Released resident local model(s) before training: %s\n", strings.Join(released, ", "))
	}
	return nil
}

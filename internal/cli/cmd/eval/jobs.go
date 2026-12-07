// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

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
	)
	return cmd
}

type jobsCreateFlags struct {
	dataDirs          []string
	outputDir         string
	trialPrefix       string
	epochs            []int
	ranks             []int
	learningRate      float64
	maxLength         int
	seed              uint64
	suiteID           string
	judgeTag          string
	baselineRun       string
	skipBaseline      bool
	publish           bool
	llamaCppEndpoint  string
	llamaCppModelRoot string
	llamaCppRoot      string
	exportLoraBin     string
}

func jobsCreateCmd(deps nativeEvalDeps) *cobra.Command {
	flags := jobsCreateFlags{
		epochs:       []int{1, 2},
		ranks:        []int{8, 16},
		learningRate: 2e-4,
		maxLength:    4096,
		seed:         1,
		suiteID:      evaluation.DefaultSuiteID,
		judgeTag:     evaluation.DefaultJudgeServedModelTag,
		publish:      true,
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
			if baseVariant.GetProviderClass() != constants.InferenceProviderLlamaCpp && baseVariant.GetProviderClass() != constants.InferenceProviderOllama {
				return fmt.Errorf("evaluation: jobs create: %w: %s runs on %q", constants.ErrEvaluationTrainingModelUnsupported, baseVariant.GetServedModelTag(), baseVariant.GetProviderClass())
			}
			if _, err := evaluation.ResolveCampaignJudge(variants, flags.judgeTag); err != nil {
				return fmt.Errorf("evaluation: jobs create: --judge: %w", err)
			}
			if _, _, err := evaluation.NewStore(files).LoadSuiteCatalog(cmd.Context(), flags.suiteID); err != nil {
				return fmt.Errorf("evaluation: jobs create: --suite: %w", err)
			}
			if _, err := evaluation.LoadTrainingBlend(files, flags.dataDirs, flags.seed); err != nil {
				return fmt.Errorf("evaluation: jobs create: %w", err)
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
			trialPrefix := strings.TrimSpace(flags.trialPrefix)
			if trialPrefix == "" {
				trialPrefix = baseVariant.GetServedModelTag() + "-" + evaluation.SanitizeModelTag(name)
			}
			cells, err := buildMatrixCells(flags.epochs, flags.ranks)
			if err != nil {
				return fmt.Errorf("evaluation: jobs create: %w", err)
			}
			if flags.baselineRun != "" {
				if _, _, err := evaluation.LocateRun(cmd.Context(), files, flags.baselineRun); err != nil {
					return fmt.Errorf("evaluation: jobs create: --baseline-run: %w", err)
				}
			}
			job := &evaluation.TrainingJob{
				TrainingJobDefinition: evaluation.TrainingJobDefinition{
					Name:              name,
					BaseModel:         baseVariant.GetServedModelTag(),
					TrialPrefix:       evaluation.SanitizeModelTag(trialPrefix),
					DataDirs:          absDataDirs,
					OutputDir:         absOutputDir,
					SuiteID:           flags.suiteID,
					JudgeTag:          flags.judgeTag,
					Cells:             cells,
					LearningRate:      flags.learningRate,
					MaxLength:         flags.maxLength,
					Seed:              flags.seed,
					BaselineRunID:     strings.TrimSpace(flags.baselineRun),
					SkipBaseline:      flags.skipBaseline,
					Publish:           flags.publish,
					LlamaCppEndpoint:  strings.TrimSpace(flags.llamaCppEndpoint),
					LlamaCppModelRoot: strings.TrimSpace(flags.llamaCppModelRoot),
					LlamaCppRoot:      strings.TrimSpace(flags.llamaCppRoot),
					ExportLoraBin:     strings.TrimSpace(flags.exportLoraBin),
				},
				Executions: []evaluation.TrainingJobExecution{},
			}
			if err := evaluation.SaveTrainingJob(cmd.Context(), files, job); err != nil {
				return err
			}
			return writeTrainingJob(cmd, job)
		},
	}
	cmd.Flags().StringArrayVar(&flags.dataDirs, trainDataFlag, nil, "Query bundle (from 'ztd eval query --output-dir') to train on; repeat to blend")
	cmd.Flags().StringVar(&flags.outputDir, "output-dir", "", "Base directory for per-cell training outputs (default ./datasets/lora/<job>)")
	cmd.Flags().StringVar(&flags.trialPrefix, "trial-prefix", "", "Prefix for merged trial model IDs (default <base>-<job>)")
	cmd.Flags().IntSliceVar(&flags.epochs, "epochs", flags.epochs, "Epoch counts to sweep in order")
	cmd.Flags().IntSliceVar(&flags.ranks, "ranks", flags.ranks, "LoRA ranks to sweep in order")
	cmd.Flags().Float64Var(&flags.learningRate, "learning-rate", flags.learningRate, "Peak learning rate")
	cmd.Flags().IntVar(&flags.maxLength, "max-length", flags.maxLength, "Maximum example token length; longer examples are skipped")
	cmd.Flags().Uint64Var(&flags.seed, "seed", flags.seed, "Seed for dataset shuffle and trainer")
	cmd.Flags().StringVar(&flags.suiteID, "suite", flags.suiteID, "Evaluation suite for baseline and trial campaigns")
	cmd.Flags().StringVar(&flags.judgeTag, "judge", flags.judgeTag, "Judge model tag for baseline and trial campaigns")
	cmd.Flags().StringVar(&flags.baselineRun, "baseline-run", "", "Existing baseline run ID to compare against (skips running a new baseline)")
	cmd.Flags().BoolVar(&flags.skipBaseline, "skip-baseline", false, "Skip baseline campaign and comparison steps")
	cmd.Flags().BoolVar(&flags.publish, "publish", true, "Publish baseline and trial runs to the evaluation mirror")
	cmd.Flags().StringVar(&flags.llamaCppEndpoint, trainLlamaCppEndpointFlag, "", "llama-server router endpoint (default http://127.0.0.1:11480)")
	cmd.Flags().StringVar(&flags.llamaCppModelRoot, "llamacpp-model-root", "", "llama.cpp --models-dir root for merged GGUF output (defaults to Gateway launch profile)")
	cmd.Flags().StringVar(&flags.llamaCppRoot, "llama-cpp-root", "", "llama.cpp checkout containing convert_lora_to_gguf.py")
	cmd.Flags().StringVar(&flags.exportLoraBin, "export-lora-bin", "", "Path to llama-export-lora executable")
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
			return runTrainingCampaignStep(cmd, deps, files, projectRoot, job.BaseModel, job.SuiteID, job.JudgeTag, job.Publish, step, func(runID string) {
				execution.BaselineRunID = runID
			})
		case evaluation.TrainingJobStepTrain:
			return runTrainingTrainStep(cmd, files, projectRoot, job, execution, step)
		case evaluation.TrainingJobStepMerge:
			return runTrainingMergeStep(cmd, files, projectRoot, job, step)
		case evaluation.TrainingJobStepFreeze:
			_, err := runModelsFreeze(cmd, deps, constants.InferenceProviderLlamaCpp, "", false, true)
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
			return runTrainingCampaignStep(cmd, deps, files, projectRoot, step.TrialTag, job.SuiteID, job.JudgeTag, job.Publish, step, func(runID string) {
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
	projectRoot, modelTag, suiteID, judgeTag string,
	publish bool,
	step *evaluation.TrainingJobStep,
	recordRun func(string),
) error {
	variants, err := newModelInventories(files, projectRoot).variants(cmd.Context(), modelScopeRegistry)
	if err != nil {
		return fmt.Errorf("read registry: %w", err)
	}
	matched, err := selectVariantsByID(variants, []string{modelTag})
	if err != nil {
		return err
	}
	judge, err := evaluation.ResolveCampaignJudge(variants, judgeTag)
	if err != nil {
		return err
	}
	campaignID := step.CampaignID
	if _, archived, err := evaluation.LocateCampaign(cmd.Context(), files, campaignID); errors.Is(err, constants.ErrNotFound) || archived {
		created, err := createCampaign(cmd.Context(), deps, files, campaignCreateSpec{
			CampaignID:             campaignID,
			Variants:               []*evalv1.ModelVariant{matched[0]},
			Repetitions:            1,
			SuiteID:                suiteID,
			VersionOnCatalogChange: true,
			Platform:               platformIdentity(cmd),
			Judge:                  judge,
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
		if _, err := executeRun(cmd, deps, runExecuteOptions{RunID: step.RunID, Publish: publish, Daemon: true, ProviderFailureLimit: rolloutProviderFailureLimit}); err != nil {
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
		ProviderFailureLimit: rolloutProviderFailureLimit,
	})
	if result != nil && result.RunID != "" {
		step.RunID = result.RunID
		recordRun(result.RunID)
	}
	return err
}

func runTrainingTrainStep(cmd *cobra.Command, files fs.RuntimeFileService, projectRoot string, job *evaluation.TrainingJob, execution *evaluation.TrainingJobExecution, step *evaluation.TrainingJobStep) error {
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
		Epochs:       step.Epochs,
		Rank:         step.Rank,
		LearningRate: job.LearningRate,
		MaxLength:    job.MaxLength,
		Seed:         job.Seed,
	}
	blend, err := evaluation.LoadTrainingBlend(files, job.DataDirs, job.Seed)
	if err != nil {
		return err
	}
	set, err := evaluation.WriteTrainingSet(cmd.Context(), files, step.OutputDir, blend, evaluation.TrainingManifest{
		VariantID:       variant.GetVariantId(),
		ServedModelTag:  variant.GetServedModelTag(),
		ModelDigest:     variant.GetModelDigest(),
		ProviderClass:   variant.GetProviderClass(),
		Hyperparameters: hyper,
	})
	if err != nil {
		return err
	}

	providerArgs, err := trainProviderArgs(cmd, variant, "", job.LlamaCppEndpoint)
	if err != nil {
		return err
	}
	if variant.GetProviderClass() == constants.InferenceProviderLlamaCpp && strings.TrimSpace(job.LlamaCppEndpoint) == "" {
		if ggufPath := resolveManagedLlamaCppGGUF(files, job.LlamaCppModelRoot, variant.GetServedModelTag()); ggufPath != "" {
			providerArgs = append(providerArgs, "--llamacpp-gguf", ggufPath)
		}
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
	convertScript, llamaCppRoot, err := resolveLlamaCppConvertScript(job.LlamaCppRoot)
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
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(),
		"Compare %s vs %s: base=%d/%d (%.3f) trial=%d/%d (%.3f) improvements=%d regressions=%d\n",
		execution.BaselineRunID, cell.TrialRunID,
		cmp.Left.Passed, cmp.Left.Cells, cmp.Left.MeanScore,
		cmp.Right.Passed, cmp.Right.Cells, cmp.Right.MeanScore,
		cmp.Improvements, cmp.Regressions,
	)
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

func resolveLlamaCppConvertScript(configuredRoot string) (scriptPath, root string, err error) {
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
		script := filepath.Join(candidate, "convert_lora_to_gguf.py")
		if info, statErr := os.Stat(script); statErr == nil && !info.IsDir() {
			return script, candidate, nil
		}
	}
	return "", "", fmt.Errorf("convert_lora_to_gguf.py not found (pass --llama-cpp-root): %w", constants.ErrEvaluationTrainingMergeUnavailable)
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

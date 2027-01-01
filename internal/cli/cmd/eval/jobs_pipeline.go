// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/governance"
)

func jobsPipelineCmd(deps nativeEvalDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pipelines",
		Short: "Validate, run, and inspect declarative posttrain-kit training pipelines",
		Long: `Manage declarative ztd-training-pipeline-v1 multi-stage post-training DAGs
(baseline -> synthesize_drills -> harvest_surprises -> sft -> grpo -> smpo ->
decider -> merge -> freeze -> eval -> compare) backed by posttrain-kit and the
compiled Go Policy Oracle, enforcing the Autochthon Standing-Floor rollback invariant.`,
	}
	addLeaves(cmd,
		jobsPipelineValidateCmd(),
		jobsPipelineRunCmd(deps),
		jobsPipelineStatusCmd(deps),
		jobsPipelineListCmd(deps),
	)
	return cmd
}

type pipelineValidateJSON struct {
	Valid          bool                                   `json:"valid"`
	ManifestPath   string                                 `json:"manifest_path"`
	ManifestDigest string                                 `json:"manifest_digest"`
	Name           string                                 `json:"name"`
	Backend        string                                 `json:"backend"`
	DomainPack     string                                 `json:"domain_pack,omitempty"`
	PackDigest     string                                 `json:"pack_digest,omitempty"`
	BaseModel      string                                 `json:"base_model"`
	Stages         []evaluation.TrainingPipelineStageSpec `json:"stages"`
}

func jobsPipelineValidateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "validate <pipeline.yaml>",
		Short: "Validate a ztd-training-pipeline-v1 manifest and its referenced Domain Policy Pack",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			manifestPath := strings.TrimSpace(args[0])
			manifest, digest, err := evaluation.LoadTrainingPipelineManifest(manifestPath)
			if err != nil {
				return err
			}
			packDigest := ""
			if strings.TrimSpace(manifest.DomainPack) != "" {
				pack, err := governance.LoadDomainPack(manifest.DomainPack)
				if err != nil {
					return fmt.Errorf("evaluation: jobs pipeline validate: domain_pack %q: %w", manifest.DomainPack, err)
				}
				packDigest = pack.PackDigest
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), pipelineValidateJSON{
					Valid:          true,
					ManifestPath:   manifestPath,
					ManifestDigest: digest,
					Name:           manifest.Name,
					Backend:        manifest.Backend,
					DomainPack:     manifest.DomainPack,
					PackDigest:     packDigest,
					BaseModel:      manifest.BaseModel,
					Stages:         manifest.Stages,
				})
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "VALID pipeline %s (%s)\n", manifest.Name, manifest.Backend)
			_, _ = fmt.Fprintf(out, "  manifest_digest: %s\n", digest)
			_, _ = fmt.Fprintf(out, "  base_model:      %s\n", manifest.BaseModel)
			if manifest.DomainPack != "" {
				_, _ = fmt.Fprintf(out, "  domain_pack:     %s (digest %s)\n", manifest.DomainPack, packDigest)
			}
			_, _ = fmt.Fprintf(out, "  stages (%d):\n", len(manifest.Stages))
			for i, st := range manifest.Stages {
				_, _ = fmt.Fprintf(out, "    %d. %s [%s]\n", i+1, st.ID, st.Kind)
			}
			return nil
		},
	}
}

func jobsPipelineRunCmd(deps nativeEvalDeps) *cobra.Command {
	var (
		pythonBin string
		dryRun    bool
	)
	cmd := &cobra.Command{
		Use:   "run <pipeline.yaml>",
		Short: "Execute a declarative posttrain-kit training pipeline with standing-floor gating",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			manifestPath := strings.TrimSpace(args[0])
			manifest, digest, err := evaluation.LoadTrainingPipelineManifest(manifestPath)
			if err != nil {
				return err
			}
			cfg, files, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			ztdBin, err := os.Executable()
			if err != nil {
				ztdBin = filepath.Join(cfg.ProjectRoot, "ztd")
			}
			executor := &cliPipelineStageExecutor{
				files:     files,
				pythonBin: strings.TrimSpace(pythonBin),
				dryRun:    dryRun,
				stdout:    cmd.OutOrStdout(),
				stderr:    cmd.ErrOrStderr(),
			}
			state, err := evaluation.RunTrainingPipeline(cmd.Context(), files, manifest, digest, executor, cfg.ProjectRoot, ztdBin)
			if err != nil {
				return err
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), state)
			}
			return writePipelineStateSummary(cmd.OutOrStdout(), state)
		},
	}
	cmd.Flags().StringVar(&pythonBin, "python", "", "Python executable inside posttrain-kit environment (default: posttrain-kit/.venv/bin/python)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Plan and persist stage commands without invoking GPU training subprocesses")
	return cmd
}

func jobsPipelineStatusCmd(deps nativeEvalDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "status <name>",
		Short: "Show persisted state and standing-floor champion of a training pipeline",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, files, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			state, err := evaluation.LoadTrainingPipelineState(cmd.Context(), files, strings.TrimSpace(args[0]))
			if err != nil {
				return err
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), state)
			}
			return writePipelineStateSummary(cmd.OutOrStdout(), state)
		},
	}
}

func jobsPipelineListCmd(deps nativeEvalDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List persisted training pipeline states",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, files, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			states, err := evaluation.ListTrainingPipelineStates(cmd.Context(), files)
			if err != nil {
				return err
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), states)
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "NAME\tBACKEND\tSTATUS\tSTAGES\tSTANDING_FLOOR\tUPDATED_AT")
			for _, st := range states {
				floor := "-"
				if st.StandingFloor != nil {
					floor = fmt.Sprintf("%s (%d/%d)", st.StandingFloor.ModelTag, st.StandingFloor.Passed, st.StandingFloor.Total)
				}
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\n",
					st.Name, st.Backend, st.Status, len(st.Stages), floor, st.UpdatedAt)
			}
			return w.Flush()
		},
	}
}

type cliPipelineStageExecutor struct {
	files     fs.RuntimeFileService
	pythonBin string
	dryRun    bool
	stdout    io.Writer
	stderr    io.Writer
}

func (e *cliPipelineStageExecutor) ExecuteStage(
	ctx context.Context,
	input evaluation.PipelineStageExecutionInput,
) (*evaluation.PipelineStageOutcome, error) {
	st := input.Stage
	switch st.Kind {
	case evaluation.PipelineStageSynthesizeDrills,
		evaluation.PipelineStageSFT,
		evaluation.PipelineStageGRPO,
		evaluation.PipelineStageSMPO,
		evaluation.PipelineStageDecider:
		argv, extraEnv, err := evaluation.BuildPosttrainKitCommand(
			e.pythonBin,
			input.PosttrainKitRoot,
			input.ZtdBinary,
			input.Manifest,
			st,
		)
		if err != nil {
			return nil, err
		}
		if e.dryRun {
			_, _ = fmt.Fprintf(e.stderr, "[pipeline dry-run] %s (%s): %s\n", st.ID, st.Kind, strings.Join(argv, " "))
			return &evaluation.PipelineStageOutcome{
				ArtifactPath:   st.OutputPath,
				ArtifactDigest: dryRunDigest(st.ID, strings.Join(argv, " ")),
				Notes:          "dry-run: " + strings.Join(argv, " "),
			}, nil
		}
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) // #nosec G204 -- typed internal posttrain-kit runner
		cmd.Dir = input.PosttrainKitRoot
		cmd.Stdout = e.stderr
		cmd.Stderr = e.stderr
		cmd.Env = os.Environ()
		for k, v := range extraEnv {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("%w: %s failed: %w", constants.ErrEvaluationTrainerUnavailable, st.ID, err)
		}
		return &evaluation.PipelineStageOutcome{
			ArtifactPath:   st.OutputPath,
			ArtifactDigest: fileOrLabelDigest(st.OutputPath, st.ID),
		}, nil

	case evaluation.PipelineStageHarvestSurprises:
		if e.dryRun {
			return &evaluation.PipelineStageOutcome{
				ArtifactPath:   st.OutputPath,
				ArtifactDigest: dryRunDigest(st.ID, "harvest_surprises"),
				Notes:          "dry-run: harvest local surprises",
			}, nil
		}
		svc, err := evaluation.NewQueryService(e.files)
		if err != nil {
			return nil, err
		}
		exclude := st.HoldoutSuites
		if len(exclude) == 0 && input.Manifest.HoldoutSuite != "" {
			exclude = []string{input.Manifest.HoldoutSuite}
		}
		res, err := svc.HarvestSurprises(ctx, evaluation.SurpriseHarvestOptions{
			Filter: evaluation.QueryFilter{
				IncludeArchived: true,
				ExcludeSuites:   exclude,
			},
			DomainPack:    input.Manifest.DomainPack,
			IncludeDrills: true,
		})
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(st.OutputPath) != "" {
			if _, err := evaluation.ExportSurpriseHarvest(ctx, e.files, res, st.OutputPath); err != nil {
				return nil, err
			}
		}
		return &evaluation.PipelineStageOutcome{
			ArtifactPath:   st.OutputPath,
			ArtifactDigest: dryRunDigest(st.ID, fmt.Sprintf("surprises=%d", res.Summary.TotalSurprises)),
			Notes:          fmt.Sprintf("harvested %d surprises (%d GRPO drills)", res.Summary.TotalSurprises, res.Summary.GRPODrillsReady),
		}, nil

	default:
		if e.dryRun {
			return &evaluation.PipelineStageOutcome{
				ModelTag:       st.ModelTag,
				ArtifactPath:   st.OutputPath,
				ArtifactDigest: dryRunDigest(st.ID, string(st.Kind)),
				Notes:          fmt.Sprintf("dry-run: %s stage planned (active_adapter=%s)", st.Kind, input.ActiveAdapter),
			}, nil
		}
		return &evaluation.PipelineStageOutcome{
			ModelTag:       st.ModelTag,
			ArtifactPath:   input.ActiveAdapter,
			ArtifactDigest: input.ActiveDigest,
			Notes:          fmt.Sprintf("stage %s recorded (external eval/freeze runner hook)", st.Kind),
		}, nil
	}
}

func dryRunDigest(stageID, payload string) string {
	sum := sha256.Sum256([]byte(stageID + "|" + payload))
	return hex.EncodeToString(sum[:])
}

func fileOrLabelDigest(targetPath, label string) string {
	if strings.TrimSpace(targetPath) != "" {
		if raw, err := os.ReadFile(targetPath); err == nil { // #nosec G304 -- pipeline artifact outside .ztd/
			sum := sha256.Sum256(raw)
			return hex.EncodeToString(sum[:])
		}
	}
	return dryRunDigest(label, targetPath)
}

func writePipelineStateSummary(out io.Writer, state *evaluation.TrainingPipelineState) error {
	_, _ = fmt.Fprintf(out, "Pipeline:        %s (%s)\n", state.Name, state.Status)
	_, _ = fmt.Fprintf(out, "Backend:         %s\n", state.Backend)
	_, _ = fmt.Fprintf(out, "Base model:      %s\n", state.BaseModel)
	if state.DomainPack != "" {
		_, _ = fmt.Fprintf(out, "Domain pack:     %s\n", state.DomainPack)
	}
	if state.StandingFloor != nil {
		_, _ = fmt.Fprintf(out, "Standing floor:  %s (digest=%s, %d/%d, policy_violations=%d, loops=%d)\n",
			state.StandingFloor.ModelTag,
			state.StandingFloor.ArtifactDigest,
			state.StandingFloor.Passed,
			state.StandingFloor.Total,
			state.StandingFloor.PolicyViolations,
			state.StandingFloor.RepetitionLoops,
		)
	}
	_, _ = fmt.Fprintf(out, "Stages (%d):\n", len(state.Stages))
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "  STAGE_ID\tKIND\tSTATUS\tROLLED_BACK\tGATE_REASON")
	for _, st := range state.Stages {
		reason := "-"
		if st.GateDecision != nil {
			reason = st.GateDecision.Reason
		} else if st.Error != "" {
			reason = st.Error
		}
		_, _ = fmt.Fprintf(w, "  %s\t%s\t%s\t%t\t%s\n", st.StageID, st.Kind, st.Status, st.RolledBack, reason)
	}
	return w.Flush()
}

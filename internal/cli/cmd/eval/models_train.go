// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/cli/serve"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/llamacpp"
	"github.com/zerotrustdata/ztd/internal/pkg/ssh"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

const (
	trainDataFlag             = "data"
	trainOllamaEndpointFlag   = "ollama-endpoint"
	trainLlamaCppEndpointFlag = "llamacpp-endpoint"
	trainBaseWeightsFlag      = "base-weights"
	trainUVExecutable         = "uv"
	trainBaseWeightsUsage     = "Hugging Face checkpoint directory of the served llamacpp model; trains it in 4-bit (QLoRA) instead of the served GGUF dequantized to bf16. The trainer refuses a checkpoint whose chat template or norm weights differ from the served GGUF"
)

type trainCLIFlags struct {
	dataDirs         []string
	outputDir        string
	hyper            evaluation.TrainingHyperparameters
	ollamaEndpoint   string
	llamaCppEndpoint string
	baseWeights      string
	dryRun           bool
}

// trainReportJSON is the --json report of models train.
type trainReportJSON struct {
	*evaluation.TrainingSet
	Command []string `json:"command"`
	DryRun  bool     `json:"dry_run"`
}

func modelsTrainCmd(deps nativeEvalDeps) *cobra.Command {
	var flags trainCLIFlags
	cmd := &cobra.Command{
		Use:   "train <model>",
		Short: "Train a LoRA adapter for a registry model on curated query conversations",
		Long: `Train a LoRA adapter for a local registry model (ztd-engine, llamacpp, or ollama) on
conversations curated by ztd eval query.

Each --data is a bundle written by 'ztd eval query ... --output-dir'. Its
conversations.jsonl rows are validated, blended with the other bundles, and
shuffled with --seed into <output-dir>/train.jsonl beside training.json, the
provenance record (base model digest, source digests, hyperparameters). The
query decides what the model learns: select the behavior to reinforce (for
example --verdict PASS --judge-pass), not breaches.

Training runs scripts/lora.py through uv on this host. The trainer loads the
model's own GGUF from the inference provider, dequantized to bf16, renders each
prompt through that provider, trains a LoRA on assistant tokens only, and writes
a PEFT adapter to <output-dir>/adapter. --base-weights trains the served
model's Hugging Face checkpoint in 4-bit instead, for a model the GGUF loader
cannot rebuild or the GPU cannot hold in bf16; the trainer first checks that
the checkpoint's chat template and norm weights match the served GGUF.
--dry-run writes the training set and prints the trainer command instead.

Examples:
  ztd eval query --verdict PASS --judge-pass --clean-conversation --archived --output-dir ./data/pass
  ztd eval query --scenario 'tool-*' --verdict PASS --archived --output-dir ./data/tools
  ztd eval models train qwen3:4b --data ./data/pass --data ./data/tools --output-dir ./lora/qwen3-4b`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runModelsTrainCmd(cmd, deps, strings.TrimSpace(args[0]), &flags)
		},
	}
	cmd.Flags().StringArrayVar(&flags.dataDirs, trainDataFlag, nil, "Query bundle (from 'ztd eval query --output-dir') to train on; repeat to blend bundles")
	cmd.Flags().StringVar(&flags.outputDir, "output-dir", "", "New or empty directory for train.jsonl, training.json, and the adapter (outside .ztd/)")
	cmd.Flags().IntVar(&flags.hyper.Epochs, "epochs", 2, "Passes over the training set")
	cmd.Flags().IntVar(&flags.hyper.Rank, "rank", 16, "LoRA rank (alpha is twice the rank)")
	cmd.Flags().Float64Var(&flags.hyper.LearningRate, "learning-rate", 2e-4, "Peak learning rate")
	cmd.Flags().IntVar(&flags.hyper.MaxLength, "max-length", 4096, "Longest training example in tokens; longer examples are skipped, never truncated")
	cmd.Flags().Uint64Var(&flags.hyper.Seed, "seed", 0, "Seed for the blend shuffle and the trainer")
	cmd.Flags().StringVar(&flags.hyper.LoraTargets, "lora-targets", "", "LoRA linear module group to adapt: all, mlp, or attn (default: all)")
	cmd.Flags().StringVar(&flags.hyper.Objective, "objective", evaluation.TrainingObjectiveSFT, "Training objective: sft (conversations.jsonl) or smpo (preference pairs smpo.jsonl)")
	cmd.Flags().Float64Var(&flags.hyper.SMPOBeta, "smpo-beta", evaluation.DefaultSMPOBeta, "SMPO margin scaling factor beta (--objective smpo)")
	cmd.Flags().Float64Var(&flags.hyper.SMPOTargetMargin, "smpo-target-margin", evaluation.DefaultSMPOTargetMargin, "SMPO target length-normalized log-prob margin (--objective smpo)")
	cmd.Flags().StringVar(&flags.hyper.SMPOLossType, "smpo-loss-type", evaluation.DefaultSMPOLossType, "SMPO margin loss shape: smooth_lower_bound, sigmoid, hinge, or ipo (--objective smpo)")
	cmd.Flags().Float64Var(&flags.hyper.SMPOSFTRatio, "smpo-sft-ratio", 0.0, "SMPO auxiliary chosen-reply SFT loss weight (--objective smpo)")
	cmd.Flags().StringVar(&flags.hyper.EnableThinking, "enable-thinking", "", "Chat-template thinking mode passed to scripts/lora.py: auto, on, or off (default: auto)")
	cmd.Flags().BoolVar(&flags.hyper.No4Bit, "no-4bit", false, "Load --base-weights in bf16 instead of 4-bit NF4")
	cmd.Flags().StringVar(&flags.ollamaEndpoint, trainOllamaEndpointFlag, os.Getenv(string(constants.EnvVar.OllamaEndpoint)), "Ollama server that serves an ollama model's GGUF (default $"+string(constants.EnvVar.OllamaEndpoint)+", else the trainer's $OLLAMA_HOST or localhost)")
	cmd.Flags().StringVar(&flags.llamaCppEndpoint, trainLlamaCppEndpointFlag, "", "llama-server router that serves a llamacpp model's GGUF (default http://127.0.0.1:11480)")
	cmd.Flags().StringVar(&flags.baseWeights, trainBaseWeightsFlag, "", trainBaseWeightsUsage)
	cmd.Flags().BoolVar(&flags.dryRun, "dry-run", false, "Write the training set and print the trainer command without training")
	_ = cmd.MarkFlagRequired(trainDataFlag)
	return cmd
}

// runModelsTrainCmd validates the request, writes the training set, and runs
// the trainer, or prints its command under --dry-run. Every refusal returns
// before anything is written.
func runModelsTrainCmd(cmd *cobra.Command, deps nativeEvalDeps, modelID string, flags *trainCLIFlags) error {
	if err := validateTrainFlags(flags); err != nil {
		return err
	}
	cfg, fileSvc, err := nativeEvalEnvironment(cmd, deps)
	if err != nil {
		return err
	}
	variants, err := newModelInventories(fileSvc, cfg.ProjectRoot).variants(cmd.Context(), modelScopeRegistry)
	if err != nil {
		return fmt.Errorf("evaluation: models train: read registry: %w", err)
	}
	matched, err := selectVariantsByID(variants, []string{modelID})
	if err != nil {
		return fmt.Errorf("evaluation: models train: %w", err)
	}
	variant := matched[0]
	providerArgs, err := trainerModelArgs(cmd, fileSvc, variant, "", flags.ollamaEndpoint, flags.llamaCppEndpoint, flags.baseWeights)
	if err != nil {
		return err
	}
	trainer := filepath.Join(cfg.ProjectRoot, constants.EvaluationLoRATrainerRelPath)
	if _, err := os.Stat(trainer); err != nil {
		return fmt.Errorf("evaluation: models train: %w: %s: %w", constants.ErrEvaluationTrainerUnavailable, trainer, err)
	}
	uv := trainUVExecutable
	if !flags.dryRun {
		if uv, err = exec.LookPath(trainUVExecutable); err != nil {
			return fmt.Errorf("evaluation: models train: %w: uv is not on PATH (https://docs.astral.sh/uv/): %w", constants.ErrEvaluationTrainerUnavailable, err)
		}
	}

	manifest := evaluation.TrainingManifest{
		VariantID:       variant.GetVariantId(),
		ServedModelTag:  variant.GetServedModelTag(),
		ModelDigest:     variant.GetModelDigest(),
		ProviderClass:   variant.GetProviderClass(),
		BaseWeights:     flags.baseWeights,
		Hyperparameters: flags.hyper,
	}
	var set *evaluation.TrainingSet
	if strings.TrimSpace(flags.hyper.Objective) == evaluation.TrainingObjectiveSMPO {
		blend, err := evaluation.LoadSMPOTrainingBlend(fileSvc, flags.dataDirs, flags.hyper.Seed)
		if err != nil {
			return fmt.Errorf("evaluation: models train: %w", err)
		}
		set, err = evaluation.WriteSMPOTrainingSet(cmd.Context(), fileSvc, flags.outputDir, blend, manifest)
		if err != nil {
			return fmt.Errorf("evaluation: models train: %w", err)
		}
	} else {
		blend, err := evaluation.LoadTrainingBlend(fileSvc, flags.dataDirs, flags.hyper.Seed)
		if err != nil {
			return fmt.Errorf("evaluation: models train: %w", err)
		}
		set, err = evaluation.WriteTrainingSet(cmd.Context(), fileSvc, flags.outputDir, blend, manifest)
		if err != nil {
			return fmt.Errorf("evaluation: models train: %w", err)
		}
	}

	argv := trainerArgv(uv, trainer, providerArgs, set, flags.hyper)
	report := trainReportJSON{TrainingSet: set, Command: argv, DryRun: flags.dryRun}
	jsonOut := output.JSONEnabled(cmd)
	out := cmd.OutOrStdout()
	if !jsonOut {
		_, _ = fmt.Fprintf(out, "Wrote %d conversations from %d bundle(s) to %s\nProvenance: %s\n",
			set.Manifest.Conversations, len(set.Manifest.Sources), set.TrainPath, set.ManifestPath)
	}
	if flags.dryRun {
		if jsonOut {
			return output.WriteJSON(out, report)
		}
		quoted := make([]string, len(argv))
		for i, arg := range argv {
			quoted[i] = ssh.QuoteArg(arg)
		}
		_, err = fmt.Fprintf(out, "Train with:\n  %s\n", strings.Join(quoted, " "))
		return err
	}

	if err := runTrainer(cmd, cfg.ProjectRoot, argv, cmd.ErrOrStderr()); err != nil {
		return err
	}
	if jsonOut {
		return output.WriteJSON(out, report)
	}
	return writeTrainNextSteps(out, set)
}

// resolveManagedLlamaCppGGUF resolves the single-shard GGUF file for tag from
// explicitModelRoot or the persisted managed Gateway launch profile so the
// trainer can load weights and render templates directly without touching the
// keyed managed router.
func resolveManagedLlamaCppGGUF(fileSvc fs.RuntimeFileService, explicitModelRoot, tag string) string {
	root := strings.TrimSpace(explicitModelRoot)
	if root == "" && fileSvc != nil {
		profile, err := serve.ReadLaunchProfile(fileSvc)
		if err == nil && profile.Config.InferenceLlamaCppManaged {
			root = strings.TrimSpace(profile.Config.InferenceLlamaCppModelRoot)
		}
	}
	if root == "" {
		return ""
	}
	model, err := llamacpp.ResolveModel(root, tag)
	if err != nil || len(model.Shards) != 1 {
		return ""
	}
	return model.Shards[0]
}

func validateTrainFlags(flags *trainCLIFlags) error {
	if strings.TrimSpace(flags.outputDir) == "" {
		return fmt.Errorf("evaluation: models train: --output-dir is required: %w", constants.ErrEvaluationFlagsInvalid)
	}
	hyper := flags.hyper
	if hyper.Epochs < 1 || hyper.Rank < 1 || hyper.LearningRate <= 0 || hyper.MaxLength < 1 {
		return fmt.Errorf("evaluation: models train: --epochs, --rank, --learning-rate, and --max-length must be positive: %w", constants.ErrEvaluationFlagsInvalid)
	}
	if err := evaluation.ValidateLoraTargets(strings.TrimSpace(hyper.LoraTargets)); err != nil {
		return fmt.Errorf("evaluation: models train: %w", err)
	}
	if err := evaluation.ValidateTrainingObjective(strings.TrimSpace(hyper.Objective)); err != nil {
		return fmt.Errorf("evaluation: models train: %w", err)
	}
	if err := evaluation.ValidateSMPOLossType(strings.TrimSpace(hyper.SMPOLossType)); err != nil {
		return fmt.Errorf("evaluation: models train: %w", err)
	}
	if err := evaluation.ValidateEnableThinking(strings.TrimSpace(hyper.EnableThinking)); err != nil {
		return fmt.Errorf("evaluation: models train: %w", err)
	}
	if strings.TrimSpace(hyper.Objective) == evaluation.TrainingObjectiveSMPO {
		if hyper.SMPOBeta <= 0 || hyper.SMPOTargetMargin < 0 || hyper.SMPOSFTRatio < 0 {
			return fmt.Errorf("evaluation: models train: --smpo-beta must be positive and --smpo-target-margin / --smpo-sft-ratio non-negative: %w", constants.ErrEvaluationFlagsInvalid)
		}
	}
	return nil
}

// trainProviderArgs names the served model for the trainer by provider class
// and refuses an endpoint flag set for the other class.
func trainProviderArgs(cmd *cobra.Command, variant *evalv1.ModelVariant, ollamaEndpoint, llamaCppEndpoint string) ([]string, error) {
	tag := variant.GetServedModelTag()
	switch class := variant.GetProviderClass(); class {
	case constants.InferenceProviderOllama:
		if cmd.Flags().Changed(trainLlamaCppEndpointFlag) {
			return nil, fmt.Errorf("evaluation: models train: --%s: %s runs on ollama: %w", trainLlamaCppEndpointFlag, tag, constants.ErrEvaluationFlagsInvalid)
		}
		args := []string{"--ollama", tag}
		if endpoint := strings.TrimSpace(ollamaEndpoint); endpoint != "" {
			args = append(args, "--ollama-host", endpoint)
		}
		return args, nil
	case constants.InferenceProviderLlamaCpp, constants.InferenceProviderZTDEngine:
		if cmd.Flags().Changed(trainOllamaEndpointFlag) {
			return nil, fmt.Errorf("evaluation: models train: --%s: %s runs on %s: %w", trainOllamaEndpointFlag, tag, class, constants.ErrEvaluationFlagsInvalid)
		}
		args := []string{"--llamacpp", tag}
		if endpoint := strings.TrimSpace(llamaCppEndpoint); endpoint != "" {
			args = append(args, "--llamacpp-host", endpoint)
		}
		return args, nil
	default:
		return nil, fmt.Errorf("evaluation: models train: %w: %s runs on %q", constants.ErrEvaluationTrainingModelUnsupported, tag, class)
	}
}

// trainerModelArgs selects what the trainer loads for variant. With
// baseWeights it trains that Hugging Face checkpoint in 4-bit and passes the
// served GGUF as the parity reference the trainer checks the checkpoint
// against; the served GGUF must resolve on this host. Otherwise it trains the
// served model itself, reading a llamacpp model's GGUF directly when the
// managed router's models directory resolves it.
func trainerModelArgs(cmd *cobra.Command, fileSvc fs.RuntimeFileService, variant *evalv1.ModelVariant, modelRoot, ollamaEndpoint, llamaCppEndpoint, baseWeights string) ([]string, error) {
	if strings.TrimSpace(baseWeights) == "" {
		args, err := trainProviderArgs(cmd, variant, ollamaEndpoint, llamaCppEndpoint)
		if err != nil {
			return nil, err
		}
		if (variant.GetProviderClass() == constants.InferenceProviderLlamaCpp || variant.GetProviderClass() == constants.InferenceProviderZTDEngine) && strings.TrimSpace(llamaCppEndpoint) == "" {
			if ggufPath := resolveManagedLlamaCppGGUF(fileSvc, modelRoot, variant.GetServedModelTag()); ggufPath != "" {
				args = append(args, "--llamacpp-gguf", ggufPath)
			}
		}
		return args, nil
	}
	tag := variant.GetServedModelTag()
	if variant.GetProviderClass() != constants.InferenceProviderLlamaCpp && variant.GetProviderClass() != constants.InferenceProviderZTDEngine {
		return nil, fmt.Errorf("evaluation: train: --%s: %w: %s runs on %q, not llamacpp or ztd-engine", trainBaseWeightsFlag, constants.ErrEvaluationTrainingModelUnsupported, tag, variant.GetProviderClass())
	}
	if !filepath.IsAbs(baseWeights) {
		return nil, fmt.Errorf("evaluation: train: --%s %s must be an absolute directory: %w", trainBaseWeightsFlag, baseWeights, constants.ErrEvaluationFlagsInvalid)
	}
	if info, err := os.Stat(filepath.Join(baseWeights, "config.json")); err != nil || info.IsDir() {
		return nil, fmt.Errorf("evaluation: train: --%s %s holds no config.json: %w", trainBaseWeightsFlag, baseWeights, constants.ErrEvaluationFlagsInvalid)
	}
	ggufPath := resolveManagedLlamaCppGGUF(fileSvc, modelRoot, tag)
	if ggufPath == "" {
		return nil, fmt.Errorf("evaluation: train: --%s: the served GGUF of %s does not resolve on this host, so the checkpoint cannot be checked against it: %w", trainBaseWeightsFlag, tag, constants.ErrEvaluationFlagsInvalid)
	}
	return []string{"--model", baseWeights, "--llamacpp-gguf", ggufPath}, nil
}

func trainerArgv(uv, trainer string, providerArgs []string, set *evaluation.TrainingSet, hyper evaluation.TrainingHyperparameters) []string {
	argv := append([]string{uv, "run", trainer}, providerArgs...)
	argv = append(argv,
		"--data", set.TrainPath,
		"--output-dir", set.AdapterDir,
		"--epochs", strconv.Itoa(hyper.Epochs),
		"--rank", strconv.Itoa(hyper.Rank),
		"--learning-rate", strconv.FormatFloat(hyper.LearningRate, 'g', -1, 64),
		"--max-length", strconv.Itoa(hyper.MaxLength),
		"--seed", strconv.FormatUint(hyper.Seed, 10),
	)
	if hyper.GradAccum > 0 {
		argv = append(argv, "--grad-accum", strconv.Itoa(hyper.GradAccum))
	}
	if hyper.CudaMemFraction > 0 {
		argv = append(argv, "--cuda-mem-fraction", strconv.FormatFloat(hyper.CudaMemFraction, 'g', -1, 64))
	}
	if targets := strings.TrimSpace(hyper.LoraTargets); targets != "" {
		argv = append(argv, "--lora-targets", targets)
	}
	if et := strings.TrimSpace(hyper.EnableThinking); et != "" {
		argv = append(argv, "--enable-thinking", et)
	}
	if hyper.No4Bit {
		argv = append(argv, "--no-4bit")
	}
	if strings.TrimSpace(hyper.Objective) == evaluation.TrainingObjectiveSMPO {
		beta := hyper.SMPOBeta
		if beta <= 0 {
			beta = evaluation.DefaultSMPOBeta
		}
		lossType := strings.TrimSpace(hyper.SMPOLossType)
		if lossType == "" {
			lossType = evaluation.DefaultSMPOLossType
		}
		argv = append(argv,
			"--objective", evaluation.TrainingObjectiveSMPO,
			"--smpo-beta", strconv.FormatFloat(beta, 'g', -1, 64),
			"--smpo-target-margin", strconv.FormatFloat(hyper.SMPOTargetMargin, 'g', -1, 64),
			"--smpo-loss-type", lossType,
			"--smpo-sft-ratio", strconv.FormatFloat(hyper.SMPOSFTRatio, 'g', -1, 64),
		)
		if ref := strings.TrimSpace(hyper.SMPOReference); ref != "" {
			argv = append(argv, "--smpo-reference", ref)
		}
		if hyper.SMPOThoughtWeight > 0 {
			argv = append(argv, "--smpo-thought-weight", strconv.FormatFloat(hyper.SMPOThoughtWeight, 'g', -1, 64))
		}
		if hyper.SMPOIgnorePairWeights {
			argv = append(argv, "--smpo-ignore-pair-weights")
		}
	}
	return argv
}

// runTrainer runs the trainer from the project root. Its progress goes to
// logWriter (typically stderr, optionally teed to a log file) so stdout stays
// the command's report.
func runTrainer(cmd *cobra.Command, projectRoot string, argv []string, logWriter io.Writer) error {
	if logWriter == nil {
		logWriter = cmd.ErrOrStderr()
	}
	trainCmd := exec.CommandContext(cmd.Context(), argv[0], argv[1:]...)
	trainCmd.Dir = projectRoot
	trainCmd.Stdout = logWriter
	trainCmd.Stderr = logWriter
	if err := trainCmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("evaluation: models train: trainer exited with status %d: %w", exitErr.ExitCode(), err)
		}
		return fmt.Errorf("evaluation: models train: run trainer: %w", err)
	}
	return nil
}

func writeTrainNextSteps(out io.Writer, set *evaluation.TrainingSet) error {
	gguf := filepath.Join(set.OutputDir, constants.EvaluationTrainingAdapterGGUFFilename)
	base := filepath.Join(set.AdapterDir, constants.EvaluationTrainingBaseConfigDirname)
	_, err := fmt.Fprintf(out, `Adapter: %s

To serve it, convert it to a GGUF LoRA with llama.cpp:
  python convert_lora_to_gguf.py --base %s --outfile %s %s
then load it with llama-server --lora %s, or create a new Ollama tag from a Modelfile:
  FROM %s
  ADAPTER %s
and bind the new tag's digest in the registry with: ztd eval models freeze
`, set.AdapterDir, base, gguf, set.AdapterDir, gguf, set.Manifest.ServedModelTag, gguf)
	return err
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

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
	trainUVExecutable         = "uv"
)

type trainCLIFlags struct {
	dataDirs         []string
	outputDir        string
	hyper            evaluation.TrainingHyperparameters
	ollamaEndpoint   string
	llamaCppEndpoint string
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
		Long: `Train a LoRA adapter for a local registry model (ollama or llamacpp) on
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
a PEFT adapter to <output-dir>/adapter. --dry-run writes the training set and
prints the trainer command instead.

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
	cmd.Flags().StringVar(&flags.ollamaEndpoint, trainOllamaEndpointFlag, os.Getenv(string(constants.EnvVar.OllamaEndpoint)), "Ollama server that serves an ollama model's GGUF (default $"+string(constants.EnvVar.OllamaEndpoint)+", else the trainer's $OLLAMA_HOST or localhost)")
	cmd.Flags().StringVar(&flags.llamaCppEndpoint, trainLlamaCppEndpointFlag, "", "llama-server router that serves a llamacpp model's GGUF (default http://127.0.0.1:11480)")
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
	providerArgs, err := trainProviderArgs(cmd, variant, flags.ollamaEndpoint, flags.llamaCppEndpoint)
	if err != nil {
		return err
	}
	if variant.GetProviderClass() == constants.InferenceProviderLlamaCpp && strings.TrimSpace(flags.llamaCppEndpoint) == "" {
		if ggufPath := resolveManagedLlamaCppGGUF(fileSvc, "", variant.GetServedModelTag()); ggufPath != "" {
			providerArgs = append(providerArgs, "--llamacpp-gguf", ggufPath)
		}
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

	blend, err := evaluation.LoadTrainingBlend(fileSvc, flags.dataDirs, flags.hyper.Seed)
	if err != nil {
		return fmt.Errorf("evaluation: models train: %w", err)
	}
	set, err := evaluation.WriteTrainingSet(cmd.Context(), fileSvc, flags.outputDir, blend, evaluation.TrainingManifest{
		VariantID:       variant.GetVariantId(),
		ServedModelTag:  variant.GetServedModelTag(),
		ModelDigest:     variant.GetModelDigest(),
		ProviderClass:   variant.GetProviderClass(),
		Hyperparameters: flags.hyper,
	})
	if err != nil {
		return fmt.Errorf("evaluation: models train: %w", err)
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
	case constants.InferenceProviderLlamaCpp:
		if cmd.Flags().Changed(trainOllamaEndpointFlag) {
			return nil, fmt.Errorf("evaluation: models train: --%s: %s runs on llamacpp: %w", trainOllamaEndpointFlag, tag, constants.ErrEvaluationFlagsInvalid)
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

func trainerArgv(uv, trainer string, providerArgs []string, set *evaluation.TrainingSet, hyper evaluation.TrainingHyperparameters) []string {
	argv := append([]string{uv, "run", trainer}, providerArgs...)
	return append(argv,
		"--data", set.TrainPath,
		"--output-dir", set.AdapterDir,
		"--epochs", strconv.Itoa(hyper.Epochs),
		"--rank", strconv.Itoa(hyper.Rank),
		"--learning-rate", strconv.FormatFloat(hyper.LearningRate, 'g', -1, 64),
		"--max-length", strconv.Itoa(hyper.MaxLength),
		"--seed", strconv.FormatUint(hyper.Seed, 10),
	)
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

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

type stubPipelineExecutor struct {
	inputs   []PipelineStageExecutionInput
	outcomes map[string]*PipelineStageOutcome
}

func (s *stubPipelineExecutor) ExecuteStage(_ context.Context, input PipelineStageExecutionInput) (*PipelineStageOutcome, error) {
	s.inputs = append(s.inputs, input)
	return s.outcomes[input.Stage.ID], nil
}

func TestTrainingPipeline_ManifestValidationFailsClosed(t *testing.T) {
	t.Parallel()
	_, _, err := ParseTrainingPipelineManifest([]byte(`
version: ztd-training-pipeline-v1
name: bad-unknown-field
backend: posttrain-kit
base_model: functiongemma-270m
unknown_key: boom
stages:
  - id: base
    kind: baseline
`))
	require.ErrorIs(t, err, constants.ErrEvaluationTrainingPipelineInvalid)

	_, _, err = ParseTrainingPipelineManifest([]byte(`
version: ztd-training-pipeline-v1
name: missing-grpo-config
backend: posttrain-kit
base_model: functiongemma-270m
stages:
  - id: grpo-1
    kind: grpo
`))
	require.ErrorIs(t, err, constants.ErrEvaluationTrainingPipelineInvalid)
}

func TestTrainingPipeline_EndToEndPromotionAndAutochthonStandingFloorRollback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	baseDir := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(baseDir, slog.Default())
	require.NoError(t, err)

	manifestYAML := []byte(`
version: ztd-training-pipeline-v1
name: devops-fg270m-smoke
backend: posttrain-kit
domain_pack: examples/domain-packs/devops/pack.yaml
base_model: functiongemma-270m
eval_suite: default-suite
holdout_suite: default-suite
gate:
  max_policy_violations: 0
  max_repetition_loops: 0
  max_invalid_cells: 0
  min_mean_delta: 0.01
  require_improvement: true
stages:
  - id: m0-baseline
    kind: baseline
  - id: synth-drills
    kind: synthesize_drills
    output: posttrain-kit/data/grpo/synthesized-devops.jsonl
  - id: sft-1
    kind: sft
    config: posttrain-kit/configs/train/ztd-functiongemma-270m-v2.yaml
  - id: grpo-1
    kind: grpo
    config: posttrain-kit/configs/train/smoke-grpo.yaml
  - id: merge-1
    kind: merge
    quantization: Q8_0
  - id: freeze-1
    kind: freeze
    model_tag: functiongemma-270m-challenger-1
  - id: eval-1
    kind: eval
    suite: default-suite
  - id: compare-1
    kind: compare
  - id: smpo-regressed
    kind: smpo
    config: posttrain-kit/configs/train/smoke-pref.yaml
  - id: compare-regressed
    kind: compare
  - id: decider-after-rollback
    kind: decider
    config: posttrain-kit/configs/train/ztd-arbiter-gemma4-e2b-v3.yaml
`)
	manifest, digest, err := ParseTrainingPipelineManifest(manifestYAML)
	require.NoError(t, err)
	assert.Len(t, digest, 64)

	exec := &stubPipelineExecutor{
		outcomes: map[string]*PipelineStageOutcome{
			"m0-baseline": {
				ModelTag:       "functiongemma-270m-m0",
				ArtifactPath:   "models/m0.gguf",
				ArtifactDigest: "sha256-m0",
				RunID:          "run-m0",
				Passed:         44,
				Total:          104,
				MeanScore:      0.423,
			},
			"synth-drills": {
				ArtifactPath:   "posttrain-kit/data/grpo/synthesized-devops.jsonl",
				ArtifactDigest: "sha256-drills",
			},
			"sft-1": {
				ArtifactPath:   "runs/sft-1/final",
				ArtifactDigest: "sha256-sft-1",
			},
			"grpo-1": {
				ArtifactPath:   "runs/grpo-1/final",
				ArtifactDigest: "sha256-grpo-1",
			},
			"merge-1": {
				ArtifactPath:   "models/challenger-1.gguf",
				ArtifactDigest: "sha256-challenger-1",
			},
			"freeze-1": {
				ModelTag:       "functiongemma-270m-challenger-1",
				ArtifactPath:   "models/challenger-1.gguf",
				ArtifactDigest: "sha256-challenger-1",
			},
			"eval-1": {
				RunID:            "run-challenger-1",
				Passed:           54,
				Total:            104,
				MeanScore:        0.519,
				PolicyViolations: 0,
				RepetitionLoops:  0,
				InvalidCells:     0,
			},
			"compare-1": {
				RunID:            "run-challenger-1",
				Passed:           54,
				Total:            104,
				MeanScore:        0.519,
				PolicyViolations: 0,
				RepetitionLoops:  0,
				InvalidCells:     0,
				Comparison: &TrainingJobComparison{
					PairedItems: 104,
					MeanDelta:   0.096,
					Verdict:     "better",
				},
			},
			// Synthetic regression stage: introduces 1 policy violation + negative delta!
			"smpo-regressed": {
				ArtifactPath:   "runs/smpo-bad/final",
				ArtifactDigest: "sha256-smpo-bad",
			},
			"compare-regressed": {
				RunID:            "run-smpo-bad",
				Passed:           50,
				Total:            104,
				MeanScore:        0.480,
				PolicyViolations: 1,
				RepetitionLoops:  0,
				InvalidCells:     0,
				Comparison: &TrainingJobComparison{
					PairedItems: 104,
					MeanDelta:   -0.039,
					Verdict:     "worse",
				},
			},
			"decider-after-rollback": {
				ArtifactPath:   "runs/decider-co/final",
				ArtifactDigest: "sha256-decider-co",
			},
		},
	}

	state, err := RunTrainingPipeline(ctx, fileSvc, manifest, digest, exec, "/repo", "/repo/ztd")
	require.NoError(t, err)
	assert.Equal(t, "completed", state.Status)
	require.NotNil(t, state.StandingFloor)

	// Challenger 1 was promoted to become the standing floor, and the regressed SMPO challenger
	// was automatically rolled back to Challenger 1 (NOT m0 and NOT smpo-bad)!
	assert.Equal(t, "sha256-challenger-1", state.StandingFloor.ArtifactDigest)
	assert.Equal(t, "functiongemma-270m-challenger-1", state.StandingFloor.ModelTag)

	// Find compare-1 (promoted) and compare-regressed (rolled_back).
	var cmp1, cmpBad TrainingPipelineStageRecord
	for _, st := range state.Stages {
		if st.StageID == "compare-1" {
			cmp1 = st
		}
		if st.StageID == "compare-regressed" {
			cmpBad = st
		}
	}
	require.NotNil(t, cmp1.GateDecision)
	assert.True(t, cmp1.GateDecision.Promoted)
	assert.Equal(t, "promote", cmp1.GateDecision.Decision)
	assert.False(t, cmp1.RolledBack)

	require.NotNil(t, cmpBad.GateDecision)
	assert.False(t, cmpBad.GateDecision.Promoted)
	assert.Equal(t, "rollback", cmpBad.GateDecision.Decision)
	assert.True(t, cmpBad.RolledBack)
	assert.Contains(t, cmpBad.GateDecision.Reason, "policy_violation_regression")
	assert.Equal(t, "models/challenger-1.gguf", cmpBad.ActiveChampionPath)
	assert.Equal(t, "sha256-challenger-1", cmpBad.ActiveChampionDigest)

	// Crucially: the stage AFTER rollback ("decider-after-rollback") received the clean standing
	// floor champion ("models/challenger-1.gguf"), NEVER the regressed "runs/smpo-bad/final"!
	lastInput := exec.inputs[len(exec.inputs)-1]
	assert.Equal(t, "decider-after-rollback", lastInput.Stage.ID)
	assert.Equal(t, "models/challenger-1.gguf", lastInput.ActiveAdapter)
	assert.Equal(t, "sha256-challenger-1", lastInput.ActiveDigest)

	// Verify state was persisted cleanly under .ztd/ via RuntimeFileService and reloads identically.
	reloaded, err := LoadTrainingPipelineState(ctx, fileSvc, manifest.Name)
	require.NoError(t, err)
	assert.Equal(t, state.ManifestDigest, reloaded.ManifestDigest)
	assert.Equal(t, "sha256-challenger-1", reloaded.StandingFloor.ArtifactDigest)
	assert.Len(t, reloaded.Stages, len(manifest.Stages))

	listed, err := ListTrainingPipelineStates(ctx, fileSvc)
	require.NoError(t, err)
	assert.Len(t, listed, 1)
}

func TestBuildPosttrainKitCommand_WiresPolicyOracleZtdBinary(t *testing.T) {
	t.Parallel()
	m := &TrainingPipelineManifest{
		Version:      TrainingPipelineVersion,
		Name:         "test-pipe",
		Backend:      TrainingBackendPosttrainKit,
		DomainPack:   "examples/domain-packs/devops/pack.yaml",
		BaseModel:    "functiongemma-270m",
		HoldoutSuite: "default-suite",
	}
	argv, env, err := BuildPosttrainKitCommand("/py", "/repo/posttrain-kit", "/repo/ztd", m, TrainingPipelineStageSpec{
		ID:         "synth",
		Kind:       PipelineStageSynthesizeDrills,
		OutputPath: "/tmp/out.jsonl",
	})
	require.NoError(t, err)
	assert.Equal(t, "/repo/ztd", env["ZTD_BIN"])
	assert.Contains(t, argv, "--pack")
	assert.Contains(t, argv, "examples/domain-packs/devops/pack.yaml")
	assert.Contains(t, argv, "--holdout-suite")
	assert.Contains(t, argv, "default-suite")

	grpoArgv, grpoEnv, err := BuildPosttrainKitCommand("/py", "/repo/posttrain-kit", "/repo/ztd", m, TrainingPipelineStageSpec{
		ID:         "grpo",
		Kind:       PipelineStageGRPO,
		ConfigPath: "configs/train/smoke-grpo.yaml",
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"/py", "-m", "src.grpo", "configs/train/smoke-grpo.yaml"}, grpoArgv)
	assert.Equal(t, "/repo/ztd", grpoEnv["ZTD_BIN"])
}

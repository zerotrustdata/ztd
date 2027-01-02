// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"context"
	"errors"
	"log/slog"
	"path"
	"path/filepath"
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
	errs     map[string]error
	onStage  func(ctx context.Context, input PipelineStageExecutionInput)
}

func (s *stubPipelineExecutor) ExecuteStage(ctx context.Context, input PipelineStageExecutionInput) (*PipelineStageOutcome, error) {
	s.inputs = append(s.inputs, input)
	if s.onStage != nil {
		s.onStage(ctx, input)
	}
	if err, ok := s.errs[input.Stage.ID]; ok {
		return nil, err
	}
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

	// B1: synthesize_drills requires non-empty output path.
	_, _, err = ParseTrainingPipelineManifest([]byte(`
version: ztd-training-pipeline-v1
name: missing-synth-output
backend: posttrain-kit
domain_pack: examples/domain-packs/devops/pack.yaml
base_model: functiongemma-270m
stages:
  - id: synth-1
    kind: synthesize_drills
`))
	require.ErrorIs(t, err, constants.ErrEvaluationTrainingPipelineInvalid)

	// M1: ParseTrainingPipelineManifest defaults backend; ValidateTrainingPipelineManifest does not mutate.
	parsed, _, err := ParseTrainingPipelineManifest([]byte(`
version: ztd-training-pipeline-v1
name: default-backend
base_model: functiongemma-270m
stages:
  - id: base
    kind: baseline
`))
	require.NoError(t, err)
	assert.Equal(t, TrainingBackendPosttrainKit, parsed.Backend)

	unpopulated := &TrainingPipelineManifest{
		Version:   TrainingPipelineVersion,
		Name:      "no-backend-mut",
		BaseModel: "functiongemma-270m",
		Stages:    []TrainingPipelineStageSpec{{ID: "base", Kind: PipelineStageBaseline}},
	}
	require.ErrorIs(t, ValidateTrainingPipelineManifest(unpopulated), constants.ErrEvaluationTrainingPipelineInvalid)
	assert.Empty(t, unpopulated.Backend, "ValidateTrainingPipelineManifest must not mutate input")

	// M2: Invalid path element name is rejected in manifest validation and state loading.
	badName := &TrainingPipelineManifest{
		Version:   TrainingPipelineVersion,
		Name:      "bad:name",
		Backend:   TrainingBackendPosttrainKit,
		BaseModel: "functiongemma-270m",
		Stages:    []TrainingPipelineStageSpec{{ID: "base", Kind: PipelineStageBaseline}},
	}
	require.ErrorIs(t, ValidateTrainingPipelineManifest(badName), constants.ErrEvaluationTrainingPipelineInvalid)

	baseDir := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(baseDir, slog.Default())
	require.NoError(t, err)
	_, err = LoadTrainingPipelineState(testutil.Context(t), fileSvc, "../escape")
	require.ErrorIs(t, err, constants.ErrEvidencePathElementInvalid)
}

func TestTrainingPipeline_EndToEndPromotionAndAutochthonStandingFloorRollback(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t)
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

func TestEvaluateStandingFloorGate_FailsClosedOnMissingEvidence(t *testing.T) {
	t.Parallel()
	policy := StandingFloorGatePolicy{
		MaxPolicyViolations: 0,
		MaxRepetitionLoops:  0,
		MaxInvalidCells:     0,
		MinMeanDelta:        0.0,
		RequireImprovement:  true,
	}

	cases := []struct {
		name      string
		floor     *StandingFloorRecord
		candidate *PipelineStageOutcome
	}{
		{
			name:      "nil floor and no comparison",
			floor:     nil,
			candidate: &PipelineStageOutcome{Passed: 10, Total: 10, MeanScore: 1.0},
		},
		{
			name:      "zero candidate total and no comparison",
			floor:     &StandingFloorRecord{ModelTag: "m0", Total: 10, MeanScore: 0.5},
			candidate: &PipelineStageOutcome{Passed: 0, Total: 0, MeanScore: 0.9},
		},
		{
			name:      "zero floor total and no comparison",
			floor:     &StandingFloorRecord{ModelTag: "m0", Total: 0, MeanScore: 0.0},
			candidate: &PipelineStageOutcome{Passed: 10, Total: 10, MeanScore: 1.0},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			decision := EvaluateStandingFloorGate(tc.floor, tc.candidate, policy)
			assert.False(t, decision.Promoted)
			assert.Equal(t, "rollback", decision.Decision)
			assert.Equal(t, "missing_evaluation_evidence", decision.Reason)
		})
	}
}

func TestTrainingPipeline_CompareMergesLastEvalViolationsAndClearsAfterCompare(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t)
	baseDir := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(baseDir, slog.Default())
	require.NoError(t, err)

	manifest, digest, err := ParseTrainingPipelineManifest([]byte(`
version: ztd-training-pipeline-v1
name: compare-merge-check
backend: posttrain-kit
base_model: functiongemma-270m
gate:
  max_policy_violations: 0
  max_repetition_loops: 0
  max_invalid_cells: 0
  min_mean_delta: 0.0
  require_improvement: true
stages:
  - id: base
    kind: baseline
  - id: sft-bad
    kind: sft
    config: configs/train/a.yaml
  - id: eval-bad
    kind: eval
  - id: compare-bad
    kind: compare
  - id: sft-good
    kind: sft
    config: configs/train/b.yaml
  - id: compare-good
    kind: compare
`))
	require.NoError(t, err)

	exec := &stubPipelineExecutor{
		outcomes: map[string]*PipelineStageOutcome{
			"base": {
				ModelTag:       "m0",
				ArtifactPath:   "models/m0.gguf",
				ArtifactDigest: "digest-m0",
				Passed:         50,
				Total:          100,
				MeanScore:      0.50,
			},
			"sft-bad": {
				ArtifactPath:   "runs/bad/final",
				ArtifactDigest: "digest-bad",
			},
			// eval reports 1 policy violation, while compare omits violation counts and shows positive delta.
			"eval-bad": {
				RunID:            "run-bad",
				Passed:           65,
				Total:            100,
				MeanScore:        0.65,
				PolicyViolations: 1,
			},
			"compare-bad": {
				Comparison: &TrainingJobComparison{
					PairedItems: 100,
					MeanDelta:   0.15,
					Verdict:     "better",
				},
			},
			"sft-good": {
				ArtifactPath:   "runs/good/final",
				ArtifactDigest: "digest-good",
			},
			// Second compare has no preceding eval; must NOT inherit stale PolicyViolations from eval-bad.
			"compare-good": {
				RunID:     "run-good",
				Passed:    70,
				Total:     100,
				MeanScore: 0.70,
				Comparison: &TrainingJobComparison{
					PairedItems: 100,
					MeanDelta:   0.20,
					Verdict:     "better",
				},
			},
		},
	}

	state, err := RunTrainingPipeline(ctx, fileSvc, manifest, digest, exec, "/repo", "/repo/ztd")
	require.NoError(t, err)
	assert.Equal(t, "completed", state.Status)

	var cmpBad, cmpGood TrainingPipelineStageRecord
	for _, st := range state.Stages {
		if st.StageID == "compare-bad" {
			cmpBad = st
		}
		if st.StageID == "compare-good" {
			cmpGood = st
		}
	}
	require.NotNil(t, cmpBad.GateDecision)
	assert.False(t, cmpBad.GateDecision.Promoted, "policy violation from eval must force rollback even when compare omits violation counts")
	assert.True(t, cmpBad.RolledBack)
	assert.Contains(t, cmpBad.GateDecision.Reason, "policy_violation_regression")

	require.NotNil(t, cmpGood.GateDecision)
	assert.True(t, cmpGood.GateDecision.Promoted, "lastEvalOutcome must be cleared after compare so subsequent clean challenger promotes")
	assert.Equal(t, "digest-good", state.StandingFloor.ArtifactDigest)
}

func TestTrainingPipeline_OptionalStageSkipsAndCancellationPersistsState(t *testing.T) {
	t.Parallel()
	baseDir := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(baseDir, slog.Default())
	require.NoError(t, err)

	// Empty store returns non-nil empty slice.
	empty, err := ListTrainingPipelineStates(testutil.Context(t), fileSvc)
	require.NoError(t, err)
	assert.NotNil(t, empty)
	assert.Empty(t, empty)

	// H6: Optional stage failure is recorded as skipped and pipeline continues.
	manifest, digest, err := ParseTrainingPipelineManifest([]byte(`
version: ztd-training-pipeline-v1
name: optional-skip-pipe
backend: posttrain-kit
base_model: functiongemma-270m
stages:
  - id: base
    kind: baseline
  - id: optional-decider
    kind: decider
    config: configs/train/decider.yaml
    optional: true
  - id: post-stage
    kind: freeze
    model_tag: kept-floor
`))
	require.NoError(t, err)

	exec := &stubPipelineExecutor{
		outcomes: map[string]*PipelineStageOutcome{
			"base":       {ModelTag: "m0", ArtifactPath: "models/m0.gguf", ArtifactDigest: "sha-m0", Passed: 10, Total: 20, MeanScore: 0.5},
			"post-stage": {ModelTag: "kept-floor", ArtifactPath: "models/m0.gguf", ArtifactDigest: "sha-m0"},
		},
		errs: map[string]error{
			"optional-decider": errors.New("optional gpu busy"),
		},
	}
	state, err := RunTrainingPipeline(testutil.Context(t), fileSvc, manifest, digest, exec, "/repo", "/repo/ztd")
	require.NoError(t, err)
	assert.Equal(t, "completed", state.Status)
	require.Len(t, state.Stages, 3)
	assert.Equal(t, "skipped", state.Stages[1].Status)
	assert.Contains(t, state.Stages[1].Error, "optional gpu busy")
	assert.Equal(t, "completed", state.Stages[2].Status)

	// H4: Canceled context still persists terminal failed state using WithoutCancel.
	cancelCtx, cancel := context.WithCancel(testutil.Context(t))
	cancelManifest, cancelDigest, err := ParseTrainingPipelineManifest([]byte(`
version: ztd-training-pipeline-v1
name: canceled-pipe
backend: posttrain-kit
base_model: functiongemma-270m
stages:
  - id: stage-1
    kind: baseline
  - id: stage-2
    kind: freeze
`))
	require.NoError(t, err)
	cancelExec := &stubPipelineExecutor{
		outcomes: map[string]*PipelineStageOutcome{
			"stage-1": {ModelTag: "m0", Total: 1, Passed: 1, MeanScore: 1.0},
		},
		onStage: func(_ context.Context, input PipelineStageExecutionInput) {
			if input.Stage.ID == "stage-1" {
				cancel()
			}
		},
	}
	_, err = RunTrainingPipeline(cancelCtx, fileSvc, cancelManifest, cancelDigest, cancelExec, "/repo", "/repo/ztd")
	require.ErrorIs(t, err, context.Canceled)
	persisted, err := LoadTrainingPipelineState(testutil.Context(t), fileSvc, "canceled-pipe")
	require.NoError(t, err)
	assert.Equal(t, "failed", persisted.Status)

	// M3: Corrupt state JSON propagates decode error from ListTrainingPipelineStates.
	require.NoError(t, fileSvc.WriteFile(testutil.Context(t), path.Join(constants.EvaluationTrainingPipelinesPath, "corrupt"+constants.FileExtJSON), []byte("{bad"), constants.PermFilePrivate))
	_, err = ListTrainingPipelineStates(testutil.Context(t), fileSvc)
	require.Error(t, err)
}

func TestTrainingPipeline_NilFloorRollbackClearsPendingArtifact(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t)
	baseDir := testutil.TempDir(t)
	fileSvc, err := fs.NewRuntimeFileService(baseDir, slog.Default())
	require.NoError(t, err)

	manifest, digest, err := ParseTrainingPipelineManifest([]byte(`
version: ztd-training-pipeline-v1
name: nil-floor-rollback
backend: posttrain-kit
base_model: functiongemma-270m
stages:
  - id: sft-1
    kind: sft
    config: configs/train/sft.yaml
  - id: cmp-1
    kind: compare
  - id: cmp-2
    kind: compare
`))
	require.NoError(t, err)
	exec := &stubPipelineExecutor{
		outcomes: map[string]*PipelineStageOutcome{
			"sft-1": {ModelTag: "bad-tag", ArtifactPath: "runs/bad/final", ArtifactDigest: "sha-bad"},
			// Fails standing floor gate because floor is nil and no comparison.
			"cmp-1": {Passed: 5, Total: 10, MeanScore: 0.5},
			// Second compare promotes with explicit comparison (no artifact fields on outcome):
			// must NOT inherit stale pending artifact from rolled-back sft-1.
			"cmp-2": {Comparison: &TrainingJobComparison{PairedItems: 10, MeanDelta: 0.1, Verdict: "better"}},
		},
	}
	state, err := RunTrainingPipeline(ctx, fileSvc, manifest, digest, exec, "/repo", "/repo/ztd")
	require.NoError(t, err)
	require.NotNil(t, state.StandingFloor)
	assert.Empty(t, state.StandingFloor.ArtifactPath)
	assert.Empty(t, state.StandingFloor.ArtifactDigest)
	assert.Empty(t, state.StandingFloor.ModelTag)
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
		OutputPath: "posttrain-kit/data/grpo/drills.jsonl",
	})
	require.NoError(t, err)
	assert.Equal(t, "/repo/ztd", env[string(constants.EnvVar.ZTDBin)])
	assert.Equal(t, []string{
		"/py",
		filepath.Join("/repo/posttrain-kit", "scripts", "synthesize_policy_drills.py"),
		"--pack", filepath.Join("/repo", "examples/domain-packs/devops/pack.yaml"),
		"--output", filepath.Join("/repo", "posttrain-kit/data/grpo/drills.jsonl"),
		"--ztd-bin", "/repo/ztd",
		"--holdout-suite", "default-suite",
	}, argv)

	for _, tc := range []struct {
		kind   TrainingPipelineStageKind
		module string
		cfgIn  string
		cfgOut string
	}{
		{PipelineStageSFT, "src.sft", "posttrain-kit/configs/train/sft.yaml", "configs/train/sft.yaml"},
		{PipelineStageGRPO, "src.grpo", "configs/train/smoke-grpo.yaml", "configs/train/smoke-grpo.yaml"},
		{PipelineStageSMPO, "src.pref", "configs/train/smoke-pref.yaml", "configs/train/smoke-pref.yaml"},
		{PipelineStageDecider, "src.decider", "configs/train/decider.yaml", "configs/train/decider.yaml"},
	} {
		stageArgv, stageEnv, err := BuildPosttrainKitCommand("/py", "/repo/posttrain-kit", "/repo/ztd", m, TrainingPipelineStageSpec{
			ID:         string(tc.kind),
			Kind:       tc.kind,
			ConfigPath: tc.cfgIn,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"/py", "-m", tc.module, "--config", tc.cfgOut}, stageArgv)
		assert.Equal(t, "/repo/ztd", stageEnv[string(constants.EnvVar.ZTDBin)])
	}
}

func TestValidateTrainingJobDefinition_RejectsUnsupportedBackend(t *testing.T) {
	t.Parallel()
	def := TrainingJobDefinition{
		Name:         "bad-backend-job",
		Backend:      "unknown-backend",
		BaseModel:    "qwen3:4b",
		TrialPrefix:  "qwen-trial",
		DataDirs:     []string{"/tmp/data"},
		OutputDir:    "/tmp/out",
		Cells:        []TrainingMatrixCell{{Epochs: 1, Rank: 8}},
		LearningRate: 2e-4,
		MaxLength:    2048,
	}
	err := validateTrainingJobDefinition(def)
	require.ErrorIs(t, err, constants.ErrEvaluationFlagsInvalid)
}

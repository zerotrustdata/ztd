// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func sampleTrainingJobDef(t *testing.T) TrainingJobDefinition {
	t.Helper()
	return TrainingJobDefinition{
		Name:         "qwen-ultralite",
		BaseModel:    "qwen2.5-0.5b-instruct",
		TrialPrefix:  "qwen2.5-0.5b-instruct-st",
		DataDirs:     []string{filepath.Join(testutil.TempDir(t), "bundle")},
		OutputDir:    filepath.Join(testutil.TempDir(t), "out"),
		SuiteID:      DefaultSuiteID,
		JudgeTag:     DefaultJudgeServedModelTag,
		Cells:        []TrainingMatrixCell{{Epochs: 1, Rank: 8}, {Epochs: 2, Rank: 16}},
		LearningRate: 2e-4,
		MaxLength:    4096,
		Seed:         1,
		Publish:      true,
	}
}

func TestBuildTrainingJobSteps_OrdersBaselineAndPerCellPipeline(t *testing.T) {
	t.Parallel()
	def := sampleTrainingJobDef(t)
	steps, cells := BuildTrainingJobSteps(def)
	require.Len(t, cells, 2)
	require.Len(t, steps, 11)

	wantIDs := []string{
		"baseline",
		"e1-r8:train", "e1-r8:merge", "e1-r8:freeze", "e1-r8:eval", "e1-r8:compare",
		"e2-r16:train", "e2-r16:merge", "e2-r16:freeze", "e2-r16:eval", "e2-r16:compare",
	}
	gotIDs := make([]string, len(steps))
	for i, step := range steps {
		gotIDs[i] = step.ID
		assert.Equal(t, RolloutStepPending, step.Status)
	}
	assert.Equal(t, wantIDs, gotIDs)
	assert.Equal(t, "qwen2.5-0.5b-instruct-st-e1-r8", cells[0].TrialTag)
	assert.Equal(t, "qwen2.5-0.5b-instruct-st-e2-r16", cells[1].TrialTag)

	def.SkipBaseline = true
	stepsNoBase, _ := BuildTrainingJobSteps(def)
	require.Len(t, stepsNoBase, 10)
	assert.Equal(t, "e1-r8:train", stepsNoBase[0].ID)
}

func TestBuildTrainingJobSteps_BaseWeightsBuildsAndScoresTheM0Baseline(t *testing.T) {
	t.Parallel()
	def := sampleTrainingJobDef(t)
	def.BaseWeights = filepath.Join(testutil.TempDir(t), "gemma-4-E4B-it")
	def.Quantization = "Q4_K_M"
	steps, cells := BuildTrainingJobSteps(def)
	require.Len(t, cells, 2)
	require.Len(t, steps, 13)

	m0 := "qwen2.5-0.5b-instruct-st-m0"
	assert.Equal(t, m0, TrainingBaselineTag(def.TrialPrefix))
	for i, want := range []struct{ id, kind string }{
		{"m0:merge", TrainingJobStepMerge},
		{"m0:freeze", TrainingJobStepFreeze},
		{"baseline", TrainingJobStepBaseline},
	} {
		assert.Equal(t, want.id, steps[i].ID)
		assert.Equal(t, want.kind, steps[i].Kind)
		assert.Equal(t, -1, steps[i].CellIndex)
		assert.Equal(t, m0, steps[i].TrialTag, "the baseline scores the m0 model its own merge step builds")
	}
	assert.Equal(t, filepath.Join(def.OutputDir, "m0"), steps[0].OutputDir)
	assert.Equal(t, "e1-r8:train", steps[3].ID)

	def.SkipBaseline = true
	stepsNoBase, _ := BuildTrainingJobSteps(def)
	require.Len(t, stepsNoBase, 10)
	assert.Equal(t, "e1-r8:train", stepsNoBase[0].ID)
}

func TestTrainingJobStore_RoundTripListDeleteAndLock(t *testing.T) {
	ctx := testutil.Context(t)
	files := trainingFiles(t)
	def := sampleTrainingJobDef(t)
	steps, cells := BuildTrainingJobSteps(def)
	job := &TrainingJob{
		TrainingJobDefinition: def,
		Executions: []TrainingJobExecution{{
			ID:        "exec-1",
			StartedAt: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC),
			Steps:     steps,
			Cells:     cells,
		}},
	}

	held, err := LockTrainingJobs(ctx, files)
	require.NoError(t, err)
	_, err = LockTrainingJobs(ctx, files)
	require.ErrorIs(t, err, constants.ErrRuntimeFileLocked)
	require.NoError(t, held.Close())

	require.NoError(t, SaveTrainingJob(ctx, files, job))
	loaded, err := LoadTrainingJob(ctx, files, def.Name)
	require.NoError(t, err)
	assert.Equal(t, job, loaded)

	listed, err := ListTrainingJobs(ctx, files)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, def.Name, listed[0].Name)

	require.NoError(t, DeleteTrainingJob(ctx, files, def.Name))
	_, err = LoadTrainingJob(ctx, files, def.Name)
	require.ErrorIs(t, err, constants.ErrNotFound)
}

func TestTrainingJobValidation_RefusesInvalidDefinitions(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t)
	files := trainingFiles(t)

	tests := []struct {
		name string
		edit func(*TrainingJobDefinition)
		want error
	}{
		{name: "missing base model", edit: func(d *TrainingJobDefinition) { d.BaseModel = "" }, want: constants.ErrMissingRequiredField},
		{name: "empty data", edit: func(d *TrainingJobDefinition) { d.DataDirs = nil }, want: constants.ErrEvaluationTrainingDataInvalid},
		{name: "missing output dir", edit: func(d *TrainingJobDefinition) { d.OutputDir = "" }, want: constants.ErrEvaluationFlagsInvalid},
		{name: "duplicate cell", edit: func(d *TrainingJobDefinition) { d.Cells = append(d.Cells, d.Cells[0]) }, want: constants.ErrEvaluationFlagsInvalid},
		{name: "zero rank", edit: func(d *TrainingJobDefinition) { d.Cells = []TrainingMatrixCell{{Epochs: 1, Rank: 0}} }, want: constants.ErrEvaluationFlagsInvalid},
		{name: "non-positive lr", edit: func(d *TrainingJobDefinition) { d.LearningRate = 0 }, want: constants.ErrEvaluationFlagsInvalid},
		{name: "relative base weights", edit: func(d *TrainingJobDefinition) {
			d.BaseWeights, d.Quantization = "models/gemma", "Q4_K_M"
		}, want: constants.ErrEvaluationFlagsInvalid},
		{name: "base weights without quantization", edit: func(d *TrainingJobDefinition) {
			d.BaseWeights = filepath.Join(d.OutputDir, "gemma")
		}, want: constants.ErrEvaluationFlagsInvalid},
		{name: "base weights with an outside baseline run", edit: func(d *TrainingJobDefinition) {
			d.BaseWeights, d.Quantization, d.BaselineRunID = filepath.Join(d.OutputDir, "gemma"), "Q4_K_M", "lora-base-1796048161"
		}, want: constants.ErrEvaluationFlagsInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			def := sampleTrainingJobDef(t)
			tc.edit(&def)
			err := SaveTrainingJob(ctx, files, &TrainingJob{TrainingJobDefinition: def})
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestParseTrainingLogMetrics(t *testing.T) {
	t.Parallel()
	log := `loading qwen3-0.6b (bf16)
282 assistant-turn examples (14 over 4096 tokens skipped)
epoch 1/2 step 1/72 loss 1.4214 lr 6.67e-05
epoch 2/2 step 72/72 loss 1.5060 lr 0.00e+00
adapter written to D:\ztd\ztd\datasets\lora\qwen3-0.6b\e2-r16\adapter
`
	examples, skipped, steps, finalLoss := ParseTrainingLogMetrics(log)
	assert.Equal(t, 282, examples)
	assert.Equal(t, 14, skipped)
	assert.Equal(t, 72, steps)
	assert.Equal(t, "1.5060", finalLoss)
}

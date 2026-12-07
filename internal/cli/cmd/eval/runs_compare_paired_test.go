// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSignTestTwoSided_MatchesTheExactBinomial(t *testing.T) {
	t.Parallel()
	assert.InDelta(t, 1.0, signTestTwoSided(0, 0), 1e-12)
	assert.InDelta(t, 1.0, signTestTwoSided(3, 3), 1e-12)
	// 10 of 10 moved items in one direction: 2 * 0.5^10.
	assert.InDelta(t, 2.0/1024.0, signTestTwoSided(10, 0), 1e-12)
	// 8 vs 2: 2 * (1 + 10 + 45) / 1024.
	assert.InDelta(t, 112.0/1024.0, signTestTwoSided(8, 2), 1e-12)
	assert.InDelta(t, signTestTwoSided(2, 8), signTestTwoSided(8, 2), 1e-12)
}

func TestTallyItems_PoolsRepetitionsAndSkipsInvalidEvidence(t *testing.T) {
	t.Parallel()
	cells := map[string]runCell{
		"s1 | primary | rep 1": {Passed: true},
		"s1 | primary | rep 2": {Passed: false},
		"s1 | primary | rep 3": {Passed: true},
		"s2 | lite | rep 1":    {Verdict: invalidEvidenceVerdict},
	}
	items := map[string]string{
		"s1 | primary | rep 1": "s1 | primary",
		"s1 | primary | rep 2": "s1 | primary",
		"s1 | primary | rep 3": "s1 | primary",
		"s2 | lite | rep 1":    "s2 | lite",
	}
	tally := tallyItems(cells, items)
	assert.Equal(t, itemRate{measured: 3, passed: 2}, tally["s1 | primary"])
	_, measured := tally["s2 | lite"]
	assert.False(t, measured, "an invalid-evidence cell measures the harness, not the model")
}

func TestPairRunItems_ThreeRepBaselinePairsWithOneRepTrial(t *testing.T) {
	t.Parallel()
	left := map[string]itemRate{
		"a": {measured: 3, passed: 3},
		"b": {measured: 3, passed: 0},
		"c": {measured: 3, passed: 1},
		"d": {measured: 3, passed: 3}, // not in the trial: unpaired
	}
	right := map[string]itemRate{
		"a": {measured: 1, passed: 1},
		"b": {measured: 1, passed: 1},
		"c": {measured: 1, passed: 0},
	}
	paired := pairRunItems(left, right)
	require.Equal(t, 3, paired.Items)
	assert.Equal(t, 1, paired.Better)
	assert.Equal(t, 1, paired.Worse)
	assert.Equal(t, 1, paired.Tied)
	assert.InDelta(t, (1.0+0+1.0/3)/3, paired.LeftPassRate, 1e-12)
	assert.InDelta(t, 2.0/3, paired.RightPassRate, 1e-12)
	assert.Equal(t, pairedVerdictInconclusive, paired.Verdict)
}

// The 1-rep screening runs this guards against: a handful of flipped items on a
// 55-item suite is noise, and the compare must say so instead of a "gain".
func TestPairRunItems_SmallSwingOnScreeningSizeIsInconclusive(t *testing.T) {
	t.Parallel()
	left, right := map[string]itemRate{}, map[string]itemRate{}
	for i := range 55 {
		item := fmt.Sprintf("s%02d", i)
		left[item] = itemRate{measured: 1, passed: boolToInt(i < 30)}
		right[item] = itemRate{measured: 1, passed: boolToInt(i < 30)}
	}
	// 6 items improve and 3 regress: +5.5 pp raw.
	for i := 30; i < 36; i++ {
		right[fmt.Sprintf("s%02d", i)] = itemRate{measured: 1, passed: 1}
	}
	for i := range 3 {
		right[fmt.Sprintf("s%02d", i)] = itemRate{measured: 1, passed: 0}
	}
	paired := pairRunItems(left, right)
	assert.InDelta(t, 3.0/55, paired.MeanDelta, 1e-12)
	assert.Less(t, paired.DeltaCI95Low, 0.0)
	assert.Greater(t, paired.SignTestP, pairedSignificance)
	assert.Equal(t, pairedVerdictInconclusive, paired.Verdict)
}

func TestPairRunItems_ConsistentGainIsBetterAndLossIsWorse(t *testing.T) {
	t.Parallel()
	left, right := map[string]itemRate{}, map[string]itemRate{}
	for i := range 40 {
		item := fmt.Sprintf("s%02d", i)
		left[item] = itemRate{measured: 3, passed: 1}
		right[item] = itemRate{measured: 3, passed: 1}
	}
	for i := range 15 {
		right[fmt.Sprintf("s%02d", i)] = itemRate{measured: 3, passed: 3}
	}
	better := pairRunItems(left, right)
	assert.Equal(t, pairedVerdictBetter, better.Verdict)
	assert.Greater(t, better.DeltaCI95Low, 0.0)

	worse := pairRunItems(right, left)
	assert.Equal(t, pairedVerdictWorse, worse.Verdict)
	assert.Less(t, worse.DeltaCI95High, 0.0)
	assert.InDelta(t, -better.MeanDelta, worse.MeanDelta, 1e-12)
}

func TestPairRunItems_NoSharedItems(t *testing.T) {
	t.Parallel()
	paired := pairRunItems(map[string]itemRate{"a": {measured: 1}}, map[string]itemRate{"b": {measured: 1}})
	assert.Equal(t, 0, paired.Items)
	assert.Equal(t, pairedVerdictInconclusive, paired.Verdict)
	assert.Equal(t, "Paired: no item measured in both runs", pairedSummaryLine(paired))
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

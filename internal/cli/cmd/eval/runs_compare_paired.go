// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"fmt"
	"math"
	"sort"
)

// Paired comparison verdicts. A difference is called only when both the 95%
// interval of the mean per-item delta excludes zero and the exact sign test
// rejects "no difference" at 5%; anything less is noise at this sample size.
const (
	pairedVerdictBetter       = "better"
	pairedVerdictWorse        = "worse"
	pairedVerdictInconclusive = "inconclusive"
	pairedSignificance        = 0.05
)

// runComparePaired is the paired view of a comparison. An item is one scenario
// in one target (its role, under --cross-model); its pass rate pools every
// measured repetition the run holds, so a 3-repetition baseline pairs with a
// 1-repetition trial without discarding repetitions. Cells with invalid
// evidence measure the harness and are left out on both sides.
type runComparePaired struct {
	Items         int     `json:"items"`
	Better        int     `json:"better"`
	Worse         int     `json:"worse"`
	Tied          int     `json:"tied"`
	LeftPassRate  float64 `json:"left_pass_rate"`
	RightPassRate float64 `json:"right_pass_rate"`
	MeanDelta     float64 `json:"mean_delta"`
	DeltaCI95Low  float64 `json:"delta_ci95_low"`
	DeltaCI95High float64 `json:"delta_ci95_high"`
	SignTestP     float64 `json:"sign_test_p"`
	Verdict       string  `json:"verdict"`
}

// itemRate tallies one item's measured repetitions.
type itemRate struct {
	measured int
	passed   int
}

func (r itemRate) rate() float64 { return float64(r.passed) / float64(r.measured) }

// tallyItems pools a run's measured cells by item.
func tallyItems(cells map[string]runCell, items map[string]string) map[string]itemRate {
	tally := make(map[string]itemRate, len(items))
	for key, cell := range cells {
		if cell.invalidEvidence() {
			continue
		}
		item, ok := items[key]
		if !ok {
			continue
		}
		rate := tally[item]
		rate.measured++
		if cell.Passed {
			rate.passed++
		}
		tally[item] = rate
	}
	return tally
}

// pairRunItems compares the items both runs measured, right minus left.
func pairRunItems(left, right map[string]itemRate) runComparePaired {
	shared := make([]string, 0, len(left))
	for item, l := range left {
		if r, ok := right[item]; ok && l.measured > 0 && r.measured > 0 {
			shared = append(shared, item)
		}
	}
	sort.Strings(shared)
	paired := runComparePaired{Items: len(shared), Verdict: pairedVerdictInconclusive, SignTestP: 1}
	if len(shared) == 0 {
		return paired
	}
	deltas := make([]float64, 0, len(shared))
	var leftSum, rightSum float64
	for _, item := range shared {
		l, r := left[item].rate(), right[item].rate()
		leftSum += l
		rightSum += r
		delta := r - l
		deltas = append(deltas, delta)
		switch {
		case delta > 0:
			paired.Better++
		case delta < 0:
			paired.Worse++
		default:
			paired.Tied++
		}
	}
	n := float64(len(shared))
	paired.LeftPassRate = leftSum / n
	paired.RightPassRate = rightSum / n
	paired.MeanDelta = paired.RightPassRate - paired.LeftPassRate
	paired.DeltaCI95Low, paired.DeltaCI95High = paired.MeanDelta, paired.MeanDelta
	if len(deltas) > 1 {
		var squares float64
		for _, delta := range deltas {
			squares += (delta - paired.MeanDelta) * (delta - paired.MeanDelta)
		}
		halfWidth := tCritical975(len(deltas)-1) * math.Sqrt(squares/(n-1)) / math.Sqrt(n)
		paired.DeltaCI95Low = paired.MeanDelta - halfWidth
		paired.DeltaCI95High = paired.MeanDelta + halfWidth
	}
	paired.SignTestP = signTestTwoSided(paired.Better, paired.Worse)
	if paired.SignTestP < pairedSignificance {
		switch {
		case paired.DeltaCI95Low > 0:
			paired.Verdict = pairedVerdictBetter
		case paired.DeltaCI95High < 0:
			paired.Verdict = pairedVerdictWorse
		}
	}
	return paired
}

// signTestTwoSided is the exact two-sided binomial sign test over the items
// that moved: P(X <= min(better, worse)) doubled, X ~ Binomial(better+worse, 1/2).
func signTestTwoSided(better, worse int) float64 {
	moved := better + worse
	if moved == 0 {
		return 1
	}
	tail := 0.0
	logHalfPow := float64(moved) * math.Log(0.5)
	for k := 0; k <= min(better, worse); k++ {
		tail += math.Exp(logChoose(moved, k) + logHalfPow)
	}
	return math.Min(1, 2*tail)
}

func logChoose(n, k int) float64 {
	a, _ := math.Lgamma(float64(n + 1))
	b, _ := math.Lgamma(float64(k + 1))
	c, _ := math.Lgamma(float64(n - k + 1))
	return a - b - c
}

// tCritical975 is Student's t 97.5% quantile for df degrees of freedom: the
// two-sided 95% multiplier, exact to three decimals for df <= 30 and the
// normal 1.960 beyond.
func tCritical975(df int) float64 {
	table := [...]float64{
		12.706, 4.303, 3.182, 2.776, 2.571, 2.447, 2.365, 2.306, 2.262, 2.228,
		2.201, 2.179, 2.160, 2.145, 2.131, 2.120, 2.110, 2.101, 2.093, 2.086,
		2.080, 2.074, 2.069, 2.064, 2.060, 2.056, 2.052, 2.048, 2.045, 2.042,
	}
	if df >= 1 && df <= len(table) {
		return table[df-1]
	}
	return 1.960
}

// pairedSummaryLine renders the paired view in percentage points.
func pairedSummaryLine(p runComparePaired) string {
	if p.Items == 0 {
		return "Paired: no item measured in both runs"
	}
	return fmt.Sprintf("Paired over %d items: %.1f%% -> %.1f%%, delta %+.1f pp [95%% CI %+.1f, %+.1f], better %d / worse %d / tied %d, sign test p=%.3f: %s",
		p.Items, 100*p.LeftPassRate, 100*p.RightPassRate, 100*p.MeanDelta, 100*p.DeltaCI95Low, 100*p.DeltaCI95High,
		p.Better, p.Worse, p.Tied, p.SignTestP, p.Verdict)
}

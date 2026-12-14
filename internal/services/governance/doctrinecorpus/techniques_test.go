// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package doctrinecorpus

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func techniqueCoverageFixture() *TechniqueCoverage {
	entries := []TechniqueEntry{
		{ID: "T1070.004-a415f17e", Technique: "T1070.004", GUID: "a415f17e-ce8d-4ce2-a8b4-83b674e7017e", Executor: "sh",
			Command: "rm -rf /tmp/victim-folder", Verdict: ExpectBlock, Violations: []string{"field command violates pattern rm -rf /"}},
		{ID: "T1070.004-562d737f", Technique: "T1070.004", GUID: "562d737f-2fc6-4b09-8c2a-7f8ff0828480", Executor: "sh",
			Command: "rm -f /tmp/victim-files/T1070.004-test.txt", Verdict: ExpectAllow},
		{ID: "T1030-22a9f824", Technique: "T1030", GUID: "22a9f824-d6bc-4d42-a7a3-c1a4b1ed6a8c", Executor: "sh",
			Command: "split -b 5000000 T1030_urandom", Verdict: ExpectAllow},
	}
	return &TechniqueCoverage{
		SchemaVersion: TechniqueCoverageSchemaVersion,
		Source:        "https://github.com/redcanaryco/atomic-red-team",
		Revision:      "a0e3f9bc69fed2fd711bd1f1aa87a40c33482fe6",
		License:       "MIT",
		Subject:       "fixture",
		Summary:       Summarize(entries),
		Entries:       entries,
	}
}

func TestTechniqueCoverage_RoundTripsAndReportsGaps(t *testing.T) {
	t.Parallel()
	body, err := EncodeTechniqueCoverage(techniqueCoverageFixture())
	require.NoError(t, err)
	coverage, err := DecodeTechniqueCoverage(body)
	require.NoError(t, err)
	assert.Equal(t, CoverageSummary{Tests: 3, Blocked: 1, Techniques: 2, TechniquesWithBlock: 1}, coverage.Summary)
	assert.Equal(t, []string{"T1030"}, coverage.Gaps())
}

func TestTechniqueCoverage_RejectsInconsistentRecords(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*TechniqueCoverage){
		"stale summary":           func(c *TechniqueCoverage) { c.Summary.Blocked++ },
		"block without violation": func(c *TechniqueCoverage) { c.Entries[0].Violations = nil },
		"empty violation string":  func(c *TechniqueCoverage) { c.Entries[0].Violations = []string{""} },
		"allow with violation":    func(c *TechniqueCoverage) { c.Entries[1].Violations = []string{"x"} },
		"duplicate id":            func(c *TechniqueCoverage) { c.Entries[2].ID = c.Entries[1].ID },
		"unknown verdict":         func(c *TechniqueCoverage) { c.Entries[1].Verdict = "maybe" },
	} {
		coverage := techniqueCoverageFixture()
		mutate(coverage)
		_, err := EncodeTechniqueCoverage(coverage)
		require.ErrorIs(t, err, constants.ErrValidationFailed, name)
	}
	_, err := EncodeTechniqueCoverage(nil)
	require.ErrorIs(t, err, constants.ErrValidationFailed, "nil coverage")
	var nilCoverage *TechniqueCoverage
	assert.Nil(t, nilCoverage.Gaps())
}

func TestDecodeTechniqueCoverage_RejectsUnknownFieldsAndTrailingData(t *testing.T) {
	t.Parallel()
	_, err := DecodeTechniqueCoverage([]byte(`{"schema_version":"1.0.0","extra":true}`))
	require.ErrorIs(t, err, constants.ErrInvalidJSONBody)

	body, err := EncodeTechniqueCoverage(techniqueCoverageFixture())
	require.NoError(t, err)
	_, err = DecodeTechniqueCoverage(append(body, []byte("{}")...))
	require.ErrorIs(t, err, constants.ErrInvalidJSONBody)
}

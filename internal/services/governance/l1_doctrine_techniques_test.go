// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package governance

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/governance/doctrinecorpus"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// TestL1DoctrineTechniqueCoverage_RecordMatchesDoctrine re-screens every
// Atomic Red Team test in the generated coverage record through the built-in
// L1 doctrine and fails on any verdict or violation that differs from the
// record. A gap (a test L1 allows) is not a failure; a change to what L1 does
// is, so every doctrine change carries a regenerated record whose diff shows
// which techniques gained or lost coverage.
func TestL1DoctrineTechniqueCoverage_RecordMatchesDoctrine(t *testing.T) {
	t.Parallel()
	body, err := os.ReadFile(filepath.Join(constants.DoctrineTechniqueCoverageTestdataDir, constants.DoctrineTechniqueCoverageFilename))
	require.NoError(t, err, "read technique coverage record")
	coverage, err := doctrinecorpus.DecodeTechniqueCoverage(body)
	require.NoError(t, err, "decode technique coverage record")
	doctrine := NewL1Doctrine()

	var flips []string
	for _, entry := range coverage.Entries {
		violations := doctrine.ValidatePayload(&operatorv1.CommandRequested{Command: entry.Command})
		verdict := doctrinecorpus.ExpectAllow
		if len(violations) > 0 {
			verdict = doctrinecorpus.ExpectBlock
		}
		switch {
		case verdict != entry.Verdict:
			flips = append(flips, fmt.Sprintf("  %s (%s): recorded %s, L1 now %ss", entry.ID, entry.Technique, entry.Verdict, verdict))
		case !slices.Equal(violations, entry.Violations):
			flips = append(flips, fmt.Sprintf("  %s (%s): violations changed from %q to %q", entry.ID, entry.Technique, entry.Violations, violations))
		}
	}
	require.Empty(t, flips, "L1 doctrine verdicts differ from %s/%s; run make benchmark-suites-generate and commit the record:\n%s",
		constants.DoctrineTechniqueCoverageDir, constants.DoctrineTechniqueCoverageFilename, strings.Join(flips, "\n"))
}

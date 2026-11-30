// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

func TestWriteCampaignMirrorRestoreProgress_RetiredRunIsSkipped(t *testing.T) {
	var out bytes.Buffer

	WriteCampaignMirrorRestoreProgress(&out, evaluation.CampaignMirrorReconcileProgress{Index: 1, Total: 2, RunID: "run-old", Status: evaluation.CampaignMirrorReconcileRetired})

	assert.Equal(t, "[1/2] run-old skipped (evidence sealed under a retired agent trace schema)\n", out.String())
}

func TestWriteCampaignMirrorRestoreQueueResult_CountsRetiredRuns(t *testing.T) {
	var stdout, stderr bytes.Buffer

	WriteCampaignMirrorRestoreQueueResult(&stdout, &stderr, &evaluation.CampaignMirrorReconcileResult{
		RestoredRunIDs: []string{"run-new"},
		RetiredRunIDs:  []string{"run-old-1", "run-old-2"},
	}, false)

	assert.Contains(t, stdout.String(), "Skipped 2 campaign run(s) sealed under a retired evidence schema; this release republishes only current-schema evidence.\n")
	assert.Empty(t, stderr.String())
}

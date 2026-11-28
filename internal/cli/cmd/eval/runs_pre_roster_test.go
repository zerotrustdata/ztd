// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// saveRunAsPreRoster stores runID's record as a binary before the harness
// roster wrote it: one Data Operator session in binding field 7 and no
// data_roster.
func saveRunAsPreRoster(t *testing.T, env *runEnv, runID string) {
	t.Helper()
	ctx := context.Background()
	store := env.store(t)
	run, err := store.LoadRun(ctx, runID)
	require.NoError(t, err)
	run.CampaignBinding.DataRoster = nil
	run.CampaignBinding.DataOperatorSessionId = "pre-roster-data-session"
	require.NoError(t, store.SaveRun(ctx, run))
}

func TestRuns_PreRosterRunListsAndShows(t *testing.T) {
	env := newStoreRunEnv(t)
	env.prepareStoredRun(t, "eval-a", "run-a-1")
	saveRunAsPreRoster(t, env, "run-a-1")

	assert.Contains(t, env.mustRun(t, "runs", "list"), "run-a-1")

	var show runShowJSON
	require.NoError(t, env.runJSON(t, &show, "runs", "show", "run-a-1"))
	assert.Equal(t, "run-a-1", show.RunID)
	assert.Empty(t, show.DataRoster, "a pre-roster run froze no harness roster")
}

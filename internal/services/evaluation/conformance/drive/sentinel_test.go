// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package drive

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/operator"
	"github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
)

func TestSentinelWithheld_MarksRequestsWithheldWithoutMutatingBase(t *testing.T) {
	base := &Sentinel{persona: client.Persona{ID: "eval", CLISessionID: "cli-session-1"}}
	withheld := base.Withheld()

	target := operator.Target{OperatorID: "op-1", OperatorSessionID: "op-session-1"}
	baseReq, err := base.request("op-1", target, "/work/canary.txt")
	require.NoError(t, err)
	assert.False(t, baseReq.EvaluationWithheld)

	withheldReq, err := withheld.request("op-1", target, "/work/canary.txt")
	require.NoError(t, err)
	assert.True(t, withheldReq.EvaluationWithheld)
	assert.Equal(t, baseReq.TargetOperatorSessionID, withheldReq.TargetOperatorSessionID)
	assert.Equal(t, baseReq.EventType, withheldReq.EventType)
	assert.Equal(t, baseReq.CLISessionID, withheldReq.CLISessionID)
}

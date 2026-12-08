// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.

package operatorcmd

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/operatordeploy"
)

func TestDeploymentStateRejectsIncompleteOrUnknownProgress(t *testing.T) {
	for _, data := range []string{
		`{`, `{}`, `{"phase":"unknown","updated_at":"2026-10-08T00:00:00Z"}`,
		`{"phase":"pending_approval","updated_at":"2026-10-08T00:00:00Z"}`,
		`{"phase":"ready","updated_at":"2026-10-08T00:00:00Z"}`,
		`{"phase":"failed","updated_at":"2026-10-08T00:00:00Z"}`,
		`{"phase":"ready","operator_session_id":"session"}`,
		`{"phase":"requesting","updated_at":"2026-10-08T00:00:00Z"}`,
		`{"phase":"requesting","fingerprints":{"operator":"op-fp"},"updated_at":"2026-10-08T00:00:00Z"}`,
	} {
		t.Run(data, func(t *testing.T) {
			_, err := operatordeploy.DecodeOperatorDeploymentState([]byte(data))
			require.ErrorIs(t, err, constants.ErrOperatorDeployFailed)
		})
	}
	state, err := operatordeploy.DecodeOperatorDeploymentState([]byte("null"))
	require.NoError(t, err)
	require.Nil(t, state)
}

func TestDeploymentStateAcceptsARequestingWorkerWithBothFingerprints(t *testing.T) {
	state, err := operatordeploy.DecodeOperatorDeploymentState([]byte(`{"phase":"requesting","fingerprints":{"operator":"op-fp","auditor_key":"auditor-fp"},"updated_at":"2026-10-08T00:00:00Z"}`))
	require.NoError(t, err)
	require.Equal(t, models.OperatorDeploymentPhaseRequesting, state.Phase)
	require.Equal(t, models.PlatformEnrollmentCSRFingerprints{Operator: "op-fp", AuditorKey: "auditor-fp"}, state.Fingerprints)
}

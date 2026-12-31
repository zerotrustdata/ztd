// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package models

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestDeviceLinkKeyScope_NormalizeAndValidate(t *testing.T) {
	t.Parallel()

	t.Run("accepts inference-only auto-approve under consensus", func(t *testing.T) {
		t.Parallel()
		scope, err := (DeviceLinkKeyScope{
			AllowedComponentKind: PlatformComponentOperator,
			AllowedCapabilities:  constants.OperatorCapabilities{constants.OperatorCapabilityInference},
			ExternalBindingID:    "node_abc-123:gpu0",
			AutoApprove:          true,
		}).NormalizeAndValidate(constants.PostureConsensus)
		require.NoError(t, err)
		assert.Equal(t, PlatformComponentOperator, scope.AllowedComponentKind)
		assert.Equal(t, constants.OperatorCapabilities{constants.OperatorCapabilityInference}, scope.AllowedCapabilities)
		assert.Equal(t, "node_abc-123:gpu0", scope.ExternalBindingID)
		assert.True(t, scope.AutoApprove)
	})

	t.Run("rejects auto-approve under ratify and notary", func(t *testing.T) {
		t.Parallel()
		s := DeviceLinkKeyScope{
			AllowedComponentKind: PlatformComponentOperator,
			AllowedCapabilities:  constants.OperatorCapabilities{constants.OperatorCapabilityInference},
			AutoApprove:          true,
		}
		_, err := s.NormalizeAndValidate(constants.PostureRatify)
		require.ErrorIs(t, err, constants.ErrDeviceLinkKeyAutoApproveForbidden)

		_, err = s.NormalizeAndValidate(constants.PostureNotary)
		require.ErrorIs(t, err, constants.ErrDeviceLinkKeyAutoApproveForbidden)
	})

	t.Run("rejects auto-approve with data or mixed capabilities or unscoped", func(t *testing.T) {
		t.Parallel()
		for _, caps := range []constants.OperatorCapabilities{
			nil,
			{constants.OperatorCapabilityData},
			{constants.OperatorCapabilityInference, constants.OperatorCapabilityData},
			{constants.OperatorCapabilityInference, constants.OperatorCapabilityObserver},
		} {
			_, err := (DeviceLinkKeyScope{
				AllowedComponentKind: PlatformComponentOperator,
				AllowedCapabilities:  caps,
				AutoApprove:          true,
			}).NormalizeAndValidate(constants.PostureDoctrine)
			require.ErrorIs(t, err, constants.ErrDeviceLinkKeyAutoApproveForbidden)
		}
	})

	t.Run("rejects invalid external_binding_id", func(t *testing.T) {
		t.Parallel()
		_, err := (DeviceLinkKeyScope{
			ExternalBindingID: "bad id with spaces",
		}).NormalizeAndValidate(constants.PostureDoctrine)
		require.ErrorIs(t, err, constants.ErrDeviceLinkKeyScopeInvalid)
	})
}

func TestDeviceLinkKeyScope_EnforceOperatorEnrollment(t *testing.T) {
	t.Parallel()

	scope := DeviceLinkKeyScope{
		AllowedComponentKind: PlatformComponentOperator,
		AllowedCapabilities:  constants.OperatorCapabilities{constants.OperatorCapabilityInference},
		AutoApprove:          true,
	}

	require.NoError(t, scope.EnforceOperatorEnrollment(constants.OperatorCapabilities{constants.OperatorCapabilityInference}))
	require.ErrorIs(t, scope.EnforceOperatorEnrollment(nil), constants.ErrDeviceLinkKeyScopeViolation)
	require.ErrorIs(t, scope.EnforceOperatorEnrollment(constants.OperatorCapabilities{constants.OperatorCapabilityData}), constants.ErrDeviceLinkKeyScopeViolation)
	require.ErrorIs(t, scope.EnforceOperatorEnrollment(constants.OperatorCapabilities{constants.OperatorCapabilityInference, constants.OperatorCapabilityData}), constants.ErrDeviceLinkKeyScopeViolation)

	appOnly := DeviceLinkKeyScope{AllowedComponentKind: PlatformComponentApplication}
	require.ErrorIs(t, appOnly.EnforceOperatorEnrollment(constants.OperatorCapabilities{constants.OperatorCapabilityInference}), constants.ErrDeviceLinkKeyScopeViolation)
}

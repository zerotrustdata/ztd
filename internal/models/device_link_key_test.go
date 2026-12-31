// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package models

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestDeviceLinkKeyScope_NormalizeAndValidate(t *testing.T) {
	t.Parallel()

	t.Run("accepts scoped operator link key with external binding id", func(t *testing.T) {
		t.Parallel()
		scope, err := (DeviceLinkKeyScope{
			AllowedComponentKind: PlatformComponentOperator,
			AllowedCapabilities:  constants.OperatorCapabilities{constants.OperatorCapabilityInference, constants.OperatorCapabilityProvenance},
			ExternalBindingID:    "node_abc-123:gpu0",
		}).NormalizeAndValidate()
		require.NoError(t, err)
		assert.Equal(t, PlatformComponentOperator, scope.AllowedComponentKind)
		assert.Equal(t, constants.OperatorCapabilities{constants.OperatorCapabilityInference, constants.OperatorCapabilityProvenance}, scope.AllowedCapabilities)
		assert.Equal(t, "node_abc-123:gpu0", scope.ExternalBindingID)
	})

	t.Run("infers operator component kind when allowed_capabilities is set", func(t *testing.T) {
		t.Parallel()
		scope, err := (DeviceLinkKeyScope{
			AllowedCapabilities: constants.OperatorCapabilities{constants.OperatorCapabilityInference},
		}).NormalizeAndValidate()
		require.NoError(t, err)
		assert.Equal(t, PlatformComponentOperator, scope.AllowedComponentKind)
		assert.Equal(t, constants.OperatorCapabilities{constants.OperatorCapabilityInference}, scope.AllowedCapabilities)
	})

	t.Run("rejects allowed_capabilities with non-operator component kind", func(t *testing.T) {
		t.Parallel()
		_, err := (DeviceLinkKeyScope{
			AllowedComponentKind: PlatformComponentApplication,
			AllowedCapabilities:  constants.OperatorCapabilities{constants.OperatorCapabilityInference},
		}).NormalizeAndValidate()
		require.ErrorIs(t, err, constants.ErrDeviceLinkKeyScopeInvalid)
	})

	t.Run("rejects invalid external_binding_id", func(t *testing.T) {
		t.Parallel()
		_, err := (DeviceLinkKeyScope{
			ExternalBindingID: "bad id with spaces",
		}).NormalizeAndValidate()
		require.ErrorIs(t, err, constants.ErrDeviceLinkKeyScopeInvalid)
	})

	t.Run("rejects external_binding_id exceeding 128 bytes and accepts 128 bytes", func(t *testing.T) {
		t.Parallel()
		exact, err := (DeviceLinkKeyScope{
			ExternalBindingID: strings.Repeat("a", maxExternalBindingIDBytes),
		}).NormalizeAndValidate()
		require.NoError(t, err)
		assert.Len(t, exact.ExternalBindingID, maxExternalBindingIDBytes)

		_, err = (DeviceLinkKeyScope{
			ExternalBindingID: strings.Repeat("a", maxExternalBindingIDBytes+1),
		}).NormalizeAndValidate()
		require.ErrorIs(t, err, constants.ErrDeviceLinkKeyScopeInvalid)
	})

	t.Run("rejects unsupported allowed_component_kind", func(t *testing.T) {
		t.Parallel()
		_, err := (DeviceLinkKeyScope{
			AllowedComponentKind: PlatformComponentKind("unsupported"),
		}).NormalizeAndValidate()
		require.ErrorIs(t, err, constants.ErrDeviceLinkKeyScopeInvalid)
	})

	t.Run("rejects invalid allowed_capabilities", func(t *testing.T) {
		t.Parallel()
		_, err := (DeviceLinkKeyScope{
			AllowedComponentKind: PlatformComponentOperator,
			AllowedCapabilities:  constants.OperatorCapabilities{constants.OperatorCapability("bogus")},
		}).NormalizeAndValidate()
		require.ErrorIs(t, err, constants.ErrDeviceLinkKeyScopeInvalid)
		require.ErrorIs(t, err, constants.ErrOperatorCapabilityInvalid)
	})
}

func TestDeviceLinkKeyScope_EnforceOperatorEnrollment(t *testing.T) {
	t.Parallel()

	scope := DeviceLinkKeyScope{
		AllowedComponentKind: PlatformComponentOperator,
		AllowedCapabilities:  constants.OperatorCapabilities{constants.OperatorCapabilityInference},
	}

	require.NoError(t, scope.EnforceOperatorEnrollment(constants.OperatorCapabilities{constants.OperatorCapabilityInference}))
	require.ErrorIs(t, scope.EnforceOperatorEnrollment(nil), constants.ErrDeviceLinkKeyScopeViolation)
	require.ErrorIs(t, scope.EnforceOperatorEnrollment(constants.OperatorCapabilities{constants.OperatorCapabilityData}), constants.ErrDeviceLinkKeyScopeViolation)
	require.ErrorIs(t, scope.EnforceOperatorEnrollment(constants.OperatorCapabilities{constants.OperatorCapabilityInference, constants.OperatorCapabilityData}), constants.ErrDeviceLinkKeyScopeViolation)

	appOnly := DeviceLinkKeyScope{AllowedComponentKind: PlatformComponentApplication}
	require.ErrorIs(t, appOnly.EnforceOperatorEnrollment(constants.OperatorCapabilities{constants.OperatorCapabilityInference}), constants.ErrDeviceLinkKeyScopeViolation)

	unscoped := DeviceLinkKeyScope{}
	require.NoError(t, unscoped.EnforceOperatorEnrollment(nil))
	require.NoError(t, unscoped.EnforceOperatorEnrollment(constants.OperatorCapabilities{constants.OperatorCapabilityData}))
	require.NoError(t, unscoped.EnforceOperatorEnrollment(constants.OperatorCapabilities{constants.OperatorCapabilityInference, constants.OperatorCapabilityProvenance}))

	operatorOnly := DeviceLinkKeyScope{AllowedComponentKind: PlatformComponentOperator}
	require.NoError(t, operatorOnly.EnforceOperatorEnrollment(nil))
	require.NoError(t, operatorOnly.EnforceOperatorEnrollment(constants.OperatorCapabilities{constants.OperatorCapabilityData, constants.OperatorCapabilityInference}))
}

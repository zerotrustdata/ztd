// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package governance

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestNewIngressRefusal_ExecutionProfileErrorsCarryTypedCode(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		sentinel error
	}{
		{"workspace only action denied", constants.ErrOperatorWorkspaceOnlyActionDenied},
		{"execution profile invalid", constants.ErrOperatorExecutionProfileInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refusal := NewIngressRefusal(tc.sentinel)
			require.NotNil(t, refusal)
			assert.Equal(t, operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_WITNESS_NOT_CAPABLE, refusal.GetCode())
			assert.Equal(t, tc.sentinel.Error(), refusal.GetError())
			assert.NotEqual(t, constants.ErrInternal.Error(), refusal.GetError())
		})
	}
}

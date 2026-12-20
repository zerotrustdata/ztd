// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package tribunal

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func TestConsensusMemberAppIDsMatchConstants(t *testing.T) {
	require.Equal(t, constants.TribunalConsensusMemberAppIDs(), ConsensusMemberAppIDs())
}

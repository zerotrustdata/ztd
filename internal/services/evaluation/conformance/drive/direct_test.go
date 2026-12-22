// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package drive

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/conformance/cases"
	"github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
	"github.com/zerotrustdata/ztd/internal/tools/agent_harness/config"
)

func TestNewDirectRejectsFaultInTwoSets(t *testing.T) {
	c, err := client.New(config.Config{MTLSBaseURL: "http://127.0.0.1:1"})
	require.NoError(t, err)

	_, err = NewDirect(c, testIdentity().Persona, testIdentity().Target, nil, BaseMutators(), MutatorSet{
		cases.FaultExpired: {},
	})
	assert.ErrorIs(t, err, constants.ErrAlreadyExists)
}

func TestNewDirectRejectsNilClient(t *testing.T) {
	_, err := NewDirect(nil, testIdentity().Persona, testIdentity().Target, nil)
	assert.ErrorIs(t, err, constants.ErrMissingRequiredField)
}

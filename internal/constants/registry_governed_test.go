// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package constants

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateGovernedRequest(t *testing.T) {
	t.Parallel()

	action, err := ValidateGovernedRequest(Event.Operator.FsRead.Requested)
	require.NoError(t, err)
	assert.Equal(t, ActionTypeFsRead, action)

	_, err = ValidateGovernedRequest(Event.Operator.Command.Completed)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrTxEventNotRequest)

	_, err = ValidateGovernedRequest(EventType("ztd.v1.not.registered"))
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrTxUnknownEventType)
}

func TestValidateGovernedEnvelopeFields(t *testing.T) {
	t.Parallel()

	err := ValidateGovernedEnvelopeFields(Event.Operator.FsRead.Requested, ActionTypeFsRead)
	require.NoError(t, err)

	err = ValidateGovernedEnvelopeFields(Event.Operator.FsRead.Requested, ActionTypeExecuteBash)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrTxEventActionMismatch)
}

func TestValidateGovernedResultEnvelope(t *testing.T) {
	t.Parallel()

	err := ValidateGovernedResultEnvelope(
		Event.Operator.Command.Requested,
		Event.Operator.Command.Completed,
		ActionTypeExecuteBash,
	)
	require.NoError(t, err)

	err = ValidateGovernedResultEnvelope(
		Event.Operator.Command.Requested,
		Event.Operator.Command.Completed,
		ActionTypeFsRead,
	)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrTxEventActionMismatch)

	err = ValidateGovernedResultEnvelope(
		Event.Operator.Command.Requested,
		Event.Operator.FsRead.Completed,
		ActionTypeExecuteBash,
	)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrTxOutcomeNotAllowed)

	err = ValidateGovernedResultEnvelope(
		Event.Operator.Command.Requested,
		EventType("ztd.v1.not.registered"),
		ActionTypeExecuteBash,
	)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrTxOutcomeNotRegistered)
}

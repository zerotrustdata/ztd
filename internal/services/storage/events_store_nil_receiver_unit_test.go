// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

// TestNilEventsStore_WritesFailClosed pins M4: every write path on a nil store
// returns ErrLocalFirstEventsStoreDisabled, matching the read paths, never a silent success.
func TestNilEventsStore_WritesFailClosed(t *testing.T) {
	var ass *LocalFirstEventsStore
	event := &Event{OperatorSessionID: "s", Type: constants.Event.Operator.Audit.Command}

	require.ErrorIs(t, ass.CreateSession("s", constants.SessionTypeOperator, "t", "u"), constants.ErrLocalFirstEventsStoreDisabled)
	require.ErrorIs(t, ass.StartSession("s", constants.SessionTypeOperator, "t", "u"), constants.ErrLocalFirstEventsStoreDisabled)
	require.ErrorIs(t, ass.EndSession("s"), constants.ErrLocalFirstEventsStoreDisabled)
	require.ErrorIs(t, ass.RecordEvents([]*Event{event}), constants.ErrLocalFirstEventsStoreDisabled)
	require.ErrorIs(t, ass.RecordEvents(nil), constants.ErrLocalFirstEventsStoreDisabled)
	_, err := ass.RecordEvent(event)
	require.ErrorIs(t, err, constants.ErrLocalFirstEventsStoreDisabled)
	_, _, _, err = ass.RecordEventChained(event)
	require.ErrorIs(t, err, constants.ErrLocalFirstEventsStoreDisabled)
	require.ErrorIs(t, ass.RecordEventReceipt(&models.EventReceiptRecord{}), constants.ErrLocalFirstEventsStoreDisabled)
	require.ErrorIs(t, ass.RecordFileMutation(&FileMutationLog{}), constants.ErrLocalFirstEventsStoreDisabled)
	require.ErrorIs(t, ass.DocDelete(context.Background(), "c", "id"), constants.ErrLocalFirstEventsStoreDisabled)
}

// TestEncryptAuditContent_LockedVaultFailsClosedForEmptyContent pins L2: a missing
// or locked vault fails regardless of content length.
func TestEncryptAuditContent_LockedVaultFailsClosedForEmptyContent(t *testing.T) {
	_, err := encryptEventsContent(nil, eventColumnContentText, "1", "")
	require.ErrorIs(t, err, constants.ErrLocalFirstEventsStoreVaultLocked)
	_, err = encryptEventsContent(nil, eventColumnContentText, "1", "content")
	require.ErrorIs(t, err, constants.ErrLocalFirstEventsStoreVaultLocked)
}

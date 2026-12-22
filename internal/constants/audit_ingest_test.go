// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package constants

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateAuditRecordRequest(t *testing.T) {
	recorded, err := ValidateAuditRecordRequest(EventOperatorAuditDirectCommandRecordRequested)
	require.NoError(t, err)
	assert.Equal(t, EventOperatorAuditDirectCommandRecorded, recorded)

	_, err = ValidateAuditRecordRequest(EventOperatorCommandRequested)
	assert.ErrorIs(t, err, ErrAuditIngestInvalidRequest)
}

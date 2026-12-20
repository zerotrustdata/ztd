// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package gateway

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/marshaler"
	"github.com/zerotrustdata/ztd/internal/models"
)

func TestAppPolicyStoreService_GetAppPolicy(t *testing.T) {
	db := newTestDB(t)
	svc := db.GetAppPolicyStore()

	// Test non-existent policy
	policy, err := svc.GetAppPolicy(t.Context(), "non-existent")
	require.NoError(t, err)
	require.Nil(t, policy)

	// Test existing policy
	appID := "test-app"
	expectedPolicy := &models.AppPolicy{
		AppID: appID,
	}

	// Convert expectedPolicy to json.RawMessage
	data, err := json.Marshal(expectedPolicy)
	require.NoError(t, err)

	err = svc.docSvc.DocSet(t.Context(), marshaler.CollectionName(constants.CollectionAppPolicies), appID, data)
	require.NoError(t, err)

	policy, err = svc.GetAppPolicy(t.Context(), appID)
	require.NoError(t, err)
	require.NotNil(t, policy)
	require.Equal(t, appID, policy.AppID)
}

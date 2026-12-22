// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// RequestorUserID returns the transport-bound user for governed attribution.
// Apps act for their delegated user; other principals use their authenticated
// user. This value must not authorize human-only operations.
func RequestorUserID(ctx context.Context) string {
	key := constants.ContextKeyUserID
	if appID, _ := ctx.Value(constants.ContextKeyAppID).(string); appID != "" {
		key = constants.ContextKeyDelegatedUserID
	}
	userID, _ := ctx.Value(key).(string)
	return userID
}

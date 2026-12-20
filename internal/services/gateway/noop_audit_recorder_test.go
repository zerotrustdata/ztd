// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package gateway

import "github.com/zerotrustdata/ztd/internal/services/storage"

// noopAuditEventRecorder satisfies mcp.AuditEventRecorder for tests that build a
// GatewayService but do not exercise audit recording. Production code never
// defaults to it: a nil EventsStore is a construction error.
type noopAuditEventRecorder struct{}

func (noopAuditEventRecorder) RecordEvent(*storage.Event) (int64, error) { return 0, nil }

func (noopAuditEventRecorder) RecordEventOnce(*storage.Event) (int64, bool, error) {
	return 0, true, nil
}

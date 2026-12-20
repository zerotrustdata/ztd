// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"context"

	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// EnvelopeProcessor is the minimal interface for envelope processing.
// This allows test doubles in tests while using the concrete OperatorPubSubService in production.
type EnvelopeProcessor interface {
	ProcessEnvelope(ctx context.Context, payload []byte) (*operatorv1.EventReceipt, error)
}

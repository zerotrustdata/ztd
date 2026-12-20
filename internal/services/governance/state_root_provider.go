// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package governance

import "context"

//go:generate mockery --name StateRootProvider --output ./mocks --dir .

// StateRootProvider defines the interface for obtaining the current state root.
// Implementations honor ctx for every read they perform.
type StateRootProvider interface {
	GetCurrentStateRoot(ctx context.Context) (string, error)
}

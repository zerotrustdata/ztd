// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package inference

import "context"

type attemptStoreKey struct{}

// WithAttemptStore binds provider response storage to one governed execution.
func WithAttemptStore(ctx context.Context, store AttemptStore) context.Context {
	return context.WithValue(ctx, attemptStoreKey{}, store)
}

func attemptStoreFromContext(ctx context.Context) AttemptStore {
	store, _ := ctx.Value(attemptStoreKey{}).(AttemptStore)
	return store
}

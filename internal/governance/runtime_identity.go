// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package governance

// RuntimeIdentity is the Operator and audit session a runtime owns. The session
// is the one the runtime's local-first events store holds; it is never taken from an
// envelope's claim.
type RuntimeIdentity struct {
	OperatorID string
	SessionID  string
}

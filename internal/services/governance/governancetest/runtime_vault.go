// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package governancetest

// UnlockedVault satisfies governance.RuntimeVault for tests that exercise the L4
// Warden without a real encryption vault. Production wires the runtime's vault.
type UnlockedVault struct{}

// IsUnlocked always reports an unlocked vault.
func (UnlockedVault) IsUnlocked() bool { return true }

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package keystore

import (
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// platformKeyring returns the macOS login Keychain.
func platformKeyring(fs.RuntimeFileService) (Keyring, error) {
	return newKeychainKeyring()
}

// platformIdentityKeyring returns the macOS login Keychain item scoped to
// client identity secrets, isolated from the Gateway/Operator master key.
func platformIdentityKeyring(fs.RuntimeFileService) (Keyring, error) {
	return newKeychainKeyringFor(identityKeyStoreName, identityKeyName)
}

// platformCLISeedKeyring returns a macOS Keychain item directly storing the
// 32-byte ML-DSA-65 CLI private key seed for runtimeID without touching disk.
func platformCLISeedKeyring(runtimeID string) (Keyring, bool, error) {
	kr, err := newKeychainKeyringFor(cliIdentityServiceName, "cli-key-"+runtimeID)
	if err != nil {
		return nil, false, err
	}
	return kr, true, nil
}

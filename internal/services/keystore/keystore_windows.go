// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package keystore

import (
	"path/filepath"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// platformKeyring returns the DPAPI keyring, which seals the master key to the
// current Windows user.
func platformKeyring(fileSvc fs.RuntimeFileService) (Keyring, error) {
	return newDPAPIKeyring(fileSvc)
}

// platformIdentityKeyring returns the isolated DPAPI keyring for client
// identity secrets, separate from the Gateway/Operator runtime master key.
func platformIdentityKeyring(fileSvc fs.RuntimeFileService) (Keyring, error) {
	return newDPAPIKeyringAt(
		fileSvc,
		filepath.Join(constants.SecretsDirname, constants.IdentityKeyDPAPIFilename),
		[]byte(identityKeyStoreName+"/"+identityKeyName),
	)
}

// platformCLISeedKeyring reports false on Windows so CLI identity keys use the
// isolated DPAPI-backed identity keystore.
func platformCLISeedKeyring(string) (Keyring, bool, error) {
	return nil, false, nil
}

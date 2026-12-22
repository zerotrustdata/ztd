// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

//go:build android

package keystore

import (
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// platformKeyring fails closed on Android unless the host app injects a
// Keyring implementation backed by Android Keystore via keystore.Options.Keyring.
func platformKeyring(_ fs.RuntimeFileService) (Keyring, error) {
	return nil, constants.ErrAndroidKeyringRequired
}

func platformIdentityKeyring(_ fs.RuntimeFileService) (Keyring, error) {
	return nil, constants.ErrAndroidKeyringRequired
}

func platformCLISeedKeyring(_ string) (Keyring, bool, error) {
	return nil, false, nil
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package auth

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
)

// sealTestKey stores CLI keys in cfg's CLI key store (never .ztd/cli.key) and
// seals app identity keys at keyPath under cfg's isolated identity keyring.
func sealTestKey(t *testing.T, fileSvc fs.RuntimeFileService, cfg *config.Config, keyPath string, keyPEM []byte) {
	t.Helper()
	if keyPath == cfg.CLIKeyFile() {
		if cfg.CLISeedKeyring == nil && cfg.IdentityKeyring == nil && cfg.Keyring == nil {
			cfg.CLISeedKeyring = keystoretest.NewMemoryKeyring()
		}
		priv, err := pqcrypto.ParsePrivateKeyPEM(keyPEM)
		require.NoError(t, err)
		require.NoError(t, StoreCLIKey(context.Background(), fileSvc, cfg, priv, time.Now().Add(24*time.Hour)))
		return
	}
	if cfg.IdentityKeyring == nil && cfg.Keyring == nil {
		cfg.IdentityKeyring = keystoretest.NewMemoryKeyring()
	}
	require.NoError(t, SealIdentityKey(context.Background(), fileSvc, cfg, keyPath, keyPEM))
}

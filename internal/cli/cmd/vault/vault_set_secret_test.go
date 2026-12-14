// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package vaultcmd

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

func TestVaultSetSecretCmd_SealsFromStdinWithoutEchoing(t *testing.T) {
	fileSvc, _ := cmdtest.NewCmdTestEnv(t)
	ks, err := keystore.NewWithKeyringAndFS(testutil.NewTestLogger(), keystoretest.NewMemoryKeyring(), fileSvc)
	require.NoError(t, err)
	require.NoError(t, ks.Initialize())

	cmd := vaultSetSecretCmdWithConfig(cmdtest.FileSvcFactoryFor(fileSvc), func(_ fs.RuntimeFileService, _ bool) (*keystore.Keystore, error) {
		return ks, nil
	})
	secretValue := "tvly-sealed-secret-value"
	cmd.SetIn(bytes.NewBufferString(secretValue + "\n"))
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)

	require.NoError(t, cmd.RunE(cmd, []string{constants.WebCredentialTavily}))
	assert.NotContains(t, out.String(), secretValue, "secret value must never be printed")

	decrypted, err := ks.DecryptSecret(constants.WebCredentialTavily)
	require.NoError(t, err)
	assert.Equal(t, secretValue, decrypted)
}

func TestVaultSetSecretCmd_RejectsInvalidInput(t *testing.T) {
	fileSvc, _ := cmdtest.NewCmdTestEnv(t)
	ks, err := keystore.NewWithKeyringAndFS(testutil.NewTestLogger(), keystoretest.NewMemoryKeyring(), fileSvc)
	require.NoError(t, err)
	require.NoError(t, ks.Initialize())

	cmd := vaultSetSecretCmdWithConfig(cmdtest.FileSvcFactoryFor(fileSvc), func(_ fs.RuntimeFileService, _ bool) (*keystore.Keystore, error) {
		return ks, nil
	})
	cmd.SetIn(bytes.NewBufferString("   \n"))
	require.ErrorIs(t, cmd.RunE(cmd, []string{constants.WebCredentialTavily}), constants.ErrWebCredentialInvalid)

	cmd.SetIn(bytes.NewBufferString("ok-value\n"))
	require.ErrorIs(t, cmd.RunE(cmd, []string{"../escape"}), constants.ErrValidationFailed)
}

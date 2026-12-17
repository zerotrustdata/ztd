// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package vaultcmd

import (
	"bytes"
	"fmt"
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

var (
	errFactory         = fmt.Errorf("factory boom")
	errKeystoreFactory = fmt.Errorf("keystore factory boom")
)

func failingKeystoreFactory(_ fs.RuntimeFileService, _ bool) (*keystore.Keystore, error) {
	return nil, errKeystoreFactory
}

func dummyKeystoreFactory(_ fs.RuntimeFileService, _ bool) (*keystore.Keystore, error) {
	return nil, nil
}

func TestVaultInitCmdWithConfig_FileSvcFactoryError(t *testing.T) {
	cmd := vaultInitCmdWithConfig(cmdtest.FailingFileSvcFactory(errFactory), dummyKeystoreFactory)
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	err := cmd.RunE(cmd, nil)
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrFileServiceInit)
	assert.ErrorIs(t, err, errFactory)
}

func TestVaultUnlockCmdWithConfig_FileSvcFactoryError(t *testing.T) {
	cmd := vaultUnlockCmdWithConfig(cmdtest.FailingFileSvcFactory(errFactory), dummyKeystoreFactory)
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	err := cmd.RunE(cmd, nil)
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrFileServiceInit)
	assert.ErrorIs(t, err, errFactory)
}

func TestVaultRekeyCmdWithConfig_FileSvcFactoryError(t *testing.T) {
	cmd := vaultRekeyCmdWithConfig(cmdtest.FailingFileSvcFactory(errFactory), dummyKeystoreFactory)
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	err := cmd.RunE(cmd, nil)
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrFileServiceInit)
	assert.ErrorIs(t, err, errFactory)
}

func TestVaultStatusCmdWithConfig_FileSvcFactoryError(t *testing.T) {
	cmd := vaultStatusCmdWithConfig(cmdtest.FailingFileSvcFactory(errFactory))
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	err := cmd.RunE(cmd, nil)
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrFileServiceInit)
	assert.ErrorIs(t, err, errFactory)
}

func TestVaultResetCmdWithConfig_FileSvcFactoryError(t *testing.T) {
	cmd := vaultResetCmdWithConfig(cmdtest.FailingFileSvcFactory(errFactory))
	cmd.Flags().Set("confirm", "true")
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	err := cmd.RunE(cmd, nil)
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrFileServiceInit)
	assert.ErrorIs(t, err, errFactory)
}

func TestVaultSetSecretCmdWithConfig_FileSvcFactoryError(t *testing.T) {
	cmd := vaultSetSecretCmdWithConfig(cmdtest.FailingFileSvcFactory(errFactory), dummyKeystoreFactory)
	cmd.SetIn(bytes.NewBufferString("tvly-test-key\n"))
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	err := cmd.RunE(cmd, []string{constants.WebCredentialTavily})
	require.Error(t, err)
	require.ErrorIs(t, err, constants.ErrFileServiceInit)
	assert.ErrorIs(t, err, errFactory)
}

func TestVaultInitCmdWithConfig_KeystoreFactoryError(t *testing.T) {
	fileSvc, _ := cmdtest.NewCmdTestEnv(t)
	cmd := vaultInitCmdWithConfig(cmdtest.FileSvcFactoryFor(fileSvc), failingKeystoreFactory)
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	err := cmd.RunE(cmd, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, errKeystoreFactory)
}

func TestVaultUnlockCmdWithConfig_KeystoreFactoryError(t *testing.T) {
	fileSvc, _ := cmdtest.NewCmdTestEnv(t)
	realKS, err := keystore.NewWithKeyringAndFS(testutil.NewTestLogger(), keystoretest.NewMemoryKeyring(), fileSvc)
	require.NoError(t, err)
	require.NoError(t, realKS.Initialize())
	require.NoError(t, realKS.InitVault())

	cmd := vaultUnlockCmdWithConfig(cmdtest.FileSvcFactoryFor(fileSvc), failingKeystoreFactory)
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	err = cmd.RunE(cmd, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, errKeystoreFactory)
}

func TestVaultRekeyCmdWithConfig_KeystoreFactoryError(t *testing.T) {
	fileSvc, _ := cmdtest.NewCmdTestEnv(t)
	realKS, err := keystore.NewWithKeyringAndFS(testutil.NewTestLogger(), keystoretest.NewMemoryKeyring(), fileSvc)
	require.NoError(t, err)
	require.NoError(t, realKS.Initialize())
	require.NoError(t, realKS.InitVault())

	cmd := vaultRekeyCmdWithConfig(cmdtest.FileSvcFactoryFor(fileSvc), failingKeystoreFactory)
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	err = cmd.RunE(cmd, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, errKeystoreFactory)
}

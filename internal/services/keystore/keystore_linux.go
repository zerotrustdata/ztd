// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build linux && !android

package keystore

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// platformKeyring returns the Linux master key store: an existing
// ssh-agent-sealed key, else the Secret Service, else ssh-agent when the
// Secret Service is unreachable or has no persistent default keyring
// (SSH-only sessions, servers, WSL). Other Secret Service failures fail
// closed because the key may live there.
func platformKeyring(fileSvc fs.RuntimeFileService) (Keyring, error) {
	return selectLinuxKeyring(fileSvc, dialSecretService, dialSSHAgent)
}

// platformIdentityKeyring returns the isolated Linux client-identity sealing
// key store, completely separate from the Gateway/Operator runtime master key.
func platformIdentityKeyring(fileSvc fs.RuntimeFileService) (Keyring, error) {
	return selectLinuxKeyringFor(
		fileSvc,
		filepath.Join(constants.SecretsDirname, constants.IdentityKeySSHAgentFilename),
		identityKeyStoreName,
		identityKeyName,
		dialSecretService,
		dialSSHAgent,
	)
}

// platformCLISeedKeyring returns a Secret Service keyring directly storing the
// CLI private key seed for runtimeID when a persistent Secret Service default
// collection is available. On headless Linux hosts without Secret Service, it
// returns (nil, false, nil) so callers use the in-memory CLI session agent.
func platformCLISeedKeyring(runtimeID string) (Keyring, bool, error) {
	return selectLinuxCLISeedKeyring(dialSecretService, runtimeID)
}

func selectLinuxCLISeedKeyring(dialSecrets secretServiceDialer, runtimeID string) (Keyring, bool, error) {
	kr, err := newSecretServiceKeyringFor(dialSecrets, cliIdentityServiceName, "cli-key-"+runtimeID)
	if err == nil {
		return kr, true, nil
	}
	if errors.Is(err, constants.ErrKeyStoreNoDefaultCollection) || errors.Is(err, constants.ErrKeyStoreSecretServiceDown) {
		return nil, false, nil
	}
	return nil, false, err
}

func selectLinuxKeyring(fileSvc fs.RuntimeFileService, dialSecrets secretServiceDialer, dialAgent sshAgentDialer) (Keyring, error) {
	return selectLinuxKeyringFor(
		fileSvc,
		filepath.Join(constants.SecretsDirname, constants.MasterKeySSHAgentFilename),
		keyStoreName,
		masterKeyName,
		dialSecrets,
		dialAgent,
	)
}

func selectLinuxKeyringFor(
	fileSvc fs.RuntimeFileService,
	sshAgentRelPath string,
	storeName string,
	keyName string,
	dialSecrets secretServiceDialer,
	dialAgent sshAgentDialer,
) (Keyring, error) {
	sshAgent := newSSHAgentKeyringAt(fileSvc, sshAgentRelPath, dialAgent)
	sealed, err := sshAgent.sealed()
	if err != nil {
		return nil, err
	}
	if sealed {
		return sshAgent, nil
	}
	secretService, ssErr := newSecretServiceKeyringFor(dialSecrets, storeName, keyName)
	if ssErr == nil {
		return secretService, nil
	}
	if !errors.Is(ssErr, constants.ErrKeyStoreNoDefaultCollection) && !errors.Is(ssErr, constants.ErrKeyStoreSecretServiceDown) {
		return nil, ssErr
	}
	if err := sshAgent.usable(); err != nil {
		return nil, fmt.Errorf("%w; %w", ssErr, err)
	}
	return sshAgent, nil
}

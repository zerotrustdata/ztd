// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package ztdmobile

import (
	"fmt"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keyring"
)

// KeyringBridge is implemented by the mobile host (Android Keystore or iOS
// Keychain) to seal and unseal the Operator's 32-byte master encryption key.
//
// RetrieveMasterKey MUST return a nil/empty slice with a nil error when no
// master key has been stored yet; the Go adapter translates that to
// constants.ErrKeyStoreKeyNotFound so keystore.Open generates and seals a
// fresh master key. Any other storage or hardware failure MUST return a
// non-nil error so startup fails closed.
type KeyringBridge interface {
	RetrieveMasterKey() ([]byte, error)
	StoreMasterKey(key []byte) error
	DeleteMasterKey() error
	Name() string
}

type keyringBridgeAdapter struct {
	bridge KeyringBridge
}

var _ keyring.Keyring = (*keyringBridgeAdapter)(nil)

func newKeyringBridgeAdapter(bridge KeyringBridge) (*keyringBridgeAdapter, error) {
	if bridge == nil {
		return nil, constants.ErrAndroidKeyringRequired
	}
	return &keyringBridgeAdapter{bridge: bridge}, nil
}

func (a *keyringBridgeAdapter) RetrieveMasterKey() ([]byte, error) {
	key, err := a.bridge.RetrieveMasterKey()
	if err != nil {
		return nil, fmt.Errorf("mobile keyring retrieve: %w", err)
	}
	if len(key) == 0 {
		return nil, constants.ErrKeyStoreKeyNotFound
	}
	out := make([]byte, len(key))
	copy(out, key)
	clear(key)
	return out, nil
}

func (a *keyringBridgeAdapter) StoreMasterKey(key []byte) error {
	if len(key) == 0 {
		return constants.ErrKeyStoreInvalidKeyLength
	}
	buf := make([]byte, len(key))
	defer clear(buf)
	copy(buf, key)
	if err := a.bridge.StoreMasterKey(buf); err != nil {
		return fmt.Errorf("mobile keyring store: %w", err)
	}
	return nil
}

func (a *keyringBridgeAdapter) DeleteMasterKey() error {
	if err := a.bridge.DeleteMasterKey(); err != nil {
		return fmt.Errorf("mobile keyring delete: %w", err)
	}
	return nil
}

func (a *keyringBridgeAdapter) Name() string {
	if name := strings.TrimSpace(a.bridge.Name()); name != "" {
		return name
	}
	return "mobile-keystore"
}

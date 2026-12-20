// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package keystore

import (
	"crypto/mldsa"
	"encoding/hex"
	"fmt"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
)

// SigningPublicKey reads a pinned runtime signing identity without creating or
// rotating it. The seed comes from the local keystore, never from evidence.
func (k *Keystore) SigningPublicKey(secretName string) (*mldsa.PublicKey, error) {
	if k == nil {
		return nil, constants.ErrTrustedSignerKeyNotFound
	}
	encoded, err := k.DecryptSecret(secretName)
	if err != nil {
		return nil, fmt.Errorf("read signing identity %s: %w", secretName, err)
	}
	seed, err := hex.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("signing identity %s: %w: %w", secretName, constants.ErrValidationFailed, err)
	}
	defer clear(seed)
	privateKey, err := pqcrypto.NewPrivateKeyFromSeed(seed)
	if err != nil {
		return nil, fmt.Errorf("signing identity %s: %w", secretName, constants.ErrValidationFailed)
	}
	return privateKey.PublicKey(), nil
}

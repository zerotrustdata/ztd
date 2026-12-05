// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"crypto/mldsa"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestReceiptSignerKey_EmbeddedOperatorResolvesToGatewayActuatorKey(t *testing.T) {
	priv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	pub := priv.PublicKey()
	keyID := pqcrypto.KeyID(pub)
	svc := NewSignerStoreService(nil, nil, nil, pub, keyID)

	got, err := svc.ReceiptSignerKey(t.Context(), string(constants.DocIDEmbeddedOperator),
		&operatorv1.EventReceipt{SignerKeyId: keyID})
	require.NoError(t, err)
	assert.Equal(t, pub, got)
	var _ *mldsa.PublicKey = got
}

func TestReceiptSignerKey_EmbeddedOperatorRejectsMismatchedSignerKeyID(t *testing.T) {
	priv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	pub := priv.PublicKey()
	otherPriv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	other := otherPriv.PublicKey()
	svc := NewSignerStoreService(nil, nil, nil, pub, pqcrypto.KeyID(pub))

	_, err = svc.ReceiptSignerKey(t.Context(), string(constants.DocIDEmbeddedOperator),
		&operatorv1.EventReceipt{SignerKeyId: pqcrypto.KeyID(other)})
	assert.ErrorIs(t, err, constants.ErrReceiptSignerNotBound)
}

func TestReceiptSignerKey_EmbeddedOperatorWithoutGatewayKeyIsNotBound(t *testing.T) {
	svc := NewSignerStoreService(nil, nil, nil, nil, "")

	_, err := svc.ReceiptSignerKey(t.Context(), string(constants.DocIDEmbeddedOperator),
		&operatorv1.EventReceipt{SignerKeyId: ""})
	assert.ErrorIs(t, err, constants.ErrReceiptSignerNotBound)
}

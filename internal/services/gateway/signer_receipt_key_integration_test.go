// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package gateway

import (
	"crypto/mldsa"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/marshaler"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/pubsub"
	"github.com/zerotrustdata/ztd/internal/testutil"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
	pubsubv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/pubsub/v1"
)

// seedOperatorDocument stores an OperatorDocument carrying the given bound
// Actuator key. A nil key stores an Operator with no bound key.
func seedOperatorDocument(t *testing.T, svc *SignerStoreService, operatorID string, actuatorPub *mldsa.PublicKey, auditorPub ...*mldsa.PublicKey) {
	t.Helper()
	doc := &operatorv1.OperatorDocument{Id: operatorID}
	if actuatorPub != nil {
		doc.ActuatorPublicKey = pqcrypto.EncodePublicKeyHex(actuatorPub)
		doc.ActuatorKeyId = pqcrypto.KeyID(actuatorPub)
	}
	if len(auditorPub) > 0 && auditorPub[0] != nil {
		doc.AuditorPublicKey = pqcrypto.EncodePublicKeyHex(auditorPub[0])
		doc.AuditorKeyId = pqcrypto.KeyID(auditorPub[0])
	}
	raw, err := models.MarshalOperatorDocument(doc)
	require.NoError(t, err)
	require.NoError(t, svc.docSvc.DocSet(t.Context(), marshaler.CollectionName(constants.CollectionOperators), operatorID, raw))
}

func TestGetOperatorAuditorSignerResolvesOnlyTheBoundKey(t *testing.T) {
	svc := setupSignerStore(t)
	priv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	pub := priv.PublicKey()
	otherPriv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	other := otherPriv.PublicKey()
	keyID := pqcrypto.KeyID(pub)
	seedOperatorDocument(t, svc, "operator-auditor", nil, pub)

	got, err := svc.GetOperatorAuditorSigner(t.Context(), "operator-auditor", keyID)
	require.NoError(t, err)
	assert.Equal(t, pub.Bytes(), got.Bytes())

	_, err = svc.GetOperatorAuditorSigner(t.Context(), "operator-auditor", pqcrypto.KeyID(other))
	require.ErrorIs(t, err, constants.ErrTrustedSignerKeyNotFound)
	_, err = svc.GetOperatorAuditorSigner(t.Context(), "operator-missing", keyID)
	assert.ErrorIs(t, err, constants.ErrTrustedSignerKeyNotFound)
}

func TestReceiptSignerKey_OutboundOperatorResolvesToBoundKey(t *testing.T) {
	svc := setupSignerStore(t)
	pubKey := generateTestPublicKey(t)
	keyID := pqcrypto.KeyID(pubKey)
	seedOperatorDocument(t, svc, "operator-bound", pubKey)

	got, err := svc.ReceiptSignerKey(t.Context(), "operator-bound", &operatorv1.EventReceipt{SignerKeyId: keyID})
	require.NoError(t, err)
	assert.Equal(t, pubKey.Bytes(), got.Bytes())
}

func TestReceiptSignerKey_OutboundOperatorWithoutBoundKeyIsNotBound(t *testing.T) {
	svc := setupSignerStore(t)
	pubKey := generateTestPublicKey(t)
	seedOperatorDocument(t, svc, "operator-unbound", nil)

	_, err := svc.ReceiptSignerKey(t.Context(), "operator-unbound", &operatorv1.EventReceipt{SignerKeyId: pqcrypto.KeyID(pubKey)})
	require.ErrorIs(t, err, constants.ErrReceiptSignerNotBound)

	_, err = svc.ReceiptSignerKey(t.Context(), "operator-missing", &operatorv1.EventReceipt{SignerKeyId: pqcrypto.KeyID(pubKey)})
	assert.ErrorIs(t, err, constants.ErrReceiptSignerNotBound)
}

func TestReceiptSignerKey_OutboundOperatorRejectsSignerOutsideBinding(t *testing.T) {
	svc := setupSignerStore(t)
	bound := generateTestPublicKey(t)
	fresh := generateTestPublicKey(t)
	seedOperatorDocument(t, svc, "operator-bound", bound)

	_, err := svc.ReceiptSignerKey(t.Context(), "operator-bound", &operatorv1.EventReceipt{SignerKeyId: pqcrypto.KeyID(fresh)})
	assert.ErrorIs(t, err, constants.ErrReceiptSignerNotBound)
}

// TestRelayEventReceipt_BoundOperatorKeyAcceptedUnboundKeyRejected relays two
// receipts through the real SignerStoreService: one signed by the key bound to
// the publishing Operator, and one signed by a fresh key the Operator never
// bound. Only the bound receipt is recorded.
func TestRelayEventReceipt_BoundOperatorKeyAcceptedUnboundKeyRejected(t *testing.T) {
	svc := setupSignerStore(t)
	boundPriv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	boundPub := boundPriv.PublicKey()
	freshPriv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	freshPub := freshPriv.PublicKey()
	boundKeyID := pqcrypto.KeyID(boundPub)
	freshKeyID := pqcrypto.KeyID(freshPub)
	seedOperatorDocument(t, svc, "op-001", boundPub)

	broker := NewGatewayWebSocketHandler(testutil.NewTestLogger())
	recorder := &stubReceiptRecorder{}
	broker.SetReceiptRelayDeps(svc, recorder)
	handler := newOperatorSessionHandler(broker, "op-001")
	channel := pubsub.ReceiptsChannel("op-001", "sess-001")

	publish := func(wire []byte) {
		handler.handleAction(&pubsubv1.PubSubMessage{
			Action:  constants.PubSubActionPublish,
			Channel: channel,
			Data:    wire,
		})
	}

	boundWire, _ := buildSignedReceiptEnvelope(t, boundPriv, boundKeyID, "op-001", "sess-001",
		string(constants.ActionTypeFileEdit), "/tmp/bound.txt", "user-001", "spiffe://ztd.local/app/app-001", "tx-bound")
	publish(boundWire)
	require.Len(t, recorder.recorded(), 1, "receipt signed by the bound key must be recorded")

	freshWire, _ := buildSignedReceiptEnvelope(t, freshPriv, freshKeyID, "op-001", "sess-001",
		string(constants.ActionTypeFileEdit), "/tmp/fresh.txt", "user-001", "spiffe://ztd.local/app/app-001", "tx-fresh")
	publish(freshWire)
	assert.Len(t, recorder.recorded(), 1, "receipt signed by an unbound key must be rejected")
}

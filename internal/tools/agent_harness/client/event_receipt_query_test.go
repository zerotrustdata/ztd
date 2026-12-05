// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/tools/agent_harness/config"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestGetEventReceiptQueriesCanonicalReceiptByTransactionID(t *testing.T) {
	expected := &operatorv1.EventReceipt{
		TransactionId: "transaction/1", TransactionHash: "hash-1", SignerKeyId: "signer-1", Signature: "signature-1",
		FinalPersistenceAttestation: &operatorv1.ReceiptPersistenceAttestation{TransactionId: "transaction/1", AuditRecordId: "transaction/1", SignerKeyId: "signer-1", Signature: "persistence-signature-1"},
	}
	body, err := protojson.Marshal(expected)
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, constants.APIPaths.AuditEventReceipts, r.URL.Path)
		assert.Equal(t, "transaction/1", r.URL.Query().Get("tx_id"))
		w.Header().Set("Content-Type", "application/json")
		_, writeErr := w.Write(body)
		assert.NoError(t, writeErr)
	}))
	defer server.Close()
	client, err := New(config.Config{MTLSBaseURL: server.URL})
	require.NoError(t, err)

	receipt, raw, err := client.GetEventReceipt(context.Background(), "transaction/1")

	require.NoError(t, err)
	assert.Equal(t, body, raw)
	assert.Equal(t, expected.GetTransactionId(), receipt.GetTransactionId())
	assert.Equal(t, expected.GetFinalPersistenceAttestation().GetSignature(), receipt.GetFinalPersistenceAttestation().GetSignature())
}

func TestGetEventReceiptFailsClosedOnMalformedCanonicalReceipt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, writeErr := w.Write([]byte(`{"unknown_field":true}`))
		assert.NoError(t, writeErr)
	}))
	defer server.Close()
	client, err := New(config.Config{MTLSBaseURL: server.URL})
	require.NoError(t, err)

	receipt, _, err := client.GetEventReceipt(context.Background(), "transaction-1")

	require.Error(t, err)
	assert.Nil(t, receipt)
}

func TestGetEventReceiptReturnsNilForMissingTransaction(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	client, err := New(config.Config{MTLSBaseURL: server.URL})
	require.NoError(t, err)

	receipt, _, err := client.GetEventReceipt(context.Background(), "missing-transaction")

	require.NoError(t, err)
	assert.Nil(t, receipt)
}

func TestGetPlatformEnrollmentReceiptsDecodesCanonicalReceipts(t *testing.T) {
	expected := &operatorv1.EventReceipt{
		TransactionId: "tx-create", TransactionHash: "hash-create", ActionType: string(constants.ActionTypePlatformEnrollmentCreate),
		SignerKeyId: "signer-1", Signature: "sig-1",
	}
	rawReceipt, err := protojson.Marshal(expected)
	require.NoError(t, err)
	body, err := json.Marshal(models.PlatformEnrollmentReceiptsResponse{
		RequestID: "req-1",
		Receipts:  []json.RawMessage{rawReceipt},
	})
	require.NoError(t, err)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, constants.APIPaths.AuthPlatformEnrollmentReceipts, r.URL.Path)
		assert.Equal(t, "req-1", r.URL.Query().Get("request_id"))
		_, writeErr := w.Write(body)
		assert.NoError(t, writeErr)
	}))
	defer server.Close()
	client, err := New(config.Config{MTLSBaseURL: server.URL})
	require.NoError(t, err)

	receipts, err := client.GetPlatformEnrollmentReceipts(context.Background(), "req-1")
	require.NoError(t, err)
	require.Len(t, receipts, 1)
	assert.Equal(t, "tx-create", receipts[0].GetTransactionId())
}

func TestGetTrustedSignerPublicKeyValidatesGatewayResponse(t *testing.T) {
	priv, err := pqcrypto.GenerateKey()
	require.NoError(t, err)
	publicKeyHex := pqcrypto.EncodePublicKeyHex(priv.PublicKey())
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr error
		wantKey string
	}{
		{name: "enabled signer", status: http.StatusOK, body: `{"id":"signer-1","public_key_hex":"` + publicKeyHex + `","enabled":true}`, wantKey: publicKeyHex},
		{name: "missing signer", status: http.StatusNotFound, wantErr: constants.ErrTrustedSignerKeyNotFound},
		{name: "gateway failure", status: http.StatusInternalServerError, body: `{"error":"failed"}`},
		{name: "malformed response", status: http.StatusOK, body: `{`},
		{name: "disabled signer", status: http.StatusOK, body: `{"id":"signer-1","public_key_hex":"` + publicKeyHex + `","enabled":false}`, wantErr: constants.ErrTrustedSignerKeyNotFound},
		{name: "malformed public key", status: http.StatusOK, body: `{"id":"signer-1","public_key_hex":"zz","enabled":true}`},
		{name: "wrong public key size", status: http.StatusOK, body: `{"id":"signer-1","public_key_hex":"ab","enabled":true}`, wantErr: constants.ErrTrustedSignerKeyNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, constants.APIPaths.GovernanceSignersByID+"signer-1", r.URL.Path)
				w.WriteHeader(tt.status)
				_, err := w.Write([]byte(tt.body))
				assert.NoError(t, err)
			}))
			t.Cleanup(server.Close)
			client, err := New(config.Config{MTLSBaseURL: server.URL})
			require.NoError(t, err)

			key, err := client.GetTrustedSignerPublicKey(context.Background(), "signer-1")

			if tt.wantKey != "" {
				require.NoError(t, err)
				assert.Equal(t, tt.wantKey, pqcrypto.EncodePublicKeyHex(key))
				return
			}
			require.Error(t, err)
			assert.Nil(t, key)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			}
		})
	}
}

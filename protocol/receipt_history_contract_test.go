// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package protocol_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"

	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// The ordinary vector tests verify signatures, but regenerating both the
// schema and vectors can hide a break in already-sealed evidence. These pins
// identify the original signed examples; a naming cleanup must still verify
// those examples rather than replace them with newly signed evidence.
func TestReceiptHistoryKeepsOriginalSignedVectors(t *testing.T) {
	for _, tc := range []struct {
		name            string
		body            []byte
		signatureSHA256 string
	}{
		{"receipt", eventReceiptCanonicalizationVectorJSON, "f66c67b164c8d09bacbed4b28abb8bfef6cdba65e884d26195cc28d1a7561e32"},
		{"staged receipt", eventReceiptStageEvidenceCanonicalizationVectorJSON, "880509ece8a1f8de5c9842f6e8786fd0b940592e31d17b15baf394b31180165e"},
		{"persistence", receiptPersistenceCanonicalizationVectorJSON, "75b6d898860970339468b890972683cdbafd15d08c1216f161730163cb0476f6"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var vector struct {
				Receipt struct {
					Signature string `json:"signature"`
				} `json:"receipt"`
				Attestation struct {
					Signature string `json:"signature"`
				} `json:"attestation"`
			}
			require.NoError(t, json.Unmarshal(tc.body, &vector))
			sig := vector.Receipt.Signature
			if sig == "" {
				sig = vector.Attestation.Signature
			}
			sum := sha256.Sum256([]byte(sig))
			require.Equal(t, tc.signatureSHA256, hex.EncodeToString(sum[:]))
		})
	}
}

func TestReceiptHistoryKeepsWireFieldNumbersAndNames(t *testing.T) {
	for _, tc := range []struct {
		message protoreflect.MessageDescriptor
		name    protoreflect.Name
		number  protoreflect.FieldNumber
	}{
		{(&operatorv1.EventReceipt{}).ProtoReflect().Descriptor(), "l2_status", 11},
		{(&operatorv1.EventReceipt{}).ProtoReflect().Descriptor(), "l3_status", 12},
		{(&operatorv1.EventReceipt{}).ProtoReflect().Descriptor(), "deterministic_stage_evidence", 13},
		{(&operatorv1.EventReceipt{}).ProtoReflect().Descriptor(), "final_persistence_attestation", 14},
		{(&operatorv1.EventReceipt{}).ProtoReflect().Descriptor(), "failure_code", 15},
		{(&operatorv1.EventReceipt{}).ProtoReflect().Descriptor(), "event_type", 16},
		{(&operatorv1.EventReceipt{}).ProtoReflect().Descriptor(), "action_type", 17},
		{(&operatorv1.EventReceipt{}).ProtoReflect().Descriptor(), "rejection_code", 18},
		{(&operatorv1.DeterministicStageEvidence{}).ProtoReflect().Descriptor(), "receipt_signature_digest", 21},
		{(&operatorv1.ReceiptPersistenceAttestation{}).ProtoReflect().Descriptor(), "receipt_signature_digest", 2},
		{(&evalv1.GovernedActionBinding{}).ProtoReflect().Descriptor(), "receipt_ref", 6},
		{(&evalv1.ModelInferenceRecord{}).ProtoReflect().Descriptor(), "governed_receipt_ref", 30},
		{(&evalv1.PublicGovernedActionActivityRecord{}).ProtoReflect().Descriptor(), "receipt_status", 3},
	} {
		t.Run(string(tc.message.FullName())+"/"+string(tc.name), func(t *testing.T) {
			field := tc.message.Fields().ByName(tc.name)
			require.NotNil(t, field, "sealed evidence uses this field name")
			require.Equal(t, tc.number, field.Number())
		})
	}
}

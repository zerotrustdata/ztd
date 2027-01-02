// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package models

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

func TestValidateInferenceEscalation(t *testing.T) {
	t.Parallel()

	p := 0.84
	valid := &operatorv1.InferenceEscalationContext{
		FromRole:             operatorv1.ModelRole_MODEL_ROLE_ASSISTANT,
		ToRole:               operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
		Reason:               operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_SYSTEM_ONE_CONTROLLER,
		Turn:                 1,
		Probability:          &p,
		TriggerTransactionId: "tx-esc-1",
	}
	require.NoError(t, ValidateInferenceEscalation(operatorv1.ModelRole_MODEL_ROLE_PRIMARY, nil))
	require.NoError(t, ValidateInferenceEscalation(operatorv1.ModelRole_MODEL_ROLE_PRIMARY, valid))

	nanProb := math.NaN()
	overProb := 1.05
	cases := []struct {
		name   string
		target operatorv1.ModelRole
		esc    *operatorv1.InferenceEscalationContext
	}{
		{
			name:   "same_role",
			target: operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
			esc: &operatorv1.InferenceEscalationContext{
				FromRole: operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
				ToRole:   operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
				Reason:   operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_ASSISTANT_DEFERRED,
				Turn:     1,
			},
		},
		{
			name:   "target_mismatch",
			target: operatorv1.ModelRole_MODEL_ROLE_ASSISTANT,
			esc:    valid,
		},
		{
			name:   "unspecified_reason",
			target: operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
			esc: &operatorv1.InferenceEscalationContext{
				FromRole: operatorv1.ModelRole_MODEL_ROLE_ASSISTANT,
				ToRole:   operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
				Turn:     1,
			},
		},
		{
			name:   "zero_turn",
			target: operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
			esc: &operatorv1.InferenceEscalationContext{
				FromRole: operatorv1.ModelRole_MODEL_ROLE_ASSISTANT,
				ToRole:   operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
				Reason:   operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_GOVERNANCE_REJECTION,
				Turn:     0,
			},
		},
		{
			name:   "nan_probability",
			target: operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
			esc: &operatorv1.InferenceEscalationContext{
				FromRole:    operatorv1.ModelRole_MODEL_ROLE_ASSISTANT,
				ToRole:      operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
				Reason:      operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_SYSTEM_ONE_CONTROLLER,
				Turn:        1,
				Probability: &nanProb,
			},
		},
		{
			name:   "probability_above_one",
			target: operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
			esc: &operatorv1.InferenceEscalationContext{
				FromRole:    operatorv1.ModelRole_MODEL_ROLE_ASSISTANT,
				ToRole:      operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
				Reason:      operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_SYSTEM_ONE_CONTROLLER,
				Turn:        1,
				Probability: &overProb,
			},
		},
		{
			name:   "trigger_tx_with_newline",
			target: operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
			esc: &operatorv1.InferenceEscalationContext{
				FromRole:             operatorv1.ModelRole_MODEL_ROLE_ASSISTANT,
				ToRole:               operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
				Reason:               operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_GOVERNANCE_REJECTION,
				Turn:                 1,
				TriggerTransactionId: "tx-1\nbad",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateInferenceEscalation(tc.target, tc.esc)
			require.ErrorIs(t, err, constants.ErrInferenceEscalationInvalid)
		})
	}

	payload := FromProtoInferenceRequested(&operatorv1.InferenceRequested{
		Role:       operatorv1.ModelRole_MODEL_ROLE_PRIMARY,
		Escalation: valid,
	})
	require.NotNil(t, payload.Escalation)
	assert.Equal(t, operatorv1.InferenceEscalationReason_INFERENCE_ESCALATION_REASON_SYSTEM_ONE_CONTROLLER, payload.Escalation.GetReason())
	assert.Equal(t, "tx-esc-1", payload.Escalation.GetTriggerTransactionId())
}

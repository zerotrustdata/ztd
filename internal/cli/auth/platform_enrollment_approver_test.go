// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package auth_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/cmd/cmdtest"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

func ownerApproverPending(t *testing.T, requests ...models.PlatformEnrollmentPendingRequest) []byte {
	t.Helper()
	body, err := json.Marshal(models.PlatformEnrollmentPendingResponse{Requests: requests})
	require.NoError(t, err)
	return body
}

func ownerApproverTarget() models.PlatformEnrollmentDecisionTarget {
	return models.PlatformEnrollmentDecisionTarget{
		RequestID:    "req-eval",
		Fingerprints: models.PlatformEnrollmentCSRFingerprints{App: "sha256:app"},
	}
}

func TestOwnerAppEnrollmentApprover_ApprovesMatchingRequest(t *testing.T) {
	target := ownerApproverTarget()
	decision, err := json.Marshal(models.PlatformEnrollmentBatchDecisionResponse{
		ReceiptID: "receipt-1",
		Requests:  []models.PlatformEnrollmentDecisionResponse{{RequestID: target.RequestID, State: models.PlatformEnrollmentStateApproved}},
	})
	require.NoError(t, err)
	client := &cmdtest.MockAPIClient{
		GetResp: ownerApproverPending(t, models.PlatformEnrollmentPendingRequest{
			RequestID:     target.RequestID,
			ComponentKind: models.PlatformComponentApplication,
			Fingerprints:  target.Fingerprints,
		}),
		PostResp: decision,
	}

	require.NoError(t, auth.OwnerAppEnrollmentApprover(client, "note")(context.Background(), target))

	require.Len(t, client.PostCalls, 1)
	assert.Equal(t, constants.APIPaths.AuthPlatformEnrollmentBatchDecision, client.PostCalls[0].Path)
	posted, ok := client.PostCalls[0].Body.(models.PlatformEnrollmentBatchDecisionRequest)
	require.True(t, ok)
	assert.Equal(t, models.PlatformEnrollmentDecisionApprove, posted.Decision)
	assert.Equal(t, []models.PlatformEnrollmentDecisionTarget{target}, posted.Requests)
	assert.Equal(t, "note", posted.Reason)
}

func TestOwnerAppEnrollmentApprover_RejectsFingerprintMismatch(t *testing.T) {
	target := ownerApproverTarget()
	client := &cmdtest.MockAPIClient{GetResp: ownerApproverPending(t, models.PlatformEnrollmentPendingRequest{
		RequestID:     target.RequestID,
		ComponentKind: models.PlatformComponentApplication,
		Fingerprints:  models.PlatformEnrollmentCSRFingerprints{App: "sha256:other"},
	})}

	err := auth.OwnerAppEnrollmentApprover(client, "")(context.Background(), target)

	require.ErrorIs(t, err, constants.ErrPlatformEnrollmentCSRMismatch)
	assert.Empty(t, client.PostCalls)
}

func TestOwnerAppEnrollmentApprover_RejectsSigningFingerprintMismatch(t *testing.T) {
	target := ownerApproverTarget()
	target.Fingerprints.SigningKey = "expected-signing-key"
	client := &cmdtest.MockAPIClient{GetResp: ownerApproverPending(t, models.PlatformEnrollmentPendingRequest{
		RequestID: target.RequestID, ComponentKind: models.PlatformComponentApplication,
		Fingerprints: models.PlatformEnrollmentCSRFingerprints{App: target.Fingerprints.App, SigningKey: "substituted-signing-key"},
	})}
	require.ErrorIs(t, auth.OwnerAppEnrollmentApprover(client, "")(t.Context(), target), constants.ErrPlatformEnrollmentCSRMismatch)
	require.Empty(t, client.PostCalls)
}

func TestOwnerAppEnrollmentApprover_RejectsNonApplicationRequest(t *testing.T) {
	target := ownerApproverTarget()
	client := &cmdtest.MockAPIClient{GetResp: ownerApproverPending(t, models.PlatformEnrollmentPendingRequest{
		RequestID:     target.RequestID,
		ComponentKind: models.PlatformComponentOperator,
		Fingerprints:  target.Fingerprints,
	})}

	err := auth.OwnerAppEnrollmentApprover(client, "")(context.Background(), target)

	require.ErrorIs(t, err, constants.ErrPlatformEnrollmentCSRMismatch)
	assert.Empty(t, client.PostCalls)
}

func TestOwnerAppEnrollmentApprover_LeavesDecidedRequestAlone(t *testing.T) {
	client := &cmdtest.MockAPIClient{GetResp: ownerApproverPending(t)}

	require.NoError(t, auth.OwnerAppEnrollmentApprover(client, "")(context.Background(), ownerApproverTarget()))
	assert.Empty(t, client.PostCalls)
}

func ownerOperatorApproverTarget() models.PlatformEnrollmentDecisionTarget {
	return models.PlatformEnrollmentDecisionTarget{
		RequestID: "req-op-1",
		Fingerprints: models.PlatformEnrollmentCSRFingerprints{
			Operator:   "sha256:op",
			AuditorKey: "sha256:auditor",
		},
	}
}

type routeDecisionClient struct {
	get  func(string) ([]byte, error)
	post func(string, interface{}) ([]byte, error)
}

func (r routeDecisionClient) Get(path string) ([]byte, error) { return r.get(path) }
func (r routeDecisionClient) Post(path string, body interface{}) ([]byte, error) {
	if r.post == nil {
		return nil, nil
	}
	return r.post(path, body)
}

func TestOwnerOperatorEnrollmentApprover(t *testing.T) {
	t.Run("approves matching operator request and prints notice", func(t *testing.T) {
		target := ownerOperatorApproverTarget()
		decision, err := json.Marshal(models.PlatformEnrollmentBatchDecisionResponse{
			ReceiptID: "receipt-op-1",
			Requests:  []models.PlatformEnrollmentDecisionResponse{{RequestID: target.RequestID, State: models.PlatformEnrollmentStateApproved}},
		})
		require.NoError(t, err)
		client := &cmdtest.MockAPIClient{
			GetResp: ownerApproverPending(t, models.PlatformEnrollmentPendingRequest{
				RequestID:     target.RequestID,
				ComponentKind: models.PlatformComponentOperator,
				Fingerprints:  target.Fingerprints,
			}),
			PostResp: decision,
		}
		var out bytes.Buffer
		require.NoError(t, auth.OwnerOperatorEnrollmentApprover(client, &out, "eval deploy")(t.Context(), target))
		require.Len(t, client.PostCalls, 1)
		assert.Equal(t, constants.APIPaths.AuthPlatformEnrollmentBatchDecision, client.PostCalls[0].Path)
		assert.Contains(t, out.String(), target.RequestID)
	})

	t.Run("rejects missing worker CSR fingerprints before querying", func(t *testing.T) {
		target := ownerOperatorApproverTarget()
		target.Fingerprints.AuditorKey = ""
		client := &cmdtest.MockAPIClient{}
		err := auth.OwnerOperatorEnrollmentApprover(client, nil, "eval deploy")(t.Context(), target)
		require.ErrorIs(t, err, constants.ErrPlatformEnrollmentCSRMismatch)
		assert.Empty(t, client.GetCalls)
		assert.Empty(t, client.PostCalls)
	})

	t.Run("rejects CSR fingerprint mismatch on pending request", func(t *testing.T) {
		target := ownerOperatorApproverTarget()
		client := &cmdtest.MockAPIClient{
			GetResp: ownerApproverPending(t, models.PlatformEnrollmentPendingRequest{
				RequestID:     target.RequestID,
				ComponentKind: models.PlatformComponentOperator,
				Fingerprints:  models.PlatformEnrollmentCSRFingerprints{Operator: target.Fingerprints.Operator, AuditorKey: "sha256:other"},
			}),
		}
		err := auth.OwnerOperatorEnrollmentApprover(client, nil, "eval deploy")(t.Context(), target)
		require.ErrorIs(t, err, constants.ErrPlatformEnrollmentCSRMismatch)
		assert.Empty(t, client.PostCalls)
	})

	t.Run("rejects non-operator component request", func(t *testing.T) {
		target := ownerOperatorApproverTarget()
		client := &cmdtest.MockAPIClient{
			GetResp: ownerApproverPending(t, models.PlatformEnrollmentPendingRequest{
				RequestID:     target.RequestID,
				ComponentKind: models.PlatformComponentApplication,
				Fingerprints:  target.Fingerprints,
			}),
		}
		err := auth.OwnerOperatorEnrollmentApprover(client, nil, "eval deploy")(t.Context(), target)
		require.ErrorIs(t, err, constants.ErrPlatformEnrollmentCSRMismatch)
		assert.Empty(t, client.PostCalls)
	})

	t.Run("prints L3 approval instructions and returns nil under ratify or notary", func(t *testing.T) {
		target := ownerOperatorApproverTarget()
		susp, err := json.Marshal(models.PlatformEnrollmentL3SuspensionResponse{
			Status:      models.PlatformEnrollmentStatusL3Required,
			TxHash:      "tx-l3-1",
			ApprovalURL: "https://localhost:8443/console/approvals/tx-l3-1",
			Posture:     constants.PostureRatify,
			ExpiresAt:   time.Now().Add(5 * time.Minute),
		})
		require.NoError(t, err)
		client := &cmdtest.MockAPIClient{
			GetResp: ownerApproverPending(t, models.PlatformEnrollmentPendingRequest{
				RequestID:     target.RequestID,
				ComponentKind: models.PlatformComponentOperator,
				Fingerprints:  target.Fingerprints,
			}),
			PostResp: susp,
		}
		var out bytes.Buffer
		require.NoError(t, auth.OwnerOperatorEnrollmentApprover(client, &out, "eval deploy")(t.Context(), target))
		assert.Contains(t, out.String(), target.RequestID)
		assert.Contains(t, out.String(), "tx-l3-1")
		assert.Contains(t, out.String(), "https://localhost:8443/console/approvals/tx-l3-1")
	})

	t.Run("accepts already completed request absent from pending", func(t *testing.T) {
		target := ownerOperatorApproverTarget()
		enrolledBody, err := json.Marshal(models.PlatformEnrollmentEnrolledResponse{
			Enrollments: []models.PlatformEnrollmentEnrolledRequest{{
				RequestID: target.RequestID,
				State:     models.PlatformEnrollmentStateCompleted,
			}},
		})
		require.NoError(t, err)
		posted := 0
		client := routeDecisionClient{
			get: func(path string) ([]byte, error) {
				if path == constants.APIPaths.AuthPlatformEnrollmentPending {
					return ownerApproverPending(t), nil
				}
				return enrolledBody, nil
			},
			post: func(string, interface{}) ([]byte, error) {
				posted++
				return nil, nil
			},
		}
		require.NoError(t, auth.OwnerOperatorEnrollmentApprover(client, nil, "eval deploy")(t.Context(), target))
		assert.Zero(t, posted)
	})

	t.Run("fails closed when request is missing from both pending and enrolled", func(t *testing.T) {
		target := ownerOperatorApproverTarget()
		enrolledBody, err := json.Marshal(models.PlatformEnrollmentEnrolledResponse{})
		require.NoError(t, err)
		client := routeDecisionClient{
			get: func(path string) ([]byte, error) {
				if path == constants.APIPaths.AuthPlatformEnrollmentPending {
					return ownerApproverPending(t), nil
				}
				return enrolledBody, nil
			},
		}
		err = auth.OwnerOperatorEnrollmentApprover(client, nil, "eval deploy")(t.Context(), target)
		require.ErrorIs(t, err, constants.ErrPlatformEnrollmentRequestNotFound)
	})
}

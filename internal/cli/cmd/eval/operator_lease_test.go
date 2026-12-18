// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

type fakeEvalLeaseClient struct {
	mu           sync.Mutex
	acquireCalls int
	releaseCalls int
	acquireFn    func(call int, req models.EvalOperatorLeaseRequest) (*models.EvalOperatorLeaseResponse, error)
	releaseErr   error
}

func (f *fakeEvalLeaseClient) AcquireEvalOperatorLease(_ context.Context, req models.EvalOperatorLeaseRequest) (*models.EvalOperatorLeaseResponse, error) {
	f.mu.Lock()
	f.acquireCalls++
	call := f.acquireCalls
	fn := f.acquireFn
	f.mu.Unlock()
	if fn != nil {
		return fn(call, req)
	}
	return &models.EvalOperatorLeaseResponse{
		RunID:     req.RunID,
		ExpiresAt: time.Now().UTC().Add(time.Minute),
	}, nil
}

func (f *fakeEvalLeaseClient) ReleaseEvalOperatorLease(_ context.Context, _ string) error {
	f.mu.Lock()
	f.releaseCalls++
	err := f.releaseErr
	f.mu.Unlock()
	return err
}

func TestBuildEvalOperatorLeaseRequest_JudgeOmittedUnlessSeparate(t *testing.T) {
	t.Parallel()

	sharedTopology := evaluation.CampaignOperatorTopology{
		Fleet: []evaluation.CampaignDataOperator{
			{CampaignOperatorRuntime: evaluation.CampaignOperatorRuntime{OperatorID: "op-data-1"}},
			{CampaignOperatorRuntime: evaluation.CampaignOperatorRuntime{OperatorID: ""}},
			{CampaignOperatorRuntime: evaluation.CampaignOperatorRuntime{OperatorID: "op-data-2"}},
		},
		Inference: evaluation.CampaignOperatorRuntime{OperatorID: "op-inf"},
	}
	req := buildEvalOperatorLeaseRequest("run-shared", sharedTopology, evaluation.RunGovernance{}, nil)
	assert.Equal(t, []string{"op-data-1", "op-data-2"}, req.DataOperatorIDs)
	assert.Equal(t, "op-inf", req.InferenceOperatorID)
	assert.Empty(t, req.JudgeOperatorID, "shared inference must not duplicate judge role")

	separateTopology := sharedTopology
	separateTopology.JudgeInference = evaluation.CampaignOperatorRuntime{OperatorID: "op-judge", OperatorSessionID: "sess-judge"}
	reqSep := buildEvalOperatorLeaseRequest("run-sep", separateTopology, evaluation.RunGovernance{}, nil)
	assert.Equal(t, "op-judge", reqSep.JudgeOperatorID)
}

func TestHoldEvalOperatorLease_RenewalLossAndIdempotentRelease(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t)

	t.Run("initial acquire failure returns error and releases nothing", func(t *testing.T) {
		fc := &fakeEvalLeaseClient{
			acquireFn: func(int, models.EvalOperatorLeaseRequest) (*models.EvalOperatorLeaseResponse, error) {
				return nil, constants.ErrEvalOperatorLedgerConflict
			},
		}
		release, err := holdEvalOperatorLeaseWithInterval(ctx, fc, models.EvalOperatorLeaseRequest{
			RunID:           "run-fail",
			DataOperatorIDs: []string{"op-1"},
		}, 10*time.Millisecond, time.Second, time.Now, nil)
		require.ErrorIs(t, err, constants.ErrEvalOperatorLedgerConflict)
		assert.Nil(t, release)
		assert.Equal(t, 0, fc.releaseCalls)
	})

	t.Run("conflict during renewal invokes onLeaseLost and release is idempotent", func(t *testing.T) {
		var lostErr atomic.Value
		lostCh := make(chan struct{}, 1)
		fc := &fakeEvalLeaseClient{
			acquireFn: func(call int, req models.EvalOperatorLeaseRequest) (*models.EvalOperatorLeaseResponse, error) {
				if call == 1 {
					return &models.EvalOperatorLeaseResponse{
						RunID:     req.RunID,
						ExpiresAt: time.Now().UTC().Add(time.Minute),
					}, nil
				}
				return nil, constants.ErrEvalOperatorLedgerConflict
			},
		}
		release, err := holdEvalOperatorLeaseWithInterval(ctx, fc, models.EvalOperatorLeaseRequest{
			RunID:           "run-lost",
			DataOperatorIDs: []string{"op-1"},
		}, 10*time.Millisecond, time.Second, time.Now, func(err error) {
			lostErr.Store(err)
			select {
			case lostCh <- struct{}{}:
			default:
			}
		})
		require.NoError(t, err)
		select {
		case <-lostCh:
		case <-time.After(2 * time.Second):
			t.Fatal("expected onLeaseLost callback on renewal conflict")
		}
		got, _ := lostErr.Load().(error)
		require.ErrorIs(t, got, constants.ErrEvalOperatorLedgerConflict)

		release()
		release()
		assert.Equal(t, 1, fc.releaseCalls)
	})
}

func TestIsMissingRecord_DoesNotMaskVaultFailures(t *testing.T) {
	t.Parallel()

	assert.True(t, isMissingRecord(constants.ErrNotFound))
	assert.True(t, isMissingRecord(os.ErrNotExist))
	assert.False(t, isMissingRecord(fmt.Errorf("%w: %w", constants.ErrVaultLocked, os.ErrNotExist)))
	assert.False(t, isMissingRecord(fmt.Errorf("%w: %w", constants.ErrVaultKeyReadFailed, os.ErrNotExist)))
	assert.False(t, isMissingRecord(fmt.Errorf("%w: %w", constants.ErrEvaluationEvidenceVaultRequired, constants.ErrNotFound)))
}

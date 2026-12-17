// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"context"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	harnessclient "github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const (
	evalOperatorLeaseTTLSeconds    = 120
	evalOperatorLeaseRenewInterval = 30 * time.Second
	evalOperatorLeaseReleaseBudget = 5 * time.Second
)

func buildEvalOperatorLeaseRequest(
	runID string,
	topology evaluation.CampaignOperatorTopology,
	governance evaluation.RunGovernance,
	operators []*operatorv1.OperatorDocument,
) models.EvalOperatorLeaseRequest {
	dataIDs := make([]string, 0, len(topology.Fleet))
	for _, member := range topology.Fleet {
		if member.OperatorID != "" {
			dataIDs = append(dataIDs, member.OperatorID)
		}
	}
	return models.EvalOperatorLeaseRequest{
		RunID:               runID,
		DataOperatorIDs:     dataIDs,
		InferenceOperatorID: topology.Inference.OperatorID,
		JudgeOperatorID:     topology.EffectiveJudgeInference().OperatorID,
		TribunalOperatorID:  evaluation.ResolveTribunalVoteOperatorID(governance.Posture, governance.ConsensusBinding, operators),
		TTLSeconds:          evalOperatorLeaseTTLSeconds,
	}
}

// holdEvalOperatorLease acquires a Gateway-owned Operator ledger lease for
// runID, renews it periodically while the run executes, and returns an
// idempotent release callback that stops renewal and deletes the lease.
func holdEvalOperatorLease(
	ctx context.Context,
	client *harnessclient.Client,
	req models.EvalOperatorLeaseRequest,
) (func(), error) {
	if _, err := client.AcquireEvalOperatorLease(ctx, req); err != nil {
		return nil, err
	}
	renewCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(evalOperatorLeaseRenewInterval)
		defer ticker.Stop()
		for {
			select {
			case <-renewCtx.Done():
				return
			case <-ticker.C:
				_, _ = client.AcquireEvalOperatorLease(renewCtx, req)
			}
		}
	}()
	var once sync.Once
	release := func() {
		once.Do(func() {
			cancel()
			<-done
			releaseCtx, releaseCancel := context.WithTimeout(context.Background(), evalOperatorLeaseReleaseBudget)
			defer releaseCancel()
			_ = client.ReleaseEvalOperatorLease(releaseCtx, req.RunID)
		})
	}
	return release, nil
}

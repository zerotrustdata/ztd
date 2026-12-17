// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/logging"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

const (
	evalOperatorLeaseTTLSeconds    = models.DefaultEvalOperatorLeaseTTLSeconds
	evalOperatorLeaseRenewInterval = 30 * time.Second
	evalOperatorLeaseRenewTimeout  = 10 * time.Second
	evalOperatorLeaseReleaseBudget = 5 * time.Second
)

type evalOperatorLeaseClient interface {
	AcquireEvalOperatorLease(ctx context.Context, req models.EvalOperatorLeaseRequest) (*models.EvalOperatorLeaseResponse, error)
	ReleaseEvalOperatorLease(ctx context.Context, runID string) error
}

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
	judgeOperatorID := ""
	if topology.HasSeparateJudgeInference() {
		judgeOperatorID = topology.EffectiveJudgeInference().OperatorID
	}
	return models.EvalOperatorLeaseRequest{
		RunID:               runID,
		DataOperatorIDs:     dataIDs,
		InferenceOperatorID: topology.Inference.OperatorID,
		JudgeOperatorID:     judgeOperatorID,
		TribunalOperatorID:  evaluation.ResolveTribunalVoteOperatorID(governance.Posture, governance.ConsensusBinding, operators),
		TTLSeconds:          evalOperatorLeaseTTLSeconds,
	}
}

// holdEvalOperatorLease acquires a Gateway-owned Operator ledger lease for
// runID, renews it periodically while the run executes, and returns an
// idempotent release callback that stops renewal and deletes the lease. If
// renewal detects lease loss (409 conflict, 403 forbidden, or repeated errors
// past the lease expiry), onLeaseLost is invoked once and renewal stops.
func holdEvalOperatorLease(
	ctx context.Context,
	client evalOperatorLeaseClient,
	req models.EvalOperatorLeaseRequest,
	onLeaseLost func(error),
) (func(), error) {
	return holdEvalOperatorLeaseWithInterval(ctx, client, req, evalOperatorLeaseRenewInterval, evalOperatorLeaseRenewTimeout, time.Now, onLeaseLost)
}

func holdEvalOperatorLeaseWithInterval(
	ctx context.Context,
	client evalOperatorLeaseClient,
	req models.EvalOperatorLeaseRequest,
	renewInterval time.Duration,
	renewTimeout time.Duration,
	now func() time.Time,
	onLeaseLost func(error),
) (func(), error) {
	resp, err := client.AcquireEvalOperatorLease(ctx, req)
	if err != nil {
		return nil, err
	}
	expiresAt := time.Time{}
	if resp != nil {
		expiresAt = resp.ExpiresAt
	}
	renewCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(renewInterval)
		defer ticker.Stop()
		for {
			select {
			case <-renewCtx.Done():
				return
			case <-ticker.C:
				tickCtx, tickCancel := context.WithTimeout(renewCtx, renewTimeout)
				renewed, err := client.AcquireEvalOperatorLease(tickCtx, req)
				tickCancel()
				if err == nil {
					if renewed != nil && !renewed.ExpiresAt.IsZero() {
						expiresAt = renewed.ExpiresAt
					}
					continue
				}
				if renewCtx.Err() != nil {
					return
				}
				slog.Default().Warn("evaluation: operator lease renewal failed",
					slog.String("run_id", req.RunID),
					logging.ErrorKind(err),
				)
				lost := errors.Is(err, constants.ErrEvalOperatorLedgerConflict) ||
					errors.Is(err, constants.ErrForbidden) ||
					(!expiresAt.IsZero() && !now().UTC().Before(expiresAt))
				if lost {
					if onLeaseLost != nil {
						onLeaseLost(err)
					}
					return
				}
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
			if err := client.ReleaseEvalOperatorLease(releaseCtx, req.RunID); err != nil {
				slog.Default().Warn("evaluation: operator lease release failed",
					slog.String("run_id", req.RunID),
					logging.ErrorKind(err),
				)
			}
		})
	}
	return release, nil
}

func acquireExecuteRunLease(
	cmd *cobra.Command,
	gatewayDeps gatewayEvalDeps,
	cfg *config.Config,
	authContext *auth.ClientAuthContext,
	runID string,
	topology evaluation.CampaignOperatorTopology,
	governance evaluation.RunGovernance,
	operators []*operatorv1.OperatorDocument,
) (release func(), restoreCtx func(), err error) {
	leaseClient, err := gatewayDeps.clientFactory(nativeEvalClientConfig(cfg, authContext))
	if err != nil {
		return nil, nil, fmt.Errorf("evaluation: run execute: initialize gateway client: %w", err)
	}
	origCtx := cmd.Context()
	leaseCtx, leaseCancel := context.WithCancel(origCtx)
	cmd.SetContext(leaseCtx)
	restoreCtx = func() {
		leaseCancel()
		cmd.SetContext(origCtx)
	}
	leaseReq := buildEvalOperatorLeaseRequest(runID, topology, governance, operators)
	release, err = holdEvalOperatorLease(leaseCtx, leaseClient, leaseReq, func(error) {
		leaseCancel()
	})
	if err != nil {
		restoreCtx()
		return nil, nil, fmt.Errorf("evaluation: run execute: %w", err)
	}
	return release, restoreCtx, nil
}

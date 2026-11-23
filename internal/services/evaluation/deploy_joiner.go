// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/conformance/oracle"
	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
	"github.com/zerotrustdata/ztd/internal/services/operatordeploy"
	harnessclient "github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// DeployEnrollmentTarget identifies one operator_deploy launch to match and
// optionally approve against its staged Gateway enrollment request.
type DeployEnrollmentTarget struct {
	DeploymentID string
	RequestID    string
	Fingerprints models.PlatformEnrollmentCSRFingerprints
}

// GatewayDeployJoinerConfig wires a Gateway SSE deployment watcher and session
// binder for RosterDeployJoiner.
type GatewayDeployJoinerConfig struct {
	HTTPClient        *http.Client
	BaseURL           string
	CLISessionID      string
	GatewayClient     *harnessclient.Client
	BoundSessions     func(ctx context.Context) ([]string, error)
	BindSessions      func(ctx context.Context, operatorSessionIDs []string) error
	ApproveEnrollment func(ctx context.Context, target models.PlatformEnrollmentDecisionTarget) error
	PendingNotice     func(deploymentID, requestID string)
}

// GatewayDeployJoiner watches operator_deploy launches over the CLI's SSE
// stream, resolves the newly enrolled Operator's runtime identity and anchor,
// and binds its OperatorSessionID to the CLI session so CommandLane and
// Sentinel can dispatch to it.
type GatewayDeployJoiner struct {
	events            *operatordeploy.DeploymentEvents
	stop              func()
	stopOnce          sync.Once
	gatewayClient     *harnessclient.Client
	boundSessions     func(ctx context.Context) ([]string, error)
	bindSessions      func(ctx context.Context, operatorSessionIDs []string) error
	approveEnrollment func(ctx context.Context, target models.PlatformEnrollmentDecisionTarget) error
	pendingNotice     func(deploymentID, requestID string)

	mu         sync.Mutex
	watches    map[string]*operatordeploy.DeploymentWatch
	requestIDs map[string]string
	bindMu     sync.Mutex
}

// NewGatewayDeployJoiner connects to the Gateway CLI SSE stream and returns a
// RosterDeployJoiner ready to watch operator_deploy launches.
func NewGatewayDeployJoiner(ctx context.Context, cfg GatewayDeployJoinerConfig) (*GatewayDeployJoiner, error) {
	if cfg.HTTPClient == nil || cfg.BaseURL == "" || cfg.CLISessionID == "" || cfg.GatewayClient == nil || cfg.BoundSessions == nil || cfg.BindSessions == nil {
		return nil, fmt.Errorf("evaluation: gateway deploy joiner: %w", constants.ErrMissingRequiredField)
	}
	events, stop, err := operatordeploy.ConnectDeploymentEvents(ctx, cfg.HTTPClient, cfg.BaseURL, cfg.CLISessionID)
	if err != nil {
		return nil, fmt.Errorf("evaluation: connect deployment events: %w", err)
	}
	return &GatewayDeployJoiner{
		events:            events,
		stop:              stop,
		gatewayClient:     cfg.GatewayClient,
		boundSessions:     cfg.BoundSessions,
		bindSessions:      cfg.BindSessions,
		approveEnrollment: cfg.ApproveEnrollment,
		pendingNotice:     cfg.PendingNotice,
		watches:           make(map[string]*operatordeploy.DeploymentWatch),
		requestIDs:        make(map[string]string),
	}, nil
}

// WatchDeployment registers deploymentID before dispatch so live SSE events
// are never missed.
func (j *GatewayDeployJoiner) WatchDeployment(_ context.Context, deploymentID string) error {
	if deploymentID == "" {
		return fmt.Errorf("evaluation: watch deployment: %w", constants.ErrMissingRequiredField)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.watches[deploymentID] = j.events.Watch(deploymentID)
	return nil
}

// forget releases deploymentID's watch after preserving any announced
// enrollment request ID.
func (j *GatewayDeployJoiner) forget(deploymentID string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if w := j.watches[deploymentID]; w != nil {
		if reqID := w.RequestID(); reqID != "" {
			if j.requestIDs == nil {
				j.requestIDs = make(map[string]string)
			}
			j.requestIDs[deploymentID] = reqID
		}
	}
	delete(j.watches, deploymentID)
	j.events.Unwatch(deploymentID)
}

// ApproveDeployment awaits the Gateway enrollment request announced for a
// watched deployment launched by this run, checks CSR fingerprints against
// target.Fingerprints, and delegates owner approval (or surfaces a pending
// request notice when no approver is configured).
func (j *GatewayDeployJoiner) ApproveDeployment(ctx context.Context, target DeployEnrollmentTarget) error {
	if target.DeploymentID == "" {
		return fmt.Errorf("evaluation: approve deployment: %w", constants.ErrMissingRequiredField)
	}
	j.mu.Lock()
	watch := j.watches[target.DeploymentID]
	j.mu.Unlock()
	if watch == nil {
		return fmt.Errorf("evaluation: deployment %s was not watched before dispatch: %w", target.DeploymentID, constants.ErrOperatorDeployFailed)
	}
	requestID, err := watch.AwaitStaged(ctx)
	if err != nil {
		j.forget(target.DeploymentID)
		return err
	}
	if target.RequestID != "" && target.RequestID != requestID {
		j.forget(target.DeploymentID)
		return fmt.Errorf("evaluation: deployment %s enrollment request mismatch (%q != %q): %w", target.DeploymentID, target.RequestID, requestID, constants.ErrOperatorDeployFailed)
	}
	if j.approveEnrollment != nil {
		if err := j.approveEnrollment(ctx, models.PlatformEnrollmentDecisionTarget{
			RequestID:    requestID,
			Fingerprints: target.Fingerprints,
		}); err != nil {
			j.forget(target.DeploymentID)
			return err
		}
		return nil
	}
	if j.pendingNotice != nil {
		j.pendingNotice(target.DeploymentID, requestID)
	}
	return nil
}

// DeploymentEnrollmentReceipts returns the enrollment request ID and the signed
// embedded-Operator receipts committed for deploymentID, if an enrollment
// request was announced for it.
func (j *GatewayDeployJoiner) DeploymentEnrollmentReceipts(ctx context.Context, deploymentID string) (string, []*operatorv1.EventReceipt, error) {
	j.mu.Lock()
	var requestID string
	if w := j.watches[deploymentID]; w != nil {
		requestID = w.RequestID()
	}
	if requestID == "" {
		requestID = j.requestIDs[deploymentID]
	}
	j.mu.Unlock()
	if requestID == "" {
		return "", nil, nil
	}
	receipts, err := j.gatewayClient.GetPlatformEnrollmentReceipts(ctx, requestID)
	if err != nil {
		return requestID, nil, fmt.Errorf("evaluation: fetch enrollment receipts for deployment %s (%s): %w", deploymentID, requestID, err)
	}
	return requestID, receipts, nil
}

// AwaitJoinedOperator waits for the launched Operator to become active, resolves
// its enrollment-bound anchor, and binds its session to the CLI session. The
// joined Operator's facts come from its active-fleet heartbeat alone, exactly
// as an initial roster member's do. The watch is released when the wait
// returns.
func (j *GatewayDeployJoiner) AwaitJoinedOperator(ctx context.Context, deploymentID string) (CampaignDataOperator, error) {
	j.mu.Lock()
	watch := j.watches[deploymentID]
	j.mu.Unlock()
	defer j.forget(deploymentID)
	if watch == nil {
		return CampaignDataOperator{}, fmt.Errorf("evaluation: deployment %s was not watched before dispatch: %w", deploymentID, constants.ErrOperatorDeployFailed)
	}
	sessionID, err := watch.AwaitReady(ctx)
	if err != nil {
		return CampaignDataOperator{}, err
	}
	operators, doc, matched, err := j.awaitHeartbeatFacts(ctx, sessionID)
	if err != nil {
		return CampaignDataOperator{}, err
	}
	anchor, err := oracle.BoundAnchor(doc)
	if err != nil {
		return CampaignDataOperator{}, fmt.Errorf("evaluation: bind anchor for deployed operator %s: %w", doc.GetId(), err)
	}

	j.bindMu.Lock()
	bound, err := j.boundSessions(ctx)
	if err == nil {
		targets := make([]string, 0, len(bound)+1)
		for _, id := range bound {
			if slices.ContainsFunc(operators, func(op *operatorv1.OperatorDocument) bool {
				return op.GetOperatorSessionId() == id && constants.OperatorStatus(op.GetStatus()) == constants.OperatorStatusActive
			}) {
				targets = append(targets, id)
			}
		}
		if !slices.Contains(targets, sessionID) {
			targets = append(targets, sessionID)
		}
		err = j.bindSessions(ctx, targets)
	}
	j.bindMu.Unlock()
	if err != nil {
		return CampaignDataOperator{}, fmt.Errorf("evaluation: bind deployed operator session %s: %w", sessionID, err)
	}

	return CampaignDataOperator{
		CampaignOperatorRuntime: CampaignOperatorRuntime{
			OperatorID:        doc.GetId(),
			OperatorSessionID: sessionID,
			Anchor:            anchor,
		},
		WorkingDirectory: matched.WorkingDirectory,
		Hostname:         matched.Hostname,
		OS:               matched.OS,
		Architecture:     matched.Architecture,
	}, nil
}

// awaitHeartbeatFacts returns the Operator list once the joined session's
// active-fleet heartbeat snapshot reports its working directory. Readiness
// arrives before the first heartbeat is recorded, so the joiner waits for the
// Operator's next heartbeat event rather than fill a fact in from elsewhere.
func (j *GatewayDeployJoiner) awaitHeartbeatFacts(ctx context.Context, sessionID string) ([]*operatorv1.OperatorDocument, *operatorv1.OperatorDocument, *operatorcapability.DataOperatorStatus, error) {
	operatorID := ""
	for {
		var next <-chan struct{}
		release := func() {}
		if operatorID != "" {
			next, release = j.events.NextHeartbeat(operatorID)
		}
		operators, _, err := j.gatewayClient.ListOperators(ctx)
		if err != nil {
			release()
			return nil, nil, nil, fmt.Errorf("evaluation: list operators after deploy: %w", err)
		}
		var doc *operatorv1.OperatorDocument
		for _, op := range operators {
			if op.GetOperatorSessionId() == sessionID {
				doc = op
				break
			}
		}
		var matched *operatorcapability.DataOperatorStatus
		for _, status := range operatorcapability.ActiveDataFleet(operators) {
			if status.OperatorSessionID == sessionID {
				copyStatus := status
				matched = &copyStatus
				break
			}
		}
		if doc == nil || matched == nil {
			release()
			return nil, nil, nil, fmt.Errorf("evaluation: deployed operator session %s is not an active data operator: %w", sessionID, constants.ErrOperatorDeployFailed)
		}
		if matched.WorkingDirectory != "" {
			release()
			return operators, doc, matched, nil
		}
		if next == nil {
			// The Operator ID is known now: register and read again.
			operatorID = doc.GetId()
			continue
		}
		select {
		case <-next:
		case <-ctx.Done():
			release()
			return nil, nil, nil, fmt.Errorf("evaluation: await first heartbeat of deployed operator session %s: %w: %w", sessionID, constants.ErrOperatorDeployFailed, ctx.Err())
		}
	}
}

// Close releases every unclaimed watch and closes the underlying Gateway SSE
// stream.
func (j *GatewayDeployJoiner) Close() {
	j.mu.Lock()
	for deploymentID := range j.watches {
		delete(j.watches, deploymentID)
		j.events.Unwatch(deploymentID)
	}
	j.mu.Unlock()
	j.stopOnce.Do(func() {
		if j.stop != nil {
			j.stop()
		}
	})
}

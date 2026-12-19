// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"context"
	"fmt"
	"log/slog"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/inference/dispatch"
	"github.com/zerotrustdata/ztd/internal/services/inference/provider_observer"
	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
	"github.com/zerotrustdata/ztd/internal/services/pubsub"
	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// providerBoundaryOperatorLister resolves operators for campaign gateway
// infrastructure. Observer operators are enrolled under the gateway owner,
// not the per-request app identity on inference dispatch.
type providerBoundaryOperatorLister interface {
	ListOperatorsForObservation(ctx context.Context) ([]*operatorv1.OperatorDocument, error)
}

type registrationOwnerOperatorLister struct {
	reg     *RegistrationService
	userSvc *UserService
}

func (l *registrationOwnerOperatorLister) ListOperatorsForObservation(ctx context.Context) ([]*operatorv1.OperatorDocument, error) {
	if l.reg == nil || l.userSvc == nil {
		return nil, constants.ErrServiceUnavailable
	}
	ownerID, err := l.userSvc.FirstUserID(ctx)
	if err != nil {
		return nil, err
	}
	if ownerID == "" {
		return nil, constants.ErrNotFound
	}
	return l.reg.ListUserOperators(ctx, ownerID)
}

func (l *registrationOwnerOperatorLister) ListOperatorsForProvenance(ctx context.Context) ([]*operatorv1.OperatorDocument, error) {
	if l.reg == nil || l.userSvc == nil {
		return nil, constants.ErrServiceUnavailable
	}
	ownerID, err := l.userSvc.FirstUserID(ctx)
	if err != nil {
		return nil, err
	}
	if ownerID == "" {
		return nil, constants.ErrNotFound
	}
	return l.reg.ListUserOperators(ctx, ownerID)
}

// ProviderBoundaryObservationCoordinator sends each local attempt's
// BEGIN/FINALIZE observation commands to the provider-boundary observer that
// witnesses the executing inference Operator, and ingests the completed
// windows on the Gateway host. Any number of inference Operators can each
// observe their own attempts concurrently: every attempt is routed by its own
// inference session and pinned to that observer until FINALIZE.
type ProviderBoundaryObservationCoordinator struct {
	dispatch       *DispatchService
	operatorLister providerBoundaryOperatorLister
	pubsub         *GatewayWebSocketHandler
	windows        provider_observer.WindowStore
	observations   evidenceWindowAnnouncer
	logger         *slog.Logger
	router         *witnessRouter
}

// NewProviderBoundaryObservationCoordinator constructs the gateway-side
// provider-boundary observation coordinator. A nil observations announcer
// persists windows without notifying consumers.
func NewProviderBoundaryObservationCoordinator(
	dispatch *DispatchService,
	operatorLister providerBoundaryOperatorLister,
	pubsubHandler *GatewayWebSocketHandler,
	windows provider_observer.WindowStore,
	observations evidenceWindowAnnouncer,
	logger *slog.Logger,
) *ProviderBoundaryObservationCoordinator {
	c := &ProviderBoundaryObservationCoordinator{
		dispatch:       dispatch,
		operatorLister: operatorLister,
		pubsub:         pubsubHandler,
		windows:        windows,
		observations:   observations,
		logger:         logger,
	}
	c.router = newWitnessRouter(string(constants.OperatorCapabilityObserver), pubsubHandler, c.ingestResult, logger)
	return c
}

func (c *ProviderBoundaryObservationCoordinator) ready() bool {
	return c != nil && c.dispatch != nil && c.operatorLister != nil && c.pubsub != nil && c.windows != nil && c.router != nil
}

// selectObserver resolves the observer that witnesses attempts executed by
// inferenceSessionID among the operators enrolled under the Gateway owner.
func (c *ProviderBoundaryObservationCoordinator) selectObserver(operators []*operatorv1.OperatorDocument, inferenceSessionID string) (witnessTarget, error) {
	selected, err := operatorcapability.SelectProviderBoundaryObserverForInference(operators, inferenceSessionID)
	if err != nil {
		return witnessTarget{}, err
	}
	return witnessTarget{
		OperatorID:        selected.OperatorID,
		OperatorSessionID: selected.OperatorSessionID,
		UserID:            selected.UserID,
	}, nil
}

func (c *ProviderBoundaryObservationCoordinator) listOperators(ctx context.Context) ([]*operatorv1.OperatorDocument, error) {
	operators, err := c.operatorLister.ListOperatorsForObservation(ctx)
	if err != nil {
		return nil, fmt.Errorf("list operators: %w", err)
	}
	return operators, nil
}

// Stop unsubscribes from every observer results channel and drops in-flight
// routes.
func (c *ProviderBoundaryObservationCoordinator) Stop() {
	if c == nil || c.router == nil {
		return
	}
	c.router.stop()
}

// PreflightCommandDelivery verifies, for each inference Operator session a
// campaign dispatches local attempts to, that its observer resolves and is
// deliverable: the embedded Operator through its in-process processor, any
// other observer through at least one cmd-channel WebSocket subscriber.
func (c *ProviderBoundaryObservationCoordinator) PreflightCommandDelivery(ctx context.Context, inferenceSessionIDs []string) error {
	if len(inferenceSessionIDs) == 0 {
		return fmt.Errorf("provider-boundary observation preflight: inference operator session: %w", constants.ErrMissingRequiredField)
	}
	if !c.ready() {
		return fmt.Errorf("provider-boundary observation preflight: %w", constants.ErrServiceUnavailable)
	}
	operators, err := c.listOperators(ctx)
	if err != nil {
		return fmt.Errorf("provider-boundary observation preflight: %w", err)
	}
	for _, inferenceSessionID := range inferenceSessionIDs {
		observer, err := c.selectObserver(operators, inferenceSessionID)
		if err != nil {
			return fmt.Errorf("provider-boundary observation preflight: %w", err)
		}
		cmdChannel := pubsub.CmdChannel(observer.OperatorID, observer.OperatorSessionID)
		if !c.dispatch.commandDeliverable(observer.OperatorID, cmdChannel, c.pubsub) {
			return fmt.Errorf("provider-boundary observation preflight: inference operator session %s: %w: cmd channel %s",
				inferenceSessionID, constants.ErrEvaluationObservationUnavailable, cmdChannel)
		}
	}
	return nil
}

// NotifyAttemptBegin routes the attempt to the observer that witnesses the
// inference Operator session on ctx (dispatch.WithInferenceOperatorSession),
// dispatches its BEGIN command there, and returns the observer's verified
// final signed receipt. It fails closed when the command cannot be delivered
// or the observer does not sign an outcome. A skipped attempt (no attempt ID)
// returns a nil receipt; an inference session with no observer returns an
// error wrapping constants.ErrProviderBoundaryObserverNotFound.
func (c *ProviderBoundaryObservationCoordinator) NotifyAttemptBegin(ctx context.Context, _ string, providerAttemptID string, startedAtUnixMs int64, retryCount uint32) (*operatorv1.EventReceipt, error) {
	if providerAttemptID == "" {
		return nil, nil
	}
	if !c.ready() {
		return nil, fmt.Errorf("provider-boundary observation begin: %w", constants.ErrServiceUnavailable)
	}
	operators, err := c.listOperators(ctx)
	if err != nil {
		return nil, fmt.Errorf("provider-boundary observation begin: %w", err)
	}
	observer, err := c.selectObserver(operators, dispatch.InferenceOperatorSessionFromContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("provider-boundary observation begin: %w", err)
	}
	attempt := witnessAttempt{providerAttemptID: providerAttemptID, retryCount: retryCount}
	if err := c.router.bind(attempt, observer); err != nil {
		return nil, fmt.Errorf("provider-boundary observation begin: %w", err)
	}
	command := &evalv1.ProviderBoundaryObservationCommand{
		ProviderAttemptId:      providerAttemptID,
		Phase:                  evalv1.ProviderBoundaryObservationPhase_PROVIDER_BOUNDARY_OBSERVATION_PHASE_BEGIN,
		AttemptStartedAtUnixMs: startedAtUnixMs,
		RetryCount:             retryCount,
	}
	receipt, err := c.publishCommand(ctx, observer, command)
	if err != nil {
		// No window opened, so no FINALIZE follows.
		c.router.release(attempt)
	}
	return receipt, err
}

// NotifyAttemptFinalize dispatches a FINALIZE command to the observer the
// attempt's BEGIN was routed to and returns its verified final signed receipt.
// The route ends once FINALIZE returns. An attempt with no open route returns
// an error wrapping constants.ErrProviderBoundaryObserverNotFound.
func (c *ProviderBoundaryObservationCoordinator) NotifyAttemptFinalize(
	ctx context.Context,
	_ string,
	providerAttemptID string,
	inferenceTransactionID string,
	startedAtUnixMs int64,
	completedAtUnixMs int64,
	failed bool,
	retryCount uint32,
) (*operatorv1.EventReceipt, error) {
	if providerAttemptID == "" {
		return nil, nil
	}
	if !c.ready() {
		return nil, fmt.Errorf("provider-boundary observation finalize: %w", constants.ErrServiceUnavailable)
	}
	attempt := witnessAttempt{providerAttemptID: providerAttemptID, retryCount: retryCount}
	observer, ok := c.router.target(attempt)
	if !ok {
		return nil, fmt.Errorf("provider-boundary observation finalize: attempt %s retry %d has no open window: %w",
			providerAttemptID, retryCount, constants.ErrProviderBoundaryObserverNotFound)
	}
	// The observer publishes its completion before it signs this receipt, so
	// the window is ingested before the route ends.
	defer c.router.release(attempt)
	status := evalv1.ProviderBoundaryObservationAttemptStatus_PROVIDER_BOUNDARY_OBSERVATION_ATTEMPT_STATUS_COMPLETED
	if failed {
		status = evalv1.ProviderBoundaryObservationAttemptStatus_PROVIDER_BOUNDARY_OBSERVATION_ATTEMPT_STATUS_FAILED
	}
	command := &evalv1.ProviderBoundaryObservationCommand{
		ProviderAttemptId:        providerAttemptID,
		InferenceTransactionId:   inferenceTransactionID,
		Phase:                    evalv1.ProviderBoundaryObservationPhase_PROVIDER_BOUNDARY_OBSERVATION_PHASE_FINALIZE,
		AttemptStartedAtUnixMs:   startedAtUnixMs,
		AttemptCompletedAtUnixMs: completedAtUnixMs,
		AttemptStatus:            status,
		RetryCount:               retryCount,
	}
	return c.publishCommand(ctx, observer, command)
}

func (c *ProviderBoundaryObservationCoordinator) publishCommand(ctx context.Context, observer witnessTarget, command *evalv1.ProviderBoundaryObservationCommand) (*operatorv1.EventReceipt, error) {
	payload, err := proto.Marshal(command)
	if err != nil {
		return nil, fmt.Errorf("provider-boundary observation command marshal: %w", err)
	}
	receipt, err := c.dispatch.DispatchObservation(ctx, ObservationDispatchRequest{
		TargetOperatorSessionID: observer.OperatorSessionID,
		EventType:               string(constants.Event.Operator.ProviderBoundaryObservation.Requested),
		Payload:                 payload,
	})
	if err != nil {
		c.logger.Warn("Provider-boundary observation command dispatch failed",
			"provider_attempt_id", command.GetProviderAttemptId(),
			"phase", command.GetPhase().String(),
			"operator_id", observer.OperatorID,
			"operator_session_id", observer.OperatorSessionID,
			"error", err)
		return receipt, err
	}
	c.logger.Info("Provider-boundary observation command executed",
		"transaction_id", receipt.GetTransactionId(),
		"status", receipt.GetStatus().String(),
		"provider_attempt_id", command.GetProviderAttemptId(),
		"phase", command.GetPhase().String(),
		"operator_id", observer.OperatorID,
		"operator_session_id", observer.OperatorSessionID)
	return receipt, nil
}

// ingestResult records a completed observation window published on an
// observer's results channel. Only a window for an attempt routed to that
// observer is accepted: every enrolled Operator publishes on its own channel,
// and none may record or overwrite another attempt's window.
func (c *ProviderBoundaryObservationCoordinator) ingestResult(ctx context.Context, observer witnessTarget, data []byte) {
	env := &commonv1.GovernanceEnvelope{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, env); err != nil {
		c.logger.Warn("Provider-boundary observation ingest: unmarshal envelope failed", "error", err)
		return
	}
	if env.GetEventType() != string(constants.Event.Operator.ProviderBoundaryObservation.Completed) {
		return
	}
	completion := &evalv1.ProviderBoundaryObservationCompleted{}
	if err := proto.Unmarshal(env.GetPayload(), completion); err != nil {
		c.logger.Warn("Provider-boundary observation ingest: unmarshal completion failed", "error", err)
		return
	}
	window := completion.GetWindow()
	if window == nil {
		return
	}
	if !c.router.routes(observer, window.GetProviderAttemptId()) {
		c.logger.Warn("Provider-boundary observation ingest: window for an attempt not routed to this observer dropped",
			"provider_attempt_id", window.GetProviderAttemptId(),
			"operator_id", observer.OperatorID,
			"operator_session_id", observer.OperatorSessionID)
		return
	}
	if err := c.windows.Save(ctx, window); err != nil {
		c.logger.Warn("Provider-boundary observation ingest: save window failed",
			"provider_attempt_id", window.GetProviderAttemptId(),
			"error", err)
		return
	}
	c.logger.Info("Provider-boundary observation window ingested",
		"provider_attempt_id", window.GetProviderAttemptId(),
		"sample_count", len(window.GetSamples()),
		"observation_digest", window.GetObservationDigest())
	if c.observations != nil {
		c.observations.WindowRecorded(ctx, constants.EventProviderBoundaryObservationRecorded, observer.UserID, window.GetProviderAttemptId())
	}
}

// ObservationDispatchRequest is a governed observer BEGIN or FINALIZE command.
type ObservationDispatchRequest struct {
	TargetOperatorSessionID string
	EventType               string
	Payload                 []byte
	RequestorUserID         string
	ActingAppID             string
}

// DispatchObservation builds a governed observation envelope, delivers it to
// the observer, and waits for the observer's verified final signed receipt.
// Waiting puts the observer's ledger commitment ahead of anything the caller
// does next, so a trace bracket that closes after the inference dispatch can
// claim it. An observer whose handler failed returns its signed receipt with the
// error: that receipt is the proof no window follows, and its commitment is on
// the observer's ledger. Only observation action types are accepted: this path
// admits no L3 approval wait.
func (d *DispatchService) DispatchObservation(ctx context.Context, req ObservationDispatchRequest) (*operatorv1.EventReceipt, error) {
	actionType, err := constants.ValidateGovernedRequest(constants.EventType(req.EventType))
	if err != nil {
		return nil, fmt.Errorf("dispatch: observation: %w", err)
	}
	if !isObservationAction(actionType) {
		return nil, fmt.Errorf("dispatch: observation: %w: %s", constants.ErrTxEventActionMismatch, actionType)
	}
	op, err := d.auth.ValidateOperatorSession(ctx, req.TargetOperatorSessionID)
	if err != nil {
		return nil, fmt.Errorf("dispatch: observation: validate operator session: %w", err)
	}
	stateRoot, err := d.stateRootProvider.GetCurrentStateRoot(ctx)
	if err != nil {
		return nil, fmt.Errorf("dispatch: observation: state root: %w: %w", constants.ErrIngressStateRootUnavailable, err)
	}
	env, err := BuildGovernanceEnvelope(BuildEnvelopeParams{
		OperatorID:        op.Id,
		OperatorSessionID: op.OperatorSessionId,
		EventType:         req.EventType,
		Payload:           req.Payload,
		RequestorUserID:   req.RequestorUserID,
		ActingAppID:       req.ActingAppID,
		StateMerkleRoot:   stateRoot,
		Posture:           d.posture,
		Doctrine:          d.doctrine,
	})
	if err != nil {
		return nil, fmt.Errorf("dispatch: observation: %w", err)
	}
	wire, err := protojson.Marshal(env)
	if err != nil {
		return nil, fmt.Errorf("dispatch: observation: marshal envelope: %w", err)
	}
	if governance.L2Enforced(env, d.posture) && d.l2Deliberator != nil {
		deliberated, derr := d.l2Deliberator.Deliberate(ctx, wire)
		if derr != nil {
			return nil, fmt.Errorf("dispatch: observation: l2 deliberation: %w: %w", constants.ErrIngressL2DeliberationFailed, derr)
		}
		wire = deliberated.Envelope
	}
	result, err := d.dispatchEnvelope(ctx, op, env, wire, DispatchRequest{
		TargetOperatorSessionID: req.TargetOperatorSessionID,
		EventType:               req.EventType,
		RequestorUserID:         req.RequestorUserID,
		ActingAppID:             req.ActingAppID,
	})
	if err != nil {
		return nil, err
	}
	// An observer whose handler failed did not observe the attempt.
	if result.Receipt.GetStatus() != operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED {
		return result.Receipt, fmt.Errorf("dispatch: observation %s: %w: %s", result.TransactionID, constants.ErrEvaluationObservationUnavailable, result.Receipt.GetResultSummary())
	}
	return result.Receipt, nil
}

// isObservationAction reports whether an action is an observer BEGIN/FINALIZE
// command, whose verified final receipt is its terminal outcome.
func isObservationAction(actionType constants.ActionType) bool {
	return actionType == constants.ActionTypeProviderBoundaryObservation ||
		actionType == constants.ActionTypeModelProvenanceObservation
}

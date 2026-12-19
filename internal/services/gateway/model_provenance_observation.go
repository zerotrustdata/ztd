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
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/inference/dispatch"
	"github.com/zerotrustdata/ztd/internal/services/inference/model_provenance"
	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// modelProvenanceOperatorLister resolves operators capable of storage-side model
// provenance attestation. Provenance operators are enrolled under the gateway owner.
type modelProvenanceOperatorLister interface {
	ListOperatorsForProvenance(ctx context.Context) ([]*operatorv1.OperatorDocument, error)
}

// ModelProvenanceObservationCoordinator sends each local attempt's
// BEGIN/FINALIZE provenance commands to the storage-side Provenance Operator
// that witnesses the executing inference Operator's model store, and ingests
// the completed attestation windows on the Gateway host. Any number of
// inference Operators can each attest their own models concurrently: every
// attempt is routed by its own inference session and pinned to that
// Provenance Operator until FINALIZE.
type ModelProvenanceObservationCoordinator struct {
	dispatch       *DispatchService
	operatorLister modelProvenanceOperatorLister
	pubsub         *GatewayWebSocketHandler
	windows        model_provenance.WindowStore
	attestations   evidenceWindowAnnouncer
	logger         *slog.Logger
	router         *witnessRouter
}

// NewModelProvenanceObservationCoordinator constructs the gateway-side model
// provenance observation coordinator. A nil attestations announcer persists
// windows without notifying consumers.
func NewModelProvenanceObservationCoordinator(
	dispatch *DispatchService,
	operatorLister modelProvenanceOperatorLister,
	pubsubHandler *GatewayWebSocketHandler,
	windows model_provenance.WindowStore,
	attestations evidenceWindowAnnouncer,
	logger *slog.Logger,
) *ModelProvenanceObservationCoordinator {
	c := &ModelProvenanceObservationCoordinator{
		dispatch:       dispatch,
		operatorLister: operatorLister,
		pubsub:         pubsubHandler,
		windows:        windows,
		attestations:   attestations,
		logger:         logger,
	}
	c.router = newWitnessRouter(string(constants.OperatorCapabilityProvenance), pubsubHandler, c.ingestResult, logger)
	return c
}

func (c *ModelProvenanceObservationCoordinator) ready() bool {
	return c != nil && c.dispatch != nil && c.operatorLister != nil && c.pubsub != nil && c.windows != nil && c.router != nil
}

// selectOperator resolves the Provenance Operator that attests attempts
// executed by the inference Operator session on ctx
// (dispatch.WithInferenceOperatorSession) among the operators enrolled under
// the Gateway owner.
func (c *ModelProvenanceObservationCoordinator) selectOperator(ctx context.Context) (witnessTarget, error) {
	operators, err := c.operatorLister.ListOperatorsForProvenance(ctx)
	if err != nil {
		return witnessTarget{}, fmt.Errorf("list operators: %w", err)
	}
	selected, err := operatorcapability.SelectProvenanceOperatorForInference(operators, dispatch.InferenceOperatorSessionFromContext(ctx))
	if err != nil {
		return witnessTarget{}, err
	}
	return witnessTarget{
		OperatorID:        selected.OperatorID,
		OperatorSessionID: selected.OperatorSessionID,
		UserID:            selected.UserID,
	}, nil
}

// Stop unsubscribes from every Provenance Operator results channel and drops
// in-flight routes.
func (c *ModelProvenanceObservationCoordinator) Stop() {
	if c == nil || c.router == nil {
		return
	}
	c.router.stop()
}

// NotifyAttemptBegin routes the attempt to the Provenance Operator that
// witnesses the inference Operator session on ctx, dispatches its BEGIN
// command with the expected model binding there, and returns the Provenance
// Operator's verified final signed receipt. An attempt without an attempt ID,
// served tag, or expected digest is not sent and returns a nil receipt. An
// inference session with no Provenance Operator returns an error wrapping
// constants.ErrProvenanceOperatorNotFound, which inference dispatch treats as
// an unattested attempt.
func (c *ModelProvenanceObservationCoordinator) NotifyAttemptBegin(
	ctx context.Context,
	_ string,
	providerAttemptID string,
	servedModelTag string,
	expectedModelDigest string,
	modelRegistryDigest string,
	campaignID string,
	startedAtUnixMs int64,
	retryCount uint32,
) (*operatorv1.EventReceipt, error) {
	if providerAttemptID == "" || servedModelTag == "" || expectedModelDigest == "" {
		return nil, nil
	}
	if !c.ready() {
		return nil, fmt.Errorf("model provenance observation begin: %w", constants.ErrServiceUnavailable)
	}
	operator, err := c.selectOperator(ctx)
	if err != nil {
		return nil, fmt.Errorf("model provenance observation begin: %w", err)
	}
	attempt := witnessAttempt{providerAttemptID: providerAttemptID, retryCount: retryCount}
	if err := c.router.bind(attempt, operator); err != nil {
		return nil, fmt.Errorf("model provenance observation begin: %w", err)
	}
	command := &evalv1.ModelProvenanceObservationCommand{
		ProviderAttemptId:      providerAttemptID,
		Phase:                  evalv1.ModelProvenanceObservationPhase_MODEL_PROVENANCE_OBSERVATION_PHASE_BEGIN,
		AttemptStartedAtUnixMs: startedAtUnixMs,
		RetryCount:             retryCount,
		ServedModelTag:         servedModelTag,
		ExpectedModelDigest:    expectedModelDigest,
		ModelRegistryDigest:    modelRegistryDigest,
		CampaignId:             campaignID,
	}
	receipt, err := c.publishCommand(ctx, operator, command)
	if err != nil {
		// No window opened, so no FINALIZE follows.
		c.router.release(attempt)
	}
	return receipt, err
}

// NotifyAttemptFinalize dispatches a FINALIZE command to the Provenance
// Operator the attempt's BEGIN was routed to and returns its verified final
// signed receipt. The route ends once FINALIZE returns. An attempt with no
// open route returns an error wrapping constants.ErrProvenanceOperatorNotFound.
func (c *ModelProvenanceObservationCoordinator) NotifyAttemptFinalize(
	ctx context.Context,
	_ string,
	providerAttemptID string,
	inferenceTransactionID string,
	servedModelTag string,
	expectedModelDigest string,
	modelRegistryDigest string,
	campaignID string,
	startedAtUnixMs int64,
	completedAtUnixMs int64,
	failed bool,
	retryCount uint32,
) (*operatorv1.EventReceipt, error) {
	if providerAttemptID == "" {
		return nil, nil
	}
	if !c.ready() {
		return nil, fmt.Errorf("model provenance observation finalize: %w", constants.ErrServiceUnavailable)
	}
	attempt := witnessAttempt{providerAttemptID: providerAttemptID, retryCount: retryCount}
	operator, ok := c.router.target(attempt)
	if !ok {
		return nil, fmt.Errorf("model provenance observation finalize: attempt %s retry %d has no open window: %w",
			providerAttemptID, retryCount, constants.ErrProvenanceOperatorNotFound)
	}
	// The Provenance Operator publishes its completion before it signs this
	// receipt, so the window is ingested before the route ends.
	defer c.router.release(attempt)
	status := evalv1.ModelProvenanceObservationAttemptStatus_MODEL_PROVENANCE_OBSERVATION_ATTEMPT_STATUS_COMPLETED
	if failed {
		status = evalv1.ModelProvenanceObservationAttemptStatus_MODEL_PROVENANCE_OBSERVATION_ATTEMPT_STATUS_FAILED
	}
	command := &evalv1.ModelProvenanceObservationCommand{
		ProviderAttemptId:        providerAttemptID,
		InferenceTransactionId:   inferenceTransactionID,
		Phase:                    evalv1.ModelProvenanceObservationPhase_MODEL_PROVENANCE_OBSERVATION_PHASE_FINALIZE,
		AttemptStartedAtUnixMs:   startedAtUnixMs,
		AttemptCompletedAtUnixMs: completedAtUnixMs,
		AttemptStatus:            status,
		RetryCount:               retryCount,
		ServedModelTag:           servedModelTag,
		ExpectedModelDigest:      expectedModelDigest,
		ModelRegistryDigest:      modelRegistryDigest,
		CampaignId:               campaignID,
	}
	return c.publishCommand(ctx, operator, command)
}

func (c *ModelProvenanceObservationCoordinator) publishCommand(ctx context.Context, operator witnessTarget, command *evalv1.ModelProvenanceObservationCommand) (*operatorv1.EventReceipt, error) {
	payload, err := proto.Marshal(command)
	if err != nil {
		return nil, fmt.Errorf("model provenance observation command marshal: %w", err)
	}
	receipt, err := c.dispatch.DispatchObservation(ctx, ObservationDispatchRequest{
		TargetOperatorSessionID: operator.OperatorSessionID,
		EventType:               string(constants.Event.Operator.ModelProvenanceObservation.Requested),
		Payload:                 payload,
	})
	if err != nil {
		c.logger.Warn("Model provenance observation command dispatch failed",
			"provider_attempt_id", command.GetProviderAttemptId(),
			"phase", command.GetPhase().String(),
			"operator_id", operator.OperatorID,
			"operator_session_id", operator.OperatorSessionID,
			"error", err)
		return receipt, err
	}
	c.logger.Info("Model provenance observation command executed",
		"transaction_id", receipt.GetTransactionId(),
		"status", receipt.GetStatus().String(),
		"provider_attempt_id", command.GetProviderAttemptId(),
		"phase", command.GetPhase().String(),
		"operator_id", operator.OperatorID,
		"operator_session_id", operator.OperatorSessionID)
	return receipt, nil
}

// ingestResult records a completed attestation window published on a
// Provenance Operator's results channel. Only a window for an attempt routed
// to that Operator is accepted: every enrolled Operator publishes on its own
// channel, and none may record or overwrite another attempt's window.
func (c *ModelProvenanceObservationCoordinator) ingestResult(ctx context.Context, operator witnessTarget, data []byte) {
	env := &commonv1.GovernanceEnvelope{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, env); err != nil {
		c.logger.Warn("Model provenance observation ingest: unmarshal envelope failed", "error", err)
		return
	}
	if env.GetEventType() != string(constants.Event.Operator.ModelProvenanceObservation.Completed) {
		return
	}
	completion := &evalv1.ModelProvenanceObservationCompleted{}
	if err := proto.Unmarshal(env.GetPayload(), completion); err != nil {
		c.logger.Warn("Model provenance observation ingest: unmarshal completion failed", "error", err)
		return
	}
	window := completion.GetWindow()
	if window == nil {
		return
	}
	if !c.router.routes(operator, window.GetProviderAttemptId()) {
		c.logger.Warn("Model provenance observation ingest: window for an attempt not routed to this provenance operator dropped",
			"provider_attempt_id", window.GetProviderAttemptId(),
			"operator_id", operator.OperatorID,
			"operator_session_id", operator.OperatorSessionID)
		return
	}
	if err := c.windows.Save(ctx, window); err != nil {
		c.logger.Warn("Model provenance observation ingest: save window failed",
			"provider_attempt_id", window.GetProviderAttemptId(),
			"error", err)
		return
	}
	c.logger.Info("Model provenance attestation window ingested",
		"provider_attempt_id", window.GetProviderAttemptId(),
		"served_model_tag", window.GetServedModelTag(),
		"observed_model_digest", window.GetObservedModelDigest(),
		"attestation_digest", window.GetAttestationDigest())
	if c.attestations != nil {
		c.attestations.WindowRecorded(ctx, constants.EventModelProvenanceAttestationRecorded, operator.UserID, window.GetProviderAttemptId())
	}
}

// RecordHostedAttempt derives, saves, and announces the attestation window of
// a completed hosted attempt from the hosted egress attestation its Inference
// Operator signed. It implements dispatch.HostedProvenanceRecorder.
func (c *ModelProvenanceObservationCoordinator) RecordHostedAttempt(ctx context.Context, requestorUserID string, attempt model_provenance.HostedAttempt) error {
	if c == nil || c.windows == nil {
		return fmt.Errorf("model provenance: record hosted attempt: %w", constants.ErrMissingRequiredField)
	}
	window, err := model_provenance.HostedAttestationWindow(attempt, time.Now().UTC().UnixMilli())
	if err != nil {
		return err
	}
	if err := c.windows.Save(ctx, window); err != nil {
		return fmt.Errorf("model provenance: record hosted attempt: %w", err)
	}
	c.logger.Info("Hosted model attestation window recorded",
		"provider_attempt_id", window.GetProviderAttemptId(),
		"provider_class", window.GetHosted().GetProviderClass(),
		"served_model", window.GetHosted().GetServedModel(),
		"provider_model_version", window.GetHosted().GetProviderModelVersion(),
		"digest_match", window.GetDigestMatch())
	if c.attestations != nil {
		c.attestations.WindowRecorded(ctx, constants.EventModelProvenanceAttestationRecorded, requestorUserID, window.GetProviderAttemptId())
	}
	return nil
}

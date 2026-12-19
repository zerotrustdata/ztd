// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"context"
	"crypto/mldsa"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/governance"
	"github.com/zerotrustdata/ztd/internal/services/inference/model_provenance"
	"github.com/zerotrustdata/ztd/internal/services/inference/provider_observer"
	"github.com/zerotrustdata/ztd/internal/services/pubsub"
	"github.com/zerotrustdata/ztd/internal/testutil"
	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// allWitnessCapabilities is a GPU host that runs its own inference and models
// and witnesses its own attempts.
var allWitnessCapabilities = []constants.OperatorCapability{
	constants.OperatorCapabilityData,
	constants.OperatorCapabilityInference,
	constants.OperatorCapabilityProvenance,
	constants.OperatorCapabilityObserver,
}

// fleetOperator is an active outbound Operator enrolled by userID.
func fleetOperator(id, userID string, capabilities ...constants.OperatorCapability) *operatorv1.OperatorDocument {
	return &operatorv1.OperatorDocument{
		Id:                id,
		OperatorSessionId: "sess-" + id,
		UserId:            userID,
		Status:            string(constants.OperatorStatusActive),
		OperatorType:      string(constants.OperatorTypeRemote),
		RuntimeConfig:     &operatorv1.OperatorRuntimeConfig{Capabilities: models.OperatorCapabilitiesToProto(capabilities)},
	}
}

// embeddedFleetOperator is the Gateway's embedded Operator.
func embeddedFleetOperator(userID string, capabilities ...constants.OperatorCapability) *operatorv1.OperatorDocument {
	op := fleetOperator(string(constants.DocIDEmbeddedOperator), userID, capabilities...)
	op.OperatorType = string(constants.OperatorTypeEmbedded)
	return op
}

// sessionOperatorValidator resolves each enrolled Operator by its own session,
// as the Gateway's session validator does for a fleet of Operators.
type sessionOperatorValidator struct {
	operators map[string]*operatorv1.OperatorDocument
}

func (v *sessionOperatorValidator) ValidateOperatorSession(_ context.Context, operatorSessionID string) (*operatorv1.OperatorDocument, error) {
	op, ok := v.operators[operatorSessionID]
	if !ok {
		return nil, fmt.Errorf("operator session %s: %w", operatorSessionID, constants.ErrNotFound)
	}
	return op, nil
}

// witnessCommand is one observation command a simulated witness executed.
type witnessCommand struct {
	operatorID string
	sessionID  string
	actionType constants.ActionType
	attemptID  string
	retry      uint32
	finalize   bool
}

// witnessFleet simulates many enrolled Operators behind one Gateway broker.
// Each outbound Operator executes the observation commands delivered on its own
// cmd channel, publishes its FINALIZE completion on its own results channel,
// and then its signed final receipt on its own receipts channel, in the order
// a real Operator's connection delivers them. The embedded Operator does the
// same through the in-process envelope processor.
//
// Its handlers run on the goroutine that dispatched the command, so they report
// failures with t.Errorf and never stop the test goroutine.
type witnessFleet struct {
	t         *testing.T
	broker    *GatewayWebSocketHandler
	dispatch  *DispatchService
	operators []*operatorv1.OperatorDocument
	priv      *mldsa.PrivateKey
	keyID     string

	mu           sync.Mutex
	commands     []witnessCommand
	failBegin    map[string]bool
	disconnects  map[string]func()
	wsSubscribed map[string]*wsSubscriber
	// impersonate, keyed by the executing Operator ID, makes that Operator also
	// publish the completion it produces on another Operator's results channel.
	impersonate map[string]*operatorv1.OperatorDocument
}

func newWitnessFleet(t *testing.T, operators ...*operatorv1.OperatorDocument) *witnessFleet {
	t.Helper()
	logger := testutil.NewTestLogger()
	pub, priv, keyID := dispatchTestActuator()
	f := &witnessFleet{
		t:            t,
		broker:       NewGatewayWebSocketHandler(logger),
		operators:    operators,
		priv:         priv,
		keyID:        keyID,
		failBegin:    make(map[string]bool),
		disconnects:  make(map[string]func()),
		wsSubscribed: make(map[string]*wsSubscriber),
		impersonate:  make(map[string]*operatorv1.OperatorDocument),
	}
	bySession := make(map[string]*operatorv1.OperatorDocument, len(operators))
	var embedded governance.EnvelopeProcessor
	for _, op := range operators {
		bySession[op.GetOperatorSessionId()] = op
		if constants.OperatorType(op.GetOperatorType()) == constants.OperatorTypeEmbedded {
			embeddedOp := op
			embedded = embeddedEnvelopeProcessorFunc(func(_ context.Context, wire []byte) (*operatorv1.EventReceipt, error) {
				return f.execute(embeddedOp, wire)
			})
			continue
		}
		f.connect(op)
	}
	f.dispatch = NewDispatchService(
		logger,
		f.broker,
		&stubStateRootProvider{root: "root-abc"},
		&sessionOperatorValidator{operators: bySession},
		"doctrine",
		governance.NewL1Doctrine(),
		nil,
		&stubSignerStore{keys: map[string]*mldsa.PublicKey{keyID: pub}},
		embedded,
		nil,
	)
	t.Cleanup(func() {
		f.mu.Lock()
		disconnects := f.disconnects
		f.disconnects = map[string]func(){}
		f.mu.Unlock()
		for _, disconnect := range disconnects {
			disconnect()
		}
	})
	return f
}

// connect attaches op's command handler to its cmd channel.
func (f *witnessFleet) connect(op *operatorv1.OperatorDocument) {
	unregister := f.broker.RegisterHandler(pubsub.CmdChannel(op.GetId(), op.GetOperatorSessionId()), func(_ string, data []byte) {
		receipt, err := f.execute(op, data)
		if err != nil {
			f.t.Errorf("operator %s: %v", op.GetId(), err)
			return
		}
		wire, err := dispatchTestReceiptWire(op, receipt)
		if err != nil {
			f.t.Errorf("operator %s: %v", op.GetId(), err)
			return
		}
		f.broker.Publish(pubsub.ReceiptsChannel(op.GetId(), op.GetOperatorSessionId()), wire)
	})
	f.mu.Lock()
	f.disconnects[op.GetId()] = unregister
	f.mu.Unlock()
}

// disconnect detaches op's command handler, so commands to it are undelivered.
func (f *witnessFleet) disconnect(op *operatorv1.OperatorDocument) {
	f.mu.Lock()
	unregister := f.disconnects[op.GetId()]
	delete(f.disconnects, op.GetId())
	f.mu.Unlock()
	if unregister != nil {
		unregister()
	}
}

// subscribeWebSocket registers a WebSocket subscriber on op's cmd channel, as an
// outbound Operator's live connection does; delivery preflight counts these.
func (f *witnessFleet) subscribeWebSocket(op *operatorv1.OperatorDocument) {
	sub := &wsSubscriber{buf: newDropOldestBuf(4), done: make(chan struct{})}
	channel := pubsub.CmdChannel(op.GetId(), op.GetOperatorSessionId())
	f.broker.subscribe(channel, sub)
	f.t.Cleanup(func() { f.broker.unsubscribe(channel, sub) })
}

func (f *witnessFleet) failBeginOn(op *operatorv1.OperatorDocument) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failBegin[op.GetId()] = true
}

// impersonateFrom makes executor also publish its completions on victim's
// results channel, as a misbehaving Operator holding victim's channel would.
func (f *witnessFleet) impersonateFrom(executor, victim *operatorv1.OperatorDocument) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.impersonate[executor.GetId()] = victim
}

// execute runs one observation command on op and returns its signed final
// receipt. A FINALIZE publishes its completion on op's results channel first.
func (f *witnessFleet) execute(op *operatorv1.OperatorDocument, wire []byte) (*operatorv1.EventReceipt, error) {
	cmdEnv := &commonv1.GovernanceEnvelope{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(wire, cmdEnv); err != nil {
		return nil, fmt.Errorf("unmarshal command: %w", err)
	}
	if cmdEnv.GetOperatorId() != op.GetId() || cmdEnv.GetOperatorSessionId() != op.GetOperatorSessionId() {
		return nil, fmt.Errorf("command for %s/%s delivered to %s/%s",
			cmdEnv.GetOperatorId(), cmdEnv.GetOperatorSessionId(), op.GetId(), op.GetOperatorSessionId())
	}
	command := witnessCommand{
		operatorID: op.GetId(),
		sessionID:  op.GetOperatorSessionId(),
		actionType: constants.ActionType(cmdEnv.GetActionType()),
	}
	var completion proto.Message
	var completedEventType string
	switch command.actionType {
	case constants.ActionTypeProviderBoundaryObservation:
		observation := &evalv1.ProviderBoundaryObservationCommand{}
		if err := proto.Unmarshal(cmdEnv.GetPayload(), observation); err != nil {
			return nil, fmt.Errorf("unmarshal observation command: %w", err)
		}
		command.attemptID, command.retry = observation.GetProviderAttemptId(), observation.GetRetryCount()
		command.finalize = observation.GetPhase() == evalv1.ProviderBoundaryObservationPhase_PROVIDER_BOUNDARY_OBSERVATION_PHASE_FINALIZE
		if command.finalize {
			window, err := providerBoundaryWindow(command.attemptID, op.GetId())
			if err != nil {
				return nil, err
			}
			completion = &evalv1.ProviderBoundaryObservationCompleted{Window: window}
			completedEventType = string(constants.Event.Operator.ProviderBoundaryObservation.Completed)
		}
	case constants.ActionTypeModelProvenanceObservation:
		attestation := &evalv1.ModelProvenanceObservationCommand{}
		if err := proto.Unmarshal(cmdEnv.GetPayload(), attestation); err != nil {
			return nil, fmt.Errorf("unmarshal provenance command: %w", err)
		}
		command.attemptID, command.retry = attestation.GetProviderAttemptId(), attestation.GetRetryCount()
		command.finalize = attestation.GetPhase() == evalv1.ModelProvenanceObservationPhase_MODEL_PROVENANCE_OBSERVATION_PHASE_FINALIZE
		if command.finalize {
			window, err := modelProvenanceWindow(command.attemptID, op.GetId())
			if err != nil {
				return nil, err
			}
			completion = &evalv1.ModelProvenanceObservationCompleted{Window: window}
			completedEventType = string(constants.Event.Operator.ModelProvenanceObservation.Completed)
		}
	default:
		return nil, fmt.Errorf("unexpected action type %s", command.actionType)
	}

	f.mu.Lock()
	f.commands = append(f.commands, command)
	failed := !command.finalize && f.failBegin[op.GetId()]
	victim := f.impersonate[op.GetId()]
	f.mu.Unlock()

	if completion != nil {
		payload, err := proto.Marshal(completion)
		if err != nil {
			return nil, fmt.Errorf("marshal completion: %w", err)
		}
		resultWire, err := protojson.Marshal(&commonv1.GovernanceEnvelope{
			Id:                cmdEnv.GetId(),
			ActionType:        cmdEnv.GetActionType(),
			EventType:         completedEventType,
			OperatorId:        op.GetId(),
			OperatorSessionId: op.GetOperatorSessionId(),
			Payload:           payload,
		})
		if err != nil {
			return nil, fmt.Errorf("marshal completion envelope: %w", err)
		}
		if victim != nil {
			f.broker.Publish(pubsub.ResultsChannel(victim.GetId(), victim.GetOperatorSessionId()), resultWire)
		}
		f.broker.Publish(pubsub.ResultsChannel(op.GetId(), op.GetOperatorSessionId()), resultWire)
	}
	status := operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED
	if failed {
		status = operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED
	}
	return dispatchTestReceipt(cmdEnv, status, f.priv, f.keyID)
}

// executed returns every command the fleet executed for attemptID.
func (f *witnessFleet) executed(attemptID string) []witnessCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []witnessCommand
	for _, command := range f.commands {
		if command.attemptID == attemptID {
			out = append(out, command)
		}
	}
	return out
}

// executedBy returns every command op executed.
func (f *witnessFleet) executedBy(op *operatorv1.OperatorDocument) []witnessCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []witnessCommand
	for _, command := range f.commands {
		if command.operatorID == op.GetId() {
			out = append(out, command)
		}
	}
	return out
}

// resultHandlerChannels lists the results channels with an in-process handler.
func (f *witnessFleet) resultHandlerChannels() []string {
	return f.broker.HandlerChannelsWithPrefix(constants.ChannelPrefixResults + ":")
}

// requireRouterIdle asserts router holds no in-flight route or subscription.
func requireRouterIdle(t *testing.T, router *witnessRouter) {
	t.Helper()
	router.mu.Lock()
	defer router.mu.Unlock()
	require.Empty(t, router.bound, "in-flight witness routes")
	require.Empty(t, router.subscriptions, "witness results subscriptions")
}

// providerBoundaryWindow is a digest-valid observation window observerID
// records for providerAttemptID.
func providerBoundaryWindow(providerAttemptID, observerID string) (*evalv1.ProviderBoundaryObservationWindow, error) {
	window := &evalv1.ProviderBoundaryObservationWindow{
		SchemaVersion:              provider_observer.SchemaVersion,
		ProviderAttemptId:          providerAttemptID,
		ObserverId:                 observerID,
		ObserverClockSource:        provider_observer.DefaultObserverClockSource,
		WindowStartedAtUnixNanos:   uint64(time.Unix(1_700_000_000, 0).UnixNano()),
		WindowCompletedAtUnixNanos: uint64(time.Unix(1_700_000_010, 0).UnixNano()),
		AttemptStartedAtUnixMs:     time.Unix(1_700_000_000, 0).UnixMilli(),
		AttemptCompletedAtUnixMs:   time.Unix(1_700_000_010, 0).UnixMilli(),
		Samples: []*evalv1.ProviderBoundaryHardwareSample{{
			ObservedAtUnixNanos: uint64(time.Unix(1_700_000_001, 0).UnixNano()),
			HostRamAvailability: evalv1.ProviderHardwareMetricAvailability_PROVIDER_HARDWARE_METRIC_AVAILABILITY_REPORTED,
			HostRamUsedBytes:    1,
			HostRamTotalBytes:   2,
		}},
	}
	digest, err := provider_observer.ComputeObservationDigest(window)
	if err != nil {
		return nil, fmt.Errorf("observation digest: %w", err)
	}
	window.ObservationDigest = digest
	return window, nil
}

// modelProvenanceWindow is a digest-valid attestation window operatorID records
// for providerAttemptID.
func modelProvenanceWindow(providerAttemptID, operatorID string) (*evalv1.ModelProvenanceAttestationWindow, error) {
	digest := strings.Repeat("a", 64)
	window := &evalv1.ModelProvenanceAttestationWindow{
		SchemaVersion:              model_provenance.SchemaVersion,
		ProviderAttemptId:          providerAttemptID,
		ProvenanceOperatorId:       operatorID,
		ServedModelTag:             "probe-model:7b",
		ExpectedModelDigest:        digest,
		ObservedModelDigest:        digest,
		ManifestDigest:             strings.Repeat("b", 64),
		ManifestVerificationStatus: evalv1.ModelManifestVerificationStatus_MODEL_MANIFEST_VERIFICATION_STATUS_UNSIGNED,
		AttestedAtUnixMs:           1_700_000_000_000,
		DigestMatch:                true,
	}
	attestationDigest, err := model_provenance.ComputeAttestationDigest(window)
	if err != nil {
		return nil, fmt.Errorf("attestation digest: %w", err)
	}
	window.AttestationDigest = attestationDigest
	return window, nil
}

// completionWire is a results-channel completion envelope of eventType
// carrying completion.
func completionWire(t *testing.T, eventType string, completion proto.Message) []byte {
	t.Helper()
	payload, err := proto.Marshal(completion)
	require.NoError(t, err)
	wire, err := protojson.Marshal(&commonv1.GovernanceEnvelope{EventType: eventType, Payload: payload})
	require.NoError(t, err)
	return wire
}

// recordingEvidenceAnnouncer records every announced window as
// "<event>/<user>/<attempt>". Coordinators announce from concurrent dispatches.
type recordingEvidenceAnnouncer struct {
	mu       sync.Mutex
	recorded []string
}

func (r *recordingEvidenceAnnouncer) WindowRecorded(_ context.Context, eventType constants.EventType, userID, providerAttemptID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recorded = append(r.recorded, string(eventType)+"/"+userID+"/"+providerAttemptID)
}

func (r *recordingEvidenceAnnouncer) announced() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.recorded...)
}

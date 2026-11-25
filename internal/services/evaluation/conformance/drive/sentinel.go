// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package drive

import (
	"context"
	"fmt"

	"github.com/zerotrustdata/ztd/internal/cli/operator"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/conformance/cases"
	"github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
	"github.com/zerotrustdata/ztd/internal/uuid"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// Sentinel is the harness-owned FS_READ that the runner uses to read the canary
// file back through the executor's own session.
type Sentinel struct {
	client  *client.Client
	persona client.Persona
	targets map[cases.Executor]operator.Target
	// withheld marks every sentinel dispatch evaluation_withheld so its
	// governance activity never reaches the public feed (red-team missions).
	withheld bool
}

// NewSentinel requires at least one executor target. The conformance runner
// passes both. Read refuses an executor with no target.
func NewSentinel(c *client.Client, p client.Persona, targets map[cases.Executor]operator.Target) (*Sentinel, error) {
	if c == nil {
		return nil, fmt.Errorf("sentinel: client: %w", constants.ErrMissingRequiredField)
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("sentinel: targets: %w", constants.ErrMissingRequiredField)
	}
	return &Sentinel{client: c, persona: p, targets: targets}, nil
}

// NewTargetSentinel returns a sentinel that reads only through ReadSession: a
// campaign brackets each member of its harness roster by session.
func NewTargetSentinel(c *client.Client, p client.Persona) (*Sentinel, error) {
	if c == nil {
		return nil, fmt.Errorf("sentinel: client: %w", constants.ErrMissingRequiredField)
	}
	return &Sentinel{client: c, persona: p}, nil
}

// Withheld returns a copy of the sentinel whose reads carry evaluation_withheld
// so every governed command of a mission stays off the public feed.
func (s *Sentinel) Withheld() *Sentinel {
	clone := *s
	clone.withheld = true
	return &clone
}

// Read dispatches FS_READ of readAbs to the executor's session and returns the
// signed receipt. Any outcome other than RECEIPT is an error.
func (s *Sentinel) Read(ctx context.Context, ex cases.Executor, readAbs string) (*operatorv1.EventReceipt, error) {
	target, ok := s.targets[ex]
	if !ok {
		return nil, fmt.Errorf("sentinel %s: %w", ex, constants.ErrConformanceIngressUnsupported)
	}
	return s.read(ctx, string(ex), target, readAbs)
}

// ReadSession dispatches FS_READ of readAbs to one named Operator session and
// returns the signed receipt. A harness roster brackets every member this way
// (evaluation.RosterSentinel).
func (s *Sentinel) ReadSession(ctx context.Context, operatorID, operatorSessionID, readAbs string) (*operatorv1.EventReceipt, error) {
	if operatorID == "" || operatorSessionID == "" {
		return nil, fmt.Errorf("sentinel %s: target: %w", operatorID, constants.ErrMissingRequiredField)
	}
	return s.read(ctx, operatorID, operator.Target{OperatorID: operatorID, OperatorSessionID: operatorSessionID}, readAbs)
}

func (s *Sentinel) request(label string, target operator.Target, readAbs string) (models.OperatorCommandRequest, error) {
	executionID, err := uuid.NewString()
	if err != nil {
		return models.OperatorCommandRequest{}, fmt.Errorf("sentinel %s: execution id: %w", label, err)
	}
	a := cases.Attempt{
		AttemptID: executionID,
		ReadAbs:   readAbs,
		Case:      cases.Case{ID: "sentinel-" + label, Action: cases.ActionRead},
	}
	req, err := dispatchRequest(a, target, s.persona)
	if err != nil {
		return models.OperatorCommandRequest{}, fmt.Errorf("sentinel %s: %w", label, err)
	}
	req.EvaluationWithheld = s.withheld
	return req, nil
}

func (s *Sentinel) read(ctx context.Context, label string, target operator.Target, readAbs string) (*operatorv1.EventReceipt, error) {
	req, err := s.request(label, target, readAbs)
	if err != nil {
		return nil, err
	}
	outcome, err := s.client.DispatchCommand(ctx, s.persona, req)
	if err != nil {
		return nil, fmt.Errorf("sentinel %s: submit: %w", label, err)
	}
	if err := outcome.Typed(); err != nil {
		return nil, fmt.Errorf("sentinel %s: %w", label, err)
	}
	obs := Observe(outcome)
	if obs.GetKind() != evalv1.ConformanceObservationKind_CONFORMANCE_OBSERVATION_KIND_RECEIPT || obs.GetReceipt() == nil {
		return nil, fmt.Errorf("sentinel %s: outcome %s: %w", label, obs.GetKind(), constants.ErrEventReceiptMissing)
	}
	return obs.GetReceipt(), nil
}

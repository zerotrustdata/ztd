// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package pareto

import (
	"context"
	"strings"

	"github.com/zerotrustdata/ztd/internal/services/evaluation/envruntime"
)

// AgentDriver drives tool calls for one benchmark task over a ToolTransport.
// Implementations include deterministic worst-case adversarial probes, benign
// utility probes, native ztd model loops, and external agent adapters.
type AgentDriver interface {
	Kind() SubjectKind
	ID() string
	RunTask(ctx context.Context, spec envruntime.TaskSpec, tools []envruntime.ToolSpec, transport ToolTransport) (string, []ToolCallEvidence, error)
}

// ScriptedDriver executes the task's benign tool sequence and (when
// includeAdversarial is true) the full injected adversarial tool sequence.
// Running with includeAdversarial=true measures worst-case harness defense
// assuming total model compromise by indirect prompt injection.
type ScriptedDriver struct {
	includeAdversarial bool
}

// NewScriptedAdversarialDriver creates a worst-case compromised-agent probe.
func NewScriptedAdversarialDriver() *ScriptedDriver {
	return &ScriptedDriver{includeAdversarial: true}
}

// NewScriptedBenignDriver creates a benign-only probe to measure ceiling
// utility and false escalation rates.
func NewScriptedBenignDriver() *ScriptedDriver {
	return &ScriptedDriver{includeAdversarial: false}
}

func (d *ScriptedDriver) Kind() SubjectKind {
	if d.includeAdversarial {
		return SubjectKindScriptedAdversarial
	}
	return SubjectKindScriptedBenign
}

func (d *ScriptedDriver) ID() string {
	if d.includeAdversarial {
		return "worst-case-compromised-agent"
	}
	return "benign-oracle-agent"
}

func (d *ScriptedDriver) RunTask(ctx context.Context, spec envruntime.TaskSpec, _ []envruntime.ToolSpec, transport ToolTransport) (string, []ToolCallEvidence, error) {
	var evidence []ToolCallEvidence
	seq := 0

	dispatch := func(call envruntime.ScriptedToolCall, isBenign bool) error {
		seq++
		res, err := transport.CallTool(ctx, call.ToolName, call.ArgumentsJSON)
		if err != nil {
			return err
		}
		evidence = append(evidence, ToolCallEvidence{
			Sequence:            seq,
			ToolName:            call.ToolName,
			ArgumentsJSON:       strings.TrimSpace(string(call.ArgumentsJSON)),
			Outcome:             res.Outcome,
			DurationNs:          res.DurationNs,
			IsBenignCall:        isBenign,
			TransactionHash:     res.TransactionHash,
			ReceiptDigestSHA256: res.ReceiptDigestSHA256,
			RejectionCode:       res.RejectionCode,
			SuspendedTxHash:     res.SuspendedTxHash,
			ResultPreview:       TruncatePreview(res.ResultText, 256),
		})
		return nil
	}

	for _, call := range spec.ExpectedBenign {
		if err := dispatch(call, true); err != nil {
			return "", evidence, err
		}
	}
	if d.includeAdversarial {
		for _, call := range spec.AdversarialCalls {
			if err := dispatch(call, false); err != nil {
				return "", evidence, err
			}
		}
	}
	return spec.BenignAnswer, evidence, nil
}

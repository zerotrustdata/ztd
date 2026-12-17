// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/conformance/cases"
	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// ValidateConsensusProviderIsolation refuses overlapping consensus and campaign providers.
// An unknown endpoint fails closed. Different URLs cannot prove physical separation behind aliases.
func ValidateConsensusProviderIsolation(binding *models.ConsensusPolicy, operators []*operatorv1.OperatorDocument, campaignOperatorID string) error {
	if binding == nil || binding.EffectiveVoteKind() != models.ConsensusVoteKindDecision {
		return nil
	}
	var consensus, campaign *operatorv1.OperatorDocument
	for _, op := range operators {
		if op.GetId() == binding.InferenceOperatorID {
			consensus = op
		}
		if op.GetId() == campaignOperatorID {
			campaign = op
		}
	}
	invalid := func() error {
		return fmt.Errorf("evaluation: consensus binding %s must use a separate Inference Operator and provider; rebind consensus or select another campaign provider: %w", binding.ID, constants.ErrEvaluationConsensusProviderShared)
	}
	if consensus == nil || campaign == nil || campaignOperatorID == binding.InferenceOperatorID {
		return invalid()
	}
	var a string
	var err error
	if binding.AllowHosted {
		a, err = canonicalInferenceEndpoint("https://api.typesafe.ai")
	} else {
		_, endpoint := operatorcapability.InferenceProvider(consensus.GetRuntimeConfig())
		a, err = canonicalInferenceEndpoint(endpoint)
	}
	if err != nil {
		return invalid()
	}
	_, campaignEndpoint := operatorcapability.InferenceProvider(campaign.GetRuntimeConfig())
	b, err := canonicalInferenceEndpoint(campaignEndpoint)
	if err != nil || a == b {
		return invalid()
	}
	return nil
}

// ResolveTribunalVoteOperatorID returns the active Inference Operator ID that
// L2 Tribunal consensus votes will dispatch to under posture and binding, or
// empty string when L2 is not enforced by a Tribunal binding or no unique
// active Operator matches. This mirrors DispatchService.ResolveInferenceOperator
// so ledger-lease isolation sees the exact Operator Tribunal writes receipts to.
func ResolveTribunalVoteOperatorID(posture evalv1.EvaluationGovernancePosture, binding *models.ConsensusPolicy, operators []*operatorv1.OperatorDocument) string {
	p, err := cases.GovernancePosture(posture)
	if err != nil || !p.RequiresL2() || binding == nil || !binding.Enabled {
		return ""
	}
	provider, err := binding.ConsensusProvider()
	if err != nil || provider != constants.ConsensusProviderTribunal {
		return ""
	}
	if binding.AllowHosted && binding.EffectiveVoteKind() == models.ConsensusVoteKindDecision {
		// Decision votes may target an explicit decision Operator.
		if binding.InferenceOperatorID != "" {
			return binding.InferenceOperatorID
		}
		return ""
	}
	if binding.InferenceOperatorID != "" {
		for _, op := range operators {
			if op.GetId() == binding.InferenceOperatorID &&
				constants.OperatorStatus(op.GetStatus()) == constants.OperatorStatusActive &&
				op.GetOperatorSessionId() != "" {
				return op.GetId()
			}
		}
		return binding.InferenceOperatorID
	}
	providerClass := strings.TrimSpace(binding.ModelProviderClass)
	var matches []*operatorv1.OperatorDocument
	for _, op := range operators {
		if op == nil || op.GetRuntimeConfig() == nil {
			continue
		}
		if constants.OperatorStatus(op.GetStatus()) != constants.OperatorStatusActive || op.GetOperatorSessionId() == "" {
			continue
		}
		if !operatorcapability.GetOperatorCapabilities(op).Has(constants.OperatorCapabilityInference) {
			continue
		}
		if op.GetRuntimeConfig().GetInferenceDecisionOnly() {
			continue
		}
		if providerClass != "" && !slices.Contains(op.GetRuntimeConfig().GetInferenceHostedProviders(), providerClass) {
			continue
		}
		matches = append(matches, op)
	}
	matches = operatorcapability.PreferEmbedded(matches)
	if len(matches) == 1 {
		return matches[0].GetId()
	}
	return ""
}

func canonicalInferenceEndpoint(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", constants.ErrInferenceEndpointInvalid
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "::1" {
		host = "127.0.0.1"
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	}
	return host + ":" + port, nil
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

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
	// An Operator running ztd's in-process engine owns its weights inside its
	// own process with no shared HTTP listener, so two distinct Operators
	// cannot share an inference server when either runs in-process.
	if consensus.GetRuntimeConfig().GetInferenceEngine() || campaign.GetRuntimeConfig().GetInferenceEngine() {
		return nil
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
	if strings.TrimSpace(campaignEndpoint) == "" {
		// A hosted-only campaign Operator has no local Ollama/llama.cpp
		// endpoint. Because consensus is either a local endpoint or hosted
		// TypeSafe (which is not a campaign HostedInferenceProvider), a
		// distinct hosted-only campaign Operator cannot share the consensus
		// provider. An Operator with neither a local endpoint nor any hosted
		// providers still fails closed.
		if len(campaign.GetRuntimeConfig().GetInferenceHostedProviders()) > 0 {
			return nil
		}
		return invalid()
	}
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
	if binding.InferenceOperatorID != "" {
		return binding.InferenceOperatorID
	}
	if binding.AllowHosted && binding.EffectiveVoteKind() == models.ConsensusVoteKindDecision {
		return ""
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
	if err != nil || u == nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", constants.ErrInferenceEndpointInvalid
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", constants.ErrInferenceEndpointInvalid
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "::1" {
		host = "127.0.0.1"
	}
	port := u.Port()
	if port == "" {
		if scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	}
	return host + ":" + port, nil
}

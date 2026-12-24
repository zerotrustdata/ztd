// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"context"
	"fmt"
	"slices"
	"strings"

	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
)

// InferenceOperatorStatus summarizes one active inference-capable Operator
// session discovered through the owner-authenticated operator registry.
type InferenceOperatorStatus struct {
	OperatorID        string
	OperatorSessionID string
	Status            string
	InferenceEnabled  bool
	// Provider is the provider class the Operator serves
	// (constants.InferenceProviderOllama or constants.InferenceProviderLlamaCpp)
	// and ProviderEndpoint its approved endpoint.
	Provider         string
	ProviderEndpoint string
	Embedded         bool
}

// ActiveInferenceOperators returns every active remote or configured embedded
// Operator whose runtime capabilities include Inference.
func ActiveInferenceOperators(operators []*operatorv1.OperatorDocument) []InferenceOperatorStatus {
	docs := activeInferenceOperatorDocs(operators, "")
	matches := make([]InferenceOperatorStatus, 0, len(docs))
	for _, op := range docs {
		matches = append(matches, inferenceOperatorStatus(op))
	}
	return matches
}

// activeInferenceOperatorDocs filters operators to active inference-capable
// sessions, and to systemFingerprint's host when it is non-empty.
func activeInferenceOperatorDocs(operators []*operatorv1.OperatorDocument, systemFingerprint string) []*operatorv1.OperatorDocument {
	docs := make([]*operatorv1.OperatorDocument, 0, len(operators))
	for _, op := range operators {
		if op.RuntimeConfig == nil || !operatorcapability.HasActiveCapability(op, constants.OperatorCapabilityInference) {
			continue
		}
		if systemFingerprint != "" && op.SystemFingerprint != systemFingerprint {
			continue
		}
		docs = append(docs, op)
	}
	return docs
}

func inferenceOperatorStatus(op *operatorv1.OperatorDocument) InferenceOperatorStatus {
	provider, endpoint := operatorcapability.InferenceProvider(op.GetRuntimeConfig())
	return InferenceOperatorStatus{
		OperatorID:        op.GetId(),
		OperatorSessionID: op.GetOperatorSessionId(),
		Status:            op.GetStatus(),
		InferenceEnabled:  true,
		Provider:          provider,
		ProviderEndpoint:  endpoint,
		Embedded:          op.GetOperatorType() == string(constants.OperatorTypeEmbedded),
	}
}

// SelectInferenceOperator resolves an active inference-capable Operator that
// serves every class in providerClasses, giving embedded precedence. An
// explicit session must belong to an eligible Operator that serves them.
func SelectInferenceOperator(operators []*operatorv1.OperatorDocument, sessionID string, providerClasses []string) (*InferenceOperatorStatus, error) {
	return SelectInferenceOperatorForHardware(operators, sessionID, "", providerClasses)
}

// SelectInferenceOperatorForHardware resolves an inference operator using the
// exact OperatorDocument system fingerprint when one is available. Only an
// Operator that serves every class in providerClasses is selectable: its
// configured local provider is each local class, and its enrolled hosted
// providers list each hosted class. One Inference Operator serves every model
// a campaign names, local and hosted. Classes naming more than one local
// provider fail with ErrInferenceProviderClassesUnservable before any Operator
// is considered, because an Operator serves one local provider. A pinned
// session that lacks a class fails with ErrInferenceOperatorNotCapable, and no
// serving Operator with ErrInferenceOperatorNotFound, which names each active
// candidate and the classes it does serve.
func SelectInferenceOperatorForHardware(
	operators []*operatorv1.OperatorDocument,
	sessionID string,
	systemFingerprint string,
	providerClasses []string,
) (*InferenceOperatorStatus, error) {
	if local := localProviderClasses(providerClasses); len(local) > 1 {
		return nil, fmt.Errorf("%w: %s", constants.ErrInferenceProviderClassesUnservable, strings.Join(local, ", "))
	}
	var eligible []*operatorv1.OperatorDocument
	for _, op := range operators {
		if sessionID != "" || !op.GetRuntimeConfig().GetInferenceDecisionOnly() {
			eligible = append(eligible, op)
		}
	}
	matches := activeInferenceOperatorDocs(eligible, systemFingerprint)
	if sessionID != "" {
		for _, op := range matches {
			if op.GetOperatorSessionId() == sessionID {
				if missing := missingProviderClasses(op, providerClasses); len(missing) > 0 {
					return nil, fmt.Errorf("%w: session %s does not serve providers %s", constants.ErrInferenceOperatorNotCapable, sessionID, strings.Join(missing, ", "))
				}
				selected := inferenceOperatorStatus(op)
				return &selected, nil
			}
		}
		return nil, fmt.Errorf("%w: session %s", constants.ErrInferenceOperatorNotCapable, sessionID)
	}

	serving := make([]*operatorv1.OperatorDocument, 0, len(matches))
	for _, op := range matches {
		if len(missingProviderClasses(op, providerClasses)) == 0 {
			serving = append(serving, op)
		}
	}
	if len(serving) == 0 && len(matches) > 0 {
		candidates := make([]string, 0, len(matches))
		for _, op := range matches {
			candidates = append(candidates, fmt.Sprintf("%s serves %s", op.GetId(), strings.Join(servedProviderClasses(op), ", ")))
		}
		return nil, fmt.Errorf("%w: no active Inference Operator serves providers %s (%s)", constants.ErrInferenceOperatorNotFound, strings.Join(providerClasses, ", "), strings.Join(candidates, "; "))
	}
	matches = operatorcapability.PreferEmbedded(serving)
	switch len(matches) {
	case 0:
		return nil, constants.ErrInferenceOperatorNotFound
	case 1:
		selected := inferenceOperatorStatus(matches[0])
		return &selected, nil
	default:
		candidates := make([]string, 0, len(matches))
		for _, op := range matches {
			candidates = append(candidates, fmt.Sprintf("%s (session %s)", op.GetId(), op.GetOperatorSessionId()))
		}
		return nil, fmt.Errorf("%w: %s", constants.ErrInferenceOperatorAmbiguous, strings.Join(candidates, ", "))
	}
}

// servedProviderClasses returns the classes op serves: its configured local
// provider, its enrolled hosted providers, and typesafe when hosted System One
// decision inference is enabled.
func servedProviderClasses(op *operatorv1.OperatorDocument) []string {
	local, _ := operatorcapability.InferenceProvider(op.GetRuntimeConfig())
	classes := append([]string{local}, op.GetRuntimeConfig().GetInferenceHostedProviders()...)
	if op.GetRuntimeConfig().GetInferenceAllowHostedDecision() {
		classes = append(classes, constants.InferenceProviderTypeSafe)
	}
	return classes
}

// missingProviderClasses returns the classes in providerClasses that op does
// not serve, in providerClasses order: a local class other than op's
// configured local provider, typesafe when hosted decision inference is not
// enabled, or a hosted class its enrolled runtime config does not list.
func missingProviderClasses(op *operatorv1.OperatorDocument, providerClasses []string) []string {
	local, _ := operatorcapability.InferenceProvider(op.GetRuntimeConfig())
	var missing []string
	for _, class := range providerClasses {
		var served bool
		switch {
		case class == constants.InferenceProviderTypeSafe:
			served = op.GetRuntimeConfig().GetInferenceAllowHostedDecision()
		case constants.IsLocalInferenceProvider(class):
			served = class == local
		default:
			served = slices.Contains(op.GetRuntimeConfig().GetInferenceHostedProviders(), class)
		}
		if !served {
			missing = append(missing, class)
		}
	}
	return missing
}

// ModelPullProvider returns the local provider class `eval models pull`
// stages onto through the exact Inference Operator session: ollama, which
// pulls by tag, or llamacpp, which stages pinned GGUF files. A llama.cpp
// Operator must run a managed runtime, whose router it can restart to serve a
// staged model; otherwise it fails closed with
// constants.ErrModelStageManagedRuntimeRequired. The Operator stages through
// its own configured provider, so no endpoint travels with the command.
func ModelPullProvider(operators []*operatorv1.OperatorDocument, inferenceSessionID string) (string, error) {
	if inferenceSessionID == "" {
		return "", fmt.Errorf("evaluation: model pull provider: %w", constants.ErrMissingRequiredField)
	}
	selected, err := SelectInferenceOperator(operators, inferenceSessionID, nil)
	if err != nil {
		return "", fmt.Errorf("evaluation: model pull provider: %w", err)
	}
	switch selected.Provider {
	case constants.InferenceProviderOllama:
		return selected.Provider, nil
	case constants.InferenceProviderLlamaCpp, constants.InferenceProviderZTDEngine:
		for _, op := range operators {
			rc := op.GetRuntimeConfig()
			if op.GetOperatorSessionId() == inferenceSessionID && (rc.GetInferenceLlamacppManaged() || rc.GetInferenceEngine()) {
				return selected.Provider, nil
			}
		}
		return "", fmt.Errorf("evaluation: model pull provider: session %s: %w", inferenceSessionID, constants.ErrModelStageManagedRuntimeRequired)
	default:
		return "", fmt.Errorf("evaluation: model pull provider: session %s serves %q: %w", inferenceSessionID, selected.Provider, constants.ErrInferenceProviderInvalid)
	}
}

// GovernedInferenceDispatcher submits governed inference through the exact
// Inference Operator session.
type GovernedInferenceDispatcher interface {
	DispatchInference(ctx context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error)
}

// AgentInferenceDispatcher is the agent executor's Gateway inference surface.
// Evaluations dispatch only governed inference and governed tool commands;
// Tribunal engagement is owned internally by the Gateway's active posture.
type AgentInferenceDispatcher interface {
	GovernedInferenceDispatcher
}

// operatorLoadStateToEvaluation maps the operator-layer model load
// classification onto the evaluation domain's equivalent enum.
func operatorLoadStateToEvaluation(state operatorv1.InferenceLoadState) evalv1.EvaluationLoadState {
	switch state {
	case operatorv1.InferenceLoadState_INFERENCE_LOAD_STATE_COLD:
		return evalv1.EvaluationLoadState_EVALUATION_LOAD_STATE_COLD
	case operatorv1.InferenceLoadState_INFERENCE_LOAD_STATE_WARM:
		return evalv1.EvaluationLoadState_EVALUATION_LOAD_STATE_WARM
	case operatorv1.InferenceLoadState_INFERENCE_LOAD_STATE_UNAVAILABLE:
		return evalv1.EvaluationLoadState_EVALUATION_LOAD_STATE_UNAVAILABLE
	default:
		return evalv1.EvaluationLoadState_EVALUATION_LOAD_STATE_UNSPECIFIED
	}
}

func inferenceResultText(result *operatorv1.InferenceResult) string {
	var builder strings.Builder
	for _, part := range result.GetParts() {
		if part.GetText() != "" {
			builder.WriteString(part.GetText())
		}
	}
	return builder.String()
}

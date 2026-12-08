// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

type governedModelMaintenanceEnv struct {
	Maintenance     evaluation.OllamaModelMaintenanceContext
	ModelDispatcher evaluation.OllamaModelCommandDispatcher

	// ResolveProbeRunner resolves the delegated inference app credential and
	// builds a capability-probe runner on demand. Only capability probing
	// dispatches governed inference (a distinct, app-credentialed Gateway
	// surface per docs/guides/connect_apps_to_gateway.md); plain registry
	// maintenance (freeze/pull/diff) never touches it, so callers must not
	// force app-credential resolution unless they actually run probes.
	ResolveProbeRunner func() (evaluation.GovernedCapabilityProbeRunner, error)

	operators []*operatorv1.OperatorDocument
}

// resolveGovernedModelMaintenance targets provider maintenance at the inference
// operator, which must serve every class in hostedClasses: the hosted classes
// whose provider inventory the command reads.
func resolveGovernedModelMaintenance(cmd *cobra.Command, deps nativeEvalDeps, hostedClasses []string) (governedModelMaintenanceEnv, error) {
	return resolveGovernedModelMaintenanceSession(cmd, deps, "", hostedClasses)
}

func resolveGovernedModelMaintenanceSession(cmd *cobra.Command, deps nativeEvalDeps, sessionID string, hostedClasses []string) (governedModelMaintenanceEnv, error) {
	if deps.modelMaintenance != nil {
		return deps.modelMaintenance(cmd, deps)
	}
	gatewayDeps := deps.gatewayDeps()
	cfg, fileSvc, authContext, err := gatewayEvalEnvironment(cmd, gatewayDeps)
	if err != nil {
		return governedModelMaintenanceEnv{}, err
	}
	operators, err := evalListOperators(cmd, gatewayDeps, cfg, authContext)
	if err != nil {
		return governedModelMaintenanceEnv{}, err
	}
	inference, err := evaluation.SelectInferenceOperator(operators, sessionID, hostedClasses)
	if err != nil {
		return governedModelMaintenanceEnv{}, err
	}
	inferenceSessionID := inference.OperatorSessionID
	modelDispatcher, err := newHarnessOllamaModelCommandDispatcher(cfg, authContext, gatewayDeps)
	if err != nil {
		return governedModelMaintenanceEnv{}, err
	}
	prefixedNewID := adaptNewID(deps.newID)
	return governedModelMaintenanceEnv{
		Maintenance: evaluation.OllamaModelMaintenanceContext{
			TargetOperatorSessionID: inferenceSessionID,
			CaseID:                  "eval-models-maintenance",
			NewID:                   prefixedNewID,
		},
		ModelDispatcher: modelDispatcher,
		operators:       operators,
		ResolveProbeRunner: func() (evaluation.GovernedCapabilityProbeRunner, error) {
			appClient, err := inferenceEvalAppClient(cmd.Context(), cmd.ErrOrStderr(), deps, fileSvc, cfg, authContext)
			if err != nil {
				return nil, err
			}
			return evaluation.NewGovernedCapabilityProbeRunner(&governedInferenceDispatcher{client: appClient}, inferenceSessionID, prefixedNewID), nil
		},
	}, nil
}

// modelProviderFlagUsage documents --provider on the model maintenance
// commands that read or stage a local provider's inventory.
const modelProviderFlagUsage = "Local provider class the Inference Operator must serve: ollama or llamacpp (default: the default Inference Operator, embedded first)"

// maintenanceProviderClasses is the class set a model maintenance command's
// Inference Operator must serve: the local class --provider names, if any,
// then the hosted classes of variants. The registry's own local class is never
// required, because the command reads or replaces the local inventory of the
// provider --provider selects.
func maintenanceProviderClasses(localProvider string, variants []*evalv1.ModelVariant) ([]string, error) {
	var classes []string
	if localProvider != "" {
		if !constants.IsLocalInferenceProvider(localProvider) {
			return nil, fmt.Errorf("--provider %q must be ollama or llamacpp: %w", localProvider, constants.ErrInferenceProviderInvalid)
		}
		classes = append(classes, localProvider)
	}
	for _, class := range evaluation.ProviderClasses(variants, nil) {
		if constants.IsHostedInferenceProvider(class) {
			classes = append(classes, class)
		}
	}
	return classes, nil
}

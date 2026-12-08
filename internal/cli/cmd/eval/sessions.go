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
	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
)

// resolveOperatorTopology resolves the selected Inference session, which must
// serve every class in hostedClasses, and the Data fleet the selection names.
// A non-empty inferenceSessionID pins the Inference session.
func resolveOperatorTopology(cmd *cobra.Command, deps nativeEvalDeps, inferenceSessionID string, fleet evaluation.DataFleetSelection, hostedClasses []string) (evaluation.CampaignOperatorTopology, error) {
	gatewayDeps := deps.gatewayDeps()
	cfg, _, authContext, err := gatewayEvalEnvironment(cmd, gatewayDeps)
	if err != nil {
		return evaluation.CampaignOperatorTopology{}, err
	}
	operators, err := evalListOperators(cmd, gatewayDeps, cfg, authContext)
	if err != nil {
		return evaluation.CampaignOperatorTopology{}, err
	}
	return evaluation.ResolveCampaignOperatorTopology(operators, inferenceSessionID, fleet, hostedClasses)
}

func preflightModelProvenanceOperator(cmd *cobra.Command, deps nativeEvalDeps) error {
	gatewayDeps := deps.gatewayDeps()
	cfg, _, authContext, err := gatewayEvalEnvironment(cmd, gatewayDeps)
	if err != nil {
		return err
	}
	operators, err := evalListOperators(cmd, gatewayDeps, cfg, authContext)
	if err != nil {
		return err
	}
	if len(operatorcapability.ActiveProvenanceOperators(operators)) == 0 {
		return fmt.Errorf("model provenance required (start Gateway/Operator with --capabilities ...,provenance and --model-storage-root): %w", constants.ErrProvenanceOperatorNotFound)
	}
	return nil
}

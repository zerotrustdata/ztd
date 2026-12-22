// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"context"
	"time"

	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

func ReconcileVerifiedCampaignMirrorQueue(ctx context.Context, projectRoot string, reconciler *evaluation.CampaignMirrorReconciler, runTimeout time.Duration, force bool, progress evaluation.CampaignMirrorReconcileProgressFunc) (*evaluation.CampaignMirrorReconcileResult, error) {
	return reconciler.ReconcileAllVerifiedRunsFromStore(ctx, runTimeout, true, force, progress)
}

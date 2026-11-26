// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package agent

import (
	"context"
	"fmt"
	"io"
	"log/slog"

	"github.com/zerotrustdata/ztd/internal/cli/api"
	"github.com/zerotrustdata/ztd/internal/cli/auth"
	"github.com/zerotrustdata/ztd/internal/cli/config"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// EnsureAppIdentity enrolls the application identity a governed agent's stdio
// bridge runs as, unless it already holds a valid one. The authenticated owner
// CLI approves the enrollment in-line: under postures without L3 (doctrine,
// consensus) that needs no passkey, and under ratify and notary the owner
// decision suspends at L3 and prints the passkey approval URL while it waits.
// reason is recorded on the owner decision.
func EnsureAppIdentity(ctx context.Context, fileSvc fs.RuntimeFileService, cfg *config.Config, appName, reason string, out io.Writer) error {
	ownerClient, err := api.NewClient(fileSvc, cfg)
	if err != nil {
		return fmt.Errorf("%w: owner API client: %w", constants.ErrEnrollmentFailed, err)
	}
	appClient, err := auth.NewAppPlatformEnrollmentClient(appName, fileSvc, cfg, slog.Default(), auth.AppEnrollmentOptions{
		Approver: auth.OwnerAppEnrollmentApprover(ownerClient, reason),
	})
	if err != nil {
		return fmt.Errorf("%w: %w", constants.ErrEnrollmentFailed, err)
	}
	if appClient.HasValidIdentity() {
		return nil
	}
	_, _ = fmt.Fprintf(out, "[ztd] Enrolling application %q...\n", appName)
	if _, err := appClient.Enroll(ctx, out); err != nil {
		return fmt.Errorf("%w: failed to enroll agent app %q: %w", constants.ErrEnrollmentFailed, appName, err)
	}
	return nil
}

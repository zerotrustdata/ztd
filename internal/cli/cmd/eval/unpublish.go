// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/gwremote"
	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

type runUnpublishJSON struct {
	RunID         string `json:"run_id"`
	Archived      bool   `json:"archived"`
	UnpublishedAt string `json:"unpublished_at"`
}

func runsUnpublishCmd(deps nativeEvalDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "unpublish <run>",
		Short: "Withdraw one run from the public mirror and keep its evidence",
		Long: `Withdraw one run, active or archived, from the public mirror. The run and
its evidence stay in the runtime tree and the backups.

The run is first marked unpublished in its own directory. The Gateway then
withdraws the run's dataset from anonymous public mirror reads, prunes its
proof artifacts, and clears its publication state; the signed feed chain is
not rewritten.

Unpublishing is permanent. The mirror and the signed proof log never list a
withdrawn run again, so every publish path refuses an unpublished run: runs
publish and public restore of the run fail, runs publish --all and public
restore --queue skip it, resume --publish fails before it executes an
assignment, cancel --publish cancels the run and then fails, and verify
--publish saves the report and warns that publication was refused. A running
run cannot be unpublished; cancel it first. Unpublishing a run again repeats
the withdrawal.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			control, err := deps.runControl.process(fileSvc)
			if err != nil {
				return err
			}
			publication, err := gwremote.NewCampaignPublicationStateStore(fileSvc, cfg)
			if err != nil {
				return fmt.Errorf("evaluation: runs unpublish: %w", err)
			}
			report, err := evaluation.NewUnpublisher(fileSvc, leaseLiveness(control), publication, deps.now).UnpublishRun(cmd.Context(), args[0])
			if err != nil {
				return fmt.Errorf("evaluation: runs unpublish: %w", err)
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), runUnpublishJSON{
					RunID:         report.RunID,
					Archived:      report.Archived,
					UnpublishedAt: report.UnpublishedAt.Format(time.RFC3339),
				})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Unpublished run %s: withdrew it from the public mirror and kept its evidence\n", report.RunID)
			return err
		},
	}
}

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

	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

func compactEvalCmd(deps nativeEvalDeps) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "compact",
		Short: "Deduplicate scenario artifacts and compress existing sealed evaluation evidence",
		Long:  `Migrates legacy per-campaign scenario artifacts into the shared content-addressed pool and re-seals pre-existing uncompressed evaluation evidence files with compression before encryption.`,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			report, err := evaluation.CompactEvalStorage(shared.CommandContext(cmd), fileSvc, evaluation.EvalCompactOptions{
				DryRun: dryRun,
			})
			if err != nil {
				return err
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), report)
			}
			mode := "Compacted"
			if report.DryRun {
				mode = "Dry-run compaction"
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(),
				"%s evaluation storage:\n  Deduplicated scenario artifacts: %d (%d shared created)\n  Compressed sealed files: %d (already compressed: %d, skipped small: %d)\n  Bytes before: %d\n  Bytes after:  %d\n  Reclaimed:    %d bytes\n",
				mode,
				report.DeduplicatedFiles,
				report.SharedArtifactsCreated,
				report.CompressedFiles,
				report.AlreadyCompressedFiles,
				report.SkippedSmallFiles,
				report.BytesBefore,
				report.BytesAfter,
				report.BytesReclaimed,
			)
			return err
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Report what would be deduplicated and compressed without modifying files")
	return cmd
}

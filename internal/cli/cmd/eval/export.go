// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/shared"
	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/vault"
)

type evalExportJSON struct {
	BundlePath     string                      `json:"bundle_path"`
	BundleID       string                      `json:"bundle_id"`
	SourceDir      string                      `json:"source_dir"`
	SnapshotCount  int                         `json:"snapshot_count"`
	CreatedAt      string                      `json:"created_at"`
	FileCount      int                         `json:"file_count"`
	TotalBytes     int64                       `json:"total_bytes"`
	BundleBytes    int64                       `json:"bundle_bytes"`
	KeyFingerprint string                      `json:"key_fingerprint"`
	KeyFile        string                      `json:"key_file,omitempty"`
	Files          []evaluation.EvalBackupFile `json:"files"`
}

func exportEvalCmd(deps nativeEvalDeps) *cobra.Command {
	var (
		outputPath string
		keyFile    string
	)
	cmd := &cobra.Command{
		Use:   "export [snapshot-or-backup-dir]",
		Short: "Package evaluation backups into one encrypted bundle another Gateway can import",
		Long: `Package evaluation backup snapshots into one compressed, encrypted bundle that
another Gateway can import with ztd eval import.

A snapshot opens only with this host's key store. Export opens every file
with the key chain of the snapshot that holds it, compresses it, and seals it
under a new random bundle key. That bundle key is wrapped under a new 256-bit
transfer key. The transfer key is never written into the bundle: it is shown
once on the terminal in recovery key form, or written to a new owner-only
file named by --key-file. Without a terminal, --key-file is required. Keep the
key apart from the bundle; anyone who holds both can read the evidence.

Without [snapshot-or-backup-dir], every complete snapshot in eval/backups under
the project root is merged (newest snapshot wins for each file). Pass one
snapshot directory to export only that snapshot. The bundle is written to
--output (default: eval/exports/eval-export-<timestamp>.zip under the project
root); an existing directory gets a default-named bundle inside it. An
existing file is never replaced, and neither --output nor --key-file may be
inside .ztd/. Any file that does not open fails the export before a bundle
exists.

Take a fresh snapshot first with ztd eval backup to include the latest evidence.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			errOut := cmd.ErrOrStderr()
			if keyFile == "" && !writerIsTerminal(errOut) {
				return constants.ErrEvaluationExportKeyDeliveryRequired
			}
			source := defaultEvalBackupDir(cfg)
			if len(args) == 1 {
				source = args[0]
			}
			if outputPath == "" {
				outputPath = shared.DefaultEvalExportDir(cfg)
				if err := os.MkdirAll(outputPath, constants.PermDirPrivate); err != nil {
					return fmt.Errorf("evaluation: export: create %s: %w", outputPath, err)
				}
			}
			backup := evaluation.NewEvalBackup(fileSvc, deps.now).WithProgress(evalBackupProgressWriter(cmd.ErrOrStderr(), time.Now))
			deliver := func(key []byte, fingerprint string) error {
				if keyFile != "" {
					return backup.WriteExportKeyFile(keyFile, key)
				}
				return showEvalExportKey(errOut, key, fingerprint)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			report, err := backup.Export(ctx, source, outputPath, deliver)
			if err != nil {
				return err
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), evalExportJSON{
					BundlePath:     report.BundlePath,
					BundleID:       report.BundleID,
					SourceDir:      report.SourceDir,
					SnapshotCount:  report.Snapshots,
					CreatedAt:      report.CreatedAt.Format(time.RFC3339),
					FileCount:      len(report.Files),
					TotalBytes:     report.TotalBytes,
					BundleBytes:    report.BundleBytes,
					KeyFingerprint: report.KeyFingerprint,
					KeyFile:        keyFile,
					Files:          nonNilBackupFiles(report.Files),
				})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Exported %d file(s) (%d bytes) from %d snapshot(s) to %s (%d bytes), key fingerprint %s\nImport on the other Gateway with: ztd eval import %s\n",
				len(report.Files), report.TotalBytes, report.Snapshots, report.BundlePath, report.BundleBytes, report.KeyFingerprint, report.BundlePath)
			return err
		},
	}
	cmd.Flags().StringVar(&outputPath, "output", "", "Bundle file or existing directory outside .ztd/ (default: <project>/eval/exports)")
	cmd.Flags().StringVar(&keyFile, "key-file", "", "Write the transfer key to this new owner-only file outside .ztd/ instead of showing it")
	return cmd
}

func importEvalCmd(deps nativeEvalDeps) *cobra.Command {
	var (
		overwrite bool
		verify    bool
		keyFile   string
	)
	cmd := &cobra.Command{
		Use:   "import <bundle>",
		Short: "Import or verify an evaluation export bundle from another Gateway",
		Long: `Open a bundle written by ztd eval export with its transfer key and write the
evidence into .ztd/, sealed under this runtime's vault.

The transfer key is read from --key-file, or else from one line of standard
input (typed at the prompt or piped). It is never accepted as an argument. A
wrong key, an edited header or index, or a record that does not authenticate
or match its index fails the import before anything is written.

Files already present are skipped by default, leaving existing evidence
untouched. Pass --overwrite to replace existing files whose content differs
from the bundle. Pass --verify to open and check every record and report what
would change without writing anything.

Importing puts host evidence back; it does not rebuild the Gateway mirror.
After importing, run: ztd public restore --queue`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			key, err := readEvalImportKey(cmd, keyFile)
			if err != nil {
				return err
			}
			defer vault.SecureZero(key)
			backup := evaluation.NewEvalBackup(fileSvc, deps.now).WithProgress(evalBackupProgressWriter(cmd.ErrOrStderr(), time.Now))
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if verify {
				report, err := backup.VerifyImport(ctx, args[0], key)
				if err != nil {
					return fmt.Errorf("evaluation: import verify: %w", err)
				}
				if output.JSONEnabled(cmd) {
					return output.WriteJSON(cmd.OutOrStdout(), report)
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(),
					"Verified %d file(s) (%d bytes) from %d snapshot(s) in %s: %d would import, %d already identical, %d conflict(s) — %d campaign(s), %d run(s)\n",
					report.VerifiedFiles, report.VerifiedBytes, report.Snapshots, report.SnapshotDir,
					len(report.WouldRestore), len(report.Unchanged), len(report.Conflicts),
					report.Content.CampaignCount, report.Content.RunCount)
				return err
			}
			report, err := backup.Import(ctx, args[0], key, overwrite)
			if err != nil {
				return fmt.Errorf("evaluation: import: %w", err)
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), evalRestoreJSON{
					SnapshotDir:   report.SnapshotDir,
					SnapshotCount: report.Snapshots,
					Restored:      nonNilBackupFiles(report.Restored),
					Unchanged:     nonNilBackupFiles(report.Unchanged),
					Skipped:       nonNilBackupFiles(report.Skipped),
				})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Imported %d file(s) from %s (%d already identical, %d existing skipped)\n",
				len(report.Restored), report.SnapshotDir, len(report.Unchanged), len(report.Skipped))
			return err
		},
	}
	cmd.Flags().BoolVar(&overwrite, "overwrite", false, "Replace existing files whose content differs from the bundle")
	cmd.Flags().BoolVar(&verify, "verify", false, "Open and check every record and report what would change without writing to .ztd/")
	cmd.Flags().StringVar(&keyFile, "key-file", "", "Read the transfer key from this file instead of standard input")
	return cmd
}

// readEvalImportKey reads the transfer key from keyFile, or from one line of
// standard input, prompting on standard error when standard input is a terminal.
func readEvalImportKey(cmd *cobra.Command, keyFile string) ([]byte, error) {
	if keyFile != "" {
		f, err := os.Open(keyFile)
		if err != nil {
			return nil, fmt.Errorf("evaluation: import: key file: %w", err)
		}
		defer func() { _ = f.Close() }()
		return evaluation.ReadEvalExportKey(f)
	}
	in := cmd.InOrStdin()
	if keystore.ReaderIsTerminal(in) {
		_, _ = io.WriteString(cmd.ErrOrStderr(), "[ztd] Type the bundle's transfer key:\n")
	}
	return evaluation.ReadEvalExportKey(in)
}

// showEvalExportKey shows the transfer key once on the terminal.
func showEvalExportKey(out io.Writer, key []byte, fingerprint string) error {
	grouped, err := keystore.EncodeRecoveryKey(key)
	if err != nil {
		return err
	}
	defer vault.SecureZero(grouped)
	var display []byte
	display = append(display, "[ztd] Transfer key for this export bundle, shown once:\n\n    "...)
	display = append(display, grouped...)
	display = append(display, "\n\n[ztd] Fingerprint: "...)
	display = append(display, fingerprint...)
	display = append(display, "\n[ztd] ztd eval import asks for this key. Send it apart from the bundle; anyone with both can read the evidence.\n"...)
	display = append(display, "[ztd] ztd will not show it again, write it to disk, or log it. Clear your terminal scrollback once it is passed on.\n\n"...)
	_, err = out.Write(display)
	vault.SecureZero(display)
	return err
}

// writerIsTerminal reports whether out is an open terminal.
func writerIsTerminal(out io.Writer) bool {
	f, ok := out.(*os.File)
	return ok && keystore.ReaderIsTerminal(f)
}

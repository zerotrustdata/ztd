// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
	"github.com/zerotrustdata/ztd/internal/testutil"
)

// export writes a bundle of the fixture's backups into a new directory and
// returns the report and the transfer key the delivery received.
func (f *evalBackupFixture) export(t *testing.T) (*EvalExportReport, []byte) {
	t.Helper()
	var key []byte
	report, err := f.backup.Export(context.Background(), f.outRoot, testutil.TempDir(t), func(k []byte, fingerprint string) error {
		key = append([]byte(nil), k...)
		assert.NotEmpty(t, fingerprint)
		return nil
	})
	require.NoError(t, err)
	require.Len(t, key, 32)
	return report, key
}

// moveToNewGateway wipes the runtime and recreates it under a new OS key
// store, as a different Gateway host has: no snapshot key chain opens there.
func (f *evalBackupFixture) moveToNewGateway(t *testing.T) {
	t.Helper()
	f.wipeRuntime(t)
	f.keyring = keystoretest.NewMemoryKeyring()
	f.initRuntime(t)
}

func (f *evalBackupFixture) exists(t *testing.T, rel string) bool {
	t.Helper()
	ok, err := f.files.FileExists(context.Background(), rel)
	require.NoError(t, err)
	return ok
}

// rewriteBundle rewrites every entry of the bundle at path through edit.
func rewriteBundle(t *testing.T, path string, edit func(name string, data []byte) []byte) {
	t.Helper()
	reader, err := zip.OpenReader(path)
	require.NoError(t, err)
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range reader.File {
		rc, err := f.Open()
		require.NoError(t, err)
		data, err := io.ReadAll(rc)
		require.NoError(t, err)
		require.NoError(t, rc.Close())
		w, err := zw.CreateHeader(&zip.FileHeader{Name: f.Name, Method: zip.Store, Modified: f.Modified})
		require.NoError(t, err)
		_, err = w.Write(edit(f.Name, data))
		require.NoError(t, err)
	}
	require.NoError(t, reader.Close())
	require.NoError(t, zw.Close())
	require.NoError(t, os.WriteFile(path, out.Bytes(), constants.PermFilePrivate))
}

func flipLastByte(data []byte) []byte {
	edited := append([]byte(nil), data...)
	edited[len(edited)-1] ^= 0x01
	return edited
}

func TestEvalExport_ImportOnAnotherGateway(t *testing.T) {
	f := newEvalBackupFixture(t)
	backup := f.create(t)
	report, key := f.export(t)
	assert.Equal(t, reportPaths(backup.Files), reportPaths(report.Files))
	assert.Equal(t, 1, report.Snapshots)
	assert.True(t, strings.HasPrefix(filepath.Base(report.BundlePath), constants.EvaluationExportFilePrefix))
	assert.Equal(t, constants.EvaluationExportFileExtension, filepath.Ext(report.BundlePath))
	info, err := os.Stat(report.BundlePath)
	require.NoError(t, err)
	assert.Equal(t, report.BundleBytes, info.Size())

	f.moveToNewGateway(t)
	restored, err := f.backup.Import(context.Background(), report.BundlePath, key, false)

	require.NoError(t, err)
	assert.Equal(t, report.BundlePath, restored.SnapshotDir)
	assert.Equal(t, 1, restored.Snapshots)
	assert.Equal(t, reportPaths(report.Files), reportPaths(restored.Restored))
	assert.Equal(t, `{"run":1}`, f.read(t, backupRunReportPath))
	assert.Equal(t, `{"campaign":1}`, f.read(t, backupCampaignPath))
	assert.JSONEq(t, `{"variants":[]}`, f.read(t, backupInventoryPath))
	assert.Equal(t, "queued\n", f.read(t, backupQueueLogPath))
	assert.NotContains(t, string(f.stored(t, backupRunReportPath)), `{"run":1}`, "imported evidence is sealed under the new vault")

	again, err := f.backup.Import(context.Background(), report.BundlePath, key, false)

	require.NoError(t, err)
	assert.Empty(t, again.Restored)
	assert.Equal(t, reportPaths(report.Files), reportPaths(again.Unchanged))
}

func TestEvalExport_BundleCarriesNoPlaintext(t *testing.T) {
	f := newEvalBackupFixture(t)
	f.create(t)
	report, key := f.export(t)

	data, err := os.ReadFile(report.BundlePath)
	require.NoError(t, err)

	for _, plain := range []string{`{"run":1}`, `{"campaign":1}`, `{"variants":[]}`, "queued", backupCampaignPath} {
		assert.NotContains(t, string(data), plain)
	}
	assert.False(t, bytes.Contains(data, key), "the transfer key is never written into the bundle")
}

func TestEvalExport_ImportRejectsWrongKey(t *testing.T) {
	f := newEvalBackupFixture(t)
	f.create(t)
	report, key := f.export(t)
	f.moveToNewGateway(t)

	_, err := f.backup.Import(context.Background(), report.BundlePath, flipLastByte(key), false)

	require.ErrorIs(t, err, constants.ErrEvaluationExportKeyInvalid)
	assert.False(t, f.exists(t, backupCampaignPath))
}

func TestEvalExport_ImportRejectsTamperedBundle(t *testing.T) {
	for name, edit := range map[string]func(string, []byte) []byte{
		"record": func(name string, data []byte) []byte {
			if name == constants.EvaluationExportRecordsDir+"/000001" {
				return flipLastByte(data)
			}
			return data
		},
		"index": func(name string, data []byte) []byte {
			if name == constants.EvaluationExportIndexEntry {
				return flipLastByte(data)
			}
			return data
		},
		"header": func(name string, data []byte) []byte {
			if name == constants.EvaluationExportHeaderEntry {
				return bytes.Replace(data, []byte("12:00:00Z"), []byte("12:00:01Z"), 1)
			}
			return data
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newEvalBackupFixture(t)
			f.create(t)
			report, key := f.export(t)
			rewriteBundle(t, report.BundlePath, edit)
			f.moveToNewGateway(t)

			_, err := f.backup.Import(context.Background(), report.BundlePath, key, false)

			require.ErrorIs(t, err, constants.ErrEvaluationExportIntegrity)
			for _, rel := range []string{backupRunReportPath, backupCampaignPath, backupInventoryPath, backupQueueLogPath} {
				assert.False(t, f.exists(t, rel), "nothing is written from a tampered bundle: %s", rel)
			}
		})
	}
}

func TestEvalExport_VerifyImportWritesNothing(t *testing.T) {
	f := newEvalBackupFixture(t)
	f.create(t)
	report, key := f.export(t)
	f.moveToNewGateway(t)

	verified, err := f.backup.VerifyImport(context.Background(), report.BundlePath, key)

	require.NoError(t, err)
	assert.Equal(t, len(report.Files), verified.VerifiedFiles)
	assert.Equal(t, reportPaths(report.Files), reportPaths(verified.WouldRestore))
	assert.Empty(t, verified.Conflicts)
	assert.False(t, f.exists(t, backupCampaignPath))
}

func TestEvalExport_FailedKeyDeliveryLeavesNoBundle(t *testing.T) {
	f := newEvalBackupFixture(t)
	f.create(t)
	dir := testutil.TempDir(t)
	errDelivery := errors.New("terminal closed")

	_, err := f.backup.Export(context.Background(), f.outRoot, dir, func([]byte, string) error { return errDelivery })

	require.ErrorIs(t, err, errDelivery)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "a bundle whose key nobody holds is removed")
}

func TestEvalExport_RefusesExistingBundle(t *testing.T) {
	f := newEvalBackupFixture(t)
	f.create(t)
	target := filepath.Join(testutil.TempDir(t), "bundle.zip")
	require.NoError(t, os.WriteFile(target, []byte("keep"), constants.PermFilePrivate))
	delivered := false

	_, err := f.backup.Export(context.Background(), f.outRoot, target, func([]byte, string) error { delivered = true; return nil })

	require.ErrorIs(t, err, constants.ErrEvaluationExportDestinationExists)
	assert.False(t, delivered, "no key is handed out for a bundle that cannot be written")
	data, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "keep", string(data))
}

func TestEvalExport_RefusesDestinationInsideRuntime(t *testing.T) {
	f := newEvalBackupFixture(t)
	f.create(t)
	noDelivery := func([]byte, string) error { return nil }

	_, err := f.backup.Export(context.Background(), f.outRoot, f.files.Resolve("export.zip"), noDelivery)
	require.ErrorIs(t, err, constants.ErrEvaluationBackupDestinationInvalid)

	err = f.backup.WriteExportKeyFile(f.files.Resolve("export.key"), make([]byte, 32))
	require.ErrorIs(t, err, constants.ErrEvaluationBackupDestinationInvalid)
}

func TestEvalExport_NoSnapshotFails(t *testing.T) {
	f := newEvalBackupFixture(t)
	require.NoError(t, os.MkdirAll(f.outRoot, constants.PermDirPrivate))
	dir := testutil.TempDir(t)

	_, err := f.backup.Export(context.Background(), f.outRoot, dir, func([]byte, string) error { return nil })

	require.ErrorIs(t, err, constants.ErrEvaluationBackupNone)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestEvalExport_KeyFileRoundTrip(t *testing.T) {
	f := newEvalBackupFixture(t)
	f.create(t)
	report, key := f.export(t)
	keyPath := filepath.Join(testutil.TempDir(t), "transfer.key")

	require.NoError(t, f.backup.WriteExportKeyFile(keyPath, key))

	info, err := os.Stat(keyPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(constants.PermFilePrivate), info.Mode().Perm())
	require.ErrorIs(t, f.backup.WriteExportKeyFile(keyPath, key), constants.ErrEvaluationExportDestinationExists)

	keyFile, err := os.Open(keyPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = keyFile.Close() })
	read, err := ReadEvalExportKey(keyFile)
	require.NoError(t, err)
	assert.Equal(t, key, read)

	f.moveToNewGateway(t)
	_, err = f.backup.Import(context.Background(), report.BundlePath, read, false)
	require.NoError(t, err)
	assert.Equal(t, `{"campaign":1}`, f.read(t, backupCampaignPath))
}

func TestEvalExport_ReportsProgressForEveryFile(t *testing.T) {
	f := newEvalBackupFixture(t)
	f.create(t)
	var seen []EvalBackupProgress
	f.backup.WithProgress(func(p EvalBackupProgress) { seen = append(seen, p) })

	report, key := f.export(t)

	require.Len(t, seen, len(report.Files))
	for i, p := range seen {
		assert.Equal(t, EvalBackupPhaseExport, p.Phase)
		assert.Equal(t, i+1, p.Files)
		assert.Equal(t, len(report.Files), p.TotalFiles)
	}
	last := seen[len(seen)-1]
	assert.Equal(t, last.TotalBytes, last.Bytes)

	f.moveToNewGateway(t)
	seen = nil
	f.backup.WithProgress(func(p EvalBackupProgress) { seen = append(seen, p) })
	_, err := f.backup.Import(context.Background(), report.BundlePath, key, false)
	require.NoError(t, err)

	phases := map[EvalBackupPhase]int{}
	for _, p := range seen {
		phases[p.Phase] = p.Files
	}
	assert.Equal(t, map[EvalBackupPhase]int{EvalBackupPhaseCheck: len(report.Files), EvalBackupPhaseWrite: len(report.Files)}, phases)
}

func TestEvalExport_ReadKeyRejectsMalformedInput(t *testing.T) {
	_, err := ReadEvalExportKey(strings.NewReader("not-a-key\n"))

	assert.ErrorIs(t, err, constants.ErrEvaluationExportKeyInvalid)
}

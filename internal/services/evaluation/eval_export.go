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
	"compress/flate"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/keystore"
	"github.com/zerotrustdata/ztd/internal/services/vault"
)

// An evaluation export bundle is one zip file that carries evaluation evidence
// from one runtime to another. Snapshots cannot move as they are: their key
// chain opens only with the source host's OS key store. A bundle instead holds
// every file in plaintext form, compressed and then sealed under a fresh
// random bundle key, and carries that bundle key wrapped under a transfer key.
// The transfer key is shown once (or written to a key file the owner chose)
// and never stored in the bundle, so the bundle alone reveals nothing.
//
// Layout (every entry stored, not zip-compressed):
//
//	bundle.json      clear header: format, bundle id, transfer key fingerprint,
//	                 the wrapped bundle key, and the algorithms.
//	index            sealed: the path, size, and SHA-256 of each record's
//	                 plaintext. Its associated data binds the header digest, so
//	                 an edited header fails authentication.
//	records/NNNNNN   sealed: nonce || AES-256-GCM(deflate(plaintext)). Its
//	                 associated data binds the bundle id and entry name, so a
//	                 record cannot be moved within or between bundles.
//
// An import opens the bundle with the transfer key, authenticates the index,
// then restores through the same plan as a snapshot restore: every record is
// opened and checked before the first write, and sealed evidence is written
// through the evidence file service under the destination runtime vault.
const (
	evalExportFormat       = "ztd-eval-export"
	evalExportVersion      = 1
	evalExportAADPrefix    = "ztd-eval-export-v1|"
	evalExportKEKLabel     = "eval-export-kek-v1"
	evalExportKDF          = "hkdf-sha256"
	evalExportKeyWrap      = "aes-256-kw"
	evalExportCipher       = "aes-256-gcm"
	evalExportCompression  = "deflate"
	evalExportHeaderLimit  = 64 << 10
	evalExportBundleIDSize = 16
)

var evalExportRecordName = regexp.MustCompile(`^` + constants.EvaluationExportRecordsDir + `/[0-9]{6,}$`)

// evalExportHeader is the clear bundle.json entry.
type evalExportHeader struct {
	Format         string              `json:"format"`
	Version        int                 `json:"version"`
	BundleID       string              `json:"bundle_id"`
	CreatedAt      string              `json:"created_at"`
	KeyFingerprint string              `json:"key_fingerprint"`
	Key            evalExportKeyParams `json:"key"`
	Cipher         string              `json:"cipher"`
	Compression    string              `json:"compression"`
}

// evalExportKeyParams is the bundle key wrapped under a KEK derived from the
// transfer key.
type evalExportKeyParams struct {
	KDF     string `json:"kdf"`
	Wrap    string `json:"wrap"`
	Wrapped string `json:"wrapped"`
}

// evalExportIndex is the sealed index entry.
type evalExportIndex struct {
	Snapshots int                `json:"snapshots"`
	Records   []evalExportRecord `json:"records"`
}

// evalExportRecord names one record entry and the plaintext it opens to.
type evalExportRecord struct {
	Entry string `json:"entry"`
	EvalBackupFile
}

// EvalExportReport describes a written export bundle. Files carry the size and
// SHA-256 of each file's plaintext, the form the bundle verifies on import.
type EvalExportReport struct {
	BundlePath     string
	BundleID       string
	SourceDir      string
	Snapshots      int
	CreatedAt      time.Time
	Files          []EvalBackupFile
	TotalBytes     int64
	BundleBytes    int64
	KeyFingerprint string
}

// EvalExportKeyDelivery hands the transfer key to its owner before the bundle
// is committed. key is zeroed when Export returns, so it must not be retained.
// An error removes the bundle: a bundle whose key nobody holds is never left.
type EvalExportKeyDelivery func(key []byte, fingerprint string) error

// Export writes the evidence in source (a backup directory, merging every
// complete snapshot newest-wins, or one snapshot directory) to a new bundle at
// output. When output is an existing directory the bundle is named
// eval-export-<timestamp>.zip inside it. Every record is opened with its
// snapshot's key chain first, so a bundle never carries evidence that cannot
// be read, and deliver receives the transfer key before the bundle appears.
func (b *EvalBackup) Export(ctx context.Context, source, output string, deliver EvalExportKeyDelivery) (*EvalExportReport, error) {
	if deliver == nil {
		return nil, fmt.Errorf("evaluation: export: key delivery: %w", constants.ErrMissingRequiredField)
	}
	if b.evidence == nil {
		return nil, fmt.Errorf("evaluation: export: %w", constants.ErrEvaluationEvidenceVaultRequired)
	}
	createdAt := b.now().UTC()
	bundlePath, err := b.exportDestination(output, createdAt)
	if err != nil {
		return nil, err
	}
	held, err := b.sharedLock(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = held.Close() }()
	sourceDir, _, _, loaded, _, err := resolveSnapshotTarget(source)
	if err != nil {
		return nil, fmt.Errorf("evaluation: export: %w", err)
	}
	sources := mergeEvalBackupSources(loaded)
	if len(sources) == 0 {
		return nil, fmt.Errorf("evaluation: export: %w", constants.ErrEvaluationBackupEmpty)
	}

	transferKey, err := vault.GenerateDEK()
	if err != nil {
		return nil, fmt.Errorf("evaluation: export: transfer key: %w", err)
	}
	defer vault.SecureZero(transferKey)
	bundleKey, err := vault.GenerateDEK()
	if err != nil {
		return nil, fmt.Errorf("evaluation: export: bundle key: %w", err)
	}
	defer vault.SecureZero(bundleKey)
	header, err := newEvalExportHeader(transferKey, bundleKey, createdAt)
	if err != nil {
		return nil, err
	}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return nil, fmt.Errorf("evaluation: export: encode header: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(bundlePath), constants.PermDirPrivate); err != nil {
		return nil, fmt.Errorf("evaluation: export: create destination: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(bundlePath), constants.AtomicWriteTempPrefix+constants.EvaluationExportFilePrefix+"*")
	if err != nil {
		return nil, fmt.Errorf("evaluation: export: create bundle: %w", err)
	}
	committed := false
	defer func() {
		_ = tmp.Close()
		if !committed {
			_ = os.Remove(tmp.Name())
		}
	}()

	report := &EvalExportReport{
		BundlePath:     bundlePath,
		BundleID:       header.BundleID,
		SourceDir:      sourceDir,
		Snapshots:      len(loaded),
		CreatedAt:      createdAt,
		KeyFingerprint: header.KeyFingerprint,
	}
	zw := zip.NewWriter(tmp)
	if err := writeEvalExportEntry(zw, constants.EvaluationExportHeaderEntry, headerJSON, createdAt); err != nil {
		return nil, err
	}
	index := evalExportIndex{Snapshots: len(loaded), Records: make([]evalExportRecord, 0, len(sources))}
	tracker := b.track(EvalBackupPhaseExport, sources)
	err = b.sealEvalExportRecords(ctx, sources, bundleKey, header.BundleID, func(source evalBackupSource, record evalExportRecord, sealed []byte) error {
		if err := writeEvalExportEntry(zw, record.Entry, sealed, createdAt); err != nil {
			return err
		}
		index.Records = append(index.Records, record)
		report.Files = append(report.Files, record.EvalBackupFile)
		report.TotalBytes += record.Size
		tracker.add(source.file)
		return nil
	})
	if err != nil {
		return nil, err
	}
	indexJSON, err := json.Marshal(index)
	if err != nil {
		return nil, fmt.Errorf("evaluation: export: encode index: %w", err)
	}
	sealedIndex, err := sealEvalExportBlob(bundleKey, evalExportIndexAAD(header.BundleID, headerJSON), indexJSON)
	if err != nil {
		return nil, err
	}
	if err := writeEvalExportEntry(zw, constants.EvaluationExportIndexEntry, sealedIndex, createdAt); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("evaluation: export: finish bundle: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return nil, fmt.Errorf("evaluation: export: sync bundle: %w", err)
	}
	info, err := tmp.Stat()
	if err != nil {
		return nil, fmt.Errorf("evaluation: export: stat bundle: %w", err)
	}
	report.BundleBytes = info.Size()
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("evaluation: export: close bundle: %w", err)
	}

	if err := deliver(transferKey, header.KeyFingerprint); err != nil {
		return nil, fmt.Errorf("evaluation: export: deliver key: %w", err)
	}
	if _, err := os.Lstat(bundlePath); err == nil {
		return nil, fmt.Errorf("%w: %s", constants.ErrEvaluationExportDestinationExists, bundlePath)
	}
	if err := os.Rename(tmp.Name(), bundlePath); err != nil {
		return nil, fmt.Errorf("evaluation: export: commit bundle: %w", err)
	}
	committed = true
	return report, nil
}

// Import restores the evidence in an export bundle into the runtime tree,
// sealing every record under the runtime vault. Existing files are skipped by
// default; differing ones are replaced when overwrite is set. A wrong key, an
// edited header or index, or a record that does not authenticate or match its
// index changes nothing.
func (b *EvalBackup) Import(ctx context.Context, bundlePath string, transferKey []byte, overwrite bool) (*EvalRestoreReport, error) {
	held, err := b.sharedLock(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = held.Close() }()
	bundle, sources, err := openEvalExportBundle(bundlePath, transferKey)
	if err != nil {
		return nil, err
	}
	defer bundle.close()
	report, err := b.restoreSources(ctx, sources, overwrite)
	if err != nil {
		return nil, err
	}
	report.SnapshotDir = bundle.path
	report.Snapshots = bundle.snapshots
	return report, nil
}

// VerifyImport opens and checks every record in an export bundle and compares
// it with the runtime tree, without writing anything.
func (b *EvalBackup) VerifyImport(ctx context.Context, bundlePath string, transferKey []byte) (*EvalSnapshotVerifyReport, error) {
	held, err := b.sharedLock(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = held.Close() }()
	bundle, sources, err := openEvalExportBundle(bundlePath, transferKey)
	if err != nil {
		return nil, err
	}
	defer bundle.close()
	return b.verifySources(ctx, bundle.path, bundle.snapshots, sources, nil)
}

// WriteExportKeyFile writes the transfer key, in recovery key form, to a new
// owner-readable file outside the runtime directory. It never replaces a file.
func (b *EvalBackup) WriteExportKeyFile(keyPath string, transferKey []byte) error {
	abs, err := b.validateDestination(keyPath)
	if err != nil {
		return fmt.Errorf("evaluation: export key file: %w", err)
	}
	encoded, err := keystore.EncodeRecoveryKey(transferKey)
	if err != nil {
		return fmt.Errorf("evaluation: export key file: %w", err)
	}
	defer vault.SecureZero(encoded)
	if err := os.MkdirAll(filepath.Dir(abs), constants.PermDirPrivate); err != nil {
		return fmt.Errorf("evaluation: export key file: create directory: %w", err)
	}
	f, err := os.OpenFile(abs, os.O_WRONLY|os.O_CREATE|os.O_EXCL, constants.PermFilePrivate)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%w: %s", constants.ErrEvaluationExportDestinationExists, abs)
	}
	if err != nil {
		return fmt.Errorf("evaluation: export key file: %w", err)
	}
	line := append(encoded, '\n')
	_, writeErr := f.Write(line)
	vault.SecureZero(line)
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(abs)
		return fmt.Errorf("evaluation: export key file: write: %w", err)
	}
	return nil
}

// ReadEvalExportKey reads a transfer key in recovery key form from one line of
// in. The caller must SecureZero the result.
func ReadEvalExportKey(in io.Reader) ([]byte, error) {
	line, err := keystore.ReadRecoveryLine(in)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrEvaluationExportKeyInvalid, err)
	}
	defer vault.SecureZero(line)
	key, err := keystore.ParseRecoveryKey(line)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrEvaluationExportKeyInvalid, err)
	}
	return key, nil
}

// exportDestination resolves the bundle path, placing a default-named bundle
// inside output when output is an existing directory, and refuses a path
// inside the runtime directory or one that already exists.
func (b *EvalBackup) exportDestination(output string, createdAt time.Time) (string, error) {
	abs, err := b.validateDestination(output)
	if err != nil {
		return "", fmt.Errorf("evaluation: export: %w", err)
	}
	if info, err := os.Stat(abs); err == nil && info.IsDir() {
		name := constants.EvaluationExportFilePrefix + createdAt.Format(constants.EvaluationBackupTimestampLayout) + constants.EvaluationExportFileExtension
		abs = filepath.Join(abs, name)
	}
	if _, err := os.Lstat(abs); err == nil {
		return "", fmt.Errorf("%w: %s", constants.ErrEvaluationExportDestinationExists, abs)
	}
	return abs, nil
}

func newEvalExportHeader(transferKey, bundleKey []byte, createdAt time.Time) (*evalExportHeader, error) {
	id := make([]byte, evalExportBundleIDSize)
	if _, err := rand.Read(id); err != nil {
		return nil, fmt.Errorf("evaluation: export: bundle id: %w", err)
	}
	kek, err := vault.DeriveSubkey(transferKey, evalExportKEKLabel)
	if err != nil {
		return nil, fmt.Errorf("evaluation: export: derive key: %w", err)
	}
	defer vault.SecureZero(kek)
	wrapped, err := vault.AESKeyWrap(kek, bundleKey)
	if err != nil {
		return nil, fmt.Errorf("evaluation: export: wrap key: %w", err)
	}
	return &evalExportHeader{
		Format:         evalExportFormat,
		Version:        evalExportVersion,
		BundleID:       hex.EncodeToString(id),
		CreatedAt:      createdAt.Format(time.RFC3339),
		KeyFingerprint: keystore.RecoveryFingerprint(transferKey),
		Key:            evalExportKeyParams{KDF: evalExportKDF, Wrap: evalExportKeyWrap, Wrapped: base64.StdEncoding.EncodeToString(wrapped)},
		Cipher:         evalExportCipher,
		Compression:    evalExportCompression,
	}, nil
}

func writeEvalExportEntry(zw *zip.Writer, name string, data []byte, modified time.Time) error {
	w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: modified})
	if err != nil {
		return fmt.Errorf("evaluation: export: add %s: %w", name, err)
	}
	if _, err := w.Write(data); err != nil {
		return fmt.Errorf("evaluation: export: write %s: %w", name, err)
	}
	return nil
}

func evalExportRecordAAD(bundleID, entry string) []byte {
	return []byte(evalExportAADPrefix + bundleID + "|" + entry)
}

func evalExportIndexAAD(bundleID string, headerJSON []byte) []byte {
	sum := sha256.Sum256(headerJSON)
	return []byte(evalExportAADPrefix + bundleID + "|" + constants.EvaluationExportIndexEntry + "|" + hex.EncodeToString(sum[:]))
}

// sealEvalExportRecord compresses plaintext and seals it under the bundle key.
// evalExportSealed is one record a worker opened, compressed, and sealed.
type evalExportSealed struct {
	record evalExportRecord
	sealed []byte
	err    error
}

// sealEvalExportRecords opens, compresses, and seals every source on one
// worker per CPU and hands the results to emit in source order, from one
// goroutine. At most two results per worker are held at once, so memory
// stays near a few files. The first error stops every worker.
func (b *EvalBackup) sealEvalExportRecords(
	ctx context.Context,
	sources []evalBackupSource,
	bundleKey []byte,
	bundleID string,
	emit func(source evalBackupSource, record evalExportRecord, sealed []byte) error,
) error {
	// Every key chain is opened before the workers start, so they only read
	// the vault map. A vault opens records concurrently.
	vaults := make(map[string]EvidenceVault)
	for _, source := range sources {
		if _, sealed := sealedPathAAD(source.file.Path); !sealed || source.bundle != nil {
			continue
		}
		if _, err := b.keyChainVault(ctx, source.keyChain, vaults); err != nil {
			return fmt.Errorf("evaluation: export: %w", err)
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	workers := runtime.GOMAXPROCS(0)
	type job struct {
		index int
		out   chan evalExportSealed
	}
	jobs := make(chan job)
	ordered := make(chan chan evalExportSealed, 2*workers)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				j.out <- b.sealEvalExportSource(ctx, j.index, sources[j.index], bundleKey, bundleID, vaults)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(jobs)
		defer close(ordered)
		for i := range sources {
			out := make(chan evalExportSealed, 1)
			select {
			case ordered <- out:
			case <-ctx.Done():
				return
			}
			select {
			case jobs <- job{index: i, out: out}:
			case <-ctx.Done():
				return
			}
		}
	}()

	emitted := 0
	for out := range ordered {
		var result evalExportSealed
		select {
		case result = <-out:
		case <-ctx.Done():
			return ctx.Err()
		}
		if result.err != nil {
			return result.err
		}
		if err := emit(sources[emitted], result.record, result.sealed); err != nil {
			return err
		}
		emitted++
	}
	if emitted != len(sources) {
		return ctx.Err()
	}
	return nil
}

// sealEvalExportSource opens source with its snapshot's key chain, then
// compresses and seals it as the record at position index.
func (b *EvalBackup) sealEvalExportSource(ctx context.Context, index int, source evalBackupSource, bundleKey []byte, bundleID string, vaults map[string]EvidenceVault) evalExportSealed {
	if err := ctx.Err(); err != nil {
		return evalExportSealed{err: err}
	}
	content, err := b.restoreContent(ctx, source, vaults)
	if err != nil {
		return evalExportSealed{err: fmt.Errorf("evaluation: export: %w", err)}
	}
	record := evalExportRecord{
		Entry:          fmt.Sprintf("%s/%06d", constants.EvaluationExportRecordsDir, index+1),
		EvalBackupFile: EvalBackupFile{Path: source.file.Path, Size: int64(len(content.data)), SHA256: evalBackupDigest(content.data)},
	}
	sealed, err := sealEvalExportRecord(bundleKey, bundleID, record.Entry, content.data)
	if content.sealed {
		vault.SecureZero(content.data)
	}
	return evalExportSealed{record: record, sealed: sealed, err: err}
}

func sealEvalExportRecord(bundleKey []byte, bundleID, entry string, plaintext []byte) ([]byte, error) {
	var compressed bytes.Buffer
	fw, err := flate.NewWriter(&compressed, flate.DefaultCompression)
	if err != nil {
		return nil, fmt.Errorf("evaluation: export: compress %s: %w", entry, err)
	}
	if _, err := fw.Write(plaintext); err != nil {
		return nil, fmt.Errorf("evaluation: export: compress %s: %w", entry, err)
	}
	if err := fw.Close(); err != nil {
		return nil, fmt.Errorf("evaluation: export: compress %s: %w", entry, err)
	}
	defer vault.SecureZero(compressed.Bytes())
	return sealEvalExportBlob(bundleKey, evalExportRecordAAD(bundleID, entry), compressed.Bytes())
}

func sealEvalExportBlob(bundleKey, aad, plaintext []byte) ([]byte, error) {
	nonce, err := vault.GenerateNonce()
	if err != nil {
		return nil, fmt.Errorf("evaluation: export: nonce: %w", err)
	}
	ciphertext, err := vault.EncryptAESGCM(bundleKey, nonce, plaintext, aad)
	if err != nil {
		return nil, fmt.Errorf("evaluation: export: seal: %w", err)
	}
	return append(nonce, ciphertext...), nil
}

func openEvalExportBlob(bundleKey, aad, sealed []byte) ([]byte, error) {
	if len(sealed) < vault.NonceSize {
		return nil, constants.ErrEvaluationExportIntegrity
	}
	plaintext, err := vault.DecryptAESGCM(bundleKey, sealed[:vault.NonceSize], sealed[vault.NonceSize:], aad)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrEvaluationExportIntegrity, err)
	}
	return plaintext, nil
}

// evalExportBundle is an opened bundle: its unwrapped key and its entries.
type evalExportBundle struct {
	path      string
	bundleID  string
	snapshots int
	key       []byte
	reader    *zip.ReadCloser
	entries   map[string]*zip.File
}

func (e *evalExportBundle) close() {
	vault.SecureZero(e.key)
	_ = e.reader.Close()
}

// openEvalExportBundle opens a bundle with the transfer key, authenticates its
// index, and returns one restore source per record.
func openEvalExportBundle(bundlePath string, transferKey []byte) (*evalExportBundle, []evalBackupSource, error) {
	abs, err := filepath.Abs(bundlePath)
	if err != nil {
		return nil, nil, fmt.Errorf("evaluation: import: resolve bundle: %w", err)
	}
	reader, err := zip.OpenReader(abs)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %s: %w", constants.ErrEvaluationExportBundleInvalid, abs, err)
	}
	bundle := &evalExportBundle{path: abs, reader: reader, entries: make(map[string]*zip.File, len(reader.File))}
	sources, err := bundle.load(transferKey)
	if err != nil {
		bundle.close()
		return nil, nil, err
	}
	return bundle, sources, nil
}

func (e *evalExportBundle) load(transferKey []byte) ([]evalBackupSource, error) {
	for _, f := range e.reader.File {
		if _, dup := e.entries[f.Name]; dup {
			return nil, fmt.Errorf("%w: duplicate entry %q", constants.ErrEvaluationExportBundleInvalid, f.Name)
		}
		e.entries[f.Name] = f
	}
	headerJSON, err := e.readEntry(constants.EvaluationExportHeaderEntry, evalExportHeaderLimit)
	if err != nil {
		return nil, err
	}
	var header evalExportHeader
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		return nil, fmt.Errorf("%w: header: %w", constants.ErrEvaluationExportBundleInvalid, err)
	}
	if header.Format != evalExportFormat || header.Version != evalExportVersion || header.Cipher != evalExportCipher ||
		header.Compression != evalExportCompression || header.Key.KDF != evalExportKDF || header.Key.Wrap != evalExportKeyWrap {
		return nil, fmt.Errorf("%w: unsupported format %q version %d", constants.ErrEvaluationExportBundleInvalid, header.Format, header.Version)
	}
	if id, err := hex.DecodeString(header.BundleID); err != nil || len(id) != evalExportBundleIDSize {
		return nil, fmt.Errorf("%w: bundle id", constants.ErrEvaluationExportBundleInvalid)
	}
	e.bundleID = header.BundleID
	if len(transferKey) != vault.KeySize || keystore.RecoveryFingerprint(transferKey) != header.KeyFingerprint {
		return nil, fmt.Errorf("%w: bundle key fingerprint is %s", constants.ErrEvaluationExportKeyInvalid, header.KeyFingerprint)
	}
	wrapped, err := base64.StdEncoding.DecodeString(header.Key.Wrapped)
	if err != nil {
		return nil, fmt.Errorf("%w: wrapped key: %w", constants.ErrEvaluationExportBundleInvalid, err)
	}
	kek, err := vault.DeriveSubkey(transferKey, evalExportKEKLabel)
	if err != nil {
		return nil, fmt.Errorf("evaluation: import: derive key: %w", err)
	}
	e.key, err = vault.AESKeyUnwrap(kek, wrapped)
	vault.SecureZero(kek)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", constants.ErrEvaluationExportKeyInvalid, err)
	}

	sealedIndex, err := e.readEntry(constants.EvaluationExportIndexEntry, -1)
	if err != nil {
		return nil, err
	}
	indexJSON, err := openEvalExportBlob(e.key, evalExportIndexAAD(header.BundleID, headerJSON), sealedIndex)
	if err != nil {
		return nil, fmt.Errorf("evaluation: import: index: %w", err)
	}
	var index evalExportIndex
	if err := json.Unmarshal(indexJSON, &index); err != nil {
		return nil, fmt.Errorf("%w: index: %w", constants.ErrEvaluationExportBundleInvalid, err)
	}
	e.snapshots = index.Snapshots
	paths := make(map[string]struct{}, len(index.Records))
	entries := make(map[string]struct{}, len(index.Records))
	sources := make([]evalBackupSource, 0, len(index.Records))
	for _, record := range index.Records {
		if err := validateEvalBackupEntry(record.EvalBackupFile); err != nil {
			return nil, fmt.Errorf("%w: %w", constants.ErrEvaluationExportBundleInvalid, err)
		}
		if _, dup := paths[record.Path]; dup {
			return nil, fmt.Errorf("%w: duplicate path %q", constants.ErrEvaluationExportBundleInvalid, record.Path)
		}
		if _, dup := entries[record.Entry]; dup || !evalExportRecordName.MatchString(record.Entry) {
			return nil, fmt.Errorf("%w: record entry %q", constants.ErrEvaluationExportBundleInvalid, record.Entry)
		}
		if _, ok := e.entries[record.Entry]; !ok {
			return nil, fmt.Errorf("%w: record entry %q is missing", constants.ErrEvaluationExportBundleInvalid, record.Entry)
		}
		paths[record.Path] = struct{}{}
		entries[record.Entry] = struct{}{}
		sources = append(sources, evalBackupSource{file: record.EvalBackupFile, bundle: e, entry: record.Entry})
	}
	return sources, nil
}

// readEntry reads a stored entry whole. limit bounds its size when positive.
func (e *evalExportBundle) readEntry(name string, limit int64) ([]byte, error) {
	f, ok := e.entries[name]
	if !ok {
		return nil, fmt.Errorf("%w: missing %s", constants.ErrEvaluationExportBundleInvalid, name)
	}
	size := f.UncompressedSize64
	if f.Method != zip.Store || size > uint64(1<<62) || (limit > 0 && size > uint64(limit)) {
		return nil, fmt.Errorf("%w: entry %s", constants.ErrEvaluationExportBundleInvalid, name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: open %s: %w", constants.ErrEvaluationExportBundleInvalid, name, err)
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, int64(size)+1))
	if err != nil || uint64(len(data)) != size {
		return nil, fmt.Errorf("%w: read %s: %w", constants.ErrEvaluationExportBundleInvalid, name, err)
	}
	return data, nil
}

// content opens one record and checks it against its index entry. The result
// is plaintext; a record under a sealed root is written through the evidence
// file service, sealing it under the runtime vault.
func (e *evalExportBundle) content(source evalBackupSource) (evalRestoreContent, error) {
	sealed, err := e.readEntry(source.entry, -1)
	if err != nil {
		return evalRestoreContent{}, err
	}
	compressed, err := openEvalExportBlob(e.key, evalExportRecordAAD(e.bundleID, source.entry), sealed)
	if err != nil {
		return evalRestoreContent{}, fmt.Errorf("evaluation: import: %s: %w", source.file.Path, err)
	}
	fr := flate.NewReader(bytes.NewReader(compressed))
	data, err := io.ReadAll(io.LimitReader(fr, source.file.Size+1))
	_ = fr.Close()
	vault.SecureZero(compressed)
	if err != nil || int64(len(data)) != source.file.Size || evalBackupDigest(data) != source.file.SHA256 {
		vault.SecureZero(data)
		return evalRestoreContent{}, fmt.Errorf("evaluation: import: %s: %w", source.file.Path, constants.ErrEvaluationExportIntegrity)
	}
	_, sealedRoot := sealedPathAAD(source.file.Path)
	return evalRestoreContent{data: data, sealed: sealedRoot}, nil
}

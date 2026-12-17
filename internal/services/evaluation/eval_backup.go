// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// evalBackupManifestVersion names the snapshot layout: a snapshot holds only
// its manifest; file content lives once per distinct digest in the sibling
// evalBackupObjectsDir, shared by every snapshot, and the manifest names the
// vault key chain that sealed the evidence it lists.
const (
	evalBackupManifestVersion = "3.0.0"
	evalBackupObjectsDir      = "objects"
)

// evalBackupConflictSample bounds how many conflicting paths a restore error names.
const evalBackupConflictSample = 5

// EvalBackupFile is one file captured in a backup snapshot. Path is runtime-relative.
type EvalBackupFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// EvalBackupManifest is the integrity record written last into a snapshot. A
// snapshot directory without one is incomplete and is never restored. KeyChain
// lists the runtime vault key chain the evidence in Files was sealed under, so
// the snapshot stays readable after the runtime tree, and the vault in it, is
// wiped and recreated.
type EvalBackupManifest struct {
	SchemaVersion string           `json:"schema_version"`
	CreatedAt     string           `json:"created_at"`
	Files         []EvalBackupFile `json:"files"`
	KeyChain      []EvalBackupFile `json:"key_chain"`
}

// EvalBackupReport describes a completed backup.
type EvalBackupReport struct {
	SnapshotDir string
	CreatedAt   time.Time
	Files       []EvalBackupFile
	KeyChain    []EvalBackupFile
	TotalBytes  int64
	// Unchanged is set by CreateIfChanged when the evidence matched the newest
	// existing snapshot, in which case SnapshotDir names that snapshot and
	// nothing new was kept.
	Unchanged bool
}

// EvalRestoreReport describes a completed restore.
type EvalRestoreReport struct {
	// SnapshotDir is the restored snapshot, or the backup directory when every
	// snapshot was merged by RestoreAll.
	SnapshotDir string
	// Snapshots counts the snapshots the restored file set was drawn from.
	Snapshots int
	Restored  []EvalBackupFile
	Unchanged []EvalBackupFile
	Skipped   []EvalBackupFile
}

// evalBackupSource is one file to restore, where its verified content is
// read from, and the key chain of the snapshot it came from.
type evalBackupSource struct {
	file     EvalBackupFile
	payload  string
	keyChain *evalBackupKeyChain
	// bundle and entry locate a record in an opened export bundle. A bundle
	// source has no payload or key chain: the bundle key opens it.
	bundle *evalExportBundle
	entry  string
}

// evalBackupKeyChain is the vault key chain one snapshot recorded. id names
// its content, so snapshots taken under the same vault open it once.
type evalBackupKeyChain struct {
	id         string
	backupRoot string
	files      []EvalBackupFile
}

// EvalBackup copies evaluation evidence between the runtime tree and a plain
// directory outside it. Runtime I/O goes through the file service; the
// snapshot side is ordinary host storage, not runtime state.
//
// Evidence under .ztd/data/eval/ is encrypted at rest with the runtime vault.
// A snapshot carries it in that form together with the vault key chain that
// sealed it (the vault header, the vault key sealed under the master key, and
// the key store's sealed master key blob where it keeps one), all ciphertext,
// so no plaintext leaves the runtime. A snapshot authenticates every sealed
// record under the runtime vault before listing it, so its key chain opens
// everything it lists, and fails rather than carry one it cannot open. A
// restore opens each snapshot's vault from its key chain with the OS key store
// (or the user's SSH key), which outlives the runtime tree, and writes the
// evidence back through the evidence file service, sealing it under the
// current runtime vault. A snapshot whose key chain the key store cannot open
// restores nothing.
//
// Snapshots and restores hold the runtime's backup lock shared, so any number
// run at once. Purging deleted evidence holds it exclusively, so a snapshot
// never captures evidence that is being deleted and never references an
// object the purge removes.
type EvalBackup struct {
	fileSvc  fs.RuntimeFileService
	evidence *evidenceFiles
	now      func() time.Time
	progress func(EvalBackupProgress)
}

// EvalBackupPhase names the pass an EvalBackupProgress reports on.
type EvalBackupPhase string

const (
	// EvalBackupPhaseExport opens, compresses, and seals each file into an
	// export bundle.
	EvalBackupPhaseExport EvalBackupPhase = "export"
	// EvalBackupPhaseCheck opens each file of a snapshot or bundle and compares
	// it with the runtime tree, before anything is written.
	EvalBackupPhaseCheck EvalBackupPhase = "check"
	// EvalBackupPhaseWrite writes each file into the runtime tree.
	EvalBackupPhaseWrite EvalBackupPhase = "write"
)

// EvalBackupProgress reports how far one pass over a set of files has got.
// Bytes count the stored size of the files done.
type EvalBackupProgress struct {
	Phase      EvalBackupPhase
	Files      int
	TotalFiles int
	Bytes      int64
	TotalBytes int64
}

// NewEvalBackup returns a backup over fileSvc. Snapshots read the stored
// ciphertext beneath it; restores need it to be the evidence file service.
func NewEvalBackup(fileSvc fs.RuntimeFileService, now func() time.Time) *EvalBackup {
	evidence, _ := fileSvc.(*evidenceFiles)
	return &EvalBackup{fileSvc: SealedFiles(fileSvc), evidence: evidence, now: now}
}

// WithProgress has export, import, and restore report each file they finish
// to fn, from one goroutine at a time, and returns b.
func (b *EvalBackup) WithProgress(fn func(EvalBackupProgress)) *EvalBackup {
	b.progress = fn
	return b
}

// evalBackupTracker counts one pass over a set of files for the progress
// callback.
type evalBackupTracker struct {
	fn   func(EvalBackupProgress)
	done EvalBackupProgress
}

func (b *EvalBackup) track(phase EvalBackupPhase, sources []evalBackupSource) *evalBackupTracker {
	t := &evalBackupTracker{fn: b.progress, done: EvalBackupProgress{Phase: phase, TotalFiles: len(sources)}}
	for _, source := range sources {
		t.done.TotalBytes += source.file.Size
	}
	return t
}

func (t *evalBackupTracker) add(file EvalBackupFile) {
	if t.fn == nil {
		return
	}
	t.done.Files++
	t.done.Bytes += file.Size
	t.fn(t.done)
}

// evalBackupRoots are the runtime-relative trees a backup covers: run and
// campaign evidence, and the rollout queue with the frozen model inventory.
func evalBackupRoots() []string {
	return []string{constants.EvaluationDataPath, constants.EvaluationDirname}
}

// evalBackupKeyChainPaths are the runtime-relative vault key chain files a
// snapshot records, in manifest order. The sealed master key blobs exist only
// for the key stores that keep one in the secrets directory.
func evalBackupKeyChainPaths() []string {
	return []string{constants.VaultHeaderRelPath, constants.VaultKeyRelPath, constants.MasterKeyDPAPIRelPath, constants.MasterKeySSHAgentRelPath}
}

// evalBackupKeyChainRequired are the key chain files without which no key
// store can open the vault that sealed a snapshot's evidence.
func evalBackupKeyChainRequired() []string {
	return []string{constants.VaultHeaderRelPath, constants.VaultKeyRelPath}
}

// evalBackupTransient reports process-local state that must not be carried
// across a wipe: a restored lease would make a dead run look held. A run's
// query index is a derived cache keyed to file stamps a restore rewrites, so
// it is rebuilt rather than carried.
func evalBackupTransient(relPath string) bool {
	base := path.Base(relPath)
	switch base {
	case constants.EvaluationRunLeaseFilename, constants.EvaluationActiveRunFilename, constants.EvaluationBackupLockFilename, constants.EvaluationRolloutQueueLockFilename, constants.EvaluationRunQueryIndexFilename:
		return true
	}
	// An atomic-write temp file is an in-flight or interrupted write, not
	// evidence; an interrupted one is empty or torn ciphertext.
	return strings.HasPrefix(base, constants.AtomicWriteTempPrefix)
}

// Create writes a new timestamped snapshot under outputDir and returns it.
// File content is stored once per digest beneath outputDir/objects, so only
// files the backup directory has not seen before are copied.
func (b *EvalBackup) Create(ctx context.Context, outputDir string) (*EvalBackupReport, error) {
	destRoot, err := b.validateDestination(outputDir)
	if err != nil {
		return nil, err
	}
	held, err := b.sharedLock(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = held.Close() }()
	report, err := b.capture(ctx, destRoot)
	if err != nil {
		return nil, err
	}
	return b.commitSnapshot(ctx, destRoot, report)
}

// CreateIfChanged is Create for repeated automatic use: when the evidence is
// identical to the newest complete snapshot in outputDir, no snapshot is
// written and the report names the existing one with Unchanged set.
func (b *EvalBackup) CreateIfChanged(ctx context.Context, outputDir string) (*EvalBackupReport, error) {
	destRoot, err := b.validateDestination(outputDir)
	if err != nil {
		return nil, err
	}
	held, err := b.sharedLock(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = held.Close() }()
	previousDir, err := LatestEvalBackupSnapshot(destRoot)
	if err != nil && !errors.Is(err, constants.ErrEvaluationBackupNone) {
		return nil, err
	}
	report, err := b.capture(ctx, destRoot)
	if err != nil {
		return nil, err
	}
	if previousDir != "" {
		previous, err := readEvalBackupManifest(previousDir)
		if err != nil {
			return nil, err
		}
		if evalBackupSameFiles(previous.Files, report.Files) && evalBackupSameFiles(previous.KeyChain, report.KeyChain) {
			report.SnapshotDir = previousDir
			report.Unchanged = true
			return report, nil
		}
	}
	return b.commitSnapshot(ctx, destRoot, report)
}

// capture reads the evidence and stores any content the object store lacks.
// It writes no snapshot, so an unchanged tree costs reads and hashes only.
func (b *EvalBackup) capture(ctx context.Context, destRoot string) (*EvalBackupReport, error) {
	relPaths, err := b.collect(ctx)
	if err != nil {
		return nil, err
	}
	if len(relPaths) == 0 {
		return nil, constants.ErrEvaluationBackupEmpty
	}
	if err := os.MkdirAll(destRoot, constants.PermDirPrivate); err != nil {
		return nil, fmt.Errorf("evaluation: backup: create destination: %w", err)
	}
	report := &EvalBackupReport{CreatedAt: b.now().UTC()}
	var unopenable []string
	for _, relPath := range relPaths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := b.fileSvc.ReadFile(ctx, relPath)
		if err != nil {
			return nil, fmt.Errorf("evaluation: backup: read %s: %w", relPath, err)
		}
		if err := b.authenticateSealed(relPath, data); errors.Is(err, constants.ErrEvaluationEvidenceDecryptFailed) {
			unopenable = append(unopenable, relPath)
			continue
		} else if err != nil {
			return nil, fmt.Errorf("evaluation: backup: %w", err)
		}
		file := EvalBackupFile{Path: relPath, Size: int64(len(data)), SHA256: evalBackupDigest(data)}
		if err := storeEvalBackupObject(destRoot, file, data); err != nil {
			return nil, err
		}
		report.Files = append(report.Files, file)
		report.TotalBytes += file.Size
	}
	if len(unopenable) > 0 {
		return nil, fmt.Errorf("evaluation: backup: %d file(s) do not authenticate under the runtime vault (%s); delete the runs or campaigns that hold them: %w",
			len(unopenable), evalBackupPathSample(unopenable), constants.ErrEvaluationEvidenceDecryptFailed)
	}
	report.KeyChain, err = b.captureKeyChain(ctx, destRoot)
	if err != nil {
		return nil, err
	}
	if err := validateEvalBackupKeyChain(report.Files, report.KeyChain); err != nil {
		return nil, fmt.Errorf("evaluation: backup: %w", err)
	}
	return report, nil
}

// authenticateSealed checks that a file under a sealed root opens under the
// runtime vault, whose key chain the snapshot records, so every snapshot can
// open everything it lists. Files outside the sealed roots pass as stored.
func (b *EvalBackup) authenticateSealed(relPath string, data []byte) error {
	aad, sealed := sealedPathAAD(relPath)
	if !sealed {
		return nil
	}
	if b.evidence == nil {
		return constants.ErrEvaluationEvidenceVaultRequired
	}
	v, err := b.evidence.vaultFor()
	if err != nil {
		return err
	}
	if _, err := unsealEvidencePayload(v, data, aad); err != nil {
		return fmt.Errorf("%w: %s: %w", constants.ErrEvaluationEvidenceDecryptFailed, relPath, err)
	}
	return nil
}

// captureKeyChain stores the runtime vault key chain beside the evidence. The
// files are copied as stored: a wrapped header and sealed keys.
func (b *EvalBackup) captureKeyChain(ctx context.Context, destRoot string) ([]EvalBackupFile, error) {
	var chain []EvalBackupFile
	for _, relPath := range evalBackupKeyChainPaths() {
		data, err := b.fileSvc.ReadFile(ctx, relPath)
		if errors.Is(err, constants.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("evaluation: backup: read %s: %w", relPath, err)
		}
		file := EvalBackupFile{Path: relPath, Size: int64(len(data)), SHA256: evalBackupDigest(data)}
		if err := storeEvalBackupObject(destRoot, file, data); err != nil {
			return nil, err
		}
		chain = append(chain, file)
	}
	return chain, nil
}

// commitSnapshot reserves a snapshot directory and writes its manifest last,
// so a directory without one is an interrupted backup that is never restored.
func (b *EvalBackup) commitSnapshot(ctx context.Context, destRoot string, report *EvalBackupReport) (*EvalBackupReport, error) {
	snapshotBase := filepath.Join(destRoot, constants.EvaluationBackupDirPrefix+report.CreatedAt.Format(constants.EvaluationBackupTimestampLayout))
	snapshotDir := snapshotBase
	// Reserve each name atomically so simultaneous and same-second backups
	// cannot overwrite one another. Keep the unsuffixed name for the first.
	for sequence := 1; ; sequence++ {
		err := os.Mkdir(snapshotDir, constants.PermDirPrivate)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("evaluation: backup: create snapshot directory: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		snapshotDir = fmt.Sprintf("%s-%06d", snapshotBase, sequence)
	}
	manifest, err := json.Marshal(EvalBackupManifest{
		SchemaVersion: evalBackupManifestVersion,
		CreatedAt:     report.CreatedAt.Format(time.RFC3339),
		Files:         report.Files,
		KeyChain:      report.KeyChain,
	})
	if err == nil {
		err = os.WriteFile(filepath.Join(snapshotDir, constants.EvaluationBackupManifestFilename), manifest, constants.PermFilePrivate)
	}
	if err != nil {
		// The directory was created by this call, so removing it cannot touch prior backups.
		_ = os.RemoveAll(snapshotDir)
		return nil, fmt.Errorf("evaluation: backup: write manifest: %w", err)
	}
	report.SnapshotDir = snapshotDir
	return report, nil
}

// sharedLock holds the runtime's backup lock for a snapshot or a restore. It
// fails only while a delete holds the lock to purge the backups.
func (b *EvalBackup) sharedLock(ctx context.Context) (io.Closer, error) {
	held, err := b.fileSvc.TryLockShared(ctx, constants.EvaluationBackupLockRelPath, constants.PermFilePrivate)
	if errors.Is(err, constants.ErrRuntimeFileLocked) {
		return nil, fmt.Errorf("evaluation: backup: an evaluation delete is purging the backups; retry when it finishes: %w", err)
	}
	if err != nil {
		return nil, fmt.Errorf("evaluation: backup: lock: %w", err)
	}
	return held, nil
}

// exclusiveLock holds the runtime's backup lock for purging deleted evidence.
// It fails while any snapshot or restore holds the lock.
func (b *EvalBackup) exclusiveLock(ctx context.Context) (io.Closer, error) {
	held, err := b.fileSvc.TryLock(ctx, constants.EvaluationBackupLockRelPath, constants.PermFilePrivate)
	if errors.Is(err, constants.ErrRuntimeFileLocked) {
		return nil, fmt.Errorf("evaluation: backup: a backup or restore is in progress; retry when it finishes: %w", err)
	}
	if err != nil {
		return nil, fmt.Errorf("evaluation: backup: lock: %w", err)
	}
	return held, nil
}

// EvalBackupPurgeReport describes what purging deleted evidence removes from a
// backup directory.
type EvalBackupPurgeReport struct {
	// Files counts the manifest entries removed across all snapshots.
	Files int
	// Snapshots counts the snapshots rewritten, or removed when nothing else
	// remained in them.
	Snapshots int
	// Objects counts the stored contents that only removed entries referenced.
	Objects int
}

// evalBackupPurge is a planned removal of evidence from every complete
// snapshot in a backup directory. It is planned and applied under the
// exclusive backup lock, so the plan cannot go stale in between.
type evalBackupPurge struct {
	backupRoot string
	snapshots  []evalBackupSnapshotPurge
	orphaned   []string
	report     EvalBackupPurgeReport
}

// evalBackupSnapshotPurge is one snapshot's share of a purge: its manifest
// with only the kept files, and the files removed from it.
type evalBackupSnapshotPurge struct {
	dir      string
	manifest EvalBackupManifest
	dropped  []EvalBackupFile
}

// planEvalBackupPurge plans removing every file at or beneath the
// runtime-relative relPaths from each complete snapshot in backupDir. An
// object only those files reference is removed; content another snapshot or
// file still lists is kept. A directory with no snapshots has nothing to purge.
func planEvalBackupPurge(backupDir string, relPaths []string) (*evalBackupPurge, error) {
	roots := make([]string, 0, len(relPaths))
	for _, relPath := range relPaths {
		root := path.Clean(filepath.ToSlash(relPath))
		if !evalBackupBeneathRoots(root) {
			return nil, fmt.Errorf("%w: %q", constants.ErrEvaluationBackupPurgePathInvalid, relPath)
		}
		roots = append(roots, root)
	}
	plan := &evalBackupPurge{}
	loaded, _, err := loadEvalBackupSnapshots(backupDir)
	if errors.Is(err, constants.ErrEvaluationBackupNone) {
		return plan, nil
	}
	if err != nil {
		return nil, err
	}
	plan.backupRoot = filepath.Dir(loaded[0].dir)
	referenced := make(map[string]struct{})
	candidates := make(map[string]struct{})
	for _, snap := range loaded {
		manifest := snap.manifest
		entry := evalBackupSnapshotPurge{dir: snap.dir, manifest: *manifest}
		entry.manifest.Files = nil
		for _, file := range manifest.Files {
			if evalBackupPathUnder(file.Path, roots) {
				entry.dropped = append(entry.dropped, file)
				candidates[file.SHA256] = struct{}{}
				continue
			}
			entry.manifest.Files = append(entry.manifest.Files, file)
		}
		if len(entry.dropped) > 0 && !evalBackupHasCampaignFiles(entry.manifest.Files) {
			kept := make([]EvalBackupFile, 0, len(entry.manifest.Files))
			for _, file := range entry.manifest.Files {
				if evalBackupPathUnder(file.Path, []string{constants.EvaluationScenarioArtifactsPath}) {
					entry.dropped = append(entry.dropped, file)
					candidates[file.SHA256] = struct{}{}
					continue
				}
				kept = append(kept, file)
			}
			entry.manifest.Files = kept
		}
		for _, file := range entry.manifest.Files {
			referenced[file.SHA256] = struct{}{}
		}
		// A snapshot left with no evidence is removed, and its key chain with it.
		keyChainUse := referenced
		if len(entry.dropped) > 0 && len(entry.manifest.Files) == 0 {
			keyChainUse = candidates
		}
		for _, file := range manifest.KeyChain {
			keyChainUse[file.SHA256] = struct{}{}
		}
		if len(entry.dropped) == 0 {
			continue
		}
		plan.snapshots = append(plan.snapshots, entry)
		plan.report.Files += len(entry.dropped)
	}
	for sha := range candidates {
		if _, kept := referenced[sha]; !kept {
			plan.orphaned = append(plan.orphaned, sha)
		}
	}
	sort.Strings(plan.orphaned)
	plan.report.Snapshots = len(plan.snapshots)
	plan.report.Objects = len(plan.orphaned)
	return plan, nil
}

// apply rewrites each affected snapshot, then removes the orphaned objects.
// Manifests change first, so an interruption leaves at worst unreferenced
// content behind, never a manifest that names missing content.
func (p *evalBackupPurge) apply() error {
	for _, snapshot := range p.snapshots {
		if err := snapshot.rewrite(); err != nil {
			return err
		}
	}
	for _, sha := range p.orphaned {
		if err := os.Remove(evalBackupObjectPath(p.backupRoot, sha)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("evaluation: backup purge: remove object %s: %w", sha, err)
		}
	}
	return nil
}

// rewrite replaces the snapshot's manifest with one listing only the kept
// files. A snapshot with nothing kept is removed.
func (s evalBackupSnapshotPurge) rewrite() error {
	if len(s.manifest.Files) == 0 {
		if err := os.RemoveAll(s.dir); err != nil {
			return fmt.Errorf("evaluation: backup purge: remove snapshot %s: %w", s.dir, err)
		}
		return nil
	}
	if _, err := writeEvalBackupManifestAtomic(s.dir, s.manifest); err != nil {
		return fmt.Errorf("evaluation: backup purge: %w", err)
	}
	return nil
}

// writeEvalBackupManifestAtomic encodes manifest as compact JSON and replaces
// the manifest in snapshotDir via temp-file + rename, returning the written byte length.
func writeEvalBackupManifestAtomic(snapshotDir string, manifest EvalBackupManifest) (int64, error) {
	raw, err := json.Marshal(manifest)
	if err != nil {
		return 0, fmt.Errorf("encode manifest for %s: %w", snapshotDir, err)
	}
	temp, err := os.CreateTemp(snapshotDir, ".tmp-*")
	if err != nil {
		return 0, fmt.Errorf("rewrite manifest in %s: %w", snapshotDir, err)
	}
	tempName := temp.Name()
	_, err = temp.Write(raw)
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(tempName, constants.PermFilePrivate)
	}
	if err == nil {
		err = os.Rename(tempName, filepath.Join(snapshotDir, constants.EvaluationBackupManifestFilename))
	}
	if err != nil {
		_ = os.Remove(tempName)
		return 0, fmt.Errorf("rewrite manifest in %s: %w", snapshotDir, err)
	}
	return int64(len(raw)), nil
}

// evalBackupPathUnder reports whether relPath is one of roots or beneath one.
func evalBackupPathUnder(relPath string, roots []string) bool {
	for _, root := range roots {
		if relPath == root || strings.HasPrefix(relPath, root+"/") {
			return true
		}
	}
	return false
}

func evalBackupHasCampaignFiles(files []EvalBackupFile) bool {
	campaignRoots := []string{constants.EvaluationCampaignsPath, constants.EvaluationArchiveCampaignsPath}
	for _, file := range files {
		if evalBackupPathUnder(file.Path, campaignRoots) {
			return true
		}
	}
	return false
}

// evalBackupBeneathRoots reports whether a clean relative path lies strictly
// beneath one of the backup roots, so a purge can never take a whole tree.
func evalBackupBeneathRoots(relPath string) bool {
	if path.IsAbs(relPath) {
		return false
	}
	for _, root := range evalBackupRoots() {
		if rest, ok := strings.CutPrefix(relPath, root+"/"); ok && rest != "" {
			return true
		}
	}
	return false
}

// evalBackupObjectPath is where the content for sha lives in the object store
// shared by the snapshots in backupDir.
func evalBackupObjectPath(backupDir, sha string) string {
	return filepath.Join(backupDir, evalBackupObjectsDir, sha[:2], sha)
}

// storeEvalBackupObject writes data to the object store unless an object of
// the expected size is already there. Objects appear atomically (temp file,
// then rename), so a present object is always complete.
func storeEvalBackupObject(backupDir string, file EvalBackupFile, data []byte) error {
	target := evalBackupObjectPath(backupDir, file.SHA256)
	if info, err := os.Stat(target); err == nil && info.Size() == file.Size {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), constants.PermDirPrivate); err != nil {
		return fmt.Errorf("evaluation: backup: create object directory for %s: %w", file.Path, err)
	}
	temp, err := os.CreateTemp(filepath.Dir(target), ".tmp-*")
	if err != nil {
		return fmt.Errorf("evaluation: backup: store %s: %w", file.Path, err)
	}
	tempName := temp.Name()
	_, err = temp.Write(data)
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(tempName, constants.PermFilePrivate)
	}
	if err == nil {
		err = os.Rename(tempName, target)
	}
	if err != nil {
		_ = os.Remove(tempName)
		// Windows does not replace an existing file with Rename. Another
		// concurrent snapshot may have published this content-addressed object
		// after our initial Stat; in that case the desired result already exists.
		if info, statErr := os.Stat(target); statErr == nil && info.Size() == file.Size {
			return nil
		}
		return fmt.Errorf("evaluation: backup: store %s: %w", file.Path, err)
	}
	return nil
}

func evalBackupSameFiles(a, b []EvalBackupFile) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// LatestEvalBackupSnapshot returns the newest complete snapshot directory in
// backupDir. A snapshot without a valid manifest is an interrupted backup and
// is skipped. It returns ErrEvaluationBackupNone when there is no such snapshot.
func LatestEvalBackupSnapshot(backupDir string) (string, error) {
	abs, names, err := evalBackupSnapshotNames(backupDir)
	if err != nil {
		return "", err
	}
	for i := len(names) - 1; i >= 0; i-- {
		dir := filepath.Join(abs, names[i])
		if _, err := readEvalBackupManifest(dir); err == nil {
			return dir, nil
		}
	}
	return "", fmt.Errorf("%w: %s", constants.ErrEvaluationBackupNone, abs)
}

// loadedEvalSnapshot is a complete snapshot directory paired with its parsed
// manifest and the on-disk size of its manifest file.
type loadedEvalSnapshot struct {
	dir           string
	manifest      *EvalBackupManifest
	manifestBytes int64
}

// loadEvalBackupSnapshots scans backupDir once, returning all complete
// snapshots in creation order (oldest first) and any incomplete snapshot
// directories whose manifest is missing or invalid. It returns
// ErrEvaluationBackupNone when no complete snapshot exists.
func loadEvalBackupSnapshots(backupDir string) ([]loadedEvalSnapshot, []string, error) {
	abs, names, err := evalBackupSnapshotNames(backupDir)
	if err != nil {
		return nil, nil, err
	}
	var complete []loadedEvalSnapshot
	var incomplete []string
	for _, name := range names {
		dir := filepath.Join(abs, name)
		manifestPath := filepath.Join(dir, constants.EvaluationBackupManifestFilename)
		info, statErr := os.Stat(manifestPath)
		manifest, err := readEvalBackupManifest(dir)
		if err != nil {
			incomplete = append(incomplete, dir)
			continue
		}
		var manifestBytes int64
		if statErr == nil {
			manifestBytes = info.Size()
		}
		complete = append(complete, loadedEvalSnapshot{
			dir:           dir,
			manifest:      manifest,
			manifestBytes: manifestBytes,
		})
	}
	if len(complete) == 0 {
		return nil, incomplete, fmt.Errorf("%w: %s", constants.ErrEvaluationBackupNone, abs)
	}
	return complete, incomplete, nil
}

// mergeEvalBackupSources returns the newest-wins union of sources across loaded
// snapshots, sorted by path.
func mergeEvalBackupSources(loaded []loadedEvalSnapshot) []evalBackupSource {
	merged := make(map[string]evalBackupSource)
	for _, snap := range loaded {
		for _, source := range snapshotSources(snap.dir, snap.manifest) {
			merged[source.file.Path] = source
		}
	}
	sources := make([]evalBackupSource, 0, len(merged))
	for _, source := range merged {
		sources = append(sources, source)
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].file.Path < sources[j].file.Path })
	return sources
}

// AllEvalBackupSnapshots returns all complete snapshot directories in backupDir,
// sorted oldest first (creation order). A snapshot without a valid manifest is
// an interrupted backup and is skipped. It returns ErrEvaluationBackupNone when
// there are no such snapshots.
func AllEvalBackupSnapshots(backupDir string) ([]string, error) {
	loaded, _, err := loadEvalBackupSnapshots(backupDir)
	if err != nil {
		return nil, err
	}
	snapshots := make([]string, 0, len(loaded))
	for _, snap := range loaded {
		snapshots = append(snapshots, snap.dir)
	}
	return snapshots, nil
}

// evalBackupSnapshotNames lists snapshot directory names oldest first. The
// timestamp layout is fixed-width UTC, so name order is creation order.
func evalBackupSnapshotNames(backupDir string) (string, []string, error) {
	abs, err := filepath.Abs(backupDir)
	if err != nil {
		return "", nil, fmt.Errorf("evaluation: backup: resolve directory: %w", err)
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil, fmt.Errorf("%w: %s", constants.ErrEvaluationBackupNone, abs)
		}
		return "", nil, fmt.Errorf("evaluation: backup: list %s: %w", abs, err)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), constants.EvaluationBackupDirPrefix) {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return abs, names, nil
}

// snapshotSources pairs each manifest entry with the object holding its
// content and the snapshot's key chain.
func snapshotSources(snapshotDir string, manifest *EvalBackupManifest) []evalBackupSource {
	backupRoot := filepath.Dir(snapshotDir)
	ids := make([]string, 0, len(manifest.KeyChain))
	for _, file := range manifest.KeyChain {
		ids = append(ids, file.Path+"="+file.SHA256)
	}
	chain := &evalBackupKeyChain{id: strings.Join(ids, ","), backupRoot: backupRoot, files: manifest.KeyChain}
	sources := make([]evalBackupSource, 0, len(manifest.Files))
	for _, file := range manifest.Files {
		sources = append(sources, evalBackupSource{file: file, payload: evalBackupObjectPath(backupRoot, file.SHA256), keyChain: chain})
	}
	return sources
}

// Restore restores one snapshot into the runtime tree. Existing files are
// skipped by default; differing ones are replaced when overwrite is set.
func (b *EvalBackup) Restore(ctx context.Context, snapshotDir string, overwrite bool) (*EvalRestoreReport, error) {
	snapshotDir, err := filepath.Abs(snapshotDir)
	if err != nil {
		return nil, fmt.Errorf("evaluation: restore: resolve snapshot directory: %w", err)
	}
	held, err := b.sharedLock(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = held.Close() }()
	manifest, err := readEvalBackupManifest(snapshotDir)
	if err != nil {
		return nil, err
	}
	report, err := b.restoreSources(ctx, snapshotSources(snapshotDir, manifest), overwrite)
	if err != nil {
		return nil, err
	}
	report.SnapshotDir = snapshotDir
	report.Snapshots = 1
	return report, nil
}

// RestoreAll restores every file any complete snapshot in backupDir recorded,
// taking each path from the newest snapshot that holds it. Evidence a later
// snapshot no longer lists (lost in a wipe after an older snapshot, say) is
// still recovered, and the work is one pass over the merged set rather than
// one restore per snapshot. Evidence removed by a Deleter is purged from the
// backups too, so it is never restored. Existing files are skipped by default;
// differing ones are replaced when overwrite is set.
func (b *EvalBackup) RestoreAll(ctx context.Context, backupDir string, overwrite bool) (*EvalRestoreReport, error) {
	held, err := b.sharedLock(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = held.Close() }()
	loaded, _, err := loadEvalBackupSnapshots(backupDir)
	if err != nil {
		return nil, err
	}
	sources := mergeEvalBackupSources(loaded)
	report, err := b.restoreSources(ctx, sources, overwrite)
	if err != nil {
		return nil, err
	}
	report.SnapshotDir = filepath.Dir(loaded[0].dir)
	report.Snapshots = len(loaded)
	return report, nil
}

// evalRestorePlan holds the verified classification of sources against the
// runtime tree before any write takes place.
type evalRestorePlan struct {
	wouldRestore []evalBackupSource
	unchanged    []EvalBackupFile
	conflicts    []evalBackupSource
	totalBytes   int64
}

// planRestoreSources reads, hash-checks, and opens every source under its
// snapshot's key chain, then compares the verified content against the runtime
// tree without writing anything.
func (b *EvalBackup) planRestoreSources(ctx context.Context, sources []evalBackupSource, vaults map[string]EvidenceVault) (*evalRestorePlan, error) {
	if b.evidence == nil {
		return nil, fmt.Errorf("evaluation: restore: %w", constants.ErrEvaluationEvidenceVaultRequired)
	}
	plan := &evalRestorePlan{}
	var unopenable []string
	tracker := b.track(EvalBackupPhaseCheck, sources)
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		content, err := b.restoreContent(ctx, source, vaults)
		if errors.Is(err, constants.ErrEvaluationBackupEvidenceUnopenable) {
			unopenable = append(unopenable, source.file.Path)
			tracker.add(source.file)
			continue
		}
		if err != nil {
			return nil, err
		}
		plan.totalBytes += source.file.Size
		same, exists, err := b.matchesExisting(ctx, source.file.Path, content)
		if err != nil {
			return nil, err
		}
		switch {
		case exists && same:
			plan.unchanged = append(plan.unchanged, source.file)
		case exists:
			plan.conflicts = append(plan.conflicts, source)
		default:
			plan.wouldRestore = append(plan.wouldRestore, source)
		}
		tracker.add(source.file)
	}
	if len(unopenable) > 0 {
		return nil, fmt.Errorf("evaluation: restore: %d file(s) do not authenticate under the key chain of the snapshot that holds them (%s); delete the runs or campaigns that hold them: %w",
			len(unopenable), evalBackupPathSample(unopenable), constants.ErrEvaluationBackupEvidenceUnopenable)
	}
	return plan, nil
}

// restoreSources writes the sources into the runtime tree as the runtime held
// them: every record under a sealed root is opened with its snapshot's vault
// and written through the evidence file service, sealing it under the runtime
// vault whatever vault the snapshot was taken under; files outside the sealed
// roots are written back byte for byte. Content is read, verified against its
// digest, and opened one file at a time, so memory stays near one file. Every
// source is read and opened before the first write, so a corrupt backup, a key
// chain the key store cannot open, or a record its key chain does not
// authenticate changes nothing.
func (b *EvalBackup) restoreSources(ctx context.Context, sources []evalBackupSource, overwrite bool) (*EvalRestoreReport, error) {
	vaults := make(map[string]EvidenceVault)
	plan, err := b.planRestoreSources(ctx, sources, vaults)
	if err != nil {
		return nil, err
	}
	pending := make([]evalBackupSource, 0, len(plan.wouldRestore)+len(plan.conflicts))
	pending = append(pending, plan.wouldRestore...)
	report := &EvalRestoreReport{
		Unchanged: plan.unchanged,
	}
	if overwrite {
		pending = append(pending, plan.conflicts...)
		sort.Slice(pending, func(i, j int) bool { return pending[i].file.Path < pending[j].file.Path })
	} else if len(plan.conflicts) > 0 {
		for _, source := range plan.conflicts {
			report.Skipped = append(report.Skipped, source.file)
		}
		sort.Slice(report.Skipped, func(i, j int) bool { return report.Skipped[i].Path < report.Skipped[j].Path })
	}
	tracker := b.track(EvalBackupPhaseWrite, pending)
	for _, source := range pending {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		content, err := b.restoreContent(ctx, source, vaults)
		if err != nil {
			return nil, err
		}
		if err := content.files(b).WriteFile(ctx, source.file.Path, content.data, constants.PermFilePrivate); err != nil {
			return nil, fmt.Errorf("evaluation: restore: write %s: %w", source.file.Path, err)
		}
		report.Restored = append(report.Restored, source.file)
		tracker.add(source.file)
	}
	return report, nil
}

// evalRestoreContent is one file's content as a restore writes it: data is
// plaintext for a sealed record and the stored bytes otherwise.
type evalRestoreContent struct {
	data   []byte
	sealed bool
}

// files is the file service that writes and reads the content: the evidence
// file service seals a record, and the stored form is written as is.
func (c evalRestoreContent) files(b *EvalBackup) fs.RuntimeFileService {
	if c.sealed {
		return b.evidence
	}
	return b.fileSvc
}

// restoreContent returns a source's verified content. A file under a sealed
// root is opened with its snapshot's vault; one that vault cannot authenticate
// is ErrEvaluationBackupEvidenceUnopenable, never restored as stored.
func (b *EvalBackup) restoreContent(ctx context.Context, source evalBackupSource, vaults map[string]EvidenceVault) (evalRestoreContent, error) {
	if source.bundle != nil {
		return source.bundle.content(source)
	}
	data, err := readVerifiedEvalBackupPayload(source.file, source.payload)
	if err != nil {
		return evalRestoreContent{}, err
	}
	aad, sealedRoot := sealedPathAAD(source.file.Path)
	if !sealedRoot {
		return evalRestoreContent{data: data}, nil
	}
	v, err := b.keyChainVault(ctx, source.keyChain, vaults)
	if err != nil {
		return evalRestoreContent{}, err
	}
	plaintext, err := unsealEvidencePayload(v, data, aad)
	if err != nil {
		return evalRestoreContent{}, fmt.Errorf("%w: %s: %w", constants.ErrEvaluationBackupEvidenceUnopenable, source.file.Path, err)
	}
	return evalRestoreContent{data: plaintext, sealed: true}, nil
}

// keyChainVault opens the vault a snapshot's key chain holds, once per
// distinct key chain.
func (b *EvalBackup) keyChainVault(ctx context.Context, chain *evalBackupKeyChain, vaults map[string]EvidenceVault) (EvidenceVault, error) {
	if v, ok := vaults[chain.id]; ok {
		return v, nil
	}
	files := make(map[string][]byte, len(chain.files))
	for _, file := range chain.files {
		data, err := readVerifiedEvalBackupPayload(file, evalBackupObjectPath(chain.backupRoot, file.SHA256))
		if err != nil {
			return nil, err
		}
		files[file.Path] = data
	}
	v, err := b.evidence.openKeyChain(ctx, files)
	if err != nil {
		return nil, fmt.Errorf("evaluation: restore: %w", err)
	}
	vaults[chain.id] = v
	return v, nil
}

func readVerifiedEvalBackupPayload(file EvalBackupFile, payload string) ([]byte, error) {
	data, err := os.ReadFile(payload)
	if err != nil {
		return nil, fmt.Errorf("evaluation: restore: read %s: %w", file.Path, err)
	}
	if int64(len(data)) != file.Size || evalBackupDigest(data) != file.SHA256 {
		return nil, fmt.Errorf("evaluation: restore: %s: %w", file.Path, constants.ErrEvaluationBackupIntegrity)
	}
	return data, nil
}

// matchesExisting compares the runtime file at relPath with the content a
// restore would write, read the same way the restore writes it. A sealed
// record the runtime vault cannot open differs.
func (b *EvalBackup) matchesExisting(ctx context.Context, relPath string, want evalRestoreContent) (same, exists bool, err error) {
	files := want.files(b)
	exists, err = files.FileExists(ctx, relPath)
	if err != nil {
		return false, false, fmt.Errorf("evaluation: restore: check %s: %w", relPath, err)
	}
	if !exists {
		return false, false, nil
	}
	current, err := files.ReadFile(ctx, relPath)
	if errors.Is(err, constants.ErrEvaluationEvidenceDecryptFailed) {
		return false, true, nil
	}
	if err != nil {
		return false, true, fmt.Errorf("evaluation: restore: read existing %s: %w", relPath, err)
	}
	return bytes.Equal(current, want.data), true, nil
}

// evalBackupPathSample names the first evalBackupConflictSample paths and
// counts the rest.
func evalBackupPathSample(paths []string) string {
	names := paths[:min(len(paths), evalBackupConflictSample)]
	if extra := len(paths) - len(names); extra > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(names, ", "), extra)
	}
	return strings.Join(names, ", ")
}

// collect lists every runtime-relative file under the backup roots, sorted.
func (b *EvalBackup) collect(ctx context.Context) ([]string, error) {
	seen := make(map[string]struct{})
	var files []string
	for _, root := range evalBackupRoots() {
		if err := b.walk(ctx, root, func(relPath string) {
			if _, dup := seen[relPath]; dup {
				return
			}
			seen[relPath] = struct{}{}
			files = append(files, relPath)
		}); err != nil {
			return nil, err
		}
	}
	sort.Strings(files)
	return files, nil
}

func (b *EvalBackup) walk(ctx context.Context, relDir string, visit func(string)) error {
	entries, err := b.fileSvc.ReadDir(ctx, relDir)
	if err != nil {
		if errors.Is(err, constants.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("evaluation: backup: list %s: %w", relDir, err)
	}
	for _, entry := range entries {
		relPath := path.Join(relDir, entry.Name())
		switch {
		case entry.IsDir():
			if err := b.walk(ctx, relPath, visit); err != nil {
				return err
			}
		case entry.Type().IsRegular():
			if !evalBackupTransient(relPath) {
				visit(relPath)
			}
		default:
			return fmt.Errorf("evaluation: backup: %s: %w", relPath, constants.ErrEvaluationBackupUnsupportedEntry)
		}
	}
	return nil
}

// validateDestination resolves outputDir to an absolute path and rejects any
// location inside the runtime directory, where a wipe or the backup's own
// source walk would reach it.
func (b *EvalBackup) validateDestination(outputDir string) (string, error) {
	if strings.TrimSpace(outputDir) == "" {
		return "", fmt.Errorf("%w: empty path", constants.ErrEvaluationBackupDestinationInvalid)
	}
	abs, err := filepath.Abs(outputDir)
	if err != nil {
		return "", fmt.Errorf("evaluation: backup: resolve destination: %w", err)
	}
	runtimeDir := b.fileSvc.Resolve("")
	if evalBackupWithin(runtimeDir, abs) || evalBackupWithin(evalBackupResolveExisting(runtimeDir), evalBackupResolveExisting(abs)) {
		return "", fmt.Errorf("%w: %s", constants.ErrEvaluationBackupDestinationInvalid, abs)
	}
	return abs, nil
}

func evalBackupWithin(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// evalBackupResolveExisting resolves symlinks in the longest existing prefix of
// p, so a not-yet-created destination beneath a symlinked directory still resolves.
func evalBackupResolveExisting(p string) string {
	remainder := ""
	for current := p; ; {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			return filepath.Join(resolved, remainder)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return p
		}
		remainder = filepath.Join(filepath.Base(current), remainder)
		current = parent
	}
}

func readEvalBackupManifest(snapshotDir string) (*EvalBackupManifest, error) {
	raw, err := os.ReadFile(filepath.Join(snapshotDir, constants.EvaluationBackupManifestFilename))
	if err != nil {
		return nil, fmt.Errorf("evaluation: restore: read manifest in %s: %w: %w", snapshotDir, constants.ErrEvaluationBackupManifestInvalid, err)
	}
	var manifest EvalBackupManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("evaluation: restore: decode manifest: %w: %w", constants.ErrEvaluationBackupManifestInvalid, err)
	}
	if manifest.SchemaVersion != evalBackupManifestVersion {
		return nil, fmt.Errorf("evaluation: restore: manifest schema %q: %w", manifest.SchemaVersion, constants.ErrEvaluationBackupManifestInvalid)
	}
	seen := make(map[string]struct{}, len(manifest.Files))
	for _, file := range manifest.Files {
		if err := validateEvalBackupEntry(file); err != nil {
			return nil, err
		}
		if _, dup := seen[file.Path]; dup {
			return nil, fmt.Errorf("evaluation: restore: duplicate manifest path %q: %w", file.Path, constants.ErrEvaluationBackupManifestInvalid)
		}
		seen[file.Path] = struct{}{}
	}
	if err := validateEvalBackupKeyChain(manifest.Files, manifest.KeyChain); err != nil {
		return nil, fmt.Errorf("evaluation: restore: %s: %w", snapshotDir, err)
	}
	return &manifest, nil
}

// validateEvalBackupKeyChain confines key chain entries to the vault key chain
// files, and requires the files that open the vault when any listed evidence
// is sealed.
func validateEvalBackupKeyChain(files, chain []EvalBackupFile) error {
	present := make(map[string]struct{}, len(chain))
	for _, file := range chain {
		if !slices.Contains(evalBackupKeyChainPaths(), file.Path) {
			return fmt.Errorf("key chain path %q is not a vault key chain file: %w", file.Path, constants.ErrEvaluationBackupManifestInvalid)
		}
		if _, dup := present[file.Path]; dup {
			return fmt.Errorf("duplicate key chain path %q: %w", file.Path, constants.ErrEvaluationBackupManifestInvalid)
		}
		if file.Size < 0 || len(file.SHA256) != sha256.Size*2 {
			return fmt.Errorf("key chain entry %q has an invalid size or digest: %w", file.Path, constants.ErrEvaluationBackupManifestInvalid)
		}
		present[file.Path] = struct{}{}
	}
	sealed := slices.ContainsFunc(files, func(file EvalBackupFile) bool {
		_, ok := sealedPathAAD(file.Path)
		return ok
	})
	if !sealed {
		return nil
	}
	for _, required := range evalBackupKeyChainRequired() {
		if _, ok := present[required]; !ok {
			return fmt.Errorf("%w: %s", constants.ErrEvaluationBackupKeyChainMissing, required)
		}
	}
	return nil
}

// validateEvalBackupEntry confines a manifest path to the backup roots so a
// tampered manifest cannot direct a write elsewhere in the runtime tree.
func validateEvalBackupEntry(file EvalBackupFile) error {
	if cleaned := path.Clean(file.Path); cleaned != file.Path || path.IsAbs(file.Path) || file.Path == "." {
		return fmt.Errorf("evaluation: restore: manifest path %q is not a clean relative path: %w", file.Path, constants.ErrEvaluationBackupManifestInvalid)
	}
	inRoot := false
	for _, root := range evalBackupRoots() {
		if strings.HasPrefix(file.Path, root+"/") {
			inRoot = true
			break
		}
	}
	if !inRoot || evalBackupTransient(file.Path) {
		return fmt.Errorf("evaluation: restore: manifest path %q is outside the evaluation evidence trees: %w", file.Path, constants.ErrEvaluationBackupManifestInvalid)
	}
	if file.Size < 0 || len(file.SHA256) != sha256.Size*2 {
		return fmt.Errorf("evaluation: restore: manifest entry %q has an invalid size or digest: %w", file.Path, constants.ErrEvaluationBackupManifestInvalid)
	}
	return nil
}

func evalBackupDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

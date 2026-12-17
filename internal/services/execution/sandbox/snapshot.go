// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	svcfs "github.com/zerotrustdata/ztd/internal/services/fs"
)

const maxSnapshotFileBytes = 64 * 1024 * 1024

// SnapshotFileEntry records one workspace file's mode and SHA-256 digest.
type SnapshotFileEntry struct {
	RelPath string      `json:"rel_path"`
	Mode    os.FileMode `json:"mode"`
	SHA256  string      `json:"sha256"`
	Size    int64       `json:"size"`
}

// WorkspaceDiff summarizes all mutations observed since a WorkspaceSnapshot was captured.
type WorkspaceDiff struct {
	BeforeSHA256 string   `json:"before_sha256"`
	AfterSHA256  string   `json:"after_sha256"`
	Added        []string `json:"added,omitempty"`
	Modified     []string `json:"modified,omitempty"`
	Deleted      []string `json:"deleted,omitempty"`
}

// WorkspaceSnapshot captures a deterministic workspace manifest and stores
// pristine file backups inside .ztd/tmp/ via RuntimeFileService (INV-FS-11)
// so any sandboxed task can be audited via Diff() or atomically rolled back.
type WorkspaceSnapshot struct {
	workspaceDir string
	backupRelDir string
	fileSvc      svcfs.RuntimeFileService
	files        map[string]SnapshotFileEntry
	dirs         map[string]struct{}
	manifestHash string
}

func isExcludedRuntimeDir(name string) bool {
	return name == constants.RuntimeDirname
}

// readRegularFromRoot opens rel strictly inside root (never following symlinks
// outside root) and reads up to maxSnapshotFileBytes.
func readRegularFromRoot(root *os.Root, rel string) ([]byte, os.FileInfo, error) {
	f, err := root.Open(rel)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%w: non-regular file %q", constants.ErrSandboxSnapshotFailed, rel)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSnapshotFileBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > maxSnapshotFileBytes {
		return nil, nil, fmt.Errorf("%w: file %q exceeds %d byte snapshot limit", constants.ErrSandboxSnapshotFailed, rel, maxSnapshotFileBytes)
	}
	return data, info, nil
}

// CaptureWorkspaceSnapshot snapshots all non-.ztd regular files under workspaceDir.
func CaptureWorkspaceSnapshot(ctx context.Context, fileSvc svcfs.RuntimeFileService, workspaceDir string) (*WorkspaceSnapshot, error) {
	if fileSvc == nil {
		return nil, fmt.Errorf("%w: runtime file service is nil", constants.ErrFileServiceInit)
	}
	absWS, err := filepath.Abs(workspaceDir)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve workspace: %w", constants.ErrSandboxSnapshotFailed, err)
	}

	root, err := os.OpenRoot(absWS)
	if err != nil {
		return nil, fmt.Errorf("%w: open workspace root: %w", constants.ErrSandboxSnapshotFailed, err)
	}
	defer func() { _ = root.Close() }()

	backupRel, err := fileSvc.MkdirTemp(ctx, "ws-snap-*")
	if err != nil {
		return nil, fmt.Errorf("%w: create scratch dir: %w", constants.ErrSandboxSnapshotFailed, err)
	}

	entries := make(map[string]SnapshotFileEntry)
	dirs := make(map[string]struct{})
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		if rel == "." {
			return nil
		}
		if isExcludedRuntimeDir(d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			dirs[rel] = struct{}{}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, info, err := readRegularFromRoot(root, rel)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		digest := hex.EncodeToString(sum[:])

		entries[rel] = SnapshotFileEntry{
			RelPath: rel,
			Mode:    info.Mode().Perm(),
			SHA256:  digest,
			Size:    int64(len(data)),
		}

		dstRel := path.Join(backupRel, rel)
		if parent := path.Dir(dstRel); parent != "." {
			if err := fileSvc.MkdirAll(ctx, parent, constants.PermDirPrivate); err != nil {
				return err
			}
		}
		return fileSvc.WriteFile(ctx, dstRel, data, constants.PermFilePrivate)
	})
	if err != nil {
		_ = fileSvc.RemoveAll(ctx, backupRel)
		return nil, fmt.Errorf("%w: walk workspace: %w", constants.ErrSandboxSnapshotFailed, err)
	}

	manifestHash, err := hashSnapshotMap(entries)
	if err != nil {
		_ = fileSvc.RemoveAll(ctx, backupRel)
		return nil, err
	}

	return &WorkspaceSnapshot{
		workspaceDir: absWS,
		backupRelDir: backupRel,
		fileSvc:      fileSvc,
		files:        entries,
		dirs:         dirs,
		manifestHash: manifestHash,
	}, nil
}

// ManifestSHA256 returns the deterministic SHA-256 of the captured workspace state.
func (s *WorkspaceSnapshot) ManifestSHA256() string {
	return s.manifestHash
}

// Diff compares the current workspace files against the captured snapshot.
func (s *WorkspaceSnapshot) Diff() (WorkspaceDiff, error) {
	return s.DiffContext(context.Background())
}

// DiffContext compares the current workspace files against the captured snapshot
// with context cancellation support.
func (s *WorkspaceSnapshot) DiffContext(ctx context.Context) (WorkspaceDiff, error) {
	current, _, _, err := scanWorkspaceRoot(ctx, s.workspaceDir)
	if err != nil {
		return WorkspaceDiff{}, err
	}
	afterHash, err := hashSnapshotMap(current)
	if err != nil {
		return WorkspaceDiff{}, err
	}

	diff := WorkspaceDiff{
		BeforeSHA256: s.manifestHash,
		AfterSHA256:  afterHash,
	}
	for rel, cur := range current {
		prev, existed := s.files[rel]
		if !existed {
			diff.Added = append(diff.Added, rel)
		} else if prev.SHA256 != cur.SHA256 || prev.Mode != cur.Mode {
			diff.Modified = append(diff.Modified, rel)
		}
	}
	for rel := range s.files {
		if _, exists := current[rel]; !exists {
			diff.Deleted = append(diff.Deleted, rel)
		}
	}
	sort.Strings(diff.Added)
	sort.Strings(diff.Modified)
	sort.Strings(diff.Deleted)
	return diff, nil
}

// Rollback restores the workspace to its exact bit-identical pre-snapshot state
// using root-scoped file operations (never following symlinks outside workspaceDir).
func (s *WorkspaceSnapshot) Rollback(ctx context.Context) error {
	current, nonRegular, currentDirs, err := scanWorkspaceRoot(ctx, s.workspaceDir)
	if err != nil {
		return err
	}

	root, err := os.OpenRoot(s.workspaceDir)
	if err != nil {
		return fmt.Errorf("%w: open workspace root: %w", constants.ErrSandboxSnapshotFailed, err)
	}
	defer func() { _ = root.Close() }()

	// 1. Remove any symlinks or special files planted after snapshot so they
	// cannot redirect subsequent writes or persist in the workspace.
	for _, rel := range nonRegular {
		if err := root.Remove(rel); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: remove non-regular %q: %w", constants.ErrSandboxSnapshotFailed, rel, err)
		}
	}

	// 2. Remove regular files added after snapshot.
	var added []string
	for rel := range current {
		if _, existed := s.files[rel]; !existed {
			added = append(added, rel)
		}
	}
	sort.Strings(added)
	for _, rel := range added {
		if err := root.Remove(rel); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: remove added %q: %w", constants.ErrSandboxSnapshotFailed, rel, err)
		}
	}

	// 3. Remove directories created after snapshot (deepest first).
	var addedDirs []string
	for _, dir := range currentDirs {
		if _, existed := s.dirs[dir]; !existed {
			addedDirs = append(addedDirs, dir)
		}
	}
	sort.Slice(addedDirs, func(i, j int) bool {
		if len(addedDirs[i]) != len(addedDirs[j]) {
			return len(addedDirs[i]) > len(addedDirs[j])
		}
		return addedDirs[i] > addedDirs[j]
	})
	for _, dir := range addedDirs {
		if err := root.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: remove added dir %q: %w", constants.ErrSandboxSnapshotFailed, dir, err)
		}
	}

	// 4. Restore modified and deleted files strictly inside root.
	var restore []string
	for rel, entry := range s.files {
		cur, exists := current[rel]
		if !exists || cur.SHA256 != entry.SHA256 || cur.Mode != entry.Mode {
			restore = append(restore, rel)
		}
	}
	sort.Strings(restore)
	for _, rel := range restore {
		if err := ctx.Err(); err != nil {
			return err
		}
		entry := s.files[rel]
		backupRel := path.Join(s.backupRelDir, rel)
		data, err := s.fileSvc.ReadFile(ctx, backupRel)
		if err != nil {
			return fmt.Errorf("%w: read backup %q: %w", constants.ErrSandboxSnapshotFailed, rel, err)
		}
		if parent := path.Dir(rel); parent != "." {
			if err := mkdirAllInRoot(root, parent, constants.PermDirPrivate); err != nil {
				return fmt.Errorf("%w: mkdir %q: %w", constants.ErrSandboxSnapshotFailed, rel, err)
			}
		}
		// Unlink first so read-only files or replaced entries are written cleanly
		// without following any symlink.
		if err := root.Remove(rel); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: unlink %q before restore: %w", constants.ErrSandboxSnapshotFailed, rel, err)
		}
		mode := entry.Mode
		if mode == 0 {
			mode = constants.PermFilePrivate
		}
		f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
		if err != nil {
			return fmt.Errorf("%w: restore %q: %w", constants.ErrSandboxSnapshotFailed, rel, err)
		}
		_, writeErr := f.Write(data)
		chmodErr := f.Chmod(mode)
		closeErr := f.Close()
		if writeErr != nil {
			return fmt.Errorf("%w: restore write %q: %w", constants.ErrSandboxSnapshotFailed, rel, writeErr)
		}
		if chmodErr != nil {
			return fmt.Errorf("%w: restore chmod %q: %w", constants.ErrSandboxSnapshotFailed, rel, chmodErr)
		}
		if closeErr != nil {
			return fmt.Errorf("%w: restore close %q: %w", constants.ErrSandboxSnapshotFailed, rel, closeErr)
		}
	}
	return nil
}

func mkdirAllInRoot(root *os.Root, relDir string, perm os.FileMode) error {
	parts := strings.Split(path.Clean(relDir), "/")
	cur := ""
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if cur == "" {
			cur = part
		} else {
			cur = cur + "/" + part
		}
		if err := root.Mkdir(cur, perm); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return nil
}

// Cleanup removes the temporary backup directory under .ztd/tmp/.
func (s *WorkspaceSnapshot) Cleanup(ctx context.Context) error {
	if s == nil || s.fileSvc == nil || strings.TrimSpace(s.backupRelDir) == "" {
		return nil
	}
	return s.fileSvc.RemoveAll(ctx, s.backupRelDir)
}

func scanWorkspaceRoot(ctx context.Context, absWS string) (map[string]SnapshotFileEntry, []string, []string, error) {
	root, err := os.OpenRoot(absWS)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: open workspace root: %w", constants.ErrSandboxSnapshotFailed, err)
	}
	defer func() { _ = root.Close() }()

	entries := make(map[string]SnapshotFileEntry)
	var nonRegular []string
	var dirs []string
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		if rel == "." {
			return nil
		}
		if isExcludedRuntimeDir(d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, rel)
			return nil
		}
		if !d.Type().IsRegular() {
			nonRegular = append(nonRegular, rel)
			return nil
		}
		data, info, err := readRegularFromRoot(root, rel)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		entries[rel] = SnapshotFileEntry{
			RelPath: rel,
			Mode:    info.Mode().Perm(),
			SHA256:  hex.EncodeToString(sum[:]),
			Size:    int64(len(data)),
		}
		return nil
	})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: scan workspace: %w", constants.ErrSandboxSnapshotFailed, err)
	}
	sort.Strings(nonRegular)
	sort.Strings(dirs)
	return entries, nonRegular, dirs, nil
}

func hashSnapshotMap(m map[string]SnapshotFileEntry) (string, error) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	ordered := make([]SnapshotFileEntry, 0, len(keys))
	for _, k := range keys {
		ordered = append(ordered, m[k])
	}
	raw, err := json.Marshal(ordered)
	if err != nil {
		return "", fmt.Errorf("%w: marshal manifest: %w", constants.ErrSandboxSnapshotFailed, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

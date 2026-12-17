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
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	svcfs "github.com/zerotrustdata/ztd/internal/services/fs"
)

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
	manifestHash string
}

func isExcludedRuntimeDir(name string) bool {
	return name == constants.RuntimeDirname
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

	backupRel, err := fileSvc.MkdirTemp(ctx, "ws-snap-*")
	if err != nil {
		return nil, fmt.Errorf("%w: create scratch dir: %w", constants.ErrSandboxSnapshotFailed, err)
	}

	entries := make(map[string]SnapshotFileEntry)
	err = filepath.WalkDir(absWS, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(absWS, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if isExcludedRuntimeDir(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		digest := hex.EncodeToString(sum[:])
		normRel := filepath.ToSlash(rel)

		entries[normRel] = SnapshotFileEntry{
			RelPath: normRel,
			Mode:    info.Mode().Perm(),
			SHA256:  digest,
			Size:    int64(len(data)),
		}

		dstRel := filepath.ToSlash(filepath.Join(backupRel, normRel))
		if parent := filepath.ToSlash(filepath.Dir(dstRel)); parent != "." {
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
		manifestHash: manifestHash,
	}, nil
}

// ManifestSHA256 returns the deterministic SHA-256 of the captured workspace state.
func (s *WorkspaceSnapshot) ManifestSHA256() string {
	return s.manifestHash
}

// Diff compares the current workspace files against the captured snapshot.
func (s *WorkspaceSnapshot) Diff() (WorkspaceDiff, error) {
	current, err := scanWorkspaceFiles(s.workspaceDir)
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
		} else if prev.SHA256 != cur.SHA256 {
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

// Rollback restores the workspace to its exact bit-identical pre-snapshot state.
func (s *WorkspaceSnapshot) Rollback(ctx context.Context) error {
	diff, err := s.Diff()
	if err != nil {
		return err
	}
	// Remove files added after snapshot.
	for _, rel := range diff.Added {
		target := filepath.Join(s.workspaceDir, filepath.FromSlash(rel))
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("%w: remove added %q: %w", constants.ErrSandboxSnapshotFailed, rel, err)
		}
	}
	// Restore modified and deleted files from .ztd/tmp/ backup.
	restore := append(append([]string(nil), diff.Modified...), diff.Deleted...)
	for _, rel := range restore {
		entry := s.files[rel]
		backupRel := filepath.ToSlash(filepath.Join(s.backupRelDir, rel))
		data, err := s.fileSvc.ReadFile(ctx, backupRel)
		if err != nil {
			return fmt.Errorf("%w: read backup %q: %w", constants.ErrSandboxSnapshotFailed, rel, err)
		}
		target := filepath.Join(s.workspaceDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), constants.PermDirPrivate); err != nil {
			return fmt.Errorf("%w: mkdir %q: %w", constants.ErrSandboxSnapshotFailed, rel, err)
		}
		mode := entry.Mode
		if mode == 0 {
			mode = constants.PermFilePrivate
		}
		if err := os.WriteFile(target, data, mode); err != nil {
			return fmt.Errorf("%w: restore %q: %w", constants.ErrSandboxSnapshotFailed, rel, err)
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

func scanWorkspaceFiles(absWS string) (map[string]SnapshotFileEntry, error) {
	entries := make(map[string]SnapshotFileEntry)
	err := filepath.WalkDir(absWS, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(absWS, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if isExcludedRuntimeDir(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		normRel := filepath.ToSlash(rel)
		entries[normRel] = SnapshotFileEntry{
			RelPath: normRel,
			Mode:    info.Mode().Perm(),
			SHA256:  hex.EncodeToString(sum[:]),
			Size:    int64(len(data)),
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: scan workspace: %w", constants.ErrSandboxSnapshotFailed, err)
	}
	return entries, nil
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

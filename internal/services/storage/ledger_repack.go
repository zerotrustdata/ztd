// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package storage

import (
	"context"
	"errors"
	"fmt"
	iofs "io/fs"
	"path/filepath"

	"github.com/go-git/go-git/v5"

	"github.com/zerotrustdata/ztd/internal/constants"
)

// DefaultLedgerRepackLooseThreshold is the minimum number of loose git objects
// in a ledger repository before maintenance repacks them into a packfile.
const DefaultLedgerRepackLooseThreshold = 1024

// RepackSession packs all loose git objects in one session's ledger repository
// (or the default files/ repository when operatorSessionID is empty) into a
// packfile and removes the superseded loose objects.
func (s *GitLedgerService) RepackSession(ctx context.Context, operatorSessionID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	repoPath, err := s.openSessionLedger(operatorSessionID)
	if err != nil {
		return err
	}
	return s.repackRepo(ctx, repoPath)
}

// RepackIfNeeded inspects the default ledger repository and every session
// repository and repacks any repository holding at least minLooseObjects loose
// git objects. It returns the number of repositories repacked.
func (s *GitLedgerService) RepackIfNeeded(ctx context.Context, minLooseObjects int) (int, error) {
	if minLooseObjects <= 0 {
		minLooseObjects = DefaultLedgerRepackLooseThreshold
	}
	repoRelPaths := []string{filepath.Join(s.baseRelPath, constants.FilesDirname)}
	sessionsDir := filepath.Join(s.baseRelPath, constants.SessionsDirname)
	entries, err := s.fileSvc.ReadDir(ctx, sessionsDir)
	if err != nil && !errors.Is(err, constants.ErrNotFound) && !errors.Is(err, iofs.ErrNotExist) {
		return 0, fmt.Errorf("ledger: list sessions for repack: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		repoRelPaths = append(repoRelPaths, filepath.Join(sessionsDir, entry.Name()))
	}

	repacked := 0
	for _, relPath := range repoRelPaths {
		if err := ctx.Err(); err != nil {
			return repacked, err
		}
		loose, err := s.countLooseObjects(ctx, relPath)
		if err != nil {
			return repacked, err
		}
		if loose < minLooseObjects {
			continue
		}
		if err := s.repackRepo(ctx, s.fileSvc.Resolve(relPath)); err != nil {
			return repacked, fmt.Errorf("ledger: repack %s: %w", relPath, err)
		}
		repacked++
	}
	return repacked, nil
}

func isTwoHexChars(name string) bool {
	if len(name) != 2 {
		return false
	}
	for i := 0; i < 2; i++ {
		c := name[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

func (s *GitLedgerService) countLooseObjects(ctx context.Context, repoRelPath string) (int, error) {
	objectsDir := filepath.Join(repoRelPath, constants.GitDirname, constants.GitObjectsDirname)
	fanouts, err := s.fileSvc.ReadDir(ctx, objectsDir)
	if errors.Is(err, constants.ErrNotFound) || errors.Is(err, iofs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("ledger: read objects dir %s: %w", objectsDir, err)
	}
	total := 0
	for _, fanout := range fanouts {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if !fanout.IsDir() || !isTwoHexChars(fanout.Name()) {
			continue
		}
		entries, err := s.fileSvc.ReadDir(ctx, filepath.Join(objectsDir, fanout.Name()))
		if errors.Is(err, constants.ErrNotFound) || errors.Is(err, iofs.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("ledger: read objects fanout %s: %w", fanout.Name(), err)
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				total++
			}
		}
	}
	return total, nil
}

func (s *GitLedgerService) repackRepo(ctx context.Context, absRepoPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	repo, err := git.PlainOpen(absRepoPath)
	if err != nil {
		return fmt.Errorf("open repo: %w", err)
	}
	if err := repo.RepackObjects(&git.RepackConfig{}); err != nil {
		return fmt.Errorf("repack objects: %w", err)
	}
	return nil
}

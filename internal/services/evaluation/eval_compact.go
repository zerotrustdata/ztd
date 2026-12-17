// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/sqliteutil"
)

// EvalCompactOptions controls in-place evaluation evidence compaction.
type EvalCompactOptions struct {
	// DryRun computes counts and byte savings without modifying any file.
	DryRun bool
}

// EvalCompactReport summarizes one run of CompactEvalStorage.
type EvalCompactReport struct {
	DryRun                 bool  `json:"dry_run"`
	DeduplicatedFiles      int   `json:"deduplicated_files"`
	SharedArtifactsCreated int   `json:"shared_artifacts_created"`
	CompressedFiles        int   `json:"compressed_files"`
	AlreadyCompressedFiles int   `json:"already_compressed_files"`
	SkippedSmallFiles      int   `json:"skipped_small_files"`
	BytesBefore            int64 `json:"bytes_before"`
	BytesAfter             int64 `json:"bytes_after"`
	BytesReclaimed         int64 `json:"bytes_reclaimed"`
}

// CompactEvalStorage deduplicates legacy per-campaign scenario artifacts into
// the shared content-addressed pool and re-seals pre-existing uncompressed
// vault-sealed evaluation files with CompressFramed compression. It holds the
// evaluation backup lock exclusively so compaction never races backup or delete.
func CompactEvalStorage(ctx context.Context, files fs.RuntimeFileService, opts EvalCompactOptions) (*EvalCompactReport, error) {
	if files == nil {
		return nil, fmt.Errorf("evaluation: compact: %w: file service", constants.ErrMissingRequiredField)
	}
	evidence, ok := files.(*evidenceFiles)
	if !ok {
		return nil, fmt.Errorf("evaluation: compact: %w", constants.ErrEvaluationEvidenceVaultRequired)
	}
	v, err := evidence.vaultFor()
	if err != nil {
		return nil, fmt.Errorf("evaluation: compact: %w", err)
	}
	held, err := NewEvalBackup(files, nil).exclusiveLock(ctx)
	if err != nil {
		return nil, fmt.Errorf("evaluation: compact: %w", err)
	}
	defer func() { _ = held.Close() }()

	rawFiles := SealedFiles(files)
	report := &EvalCompactReport{DryRun: opts.DryRun}

	dedupedPaths, err := compactLegacyScenarioArtifacts(ctx, rawFiles, v, opts.DryRun, report)
	if err != nil {
		return nil, err
	}
	if err := compactSealedEvalFiles(ctx, rawFiles, v, opts.DryRun, dedupedPaths, report); err != nil {
		return nil, err
	}
	report.BytesReclaimed = report.BytesBefore - report.BytesAfter
	return report, nil
}

func compactLegacyScenarioArtifacts(ctx context.Context, rawFiles fs.RuntimeFileService, v EvidenceVault, dryRun bool, report *EvalCompactReport) (map[string]struct{}, error) {
	plannedShared := make(map[string]struct{})
	dedupedPaths := make(map[string]struct{})
	for _, campaignsRoot := range []string{constants.EvaluationCampaignsPath, constants.EvaluationArchiveCampaignsPath} {
		entries, err := rawFiles.ReadDir(ctx, campaignsRoot)
		if errors.Is(err, constants.ErrNotFound) || errors.Is(err, iofs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("evaluation: compact: list %s: %w", campaignsRoot, err)
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			legacyDir := path.Join(campaignsRoot, entry.Name(), constants.EvaluationScenarioArtifactsDirname)
			artifactEntries, err := rawFiles.ReadDir(ctx, legacyDir)
			if errors.Is(err, constants.ErrNotFound) || errors.Is(err, iofs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("evaluation: compact: list %s: %w", legacyDir, err)
			}
			removedAll := true
			for _, artifactEntry := range artifactEntries {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				name := artifactEntry.Name()
				if artifactEntry.IsDir() || !strings.HasSuffix(name, constants.FileExtJSON) || strings.HasPrefix(name, constants.AtomicWriteTempPrefix) {
					removedAll = false
					continue
				}
				digest := strings.TrimSuffix(name, constants.FileExtJSON)
				legacyPath := path.Join(legacyDir, name)
				rawCipher, err := rawFiles.ReadFile(ctx, legacyPath)
				if err != nil {
					return nil, fmt.Errorf("evaluation: compact: read %s: %w", legacyPath, err)
				}
				plaintext, err := unsealEvidencePayload(v, rawCipher, evidenceAAD)
				if err != nil {
					return nil, fmt.Errorf("%w: %s: %w", constants.ErrEvaluationEvidenceDecryptFailed, legacyPath, err)
				}
				sum := sha256.Sum256(plaintext)
				if hex.EncodeToString(sum[:]) != digest {
					return nil, fmt.Errorf("%w: %s digest mismatch", constants.ErrEvidenceArtifactMalformed, legacyPath)
				}
				sharedPath := path.Join(constants.EvaluationScenarioArtifactsPath, name)
				exists, err := rawFiles.FileExists(ctx, sharedPath)
				if err != nil {
					return nil, fmt.Errorf("evaluation: compact: stat %s: %w", sharedPath, err)
				}
				_, alreadyPlanned := plannedShared[sharedPath]
				report.BytesBefore += int64(len(rawCipher))
				if !exists && !alreadyPlanned {
					plannedShared[sharedPath] = struct{}{}
					newCipher, err := sealEvidencePayload(v, plaintext, evidenceAAD)
					if err != nil {
						return nil, fmt.Errorf("evaluation: compact: seal %s: %w", sharedPath, err)
					}
					if !dryRun {
						if err := rawFiles.MkdirAll(ctx, constants.EvaluationScenarioArtifactsPath, constants.PermDirPrivate); err != nil {
							return nil, fmt.Errorf("evaluation: compact: mkdir %s: %w", constants.EvaluationScenarioArtifactsPath, err)
						}
						if err := rawFiles.WriteFile(ctx, sharedPath, newCipher, constants.PermFileReadOnly); err != nil {
							return nil, fmt.Errorf("evaluation: compact: write %s: %w", sharedPath, err)
						}
					}
					report.SharedArtifactsCreated++
					report.BytesAfter += int64(len(newCipher))
				}
				if !dryRun {
					if err := rawFiles.Remove(ctx, legacyPath); err != nil {
						return nil, fmt.Errorf("evaluation: compact: remove %s: %w", legacyPath, err)
					}
				}
				dedupedPaths[legacyPath] = struct{}{}
				report.DeduplicatedFiles++
			}
			if removedAll && !dryRun {
				_ = rawFiles.Remove(ctx, legacyDir)
			}
		}
	}
	return dedupedPaths, nil
}

func compactSealedEvalFiles(ctx context.Context, rawFiles fs.RuntimeFileService, v EvidenceVault, dryRun bool, skipPaths map[string]struct{}, report *EvalCompactReport) error {
	var paths []string
	if err := walkRuntimeFiles(ctx, rawFiles, constants.EvaluationDataPath, &paths); err != nil {
		return fmt.Errorf("evaluation: compact: walk %s: %w", constants.EvaluationDataPath, err)
	}
	sort.Strings(paths)
	for _, relPath := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		if evalCompactSkipPath(relPath) {
			continue
		}
		if _, alreadyDeduped := skipPaths[relPath]; alreadyDeduped {
			continue
		}
		rawCipher, err := rawFiles.ReadFile(ctx, relPath)
		if err != nil {
			if errors.Is(err, constants.ErrNotFound) || errors.Is(err, iofs.ErrNotExist) {
				continue
			}
			return fmt.Errorf("evaluation: compact: read %s: %w", relPath, err)
		}
		decrypted, err := v.DecryptWithAAD(rawCipher, evidenceAAD)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", constants.ErrEvaluationEvidenceDecryptFailed, relPath, err)
		}
		if sqliteutil.IsFramedCompressed(decrypted) {
			report.AlreadyCompressedFiles++
			continue
		}
		framed, err := sqliteutil.CompressFramed(decrypted)
		if err != nil {
			return fmt.Errorf("evaluation: compact: compress %s: %w", relPath, err)
		}
		if !sqliteutil.IsFramedCompressed(framed) {
			report.SkippedSmallFiles++
			continue
		}
		newCipher, err := v.EncryptWithAAD(framed, evidenceAAD)
		if err != nil {
			return fmt.Errorf("evaluation: compact: encrypt %s: %w", relPath, err)
		}
		if len(newCipher) >= len(rawCipher) {
			report.SkippedSmallFiles++
			continue
		}
		if !dryRun {
			mode := os.FileMode(constants.PermFilePrivate)
			if info, statErr := rawFiles.Stat(ctx, relPath); statErr == nil && info.Mode().Perm() != 0 {
				mode = info.Mode().Perm()
			}
			if err := rawFiles.WriteFile(ctx, relPath, newCipher, mode); err != nil {
				return fmt.Errorf("evaluation: compact: write %s: %w", relPath, err)
			}
		}
		report.CompressedFiles++
		report.BytesBefore += int64(len(rawCipher))
		report.BytesAfter += int64(len(newCipher))
	}
	return nil
}

func walkRuntimeFiles(ctx context.Context, files fs.RuntimeFileService, dir string, out *[]string) error {
	entries, err := files.ReadDir(ctx, dir)
	if errors.Is(err, constants.ErrNotFound) || errors.Is(err, iofs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		child := path.Join(dir, entry.Name())
		if entry.IsDir() {
			if err := walkRuntimeFiles(ctx, files, child, out); err != nil {
				return err
			}
			continue
		}
		*out = append(*out, child)
	}
	return nil
}

func evalCompactSkipPath(relPath string) bool {
	base := path.Base(relPath)
	switch base {
	case constants.EvaluationRunLeaseFilename,
		constants.EvaluationActiveRunFilename,
		constants.EvaluationBackupLockFilename,
		constants.EvaluationRolloutQueueLockFilename,
		constants.EvaluationTrainingJobsLockFilename:
		return true
	}
	return strings.HasPrefix(base, constants.AtomicWriteTempPrefix)
}

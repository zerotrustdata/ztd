// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package model_provenance

import (
	"context"
	"errors"
	"fmt"
	iofs "io/fs"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/sqliteutil"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// WindowStore persists model provenance attestation windows.
type WindowStore interface {
	Save(ctx context.Context, window *evalv1.ModelProvenanceAttestationWindow) error
	Load(ctx context.Context, providerAttemptID string) (*evalv1.ModelProvenanceAttestationWindow, error)
}

type fileWindowStore struct {
	fileSvc fs.RuntimeFileService
}

// NewWindowStore constructs a durable model provenance attestation store.
func NewWindowStore(fileSvc fs.RuntimeFileService) (WindowStore, error) {
	if fileSvc == nil {
		return nil, fmt.Errorf("model provenance window store: %w", constants.ErrMissingRequiredField)
	}
	return &fileWindowStore{fileSvc: fileSvc}, nil
}

func (s *fileWindowStore) windowsDir() string {
	return filepath.Join(constants.DataDirname, constants.InferenceDirname, constants.InferenceModelProvenanceDirname, constants.InferenceModelProvenanceWindowsDirname)
}

func (s *fileWindowStore) windowPath(providerAttemptID string) (string, error) {
	if err := models.ValidateProviderAttemptID(providerAttemptID); err != nil {
		return "", fmt.Errorf("model provenance window store: %w", err)
	}
	return filepath.Join(s.windowsDir(), providerAttemptID+constants.FileExtJSON), nil
}

func (s *fileWindowStore) Save(ctx context.Context, window *evalv1.ModelProvenanceAttestationWindow) error {
	if window == nil || window.GetProviderAttemptId() == "" {
		return fmt.Errorf("model provenance window store: %w", constants.ErrMissingRequiredField)
	}
	if err := ValidateAttestationWindow(window); err != nil {
		return err
	}
	body, err := evalv1.MarshalCanonical(window)
	if err != nil {
		return fmt.Errorf("model provenance window store: marshal: %w", err)
	}
	encoded, err := sqliteutil.CompressFramed(body)
	if err != nil {
		return fmt.Errorf("model provenance window store: compress: %w", err)
	}
	path, err := s.windowPath(window.GetProviderAttemptId())
	if err != nil {
		return err
	}
	if err := s.fileSvc.MkdirAll(ctx, s.windowsDir(), constants.PermDirPrivate); err != nil {
		return fmt.Errorf("model provenance window store: mkdir: %w", err)
	}
	return s.fileSvc.WriteFile(ctx, path, encoded, constants.PermFilePrivate)
}

func (s *fileWindowStore) Load(ctx context.Context, providerAttemptID string) (*evalv1.ModelProvenanceAttestationWindow, error) {
	if providerAttemptID == "" {
		return nil, fmt.Errorf("model provenance window store: %w", constants.ErrMissingRequiredField)
	}
	path, err := s.windowPath(providerAttemptID)
	if err != nil {
		return nil, err
	}
	raw, err := s.fileSvc.ReadFile(ctx, path)
	if err != nil {
		return nil, err
	}
	body, err := sqliteutil.DecompressFramed(raw)
	if err != nil {
		return nil, fmt.Errorf("model provenance window store: decompress: %w", err)
	}
	window := &evalv1.ModelProvenanceAttestationWindow{}
	if err := evalv1.UnmarshalCanonical(body, window); err != nil {
		return nil, fmt.Errorf("model provenance window store: unmarshal: %w", err)
	}
	if err := ValidateAttestationWindow(window); err != nil {
		return nil, err
	}
	return window, nil
}

// PruneWindowsOlderThan removes persisted model provenance attestation window
// files whose modification time precedes cutoff.
func PruneWindowsOlderThan(ctx context.Context, fileSvc fs.RuntimeFileService, cutoff time.Time) (int, error) {
	if fileSvc == nil {
		return 0, fmt.Errorf("model provenance window store: prune: %w", constants.ErrMissingRequiredField)
	}
	dir := filepath.Join(constants.DataDirname, constants.InferenceDirname, constants.InferenceModelProvenanceDirname, constants.InferenceModelProvenanceWindowsDirname)
	entries, err := fileSvc.ReadDir(ctx, dir)
	if errors.Is(err, constants.ErrNotFound) || errors.Is(err, iofs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("model provenance window store: prune list: %w", err)
	}
	removed := 0
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), constants.FileExtJSON) || strings.HasPrefix(entry.Name(), constants.AtomicWriteTempPrefix) {
			continue
		}
		relPath := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			if err := fileSvc.Remove(ctx, relPath); err != nil {
				return removed, fmt.Errorf("model provenance window store: prune remove %s: %w", entry.Name(), err)
			}
			removed++
		}
	}
	return removed, nil
}

// ComputeAttestationDigest returns the immutable digest for one attestation
// window with attestation_digest cleared.
func ComputeAttestationDigest(window *evalv1.ModelProvenanceAttestationWindow) (string, error) {
	if window == nil || window.GetProviderAttemptId() == "" || window.GetProvenanceOperatorId() == "" {
		return "", fmt.Errorf("model provenance: compute attestation digest: %w", constants.ErrMissingRequiredField)
	}
	clone, ok := proto.Clone(window).(*evalv1.ModelProvenanceAttestationWindow)
	if !ok {
		return "", fmt.Errorf("model provenance: compute attestation digest: invalid clone: %w", constants.ErrInternal)
	}
	clone.AttestationDigest = ""
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(clone)
	if err != nil {
		return "", fmt.Errorf("model provenance: compute attestation digest: marshal: %w", err)
	}
	return models.SHA256Hex(data), nil
}

// ValidateAttestationWindow verifies digest binding and required fields.
func ValidateAttestationWindow(window *evalv1.ModelProvenanceAttestationWindow) error {
	if window == nil || window.GetProviderAttemptId() == "" || window.GetProvenanceOperatorId() == "" {
		return fmt.Errorf("model provenance: validate attestation window: %w", constants.ErrMissingRequiredField)
	}
	if window.GetSchemaVersion() != "" && window.GetSchemaVersion() != SchemaVersion {
		return fmt.Errorf("model provenance: validate attestation window: unsupported schema version: %w", constants.ErrEvidenceSchemaMismatch)
	}
	if err := validateHostedWindow(window); err != nil {
		return err
	}
	for _, weight := range window.GetWeightAttestations() {
		switch weight.GetVerificationMode() {
		case evalv1.ModelWeightVerificationMode_MODEL_WEIGHT_VERIFICATION_MODE_FULL_HASH,
			evalv1.ModelWeightVerificationMode_MODEL_WEIGHT_VERIFICATION_MODE_FILE_IDENTITY_UNCHANGED:
		default:
			return fmt.Errorf("model provenance: validate attestation window: blob %s: unrecognized verification mode: %w", weight.GetBlobDigest(), constants.ErrEvidenceArtifactMalformed)
		}
		if weight.GetFullHashCompletedAtUnixMs() <= 0 {
			return fmt.Errorf("model provenance: validate attestation window: blob %s: %w", weight.GetBlobDigest(), constants.ErrMissingRequiredField)
		}
	}
	expected, err := ComputeAttestationDigest(window)
	if err != nil {
		return err
	}
	if window.GetAttestationDigest() != expected {
		return fmt.Errorf("model provenance: validate attestation window: digest mismatch: %w", constants.ErrChecksumMismatch)
	}
	return nil
}

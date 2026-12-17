// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package provider_observer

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
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// WindowStore persists provider-boundary observation windows.
type WindowStore interface {
	Save(ctx context.Context, window *evalv1.ProviderBoundaryObservationWindow) error
	Load(ctx context.Context, providerAttemptID string) (*evalv1.ProviderBoundaryObservationWindow, error)
}

type fileWindowStore struct {
	fileSvc fs.RuntimeFileService
}

// NewWindowStore constructs a durable provider-boundary observation store.
func NewWindowStore(fileSvc fs.RuntimeFileService) (WindowStore, error) {
	if fileSvc == nil {
		return nil, fmt.Errorf("provider observer window store: %w", constants.ErrMissingRequiredField)
	}
	return &fileWindowStore{fileSvc: fileSvc}, nil
}

func (s *fileWindowStore) windowsDir() string {
	return filepath.Join(constants.DataDirname, constants.InferenceDirname, constants.InferenceProviderObserverDirname, constants.InferenceProviderObserverWindowsDirname)
}

func (s *fileWindowStore) windowPath(providerAttemptID string) (string, error) {
	if err := models.ValidateProviderAttemptID(providerAttemptID); err != nil {
		return "", fmt.Errorf("provider observer window store: %w", err)
	}
	return filepath.Join(s.windowsDir(), providerAttemptID+constants.FileExtJSON), nil
}

func (s *fileWindowStore) Save(ctx context.Context, window *evalv1.ProviderBoundaryObservationWindow) error {
	if window == nil || window.GetProviderAttemptId() == "" {
		return fmt.Errorf("provider observer window store: %w", constants.ErrMissingRequiredField)
	}
	if err := ValidateObservationWindow(window); err != nil {
		return err
	}
	body, err := evalv1.MarshalCanonical(window)
	if err != nil {
		return fmt.Errorf("provider observer window store: marshal: %w", err)
	}
	encoded, err := sqliteutil.CompressFramed(body)
	if err != nil {
		return fmt.Errorf("provider observer window store: compress: %w", err)
	}
	path, err := s.windowPath(window.GetProviderAttemptId())
	if err != nil {
		return err
	}
	if err := s.fileSvc.MkdirAll(ctx, s.windowsDir(), constants.PermDirPrivate); err != nil {
		return fmt.Errorf("provider observer window store: mkdir: %w", err)
	}
	return s.fileSvc.WriteFile(ctx, path, encoded, constants.PermFilePrivate)
}

func (s *fileWindowStore) Load(ctx context.Context, providerAttemptID string) (*evalv1.ProviderBoundaryObservationWindow, error) {
	if providerAttemptID == "" {
		return nil, fmt.Errorf("provider observer window store: %w", constants.ErrMissingRequiredField)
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
		return nil, fmt.Errorf("provider observer window store: decompress: %w", err)
	}
	window := &evalv1.ProviderBoundaryObservationWindow{}
	if err := evalv1.UnmarshalCanonical(body, window); err != nil {
		return nil, fmt.Errorf("provider observer window store: unmarshal: %w", err)
	}
	if err := ValidateObservationWindow(window); err != nil {
		return nil, err
	}
	return window, nil
}

// PruneWindowsOlderThan removes persisted provider-boundary observation window
// files whose modification time precedes cutoff.
func PruneWindowsOlderThan(ctx context.Context, fileSvc fs.RuntimeFileService, cutoff time.Time) (int, error) {
	if fileSvc == nil {
		return 0, fmt.Errorf("provider observer window store: prune: %w", constants.ErrMissingRequiredField)
	}
	dir := filepath.Join(constants.DataDirname, constants.InferenceDirname, constants.InferenceProviderObserverDirname, constants.InferenceProviderObserverWindowsDirname)
	entries, err := fileSvc.ReadDir(ctx, dir)
	if errors.Is(err, constants.ErrNotFound) || errors.Is(err, iofs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("provider observer window store: prune list: %w", err)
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
				return removed, fmt.Errorf("provider observer window store: prune remove %s: %w", entry.Name(), err)
			}
			removed++
		}
	}
	return removed, nil
}

// ComputeObservationDigest returns the immutable digest for one observation
// window with observation_digest cleared.
func ComputeObservationDigest(window *evalv1.ProviderBoundaryObservationWindow) (string, error) {
	if window == nil || window.GetProviderAttemptId() == "" || window.GetObserverId() == "" {
		return "", fmt.Errorf("provider observer: compute observation digest: %w", constants.ErrMissingRequiredField)
	}
	clone, ok := proto.Clone(window).(*evalv1.ProviderBoundaryObservationWindow)
	if !ok {
		return "", fmt.Errorf("provider observer: compute observation digest: invalid clone: %w", constants.ErrInternal)
	}
	clone.ObservationDigest = ""
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(clone)
	if err != nil {
		return "", fmt.Errorf("provider observer: compute observation digest: marshal: %w", err)
	}
	return models.SHA256Hex(data), nil
}

// AttemptRecordFromObservationWindow synthesizes a provider-attempt record
// from a durable observation window when the gateway does not have a local
// operator attempt file (attempts are written on the inference operator host).
func AttemptRecordFromObservationWindow(window *evalv1.ProviderBoundaryObservationWindow) *operatorv1.InferenceProviderAttemptRecord {
	if window == nil || window.GetProviderAttemptId() == "" {
		return nil
	}
	status := operatorv1.InferenceProviderAttemptStatus_INFERENCE_PROVIDER_ATTEMPT_STATUS_COMPLETED
	if window.GetAttemptCompletedAtUnixMs() == 0 {
		status = operatorv1.InferenceProviderAttemptStatus_INFERENCE_PROVIDER_ATTEMPT_STATUS_IN_PROGRESS
	}
	return &operatorv1.InferenceProviderAttemptRecord{
		ProviderAttemptId: window.GetProviderAttemptId(),
		StartedAtUnixMs:   window.GetAttemptStartedAtUnixMs(),
		CompletedAtUnixMs: window.GetAttemptCompletedAtUnixMs(),
		Status:            status,
	}
}

// ValidateObservationWindow verifies digest binding and required fields.
func ValidateObservationWindow(window *evalv1.ProviderBoundaryObservationWindow) error {
	if window == nil || window.GetProviderAttemptId() == "" || window.GetObserverId() == "" {
		return fmt.Errorf("provider observer: validate observation window: %w", constants.ErrMissingRequiredField)
	}
	if window.GetSchemaVersion() != "" && window.GetSchemaVersion() != SchemaVersion {
		return fmt.Errorf("provider observer: validate observation window: unsupported schema version: %w", constants.ErrEvidenceSchemaMismatch)
	}
	expected, err := ComputeObservationDigest(window)
	if err != nil {
		return err
	}
	if window.GetObservationDigest() != expected {
		return fmt.Errorf("provider observer: validate observation window: digest mismatch: %w", constants.ErrChecksumMismatch)
	}
	return nil
}

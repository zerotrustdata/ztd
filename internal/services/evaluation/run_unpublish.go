// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// RunUnpublication records that a run's owner withdrew it from the public
// mirror. It lives in the run's directory, so it moves with archive and
// unarchive and is carried by backups, and it outlives a mirror volume wipe.
// A run without it is publishable.
type RunUnpublication struct {
	RunID         string    `json:"run_id"`
	UnpublishedAt time.Time `json:"unpublished_at"`
}

// LoadRunUnpublication reads the unpublication record of one run. A run that
// was never unpublished wraps constants.ErrNotFound.
func (s *Store) LoadRunUnpublication(ctx context.Context, runID string) (*RunUnpublication, error) {
	if err := s.validateAccess(constants.ErrEvidenceArtifactMalformed, runIDElement(runID)); err != nil {
		return nil, err
	}
	body, err := s.files.ReadFile(ctx, s.layout.runUnpublishedPath(runID))
	if err != nil {
		return nil, fmt.Errorf("evaluation: read run unpublication: %w", err)
	}
	record := &RunUnpublication{}
	if err := json.Unmarshal(body, record); err != nil {
		return nil, fmt.Errorf("%w: run unpublication: %v", constants.ErrEvidenceArtifactMalformed, err)
	}
	if record.RunID != runID {
		return nil, fmt.Errorf("%w: run unpublication run ID does not match requested run", constants.ErrEvidenceScopeMismatch)
	}
	return record, nil
}

// RunUnpublished reports whether a run was unpublished.
func (s *Store) RunUnpublished(ctx context.Context, runID string) (bool, error) {
	if err := s.validateAccess(constants.ErrEvidenceArtifactMalformed, runIDElement(runID)); err != nil {
		return false, err
	}
	exists, err := s.files.FileExists(ctx, s.layout.runUnpublishedPath(runID))
	if err != nil {
		return false, fmt.Errorf("evaluation: check run unpublication: %w", err)
	}
	return exists, nil
}

func (s *Store) saveRunUnpublication(ctx context.Context, record RunUnpublication) error {
	if err := s.validateAccess(constants.ErrEvaluationReportPersistFailed, runIDElement(record.RunID)); err != nil {
		return err
	}
	body, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: encode run unpublication: %w", constants.ErrEvaluationReportPersistFailed, err)
	}
	if err := s.files.WriteFile(ctx, s.layout.runUnpublishedPath(record.RunID), body, constants.PermFilePrivate); err != nil {
		return fmt.Errorf("%w: write run unpublication: %w", constants.ErrEvaluationReportPersistFailed, err)
	}
	return nil
}

// Unpublisher withdraws runs from the public mirror and keeps their evidence.
// It records the unpublication in the run's directory before it discards the
// run's publication through the Gateway (CampaignPublicationStateStore Delete
// withdraws the run's dataset from the mirror and prunes its proof artifacts),
// so a failed discard leaves a run that no publish path sends again and that a
// second unpublish retries. The Gateway's withdrawal is permanent: the mirror
// and the signed proof log never list a withdrawn run again.
type Unpublisher struct {
	files       fs.RuntimeFileService
	live        LeaseLiveness
	publication CampaignPublicationStateStore
	now         func() time.Time
}

// UnpublishReport describes a completed unpublish.
type UnpublishReport struct {
	RunID         string
	Archived      bool
	UnpublishedAt time.Time
}

// NewUnpublisher returns an Unpublisher. live reports whether a run lease is
// held by a running process.
func NewUnpublisher(files fs.RuntimeFileService, live LeaseLiveness, publication CampaignPublicationStateStore, now func() time.Time) *Unpublisher {
	return &Unpublisher{files: files, live: live, publication: publication, now: now}
}

// UnpublishRun withdraws one run, active or archived, from the public mirror.
// A running run must be cancelled first. Unpublishing a run again keeps its
// first unpublication time and repeats the Gateway discard.
func (u *Unpublisher) UnpublishRun(ctx context.Context, runID string) (*UnpublishReport, error) {
	if u == nil || u.files == nil || u.publication == nil || u.now == nil {
		return nil, fmt.Errorf("evaluation: unpublish run: %w", constants.ErrMissingRequiredField)
	}
	if err := validatePathElements(runIDElement(runID)); err != nil {
		return nil, fmt.Errorf("evaluation: unpublish run: %w", err)
	}
	store, archived, err := LocateRun(ctx, u.files, runID)
	if err != nil {
		return nil, err
	}
	if err := rejectRunningRun(ctx, store, u.live, runID); err != nil {
		return nil, err
	}
	record, err := store.LoadRunUnpublication(ctx, runID)
	switch {
	case err == nil:
	case isNotFound(err):
		record = &RunUnpublication{RunID: runID, UnpublishedAt: u.now().UTC()}
		if err := store.saveRunUnpublication(ctx, *record); err != nil {
			return nil, fmt.Errorf("evaluation: unpublish run %s: %w", runID, err)
		}
	default:
		return nil, fmt.Errorf("evaluation: unpublish run %s: %w", runID, err)
	}
	if err := u.publication.Delete(ctx, runID); err != nil {
		return nil, fmt.Errorf("evaluation: unpublish run %s: discard publication: %w", runID, err)
	}
	return &UnpublishReport{RunID: runID, Archived: archived, UnpublishedAt: record.UnpublishedAt}, nil
}

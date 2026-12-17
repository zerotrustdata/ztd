// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// suitesRootDir is where custom suites persist. Suites are authored content,
// not campaign evidence: they are neither campaign-scoped nor archived.
func suitesRootDir() string {
	return constants.EvaluationSuitesPath
}

func suitePath(id string) string {
	return path.Join(constants.EvaluationSuitesPath, id+constants.FileExtJSON)
}

// ResolveSuite returns the suite with the given ID: a built-in suite, or a
// custom one from the suite store. The second result reports a built-in suite.
func (s *Store) ResolveSuite(ctx context.Context, id string) (ScenarioSuite, bool, error) {
	def, builtin, err := BuiltinScenarioSuite(id)
	if err != nil {
		return ScenarioSuite{}, true, fmt.Errorf("evaluation: resolve suite %q: %w", id, err)
	}
	if builtin {
		return def, true, nil
	}
	def, err = s.loadCustomSuite(ctx, id)
	return def, false, err
}

// LoadSuiteCatalog materializes the suite with the given ID into the catalog
// and fixture artifacts a campaign freezes. Built-in suites go through their
// own strict gates; a custom suite is validated against the full scenario
// contract as it materializes.
func (s *Store) LoadSuiteCatalog(ctx context.Context, id string) (*evalv1.EvaluationScenarioCatalog, map[string]ScenarioArtifacts, error) {
	if isBuiltinSuiteID(id) {
		return LoadBuiltinSuiteCatalog(id)
	}
	def, err := s.loadCustomSuite(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	return MaterializeSuite(def)
}

// ListSuites returns every built-in suite followed by every custom suite in ID
// order. A stored file that no longer decodes is reported, never skipped, so a
// corrupt suite cannot silently disappear from the listing. A stored file under
// a built-in ID is superseded by that built-in and is not listed twice.
func (s *Store) ListSuites(ctx context.Context) ([]SuiteSummary, error) {
	if s == nil || s.files == nil {
		return nil, fmt.Errorf("%w: file service is required", constants.ErrEvidenceArtifactMalformed)
	}
	summaries := make([]SuiteSummary, 0, len(BuiltinSuiteIDs()))
	for _, id := range BuiltinSuiteIDs() {
		def, _, err := BuiltinScenarioSuite(id)
		if err != nil {
			return nil, fmt.Errorf("evaluation: list suites: %w", err)
		}
		summaries = append(summaries, def.Summary(true))
	}
	entries, err := s.files.ReadDir(ctx, suitesRootDir())
	if err != nil {
		if !isVaultFailure(err) && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, constants.ErrNotFound)) {
			return summaries, nil
		}
		return nil, fmt.Errorf("evaluation: list suites: %w", err)
	}
	custom := make([]SuiteSummary, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, constants.FileExtJSON) {
			continue
		}
		id := strings.TrimSuffix(name, constants.FileExtJSON)
		if reservedSuiteID(id) {
			// A file stored before its ID became built-in is unreachable:
			// resolve, load, create, and update all answer with the built-in,
			// whose row above already names this ID.
			continue
		}
		def, err := s.loadCustomSuite(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("evaluation: list suites: %w", err)
		}
		custom = append(custom, def.Summary(false))
	}
	sort.Slice(custom, func(i, j int) bool { return custom[i].ID < custom[j].ID })
	return append(summaries, custom...), nil
}

// CreateSuite validates and stores a new custom suite. It fails when a suite
// with that ID already exists, built-in or custom.
func (s *Store) CreateSuite(ctx context.Context, def ScenarioSuite) error {
	if err := s.requireSuiteStore(); err != nil {
		return err
	}
	if reservedSuiteID(def.ID) {
		return fmt.Errorf("evaluation: create suite %q: %w", def.ID, constants.ErrEvaluationSuiteBuiltin)
	}
	if _, _, err := MaterializeSuite(def); err != nil {
		return err
	}
	exists, err := s.files.FileExists(ctx, suitePath(def.ID))
	if err != nil {
		return fmt.Errorf("evaluation: create suite %q: %w", def.ID, err)
	}
	if exists {
		return fmt.Errorf("evaluation: create suite %q: %w", def.ID, constants.ErrEvaluationSuiteExists)
	}
	return s.writeSuite(ctx, def)
}

// UpdateSuite replaces an existing custom suite. Changing a suite's content
// requires a new version, so one id@version never names two different
// catalogs; resubmitting identical content is a no-op.
func (s *Store) UpdateSuite(ctx context.Context, def ScenarioSuite) error {
	if err := s.requireSuiteStore(); err != nil {
		return err
	}
	if reservedSuiteID(def.ID) {
		return fmt.Errorf("evaluation: update suite %q: %w", def.ID, constants.ErrEvaluationSuiteBuiltin)
	}
	next, _, err := MaterializeSuite(def)
	if err != nil {
		return err
	}
	current, err := s.loadCustomSuite(ctx, def.ID)
	if errors.Is(err, constants.ErrEvaluationSuiteInvalid) {
		// A stored suite that no longer decodes on this build (for example,
		// one carrying a retired field) has no readable version to compare,
		// so the valid definition replaces it.
		return s.writeSuite(ctx, def)
	}
	if err != nil {
		return err
	}
	// A stored suite that no longer materializes on this build (for example,
	// one frozen under an earlier persona registry) cannot equal the valid
	// definition, so it is only ever replaced, never a no-op.
	if previous, _, err := MaterializeSuite(current); err == nil && previous.GetCatalogDigest() == next.GetCatalogDigest() {
		return nil
	}
	if current.Version == def.Version {
		return suiteInvalid("suite %s@%s already exists with different content; change version to publish the edit", def.ID, def.Version)
	}
	return s.writeSuite(ctx, def)
}

// DeleteSuite removes a custom suite. Campaigns freeze their own copy of the
// suite they used, so deleting it never affects an existing campaign.
func (s *Store) DeleteSuite(ctx context.Context, id string) error {
	if err := s.requireSuiteStore(); err != nil {
		return err
	}
	if reservedSuiteID(id) {
		return fmt.Errorf("evaluation: delete suite %q: %w", id, constants.ErrEvaluationSuiteBuiltin)
	}
	if _, err := s.loadCustomSuite(ctx, id); err != nil {
		return err
	}
	if err := s.files.Remove(ctx, suitePath(id)); err != nil {
		return fmt.Errorf("evaluation: delete suite %q: %w", id, err)
	}
	return nil
}

func (s *Store) requireSuiteStore() error {
	if s == nil || s.files == nil {
		return fmt.Errorf("%w: file service is required", constants.ErrEvaluationReportPersistFailed)
	}
	return nil
}

func (s *Store) loadCustomSuite(ctx context.Context, id string) (ScenarioSuite, error) {
	if err := s.requireSuiteStore(); err != nil {
		return ScenarioSuite{}, err
	}
	if !suiteIDPattern.MatchString(id) {
		return ScenarioSuite{}, fmt.Errorf("evaluation: load suite %q: %w", id, constants.ErrNotFound)
	}
	body, err := s.files.ReadFile(ctx, suitePath(id))
	if err != nil {
		if !isVaultFailure(err) && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, constants.ErrNotFound)) {
			return ScenarioSuite{}, fmt.Errorf("evaluation: load suite %q: %w", id, constants.ErrNotFound)
		}
		return ScenarioSuite{}, fmt.Errorf("evaluation: load suite %q: %w", id, err)
	}
	def, err := DecodeScenarioSuite(body)
	if err != nil {
		return ScenarioSuite{}, fmt.Errorf("evaluation: load suite %q: %w", id, err)
	}
	if def.ID != id {
		return ScenarioSuite{}, fmt.Errorf("evaluation: load suite %q: %w: stored suite names id %q", id, constants.ErrEvaluationSuiteInvalid, def.ID)
	}
	return def, nil
}

func (s *Store) writeSuite(ctx context.Context, def ScenarioSuite) error {
	body, err := EncodeScenarioSuite(def)
	if err != nil {
		return err
	}
	targetPath := suitePath(def.ID)
	if err := s.files.MkdirAll(ctx, path.Dir(targetPath), constants.PermDirPrivate); err != nil {
		return fmt.Errorf("%w: create suites directory: %w", constants.ErrEvaluationReportPersistFailed, err)
	}
	if err := s.files.WriteFile(ctx, targetPath, body, constants.PermFileReadOnly); err != nil {
		return fmt.Errorf("%w: write suite %q: %w", constants.ErrEvaluationReportPersistFailed, def.ID, err)
	}
	return nil
}

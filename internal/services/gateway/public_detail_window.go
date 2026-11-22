// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
)

// Kinds a summary-only run keeps in the read model: the aggregates the Runs
// list, Leaderboard, and Models views read, and the catalog snapshot that
// marks the dataset as published for /snapshot?dataset=.
const (
	publicSnapshotModelSummaryKind = "model_summary"
	publicSnapshotSuiteSummaryKind = "suite_summary"
)

// publicReleaseSeriesPattern matches the Explorer's toReleaseSeries, so both
// sides name the same series for a release.
var publicReleaseSeriesPattern = regexp.MustCompile(`^v?(\d+)\.(\d+)(?:\.|$)`)

// publicReleaseSeries is one vMAJOR.MINOR.x series.
type publicReleaseSeries struct {
	name         string
	major, minor int
}

// publicDetailWindow selects which runs the public layout carries in full: the
// runs whose evaluation summary names one of the newest release series. The
// zero value carries every record.
type publicDetailWindow struct {
	// series are the detail series, newest first. Never nil once built.
	series []string
	// summaryOnlyDatasets and summaryOnlyRuns name runs outside the series.
	summaryOnlyDatasets map[string]bool
	summaryOnlyRuns     map[string]bool
}

// publicSummaryRelease decodes the release identity of an evaluation summary.
type publicSummaryRelease struct {
	DatasetID    string `json:"dataset_id"`
	RunID        string `json:"run_id"`
	Release      string `json:"release"`
	ReleaseBasis string `json:"release_basis"`
}

// releaseSeriesOf returns the series of a recorded or asserted release.
func releaseSeriesOf(release, basis string) (publicReleaseSeries, bool) {
	if release == "" || (basis != constants.ReleaseBasisRecorded && basis != constants.ReleaseBasisAsserted) {
		return publicReleaseSeries{}, false
	}
	match := publicReleaseSeriesPattern.FindStringSubmatch(release)
	if match == nil {
		return publicReleaseSeries{}, false
	}
	major, majorErr := strconv.Atoi(match[1])
	minor, minorErr := strconv.Atoi(match[2])
	if majorErr != nil || minorErr != nil {
		return publicReleaseSeries{}, false
	}
	return publicReleaseSeries{name: "v" + match[1] + "." + match[2] + ".x", major: major, minor: minor}, true
}

// buildPublicDetailWindow keeps the newest limit series named by the current
// evaluation summaries. A run with no recorded or asserted release is
// summary-only. A dataset with no evaluation summary is carried in full.
func buildPublicDetailWindow(summaries []models.PublicFeedRecord, limit int) (publicDetailWindow, error) {
	type runSeries struct {
		release publicSummaryRelease
		series  string
		known   bool
	}
	runs := make([]runSeries, 0, len(summaries))
	bySeries := map[string]publicReleaseSeries{}
	for _, record := range summaries {
		var release publicSummaryRelease
		if err := json.Unmarshal([]byte(record.RecordBytes), &release); err != nil {
			return publicDetailWindow{}, fmt.Errorf("mirror detail window: decode evaluation summary %d: %w", record.Sequence, err)
		}
		series, known := releaseSeriesOf(release.Release, release.ReleaseBasis)
		if known {
			bySeries[series.name] = series
		}
		runs = append(runs, runSeries{release: release, series: series.name, known: known})
	}
	ordered := make([]publicReleaseSeries, 0, len(bySeries))
	for _, series := range bySeries {
		ordered = append(ordered, series)
	}
	slices.SortFunc(ordered, func(a, b publicReleaseSeries) int {
		if a.major != b.major {
			return b.major - a.major
		}
		return b.minor - a.minor
	})
	window := publicDetailWindow{
		series:              []string{},
		summaryOnlyDatasets: map[string]bool{},
		summaryOnlyRuns:     map[string]bool{},
	}
	detail := map[string]bool{}
	for _, series := range ordered[:min(max(limit, 0), len(ordered))] {
		window.series = append(window.series, series.name)
		detail[series.name] = true
	}
	for _, run := range runs {
		if run.known && detail[run.series] {
			continue
		}
		window.summaryOnlyDatasets[run.release.DatasetID] = true
		window.summaryOnlyRuns[run.release.RunID] = true
	}
	return window, nil
}

// carries reports whether the read model carries a current record. A
// summary-only dataset keeps only its catalog and summary records.
func (w publicDetailWindow) carries(identity publicSnapshotIdentity, event bool) bool {
	if identity.DatasetID == "" || !w.summaryOnlyDatasets[identity.DatasetID] {
		return true
	}
	if event {
		return false
	}
	switch identity.Kind {
	case publicSnapshotCatalogKind, publicEvaluationSummaryKind, publicSnapshotModelSummaryKind, publicSnapshotSuiteSummaryKind:
		return true
	default:
		return false
	}
}

// carriesArtifact reports whether the layout serves a selected UI artifact.
// Run bundles of summary-only runs are not served. Scenario fixtures are shared
// by scenario, not by run, and stay.
func (w publicDetailWindow) carriesArtifact(entry models.PublicProofCatalogEntry) bool {
	return !strings.HasSuffix(entry.Filename, constants.PublicRunBundleFilenameSuffix) || !w.summaryOnlyRuns[entry.SourceRunID]
}

// cachedDetailWindow is a source's window at one accepted cursor and
// withdrawal version.
type cachedDetailWindow struct {
	sequence          int64
	withdrawalVersion uint64
	window            publicDetailWindow
}

// detailWindow returns the source's current window. It reads only the
// evaluation summaries, so the publisher can check artifacts while a run holds
// the read model still.
func (m *PublicMirrorServer) detailWindow(ctx context.Context, requestedSource string) (publicDetailWindow, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	sourceID, summary := m.sourceView(requestedSource)
	return m.detailWindowLocked(ctx, sourceID, summary)
}

// detailWindowLocked is detailWindow for a caller holding writeMu. A source
// with no accepted batch carries everything.
func (m *PublicMirrorServer) detailWindowLocked(ctx context.Context, sourceID string, summary *PublicMirrorSourceSummary) (publicDetailWindow, error) {
	if summary == nil {
		return publicDetailWindow{series: []string{}}, nil
	}
	cached, ok := m.detailWindows[sourceID]
	if ok && cached.sequence == summary.HighWaterSequence && cached.withdrawalVersion == m.layout.readModelWithdrawalVersion {
		return cached.window, nil
	}
	summaries, err := m.store.snapshotRecordsOfKind(ctx, sourceID, publicEvaluationSummaryKind)
	if err != nil {
		return publicDetailWindow{}, fmt.Errorf("mirror detail window: %w", err)
	}
	window, err := buildPublicDetailWindow(summaries, m.detailReleaseSeries)
	if err != nil {
		return publicDetailWindow{}, err
	}
	if m.detailWindows == nil {
		m.detailWindows = make(map[string]cachedDetailWindow)
	}
	m.detailWindows[sourceID] = cachedDetailWindow{sequence: summary.HighWaterSequence, withdrawalVersion: m.layout.readModelWithdrawalVersion, window: window}
	return window, nil
}

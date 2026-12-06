// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package constants

// ExplorerViewSchemaVersion is the Evaluation Explorer view contract version
// every public feed record producer stamps. The Explorer's VIEW_SCHEMA_VERSION
// (evaluation-explorer/src/contract/types.ts) names the same version.
const ExplorerViewSchemaVersion = "1.17.0"

// PublicTaskIndexResultLimit bounds the recent results the public bootstrap's
// task index keeps per task. The Explorer's TASK_INDEX_RESULT_LIMIT names the
// same bound.
const PublicTaskIndexResultLimit = 10

// PublicDetailReleaseSeriesDefault is how many of the newest release series
// (vMAJOR.MINOR.x) the public layout carries in full by default. Runs of older
// series keep only their catalog, evaluation, and model summaries.
const PublicDetailReleaseSeriesDefault = 2

// Release basis values of a public record's release_basis field. Only a
// recorded or asserted release names a release series.
const (
	ReleaseBasisRecorded = "recorded"
	ReleaseBasisAsserted = "asserted"
	ReleaseBasisUnknown  = "unknown"
)

// PublicLiveDatasetPrefix prefixes the explorer dataset id of one live
// campaign run: the evaluation projector names a run's dataset with it, and
// the public mirror derives a run's dataset from it.
const PublicLiveDatasetPrefix = "ds-live-"

// Explorer record kinds the evaluation projector writes and the public mirror
// selects by. The publicdisclosure validator accepts the same kinds.
const (
	ExplorerKindCatalogSnapshot     = "catalog_snapshot"
	ExplorerKindEvaluationSummary   = "evaluation_summary"
	ExplorerKindModelSummary        = "model_summary"
	ExplorerKindSuiteSummary        = "suite_summary"
	ExplorerKindMethodologySnapshot = "methodology_snapshot"
)

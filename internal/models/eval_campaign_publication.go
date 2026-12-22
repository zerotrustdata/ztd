// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package models

// EvalCampaignPublishedProofArtifacts stores content-addressed proof hashes for
// one assignment so force restore can skip rebuilding unchanged audit exports.
type EvalCampaignPublishedProofArtifacts struct {
	DatabaseSHA256      string `json:"database_sha256"`
	AgentTraceSHA256    string `json:"agent_trace_sha256,omitempty"`
	ScenarioInputSHA256 string `json:"scenario_input_sha256,omitempty"`
	ScenarioGoldSHA256  string `json:"scenario_gold_sha256,omitempty"`
}

// EvalCampaignPublicationState tracks which public projection idempotency keys
// the gateway has already exported for one campaign run.
type EvalCampaignPublicationState struct {
	SchemaVersion           string                                         `json:"schema_version"`
	RunID                   string                                         `json:"run_id"`
	PublishedIdempotency    []string                                       `json:"published_idempotency_keys"`
	PublishedProofArtifacts map[string]EvalCampaignPublishedProofArtifacts `json:"published_proof_artifacts"`
	LastPublishedSequence   int64                                          `json:"last_published_sequence"`
}

// EvalCampaignPublicationDiscardResponse confirms that the gateway discarded
// one run's publication.
type EvalCampaignPublicationDiscardResponse struct {
	RunID     string `json:"run_id"`
	Discarded bool   `json:"discarded"`
}

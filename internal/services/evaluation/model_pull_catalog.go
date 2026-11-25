// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/llamacpp"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// DefaultModelPullCatalogRelPath is the checked-in catalog `ztd eval models
// pull` selects from.
const DefaultModelPullCatalogRelPath = "eval/model-pull-catalog.json"

// ModelPullCatalog lists the models `ztd eval models pull` can stage on the
// provider and how each is staged.
type ModelPullCatalog struct {
	Description string           `json:"description"`
	Models      []ModelPullEntry `json:"models"`
}

// ModelPullEntry is one pull catalog model.
type ModelPullEntry struct {
	VariantID      string           `json:"variant_id"`
	ServedModelTag string           `json:"served_model_tag"`
	ModelFamily    string           `json:"model_family"`
	ParameterCount string           `json:"parameter_count"`
	Quantization   string           `json:"quantization"`
	ContextLimit   uint32           `json:"context_limit,omitempty"`
	Notes          string           `json:"notes,omitempty"`
	Staging        ModelPullStaging `json:"staging"`
}

// ModelPullStaging describes how one catalog model is staged on the provider.
// Ollama pulls ollama_pull. A managed llama.cpp runtime stages the pinned
// hf_gguf_files of hf_gguf_repo at hf_gguf_revision under llamacpp_model_id.
type ModelPullStaging struct {
	Method          string          `json:"method"`
	Status          string          `json:"status,omitempty"`
	HFRepo          string          `json:"hf_repo,omitempty"`
	HFGGUFRepo      string          `json:"hf_gguf_repo,omitempty"`
	HFGGUFFile      string          `json:"hf_gguf_file,omitempty"`
	HFGGUFRevision  string          `json:"hf_gguf_revision,omitempty"`
	HFGGUFFiles     []ModelPullFile `json:"hf_gguf_files,omitempty"`
	LlamaCppModelID string          `json:"llamacpp_model_id,omitempty"`
	OllamaPull      string          `json:"ollama_pull,omitempty"`
	OllamaPullError string          `json:"ollama_pull_error,omitempty"`
	Alias           string          `json:"alias,omitempty"`
}

// ModelPullFile is one pinned GGUF file of a Hugging Face repository: its
// path at the pinned revision, the SHA-256 of its content (the LFS oid), and
// its size.
type ModelPullFile struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// LlamaCppPinned reports whether the entry carries a llama.cpp stage pin.
func (s ModelPullStaging) LlamaCppPinned() bool {
	return s.HFGGUFRepo != "" && s.HFGGUFRevision != "" && s.LlamaCppModelID != "" && len(s.HFGGUFFiles) > 0
}

// LlamaCppStageRequest builds the governed stage payload for the entry's pin
// and validates it as the Operator will (llamacpp.ValidateStageRequest).
func (e ModelPullEntry) LlamaCppStageRequest(executionID string, timeoutSeconds int32) (*operatorv1.LlamaCppModelStageRequested, error) {
	request := &operatorv1.LlamaCppModelStageRequested{
		ExecutionId:    executionID,
		ModelId:        e.Staging.LlamaCppModelID,
		HfRepo:         e.Staging.HFGGUFRepo,
		Revision:       e.Staging.HFGGUFRevision,
		TimeoutSeconds: timeoutSeconds,
	}
	for _, file := range e.Staging.HFGGUFFiles {
		request.Files = append(request.Files, &operatorv1.LlamaCppModelStageFile{Path: file.Path, Sha256: file.SHA256, SizeBytes: file.SizeBytes})
	}
	if err := llamacpp.ValidateStageRequest(request); err != nil {
		return nil, fmt.Errorf("evaluation: %s llama.cpp stage pin: %w", e.VariantID, err)
	}
	return request, nil
}

// LoadModelPullCatalog reads the checked-in model pull catalog.
func LoadModelPullCatalog(path string) (*ModelPullCatalog, error) {
	if path == "" {
		path = DefaultModelPullCatalogRelPath
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("evaluation: load model pull catalog: %w", err)
	}
	catalog := &ModelPullCatalog{}
	if err := json.Unmarshal(data, catalog); err != nil {
		return nil, fmt.Errorf("evaluation: load model pull catalog: decode: %w", err)
	}
	if len(catalog.Models) == 0 {
		return nil, fmt.Errorf("evaluation: load model pull catalog: %w", constants.ErrMissingRequiredField)
	}
	return catalog, nil
}

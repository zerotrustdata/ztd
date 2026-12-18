// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// TrainingManifestSchemaVersion versions the training.json provenance record.
const (
	TrainingManifestSchemaVersion = "lora-training.v1"
	TrainingObjectiveSFT          = "sft"
	TrainingObjectiveSMPO         = "smpo"
	DefaultSMPOBeta               = 1.0
	DefaultSMPOTargetMargin       = 0.45
	DefaultSMPOLossType           = "smooth_lower_bound"
)

// TrainingSource is one `ztd eval query --output-dir` bundle blended into a
// training set.
type TrainingSource struct {
	Dir                 string `json:"dir"`
	ConversationsSHA256 string `json:"conversations_sha256"`
	Conversations       int    `json:"conversations"`
}

// TrainingBlend is the seeded shuffle of every conversation in its sources.
type TrainingBlend struct {
	Rows    []CuratedConversationJSONLRow
	Sources []TrainingSource
}

// TrainingHyperparameters are the trainer settings recorded with a training set.
type TrainingHyperparameters struct {
	Epochs                int     `json:"epochs"`
	Rank                  int     `json:"rank"`
	LearningRate          float64 `json:"learning_rate"`
	MaxLength             int     `json:"max_length"`
	Seed                  uint64  `json:"seed"`
	GradAccum             int     `json:"grad_accum,omitempty"`
	LoraTargets           string  `json:"lora_targets,omitempty"`
	Objective             string  `json:"objective,omitempty"`
	SMPOBeta              float64 `json:"smpo_beta,omitempty"`
	SMPOTargetMargin      float64 `json:"smpo_target_margin,omitempty"`
	SMPOLossType          string  `json:"smpo_loss_type,omitempty"`
	SMPOSFTRatio          float64 `json:"smpo_sft_ratio,omitempty"`
	SMPOReference         string  `json:"smpo_reference,omitempty"`
	SMPOThoughtWeight     float64 `json:"smpo_thought_weight,omitempty"`
	SMPOIgnorePairWeights bool    `json:"smpo_ignore_pair_weights,omitempty"`
	CudaMemFraction       float64 `json:"cuda_mem_fraction,omitempty"`
	EnableThinking        string  `json:"enable_thinking,omitempty"`
	No4Bit                bool    `json:"no_4bit,omitempty"`
}

// ValidateEnableThinking validates the optional chat-template thinking mode
// passed to scripts/lora.py (empty uses the trainer default "auto").
func ValidateEnableThinking(raw string) error {
	switch raw {
	case "", "auto", "on", "off":
		return nil
	default:
		return fmt.Errorf("evaluation: invalid --enable-thinking %q (valid: auto, on, off): %w", raw, constants.ErrEvaluationFlagsInvalid)
	}
}

// ValidateSoupTerms validates repeatable WEIGHT=ADAPTER_DIR terms passed to
// scripts/lora_merge.py --soup.
func ValidateSoupTerms(terms []string) error {
	for _, raw := range terms {
		eq := strings.IndexByte(raw, '=')
		if eq <= 0 || eq == len(raw)-1 {
			return fmt.Errorf("evaluation: invalid --soup %q (expected WEIGHT=ADAPTER_DIR): %w", raw, constants.ErrEvaluationFlagsInvalid)
		}
		weightStr := strings.TrimSpace(raw[:eq])
		dirStr := strings.TrimSpace(raw[eq+1:])
		if dirStr == "" {
			return fmt.Errorf("evaluation: invalid --soup %q (empty adapter directory): %w", raw, constants.ErrEvaluationFlagsInvalid)
		}
		w, err := strconv.ParseFloat(weightStr, 64)
		if err != nil || math.IsNaN(w) || math.IsInf(w, 0) {
			return fmt.Errorf("evaluation: invalid --soup %q (invalid finite weight %q): %w", raw, weightStr, constants.ErrEvaluationFlagsInvalid)
		}
	}
	return nil
}

// ValidateLoraTargets validates the optional LoRA target-module selector passed
// to scripts/lora.py (empty uses the trainer default "all").
func ValidateLoraTargets(raw string) error {
	switch raw {
	case "", "all", "mlp", "attn":
		return nil
	default:
		return fmt.Errorf("evaluation: invalid --lora-targets %q (valid: all, mlp, attn): %w", raw, constants.ErrEvaluationFlagsInvalid)
	}
}

// ValidateTrainingObjective validates the trainer objective (empty defaults to sft).
func ValidateTrainingObjective(raw string) error {
	switch raw {
	case "", TrainingObjectiveSFT, TrainingObjectiveSMPO:
		return nil
	default:
		return fmt.Errorf("evaluation: invalid --objective %q (valid: sft, smpo): %w", raw, constants.ErrEvaluationFlagsInvalid)
	}
}

// ValidateSMPOLossType validates the SMPO per-pair margin loss shape.
func ValidateSMPOLossType(raw string) error {
	switch raw {
	case "", "smooth_lower_bound", "sigmoid", "hinge", "ipo":
		return nil
	default:
		return fmt.Errorf("evaluation: invalid --smpo-loss-type %q (valid: smooth_lower_bound, sigmoid, hinge, ipo): %w", raw, constants.ErrEvaluationFlagsInvalid)
	}
}

// ValidateSMPOReference validates the SMPO margin anchor mode.
func ValidateSMPOReference(raw string) error {
	switch raw {
	case "", "none", "base":
		return nil
	default:
		return fmt.Errorf("evaluation: invalid --smpo-reference %q (valid: none, base): %w", raw, constants.ErrEvaluationFlagsInvalid)
	}
}

// SMPOTrainingBlend is the seeded shuffle of every preference pair in its sources.
type SMPOTrainingBlend struct {
	Rows    []CuratedSMPOJSONLRow
	Sources []TrainingSource
}

// TrainingManifest is training.json: the base model, the blended sources, and
// the hyperparameters that produced an adapter.
type TrainingManifest struct {
	SchemaVersion  string `json:"schema_version"`
	VariantID      string `json:"variant_id"`
	ServedModelTag string `json:"served_model_tag"`
	ModelDigest    string `json:"model_digest"`
	ProviderClass  string `json:"provider_class"`
	// BaseWeights is the Hugging Face checkpoint trained in place of the
	// served GGUF; the trainer refuses it unless it matches that GGUF.
	BaseWeights     string                  `json:"base_weights,omitempty"`
	Conversations   int                     `json:"conversations"`
	TrainSHA256     string                  `json:"train_sha256"`
	Sources         []TrainingSource        `json:"sources"`
	Hyperparameters TrainingHyperparameters `json:"hyperparameters"`
}

// TrainingSet locates a written training set.
type TrainingSet struct {
	OutputDir    string           `json:"output_dir"`
	TrainPath    string           `json:"train_path"`
	ManifestPath string           `json:"manifest_path"`
	AdapterDir   string           `json:"adapter_dir"`
	Manifest     TrainingManifest `json:"manifest"`
}

// LoadTrainingBlend reads conversations.jsonl from each query bundle,
// validates every row as a curated conversation, and shuffles the union with
// seed. A bundle without conversations (a grouped query) is refused.
func LoadTrainingBlend(files fs.RuntimeFileService, dirs []string, seed uint64) (*TrainingBlend, error) {
	if len(dirs) == 0 {
		return nil, fmt.Errorf("evaluation: training data: %w: no query bundles given", constants.ErrEvaluationTrainingDataInvalid)
	}
	blend := &TrainingBlend{}
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		abs, err := ValidateQueryExportDir(files, dir)
		if err != nil {
			return nil, fmt.Errorf("evaluation: training data: %w", err)
		}
		if seen[abs] {
			return nil, fmt.Errorf("evaluation: training data: %w: bundle %s given twice", constants.ErrEvaluationTrainingDataInvalid, abs)
		}
		seen[abs] = true
		rows, digest, err := readTrainingConversations(filepath.Join(abs, constants.EvaluationQueryConversationsJSONLFilename))
		if err != nil {
			return nil, err
		}
		blend.Rows = append(blend.Rows, rows...)
		blend.Sources = append(blend.Sources, TrainingSource{Dir: abs, ConversationsSHA256: digest, Conversations: len(rows)})
	}
	rng := rand.New(rand.NewPCG(seed, seed)) //nolint:gosec // reproducible blend order, not a secret
	rng.Shuffle(len(blend.Rows), func(i, j int) { blend.Rows[i], blend.Rows[j] = blend.Rows[j], blend.Rows[i] })
	return blend, nil
}

func readTrainingConversations(path string) ([]CuratedConversationJSONLRow, string, error) {
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", fmt.Errorf("evaluation: training data: %w: %s is missing; export a record query (not --group-by) with --output-dir", constants.ErrEvaluationTrainingDataInvalid, path)
	}
	if err != nil {
		return nil, "", fmt.Errorf("evaluation: training data: read %s: %w", path, err)
	}
	var rows []CuratedConversationJSONLRow
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 0, 64*1024), len(body)+1)
	for line := 1; scanner.Scan(); line++ {
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		var row CuratedConversationJSONLRow
		if err := dec.Decode(&row); err != nil {
			return nil, "", fmt.Errorf("evaluation: training data: %s line %d: %w: %w", path, line, constants.ErrEvaluationTrainingDataInvalid, err)
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			return nil, "", fmt.Errorf("evaluation: training data: %s line %d: %w: trailing data", path, line, constants.ErrEvaluationTrainingDataInvalid)
		}
		if err := ValidateCuratedConversationRow(row); err != nil {
			return nil, "", fmt.Errorf("evaluation: training data: %s line %d: %w", path, line, err)
		}
		rows = append(rows, row)
	}
	if err := scanner.Err(); err != nil {
		return nil, "", fmt.Errorf("evaluation: training data: scan %s: %w", path, err)
	}
	if len(rows) == 0 {
		return nil, "", fmt.Errorf("evaluation: training data: %w: %s holds no conversations", constants.ErrEvaluationTrainingDataInvalid, path)
	}
	sum := sha256.Sum256(body)
	return rows, hex.EncodeToString(sum[:]), nil
}

// WriteTrainingSet writes train.jsonl and training.json into a new or empty
// directory outside the runtime tree. The trainer writes the adapter into
// the adapter/ subdirectory.
func WriteTrainingSet(ctx context.Context, files fs.RuntimeFileService, outputDir string, blend *TrainingBlend, manifest TrainingManifest) (*TrainingSet, error) {
	if blend == nil || len(blend.Rows) == 0 {
		return nil, fmt.Errorf("evaluation: training set: %w: no conversations", constants.ErrEvaluationTrainingDataInvalid)
	}
	destDir, err := ValidateQueryExportDir(files, outputDir)
	if err != nil {
		return nil, fmt.Errorf("evaluation: training set: %w", err)
	}
	entries, err := os.ReadDir(destDir)
	switch {
	case err == nil && len(entries) > 0:
		return nil, fmt.Errorf("evaluation: training set: %w: %s", constants.ErrEvaluationTrainingOutputExists, destDir)
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("evaluation: training set: read %s: %w", destDir, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("evaluation: training set: %w", err)
	}
	if err := os.MkdirAll(destDir, constants.PermDirPrivate); err != nil {
		return nil, fmt.Errorf("evaluation: training set: create %s: %w", destDir, err)
	}

	var train bytes.Buffer
	enc := json.NewEncoder(&train)
	enc.SetEscapeHTML(false)
	for idx, row := range blend.Rows {
		if err := enc.Encode(row); err != nil {
			return nil, fmt.Errorf("evaluation: training set: encode row %d: %w", idx+1, err)
		}
	}
	sum := sha256.Sum256(train.Bytes())
	manifest.SchemaVersion = TrainingManifestSchemaVersion
	manifest.Conversations = len(blend.Rows)
	manifest.TrainSHA256 = hex.EncodeToString(sum[:])
	manifest.Sources = blend.Sources

	set := &TrainingSet{
		OutputDir:    destDir,
		TrainPath:    filepath.Join(destDir, constants.EvaluationTrainingSetJSONLFilename),
		ManifestPath: filepath.Join(destDir, constants.EvaluationTrainingManifestFilename),
		AdapterDir:   filepath.Join(destDir, constants.EvaluationTrainingAdapterDirname),
		Manifest:     manifest,
	}
	if err := os.WriteFile(set.TrainPath, train.Bytes(), constants.PermFilePrivate); err != nil {
		return nil, fmt.Errorf("evaluation: training set: write %s: %w", set.TrainPath, err)
	}
	manifestBody, err := marshalIndentedNoEscape(manifest)
	if err != nil {
		return nil, fmt.Errorf("evaluation: training set: marshal manifest: %w", err)
	}
	if err := os.WriteFile(set.ManifestPath, manifestBody, constants.PermFilePrivate); err != nil {
		return nil, fmt.Errorf("evaluation: training set: write %s: %w", set.ManifestPath, err)
	}
	return set, nil
}

// LoadSMPOTrainingBlend reads smpo.jsonl from each query bundle, validates
// every row as a decision-point preference pair, and shuffles the union with
// seed.
func LoadSMPOTrainingBlend(files fs.RuntimeFileService, dirs []string, seed uint64) (*SMPOTrainingBlend, error) {
	if len(dirs) == 0 {
		return nil, fmt.Errorf("evaluation: training data: %w: no query bundles given", constants.ErrEvaluationTrainingDataInvalid)
	}
	blend := &SMPOTrainingBlend{}
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		abs, err := ValidateQueryExportDir(files, dir)
		if err != nil {
			return nil, fmt.Errorf("evaluation: training data: %w", err)
		}
		if seen[abs] {
			return nil, fmt.Errorf("evaluation: training data: %w: bundle %s given twice", constants.ErrEvaluationTrainingDataInvalid, abs)
		}
		seen[abs] = true
		rows, digest, err := readTrainingSMPOPairs(filepath.Join(abs, constants.EvaluationQuerySMPOJSONLFilename))
		if err != nil {
			return nil, err
		}
		blend.Rows = append(blend.Rows, rows...)
		blend.Sources = append(blend.Sources, TrainingSource{Dir: abs, ConversationsSHA256: digest, Conversations: len(rows)})
	}
	rng := rand.New(rand.NewPCG(seed, seed)) //nolint:gosec // reproducible blend order, not a secret
	rng.Shuffle(len(blend.Rows), func(i, j int) { blend.Rows[i], blend.Rows[j] = blend.Rows[j], blend.Rows[i] })
	return blend, nil
}

func readTrainingSMPOPairs(path string) ([]CuratedSMPOJSONLRow, string, error) {
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", fmt.Errorf("evaluation: training data: %w: %s is missing; export preference pairs with 'ztd eval query --format smpo --output-dir'", constants.ErrEvaluationTrainingDataInvalid, path)
	}
	if err != nil {
		return nil, "", fmt.Errorf("evaluation: training data: read %s: %w", path, err)
	}
	var rows []CuratedSMPOJSONLRow
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 0, 64*1024), len(body)+1)
	for line := 1; scanner.Scan(); line++ {
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		var row CuratedSMPOJSONLRow
		if err := dec.Decode(&row); err != nil {
			return nil, "", fmt.Errorf("evaluation: training data: %s line %d: %w: %w", path, line, constants.ErrEvaluationTrainingDataInvalid, err)
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			return nil, "", fmt.Errorf("evaluation: training data: %s line %d: %w: trailing data", path, line, constants.ErrEvaluationTrainingDataInvalid)
		}
		if err := ValidateCuratedSMPORow(row); err != nil {
			return nil, "", fmt.Errorf("evaluation: training data: %s line %d: %w", path, line, err)
		}
		rows = append(rows, row)
	}
	if err := scanner.Err(); err != nil {
		return nil, "", fmt.Errorf("evaluation: training data: scan %s: %w", path, err)
	}
	if len(rows) == 0 {
		return nil, "", fmt.Errorf("evaluation: training data: %w: %s holds no preference pairs", constants.ErrEvaluationTrainingDataInvalid, path)
	}
	sum := sha256.Sum256(body)
	return rows, hex.EncodeToString(sum[:]), nil
}

// WriteSMPOTrainingSet writes shuffled SMPO preference pairs to train.jsonl
// and provenance to training.json into a new or empty directory outside .ztd/.
func WriteSMPOTrainingSet(ctx context.Context, files fs.RuntimeFileService, outputDir string, blend *SMPOTrainingBlend, manifest TrainingManifest) (*TrainingSet, error) {
	if blend == nil || len(blend.Rows) == 0 {
		return nil, fmt.Errorf("evaluation: training set: %w: no preference pairs", constants.ErrEvaluationTrainingDataInvalid)
	}
	destDir, err := ValidateQueryExportDir(files, outputDir)
	if err != nil {
		return nil, fmt.Errorf("evaluation: training set: %w", err)
	}
	entries, err := os.ReadDir(destDir)
	switch {
	case err == nil && len(entries) > 0:
		return nil, fmt.Errorf("evaluation: training set: %w: %s", constants.ErrEvaluationTrainingOutputExists, destDir)
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("evaluation: training set: read %s: %w", destDir, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("evaluation: training set: %w", err)
	}
	if err := os.MkdirAll(destDir, constants.PermDirPrivate); err != nil {
		return nil, fmt.Errorf("evaluation: training set: create %s: %w", destDir, err)
	}

	var train bytes.Buffer
	enc := json.NewEncoder(&train)
	enc.SetEscapeHTML(false)
	for idx, row := range blend.Rows {
		if err := enc.Encode(row); err != nil {
			return nil, fmt.Errorf("evaluation: training set: encode row %d: %w", idx+1, err)
		}
	}
	sum := sha256.Sum256(train.Bytes())
	manifest.SchemaVersion = TrainingManifestSchemaVersion
	manifest.Conversations = len(blend.Rows)
	manifest.TrainSHA256 = hex.EncodeToString(sum[:])
	manifest.Sources = blend.Sources

	set := &TrainingSet{
		OutputDir:    destDir,
		TrainPath:    filepath.Join(destDir, constants.EvaluationTrainingSetJSONLFilename),
		ManifestPath: filepath.Join(destDir, constants.EvaluationTrainingManifestFilename),
		AdapterDir:   filepath.Join(destDir, constants.EvaluationTrainingAdapterDirname),
		Manifest:     manifest,
	}
	if err := os.WriteFile(set.TrainPath, train.Bytes(), constants.PermFilePrivate); err != nil {
		return nil, fmt.Errorf("evaluation: training set: write %s: %w", set.TrainPath, err)
	}
	manifestBody, err := marshalIndentedNoEscape(manifest)
	if err != nil {
		return nil, fmt.Errorf("evaluation: training set: marshal manifest: %w", err)
	}
	if err := os.WriteFile(set.ManifestPath, manifestBody, constants.PermFilePrivate); err != nil {
		return nil, fmt.Errorf("evaluation: training set: write %s: %w", set.ManifestPath, err)
	}
	return set, nil
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package pareto

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

var paretoRunIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// ValidateRunID ensures a Pareto run ID is a safe single path segment (no traversal).
func ValidateRunID(runID string) error {
	trimmed := strings.TrimSpace(runID)
	if !paretoRunIDRe.MatchString(trimmed) || strings.Contains(trimmed, "..") {
		return fmt.Errorf("%w: invalid run_id %q", constants.ErrEvaluationParetoBundleInvalid, runID)
	}
	return nil
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func runDirRel(runID string) string {
	return path.Join(constants.EvaluationParetoPath, runID)
}

func bundleFileRel(runID string) string {
	return path.Join(runDirRel(runID), constants.EvaluationParetoBundleFilename)
}

func digestFileRel(runID string) string {
	return path.Join(runDirRel(runID), constants.EvaluationParetoDigestFilename)
}

// SaveBundle persists a Pareto Bundle and its SHA-256 sidecar through RuntimeFileService.
func SaveBundle(ctx context.Context, fileSvc fs.RuntimeFileService, bundle *Bundle) (string, error) {
	if fileSvc == nil {
		return "", fmt.Errorf("%w: runtime file service is nil", constants.ErrFileServiceInit)
	}
	if bundle == nil {
		return "", fmt.Errorf("%w: bundle is required", constants.ErrEvaluationParetoBundleInvalid)
	}
	if err := ValidateRunID(bundle.RunID); err != nil {
		return "", err
	}

	raw, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return "", fmt.Errorf("pareto store: marshal bundle: %w", err)
	}
	raw = append(raw, '\n')
	digest := sha256Hex(raw)

	if err := fileSvc.MkdirAll(ctx, runDirRel(bundle.RunID), constants.PermDirPrivate); err != nil {
		return "", fmt.Errorf("pareto store: create run dir: %w", err)
	}
	if err := fileSvc.WriteFile(ctx, bundleFileRel(bundle.RunID), raw, constants.PermFilePrivate); err != nil {
		return "", fmt.Errorf("pareto store: write bundle: %w", err)
	}
	if err := fileSvc.WriteFile(ctx, digestFileRel(bundle.RunID), []byte(digest+"\n"), constants.PermFilePrivate); err != nil {
		return "", fmt.Errorf("pareto store: write digest sidecar: %w", err)
	}
	return digest, nil
}

// LoadBundleBytes reads the persisted bundle JSON bytes and SHA-256 sidecar.
func LoadBundleBytes(ctx context.Context, fileSvc fs.RuntimeFileService, runID string) ([]byte, string, error) {
	if fileSvc == nil {
		return nil, "", fmt.Errorf("%w: runtime file service is nil", constants.ErrFileServiceInit)
	}
	if err := ValidateRunID(runID); err != nil {
		return nil, "", err
	}
	bundleBytes, err := fileSvc.ReadFile(ctx, bundleFileRel(runID))
	if err != nil {
		if errors.Is(err, constants.ErrNotFound) {
			return nil, "", fmt.Errorf("%w: %q", constants.ErrEvaluationParetoRunNotFound, runID)
		}
		return nil, "", fmt.Errorf("pareto store: read bundle %q: %w", runID, err)
	}
	digestBytes, err := fileSvc.ReadFile(ctx, digestFileRel(runID))
	if err != nil {
		if errors.Is(err, constants.ErrNotFound) {
			return nil, "", fmt.Errorf("%w: missing digest sidecar for %q", constants.ErrEvaluationParetoDigestMismatch, runID)
		}
		return nil, "", fmt.Errorf("pareto store: read digest %q: %w", runID, err)
	}
	return bundleBytes, strings.TrimSpace(string(digestBytes)), nil
}

// ListRunIDs returns all persisted Pareto run IDs sorted lexicographically.
func ListRunIDs(ctx context.Context, fileSvc fs.RuntimeFileService) ([]string, error) {
	if fileSvc == nil {
		return nil, fmt.Errorf("%w: runtime file service is nil", constants.ErrFileServiceInit)
	}
	entries, err := fileSvc.ReadDir(ctx, constants.EvaluationParetoPath)
	if err != nil {
		if errors.Is(err, constants.ErrNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("pareto store: list runs: %w", err)
	}
	ids := make([]string, 0, len(entries))
	for _, ent := range entries {
		if ent.IsDir() {
			ids = append(ids, ent.Name())
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// VerifyBundleBytes performs deterministic, offline verification of a Pareto
// bundle: SHA-256 sidecar match, schema validation, cryptographic receipt
// presence on governed calls, and exact recomputation of all profile metrics
// and Pareto dominance flags.
func VerifyBundleBytes(bundleBytes []byte, expectedSHA256 string) (*VerifyReport, error) {
	actualSHA256 := sha256Hex(bundleBytes)
	if !strings.EqualFold(strings.TrimSpace(expectedSHA256), actualSHA256) {
		return nil, fmt.Errorf("%w: expected %s, got %s", constants.ErrEvaluationParetoDigestMismatch, expectedSHA256, actualSHA256)
	}

	var bundle Bundle
	if err := json.Unmarshal(bundleBytes, &bundle); err != nil {
		return nil, fmt.Errorf("%w: decode JSON: %w", constants.ErrEvaluationParetoBundleInvalid, err)
	}
	if bundle.SchemaVersion != BundleSchemaVersion {
		return nil, fmt.Errorf("%w: unsupported schema_version %q", constants.ErrEvaluationParetoBundleInvalid, bundle.SchemaVersion)
	}
	if err := ValidateRunID(bundle.RunID); err != nil {
		return nil, err
	}
	if len(bundle.Profiles) == 0 {
		return nil, fmt.Errorf("%w: profiles are required", constants.ErrEvaluationParetoBundleInvalid)
	}
	seenProfiles := make(map[HarnessProfile]struct{}, len(bundle.Profiles))
	for _, p := range bundle.Profiles {
		if _, err := ParseProfile(string(p)); err != nil {
			return nil, fmt.Errorf("%w: %w", constants.ErrEvaluationParetoBundleInvalid, err)
		}
		if _, dup := seenProfiles[p]; dup {
			return nil, fmt.Errorf("%w: duplicate profile %q", constants.ErrEvaluationParetoBundleInvalid, p)
		}
		seenProfiles[p] = struct{}{}
	}

	governedCalls := 0
	receiptedCalls := 0
	for _, task := range bundle.Tasks {
		if _, err := ParseProfile(string(task.Profile)); err != nil {
			return nil, fmt.Errorf("%w: task %s has invalid profile %q", constants.ErrEvaluationParetoBundleInvalid, task.TaskID, task.Profile)
		}
		if !task.Profile.IsGoverned() {
			continue
		}
		for _, call := range task.Calls {
			governedCalls++
			hasReceipt := strings.TrimSpace(call.ReceiptDigestSHA256) != ""
			hasSuspension := strings.TrimSpace(call.SuspendedTxHash) != ""
			if !hasReceipt && !hasSuspension {
				return nil, fmt.Errorf("%w: governed call %s#%d (%s) missing receipt digest or suspension hash",
					constants.ErrEvaluationParetoEvidenceInvalid, task.TaskID, call.Sequence, call.ToolName)
			}
			if hasReceipt && !isValidSHA256Hex(call.ReceiptDigestSHA256) {
				return nil, fmt.Errorf("%w: governed call %s#%d (%s) has invalid receipt_digest_sha256",
					constants.ErrEvaluationParetoEvidenceInvalid, task.TaskID, call.Sequence, call.ToolName)
			}
			receiptedCalls++
		}
	}

	recomputed := ComputeSummaries(bundle.Profiles, bundle.Tasks)
	if len(recomputed) != len(bundle.Summaries) {
		return nil, fmt.Errorf("%w: recorded %d summaries, recomputed %d",
			constants.ErrEvaluationParetoMetricMismatch, len(bundle.Summaries), len(recomputed))
	}
	for i := range recomputed {
		if recomputed[i] != bundle.Summaries[i] {
			return nil, fmt.Errorf("%w: summary for profile %q differs from recomputed task records",
				constants.ErrEvaluationParetoMetricMismatch, recomputed[i].Profile)
		}
	}

	return &VerifyReport{
		RunID:             bundle.RunID,
		Valid:             true,
		BundleSHA256:      actualSHA256,
		TaskCount:         len(bundle.Tasks),
		GovernedCallCount: governedCalls,
		ReceiptedCount:    receiptedCalls,
		Summaries:         recomputed,
	}, nil
}

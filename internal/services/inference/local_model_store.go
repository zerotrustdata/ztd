// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
)

// LocalModelState classifies the on-disk state of one manifest artifact inside
// .ztd/models/.
type LocalModelState string

const (
	LocalModelStateVerified         LocalModelState = "verified"
	LocalModelStatePresentUnhashed  LocalModelState = "present_unhashed"
	LocalModelStateMissing          LocalModelState = "missing"
	LocalModelStateSizeMismatch     LocalModelState = "size_mismatch"
	LocalModelStateDigestMismatch   LocalModelState = "digest_mismatch"
	LocalModelStateMetadataMismatch LocalModelState = "metadata_mismatch"
)

// LocalModelEntryStatus describes one manifest artifact's state in .ztd/models/.
type LocalModelEntryStatus struct {
	ID            string          `json:"id"`
	Role          LocalModelRole  `json:"role"`
	Filename      string          `json:"filename"`
	RelPath       string          `json:"rel_path"`
	ExpectedBytes int64           `json:"expected_bytes"`
	ActualBytes   int64           `json:"actual_bytes"`
	ExpectedSHA   string          `json:"expected_sha256"`
	ActualSHA     string          `json:"actual_sha256,omitempty"`
	State         LocalModelState `json:"state"`
	Detail        string          `json:"detail,omitempty"`
}

// LocalModelsInspection is the read-only inventory produced by
// InspectLocalModels.
type LocalModelsInspection struct {
	ModelsRoot string                  `json:"models_root"`
	Artifacts  []LocalModelEntryStatus `json:"artifacts"`
	Untracked  []string                `json:"untracked,omitempty"`
}

// InspectLocalModelsOptions configures read-only inspection of .ztd/models/.
type InspectLocalModelsOptions struct {
	// ArtifactIDs narrows inspection to specific IDs (empty inspects all manifest artifacts).
	ArtifactIDs []string
	// VerifyDigests performs full streaming SHA-256 and GGUF header checks
	// instead of fast size-only checks.
	VerifyDigests bool
}

// ModelStageProgress reports structured download/verification progress.
type ModelStageProgress struct {
	ArtifactID   string `json:"artifact_id"`
	Phase        string `json:"phase"` // "skipped", "downloading", "verifying", "promoted", "importing"
	Mirror       string `json:"mirror,omitempty"`
	BytesDone    int64  `json:"bytes_done"`
	BytesTotal   int64  `json:"bytes_total"`
	ResumedBytes int64  `json:"resumed_bytes,omitempty"`
}

// StageModelPackOptions configures StageModelPack.
type StageModelPackOptions struct {
	// Artifacts is the exact ordered list of manifest artifacts to stage.
	Artifacts []ModelArtifactSpec
	// MirrorOverride prepends an explicit HTTPS base URL (or full file URL
	// when staging a single artifact) ahead of the manifest's mirrors.
	MirrorOverride string
	// RootCAs optionally overrides trusted roots (used by TLS integration tests).
	RootCAs *x509.CertPool
	// Transport optionally overrides the HTTP RoundTripper (used by hermetic unit tests).
	Transport http.RoundTripper
	// Progress receives optional structured progress callbacks.
	Progress func(ModelStageProgress)
}

// StageModelResult summarizes one artifact staged or verified by StageModelPack
// or ImportModelBundle.
type StageModelResult struct {
	ArtifactID   string `json:"artifact_id"`
	RelPath      string `json:"rel_path"`
	SizeBytes    int64  `json:"size_bytes"`
	SHA256       string `json:"sha256"`
	Skipped      bool   `json:"skipped"`
	ResumedBytes int64  `json:"resumed_bytes,omitempty"`
	Source       string `json:"source"`
}

// ImportModelBundleOptions configures ImportModelBundle (strictly offline).
type ImportModelBundleOptions struct {
	// BundlePath is a local directory or .tar / .tar.gz / .tgz sovereign bundle.
	BundlePath string
	// Artifacts is the exact list of manifest artifacts required from the bundle.
	// When empty, every manifest artifact present in the bundle is imported.
	Artifacts []ModelArtifactSpec
	// Progress receives optional structured progress callbacks.
	Progress func(ModelStageProgress)
}

// PruneLocalModelsResult reports untracked entries discovered (and removed
// when DryRun is false) under .ztd/models/.
type PruneLocalModelsResult struct {
	DryRun         bool     `json:"dry_run"`
	Removed        []string `json:"removed,omitempty"`
	ReclaimedBytes int64    `json:"reclaimed_bytes"`
}

// LocalModelRelDir returns the RuntimeFileService-relative directory for one
// model ID: "models/<id>".
func LocalModelRelDir(modelID string) string {
	return path.Join(constants.LocalModelsDirname, modelID)
}

// LocalModelRelPath returns the RuntimeFileService-relative GGUF path:
// "models/<id>/<filename>".
func LocalModelRelPath(spec ModelArtifactSpec) string {
	return path.Join(constants.LocalModelsDirname, spec.ID, spec.Filename)
}

func localModelPartRelPath(spec ModelArtifactSpec) string {
	return path.Join(constants.LocalModelsDirname, constants.LocalModelsStagingDirname, spec.ID, spec.Filename+constants.LocalModelsPartSuffix)
}

func localModelLockRelPath(modelID string) string {
	return path.Join(constants.LocalModelsDirname, constants.LocalModelsStagingDirname, modelID+constants.LocalModelsLockSuffix)
}

// InspectLocalModels performs a pure read-only audit of .ztd/models/ through
// RuntimeFileService. It never creates directories, downloads files, or mutates
// runtime state (INV-CODE-03, INV-CODE-12).
func InspectLocalModels(
	ctx context.Context,
	fileSvc fs.RuntimeFileService,
	manifest *ModelManifest,
	opts InspectLocalModelsOptions,
) (*LocalModelsInspection, error) {
	if fileSvc == nil {
		return nil, fmt.Errorf("local models: inspect: %w", constants.ErrMissingRequiredField)
	}
	if manifest == nil {
		return nil, constants.ErrModelManifestInvalid
	}

	selected, err := selectManifestArtifacts(manifest, opts.ArtifactIDs)
	if err != nil {
		return nil, err
	}

	result := &LocalModelsInspection{
		ModelsRoot: fileSvc.Resolve(constants.LocalModelsDirname),
		Artifacts:  make([]LocalModelEntryStatus, 0, len(selected)),
	}
	for _, spec := range selected {
		status, err := inspectSingleModel(ctx, fileSvc, spec, opts.VerifyDigests)
		if err != nil {
			return nil, err
		}
		result.Artifacts = append(result.Artifacts, status)
	}

	untracked, err := listUntrackedModelEntries(ctx, fileSvc, manifest)
	if err != nil {
		return nil, err
	}
	result.Untracked = untracked
	return result, nil
}

// VerifyLocalModels performs full streaming 4 MiB SHA-256 and GGUF header
// verification on the requested (or all present) manifest models. Any missing,
// corrupt, or header-mismatched artifact fails closed with its sentinel error.
func VerifyLocalModels(
	ctx context.Context,
	fileSvc fs.RuntimeFileService,
	manifest *ModelManifest,
	artifactIDs []string,
) (*LocalModelsInspection, error) {
	inspection, err := InspectLocalModels(ctx, fileSvc, manifest, InspectLocalModelsOptions{
		ArtifactIDs:   artifactIDs,
		VerifyDigests: true,
	})
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, entry := range inspection.Artifacts {
		switch entry.State {
		case LocalModelStateVerified:
			continue
		case LocalModelStateMissing:
			if len(artifactIDs) > 0 {
				errs = append(errs, fmt.Errorf("model %q missing: %w", entry.ID, constants.ErrModelOfflineMissing))
			}
		case LocalModelStateSizeMismatch, LocalModelStateDigestMismatch:
			errs = append(errs, fmt.Errorf("model %q (%s): %w", entry.ID, entry.Detail, constants.ErrModelDigestMismatch))
		case LocalModelStateMetadataMismatch:
			errs = append(errs, fmt.Errorf("model %q (%s): %w", entry.ID, entry.Detail, constants.ErrModelGGUFMetadataMismatch))
		}
	}
	if len(errs) > 0 {
		return inspection, errors.Join(errs...)
	}
	return inspection, nil
}

// StageModelPack explicitly downloads, resumes, verifies, and atomically
// promotes each requested artifact into .ztd/models/<id>/<filename>. Any size,
// SHA-256, or GGUF metadata mismatch deletes the corrupt .part file and fails
// closed without touching the destination.
func StageModelPack(
	ctx context.Context,
	fileSvc fs.RuntimeFileService,
	manifest *ModelManifest,
	opts StageModelPackOptions,
) ([]StageModelResult, error) {
	if fileSvc == nil {
		return nil, fmt.Errorf("local models: stage: %w", constants.ErrMissingRequiredField)
	}
	if manifest == nil {
		return nil, constants.ErrModelManifestInvalid
	}
	if len(opts.Artifacts) == 0 {
		return nil, fmt.Errorf("local models: stage: no artifacts selected: %w", constants.ErrMissingRequiredField)
	}
	if opts.MirrorOverride != "" {
		if err := validateHTTPSMirrorURL(opts.MirrorOverride); err != nil {
			return nil, fmt.Errorf("local models: mirror override: %w", err)
		}
		parsedOverride, err := url.Parse(opts.MirrorOverride)
		if err != nil {
			return nil, fmt.Errorf("local models: mirror override: %w", err)
		}
		if len(opts.Artifacts) > 1 && strings.HasSuffix(strings.ToLower(parsedOverride.Path), ".gguf") {
			return nil, fmt.Errorf("local models: mirror override %q points to a single .gguf file but %d artifacts were requested: %w",
				parsedOverride.Redacted(), len(opts.Artifacts), constants.ErrModelStageRequestInvalid)
		}
	}
	if err := fileSvc.MkdirAll(ctx, constants.LocalModelsDirname, constants.PermDirStandard); err != nil {
		return nil, fmt.Errorf("local models: create models dir: %w", err)
	}

	httpClient := newLocalModelHTTPClient(opts.RootCAs, opts.Transport)
	results := make([]StageModelResult, 0, len(opts.Artifacts))
	for _, spec := range opts.Artifacts {
		if err := ctx.Err(); err != nil {
			return results, err
		}
		res, err := stageSingleModel(ctx, fileSvc, httpClient, spec, opts.MirrorOverride, opts.Progress)
		if err != nil {
			return results, err
		}
		results = append(results, res)
	}
	return results, nil
}

// ImportModelBundle stages verified GGUF artifacts strictly offline from a
// local directory or .tar / .tar.gz / .tgz sovereign bundle into .ztd/models/.
// Every candidate file is verified against the binary's compiled-in manifest
// SHA-256 and GGUF metadata before promotion; zero network calls are made.
func ImportModelBundle(
	ctx context.Context,
	fileSvc fs.RuntimeFileService,
	manifest *ModelManifest,
	opts ImportModelBundleOptions,
) ([]StageModelResult, error) {
	if fileSvc == nil {
		return nil, fmt.Errorf("local models: import bundle: %w", constants.ErrMissingRequiredField)
	}
	if manifest == nil {
		return nil, constants.ErrModelManifestInvalid
	}
	bundlePath := strings.TrimSpace(opts.BundlePath)
	if bundlePath == "" {
		return nil, fmt.Errorf("local models: import bundle: bundle path is required: %w", constants.ErrModelBundleInvalid)
	}
	info, err := os.Stat(bundlePath)
	if err != nil {
		return nil, fmt.Errorf("local models: import bundle %q: %w: %w", bundlePath, constants.ErrModelBundleInvalid, err)
	}
	if err := fileSvc.MkdirAll(ctx, constants.LocalModelsDirname, constants.PermDirStandard); err != nil {
		return nil, fmt.Errorf("local models: import bundle: create models dir: %w", err)
	}

	wanted := opts.Artifacts
	requireAll := len(wanted) > 0
	if !requireAll {
		wanted = manifest.Artifacts
	}
	wantedByFilename := make(map[string]ModelArtifactSpec, len(wanted))
	for _, spec := range wanted {
		wantedByFilename[spec.Filename] = spec
	}

	resultsByID := make(map[string]StageModelResult, len(wanted))
	if info.IsDir() {
		if err := importFromDirectory(ctx, fileSvc, bundlePath, wantedByFilename, resultsByID, opts.Progress); err != nil {
			return nil, err
		}
	} else {
		if err := importFromTarArchive(ctx, fileSvc, bundlePath, wantedByFilename, resultsByID, opts.Progress); err != nil {
			return nil, err
		}
	}

	// Preserve deterministic manifest order and enforce completeness when
	// specific artifacts were requested.
	results := make([]StageModelResult, 0, len(resultsByID))
	for _, spec := range wanted {
		if res, ok := resultsByID[spec.ID]; ok {
			results = append(results, res)
			continue
		}
		// Check whether the artifact was already verified in .ztd/models/.
		existing, err := inspectSingleModel(ctx, fileSvc, spec, true)
		if err != nil {
			return nil, err
		}
		if existing.State == LocalModelStateVerified {
			results = append(results, StageModelResult{
				ArtifactID: spec.ID,
				RelPath:    existing.RelPath,
				SizeBytes:  existing.ActualBytes,
				SHA256:     existing.ActualSHA,
				Skipped:    true,
				Source:     "local-store",
			})
			continue
		}
		if requireAll {
			return results, fmt.Errorf("local models: bundle missing required artifact %q (%s): %w", spec.ID, spec.Filename, constants.ErrModelOfflineMissing)
		}
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("local models: bundle %q contains no recognized manifest GGUF files: %w", bundlePath, constants.ErrModelBundleInvalid)
	}
	return results, nil
}

// PruneLocalModels discovers and (when !dryRun) removes model directories and
// stale staging entries under .ztd/models/ that are not referenced by manifest.
func PruneLocalModels(
	ctx context.Context,
	fileSvc fs.RuntimeFileService,
	manifest *ModelManifest,
	dryRun bool,
) (*PruneLocalModelsResult, error) {
	if fileSvc == nil {
		return nil, fmt.Errorf("local models: prune: %w", constants.ErrMissingRequiredField)
	}
	if manifest == nil {
		return nil, constants.ErrModelManifestInvalid
	}
	untracked, err := listUntrackedModelEntries(ctx, fileSvc, manifest)
	if err != nil {
		return nil, err
	}
	stagingPrefix := path.Join(constants.LocalModelsDirname, constants.LocalModelsStagingDirname) + "/"
	result := &PruneLocalModelsResult{
		DryRun:  dryRun,
		Removed: make([]string, 0, len(untracked)),
	}
	for _, rel := range untracked {
		// Never RemoveAll .staging/ itself while concurrent staging locks may be held.
		if rel == path.Join(constants.LocalModelsDirname, constants.LocalModelsStagingDirname) {
			continue
		}
		if !dryRun && strings.HasPrefix(rel, stagingPrefix) {
			rest := strings.TrimPrefix(rel, stagingPrefix)
			if modelID, _, hasSub := strings.Cut(rest, "/"); hasSub && modelID != "" {
				lock, lockErr := fileSvc.TryLock(ctx, localModelLockRelPath(modelID), constants.PermFilePrivate)
				if errors.Is(lockErr, constants.ErrRuntimeFileLocked) {
					continue
				}
				if lockErr != nil {
					return nil, fmt.Errorf("local models: prune lock %s: %w", modelID, lockErr)
				}
				size, szErr := runtimeTreeSize(ctx, fileSvc, rel)
				if szErr != nil {
					_ = lock.Close()
					return nil, szErr
				}
				if _, statErr := fileSvc.Lstat(ctx, rel); errors.Is(statErr, constants.ErrNotFound) {
					_ = lock.Close()
					continue
				}
				rmErr := fileSvc.RemoveAll(ctx, rel)
				_ = lock.Close()
				if rmErr != nil {
					return nil, fmt.Errorf("local models: prune %s: %w", rel, rmErr)
				}
				result.Removed = append(result.Removed, rel)
				result.ReclaimedBytes += size
				continue
			}
		}

		size, err := runtimeTreeSize(ctx, fileSvc, rel)
		if err != nil {
			return nil, err
		}
		if !dryRun {
			if err := fileSvc.RemoveAll(ctx, rel); err != nil {
				return nil, fmt.Errorf("local models: prune %s: %w", rel, err)
			}
		}
		result.Removed = append(result.Removed, rel)
		result.ReclaimedBytes += size
	}
	return result, nil
}

func selectManifestArtifacts(manifest *ModelManifest, ids []string) ([]ModelArtifactSpec, error) {
	if len(ids) == 0 {
		return append([]ModelArtifactSpec(nil), manifest.Artifacts...), nil
	}
	out := make([]ModelArtifactSpec, 0, len(ids))
	for _, id := range ids {
		art, err := manifest.ArtifactByID(id)
		if err != nil {
			return nil, err
		}
		out = append(out, art)
	}
	return out, nil
}

func inspectSingleModel(
	ctx context.Context,
	fileSvc fs.RuntimeFileService,
	spec ModelArtifactSpec,
	verifyDigests bool,
) (LocalModelEntryStatus, error) {
	relPath := LocalModelRelPath(spec)
	status := LocalModelEntryStatus{
		ID:            spec.ID,
		Role:          spec.Role,
		Filename:      spec.Filename,
		RelPath:       relPath,
		ExpectedBytes: spec.SizeBytes,
		ExpectedSHA:   spec.SHA256,
		State:         LocalModelStateMissing,
	}

	info, err := fileSvc.Stat(ctx, relPath)
	if err != nil {
		if errors.Is(err, constants.ErrNotFound) {
			return status, nil
		}
		return status, fmt.Errorf("local models: inspect %s: %w", spec.ID, err)
	}
	if !info.Mode().IsRegular() {
		status.State = LocalModelStateSizeMismatch
		status.Detail = "target path is not a regular file"
		return status, nil
	}
	status.ActualBytes = info.Size()
	if info.Size() != spec.SizeBytes {
		status.State = LocalModelStateSizeMismatch
		status.Detail = fmt.Sprintf("got %d bytes, want %d bytes", info.Size(), spec.SizeBytes)
		return status, nil
	}
	if !verifyDigests {
		status.State = LocalModelStatePresentUnhashed
		return status, nil
	}

	digest, size, err := hashRuntimeFile(ctx, fileSvc, relPath)
	if err != nil {
		return status, fmt.Errorf("local models: hash %s: %w", spec.ID, err)
	}
	status.ActualBytes = size
	status.ActualSHA = digest
	if size != spec.SizeBytes || digest != spec.SHA256 {
		status.State = LocalModelStateDigestMismatch
		status.Detail = fmt.Sprintf("got sha256=%s size=%d", digest, size)
		return status, nil
	}
	if _, ggufErr := VerifyGGUFExpectations(fileSvc.Resolve(relPath), spec.GGUF); ggufErr != nil {
		status.State = LocalModelStateMetadataMismatch
		status.Detail = ggufErr.Error()
		return status, nil //nolint:nilerr // metadata mismatch is returned as a typed inspection state; VerifyLocalModels fails closed on it
	}
	status.State = LocalModelStateVerified
	return status, nil
}

func stageSingleModel(
	ctx context.Context,
	fileSvc fs.RuntimeFileService,
	httpClient *http.Client,
	spec ModelArtifactSpec,
	mirrorOverride string,
	progress func(ModelStageProgress),
) (StageModelResult, error) {
	lockRel := localModelLockRelPath(spec.ID)
	lock, err := fileSvc.TryLock(ctx, lockRel, constants.PermFilePrivate)
	if err != nil {
		return StageModelResult{}, fmt.Errorf("local models: lock %s: %w", spec.ID, err)
	}
	defer func() { _ = lock.Close() }()

	// If already staged and verified on disk, return without network I/O.
	existing, err := inspectSingleModel(ctx, fileSvc, spec, true)
	if err != nil {
		return StageModelResult{}, err
	}
	if existing.State == LocalModelStateVerified {
		emitProgress(progress, ModelStageProgress{
			ArtifactID: spec.ID,
			Phase:      "skipped",
			BytesDone:  spec.SizeBytes,
			BytesTotal: spec.SizeBytes,
		})
		return StageModelResult{
			ArtifactID: spec.ID,
			RelPath:    existing.RelPath,
			SizeBytes:  existing.ActualBytes,
			SHA256:     existing.ActualSHA,
			Skipped:    true,
			Source:     "local-store",
		}, nil
	}

	partRel := localModelPartRelPath(spec)
	mirrors := buildMirrorCandidates(spec, mirrorOverride)
	var mirrorErrs []error

	// Check if a complete .part file already sits in staging from a previous
	// interrupted verification; verify before hitting the network.
	if partInfo, statErr := fileSvc.Stat(ctx, partRel); statErr == nil && partInfo.Mode().IsRegular() {
		if partInfo.Size() == spec.SizeBytes {
			if err := verifyPartAndPromote(ctx, fileSvc, partRel, spec, progress); err == nil {
				return StageModelResult{
					ArtifactID:   spec.ID,
					RelPath:      LocalModelRelPath(spec),
					SizeBytes:    spec.SizeBytes,
					SHA256:       spec.SHA256,
					ResumedBytes: spec.SizeBytes,
					Source:       "staging-resume",
				}, nil
			}
			// Corrupt or mismatched full .part was deleted by verifyPartAndPromote.
		} else if partInfo.Size() > spec.SizeBytes {
			_ = fileSvc.Remove(ctx, partRel)
		}
	}

	for _, mirror := range mirrors {
		for freshAttempt := 0; freshAttempt < 2; freshAttempt++ {
			if err := ctx.Err(); err != nil {
				return StageModelResult{}, err
			}
			resumed, err := downloadWithResume(ctx, fileSvc, httpClient, mirror, spec, partRel, progress)
			if err != nil {
				mirrorErrs = append(mirrorErrs, fmt.Errorf("mirror %s: %w", mirror.Name, err))
				// Do not silently retry another mirror on context cancellation or
				// insecure redirect violations.
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, constants.ErrModelStageInsecureRedirect) {
					return StageModelResult{}, err
				}
				break
			}
			if err := verifyPartAndPromote(ctx, fileSvc, partRel, spec, progress); err != nil {
				// verifyPartAndPromote already removed partRel. If we resumed
				// from a stale pre-existing .part, retry this same mirror once
				// from offset 0 before falling back to the next mirror.
				if resumed > 0 && freshAttempt == 0 {
					continue
				}
				mirrorErrs = append(mirrorErrs, fmt.Errorf("mirror %s: %w", mirror.Name, err))
				break
			}
			return StageModelResult{
				ArtifactID:   spec.ID,
				RelPath:      LocalModelRelPath(spec),
				SizeBytes:    spec.SizeBytes,
				SHA256:       spec.SHA256,
				ResumedBytes: resumed,
				Source:       mirror.Name,
			}, nil
		}
	}
	return StageModelResult{}, fmt.Errorf("local models: stage %s failed across %d mirror(s): %w", spec.ID, len(mirrors), errors.Join(mirrorErrs...))
}

func downloadWithResume(
	ctx context.Context,
	fileSvc fs.RuntimeFileService,
	httpClient *http.Client,
	mirror DownloadMirrorSpec,
	spec ModelArtifactSpec,
	partRel string,
	progress func(ModelStageProgress),
) (int64, error) {
	if err := validateHTTPSMirrorURL(mirror.URL); err != nil {
		return 0, err
	}
	if err := fileSvc.MkdirAll(ctx, path.Dir(partRel), constants.PermDirPrivate); err != nil {
		return 0, err
	}

	for attempt := 0; attempt < 2; attempt++ {
		var offset int64
		if info, err := fileSvc.Stat(ctx, partRel); err == nil && info.Mode().IsRegular() {
			offset = info.Size()
			if offset > spec.SizeBytes {
				_ = fileSvc.Remove(ctx, partRel)
				offset = 0
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, mirror.URL, nil)
		if err != nil {
			return 0, fmt.Errorf("request: %w", err)
		}
		if offset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}

		resp, err := httpClient.Do(req) //nolint:gosec // mirror URL is validated HTTPS-only and redirects enforce HTTPS
		if err != nil {
			return 0, fmt.Errorf("%w: %w", constants.ErrModelStageFetchFailed, err)
		}

		if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0 && attempt == 0 {
			_ = resp.Body.Close()
			_ = fileSvc.Remove(ctx, partRel)
			continue
		}

		resumed := int64(0)
		switch resp.StatusCode {
		case http.StatusPartialContent:
			if offset == 0 || !contentRangeStartsAt(resp.Header.Get("Content-Range"), offset) {
				_ = resp.Body.Close()
				return 0, fmt.Errorf("invalid Content-Range %q for offset %d: %w", resp.Header.Get("Content-Range"), offset, constants.ErrModelStageFetchFailed)
			}
			resumed = offset
		case http.StatusOK:
			if offset > 0 {
				if err := fileSvc.Truncate(ctx, partRel, 0); err != nil {
					_ = resp.Body.Close()
					return 0, err
				}
				offset = 0
			}
		default:
			_ = resp.Body.Close()
			return 0, fmt.Errorf("HTTP %d: %w", resp.StatusCode, constants.ErrModelStageFetchFailed)
		}

		remaining := spec.SizeBytes - offset
		out, err := fileSvc.OpenForAppend(ctx, partRel, constants.PermFilePublic)
		if err != nil {
			_ = resp.Body.Close()
			return 0, err
		}

		emitProgress(progress, ModelStageProgress{
			ArtifactID:   spec.ID,
			Phase:        "downloading",
			Mirror:       mirror.Name,
			BytesDone:    offset,
			BytesTotal:   spec.SizeBytes,
			ResumedBytes: resumed,
		})

		written, copyErr := copyWithProgress(ctx, out, io.LimitReader(resp.Body, remaining+1), offset, spec.SizeBytes, func(done int64) {
			emitProgress(progress, ModelStageProgress{
				ArtifactID:   spec.ID,
				Phase:        "downloading",
				Mirror:       mirror.Name,
				BytesDone:    done,
				BytesTotal:   spec.SizeBytes,
				ResumedBytes: resumed,
			})
		})
		closeOutErr := out.Close()
		_ = resp.Body.Close()

		if copyErr != nil {
			return resumed, fmt.Errorf("%w: %w", constants.ErrModelStageFetchFailed, copyErr)
		}
		if closeOutErr != nil {
			return resumed, fmt.Errorf("close staged part: %w", closeOutErr)
		}
		if offset+written != spec.SizeBytes {
			// Server closed the stream cleanly (copyErr == nil) with the wrong
			// byte length (short or oversized). Always discard partRel so
			// corrupt short responses never poison subsequent Range resumes.
			_ = fileSvc.Remove(ctx, partRel)
			return resumed, fmt.Errorf("got %d bytes, want %d bytes: %w", offset+written, spec.SizeBytes, constants.ErrModelDigestMismatch)
		}
		return resumed, nil
	}
	return 0, fmt.Errorf("range resume retry exhausted: %w", constants.ErrModelStageFetchFailed)
}

// verifyPartAndPromote validates byte length, full streaming 4 MiB SHA-256,
// and GGUF metadata on partRel before atomically moving it to
// .ztd/models/<id>/<filename>. Any failure removes partRel and fails closed.
func verifyPartAndPromote(
	ctx context.Context,
	fileSvc fs.RuntimeFileService,
	partRel string,
	spec ModelArtifactSpec,
	progress func(ModelStageProgress),
) error {
	emitProgress(progress, ModelStageProgress{
		ArtifactID: spec.ID,
		Phase:      "verifying",
		BytesDone:  spec.SizeBytes,
		BytesTotal: spec.SizeBytes,
	})

	digest, size, err := hashRuntimeFile(ctx, fileSvc, partRel)
	if err != nil {
		_ = fileSvc.Remove(ctx, partRel)
		return fmt.Errorf("local models: verify %s: %w", spec.ID, err)
	}
	if size != spec.SizeBytes || digest != spec.SHA256 {
		_ = fileSvc.Remove(ctx, partRel)
		return fmt.Errorf("local models: verify %s (got size=%d sha256=%s, want size=%d sha256=%s): %w",
			spec.ID, size, digest, spec.SizeBytes, spec.SHA256, constants.ErrModelDigestMismatch)
	}
	if _, err := VerifyGGUFExpectations(fileSvc.Resolve(partRel), spec.GGUF); err != nil {
		_ = fileSvc.Remove(ctx, partRel)
		return fmt.Errorf("local models: verify %s: %w", spec.ID, err)
	}

	targetDir := LocalModelRelDir(spec.ID)
	if err := fileSvc.MkdirAll(ctx, targetDir, constants.PermDirStandard); err != nil {
		return fmt.Errorf("local models: create model dir %s: %w", targetDir, err)
	}
	targetRel := LocalModelRelPath(spec)
	if err := fileSvc.Rename(ctx, partRel, targetRel); err != nil {
		return fmt.Errorf("local models: promote %s: %w", spec.ID, err)
	}
	emitProgress(progress, ModelStageProgress{
		ArtifactID: spec.ID,
		Phase:      "promoted",
		BytesDone:  spec.SizeBytes,
		BytesTotal: spec.SizeBytes,
	})
	return nil
}

const (
	maxDirectoryBundleDepth   = 2
	maxTarBundleOverheadBytes = 512 << 20
)

func importFromDirectory(
	ctx context.Context,
	fileSvc fs.RuntimeFileService,
	bundleDir string,
	wantedByFilename map[string]ModelArtifactSpec,
	resultsByID map[string]StageModelResult,
	progress func(ModelStageProgress),
) error {
	root, err := os.OpenRoot(bundleDir)
	if err != nil {
		return fmt.Errorf("local models: open bundle directory %q: %w: %w", bundleDir, constants.ErrModelBundleInvalid, err)
	}
	defer func() { _ = root.Close() }()

	// Walk at most two levels deep (bundleDir/<file>.gguf or bundleDir/<subdir>/<file>.gguf),
	// skipping non-regular entries (symlinks, FIFOs, sockets, devices) and opening
	// through os.OpenRoot to prevent symlink TOCTOU escapes outside bundleDir.
	return filepath.WalkDir(bundleDir, func(entryPath string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(bundleDir, entryPath)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		depth := strings.Count(filepath.ToSlash(rel), "/") + 1
		if d.IsDir() {
			if depth >= maxDirectoryBundleDepth {
				return filepath.SkipDir
			}
			return nil
		}
		if depth > maxDirectoryBundleDepth {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		spec, wanted := wantedByFilename[filepath.Base(entryPath)]
		if !wanted {
			return nil
		}
		if _, already := resultsByID[spec.ID]; already {
			return nil
		}
		res, err := stageFromReader(ctx, fileSvc, spec, entryPath, func() (io.ReadCloser, error) {
			f, openErr := root.Open(rel)
			if openErr != nil {
				return nil, fmt.Errorf("open confined bundle file %q: %w: %w", rel, constants.ErrModelBundleInvalid, openErr)
			}
			fi, statErr := f.Stat()
			if statErr != nil {
				_ = f.Close()
				return nil, statErr
			}
			if !fi.Mode().IsRegular() {
				_ = f.Close()
				return nil, fmt.Errorf("bundle entry %q is not a regular file: %w", rel, constants.ErrModelBundleInvalid)
			}
			if fi.Size() != spec.SizeBytes {
				_ = f.Close()
				return nil, fmt.Errorf("bundle entry %q has size %d, want %d: %w", rel, fi.Size(), spec.SizeBytes, constants.ErrModelDigestMismatch)
			}
			return f, nil
		}, progress)
		if err != nil {
			return err
		}
		resultsByID[spec.ID] = res
		return nil
	})
}

func importFromTarArchive(
	ctx context.Context,
	fileSvc fs.RuntimeFileService,
	archivePath string,
	wantedByFilename map[string]ModelArtifactSpec,
	resultsByID map[string]StageModelResult,
	progress func(ModelStageProgress),
) error {
	f, err := os.Open(archivePath) //nolint:gosec // user-supplied offline bundle archive outside .ztd/
	if err != nil {
		return fmt.Errorf("local models: open bundle archive: %w: %w", constants.ErrModelBundleInvalid, err)
	}
	defer func() { _ = f.Close() }()

	var maxDecompressedBytes int64 = maxTarBundleOverheadBytes
	for _, spec := range wantedByFilename {
		if spec.SizeBytes > 0 {
			maxDecompressedBytes += spec.SizeBytes
		}
	}

	var reader io.Reader = f
	lower := strings.ToLower(archivePath)
	if strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("local models: open gzip bundle: %w: %w", constants.ErrModelBundleInvalid, err)
		}
		defer func() { _ = gz.Close() }()
		reader = io.LimitReader(gz, maxDecompressedBytes)
	} else if !strings.HasSuffix(lower, ".tar") {
		return fmt.Errorf("local models: unsupported bundle format %q (want directory, .tar, .tar.gz, or .tgz): %w", filepath.Base(archivePath), constants.ErrModelBundleInvalid)
	}

	tr := tar.NewReader(reader)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("local models: read tar bundle: %w: %w", constants.ErrModelBundleInvalid, err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		base := path.Base(filepath.ToSlash(hdr.Name))
		spec, wanted := wantedByFilename[base]
		if !wanted {
			continue
		}
		if _, already := resultsByID[spec.ID]; already {
			continue
		}
		if hdr.Size != spec.SizeBytes {
			return fmt.Errorf("local models: tar entry %q has size %d, want %d: %w", hdr.Name, hdr.Size, spec.SizeBytes, constants.ErrModelDigestMismatch)
		}
		res, err := stageFromReader(ctx, fileSvc, spec, archivePath+":"+hdr.Name, func() (io.ReadCloser, error) {
			return io.NopCloser(tr), nil
		}, progress)
		if err != nil {
			return err
		}
		resultsByID[spec.ID] = res
	}
	return nil
}

func stageFromReader(
	ctx context.Context,
	fileSvc fs.RuntimeFileService,
	spec ModelArtifactSpec,
	source string,
	open func() (io.ReadCloser, error),
	progress func(ModelStageProgress),
) (StageModelResult, error) {
	lockRel := localModelLockRelPath(spec.ID)
	lock, err := fileSvc.TryLock(ctx, lockRel, constants.PermFilePrivate)
	if err != nil {
		return StageModelResult{}, fmt.Errorf("local models: lock %s: %w", spec.ID, err)
	}
	defer func() { _ = lock.Close() }()

	existing, err := inspectSingleModel(ctx, fileSvc, spec, true)
	if err != nil {
		return StageModelResult{}, err
	}
	if existing.State == LocalModelStateVerified {
		emitProgress(progress, ModelStageProgress{
			ArtifactID: spec.ID,
			Phase:      "skipped",
			BytesDone:  spec.SizeBytes,
			BytesTotal: spec.SizeBytes,
		})
		return StageModelResult{
			ArtifactID: spec.ID,
			RelPath:    existing.RelPath,
			SizeBytes:  existing.ActualBytes,
			SHA256:     existing.ActualSHA,
			Skipped:    true,
			Source:     "local-store",
		}, nil
	}

	rc, err := open()
	if err != nil {
		return StageModelResult{}, fmt.Errorf("local models: open bundle entry %s: %w", spec.Filename, err)
	}
	defer func() { _ = rc.Close() }()

	partRel := localModelPartRelPath(spec)
	_ = fileSvc.Remove(ctx, partRel)
	if err := fileSvc.MkdirAll(ctx, path.Dir(partRel), constants.PermDirPrivate); err != nil {
		return StageModelResult{}, err
	}
	out, err := fileSvc.OpenForAppend(ctx, partRel, constants.PermFilePublic)
	if err != nil {
		return StageModelResult{}, err
	}

	emitProgress(progress, ModelStageProgress{
		ArtifactID: spec.ID,
		Phase:      "importing",
		BytesDone:  0,
		BytesTotal: spec.SizeBytes,
	})

	written, copyErr := copyWithProgress(ctx, out, io.LimitReader(rc, spec.SizeBytes+1), 0, spec.SizeBytes, func(done int64) {
		emitProgress(progress, ModelStageProgress{
			ArtifactID: spec.ID,
			Phase:      "importing",
			BytesDone:  done,
			BytesTotal: spec.SizeBytes,
		})
	})
	closeErr := out.Close()
	if copyErr != nil {
		_ = fileSvc.Remove(ctx, partRel)
		return StageModelResult{}, fmt.Errorf("local models: import %s: %w", spec.ID, copyErr)
	}
	if closeErr != nil {
		_ = fileSvc.Remove(ctx, partRel)
		return StageModelResult{}, fmt.Errorf("local models: close imported %s: %w", spec.ID, closeErr)
	}
	if written != spec.SizeBytes {
		_ = fileSvc.Remove(ctx, partRel)
		return StageModelResult{}, fmt.Errorf("local models: import %s got %d bytes, want %d bytes: %w", spec.ID, written, spec.SizeBytes, constants.ErrModelDigestMismatch)
	}
	if err := verifyPartAndPromote(ctx, fileSvc, partRel, spec, progress); err != nil {
		return StageModelResult{}, err
	}
	return StageModelResult{
		ArtifactID: spec.ID,
		RelPath:    LocalModelRelPath(spec),
		SizeBytes:  spec.SizeBytes,
		SHA256:     spec.SHA256,
		Source:     source,
	}, nil
}

func listUntrackedModelEntries(ctx context.Context, fileSvc fs.RuntimeFileService, manifest *ModelManifest) ([]string, error) {
	entries, err := fileSvc.ReadDir(ctx, constants.LocalModelsDirname)
	if err != nil {
		if errors.Is(err, constants.ErrNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("local models: list models dir: %w", err)
	}
	known := make(map[string]ModelArtifactSpec, len(manifest.Artifacts))
	for _, a := range manifest.Artifacts {
		known[a.ID] = a
	}

	var untracked []string
	for _, entry := range entries {
		name := entry.Name()
		rel := path.Join(constants.LocalModelsDirname, name)
		if name == constants.LocalModelsStagingDirname {
			if !entry.IsDir() {
				untracked = append(untracked, rel)
				continue
			}
			staleStaging, err := listStaleStagingEntries(ctx, fileSvc, rel)
			if err != nil {
				return nil, err
			}
			untracked = append(untracked, staleStaging...)
			continue
		}
		spec, ok := known[name]
		if !ok || !entry.IsDir() {
			untracked = append(untracked, rel)
			continue
		}
		// Check for stray files inside a known model directory.
		subEntries, err := fileSvc.ReadDir(ctx, rel)
		if err != nil {
			return nil, err
		}
		for _, sub := range subEntries {
			if sub.Name() != spec.Filename {
				untracked = append(untracked, path.Join(rel, sub.Name()))
			}
		}
	}
	slices.Sort(untracked)
	return untracked, nil
}

// listStaleStagingEntries inspects .ztd/models/.staging/ without reporting
// .staging/ itself or per-artifact .lock files. Only stale unlocked .part
// (or stray non-lock) files are reported so clean pulls report zero untracked
// entries and concurrent staging operations are never disrupted.
func listStaleStagingEntries(ctx context.Context, fileSvc fs.RuntimeFileService, stagingRel string) ([]string, error) {
	entries, err := fileSvc.ReadDir(ctx, stagingRel)
	if err != nil {
		if errors.Is(err, constants.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	var stale []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, constants.LocalModelsLockSuffix) {
			continue
		}
		childRel := path.Join(stagingRel, name)
		if !entry.IsDir() {
			stale = append(stale, childRel)
			continue
		}
		// Per-model staging subdirectory (.staging/<id>/): skip if locked.
		locked, err := isStagingArtifactLocked(ctx, fileSvc, name)
		if err != nil {
			return nil, err
		}
		if locked {
			continue
		}
		subEntries, err := fileSvc.ReadDir(ctx, childRel)
		if err != nil {
			if errors.Is(err, constants.ErrNotFound) {
				continue
			}
			return nil, err
		}
		for _, sub := range subEntries {
			stale = append(stale, path.Join(childRel, sub.Name()))
		}
	}
	return stale, nil
}

func isStagingArtifactLocked(ctx context.Context, fileSvc fs.RuntimeFileService, modelID string) (bool, error) {
	lockRel := localModelLockRelPath(modelID)
	exists, err := fileSvc.FileExists(ctx, lockRel)
	if err != nil || !exists {
		return false, err
	}
	lock, err := fileSvc.TryLock(ctx, lockRel, constants.PermFilePrivate)
	if errors.Is(err, constants.ErrRuntimeFileLocked) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	_ = lock.Close()
	return false, nil
}

func runtimeTreeSize(ctx context.Context, fileSvc fs.RuntimeFileService, relPath string) (int64, error) {
	info, err := fileSvc.Lstat(ctx, relPath)
	if err != nil {
		if errors.Is(err, constants.ErrNotFound) {
			return 0, nil
		}
		return 0, err
	}
	if !info.IsDir() {
		return info.Size(), nil
	}
	entries, err := fileSvc.ReadDir(ctx, relPath)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, entry := range entries {
		sz, err := runtimeTreeSize(ctx, fileSvc, path.Join(relPath, entry.Name()))
		if err != nil {
			return 0, err
		}
		total += sz
	}
	return total, nil
}

func hashRuntimeFile(ctx context.Context, fileSvc fs.RuntimeFileService, relPath string) (string, int64, error) {
	f, err := fileSvc.OpenForRead(ctx, relPath)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	buf := make([]byte, modelFileDigestBufferSize)
	n, err := io.CopyBuffer(h, modelFileContextReader{ctx: ctx, reader: f}, buf)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func copyWithProgress(
	ctx context.Context,
	dst io.Writer,
	src io.Reader,
	startOffset int64,
	total int64,
	onProgress func(done int64),
) (int64, error) {
	buf := make([]byte, modelFileDigestBufferSize)
	var written int64
	lastEmit := time.Now()
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		nr, rErr := src.Read(buf)
		if nr > 0 {
			nw, wErr := dst.Write(buf[:nr])
			written += int64(nw)
			if wErr != nil {
				return written, wErr
			}
			if nw != nr {
				return written, io.ErrShortWrite
			}
			if onProgress != nil && (time.Since(lastEmit) >= 250*time.Millisecond || startOffset+written >= total) {
				onProgress(startOffset + written)
				lastEmit = time.Now()
			}
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) {
				return written, nil
			}
			return written, rErr
		}
	}
}

func buildMirrorCandidates(spec ModelArtifactSpec, override string) []DownloadMirrorSpec {
	if override == "" {
		return append([]DownloadMirrorSpec(nil), spec.Mirrors...)
	}
	overrideURL := override
	if u, err := url.Parse(override); err == nil {
		if !strings.HasSuffix(strings.ToLower(u.Path), ".gguf") {
			u.Path = strings.TrimSuffix(u.Path, "/") + "/" + spec.Filename
			if u.RawPath != "" {
				u.RawPath = strings.TrimSuffix(u.RawPath, "/") + "/" + url.PathEscape(spec.Filename)
			}
		}
		overrideURL = u.String()
	}
	out := make([]DownloadMirrorSpec, 0, len(spec.Mirrors)+1)
	out = append(out, DownloadMirrorSpec{Name: "custom-mirror", URL: overrideURL})
	out = append(out, spec.Mirrors...)
	return out
}

func newLocalModelHTTPClient(roots *x509.CertPool, transport http.RoundTripper) *http.Client {
	if transport == nil {
		base := http.DefaultTransport.(*http.Transport).Clone()
		base.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
		base.ResponseHeaderTimeout = 30 * time.Second
		transport = base
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Hostname() == "" {
				return fmt.Errorf("local models: redirect to %q refused: %w", req.URL.Redacted(), constants.ErrModelStageInsecureRedirect)
			}
			if len(via) > constants.ModelStageMaxRedirects {
				return fmt.Errorf("local models: exceeded %d redirects: %w", constants.ModelStageMaxRedirects, constants.ErrModelStageFetchFailed)
			}
			return nil
		},
	}
}

func contentRangeStartsAt(header string, wantStart int64) bool {
	// Expected format: "bytes <start>-<end>/<total>" or "bytes <start>-<end>/*"
	rest, ok := strings.CutPrefix(strings.TrimSpace(header), "bytes ")
	if !ok {
		return false
	}
	dash := strings.IndexByte(rest, '-')
	if dash <= 0 {
		return false
	}
	start, err := strconv.ParseInt(rest[:dash], 10, 64)
	return err == nil && start == wantStart
}

func emitProgress(fn func(ModelStageProgress), ev ModelStageProgress) {
	if fn != nil {
		fn(ev)
	}
}

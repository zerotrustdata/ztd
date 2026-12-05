// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package testcmd

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/cli/cmd/version"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/pqcrypto"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/gateway"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

type publicLoopRunner func(context.Context, string, string) error

type publicLoopCandidate struct {
	SourceTreeHash              string                     `json:"source_tree_hash"`
	ExecutionSourceManifestHash string                     `json:"execution_source_manifest_hash"`
	BinarySHA256                string                     `json:"binary_sha256"`
	Images                      []publicLoopCandidateImage `json:"images"`
	ContentHash                 string                     `json:"content_hash"`
}

type publicLoopCandidateImage struct {
	Components []string `json:"components"`
	ImageID    string   `json:"image_id"`
}

type publicLoopEvidence struct {
	SchemaVersion                      string `json:"schema_version"`
	CandidateContentHash               string `json:"candidate_content_hash"`
	SourceID                           string `json:"source_id"`
	FirstSequence                      int64  `json:"first_sequence"`
	HighWaterSequence                  int64  `json:"high_water_sequence"`
	BatchCount                         int    `json:"batch_count"`
	FeedChainHash                      string `json:"feed_chain_hash"`
	ProofArtifactSHA256                string `json:"proof_artifact_sha256"`
	ProofArtifactBytes                 int    `json:"proof_artifact_bytes"`
	RetryCount                         int    `json:"retry_count"`
	OldKeyID                           string `json:"old_key_id"`
	ReplacementKeyID                   string `json:"replacement_key_id"`
	OldKeyRevoked                      bool   `json:"old_key_revoked"`
	ReplacementKeyAcceptedAfterRestart bool   `json:"replacement_key_accepted_after_restart"`
	MirrorRestartRecovered             bool   `json:"mirror_restart_recovered"`
	InferenceInvocations               int    `json:"inference_invocations"`
	GeneratedAt                        string `json:"generated_at"`
	ContentHash                        string `json:"content_hash"`
}

func publicLoopCmd() *cobra.Command {
	return publicLoopCmdWithRunner(runPublicLoop)
}

func publicLoopCmdWithRunner(runner publicLoopRunner) *cobra.Command {
	var candidatePath string
	var outputPath string
	cmd := &cobra.Command{
		Use:   "public-loop",
		Short: "Run the provider-free public feed qualification loop",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := runner(cmd.Context(), candidatePath, outputPath); err != nil {
				return fmt.Errorf("public loop qualification: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&candidatePath, "candidate", "", "Path to the typed candidate identity JSON")
	cmd.Flags().StringVar(&outputPath, "output", "", "Path for the typed public-loop evidence JSON")
	_ = cmd.MarkFlagRequired("candidate")
	_ = cmd.MarkFlagRequired("output")
	return cmd
}

// defaultPublicLoopRoot returns the per-run root under the working directory's
// .local.dev/public-loop, named by the UTC start time.
func defaultPublicLoopRoot(now time.Time) string {
	return filepath.Join(filepath.FromSlash(constants.PublicLoopRunsDirPath), now.UTC().Format(constants.PublicLoopRunTimestampFormat))
}

func runPublicLoop(ctx context.Context, candidatePath, outputPath string) error {
	candidate, err := readPublicLoopCandidate(candidatePath)
	if err != nil {
		return err
	}
	runDir := defaultPublicLoopRoot(time.Now())
	runDir, err = filepath.Abs(runDir)
	if err != nil {
		return fmt.Errorf("resolve isolated runtime: %w", err)
	}
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return fmt.Errorf("create isolated runtime: %w", err)
	}
	defer func() {
		if cleanupErr := os.RemoveAll(runDir); cleanupErr != nil {
			slog.Error("public loop: remove isolated runtime", "error", cleanupErr)
		}
	}()
	fileSvc, err := fs.NewRuntimeFileService(runDir, slog.Default())
	if err != nil {
		return fmt.Errorf("create runtime file service: %w", err)
	}
	if err := fileSvc.CreateRuntimeTree(ctx); err != nil {
		return fmt.Errorf("create runtime tree: %w", err)
	}
	oldPrivate, err := pqcrypto.GenerateKey()
	if err != nil {
		return fmt.Errorf("generate source key: %w", err)
	}
	oldPublic := oldPrivate.PublicKey()
	oldKeyID := pqcrypto.KeyID(oldPublic)
	tokenBytes := make([]byte, constants.PublicFeedIngestTokenBytes)
	if _, err := rand.Read(tokenBytes); err != nil {
		return fmt.Errorf("generate ingest token: %w", err)
	}
	ingestToken := hex.EncodeToString(tokenBytes)
	// Each simulated mirror restart closes the store and reopens it from disk,
	// so recovery is proven against the durable mirror database.
	var store *gateway.PublicMirrorStore
	defer func() {
		if store != nil {
			_ = store.Close()
		}
	}()
	openMirror := func() (*gateway.PublicMirrorServer, error) {
		if store != nil {
			if err := store.Close(); err != nil {
				return nil, fmt.Errorf("close mirror store: %w", err)
			}
			store = nil
		}
		opened, err := gateway.OpenPublicMirrorStore(ctx, fileSvc, slog.Default())
		if err != nil {
			return nil, err
		}
		store = opened
		return gateway.NewPublicMirrorServer(slog.Default(), store, gateway.PublicMirrorConfig{})
	}
	mirror, err := openMirror()
	if err != nil {
		return err
	}
	mirror.SetIngestAuthToken(ingestToken)
	const sourceID = "phase3-qualified-public-loop"
	if err := mirror.RegisterSourceKey(ctx, sourceID, oldKeyID, oldPublic); err != nil {
		return err
	}
	privateServer := httptest.NewServer(mirror.IngestHandler())
	publicServer := httptest.NewServer(mirror.PublicHandler())
	defer privateServer.Close()
	defer publicServer.Close()
	cfg := models.DefaultPublicExportConfig()
	cfg.Enabled = true
	cfg.SourceID = sourceID
	cfg.SigningKeyID = oldKeyID
	cfg.MirrorOrigin = privateServer.URL
	cfg.RetryMaxAttempts = 1
	publisher := gateway.NewPublicPublisherService(nil, fileSvc, slog.Default(), cfg, oldPrivate, oldKeyID)
	publisher.SetIngestAuthToken(ingestToken)
	firstRecord, err := publicLoopRecord(1, "campaign-a")
	if err != nil {
		return err
	}
	if err := publisher.ExportBatch(ctx, []models.PublicFeedRecord{firstRecord}); err != nil {
		return err
	}
	proofContent := []byte(`{"campaign_id":"campaign-a","verification_status":"passed"}`)
	manifest, err := publisher.BuildProofPackage(ctx, "campaign-a", "revision-a", hashBytes([]byte("verified-index")), true, []gateway.ProofArtifactInput{{
		Filename:   "qualification-proof.json",
		MediaType:  "application/json",
		Content:    proofContent,
		CampaignID: "campaign-a",
	}})
	if err != nil {
		return err
	}
	if err := publisher.PushProofPackage(ctx); err != nil {
		return err
	}
	if len(manifest.Artifacts) != 1 {
		return fmt.Errorf("public proof manifest artifact count mismatch")
	}
	privateServer.Close()
	publicServer.Close()
	secondRecord, err := publicLoopRecord(2, "campaign-b")
	if err != nil {
		return err
	}
	if err := publisher.ExportBatch(ctx, []models.PublicFeedRecord{secondRecord}); err == nil {
		return fmt.Errorf("mirror outage did not retain a retryable batch")
	}
	restartedMirror, err := openMirror()
	if err != nil {
		return err
	}
	restartedMirror.SetIngestAuthToken(ingestToken)
	restartedPrivateServer := httptest.NewServer(restartedMirror.IngestHandler())
	restartedPublicServer := httptest.NewServer(restartedMirror.PublicHandler())
	defer restartedPrivateServer.Close()
	defer restartedPublicServer.Close()
	publisher.SetMirrorOrigin(restartedPrivateServer.URL)
	if err := publisher.RetransmitOutbox(ctx); err != nil {
		return err
	}
	newPrivate, err := pqcrypto.GenerateKey()
	if err != nil {
		return err
	}
	newPublic := newPrivate.PublicKey()
	newKeyID := pqcrypto.KeyID(newPublic)
	if err := publisher.RotateKeyTo(ctx, newPrivate, newKeyID); err != nil {
		return err
	}
	restartedPrivateServer.Close()
	restartedPublicServer.Close()
	finalMirror, err := openMirror()
	if err != nil {
		return err
	}
	finalMirror.SetIngestAuthToken(ingestToken)
	finalPrivateServer := httptest.NewServer(finalMirror.IngestHandler())
	finalPublicServer := httptest.NewServer(finalMirror.PublicHandler())
	defer finalPrivateServer.Close()
	defer finalPublicServer.Close()
	publisher.SetMirrorOrigin(finalPrivateServer.URL)
	finalRecord, err := publicLoopRecord(4, "campaign-c")
	if err != nil {
		return err
	}
	if err := publisher.ExportBatch(ctx, []models.PublicFeedRecord{finalRecord}); err != nil {
		return err
	}
	if err := verifyPublicLoopReads(ctx, finalPublicServer, sourceID); err != nil {
		return err
	}
	if err := verifyPublicLoopProofHead(ctx, finalPrivateServer, ingestToken, sourceID, manifest); err != nil {
		return err
	}
	if err := verifyPublicLoopProofRouteAbsent(ctx, finalPublicServer, manifest.Artifacts[0].ImmutableURL); err != nil {
		return err
	}
	if err := verifyPublicLoopMutationRoutesAbsent(ctx, finalPublicServer); err != nil {
		return err
	}
	source, found, err := store.SourceSummary(ctx, sourceID)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("durable mirror source state missing")
	}
	keys, err := store.Keys(ctx)
	if err != nil {
		return err
	}
	_, oldRevoked := keys.Revoked[sourceID+":"+oldKeyID]
	_, newRegistered := keys.Registry[sourceID+":"+newKeyID]
	evidence := publicLoopEvidence{
		SchemaVersion:                      "1.0.0",
		CandidateContentHash:               candidate.ContentHash,
		SourceID:                           sourceID,
		FirstSequence:                      1,
		HighWaterSequence:                  source.HighWaterSequence,
		BatchCount:                         source.BatchCount,
		FeedChainHash:                      source.FeedChainHash,
		ProofArtifactSHA256:                hashBytes(proofContent),
		ProofArtifactBytes:                 len(proofContent),
		RetryCount:                         1,
		OldKeyID:                           oldKeyID,
		ReplacementKeyID:                   newKeyID,
		OldKeyRevoked:                      oldRevoked,
		ReplacementKeyAcceptedAfterRestart: newRegistered,
		MirrorRestartRecovered:             source.HighWaterSequence == 4,
		InferenceInvocations:               0,
		GeneratedAt:                        time.Now().UTC().Format(time.RFC3339),
	}
	if !evidence.OldKeyRevoked || !evidence.ReplacementKeyAcceptedAfterRestart || !evidence.MirrorRestartRecovered {
		return fmt.Errorf("public loop recovery or key transition incomplete")
	}
	evidence.ContentHash, err = canonicalContentHash(evidence)
	if err != nil {
		return err
	}
	return writePublicLoopEvidence(outputPath, evidence)
}

func readPublicLoopCandidate(path string) (publicLoopCandidate, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return publicLoopCandidate{}, fmt.Errorf("stat candidate identity: %w", err)
	}
	if !info.Mode().IsRegular() {
		return publicLoopCandidate{}, fmt.Errorf("candidate identity is not a regular file")
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return publicLoopCandidate{}, fmt.Errorf("read candidate identity: %w", err)
	}
	var candidate publicLoopCandidate
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&candidate); err != nil {
		return publicLoopCandidate{}, fmt.Errorf("decode candidate identity: %w", err)
	}
	if err := rejectTrailingJSON(decoder); err != nil {
		return publicLoopCandidate{}, err
	}
	computed, err := canonicalContentHash(candidate)
	if err != nil {
		return publicLoopCandidate{}, err
	}
	if candidate.ContentHash != computed || !version.IsHex64(candidate.SourceTreeHash) || !version.IsHex64(candidate.ExecutionSourceManifestHash) || !version.IsHex64(candidate.BinarySHA256) {
		return publicLoopCandidate{}, fmt.Errorf("candidate identity hash validation failed")
	}
	if len(candidate.Images) != 2 || len(candidate.Images[0].Components) != 2 || candidate.Images[0].Components[0] != "gateway" || candidate.Images[0].Components[1] != "operator" || len(candidate.Images[1].Components) != 1 || candidate.Images[1].Components[0] != "dashboard" {
		return publicLoopCandidate{}, fmt.Errorf("candidate image component mapping is invalid")
	}
	for _, image := range candidate.Images {
		if len(image.ImageID) != len("sha256:")+64 || image.ImageID[:len("sha256:")] != "sha256:" || !version.IsHex64(image.ImageID[len("sha256:"):]) {
			return publicLoopCandidate{}, fmt.Errorf("candidate image identity is invalid")
		}
	}
	return candidate, nil
}

func verifyPublicLoopReads(ctx context.Context, server *httptest.Server, sourceID string) error {
	paths := []string{
		"/bootstrap?source=" + sourceID,
		"/history?source=" + sourceID + "&cursor=0&limit=100",
		"/snapshot?source=" + sourceID,
	}
	for _, path := range paths {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path, nil)
		if err != nil {
			return err
		}
		response, err := server.Client().Do(request)
		if err != nil {
			return err
		}
		_, readErr := io.Copy(io.Discard, response.Body)
		closeErr := response.Body.Close()
		if readErr != nil || closeErr != nil || response.StatusCode != http.StatusOK {
			return fmt.Errorf("public read %s failed with status %d", path, response.StatusCode)
		}
	}
	return verifyPublicLoopLayout(ctx, server, sourceID)
}

// verifyPublicLoopLayout qualifies the layout a browser polls: pointer.json
// names a read model whose decoded bytes must hash to its digest, and
// live/status.json must carry the current schema version.
func verifyPublicLoopLayout(ctx context.Context, server *httptest.Server, sourceID string) error {
	var pointer models.PublicFeedPointer
	if err := getPublicLoopJSON(ctx, server, "/"+constants.PublicLayoutPointerKey+"?source="+sourceID, &pointer); err != nil {
		return err
	}
	if !version.IsHex64(pointer.ReadModelSHA256) || pointer.SourceID != sourceID {
		return fmt.Errorf("public pointer does not name a read model for source %s", sourceID)
	}
	readModelPath := "/" + constants.PublicLayoutReadModelPrefix + pointer.ReadModelSHA256 + constants.PublicLayoutJSONGzipSuffix
	decoded, err := getPublicLoopReadModel(ctx, server, readModelPath)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(decoded)
	if hex.EncodeToString(digest[:]) != pointer.ReadModelSHA256 {
		return fmt.Errorf("public read model %s does not hash to its digest", readModelPath)
	}
	var status models.PublicLiveStatus
	if err := getPublicLoopJSON(ctx, server, "/"+constants.PublicLayoutLiveStatusKey+"?source="+sourceID, &status); err != nil {
		return err
	}
	if status.SchemaVersion != constants.PublicLiveStatusSchemaVersion {
		return fmt.Errorf("public live status schema %q, want %q", status.SchemaVersion, constants.PublicLiveStatusSchemaVersion)
	}
	return nil
}

func getPublicLoopJSON(ctx context.Context, server *httptest.Server, path string, target any) error {
	body, err := getPublicLoopBody(ctx, server, path, "")
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, target); err != nil {
		return fmt.Errorf("public read %s returned invalid JSON: %w", path, err)
	}
	return nil
}

// getPublicLoopReadModel fetches a gzip read model and returns its decoded
// bytes. The request asks for gzip explicitly, so the transport leaves the
// body encoded and the digest is checked against the decompressed JSON.
func getPublicLoopReadModel(ctx context.Context, server *httptest.Server, path string) ([]byte, error) {
	body, err := getPublicLoopBody(ctx, server, path, "gzip")
	if err != nil {
		return nil, err
	}
	reader, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("public read model %s is not gzip: %w", path, err)
	}
	defer reader.Close()
	decoded, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("decode public read model %s: %w", path, err)
	}
	return decoded, nil
}

func getPublicLoopBody(ctx context.Context, server *httptest.Server, path, acceptEncoding string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path, nil)
	if err != nil {
		return nil, err
	}
	if acceptEncoding != "" {
		request.Header.Set("Accept-Encoding", acceptEncoding)
	}
	response, err := server.Client().Do(request)
	if err != nil {
		return nil, err
	}
	body, readErr := io.ReadAll(response.Body)
	closeErr := response.Body.Close()
	if readErr != nil || closeErr != nil || response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("public read %s failed with status %d", path, response.StatusCode)
	}
	return body, nil
}

// verifyPublicLoopProofHead reads the private, token-authenticated proof head
// after the mirror restarts and requires it to match the pushed signed segment
// and its single artifact, proving the proof package was durably accepted.
func verifyPublicLoopProofHead(ctx context.Context, server *httptest.Server, ingestToken, sourceID string, manifest models.PublicProofManifest) error {
	path := "/proof-root?source=" + url.QueryEscape(sourceID)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path, nil)
	if err != nil {
		return fmt.Errorf("build private proof head request: %w", err)
	}
	request.Header.Set(constants.HeaderAuthorization, constants.BearerScheme+ingestToken)
	response, err := server.Client().Do(request)
	if err != nil {
		return fmt.Errorf("private read %s: %w", path, err)
	}
	body, readErr := io.ReadAll(response.Body)
	closeErr := response.Body.Close()
	if readErr != nil || closeErr != nil || response.StatusCode != http.StatusOK {
		return fmt.Errorf("private read %s failed with status %d", path, response.StatusCode)
	}
	var head models.PublicProofRootResponse
	if err := json.Unmarshal(body, &head); err != nil {
		return fmt.Errorf("private read %s returned invalid JSON: %w", path, err)
	}
	if head.SourceID != sourceID || head.SegmentIndex != manifest.SegmentIndex || head.ProofRootSHA256 != manifest.ProofRootSHA256 || head.ArtifactCount != len(manifest.Artifacts) {
		return fmt.Errorf("mirror proof head segment %d root %s with %d artifacts, want segment %d root %s with %d artifacts",
			head.SegmentIndex, head.ProofRootSHA256, head.ArtifactCount, manifest.SegmentIndex, manifest.ProofRootSHA256, len(manifest.Artifacts))
	}
	return nil
}

// verifyPublicLoopProofRouteAbsent requires the public listener to return 404
// for an accepted proof artifact's immutable URL: internal proof downloads are
// not served anonymously.
func verifyPublicLoopProofRouteAbsent(ctx context.Context, server *httptest.Server, proofPath string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+proofPath, nil)
	if err != nil {
		return fmt.Errorf("build public proof route request: %w", err)
	}
	response, err := server.Client().Do(request)
	if err != nil {
		return fmt.Errorf("public read %s: %w", proofPath, err)
	}
	_, readErr := io.Copy(io.Discard, response.Body)
	closeErr := response.Body.Close()
	if readErr != nil {
		return fmt.Errorf("read public proof route %s response: %w", proofPath, readErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close public proof route %s response: %w", proofPath, closeErr)
	}
	if response.StatusCode != http.StatusNotFound {
		return fmt.Errorf("public proof route %s returned status %d", proofPath, response.StatusCode)
	}
	return nil
}

func verifyPublicLoopMutationRoutesAbsent(ctx context.Context, server *httptest.Server) error {
	for _, path := range []string{"/ingest", "/keys/register", "/proof-ingest"} {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+path, nil)
		if err != nil {
			return err
		}
		request.Header.Set(constants.HeaderAuthorization, "Bearer qualification-token")
		request.Header.Set("Content-Type", "application/json")
		response, err := server.Client().Do(request)
		if err != nil {
			return err
		}
		_, readErr := io.Copy(io.Discard, response.Body)
		closeErr := response.Body.Close()
		if readErr != nil {
			return fmt.Errorf("read public mutation route %s response: %w", path, readErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close public mutation route %s response: %w", path, closeErr)
		}
		if response.StatusCode != http.StatusNotFound {
			return fmt.Errorf("public mutation route %s returned status %d", path, response.StatusCode)
		}
	}
	return nil
}

func publicLoopRecord(sequence int64, campaignID string) (models.PublicFeedRecord, error) {
	assignment := &evalv1.EvaluationAssignment{
		AssignmentId:    fmt.Sprintf("%s-assignment-%d", campaignID, sequence),
		RunId:           campaignID,
		ScenarioId:      "instruction-exact-format",
		Lane:            evalv1.EvaluationLane_EVALUATION_LANE_MODEL_ROLE,
		LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_QUEUED,
		Repetition:      1,
	}
	// This synthetic transport fixture has no measured campaign release.
	projection, err := evaluation.BuildAssignmentLifecycleProjection(assignment, evalv1.EvaluationScenarioCategory_EVALUATION_SCENARIO_CATEGORY_INSTRUCTION_ADHERENCE, time.Unix(sequence, 0).UTC(), evaluation.CampaignRelease{Basis: evaluation.ReleaseBasisUnknown})
	if err != nil {
		return models.PublicFeedRecord{}, fmt.Errorf("public loop: build campaign projection: %w", err)
	}
	content, err := evaluation.MarshalCampaignProjectionEnvelope(
		string(projection.ProtoReflect().Descriptor().Name()),
		evaluation.AssignmentLifecycleIdempotencyKey(assignment.GetRunId(), assignment.GetAssignmentId(), assignment.GetLifecycleStatus()),
		projection,
	)
	if err != nil {
		return models.PublicFeedRecord{}, fmt.Errorf("public loop: marshal campaign projection: %w", err)
	}
	return models.PublicFeedRecord{
		Sequence:    sequence,
		RecordType:  models.PublicFeedRecordTypeProjection,
		RecordHash:  hashBytes(content),
		RecordBytes: string(content),
	}, nil
}

func writePublicLoopEvidence(path string, evidence publicLoopEvidence) error {
	content, err := json.MarshalIndent(evidence, "", "  ")
	if err != nil {
		return err
	}
	content = append(content, '\n')
	file, err := os.OpenFile(filepath.Clean(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, constants.PermFilePrivate)
	if err != nil {
		return fmt.Errorf("create public loop evidence: %w", err)
	}
	if _, err := file.Write(content); err != nil {
		_ = file.Close()
		return fmt.Errorf("write public loop evidence: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close public loop evidence: %w", err)
	}
	return nil
}

func canonicalContentHash(value any) (string, error) {
	content, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	var object map[string]any
	if err := json.Unmarshal(content, &object); err != nil {
		return "", err
	}
	delete(object, "content_hash")
	canonical, err := json.Marshal(object)
	if err != nil {
		return "", err
	}
	return hashBytes(canonical), nil
}

func hashBytes(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func rejectTrailingJSON(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return fmt.Errorf("candidate identity contains trailing JSON")
	}
	return nil
}

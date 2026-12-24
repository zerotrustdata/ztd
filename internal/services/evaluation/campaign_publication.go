// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	stdfs "io/fs"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// CampaignPublicFeedRecord is one append-only public feed payload ready for
// signing by the host publisher.
type CampaignPublicFeedRecord struct {
	Sequence    int64
	RecordType  models.PublicFeedRecordType
	RecordHash  string
	RecordBytes string
}

// PublicFeedRecord returns the wire record the Gateway batch endpoint reads.
func (r CampaignPublicFeedRecord) PublicFeedRecord() models.PublicFeedRecord {
	recordType := r.RecordType
	if recordType == "" {
		recordType = models.PublicFeedRecordTypeProjection
	}
	return models.PublicFeedRecord{Sequence: r.Sequence, RecordType: recordType, RecordHash: r.RecordHash, RecordBytes: r.RecordBytes}
}

// SplitCampaignFeedBatches splits records, in order, into batches the Gateway
// batch endpoint accepts. The endpoint bounds the JSON request body, which
// carries each record's bytes as an escaped JSON string, so a batch is
// budgeted by its encoded size. The encoded size is never below the raw size,
// so the mirror's raw-byte bound holds too. Each record is sized at the widest
// sequence number, so an exporter that resequences a batch on retry cannot
// push it over the bound.
func SplitCampaignFeedBatches(records []CampaignPublicFeedRecord) ([][]CampaignPublicFeedRecord, error) {
	batches := make([][]CampaignPublicFeedRecord, 0, 1)
	const emptyArrayBytes = len("[]")
	start, bodyBytes := 0, emptyArrayBytes
	for index, record := range records {
		wire := record.PublicFeedRecord()
		wire.Sequence = math.MaxInt64
		encoded, err := json.Marshal(wire)
		if err != nil {
			return nil, fmt.Errorf("evaluation: split public feed batches: encode record %d: %w", index, err)
		}
		if emptyArrayBytes+len(encoded) > constants.PublicFeedBatchMaxBytes {
			return nil, fmt.Errorf("evaluation: split public feed batches: record %d encodes to %d bytes, over the %d-byte batch body bound: %w", index, len(encoded), constants.PublicFeedBatchMaxBytes, constants.ErrPublicFeedBatchOversized)
		}
		count := index - start
		added := len(encoded)
		if count > 0 {
			added += len(",")
		}
		if count > 0 && (count >= constants.PublicFeedBatchMaxRecords || bodyBytes+added > constants.PublicFeedBatchMaxBytes) {
			batches = append(batches, records[start:index])
			start, bodyBytes, added = index, emptyArrayBytes, len(encoded)
		}
		bodyBytes += added
	}
	if start < len(records) {
		batches = append(batches, records[start:])
	}
	return batches, nil
}

// CampaignFeedExporter publishes signed public feed batches. The publisher
// remains the sole sequence owner.
type CampaignFeedExporter interface {
	HighWaterSequence(ctx context.Context) (int64, error)
	ExportBatch(ctx context.Context, records []CampaignPublicFeedRecord) error
}

type campaignFeedPublishRequest struct {
	IdempotencyKey string
	RecordType     models.PublicFeedRecordType
	Body           []byte
}

type cachedRunAggregateState struct {
	runID       string
	run         *evalv1.EvaluationRun
	assignments []*evalv1.EvaluationAssignment
	results     map[string]*evalv1.EvaluationAssignmentResult
	state       *runAggregateState
}

// CampaignPublicationCoordinator projects canonical campaign state into typed
// public records and coordinates idempotent publisher export.
type CampaignPublicationCoordinator struct {
	store                  CampaignStore
	files                  fs.RuntimeFileService
	publicationState       CampaignPublicationStateStore
	exporter               CampaignFeedExporter
	proofPublisher         CampaignProofPublisher
	mirrorProbe            CampaignMirrorProbe
	deferProofMirrorPush   bool
	deferProofCatalogFlush bool
	pendingProofMirrorPush bool
	skipMirrorProbeRunID   string
	exportMu               sync.Mutex
	publicationStateMu     sync.Mutex
	publicationStateCache  *CampaignPublicationState
	aggregateCacheEnabled  bool
	cachedAggregate        *cachedRunAggregateState
	leaseLiveness          LeaseLiveness
}

// WithLeaseLiveness lets host publications report the same process-aware status
// as eval runs. It is evaluated only when publishing, never on a timer.
func (c *CampaignPublicationCoordinator) WithLeaseLiveness(live LeaseLiveness) *CampaignPublicationCoordinator {
	c.leaseLiveness = live
	return c
}

func NewCampaignPublicationCoordinator(store CampaignStore, files fs.RuntimeFileService, publicationState CampaignPublicationStateStore, exporter CampaignFeedExporter) *CampaignPublicationCoordinator {
	return &CampaignPublicationCoordinator{
		store:            store,
		files:            files,
		publicationState: publicationState,
		exporter:         exporter,
	}
}

// WithMirrorProbe enables drift-aware catch-up when the gateway mirror volume
// was wiped but host publication idempotency state remains.
func (c *CampaignPublicationCoordinator) WithMirrorProbe(probe CampaignMirrorProbe) *CampaignPublicationCoordinator {
	if c != nil {
		c.mirrorProbe = probe
	}
	return c
}

// MirrorProbe returns the configured mirror probe, if any.
func (c *CampaignPublicationCoordinator) MirrorProbe() CampaignMirrorProbe {
	if c == nil {
		return nil
	}
	return c.mirrorProbe
}

// NoteDatasetAbsent informs the coordinator that the dataset for runID is known
// to be absent from the public mirror, skipping redundant probe calls.
func (c *CampaignPublicationCoordinator) NoteDatasetAbsent(runID string) {
	if c != nil {
		c.skipMirrorProbeRunID = runID
	}
}

// WithProofPublisher attaches an optional proof-catalog publisher used to ingest
// per-assignment audit slice artifacts at terminal publication time.
func (c *CampaignPublicationCoordinator) WithProofPublisher(publisher CampaignProofPublisher) *CampaignPublicationCoordinator {
	if c != nil {
		c.proofPublisher = publisher
	}
	return c
}

// PublishAssignmentLiveEvents emits disclosure-safe stage_updated and
// metric_updated records for one terminal assignment result.
func (c *CampaignPublicationCoordinator) PublishAssignmentLiveEvents(ctx context.Context, assignment *evalv1.EvaluationAssignment, result *evalv1.EvaluationAssignmentResult) error {
	if c == nil || c.store == nil || c.files == nil || c.exporter == nil || assignment == nil || result == nil {
		return fmt.Errorf("evaluation: publish assignment live events: %w", constants.ErrMissingRequiredField)
	}
	requests, err := c.buildAssignmentLiveEventPublishRequests(ctx, assignment, result)
	if err != nil {
		return err
	}
	_, err = c.exportFeedRecords(ctx, assignment.GetRunId(), requests)
	return err
}

// PublishAssignmentLifecycle emits one lifecycle projection when it has not yet
// been published for the run.
func (c *CampaignPublicationCoordinator) PublishAssignmentLifecycle(ctx context.Context, assignment *evalv1.EvaluationAssignment, scenarioCategory evalv1.EvaluationScenarioCategory, observedAt time.Time) error {
	if c == nil || c.store == nil || c.files == nil || c.exporter == nil || assignment == nil {
		return fmt.Errorf("evaluation: publish assignment lifecycle: %w", constants.ErrMissingRequiredField)
	}
	release, err := c.loadRunRelease(ctx, assignment.GetRunId())
	if err != nil {
		return err
	}
	projection, err := BuildAssignmentLifecycleProjection(assignment, scenarioCategory, observedAt, release)
	if err != nil {
		return err
	}
	idempotencyKey := AssignmentLifecycleIdempotencyKey(assignment.GetRunId(), assignment.GetAssignmentId(), assignment.GetLifecycleStatus())
	return c.publishEnvelope(ctx, assignment.GetRunId(), idempotencyKey, publicMessageTypeAssignmentLifecycle, projection)
}

// PublishAssignmentLifecycles emits lifecycle projections for a batch of assignments in bounded feed batches.
func (c *CampaignPublicationCoordinator) PublishAssignmentLifecycles(ctx context.Context, runID string, assignments []*evalv1.EvaluationAssignment, catalog *evalv1.EvaluationScenarioCatalog) error {
	if c == nil || c.store == nil || c.files == nil || c.exporter == nil {
		return fmt.Errorf("evaluation: publish assignment lifecycles: %w", constants.ErrMissingRequiredField)
	}
	if len(assignments) == 0 {
		return nil
	}
	if runID == "" {
		runID = assignments[0].GetRunId()
	}
	if runID == "" {
		return fmt.Errorf("evaluation: publish assignment lifecycles: %w", constants.ErrMissingRequiredField)
	}
	release, err := c.loadRunRelease(ctx, runID)
	if err != nil {
		return err
	}
	requests := make([]campaignFeedPublishRequest, 0, len(assignments))
	for _, assignment := range assignments {
		if assignment == nil {
			continue
		}
		category, err := ScenarioCategoryForAssignment(catalog, assignment)
		if err != nil {
			return err
		}
		request, err := buildAssignmentLifecyclePublishRequest(assignment, category, assignmentLifecycleObservedAt(assignment), release)
		if err != nil {
			return err
		}
		requests = append(requests, request)
	}
	if len(requests) == 0 {
		return nil
	}
	_, err = c.exportFeedRecords(ctx, runID, requests)
	return err
}

// PublishAssignmentResult emits one terminal result projection when it has not
// yet been published for the run.
func (c *CampaignPublicationCoordinator) PublishAssignmentResult(ctx context.Context, assignment *evalv1.EvaluationAssignment, result *evalv1.EvaluationAssignmentResult, scenarioCategory evalv1.EvaluationScenarioCategory, verificationStatus string) error {
	if c == nil || c.store == nil || c.files == nil || c.exporter == nil || assignment == nil || result == nil {
		return fmt.Errorf("evaluation: publish assignment result: %w", constants.ErrMissingRequiredField)
	}
	idempotencyKey := AssignmentResultIdempotencyKey(assignment.GetRunId(), assignment.GetAssignmentId())
	run, err := c.store.LoadRun(ctx, assignment.GetRunId())
	if err != nil {
		return fmt.Errorf("evaluation: publish assignment result: load run: %w", err)
	}
	catalog, err := c.store.LoadScenarioCatalog(ctx, run.GetCampaignBinding().GetCampaignId())
	if err != nil {
		return err
	}
	artifacts, err := c.store.LoadScenarioArtifacts(ctx, run.GetCampaignBinding().GetCampaignId(), catalog)
	if err != nil {
		return fmt.Errorf("evaluation: publish assignment result: load scenario artifacts: %w", err)
	}
	liveRequests, err := c.buildAssignmentLiveEventPublishRequests(ctx, assignment, result)
	if err != nil {
		return err
	}
	auditBindings, err := c.ingestAssignmentAuditBindings(ctx, assignment, result, artifacts, liveRequests)
	if err != nil {
		return err
	}
	request, err := c.buildAssignmentResultPublishRequest(ctx, run, catalog, artifacts, assignment, result, scenarioCategory, verificationStatus, idempotencyKey, auditBindings)
	if err != nil {
		return err
	}
	var observedAt time.Time
	if completed := result.GetCompletedAt(); completed != nil {
		observedAt = completed.AsTime()
	}
	runID := assignment.GetRunId()
	_, _, results, state, err := c.loadRunAggregateState(ctx, runID)
	if err != nil {
		return err
	}
	if !c.assignmentBundleRequired(state, results) {
		aggregates, err := c.buildRunAggregatePublishRequests(ctx, runID, observedAt)
		if err != nil {
			return err
		}
		// The mirror commits the result and its derived summaries together. A
		// browser never has to infer a run's totals from assignment activity.
		_, err = c.exportFeedRecords(ctx, runID, append([]campaignFeedPublishRequest{request}, aggregates...))
		return err
	}
	// A settled run's summary names its assignment bundle, which the Gateway
	// builds from exported results, so this result is exported before the
	// aggregates are built.
	if _, err := c.exportFeedRecords(ctx, runID, []campaignFeedPublishRequest{request}); err != nil {
		return err
	}
	aggregates, err := c.buildRunAggregatePublishRequests(ctx, runID, observedAt)
	if err != nil {
		return err
	}
	_, err = c.exportFeedRecords(ctx, runID, aggregates)
	return err
}

func (c *CampaignPublicationCoordinator) buildAssignmentResultPublishRequest(
	ctx context.Context,
	run *evalv1.EvaluationRun,
	catalog *evalv1.EvaluationScenarioCatalog,
	artifacts map[string]ScenarioArtifacts,
	assignment *evalv1.EvaluationAssignment,
	result *evalv1.EvaluationAssignmentResult,
	scenarioCategory evalv1.EvaluationScenarioCategory,
	verificationStatus string,
	idempotencyKey string,
	auditBindings []*evalv1.PublicEvidenceBinding,
) (campaignFeedPublishRequest, error) {
	if c == nil || c.files == nil || run == nil || catalog == nil || assignment == nil || result == nil || idempotencyKey == "" {
		return campaignFeedPublishRequest{}, fmt.Errorf("evaluation: publish assignment result: %w", constants.ErrMissingRequiredField)
	}
	store, ok := c.store.(*Store)
	if !ok {
		return campaignFeedPublishRequest{}, fmt.Errorf("evaluation: publish assignment result: resolve scenario context: %w", constants.ErrEvidenceScopeMismatch)
	}
	release, err := c.store.LoadCampaignRelease(ctx, run.GetCampaignBinding().GetCampaignId())
	if err != nil {
		return campaignFeedPublishRequest{}, err
	}
	scenario, scenarioErr := ResolvePublicScenarioContext(ctx, store, run, catalog, assignment, artifacts)
	if scenarioErr != nil && !errors.Is(scenarioErr, constants.ErrEvidenceArtifactMalformed) {
		return campaignFeedPublishRequest{}, scenarioErr
	}
	benchmark, err := c.buildAssignmentBenchmarkObservations(ctx, result)
	if err != nil {
		return campaignFeedPublishRequest{}, err
	}
	resources, err := BuildPublicResourceSummary(result)
	if err != nil {
		return campaignFeedPublishRequest{}, err
	}
	transcripts, err := BuildPublicAssignmentTranscripts(ctx, c.store, assignment, result)
	if err != nil {
		return campaignFeedPublishRequest{}, err
	}
	extensions := PublicAssignmentRecordExtensions{
		RoleTranscripts:       transcripts,
		BenchmarkObservations: benchmark,
		ResourceSummary:       resources,
	}
	var record *PublicAssignmentRecord
	if scenarioErr == nil {
		record, err = BuildPublicAssignmentProjection(ctx, PublicAssignmentBuildInput{
			Release:            release,
			Assignment:         assignment,
			Result:             result,
			ScenarioContext:    scenario,
			EvidenceBindings:   auditBindings,
			VerificationStatus: verificationStatus,
			Extensions:         extensions,
		})
	} else {
		projection, projectionErr := BuildAssignmentResultProjection(assignment, result, scenarioCategory, DerivePublicSummaryStatus(result), verificationStatus, release)
		if projectionErr != nil {
			return campaignFeedPublishRequest{}, projectionErr
		}
		projection.VerificationMetadata = nil
		activity, bindings, evidenceErr := BuildPublicAssignmentEvidence(PublicAssignmentEvidenceInput{
			Result:       result,
			PublicProofs: auditBindings,
		})
		if evidenceErr != nil {
			return campaignFeedPublishRequest{}, evidenceErr
		}
		projection.ActivitySummary = activity.Summary
		projection.EvidenceBindings = bindings
		record = &PublicAssignmentRecord{Projection: projection, Extensions: extensions}
	}
	if err != nil {
		return campaignFeedPublishRequest{}, err
	}
	body, err := MarshalAssignmentResultProjectionEnvelope(idempotencyKey, record)
	if err != nil {
		return campaignFeedPublishRequest{}, err
	}
	return campaignFeedPublishRequest{IdempotencyKey: idempotencyKey, RecordType: models.PublicFeedRecordTypeProjection, Body: body}, nil
}

func buildAssignmentLifecyclePublishRequest(assignment *evalv1.EvaluationAssignment, scenarioCategory evalv1.EvaluationScenarioCategory, observedAt time.Time, release CampaignRelease) (campaignFeedPublishRequest, error) {
	if assignment == nil {
		return campaignFeedPublishRequest{}, fmt.Errorf("evaluation: publish assignment lifecycle: %w", constants.ErrMissingRequiredField)
	}
	projection, err := BuildAssignmentLifecycleProjection(assignment, scenarioCategory, observedAt, release)
	if err != nil {
		return campaignFeedPublishRequest{}, err
	}
	idempotencyKey := AssignmentLifecycleIdempotencyKey(assignment.GetRunId(), assignment.GetAssignmentId(), assignment.GetLifecycleStatus())
	body, err := MarshalCampaignProjectionEnvelope(publicMessageTypeAssignmentLifecycle, idempotencyKey, projection)
	if err != nil {
		return campaignFeedPublishRequest{}, err
	}
	return campaignFeedPublishRequest{IdempotencyKey: idempotencyKey, RecordType: models.PublicFeedRecordTypeProjection, Body: body}, nil
}

func (c *CampaignPublicationCoordinator) buildAssignmentBenchmarkObservations(ctx context.Context, result *evalv1.EvaluationAssignmentResult) (*PublicBenchmarkObservations, error) {
	if c == nil || c.files == nil || result == nil {
		return nil, fmt.Errorf("evaluation: build assignment benchmark observations: %w", constants.ErrMissingRequiredField)
	}
	reader, err := NewCampaignProviderObservationReader(NewStore(c.files))
	if err != nil {
		return nil, err
	}
	return reader.BuildPublicBenchmarkObservations(ctx, result)
}

// PublishRunAggregates emits explorer evaluation_summary, catalog, model, and
// methodology snapshot records derived from canonical assignment and result state.
// A bound, applicable persisted verification report keeps the emitted summary in
// its verified state so later aggregate revisions cannot regress verification.
func (c *CampaignPublicationCoordinator) PublishRunAggregates(ctx context.Context, runID string, observedAt time.Time) (int, error) {
	requests, err := c.buildRunAggregatePublishRequests(ctx, runID, observedAt)
	if err != nil {
		return 0, err
	}
	return c.exportFeedRecords(ctx, runID, requests)
}

func (c *CampaignPublicationCoordinator) buildRunAggregatePublishRequests(ctx context.Context, runID string, observedAt time.Time) ([]campaignFeedPublishRequest, error) {
	if c == nil || c.store == nil || c.files == nil || c.exporter == nil || runID == "" {
		return nil, fmt.Errorf("evaluation: publish run aggregates: %w", constants.ErrMissingRequiredField)
	}
	run, assignments, results, state, err := c.loadRunAggregateState(ctx, runID)
	if err != nil {
		return nil, err
	}
	if state.Scheduled == 0 {
		return nil, nil
	}
	report, err := c.loadBoundRunVerification(ctx, runID, run, assignments, results)
	if err != nil {
		return nil, err
	}
	spec, err := c.store.LoadCampaignSpec(ctx, run.GetCampaignBinding().GetCampaignId())
	if err != nil {
		return nil, fmt.Errorf("evaluation: publish run aggregates: load campaign spec: %w", err)
	}
	bundleSHA256, err := c.publishRunBundle(ctx, runID, run.GetCampaignBinding().GetCampaignId(), spec.GetCampaignDigest(), results, state)
	if err != nil {
		return nil, err
	}
	records, err := BuildRunAggregateViewRecords(run, state, report, observedAt, bundleSHA256)
	if err != nil {
		return nil, err
	}
	return viewRecordsToPublishRequests(records), nil
}

// PublishRunVerification emits the post-verify evaluation_summary revision and
// republishes terminal assignment results carrying the report's outcome: an
// applicable failing report supersedes an earlier published pass, and a later
// pass restores it.
func (c *CampaignPublicationCoordinator) PublishRunVerification(ctx context.Context, runID string, report *evalv1.EvaluationVerificationReport) (int, error) {
	if c == nil || c.store == nil || c.files == nil || c.exporter == nil || runID == "" || report == nil || report.GetRunId() != runID {
		return 0, fmt.Errorf("evaluation: publish run verification: %w", constants.ErrMissingRequiredField)
	}
	c.deferProofMirrorPush = true
	defer func() {
		c.deferProofMirrorPush = false
		c.clearPublicationStateCache()
	}()
	run, assignments, results, state, err := c.loadRunAggregateState(ctx, runID)
	if err != nil {
		return 0, err
	}
	spec, err := c.store.LoadCampaignSpec(ctx, run.GetCampaignBinding().GetCampaignId())
	if err != nil {
		return 0, fmt.Errorf("evaluation: publish run verification: load campaign spec: %w", err)
	}
	catalog, err := c.store.LoadScenarioCatalog(ctx, run.GetCampaignBinding().GetCampaignId())
	if err != nil {
		return 0, err
	}
	population, err := NewCampaignPopulationAccountant(time.Now).AccountRun(ctx, c.store, report.GetRunId(), catalog)
	if err != nil {
		return 0, err
	}
	applicability, err := BuildRunVerificationApplicability(run, spec, catalog, assignments, results, uint32(population.ExpectedCells), report)
	if err != nil {
		return 0, err
	}
	verified := report.GetStatus() == evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS
	if !applicability.Applicable {
		return 0, fmt.Errorf("evaluation: publish run verification: report does not apply to persisted run evidence: %w", constants.ErrEvidenceScopeMismatch)
	}
	observedAt := time.Now().UTC()
	if report.GetVerifiedAt() != nil {
		observedAt = report.GetVerifiedAt().AsTime().UTC()
	}
	if err := c.clearOtherVerificationOutcome(ctx, runID, assignments, verified); err != nil {
		return 0, err
	}
	published, revisionErr := c.publishVerificationAssignmentRevisions(ctx, run, catalog, assignments, results, state, report, verified)
	// A failing report must still replace an earlier public pass on the summary
	// when evidence it rejects also blocks rebuilding its assignment revisions.
	if revisionErr != nil && verified {
		return published, revisionErr
	}
	bundleSHA256, bundleErr := c.publishRunBundle(ctx, runID, run.GetCampaignBinding().GetCampaignId(), spec.GetCampaignDigest(), results, state)
	if bundleErr != nil {
		return published, errors.Join(revisionErr, bundleErr)
	}
	records, err := BuildRunVerificationViewRecords(run, state, report, observedAt, bundleSHA256)
	if err != nil {
		return published, errors.Join(revisionErr, err)
	}
	summaryCount, err := c.exportFeedRecords(ctx, runID, viewRecordsToPublishRequests(records))
	return published + summaryCount, errors.Join(revisionErr, err)
}

// publishVerificationAssignmentRevisions publishes one assignment revision per
// settled result, carrying the report's outcome, then flushes its proofs.
func (c *CampaignPublicationCoordinator) publishVerificationAssignmentRevisions(
	ctx context.Context,
	run *evalv1.EvaluationRun,
	catalog *evalv1.EvaluationScenarioCatalog,
	assignments []*evalv1.EvaluationAssignment,
	results map[string]*evalv1.EvaluationAssignmentResult,
	state *runAggregateState,
	report *evalv1.EvaluationVerificationReport,
	verified bool,
) (int, error) {
	runID := run.GetRunId()
	requests, err := c.buildVerificationAssignmentRevisions(ctx, run, catalog, assignments, results, state, report, verified)
	if err != nil {
		return 0, err
	}
	published, err := c.exportFeedRecords(ctx, runID, requests)
	if err != nil {
		return published, err
	}
	return published, c.flushProofCatalog(ctx)
}

func (c *CampaignPublicationCoordinator) buildVerificationAssignmentRevisions(
	ctx context.Context,
	run *evalv1.EvaluationRun,
	catalog *evalv1.EvaluationScenarioCatalog,
	assignments []*evalv1.EvaluationAssignment,
	results map[string]*evalv1.EvaluationAssignmentResult,
	state *runAggregateState,
	report *evalv1.EvaluationVerificationReport,
	verified bool,
) ([]campaignFeedPublishRequest, error) {
	runID := run.GetRunId()
	verificationStatus := "unverified"
	if verified {
		verificationStatus = "verified"
	}
	requests := make([]campaignFeedPublishRequest, 0, len(assignments))
	artifacts, err := c.store.LoadScenarioArtifacts(ctx, run.GetCampaignBinding().GetCampaignId(), catalog)
	if err != nil {
		return nil, fmt.Errorf("evaluation: publish run verification: load scenario artifacts: %w", err)
	}
	store, ok := c.store.(*Store)
	if !ok {
		return nil, fmt.Errorf("evaluation: publish run verification: resolve scenario context: %w", constants.ErrEvidenceScopeMismatch)
	}
	publicationState, err := c.loadPublicationState(ctx, runID)
	if err != nil {
		return nil, err
	}
	// The republish reuses catalogued proof packages when available, or ingests
	// missing proofs before any verified record is built.
	proofs, err := c.republishAuditProofs(ctx, assignments, results, artifacts, publicationState)
	if err != nil {
		return nil, err
	}
	for _, assignment := range assignments {
		result := results[assignment.GetAssignmentId()]
		if result == nil {
			continue
		}
		scenario, scenarioErr := ResolvePublicScenarioContext(ctx, store, run, catalog, assignment, artifacts)
		if scenarioErr != nil && !errors.Is(scenarioErr, constants.ErrEvidenceArtifactMalformed) {
			return nil, scenarioErr
		}
		benchmark, err := c.buildAssignmentBenchmarkObservations(ctx, result)
		if err != nil {
			return nil, err
		}
		resources, err := BuildPublicResourceSummary(result)
		if err != nil {
			return nil, err
		}
		auditBindings := AssignmentAuditEvidenceBindingsFromHashes(proofs[assignment.GetAssignmentId()])
		key := verificationOutcomeResultKey(runID, assignment.GetAssignmentId(), verified)
		transcripts, err := BuildPublicAssignmentTranscripts(ctx, c.store, assignment, result)
		if err != nil {
			return nil, err
		}
		extensions := PublicAssignmentRecordExtensions{
			RoleTranscripts:       transcripts,
			BenchmarkObservations: benchmark,
			ResourceSummary:       resources,
		}
		var record *PublicAssignmentRecord
		if scenarioErr == nil {
			record, err = BuildPublicAssignmentProjection(ctx, PublicAssignmentBuildInput{
				Release:              state.Release,
				Assignment:           assignment,
				Result:               result,
				ScenarioContext:      scenario,
				EvidenceBindings:     auditBindings,
				VerificationMetadata: verificationOutcomeMetadata(report),
				VerificationStatus:   verificationStatus,
				Extensions:           extensions,
			})
		} else {
			category, categoryErr := ScenarioCategoryForAssignment(catalog, assignment)
			if categoryErr != nil {
				return nil, categoryErr
			}
			projection, projectionErr := BuildAssignmentResultProjection(assignment, result, category, DerivePublicSummaryStatus(result), verificationStatus, state.Release)
			if projectionErr != nil {
				return nil, projectionErr
			}
			projection.VerificationMetadata = verificationOutcomeMetadata(report)
			activity, bindings, evidenceErr := BuildPublicAssignmentEvidence(PublicAssignmentEvidenceInput{
				Result:       result,
				PublicProofs: auditBindings,
			})
			if evidenceErr != nil {
				return nil, evidenceErr
			}
			projection.ActivitySummary = activity.Summary
			projection.EvidenceBindings = bindings
			record = &PublicAssignmentRecord{Projection: projection, Extensions: extensions}
		}
		if err != nil {
			return nil, err
		}
		body, err := MarshalAssignmentResultProjectionEnvelope(key, record)
		if err != nil {
			return nil, err
		}
		requests = append(requests, campaignFeedPublishRequest{IdempotencyKey: key, RecordType: models.PublicFeedRecordTypeProjection, Body: body})
	}
	return requests, nil
}

// clearOtherVerificationOutcome forgets the other outcome's assignment keys, so
// pass, fail, pass republishes while a repeated outcome stays de-duplicated. It
// runs before export: a crash afterward can only repeat a revision, never
// suppress the one that supersedes the feed's current outcome.
func (c *CampaignPublicationCoordinator) clearOtherVerificationOutcome(ctx context.Context, runID string, assignments []*evalv1.EvaluationAssignment, verified bool) error {
	state, err := c.loadPublicationState(ctx, runID)
	if err != nil {
		return err
	}
	other := make(map[string]struct{}, len(assignments))
	for _, assignment := range assignments {
		other[verificationOutcomeResultKey(runID, assignment.GetAssignmentId(), !verified)] = struct{}{}
	}
	kept := make([]string, 0, len(state.PublishedIdempotency))
	for _, key := range state.PublishedIdempotency {
		if _, found := other[key]; !found {
			kept = append(kept, key)
		}
	}
	if len(kept) == len(state.PublishedIdempotency) {
		return nil
	}
	state.PublishedIdempotency = kept
	return c.savePublicationState(ctx, state)
}

func verificationOutcomeResultKey(runID, assignmentID string, verified bool) string {
	if verified {
		return AssignmentVerifiedResultIdempotencyKey(runID, assignmentID)
	}
	return AssignmentFailedVerificationResultIdempotencyKey(runID, assignmentID)
}

// verificationOutcomeMetadata binds an assignment revision to an applicable
// report and carries that report's own verdict.
func verificationOutcomeMetadata(report *evalv1.EvaluationVerificationReport) *evalv1.PublicVerificationMetadata {
	metadata := exportVerificationMetadata(report, true)
	metadata.VerifierState = report.GetStatus()
	return metadata
}

// PublishRunCompletion emits the terminal evaluation_summary and completion
// aggregate snapshots once every scheduled assignment is settled. A bound,
// applicable persisted verification report keeps the emitted summary in its
// verified state so completion revisions cannot regress verification.
func (c *CampaignPublicationCoordinator) PublishRunCompletion(ctx context.Context, runID string, observedAt time.Time) (int, error) {
	if c == nil || c.store == nil || c.files == nil || c.exporter == nil || runID == "" {
		return 0, fmt.Errorf("evaluation: publish run completion: %w", constants.ErrMissingRequiredField)
	}
	run, assignments, results, state, err := c.loadRunAggregateState(ctx, runID)
	if err != nil {
		return 0, err
	}
	if !RunAggregateComplete(assignments, results, state) {
		return 0, nil
	}
	report, err := c.loadBoundRunVerification(ctx, runID, run, assignments, results)
	if err != nil {
		return 0, err
	}
	spec, err := c.store.LoadCampaignSpec(ctx, run.GetCampaignBinding().GetCampaignId())
	if err != nil {
		return 0, fmt.Errorf("evaluation: publish run completion: load campaign spec: %w", err)
	}
	bundleSHA256, err := c.publishRunBundle(ctx, runID, run.GetCampaignBinding().GetCampaignId(), spec.GetCampaignDigest(), results, state)
	if err != nil {
		return 0, err
	}
	records, err := BuildRunCompletionViewRecords(run, assignments, results, state, report, observedAt, bundleSHA256)
	if err != nil {
		return 0, err
	}
	requests := viewRecordsToPublishRequests(records)
	return c.exportFeedRecords(ctx, runID, requests)
}

// ResetPublicationIdempotency clears gateway-owned publication idempotency so a
// run can be republished after the mirror volume was wiped.
func (c *CampaignPublicationCoordinator) ResetPublicationIdempotency(ctx context.Context, runID string) error {
	if c == nil || c.publicationState == nil || runID == "" {
		return fmt.Errorf("evaluation: reset publication idempotency: %w", constants.ErrMissingRequiredField)
	}
	state, err := c.publicationState.Load(ctx, runID)
	if err != nil {
		return err
	}
	state.PublishedIdempotency = []string{}
	state.PublishedProofArtifacts = map[string]CampaignPublishedProofArtifacts{}
	state.LastPublishedSequence = 0
	if err := c.savePublicationState(ctx, state); err != nil {
		return err
	}
	c.clearPublicationStateCache()
	return nil
}

// ResetFeedPublicationIdempotency clears feed export idempotency while
// preserving published proof artifact hashes so force restore can republish
// projections without rebuilding unchanged audit exports.
func (c *CampaignPublicationCoordinator) ResetFeedPublicationIdempotency(ctx context.Context, runID string) error {
	if c == nil || c.publicationState == nil || runID == "" {
		return fmt.Errorf("evaluation: reset feed publication idempotency: %w", constants.ErrMissingRequiredField)
	}
	state, err := c.publicationState.Load(ctx, runID)
	if err != nil {
		return err
	}
	preserved := make([]string, 0)
	for _, key := range state.PublishedIdempotency {
		if strings.HasSuffix(key, ":audit-proof") {
			preserved = append(preserved, key)
		}
	}
	state.PublishedIdempotency = preserved
	state.LastPublishedSequence = 0
	if err := c.savePublicationState(ctx, state); err != nil {
		return err
	}
	c.clearPublicationStateCache()
	return nil
}

// PublishRunCatchUpWithVerification republishes one run and, when the persisted
// verification report carries a bound verdict, emits the post-verify explorer
// revisions. Aggregate and completion revisions inside the catch-up already
// project the persisted report, so a verified state cannot regress.
func (c *CampaignPublicationCoordinator) PublishRunCatchUpWithVerification(ctx context.Context, runID string, report *evalv1.EvaluationVerificationReport) (int, error) {
	if report != nil && report.GetSchemaVersion() == CampaignSchemaVersion {
		report = nil
	}
	if report != nil && report.GetSchemaVersion() != campaignVerificationSchemaVersion {
		return 0, fmt.Errorf("evaluation: publish run catch-up with verification: unsupported report schema: %w", constants.ErrEvidenceArtifactMalformed)
	}
	if report != nil && report.GetRunId() != runID {
		return 0, fmt.Errorf("evaluation: publish run catch-up with verification: report run mismatch: %w", constants.ErrEvidenceScopeMismatch)
	}
	if report != nil && report.GetStatus() != evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_UNSPECIFIED {
		// Same binding rule as the aggregate path: a stale partial report is not
		// applied to an unsettled run and fails closed once the run settles.
		bound, err := c.boundRunVerification(ctx, runID, report)
		if err != nil {
			return 0, fmt.Errorf("evaluation: publish run catch-up with verification: %w", err)
		}
		report = bound
	}
	c.deferProofCatalogFlush = true
	c.aggregateCacheEnabled = true
	defer func() {
		c.deferProofCatalogFlush = false
		c.aggregateCacheEnabled = false
		c.cachedAggregate = nil
		c.clearPublicationStateCache()
	}()
	published, err := c.PublishRunCatchUp(ctx, runID)
	if err != nil {
		return published, err
	}
	if report != nil && report.GetStatus() != evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_UNSPECIFIED {
		verificationCount, err := c.PublishRunVerification(ctx, runID, report)
		if err != nil {
			return published, err
		}
		published += verificationCount
	}
	c.deferProofCatalogFlush = false
	if err := c.flushProofCatalog(ctx); err != nil {
		return published, err
	}
	return published, nil
}

// loadBoundRunVerification resolves the persisted run-level verification report
// for summary construction. A missing or legacy unbound report yields nil. A
// bound report that no longer applies on an in-progress run, or that verified
// fewer assignments than have settled since, is ignored so partial campaign
// verify does not block continued execute/publish. Any other non-applicable
// report on a settled run fails closed rather than producing a downgrade.
func (c *CampaignPublicationCoordinator) loadBoundRunVerification(ctx context.Context, runID string, run *evalv1.EvaluationRun, assignments []*evalv1.EvaluationAssignment, results map[string]*evalv1.EvaluationAssignmentResult) (*evalv1.EvaluationVerificationReport, error) {
	report, err := c.store.LoadCampaignVerification(ctx, runID)
	if err != nil {
		if errors.Is(err, constants.ErrNotFound) || errors.Is(err, stdfs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if report == nil || report.GetSchemaVersion() != campaignVerificationSchemaVersion {
		return nil, nil
	}
	spec, err := c.store.LoadCampaignSpec(ctx, run.GetCampaignBinding().GetCampaignId())
	if err != nil {
		return nil, fmt.Errorf("evaluation: load bound run verification: load campaign spec: %w", err)
	}
	catalog, err := c.store.LoadScenarioCatalog(ctx, run.GetCampaignBinding().GetCampaignId())
	if err != nil {
		return nil, err
	}
	population, err := NewCampaignPopulationAccountant(time.Now).AccountRun(ctx, c.store, runID, catalog)
	if err != nil {
		return nil, fmt.Errorf("evaluation: load bound run verification: account population: %w", err)
	}
	bound, err := bindRunVerification(run, spec, catalog, assignments, results, uint32(population.ExpectedCells), report)
	if err != nil {
		return nil, fmt.Errorf("evaluation: load bound run verification: %w", err)
	}
	return bound, nil
}

// boundRunVerification resolves a caller-supplied run verification report against
// the run's persisted evidence with the same rule as loadBoundRunVerification.
func (c *CampaignPublicationCoordinator) boundRunVerification(ctx context.Context, runID string, report *evalv1.EvaluationVerificationReport) (*evalv1.EvaluationVerificationReport, error) {
	run, assignments, results, _, err := c.loadRunAggregateState(ctx, runID)
	if err != nil {
		return nil, err
	}
	spec, err := c.store.LoadCampaignSpec(ctx, run.GetCampaignBinding().GetCampaignId())
	if err != nil {
		return nil, fmt.Errorf("evaluation: bound run verification: load campaign spec: %w", err)
	}
	catalog, err := c.store.LoadScenarioCatalog(ctx, run.GetCampaignBinding().GetCampaignId())
	if err != nil {
		return nil, err
	}
	population, err := NewCampaignPopulationAccountant(time.Now).AccountRun(ctx, c.store, runID, catalog)
	if err != nil {
		return nil, fmt.Errorf("evaluation: bound run verification: account population: %w", err)
	}
	return bindRunVerification(run, spec, catalog, assignments, results, uint32(population.ExpectedCells), report)
}

// bindRunVerification returns the report when it applies to the run's persisted
// evidence. A report that does not apply is not bound (nil) while the run still
// has unsettled assignments, or when it verified fewer assignments than have
// settled since, so a stale partial verification never blocks continued
// execute or publish. A settled run whose report covers its whole verified
// population yet does not apply fails closed with ErrEvidenceScopeMismatch
// rather than producing a downgrade.
func bindRunVerification(
	run *evalv1.EvaluationRun,
	spec *evalv1.EvaluationCampaignSpec,
	catalog *evalv1.EvaluationScenarioCatalog,
	assignments []*evalv1.EvaluationAssignment,
	results map[string]*evalv1.EvaluationAssignmentResult,
	expectedAssignmentCount uint32,
	report *evalv1.EvaluationVerificationReport,
) (*evalv1.EvaluationVerificationReport, error) {
	if !boundVerificationMetadataComplete(report) {
		return nil, fmt.Errorf("persisted report is malformed: %w", constants.ErrEvidenceArtifactMalformed)
	}
	applicability, err := BuildRunVerificationApplicability(run, spec, catalog, assignments, results, expectedAssignmentCount, report)
	if err != nil {
		return nil, err
	}
	if applicability.Applicable {
		return report, nil
	}
	state, err := CollectRunAggregateState(assignments, results)
	if err != nil {
		return nil, err
	}
	if !RunAggregateComplete(assignments, results, state) || report.GetVerifiedAssignmentCount() < applicability.VerifiedAssignmentCount {
		return nil, nil
	}
	return nil, fmt.Errorf("persisted report does not apply to run evidence: %w", constants.ErrEvidenceScopeMismatch)
}

// assignmentBundleRequired reports whether a summary for this run state names an
// assignment bundle: a proof publisher is attached, the run is settled, and at
// least one result record exists.
func (c *CampaignPublicationCoordinator) assignmentBundleRequired(state *runAggregateState, results map[string]*evalv1.EvaluationAssignmentResult) bool {
	if c == nil || c.proofPublisher == nil || !runAggregateSettled(state) {
		return false
	}
	for _, result := range results {
		if result != nil {
			return true
		}
	}
	return false
}

// publishRunBundle has the Gateway build the run's assignment bundle from the
// result records it has accepted and returns the bundle digest for the summary.
// The campaign identity names the run's campaign and the revision is its spec
// digest, which the caller already holds. A run that does not require a bundle
// yields an empty digest without a Gateway call. The Gateway answers
// idempotently, so every settled-run summary export fetches the current digest.
func (c *CampaignPublicationCoordinator) publishRunBundle(ctx context.Context, runID, campaignID, campaignRevision string, results map[string]*evalv1.EvaluationAssignmentResult, state *runAggregateState) (string, error) {
	if !c.assignmentBundleRequired(state, results) {
		return "", nil
	}
	input := RunBundleInput{CampaignID: campaignID, CampaignRevision: campaignRevision, RunID: runID}
	if err := input.validate(); err != nil {
		return "", err
	}
	if err := c.rejectUnpublishedRun(ctx, runID); err != nil {
		return "", err
	}
	digest, err := c.proofPublisher.PublishRunBundle(ctx, input)
	if err != nil {
		return "", fmt.Errorf("evaluation: publish run assignment bundle: %w", err)
	}
	return digest, nil
}

// RunUnpublished reports whether the owner unpublished a run. Publication
// reads the active run tree; an archived run is never published.
func (c *CampaignPublicationCoordinator) RunUnpublished(ctx context.Context, runID string) (bool, error) {
	if c == nil || c.files == nil || runID == "" {
		return false, fmt.Errorf("evaluation: check run unpublication: %w", constants.ErrMissingRequiredField)
	}
	return NewStore(c.files).RunUnpublished(ctx, runID)
}

// rejectUnpublishedRun refuses every outbound publication of an unpublished
// run. The Gateway's withdrawal is permanent, so a run sent again would only
// grow the signed feed with records the mirror hides, and its proof artifacts
// would be refused as equivocation.
func (c *CampaignPublicationCoordinator) rejectUnpublishedRun(ctx context.Context, runID string) error {
	unpublished, err := c.RunUnpublished(ctx, runID)
	if err != nil {
		return err
	}
	if unpublished {
		return fmt.Errorf("evaluation: publish run %s: %w", runID, constants.ErrEvaluationRunUnpublished)
	}
	return nil
}

func (c *CampaignPublicationCoordinator) PruneRunProofCatalog(ctx context.Context, runID string) error {
	if c == nil || c.proofPublisher == nil || runID == "" {
		return nil
	}
	if err := c.proofPublisher.PruneRunProofCatalog(ctx, runID); err != nil {
		return fmt.Errorf("evaluation: prune run proof catalog: %w", err)
	}
	return nil
}

func (c *CampaignPublicationCoordinator) flushProofCatalog(ctx context.Context) error {
	if c == nil || c.proofPublisher == nil || c.deferProofCatalogFlush {
		return nil
	}
	if !c.pendingProofMirrorPush {
		return nil
	}
	if err := c.proofPublisher.FlushProofCatalog(ctx); err != nil {
		return fmt.Errorf("evaluation: flush proof catalog: %w", err)
	}
	c.pendingProofMirrorPush = false
	return nil
}

func (c *CampaignPublicationCoordinator) clearPublicationStateCache() {
	if c != nil {
		c.publicationStateMu.Lock()
		c.publicationStateCache = nil
		c.publicationStateMu.Unlock()
		c.cachedAggregate = nil
	}
}

// recordPublishedProofArtifacts records the artifacts the Gateway answered for
// one run's audit proofs, keyed by assignment ID, under each proof's
// idempotency key in a single publication state save.
func (c *CampaignPublicationCoordinator) recordPublishedProofArtifacts(ctx context.Context, runID string, published map[string]CampaignPublishedProofArtifacts) error {
	if c == nil || c.publicationState == nil || runID == "" || len(published) == 0 {
		return nil
	}
	state, err := c.loadPublicationState(ctx, runID)
	if err != nil {
		return err
	}
	if state.PublishedProofArtifacts == nil {
		state.PublishedProofArtifacts = map[string]CampaignPublishedProofArtifacts{}
	}
	for assignmentID, artifacts := range published {
		if assignmentID == "" {
			continue
		}
		proofKey := AssignmentAuditProofIdempotencyKey(runID, assignmentID)
		if !containsString(state.PublishedIdempotency, proofKey) {
			state.PublishedIdempotency = append(state.PublishedIdempotency, proofKey)
		}
		state.PublishedProofArtifacts[assignmentID] = artifacts
	}
	sort.Strings(state.PublishedIdempotency)
	return c.savePublicationState(ctx, state)
}

func (c *CampaignPublicationCoordinator) loadPublicationState(ctx context.Context, runID string) (*CampaignPublicationState, error) {
	if c == nil || c.publicationState == nil || runID == "" {
		return nil, fmt.Errorf("evaluation: load publication state: %w", constants.ErrMissingRequiredField)
	}
	c.publicationStateMu.Lock()
	if c.publicationStateCache != nil && c.publicationStateCache.RunID == runID {
		cached := cloneCampaignPublicationState(c.publicationStateCache)
		c.publicationStateMu.Unlock()
		return cached, nil
	}
	c.publicationStateMu.Unlock()
	state, err := c.publicationState.Load(ctx, runID)
	if err != nil {
		return nil, err
	}
	c.publicationStateMu.Lock()
	c.publicationStateCache = cloneCampaignPublicationState(state)
	c.publicationStateMu.Unlock()
	return state, nil
}

func (c *CampaignPublicationCoordinator) savePublicationState(ctx context.Context, state *CampaignPublicationState) error {
	if c == nil || c.publicationState == nil || state == nil || state.RunID == "" {
		return fmt.Errorf("evaluation: save publication state: %w", constants.ErrMissingRequiredField)
	}
	if err := c.publicationState.Save(ctx, state); err != nil {
		return err
	}
	c.publicationStateMu.Lock()
	c.publicationStateCache = cloneCampaignPublicationState(state)
	c.publicationStateMu.Unlock()
	return nil
}

// PublishRunCatchUp scans one run and publishes any missing lifecycle and
// terminal result projections derived from canonical records.
func (c *CampaignPublicationCoordinator) PublishRunCatchUp(ctx context.Context, runID string) (int, error) {
	if c == nil || c.store == nil || c.files == nil || c.exporter == nil || runID == "" {
		return 0, fmt.Errorf("evaluation: publish run catch-up: %w", constants.ErrMissingRequiredField)
	}
	c.deferProofMirrorPush = true
	outerCache := c.aggregateCacheEnabled
	c.aggregateCacheEnabled = true
	defer func() {
		c.deferProofMirrorPush = false
		c.aggregateCacheEnabled = outerCache
		c.cachedAggregate = nil
		c.clearPublicationStateCache()
	}()
	resetRequired, err := c.mirrorCatchUpResetRequired(ctx, runID)
	if err != nil {
		return 0, err
	}
	if resetRequired {
		if err := c.ResetPublicationIdempotency(ctx, runID); err != nil {
			return 0, err
		}
	}
	run, assignments, results, state, err := c.loadRunAggregateState(ctx, runID)
	if err != nil {
		return 0, err
	}
	catalog, err := c.store.LoadScenarioCatalog(ctx, run.GetCampaignBinding().GetCampaignId())
	if err != nil {
		return 0, err
	}
	artifacts, err := c.store.LoadScenarioArtifacts(ctx, run.GetCampaignBinding().GetCampaignId(), catalog)
	if err != nil {
		return 0, fmt.Errorf("evaluation: publish run catch-up: load scenario artifacts: %w", err)
	}
	publicationState, err := c.loadPublicationState(ctx, runID)
	if err != nil {
		return 0, err
	}
	// Every audit proof this catch-up still needs is ingested before any result
	// record is built, so each record binds the digest the Gateway answered.
	proofs, err := c.catchUpAuditProofs(ctx, runID, assignments, results, artifacts, publicationState)
	if err != nil {
		return 0, err
	}
	requests := make([]campaignFeedPublishRequest, 0, len(assignments)*2)
	for _, assignment := range assignments {
		category, err := ScenarioCategoryForAssignment(catalog, assignment)
		if err != nil {
			return 0, err
		}
		result := results[assignment.GetAssignmentId()]
		if result == nil {
			lifecycleRequest, err := buildAssignmentLifecyclePublishRequest(assignment, category, assignmentLifecycleObservedAt(assignment), state.Release)
			if err != nil {
				return 0, err
			}
			requests = append(requests, lifecycleRequest)
			continue
		}
		resultKey := AssignmentResultIdempotencyKey(runID, assignment.GetAssignmentId())
		if publicationState != nil && containsString(publicationState.PublishedIdempotency, resultKey) {
			continue
		}
		resultRequest, err := c.buildAssignmentResultPublishRequest(
			ctx,
			run,
			catalog,
			artifacts,
			assignment,
			result,
			category,
			"unverified",
			AssignmentResultIdempotencyKey(runID, assignment.GetAssignmentId()),
			AssignmentAuditEvidenceBindingsFromHashes(proofs[assignment.GetAssignmentId()]),
		)
		if err != nil {
			return 0, err
		}
		requests = append(requests, resultRequest)
	}
	published, err := c.exportFeedRecords(ctx, runID, requests)
	if err != nil {
		return published, err
	}
	aggregateCount, err := c.PublishRunAggregates(ctx, runID, time.Now().UTC())
	if err != nil {
		return published, err
	}
	published += aggregateCount
	completionCount, err := c.PublishRunCompletion(ctx, runID, time.Now().UTC())
	if err != nil {
		return published, err
	}
	published += completionCount
	if err := c.flushProofCatalog(ctx); err != nil {
		return published, err
	}
	return published, nil
}

func (c *CampaignPublicationCoordinator) mirrorCatchUpResetRequired(ctx context.Context, runID string) (bool, error) {
	if c == nil || c.mirrorProbe == nil || runID == "" {
		return false, nil
	}
	if c.skipMirrorProbeRunID != runID {
		present, err := c.mirrorProbe.DatasetPresent(ctx, CampaignDatasetID(runID))
		if err != nil {
			return false, fmt.Errorf("evaluation: publish run catch-up: mirror probe: %w", err)
		}
		if present {
			return false, nil
		}
	}
	state, err := c.publicationState.Load(ctx, runID)
	if err != nil {
		return false, err
	}
	return len(state.PublishedIdempotency) > 0, nil
}

// activeAggregate returns the run state a catch-up has already loaded, or nil.
func (c *CampaignPublicationCoordinator) activeAggregate(runID string) *cachedRunAggregateState {
	if c.aggregateCacheEnabled && c.cachedAggregate != nil && c.cachedAggregate.runID == runID {
		return c.cachedAggregate
	}
	return nil
}

func (c *CampaignPublicationCoordinator) loadRunAggregateState(ctx context.Context, runID string) (*evalv1.EvaluationRun, []*evalv1.EvaluationAssignment, map[string]*evalv1.EvaluationAssignmentResult, *runAggregateState, error) {
	if cached := c.activeAggregate(runID); cached != nil {
		return cached.run, cached.assignments, cached.results, cached.state, nil
	}
	run, err := c.store.LoadRun(ctx, runID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	release, err := c.store.LoadCampaignRelease(ctx, run.GetCampaignBinding().GetCampaignId())
	if err != nil {
		return nil, nil, nil, nil, err
	}
	assignments, err := c.store.ListAssignments(ctx, runID)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if len(assignments) == 0 {
		return run, assignments, map[string]*evalv1.EvaluationAssignmentResult{}, &runAggregateState{Release: release, VariantRoles: map[string]*variantRoleAggregate{}}, nil
	}
	results, err := c.store.LoadAssignmentResults(ctx, runID, assignments)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	state, err := CollectRunAggregateState(assignments, results)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	catalog, err := c.store.LoadScenarioCatalog(ctx, run.GetCampaignBinding().GetCampaignId())
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if err := state.attachScenarioCatalog(catalog, assignments, results); err != nil {
		return nil, nil, nil, nil, err
	}
	spec, err := c.store.LoadCampaignSpec(ctx, run.GetCampaignBinding().GetCampaignId())
	if err != nil {
		return nil, nil, nil, nil, err
	}
	state.attachModelRegistry(spec.GetModelRegistry())
	state.attachJudgeVariant(spec.GetJudgeVariant())
	state.Release = release
	if c.leaseLiveness != nil {
		state.RunSummary, err = NewCampaignController(c.store, nil, nil, nil).RunSummary(ctx, runID)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		lease, leaseErr := NewStore(c.files).LoadRunLease(ctx, runID)
		switch {
		case leaseErr == nil:
			state.Executing = c.leaseLiveness(*lease)
		case !errors.Is(leaseErr, constants.ErrNotFound):
			return nil, nil, nil, nil, fmt.Errorf("evaluation: publish run lease status: %w", leaseErr)
		}
	}
	if RunAggregateComplete(assignments, results, state) {
		// Only a finished run claims an environment: a live dataset is
		// provisional and must not be matched against another run's.
		reader, err := NewCampaignProviderObservationReader(NewStore(c.files))
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if state.ProviderEnvironment, err = reader.ObservedProviderEnvironment(ctx, results); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	if c.aggregateCacheEnabled {
		c.cachedAggregate = &cachedRunAggregateState{
			runID:       runID,
			run:         run,
			assignments: assignments,
			results:     results,
			state:       state,
		}
	}
	return run, assignments, results, state, nil
}

func (c *CampaignPublicationCoordinator) loadRunRelease(ctx context.Context, runID string) (CampaignRelease, error) {
	if cached := c.activeAggregate(runID); cached != nil {
		return cached.state.Release, nil
	}
	run, err := c.store.LoadRun(ctx, runID)
	if err != nil {
		return CampaignRelease{}, fmt.Errorf("evaluation: load public run release: %w", err)
	}
	return c.store.LoadCampaignRelease(ctx, run.GetCampaignBinding().GetCampaignId())
}

func (c *CampaignPublicationCoordinator) publishEnvelope(ctx context.Context, runID, idempotencyKey, messageType string, record proto.Message) error {
	body, err := MarshalCampaignProjectionEnvelope(messageType, idempotencyKey, record)
	if err != nil {
		return err
	}
	_, err = c.exportFeedRecords(ctx, runID, []campaignFeedPublishRequest{{
		IdempotencyKey: idempotencyKey,
		RecordType:     models.PublicFeedRecordTypeProjection,
		Body:           body,
	}})
	return err
}

func (c *CampaignPublicationCoordinator) exportFeedRecords(ctx context.Context, runID string, requests []campaignFeedPublishRequest) (int, error) {
	if c == nil || c.exporter == nil || runID == "" {
		return 0, fmt.Errorf("evaluation: export feed records: %w", constants.ErrMissingRequiredField)
	}
	if len(requests) == 0 {
		return 0, nil
	}
	if c.publicationState == nil {
		return 0, fmt.Errorf("evaluation: export feed records: %w", constants.ErrMissingRequiredField)
	}
	c.exportMu.Lock()
	defer c.exportMu.Unlock()
	state, err := c.loadPublicationState(ctx, runID)
	if err != nil {
		return 0, err
	}
	pending := make([]campaignFeedPublishRequest, 0, len(requests))
	for _, request := range requests {
		if request.IdempotencyKey == "" || len(request.Body) == 0 {
			return 0, fmt.Errorf("evaluation: export feed records: %w", constants.ErrMissingRequiredField)
		}
		if containsString(state.PublishedIdempotency, request.IdempotencyKey) {
			continue
		}
		pending = append(pending, request)
	}
	if len(pending) == 0 {
		return 0, nil
	}
	if err := c.rejectUnpublishedRun(ctx, runID); err != nil {
		return 0, err
	}
	// Each accepted batch is recorded before the next is sent, so a retry
	// after a refused batch resends only the records the feed does not hold.
	const maxExportAttempts = 8
	published := 0
	for attempt := 0; attempt < maxExportAttempts; attempt++ {
		nextSequence, err := c.exporter.HighWaterSequence(ctx)
		if err != nil {
			return 0, err
		}
		records := make([]CampaignPublicFeedRecord, len(pending))
		for index, request := range pending {
			records[index] = buildCampaignPublicFeedRecord(nextSequence+1+int64(index), request.RecordType, request.Body)
		}
		batches, err := SplitCampaignFeedBatches(records)
		if err != nil {
			return 0, err
		}
		retry := false
		for _, batch := range batches {
			if err := c.exporter.ExportBatch(ctx, batch); err != nil {
				if attempt+1 < maxExportAttempts && isCampaignFeedSequenceOutOfOrder(err) {
					retry = true
					break
				}
				return 0, err
			}
			for _, request := range pending[:len(batch)] {
				state.PublishedIdempotency = append(state.PublishedIdempotency, request.IdempotencyKey)
			}
			sort.Strings(state.PublishedIdempotency)
			state.LastPublishedSequence = batch[len(batch)-1].Sequence
			if err := c.savePublicationState(ctx, state); err != nil {
				return 0, err
			}
			pending = pending[len(batch):]
			published += len(batch)
		}
		if !retry {
			return published, nil
		}
	}
	return 0, fmt.Errorf("evaluation: export feed records: %w", constants.ErrPublicFeedSequenceOutOfOrder)
}

func isCampaignFeedSequenceOutOfOrder(err error) bool {
	return errors.Is(err, constants.ErrPublicFeedSequenceOutOfOrder)
}

func viewRecordsToPublishRequests(records []CampaignViewRecord) []campaignFeedPublishRequest {
	requests := make([]campaignFeedPublishRequest, 0, len(records))
	for _, record := range records {
		requests = append(requests, campaignFeedPublishRequest{
			IdempotencyKey: record.IdempotencyKey,
			RecordType:     models.PublicFeedRecordTypeProjection,
			Body:           record.Body,
		})
	}
	return requests
}

func buildCampaignPublicFeedRecord(sequence int64, recordType models.PublicFeedRecordType, body []byte) CampaignPublicFeedRecord {
	if recordType == "" {
		recordType = models.PublicFeedRecordTypeProjection
	}
	digest := sha256.Sum256(body)
	return CampaignPublicFeedRecord{
		Sequence:    sequence,
		RecordType:  recordType,
		RecordHash:  hex.EncodeToString(digest[:]),
		RecordBytes: string(body),
	}
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

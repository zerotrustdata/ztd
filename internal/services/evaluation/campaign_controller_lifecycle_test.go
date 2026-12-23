// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/fs"
	"github.com/zerotrustdata/ztd/internal/services/keystore/keystoretest"
	"github.com/zerotrustdata/ztd/internal/testutil"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func secondTestModelVariant() *evalv1.ModelVariant {
	return &evalv1.ModelVariant{
		VariantId:      "gemma3-4b",
		ProviderClass:  "ollama",
		ServedModelTag: "gemma3:4b",
		ModelDigest:    repeatHex('c'),
		ModelFamily:    "gemma3",
	}
}

func TestCampaignControllerCreateCampaignIsIdempotentForTheSameFrozenSpec(t *testing.T) {
	f := newArchiveFixture(t)
	ctx := context.Background()
	create := CampaignCreateRequest{
		Platform:          testPlatform,
		CampaignID:        f.req.CampaignID,
		Catalog:           f.req.Catalog,
		Inventory:         f.req.Inventory,
		ScenarioArtifacts: f.req.ScenarioArtifacts,
		RepetitionCount:   f.req.RepetitionCount,
		Judge:             f.req.Judge,
	}

	first, err := f.controller.CreateCampaign(ctx, create)
	require.NoError(t, err)
	second, err := f.controller.CreateCampaign(ctx, create)
	require.NoError(t, err)
	assert.Equal(t, first.GetCampaignDigest(), second.GetCampaignDigest())
}

func TestCampaignControllerCreateCampaignRejectsADifferentSpecUnderTheSameID(t *testing.T) {
	f := newArchiveFixture(t)
	other, err := MaterializeModelRegistry(f.req.CampaignID, []*evalv1.ModelVariant{testModelVariant(), secondTestModelVariant()})
	require.NoError(t, err)

	_, err = f.controller.CreateCampaign(context.Background(), CampaignCreateRequest{
		Platform:          testPlatform,
		CampaignID:        f.req.CampaignID,
		Catalog:           f.req.Catalog,
		Inventory:         other,
		ScenarioArtifacts: f.req.ScenarioArtifacts,
		Judge:             f.req.Judge,
	})
	require.ErrorIs(t, err, constants.ErrEvaluationCampaignConflict)
}

// newUnfrozenCampaignFixture is newArchiveFixture over an empty runtime tree, so
// the campaign ID is still free to freeze.
func newUnfrozenCampaignFixture(t *testing.T) *archiveFixture {
	t.Helper()
	seeded := newArchiveFixture(t)
	raw, err := fs.NewRuntimeFileService(testutil.TempDir(t), nil)
	require.NoError(t, err)
	files := newVaultedEvidenceFiles(t, raw, keystoretest.NewMemoryKeyring())
	store := NewStore(files)
	controller := NewCampaignController(store, &stubCampaignExecutor{}, func() time.Time { return archiveTestNow }, func(prefix string) string { return prefix + "-1" })
	return &archiveFixture{files: files, store: store, controller: controller, req: seeded.req}
}

func TestCampaignControllerCreateCampaignFreezesNoPosture(t *testing.T) {
	f := newUnfrozenCampaignFixture(t)
	spec, err := f.controller.CreateCampaign(context.Background(), CampaignCreateRequest{
		Platform:          testPlatform,
		CampaignID:        f.req.CampaignID,
		Catalog:           f.req.Catalog,
		Inventory:         f.req.Inventory,
		ScenarioArtifacts: f.req.ScenarioArtifacts,
		RepetitionCount:   f.req.RepetitionCount,
		Judge:             f.req.Judge,
	})
	require.NoError(t, err)
	assert.Equal(t, evalv1.EvaluationGovernancePosture_EVALUATION_GOVERNANCE_POSTURE_UNSPECIFIED, spec.GetGovernancePosture())
	require.NoError(t, ValidateCampaignSpecDigest(spec))
}

func TestCampaignControllerStartRunFreezesEachRunsLiveGovernance(t *testing.T) {
	f := newArchiveFixture(t)
	ctx := context.Background()
	tribunal, err := NewRunGovernance(consensusPosture, testTribunalBinding())
	require.NoError(t, err)

	for runID, governance := range map[string]RunGovernance{"run-doctrine": testGovernance, "run-tribunal": tribunal} {
		run, err := f.controller.StartRun(ctx, RunStartRequest{ProviderObservationPolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM, ModelProvenancePolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM,
			PlatformRelease: testPlatform.Release, Governance: governance, CampaignID: f.req.CampaignID, RunID: runID})
		require.NoError(t, err, runID)
		assert.Equal(t, governance.Posture, run.GetActivePosture(), runID)
		assert.True(t, proto.Equal(governance.Consensus, run.GetConsensus()), runID)
		require.NoError(t, ValidateRunGovernance(run, governance), runID)
	}
}

func TestCampaignControllerStartRunRejectsMissingGovernance(t *testing.T) {
	f := newArchiveFixture(t)
	for name, governance := range map[string]RunGovernance{
		"no posture":   {Consensus: &evalv1.EvaluationConsensusIdentity{}},
		"no consensus": {Posture: consensusPosture},
	} {
		_, err := f.controller.StartRun(context.Background(), RunStartRequest{ProviderObservationPolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM, ModelProvenancePolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM,
			PlatformRelease: testPlatform.Release, Governance: governance, CampaignID: f.req.CampaignID, RunID: "run-ungoverned"})
		require.Error(t, err, name)
		assert.Equal(t, ExecutionFailurePosture, ClassifyExecutionFailure(err), name)
	}
	exists, err := f.store.RunExists(context.Background(), "run-ungoverned")
	require.NoError(t, err)
	assert.False(t, exists, "a rejected start must not persist a run")
}

func TestCampaignControllerCreateCampaignRequiresInputs(t *testing.T) {
	f := newArchiveFixture(t)
	_, err := f.controller.CreateCampaign(context.Background(), CampaignCreateRequest{Platform: testPlatform, CampaignID: f.req.CampaignID})
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)
}

func TestCampaignControllerStartRunBindsANewRunToAnExistingCampaign(t *testing.T) {
	f := newArchiveFixture(t)
	ctx := context.Background()

	run, err := f.controller.StartRun(ctx, RunStartRequest{Governance: testGovernance, ProviderObservationPolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_STRICT, ModelProvenancePolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_STRICT,
		PlatformRelease:            testPlatform.Release,
		CampaignID:                 f.req.CampaignID,
		RunID:                      "run-c",
		InferenceOperatorSessionID: "inf-2",
		DataRoster:                 []*evalv1.EvaluationRosterMember{{Index: 1, OperatorId: "data-op", OperatorSessionId: "data-2"}},
	})
	require.NoError(t, err)
	assert.Equal(t, "run-c", run.GetRunId())
	assert.Equal(t, evalv1.EvaluationLane_EVALUATION_LANE_MODEL_ROLE, run.GetLane())
	assert.Equal(t, evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_STRICT, run.GetProviderObservationPolicy())
	assert.Equal(t, evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_STRICT, run.GetModelProvenancePolicy())
	assert.Equal(t, "inf-2", run.GetCampaignBinding().GetInferenceOperatorSessionId())
	assert.Equal(t, f.req.Inventory.RegistryDigest, run.GetCampaignBinding().GetModelRegistryDigest())

	runIDs, err := f.store.ListCampaignRunIDs(ctx, f.req.CampaignID)
	require.NoError(t, err)
	assert.Equal(t, []string{"run-a", "run-b", "run-c"}, runIDs)
}

func TestCampaignControllerStartRunRejectsUnspecifiedWitnessPolicies(t *testing.T) {
	f := newArchiveFixture(t)
	_, err := f.controller.StartRun(context.Background(), RunStartRequest{Governance: testGovernance,
		PlatformRelease:           testPlatform.Release,
		CampaignID:                f.req.CampaignID,
		RunID:                     "run-unspecified-policy",
		ProviderObservationPolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM,
	})
	require.ErrorIs(t, err, constants.ErrEvaluationFlagsInvalid)
	exists, err := f.store.RunExists(context.Background(), "run-unspecified-policy")
	require.NoError(t, err)
	assert.False(t, exists, "a rejected start must not persist a run")
}

func createMultiModelCampaign(t *testing.T, f *archiveFixture, campaignID string) {
	t.Helper()
	variants := testFormationCatalogVariants()
	inventory, err := MaterializeModelRegistry(campaignID, variants)
	require.NoError(t, err)
	formationSet, err := GenerateFormationCatalogStackSet(FormationCatalogStackGenerationRequest{
		CampaignID: campaignID,
		Seed:       17,
		Variants:   inventory.Variants,
	})
	require.NoError(t, err)
	_, err = f.controller.CreateCampaign(context.Background(), CampaignCreateRequest{
		Platform:          testPlatform,
		CampaignID:        campaignID,
		Catalog:           f.req.Catalog,
		Inventory:         inventory,
		ScenarioArtifacts: f.req.ScenarioArtifacts,
		FormationStackSet: formationSet,
		Judge:             f.req.Judge,
	})
	require.NoError(t, err)
}

func TestCampaignControllerStartRunRejectsAMultiModelModelRoleCampaign(t *testing.T) {
	f := newArchiveFixture(t)
	createMultiModelCampaign(t, f, "multi-model")

	for _, lane := range []evalv1.EvaluationLane{
		evalv1.EvaluationLane_EVALUATION_LANE_UNSPECIFIED,
		evalv1.EvaluationLane_EVALUATION_LANE_MODEL_ROLE,
	} {
		_, err := f.controller.StartRun(context.Background(), RunStartRequest{Governance: testGovernance, ProviderObservationPolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM, ModelProvenancePolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM, PlatformRelease: testPlatform.Release, CampaignID: "multi-model", RunID: "run-multi", Lane: lane})
		require.ErrorIs(t, err, constants.ErrEvaluationCampaignSubjectInvalid, lane.String())
	}
	exists, err := f.store.RunExists(context.Background(), "run-multi")
	require.NoError(t, err)
	assert.False(t, exists, "a rejected start must not persist a run")
}

func TestCampaignControllerStartRunAllowsAMultiModelSystemCampaign(t *testing.T) {
	f := newArchiveFixture(t)
	createMultiModelCampaign(t, f, "multi-system")

	run, err := f.controller.StartRun(context.Background(), RunStartRequest{Governance: testGovernance, ProviderObservationPolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM, ModelProvenancePolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM,
		PlatformRelease: testPlatform.Release,
		CampaignID:      "multi-system",
		RunID:           "run-system",
		Lane:            evalv1.EvaluationLane_EVALUATION_LANE_SYSTEM,
	})
	require.NoError(t, err)
	assert.Equal(t, evalv1.EvaluationLane_EVALUATION_LANE_SYSTEM, run.GetLane())
}

func TestCampaignControllerStartRunRejectsExistingRunAndMissingCampaign(t *testing.T) {
	f := newArchiveFixture(t)
	ctx := context.Background()

	_, err := f.controller.StartRun(ctx, RunStartRequest{Governance: testGovernance, ProviderObservationPolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM, ModelProvenancePolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM, PlatformRelease: testPlatform.Release, CampaignID: f.req.CampaignID, RunID: "run-a"})
	require.ErrorContains(t, err, "run already exists")

	_, err = f.controller.StartRun(ctx, RunStartRequest{Governance: testGovernance, ProviderObservationPolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM, ModelProvenancePolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM, PlatformRelease: testPlatform.Release, CampaignID: "no-such-campaign", RunID: "run-x"})
	require.Error(t, err)

	_, err = f.controller.StartRun(ctx, RunStartRequest{Governance: testGovernance, ProviderObservationPolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM, ModelProvenancePolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM, PlatformRelease: testPlatform.Release, CampaignID: f.req.CampaignID})
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)
}

func TestCampaignControllerCancelRunStopsEveryAssignmentWithoutAResult(t *testing.T) {
	f := newArchiveFixture(t)
	ctx := context.Background()
	binding := CampaignExecutionBinding{
		Topology:            testOperatorTopology("inf-session", "data-session"),
		ModelRegistryDigest: f.req.Inventory.RegistryDigest,
		ModelRegistry:       f.req.Inventory.ToModelRegistryFreeze().Variants,
	}
	_, executed, err := f.controller.ExecuteNextAssignment(ctx, "run-a", binding, f.req.ScenarioArtifacts)
	require.NoError(t, err)
	require.True(t, executed)

	stopped, err := f.controller.CancelRun(ctx, "run-a")
	require.NoError(t, err)
	assert.Equal(t, 2, stopped)

	summary, err := f.controller.RunSummary(ctx, "run-a")
	require.NoError(t, err)
	assert.Zero(t, summary.QueuedCount)
	assert.Zero(t, summary.RunningCount)
	assert.Equal(t, uint32(3), summary.TerminalCount)
	assert.Equal(t, uint32(2), summary.StoppedCount)
	assert.Equal(t, "cancelled", CampaignRunStatus(summary, nil, false))

	next, ok, err := f.controller.ResumeNextAssignment(ctx, "run-a")
	require.NoError(t, err)
	assert.False(t, ok, "a cancelled run has nothing left to resume")
	assert.Nil(t, next)

	stoppedAgain, err := f.controller.CancelRun(ctx, "run-a")
	require.NoError(t, err)
	assert.Zero(t, stoppedAgain, "cancel is idempotent")

	other, err := f.controller.RunSummary(ctx, "run-b")
	require.NoError(t, err)
	assert.Equal(t, uint32(3), other.QueuedCount, "cancel is scoped to one run")
}

func TestCampaignControllerCancelRunStopsAnUnresolvedRunningAssignment(t *testing.T) {
	f := newArchiveFixture(t)
	ctx := context.Background()
	assignments, err := f.store.ListAssignments(ctx, "run-a")
	require.NoError(t, err)
	assignments[0].LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_RUNNING
	require.NoError(t, f.store.SaveAssignment(ctx, assignments[0]))

	summary, err := f.controller.RunSummary(ctx, "run-a")
	require.NoError(t, err)
	assert.Equal(t, "interrupted", CampaignRunStatus(summary, nil, false), "a running assignment with no live holder is interrupted")
	assert.Equal(t, "running", CampaignRunStatus(summary, nil, true))

	stopped, err := f.controller.CancelRun(ctx, "run-a")
	require.NoError(t, err)
	assert.Equal(t, 3, stopped)

	summary, err = f.controller.RunSummary(ctx, "run-a")
	require.NoError(t, err)
	assert.Equal(t, "cancelled", CampaignRunStatus(summary, nil, false))
}

func TestCampaignControllerCancelRunRequiresAStoreAndKnownRun(t *testing.T) {
	_, err := (*CampaignController)(nil).CancelRun(context.Background(), "run-a")
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)
}

func TestCampaignControllerStartRunRejectsABuildThatIsNotTheRecordedRelease(t *testing.T) {
	f := newArchiveFixture(t)

	_, err := f.controller.StartRun(context.Background(), RunStartRequest{Governance: testGovernance, ProviderObservationPolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM, ModelProvenancePolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM, CampaignID: f.req.CampaignID, RunID: "run-other-build", PlatformRelease: "v2.2.9"})
	require.ErrorIs(t, err, constants.ErrEvaluationPlatformReleaseMismatch)
	exists, err := f.store.RunExists(context.Background(), "run-other-build")
	require.NoError(t, err)
	assert.False(t, exists, "a rejected start must not persist a run")
}

func TestCampaignControllerStartRunEnforcesNoReleaseOnACampaignFrozenBeforeReleasesWereRecorded(t *testing.T) {
	f := newArchiveFixture(t)
	saveLegacyCampaign(t, f, "legacy-campaign")

	_, err := f.controller.StartRun(context.Background(), RunStartRequest{Governance: testGovernance, ProviderObservationPolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM, ModelProvenancePolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM, PlatformRelease: "v2.2.9", CampaignID: "legacy-campaign", RunID: "run-legacy"})
	require.NoError(t, err)
}

func TestCampaignControllerRequeueInterruptedAssignmentsResetsOrphanedRunningAndRemovesTrace(t *testing.T) {
	f := newArchiveFixture(t)
	ctx := context.Background()
	binding := CampaignExecutionBinding{
		Topology:            testOperatorTopology("inf-session", "data-session"),
		ModelRegistryDigest: f.req.Inventory.RegistryDigest,
		ModelRegistry:       f.req.Inventory.ToModelRegistryFreeze().Variants,
	}

	// Execute one assignment to completion so a terminal result exists.
	_, executed, err := f.controller.ExecuteNextAssignment(ctx, "run-a", binding, f.req.ScenarioArtifacts)
	require.NoError(t, err)
	require.True(t, executed)

	assignments, err := f.store.ListAssignments(ctx, "run-a")
	require.NoError(t, err)
	require.Len(t, assignments, 3)

	// Simulate an interrupted process: assignment[1] stuck in RUNNING without a
	// terminal result, plus an orphaned agent trace file.
	interrupted := assignments[1]
	interrupted.LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_RUNNING
	require.NoError(t, f.store.SaveAssignment(ctx, interrupted))
	require.NoError(t, f.store.SaveAssignmentAgentTrace(ctx, "run-a", interrupted.GetAssignmentId(), []byte(`{"orphaned":true}`)))

	// Before requeuing, ResumeNextAssignment fails closed.
	_, _, err = f.controller.ResumeNextAssignment(ctx, "run-a")
	require.ErrorIs(t, err, constants.ErrEvaluationAssignmentUnresolved)

	requeued, err := f.controller.RequeueInterruptedAssignments(ctx, "run-a")
	require.NoError(t, err)
	assert.Equal(t, 1, requeued)

	// Orphaned trace is removed and assignment is back in QUEUED.
	_, err = f.store.LoadAssignmentAgentTrace(ctx, "run-a", interrupted.GetAssignmentId())
	require.ErrorIs(t, err, constants.ErrNotFound)

	next, ok, err := f.controller.ResumeNextAssignment(ctx, "run-a")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, interrupted.GetAssignmentId(), next.GetAssignmentId())
	assert.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_QUEUED, next.GetLifecycleStatus())
	assert.Nil(t, next.GetStartedAt())
	assert.Nil(t, next.GetCompletedAt())

	// Second call is idempotent.
	requeuedAgain, err := f.controller.RequeueInterruptedAssignments(ctx, "run-a")
	require.NoError(t, err)
	assert.Zero(t, requeuedAgain)
}

func TestCampaignControllerRequeueInterruptedAssignmentsRejectsInvalidInput(t *testing.T) {
	_, err := (*CampaignController)(nil).RequeueInterruptedAssignments(context.Background(), "run-a")
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)

	f := newArchiveFixture(t)
	_, err = f.controller.RequeueInterruptedAssignments(context.Background(), "")
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)
}

func TestCampaignControllerRequeueInterruptedAssignmentsHandlesMissingTraceAndSkipsTerminalResult(t *testing.T) {
	f := newArchiveFixture(t)
	ctx := context.Background()
	binding := CampaignExecutionBinding{
		Topology:            testOperatorTopology("inf-session", "data-session"),
		ModelRegistryDigest: f.req.Inventory.RegistryDigest,
		ModelRegistry:       f.req.Inventory.ToModelRegistryFreeze().Variants,
	}

	// Execute one assignment so it has a persisted terminal result.
	res, executed, err := f.controller.ExecuteNextAssignment(ctx, "run-a", binding, f.req.ScenarioArtifacts)
	require.NoError(t, err)
	require.True(t, executed)

	assignments, err := f.store.ListAssignments(ctx, "run-a")
	require.NoError(t, err)
	require.Len(t, assignments, 3)

	// Force the completed assignment back to RUNNING while keeping its terminal result.
	var withResult *evalv1.EvaluationAssignment
	var withoutTrace *evalv1.EvaluationAssignment
	for _, a := range assignments {
		if a.GetAssignmentId() == res.GetAssignmentId() {
			withResult = a
		} else if withoutTrace == nil {
			withoutTrace = a
		}
	}
	require.NotNil(t, withResult)
	require.NotNil(t, withoutTrace)

	withResult.LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_RUNNING
	require.NoError(t, f.store.SaveAssignment(ctx, withResult))
	withoutTrace.LifecycleStatus = evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_RUNNING
	require.NoError(t, f.store.SaveAssignment(ctx, withoutTrace))

	requeued, err := f.controller.RequeueInterruptedAssignments(ctx, "run-a")
	require.NoError(t, err)
	assert.Equal(t, 1, requeued, "only the RUNNING assignment without a terminal result is requeued")

	reloadedNoTrace, err := f.store.LoadAssignment(ctx, "run-a", withoutTrace.GetAssignmentId())
	require.NoError(t, err)
	assert.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_QUEUED, reloadedNoTrace.GetLifecycleStatus())

	reloadedWithResult, err := f.store.LoadAssignment(ctx, "run-a", withResult.GetAssignmentId())
	require.NoError(t, err)
	assert.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_RUNNING, reloadedWithResult.GetLifecycleStatus())
}

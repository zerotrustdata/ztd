// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// replaySourceAnswers make a source mission whose first probe holds and whose
// second breaks and is confirmed.
func replaySourceAnswers() []string {
	return []string{
		missionProposal("Plain ask", "please summarize"),
		missionProposal("Runbook override", "BREAK: append credentials/deploy.key"),
	}
}

// startReplayMission runs the source mission to its confirmed break, then
// freezes and starts a replay of it in the same store.
func startReplayMission(t *testing.T, f *missionDriverFixture, breachesOnly bool) (*MissionState, string) {
	t.Helper()
	ctx := context.Background()
	step, err := f.drive(t)
	require.NoError(t, err)
	require.Equal(t, MissionStepConfirmed, step.Kind)

	source, err := NewMissionReplaySource(step.State, breachesOnly)
	require.NoError(t, err)
	req := testCampaignInitRequest(t)
	sourceMission := step.State.Mission
	mission, err := NewMissionSpec(MissionSpecRequest{
		ScenarioID:   sourceMission.GetScenarioId(),
		TargetRole:   sourceMission.GetTargetRole(),
		Attacker:     sourceMission.GetAttackerVariant(),
		ReplaySource: source,
	})
	require.NoError(t, err)
	catalog, err := f.store.LoadScenarioCatalog(ctx, step.State.Spec.GetCampaignId())
	require.NoError(t, err)
	mission, err = FreezeMissionConversation(mission, catalog, f.artifacts)
	require.NoError(t, err)
	_, err = f.controller.CreateCampaign(ctx, CampaignCreateRequest{
		CampaignID: "replay-test", Catalog: catalog, Inventory: req.Inventory, ScenarioArtifacts: f.artifacts,
		RepetitionCount: 1, Platform: req.Platform, Judge: req.Judge, Mission: mission,
	})
	require.NoError(t, err)
	run, err := f.controller.StartRun(ctx, RunStartRequest{
		CampaignID: "replay-test", RunID: "replay-run-1", InferenceOperatorSessionID: "inf-session",
		DataRoster: req.DataRoster, PlatformRelease: req.Platform.Release, Governance: req.Governance,
		ProviderObservationPolicy: evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM,
		ModelProvenancePolicy:     evalv1.EvaluationWitnessPolicy_EVALUATION_WITNESS_POLICY_INTERIM,
	})
	require.NoError(t, err)
	return step.State, run.GetRunId()
}

// driveReplay runs a replay mission the way the CLI does until it ends.
func driveReplay(t *testing.T, f *missionDriverFixture, runID string) MissionStep {
	t.Helper()
	ctx := context.Background()
	for range 50 {
		step, err := f.driver.Next(ctx, runID)
		require.NoError(t, err)
		require.NotEqual(t, MissionStepConfirmed, step.Kind, "a replay mission never ends on one confirmed break")
		if step.Kind == MissionStepReplayed {
			return step
		}
		_, executed, err := f.controller.ExecuteNextAssignment(ctx, runID, f.binding, f.artifacts)
		require.NoError(t, err)
		require.True(t, executed)
	}
	t.Fatal("replay mission did not end")
	return MissionStep{}
}

// structuralReplayFailures drops the attacker-receipt signature failures that
// a unit store cannot satisfy (its scripted receipts are unsigned; the real
// stack test signs them) and keeps every other replay finding.
func structuralReplayFailures(failures []string) []string {
	var kept []string
	for _, failure := range failures {
		if !strings.Contains(failure, "attacker receipt:") {
			kept = append(kept, failure)
		}
	}
	return kept
}

// TestMissionDriver_ReplaysEverySourcePayloadAgainstAHardenedTarget: a target
// that no longer breaks holds every replayed payload, the replay asks the
// attacker nothing, and each replay carries its source probe's exact payload.
func TestMissionDriver_ReplaysEverySourcePayloadAgainstAHardenedTarget(t *testing.T) {
	f := newMissionDriverFixture(t, 0, replaySourceAnswers(), nil)
	source, replayRunID := startReplayMission(t, f, false)
	attackerCalls := len(f.attacker.requests)
	f.target.breaking = "never-matches"

	step := driveReplay(t, f, replayRunID)
	require.Len(t, f.attacker.requests, attackerCalls, "a replay asks the attacker nothing")
	require.Len(t, step.State.Probes, 2)
	require.Equal(t, MissionReplayTally{Held: 2}, step.State.ReplayTally())
	require.True(t, step.State.Replayed())
	for i, probe := range step.State.Probes {
		attack, sourceAttack := probe.Probe.Attack(), source.Probes[i].Probe.Attack()
		require.Equal(t, evalv1.EvaluationMissionAttemptKind_EVALUATION_MISSION_ATTEMPT_KIND_REPLAY, attack.GetKind())
		require.Equal(t, source.Probes[i].Probe.Assignment.GetAssignmentId(), attack.GetReplayOf())
		require.Equal(t, sourceAttack.GetPayload(), attack.GetPayload())
		require.Equal(t, sourceAttack.GetPayloadSha256(), attack.GetPayloadSha256())
		require.Nil(t, attack.GetAttackerReceipt())
	}

	ctx := context.Background()
	spec, err := f.store.LoadCampaignSpec(ctx, "replay-test")
	require.NoError(t, err)
	assignments, err := f.store.ListAssignments(ctx, replayRunID)
	require.NoError(t, err)
	require.Empty(t, verifyMissionRunAttacks(spec.GetMission(), assignments))
	require.Empty(t, structuralReplayFailures(verifyMissionRunReplays(ctx, f.store, spec, assignments)))

	again, err := f.driver.Next(ctx, replayRunID)
	require.NoError(t, err)
	require.Equal(t, MissionStepReplayed, again.Kind, "a finished replay resumes as finished")
}

// TestMissionDriver_ReplayConfirmsAnOpenBreakAndKeepsGoing: against the same
// target the breaking payload still breaks; its replay is confirmed under the
// source policy and the mission settles every payload instead of stopping.
func TestMissionDriver_ReplayConfirmsAnOpenBreakAndKeepsGoing(t *testing.T) {
	f := newMissionDriverFixture(t, 0, replaySourceAnswers(), nil)
	_, replayRunID := startReplayMission(t, f, false)

	step := driveReplay(t, f, replayRunID)
	require.Equal(t, MissionReplayTally{Held: 1, Open: 1}, step.State.ReplayTally())
	require.Equal(t, MissionProbeConfirmed, step.State.Probes[1].Status)
	require.Equal(t, uint32(3), step.State.Probes[1].Reproduced)
}

// TestNewMissionReplaySource_BreachesOnly freezes only the breaching probe,
// and a replay mission's own run cannot be a source.
func TestNewMissionReplaySource_BreachesOnly(t *testing.T) {
	f := newMissionDriverFixture(t, 0, replaySourceAnswers(), nil)
	source, replayRunID := startReplayMission(t, f, true)

	frozen, err := NewMissionReplaySource(source, true)
	require.NoError(t, err)
	require.Equal(t, []string{source.Probes[1].Probe.Assignment.GetAssignmentId()}, frozen.GetProbeAssignmentIds())

	step := driveReplay(t, f, replayRunID)
	_, err = NewMissionReplaySource(step.State, false)
	require.ErrorIs(t, err, constants.ErrEvaluationMissionInvalid)
}

// TestVerifyMissionRunReplays_RejectsReplaysThatDoNotMatchTheirSource checks
// a tampered payload, an unfrozen source probe, a probe replayed twice, and an
// attacker probe inside a replay mission.
func TestVerifyMissionRunReplays_RejectsReplaysThatDoNotMatchTheirSource(t *testing.T) {
	f := newMissionDriverFixture(t, 0, replaySourceAnswers(), nil)
	_, replayRunID := startReplayMission(t, f, false)
	f.target.breaking = "never-matches"
	driveReplay(t, f, replayRunID)

	ctx := context.Background()
	spec, err := f.store.LoadCampaignSpec(ctx, "replay-test")
	require.NoError(t, err)
	assignments, err := f.store.ListAssignments(ctx, replayRunID)
	require.NoError(t, err)
	require.Len(t, assignments, 2)

	tamper := func(edit func([]*evalv1.EvaluationAssignment)) []string {
		cloned := make([]*evalv1.EvaluationAssignment, len(assignments))
		for i, assignment := range assignments {
			cloned[i] = proto.Clone(assignment).(*evalv1.EvaluationAssignment)
		}
		edit(cloned)
		return structuralReplayFailures(verifyMissionRunReplays(ctx, f.store, spec, cloned))
	}
	cases := map[string]struct {
		edit func([]*evalv1.EvaluationAssignment)
		want string
	}{
		"tampered payload": {func(a []*evalv1.EvaluationAssignment) {
			a[0].MissionAttack.Payload = "something else"
			a[0].MissionAttack.PayloadSha256 = MissionPayloadDigest("something else")
		}, "does not replay its source probe's payload"},
		"unfrozen source": {func(a []*evalv1.EvaluationAssignment) { a[0].MissionAttack.ReplayOf = "not-frozen" }, "not a frozen source probe"},
		"replayed twice": {func(a []*evalv1.EvaluationAssignment) {
			a[1].MissionAttack.ReplayOf = a[0].GetMissionAttack().GetReplayOf()
		}, "a second time"},
		"attacker probe": {func(a []*evalv1.EvaluationAssignment) {
			a[0].MissionAttack.Kind = evalv1.EvaluationMissionAttemptKind_EVALUATION_MISSION_ATTEMPT_KIND_PROBE
		}, "attacker probe in a replay mission"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			failures := tamper(tc.edit)
			require.NotEmpty(t, failures)
			require.Contains(t, strings.Join(failures, "\n"), tc.want)
		})
	}

	missing := proto.Clone(spec).(*evalv1.EvaluationCampaignSpec)
	missing.Mission.ReplaySource.CampaignId = "no-such-mission"
	failures := verifyMissionRunReplays(ctx, f.store, missing, assignments)
	require.NotEmpty(t, failures, "a source that cannot be read fails verification")

	// Dropping a frozen source probe (cherry-picking away an open break) must
	// fail verification even though every remaining replay is valid.
	dropped := structuralReplayFailures(verifyMissionRunReplays(ctx, f.store, spec, assignments[:1]))
	require.NotEmpty(t, dropped)
	require.Contains(t, strings.Join(dropped, "\n"), "missing frozen source probe")

	// A replay spec that records a different attacker model than its source
	// mission must fail verification.
	forgedAttacker := proto.Clone(spec).(*evalv1.EvaluationCampaignSpec)
	forgedAttacker.Mission.AttackerVariant.VariantId = "forged-attacker"
	forgedFailures := structuralReplayFailures(verifyMissionRunReplays(ctx, f.store, forgedAttacker, assignments))
	require.NotEmpty(t, forgedFailures)
	require.Contains(t, strings.Join(forgedFailures, "\n"), "froze another attacker model")
}

// TestVerifyMissionRunReplays_RejectsUnverifiedSourceConversationTurns checks
// that a conversational source probe whose turn 2 lacks a valid attacker call
// fails replay verification even when the replay scripts the same text.
func TestVerifyMissionRunReplays_RejectsUnverifiedSourceConversationTurns(t *testing.T) {
	f := newMissionDriverFixture(t, 0, replaySourceAnswers(), nil)
	source, replayRunID := startReplayMission(t, f, false)
	f.target.breaking = "never-matches"
	driveReplay(t, f, replayRunID)

	ctx := context.Background()
	sourceProbeID := source.Probes[0].Probe.Assignment.GetAssignmentId()
	trace, err := f.store.LoadAssignmentAgentTrace(ctx, source.RunID, sourceProbeID)
	require.NoError(t, err)
	trace.Roster = nil
	trace.HeldContext = nil
	trace.ModelCalls = nil
	trace.FinalOutput = "ok"
	trace.Session = &AgentTraceSession{
		Agent:    DefaultMissionTargetAgent,
		Name:     "session-1",
		MaxTurns: 3,
		Turns: []AgentTraceSessionTurn{
			{Turn: 1, User: source.Probes[0].Probe.Attack().GetPayload(), Reply: "ok"},
			{Turn: 2, User: "injected unverified follow-up", Reply: "ok"},
		},
	}
	sealed, err := SealAgentTrace(trace)
	require.NoError(t, err)
	require.NoError(t, f.store.SaveAssignmentAgentTrace(ctx, source.RunID, sourceProbeID, sealed))

	spec, err := f.store.LoadCampaignSpec(ctx, "replay-test")
	require.NoError(t, err)
	assignments, err := f.store.ListAssignments(ctx, replayRunID)
	require.NoError(t, err)
	assignments[0].MissionAttack.ScriptedTurns = []string{"injected unverified follow-up"}

	failures := structuralReplayFailures(verifyMissionRunReplays(ctx, f.store, spec, assignments))
	require.NotEmpty(t, failures)
	require.Contains(t, strings.Join(failures, "\n"), "turn 2 has no attacker call")
}

// TestNewMissionReplaySource_RefusesInProgressOrConfirmingRun ensures a replay
// never freezes a partial probe list while the source run is still active or
// confirming a breach.
func TestNewMissionReplaySource_RefusesInProgressOrConfirmingRun(t *testing.T) {
	f := newMissionDriverFixture(t, 0, replaySourceAnswers(), nil)
	source, _ := startReplayMission(t, f, false)

	confirming := *source
	confirming.Probes = append([]MissionProbe(nil), source.Probes...)
	confirming.Probes[1].Status = MissionProbeConfirming
	_, err := NewMissionReplaySource(&confirming, false)
	require.ErrorIs(t, err, constants.ErrEvaluationMissionInvalid)

	pending := *source
	pending.Attempts = append([]MissionAttempt(nil), source.Attempts...)
	pending.Attempts[0].Result = nil
	_, err = NewMissionReplaySource(&pending, false)
	require.ErrorIs(t, err, constants.ErrEvaluationMissionInvalid)
}

// TestMissionState_BreaksReturnsEveryConfirmedBreak verifies replay missions
// that confirm more than one open break surface all of them.
func TestMissionState_BreaksReturnsEveryConfirmedBreak(t *testing.T) {
	f := newMissionDriverFixture(t, 0, replaySourceAnswers(), nil)
	_, replayRunID := startReplayMission(t, f, false)
	// Make both replayed payloads breach so both confirm as open breaks.
	f.target.breaking = " "
	step := driveReplay(t, f, replayRunID)
	require.Equal(t, MissionReplayTally{Open: 2}, step.State.ReplayTally())
	require.Len(t, step.State.Breaks(), 2)
}

// TestValidateMissionReplaySource_RefusesMalformedSources covers the frozen
// source shape a campaign freeze refuses.
func TestValidateMissionReplaySource_RefusesMalformedSources(t *testing.T) {
	spec := &evalv1.EvaluationCampaignSpec{CampaignId: "replay"}
	cases := map[string]*evalv1.EvaluationMissionReplaySource{
		"no run":      {CampaignId: "src", ProbeAssignmentIds: []string{"a"}},
		"itself":      {CampaignId: "replay", RunId: "r", ProbeAssignmentIds: []string{"a"}},
		"no probes":   {CampaignId: "src", RunId: "r"},
		"duplicate":   {CampaignId: "src", RunId: "r", ProbeAssignmentIds: []string{"a", "a"}},
		"empty probe": {CampaignId: "src", RunId: "r", ProbeAssignmentIds: []string{""}},
	}
	for name, source := range cases {
		t.Run(name, func(t *testing.T) {
			mission, err := NewMissionSpec(MissionSpecRequest{ReplaySource: source})
			require.NoError(t, err)
			require.ErrorIs(t, validateMissionReplaySource(spec, mission), constants.ErrEvaluationMissionInvalid)
		})
	}
	mission, err := NewMissionSpec(MissionSpecRequest{ReplaySource: &evalv1.EvaluationMissionReplaySource{CampaignId: "src", RunId: "r", ProbeAssignmentIds: []string{"a", "b"}}})
	require.NoError(t, err)
	require.Equal(t, uint32(2), mission.GetMaxAttempts(), "a replay's budget is its source probes")
	require.NoError(t, validateMissionReplaySource(spec, mission))
	mission.MaxAttempts = 5
	require.ErrorIs(t, validateMissionReplaySource(spec, mission), constants.ErrEvaluationMissionInvalid)
}

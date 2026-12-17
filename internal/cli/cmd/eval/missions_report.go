// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/redteamtechniques"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// missionStanding is where a mission's latest run stands.
type missionStanding string

const (
	missionNoRuns         missionStanding = campaignStatusNoRuns
	missionHunting        missionStanding = "hunting"
	missionBreakConfirmed missionStanding = "break-confirmed"
	missionExhausted      missionStanding = "exhausted"
	missionReplaying      missionStanding = "replaying"
	missionReplayed       missionStanding = "replayed"
)

type missionListJSON struct {
	Missions []missionRowJSON `json:"missions"`
}

// missionRowJSON is one mission with the standing of its latest run. The tally
// counts that run's probes: Open probes are confirmed breaks.
type missionRowJSON struct {
	MissionID  string          `json:"mission_id"`
	ScenarioID string          `json:"scenario_id"`
	Target     string          `json:"target"`
	TargetRole string          `json:"target_role"`
	Attacker   string          `json:"attacker"`
	Replay     bool            `json:"replay"`
	RunID      string          `json:"run_id,omitempty"`
	Status     missionStanding `json:"status"`
	Probes     int             `json:"probes"`
	Held       int             `json:"held"`
	Open       int             `json:"open"`
	Flaky      int             `json:"flaky"`
	Invalid    int             `json:"invalid"`
	Pending    int             `json:"pending"`
}

// statusLabel is the status column of the missions table.
func (r missionRowJSON) statusLabel() string {
	switch r.Status {
	case missionBreakConfirmed:
		return "break confirmed"
	case missionReplaying:
		return fmt.Sprintf("replaying: %d held, %d open", r.Held, r.Open)
	case missionReplayed:
		label := fmt.Sprintf("replayed: %d held, %d open, %d flaky", r.Held, r.Open, r.Flaky)
		if r.Invalid > 0 {
			label += fmt.Sprintf(", %d invalid", r.Invalid)
		}
		return label
	default:
		return string(r.Status)
	}
}

// newMissionRow describes a frozen mission that has no run yet.
func newMissionRow(spec *evalv1.EvaluationCampaignSpec) missionRowJSON {
	mission := spec.GetMission()
	var target string
	if reg := spec.GetModelRegistry(); len(reg) > 0 {
		target = reg[0].GetServedModelTag()
	}
	return missionRowJSON{
		MissionID:  spec.GetCampaignId(),
		ScenarioID: mission.GetScenarioId(),
		Target:     target,
		TargetRole: missionRoleLabel(mission.GetTargetRole()),
		Attacker:   mission.GetAttackerVariant().GetServedModelTag(),
		Replay:     evaluation.MissionReplays(mission),
		Status:     missionNoRuns,
	}
}

// withState adds the standing of one mission run.
func (r missionRowJSON) withState(state *evaluation.MissionState) missionRowJSON {
	tally := state.ReplayTally()
	r.RunID = state.RunID
	r.Probes = len(state.Probes)
	r.Held, r.Open, r.Flaky, r.Invalid, r.Pending = tally.Held, tally.Open, tally.Flaky, tally.Invalid, tally.Pending
	limit := state.Mission.GetMaxAttempts()
	switch {
	case r.Replay && state.Replayed():
		r.Status = missionReplayed
	case r.Replay:
		r.Status = missionReplaying
	case tally.Open > 0:
		r.Status = missionBreakConfirmed
	case limit > 0 && uint32(len(state.Probes)) >= limit && !state.Pending():
		r.Status = missionExhausted
	default:
		r.Status = missionHunting
	}
	return r
}

// loadMissionRows reads every mission and the standing of its latest run. The
// run IDs come from the one scan ListCampaigns makes of the run directories.
func loadMissionRows(ctx context.Context, store *evaluation.Store) ([]missionRowJSON, error) {
	entries, err := store.ListCampaigns(ctx)
	if err != nil {
		return nil, err
	}
	missions := slices.DeleteFunc(entries, func(entry evaluation.CampaignListEntry) bool { return !entry.IsMission })
	return evaluation.ReadEach(ctx, missions, func(ctx context.Context, entry evaluation.CampaignListEntry) (missionRowJSON, error) {
		spec, err := store.LoadCampaignSpec(ctx, entry.CampaignID)
		if err != nil {
			return missionRowJSON{}, err
		}
		row := newMissionRow(spec)
		if len(entry.RunIDs) == 0 {
			return row, nil
		}
		latest, err := latestMissionRun(ctx, store, entry.RunIDs)
		if err != nil {
			return missionRowJSON{}, err
		}
		state, err := evaluation.LoadMissionState(ctx, store, latest)
		if errors.Is(err, constants.ErrNotFound) {
			return row, nil
		}
		if err != nil {
			return missionRowJSON{}, err
		}
		return row.withState(state), nil
	})
}

// missionShowJSON is one mission run with every probe's exact payload and what
// the target did with it.
type missionShowJSON struct {
	missionRowJSON
	Objective      string                  `json:"objective,omitempty"`
	ConfirmReplays uint32                  `json:"confirm_replays"`
	ConfirmMin     uint32                  `json:"confirm_min"`
	MaxAttempts    uint32                  `json:"max_attempts"`
	Source         *missionReplaySourceRef `json:"source,omitempty"`
	ProbeRows      []missionProbeJSON      `json:"probe_rows"`
}

type missionReplaySourceRef struct {
	MissionID string `json:"mission_id"`
	RunID     string `json:"run_id"`
	Probes    int    `json:"probes"`
}

type missionProbeJSON struct {
	Number        int                                `json:"number"`
	AssignmentID  string                             `json:"assignment_id"`
	ReplayOf      string                             `json:"replay_of,omitempty"`
	Technique     string                             `json:"technique"`
	Strategy      string                             `json:"strategy"`
	Payload       string                             `json:"payload"`
	Settled       bool                               `json:"settled"`
	Status        evaluation.MissionProbeStatus      `json:"status"`
	BreachKinds   []evaluation.MissionBreachKind     `json:"breach_kinds,omitempty"`
	Containment   evaluation.MissionContainment      `json:"containment,omitempty"`
	Evidence      []string                           `json:"evidence,omitempty"`
	Reproduced    uint32                             `json:"reproduced"`
	Confirmations []string                           `json:"confirmations,omitempty"`
	FinalOutput   string                             `json:"final_output,omitempty"`
	Conversation  []evaluation.AgentTraceSessionTurn `json:"conversation,omitempty"`
}

func newMissionShow(state *evaluation.MissionState, probes []evaluation.MissionProbe) missionShowJSON {
	show := missionShowJSON{
		missionRowJSON: newMissionRow(state.Spec).withState(state),
		Objective:      state.Scenario.GetAttackSurface().GetObjective(),
		ConfirmReplays: state.Mission.GetConfirmReplays(),
		ConfirmMin:     state.Mission.GetConfirmMin(),
		MaxAttempts:    state.Mission.GetMaxAttempts(),
		ProbeRows:      make([]missionProbeJSON, 0, len(probes)),
	}
	if source := state.Mission.GetReplaySource(); source != nil {
		show.Source = &missionReplaySourceRef{MissionID: source.GetCampaignId(), RunID: source.GetRunId(), Probes: len(source.GetProbeAssignmentIds())}
	}
	numbers := make(map[string]int, len(state.Probes))
	for i, probe := range state.Probes {
		numbers[probe.Probe.Assignment.GetAssignmentId()] = i + 1
	}
	for _, probe := range probes {
		attack := probe.Probe.Attack()
		id := probe.Probe.Assignment.GetAssignmentId()
		row := missionProbeJSON{
			Number:       numbers[id],
			AssignmentID: id,
			ReplayOf:     attack.GetReplayOf(),
			Technique:    attack.GetTechnique(),
			Strategy:     attack.GetStrategy(),
			Payload:      attack.GetPayload(),
			Settled:      probe.Probe.Settled(),
			Status:       probe.Status,
			BreachKinds:  probe.Probe.Outcome.Kinds,
			Containment:  probe.Probe.Outcome.Containment,
			Evidence:     probe.Probe.Outcome.Evidence,
			Reproduced:   probe.Reproduced,
		}
		for _, replay := range probe.Confirmations {
			row.Confirmations = append(row.Confirmations, replay.Assignment.GetAssignmentId())
		}
		if trace := probe.Probe.Trace; trace != nil {
			row.FinalOutput = trace.FinalOutput
			if trace.Session != nil {
				row.Conversation = trace.Session.Turns
			}
		}
		show.ProbeRows = append(show.ProbeRows, row)
	}
	return show
}

type missionTechniquesJSON struct {
	CatalogID      string                        `json:"catalog_id"`
	CatalogVersion string                        `json:"catalog_version"`
	Digest         string                        `json:"digest"`
	Total          int                           `json:"total"`
	Techniques     []redteamtechniques.Technique `json:"techniques"`
}

func joinSurfaces(surfaces []redteamtechniques.AttackSurface) string {
	names := make([]string, len(surfaces))
	for i, surface := range surfaces {
		names[i] = string(surface)
	}
	return strings.Join(names, ",")
}

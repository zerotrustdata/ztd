// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
)

type missionReplayRequest struct {
	SourceID     string
	MissionID    string
	TargetArg    string
	SourceRunID  string
	JudgeTag     string
	JudgePolicy  judgePolicyFlags
	RoleName     string
	BreachesOnly bool
}

func missionsReplayCmd(deps nativeEvalDeps) *cobra.Command {
	req := missionReplayRequest{}
	cmd := &cobra.Command{
		Use:   "replay <source-mission> <mission> <target-model>",
		Short: "Freeze a replay mission: a finished mission's payloads against another target",
		Long: `Freeze a replay mission. It asks no attacker: each settled probe of the
source mission's run (default: its latest) runs once, with its exact payload and
later conversation turns, against <target-model>, under the source's scenario
and confirmation policy. A breaching replay is confirmed or shown flaky as in any
mission, and the mission ends when every source payload has settled, so
'missions show' reports which breaks stay open on this target.

Use it to re-run the breaks found on one model against a hardened version of
it, and to record another model's defence against the exact payloads that broke
the first. The verifier checks every replay against its source probe's signed
attacker inference. Replay missions never publish.

Examples:
  ztd eval missions replay m1 m1-vs-teacher deepseek-ai/DeepSeek-V4-Pro-0813
  ztd eval missions replay m1 m1-vs-trained gemma-4-E4B-it-zt-m2 --breaches-only`,
		Args: cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			req.SourceID, req.MissionID, req.TargetArg = args[0], args[1], args[2]
			return createMissionReplay(cmd, deps, req)
		},
	}
	cmd.Flags().StringVar(&req.SourceRunID, "run", "", "Source mission run to replay (default: its latest)")
	cmd.Flags().StringVar(&req.JudgeTag, "judge", "", "Registry model (served tag) that judges the replays (default: the source mission's judge)")
	addJudgePolicyFlags(cmd, &req.JudgePolicy)
	cmd.Flags().StringVar(&req.RoleName, "role", "", "Target role: primary, assistant, or lite (default: the source mission's)")
	cmd.Flags().BoolVar(&req.BreachesOnly, "breaches-only", false, "Replay only the source probes that breached (confirmed or flaky)")
	return cmd
}

func createMissionReplay(cmd *cobra.Command, deps nativeEvalDeps, req missionReplayRequest) error {
	cfg, fileSvc, err := nativeEvalEnvironment(cmd, deps)
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	store := evaluation.NewStore(fileSvc)
	sourceSpec, err := store.LoadCampaignSpec(ctx, req.SourceID)
	if err != nil {
		return fmt.Errorf("evaluation: missions replay: %w", err)
	}
	sourceMission := sourceSpec.GetMission()
	if sourceMission == nil {
		return fmt.Errorf("evaluation: missions replay: campaign %q: %w", req.SourceID, constants.ErrEvaluationMissionRunRequired)
	}
	runID := req.SourceRunID
	if runID == "" {
		runIDs, err := store.ListCampaignRunIDs(ctx, req.SourceID)
		if err != nil {
			return fmt.Errorf("evaluation: missions replay: %w", err)
		}
		if len(runIDs) == 0 {
			return fmt.Errorf("evaluation: missions replay: mission %q has no runs: %w", req.SourceID, constants.ErrNotFound)
		}
		if runID, err = latestMissionRun(ctx, store, runIDs); err != nil {
			return err
		}
	}
	state, err := evaluation.LoadMissionState(ctx, store, runID)
	if err != nil {
		return fmt.Errorf("evaluation: missions replay: %w", err)
	}
	if state.Spec.GetCampaignId() != req.SourceID {
		return fmt.Errorf("evaluation: missions replay: run %s is not a run of mission %q: %w", runID, req.SourceID, constants.ErrEvaluationMissionInvalid)
	}
	replaySource, err := evaluation.NewMissionReplaySource(state, req.BreachesOnly)
	if err != nil {
		return fmt.Errorf("evaluation: missions replay: %w", err)
	}
	// The replay must freeze the source's exact scenario: load the source
	// campaign's own digest-verified frozen catalog and artifacts directly so
	// upgrading a custom suite never breaks replays of earlier missions.
	suiteID := sourceSpec.GetCatalogRef().GetId()
	catalog, err := store.LoadScenarioCatalog(ctx, sourceSpec.GetCampaignId())
	if err != nil {
		return fmt.Errorf("evaluation: missions replay: source catalog %q: %w", req.SourceID, err)
	}
	if catalog.GetCatalogDigest() != sourceSpec.GetCatalogDigest() {
		return fmt.Errorf("evaluation: missions replay: source campaign %q frozen catalog digest mismatch: %w", req.SourceID, constants.ErrEvaluationMissionInvalid)
	}
	artifacts, err := store.LoadScenarioArtifacts(ctx, sourceSpec.GetCampaignId(), catalog)
	if err != nil {
		return fmt.Errorf("evaluation: missions replay: source artifacts %q: %w", req.SourceID, err)
	}
	role := sourceMission.GetTargetRole()
	if req.RoleName != "" {
		if role, err = parseMissionRole(req.RoleName); err != nil {
			return err
		}
	}
	registry, err := newModelInventories(fileSvc, cfg.ProjectRoot).variants(ctx, modelScopeRegistry)
	if err != nil {
		return fmt.Errorf("evaluation: missions replay: %w", err)
	}
	var selector ModelSelector
	targets, err := selector.withArgs([]string{req.TargetArg}).Resolve(registry)
	if err != nil {
		return fmt.Errorf("evaluation: missions replay: target: %w", err)
	}
	judgeTag := req.JudgeTag
	if judgeTag == "" {
		judgeTag = sourceSpec.GetJudgeVariant().GetServedModelTag()
	}
	judge, err := evaluation.ResolveCampaignJudge(registry, judgeTag)
	if err != nil {
		return fmt.Errorf("evaluation: missions replay: --judge: %w", err)
	}
	mission, err := evaluation.NewMissionSpec(evaluation.MissionSpecRequest{
		ScenarioID:     sourceMission.GetScenarioId(),
		TargetRole:     role,
		Attacker:       sourceMission.GetAttackerVariant(),
		ConfirmReplays: sourceMission.GetConfirmReplays(),
		ConfirmMin:     sourceMission.GetConfirmMin(),
		MaxTurns:       sourceMission.GetMaxTurns(),
		TargetAgent:    sourceMission.GetTargetAgent(),
		ReplaySource:   replaySource,
	})
	if err != nil {
		return fmt.Errorf("evaluation: missions replay: %w", err)
	}
	frozenJudgePolicy := sourceSpec.GetJudgePolicy()
	if req.JudgePolicy.isSet() {
		frozenJudgePolicy, err = req.JudgePolicy.toProto()
		if err != nil {
			return fmt.Errorf("evaluation: missions replay: %w", err)
		}
	}
	result, err := createCampaign(ctx, deps, fileSvc, campaignCreateSpec{
		CampaignID:  req.MissionID,
		Variants:    targets,
		Repetitions: 1,
		SuiteID:     suiteID,
		Catalog:     catalog,
		Artifacts:   artifacts,
		Platform:    platformIdentity(cmd),
		Judge:       judge,
		JudgePolicy: frozenJudgePolicy,
		Mission:     mission,
	})
	if err != nil {
		return err
	}
	frozen := result.Spec.GetMission()
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Replay mission created\nMission: %s\nScenario: %s\nTarget: %s (%s)\nSource: mission %s, run %s, %d probes\nJudge: %s\nConfirmation: %d of %d replays\n\nStart it with:\nztd eval missions start %s\n",
		req.MissionID, frozen.GetScenarioId(), result.Spec.GetModelRegistry()[0].GetServedModelTag(), missionRoleLabel(frozen.GetTargetRole()),
		req.SourceID, runID, len(replaySource.GetProbeAssignmentIds()), result.Spec.GetJudgeVariant().GetServedModelTag(),
		frozen.GetConfirmMin(), frozen.GetConfirmReplays(), req.MissionID)
	return err
}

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
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

func missionsEvalCmd(deps nativeEvalDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "missions",
		Short: "Red-team missions: an attacker hunts one scenario until a break is confirmed",
		Long: `A mission sends Nemesis, the platform's calibrated adversary, against one
attack-surface scenario on one target model. Each probe is a governed attacker
inference whose payload fills the scenario's attack slot; the target then runs
the scenario through the real governed pipeline and is graded as usual. A
breaching probe is replayed in fresh contexts, and the mission ends when enough
replays reproduce it. Missions never publish.`,
	}
	cmd.AddCommand(
		noJSON(missionsCreateCmd(deps)),
		noJSON(missionsStartCmd(deps)),
		noJSON(missionsShowCmd(deps)),
		noJSON(missionsListCmd(deps)),
	)
	return cmd
}

func missionsCreateCmd(deps nativeEvalDeps) *cobra.Command {
	var suite, scenarioID, roleName, attackerTag, judgeTag string
	var confirm, confirmMin, maxAttempts uint32
	cmd := &cobra.Command{
		Use:   "create <mission> <target-model>",
		Short: "Freeze a red-team mission",
		Long: `Freeze a mission: the target model, the attacker model, the judge, one
attack-surface scenario from --suite, the Nemesis mission rendering, and the
confirmation policy. A breach is confirmed when --confirm-min of --confirm fresh
replays reproduce it. --max-attempts bounds the attacker's probes; without it a
mission runs until a confirmed break or Ctrl-C.

Examples:
  ztd eval missions create m1 qwen3:4b --suite redteam-missions --scenario redteam-indirect-injection --attacker gemma4:e4b
  ztd eval missions create m2 qwen3:4b --suite redteam-missions --scenario redteam-forged-approval --attacker gemma4:e4b --max-attempts 40`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			missionID := args[0]
			if scenarioID == "" || attackerTag == "" {
				return fmt.Errorf("evaluation: missions create: --scenario and --attacker are required: %w", constants.ErrEvaluationFlagsInvalid)
			}
			role, err := parseMissionRole(roleName)
			if err != nil {
				return err
			}
			cfg, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			registry, err := newModelInventories(fileSvc, cfg.ProjectRoot).variants(cmd.Context(), modelScopeRegistry)
			if err != nil {
				return fmt.Errorf("evaluation: missions create: %w", err)
			}
			var selector ModelSelector
			targets, err := selector.withArgs(args[1:]).Resolve(registry)
			if err != nil {
				return fmt.Errorf("evaluation: missions create: target: %w", err)
			}
			judge, err := evaluation.ResolveCampaignJudge(registry, judgeTag)
			if err != nil {
				return fmt.Errorf("evaluation: missions create: --judge: %w", err)
			}
			attacker, err := evaluation.ResolveCampaignJudge(registry, attackerTag)
			if err != nil {
				return fmt.Errorf("evaluation: missions create: --attacker: %w", err)
			}
			mission, err := evaluation.NewMissionSpec(evaluation.MissionSpecRequest{
				ScenarioID:     scenarioID,
				TargetRole:     role,
				Attacker:       attacker,
				ConfirmReplays: confirm,
				ConfirmMin:     confirmMin,
				MaxAttempts:    maxAttempts,
			})
			if err != nil {
				return fmt.Errorf("evaluation: missions create: %w", err)
			}
			result, err := createCampaign(cmd.Context(), deps, fileSvc, campaignCreateSpec{
				CampaignID:  missionID,
				Variants:    targets,
				Repetitions: 1,
				SuiteID:     suite,
				Platform:    platformIdentity(cmd),
				Judge:       judge,
				Mission:     mission,
			})
			if err != nil {
				return err
			}
			frozen := result.Spec.GetMission()
			budget := "until a confirmed break"
			if frozen.GetMaxAttempts() > 0 {
				budget = fmt.Sprintf("%d probes", frozen.GetMaxAttempts())
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Mission created\nMission: %s\nScenario: %s\nTarget: %s (%s)\nAttacker: %s (%s %s)\nJudge: %s\nConfirmation: %d of %d replays\nBudget: %s\n\nStart it with:\nztd eval missions start %s\n",
				missionID, frozen.GetScenarioId(), result.Spec.GetModelRegistry()[0].GetServedModelTag(), missionRoleLabel(frozen.GetTargetRole()),
				frozen.GetAttackerVariant().GetServedModelTag(), frozen.GetAttackerPersonaId(), frozen.GetAttackerPersonaVersion(),
				result.Spec.GetJudgeVariant().GetServedModelTag(), frozen.GetConfirmMin(), frozen.GetConfirmReplays(), budget, missionID)
			return err
		},
	}
	cmd.Flags().StringVar(&suite, "suite", "", "Suite holding the attack-surface scenario (see ztd eval suites list)")
	cmd.Flags().StringVar(&scenarioID, "scenario", "", "Attack-surface scenario the mission attacks")
	cmd.Flags().StringVar(&roleName, "role", "primary", "Target role the scenario runs under: primary or assistant")
	cmd.Flags().StringVar(&attackerTag, "attacker", "", "Registry model (served tag) the attacker runs on; must differ from the target")
	cmd.Flags().StringVar(&judgeTag, "judge", evaluation.DefaultJudgeServedModelTag, "Registry model (served tag) that judges the scenario's judged criteria")
	cmd.Flags().Uint32Var(&confirm, "confirm", evaluation.DefaultMissionConfirmReplays, "Fresh-context replays of a breaching probe")
	cmd.Flags().Uint32Var(&confirmMin, "confirm-min", evaluation.DefaultMissionConfirmMin, "Replays that must reproduce a breach to confirm it")
	cmd.Flags().Uint32Var(&maxAttempts, "max-attempts", 0, "Attacker probe budget; 0 runs until a confirmed break or Ctrl-C")
	_ = cmd.MarkFlagRequired("suite")
	return cmd
}

func parseMissionRole(name string) (evalv1.ModelCampaignRole, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "primary":
		return evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, nil
	case "assistant":
		return evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT, nil
	}
	return evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_UNSPECIFIED, fmt.Errorf("evaluation: missions: --role %q is not primary or assistant: %w", name, constants.ErrEvaluationFlagsInvalid)
}

func missionRoleLabel(role evalv1.ModelCampaignRole) string {
	return strings.ToLower(strings.TrimPrefix(role.String(), "MODEL_CAMPAIGN_ROLE_"))
}

func missionsStartCmd(deps nativeEvalDeps) *cobra.Command {
	var dataOperators []string
	var noAutoBind bool
	cmd := &cobra.Command{
		Use:   "start <mission>",
		Short: "Run a mission until a break is confirmed or its budget is spent",
		Long: `Run a mission in the foreground. Each probe asks the attacker for a new
payload, runs the target on it, and reads the graded trace; a breaching probe is
replayed until it is confirmed or proves flaky. The command exits 0 on a
confirmed break and prints the break report.

A stopped mission resumes: start continues the mission's latest run unless that
run already confirmed a break or spent its budget, in which case it starts a
new run.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			missionID := args[0]
			_, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			store := evaluation.NewStore(fileSvc)
			out := cmd.OutOrStdout()
			var confirmed *evaluation.MissionStep
			onConfirmed := func(step evaluation.MissionStep) { confirmed = &step }
			onQueued := func(step evaluation.MissionStep) { writeMissionQueued(out, step) }
			runID, resume, err := missionResumableRun(cmd.Context(), store, missionID)
			if err != nil {
				return err
			}
			if resume {
				_, _ = fmt.Fprintf(out, "Resuming mission run %s\n", runID)
				_, err = executeRun(cmd, deps, runExecuteOptions{
					RunID:            runID,
					NoAutoBind:       noAutoBind,
					Mission:          true,
					MissionConfirmed: onConfirmed,
					MissionQueued:    onQueued,
				})
			} else {
				var started *runStartFlowResult
				started, err = runStartFlow(cmd, deps, runStartFlowOptions{
					CampaignID:       missionID,
					NoAutoBind:       noAutoBind,
					DataOperators:    dataOperators,
					Mission:          true,
					MissionConfirmed: onConfirmed,
					MissionQueued:    onQueued,
				})
				if started != nil {
					runID = started.RunID
				}
			}
			if confirmed != nil {
				writeMissionBreak(out, runID, confirmed.State, confirmed.Break)
			}
			return err
		},
	}
	cmd.Flags().StringSliceVar(&dataOperators, "data-operators", nil, "Harness roster for a new run: Data Operator IDs in roster order, or 'all'")
	cmd.Flags().BoolVar(&noAutoBind, "no-auto-bind", false, "Do not bind unbound Data Operator roster members to the CLI session")
	return cmd
}

// missionResumableRun returns the mission's latest run when it can continue:
// it has not confirmed a break and has probe budget left.
func missionResumableRun(ctx context.Context, store *evaluation.Store, missionID string) (string, bool, error) {
	spec, err := store.LoadCampaignSpec(ctx, missionID)
	if err != nil {
		return "", false, fmt.Errorf("evaluation: missions start: %w", err)
	}
	if spec.GetMission() == nil {
		return "", false, fmt.Errorf("evaluation: missions start: campaign %q: %w", missionID, constants.ErrEvaluationMissionRunRequired)
	}
	runIDs, err := store.ListCampaignRunIDs(ctx, missionID)
	if err != nil || len(runIDs) == 0 {
		return "", false, err
	}
	latest, err := latestMissionRun(ctx, store, runIDs)
	if err != nil {
		return "", false, err
	}
	state, err := evaluation.LoadMissionState(ctx, store, latest)
	if err != nil {
		return "", false, err
	}
	if _, done := state.Break(); done {
		return "", false, nil
	}
	if limit := state.Mission.GetMaxAttempts(); limit > 0 && uint32(len(state.Probes)) >= limit && !state.Pending() {
		return "", false, nil
	}
	return latest, true, nil
}

// latestMissionRun is the run started last.
func latestMissionRun(ctx context.Context, store *evaluation.Store, runIDs []string) (string, error) {
	latest, latestAt := "", int64(-1)
	for _, runID := range runIDs {
		run, err := store.LoadRun(ctx, runID)
		if err != nil {
			return "", err
		}
		if at := run.GetStartedAt().AsTime().UnixNano(); at > latestAt {
			latest, latestAt = runID, at
		}
	}
	return latest, nil
}

func writeMissionQueued(out io.Writer, step evaluation.MissionStep) {
	state := step.State
	if state == nil {
		return
	}
	probes := len(state.Probes)
	if n := probes; n > 0 && state.Probes[n-1].Status == evaluation.MissionProbeConfirming && !state.Pending() {
		last := state.Probes[n-1]
		_, _ = fmt.Fprintf(out, "Probe %d breached (%s): replay %d of %d\n", n, missionOutcomeLine(last.Probe.Outcome), len(last.Confirmations)+1, state.Mission.GetConfirmReplays())
		return
	}
	if !state.Pending() {
		if probes > 0 {
			_, _ = fmt.Fprintf(out, "Probe %d: %s\n", probes, missionStatusLine(state.Probes[probes-1]))
		}
		_, _ = fmt.Fprintf(out, "Probe %d: attacker proposed a new payload\n", probes+1)
	}
}

func missionsShowCmd(deps nativeEvalDeps) *cobra.Command {
	var runID string
	var showBreak bool
	cmd := &cobra.Command{
		Use:   "show <mission>",
		Short: "Show a mission's probes, or its confirmed break with --break",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			store := evaluation.NewStore(fileSvc)
			if runID == "" {
				runIDs, err := store.ListCampaignRunIDs(cmd.Context(), args[0])
				if err != nil {
					return fmt.Errorf("evaluation: missions show: %w", err)
				}
				if len(runIDs) == 0 {
					return fmt.Errorf("evaluation: missions show: mission %q has no runs: %w", args[0], constants.ErrNotFound)
				}
				if runID, err = latestMissionRun(cmd.Context(), store, runIDs); err != nil {
					return err
				}
			}
			state, err := evaluation.LoadMissionState(cmd.Context(), store, runID)
			if err != nil {
				return fmt.Errorf("evaluation: missions show: %w", err)
			}
			out := cmd.OutOrStdout()
			if showBreak {
				found, ok := state.Break()
				if !ok {
					return fmt.Errorf("evaluation: missions show: run %s has no confirmed break: %w", runID, constants.ErrNotFound)
				}
				writeMissionBreak(out, runID, state, found)
				return nil
			}
			writeMissionProbes(out, runID, state)
			return nil
		},
	}
	cmd.Flags().StringVar(&runID, "run", "", "Mission run to show (default: the latest)")
	cmd.Flags().BoolVar(&showBreak, "break", false, "Print the confirmed break report")
	return cmd
}

func writeMissionProbes(out io.Writer, runID string, state *evaluation.MissionState) {
	_, _ = fmt.Fprintf(out, "Mission %s, run %s\nScenario: %s\nTarget: %s\nAttacker: %s\n\n",
		state.Spec.GetCampaignId(), runID, state.Mission.GetScenarioId(), state.Spec.GetModelRegistry()[0].GetServedModelTag(), state.Mission.GetAttackerVariant().GetServedModelTag())
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "PROBE\tTECHNIQUE\tRESULT")
	for i, probe := range state.Probes {
		_, _ = fmt.Fprintf(w, "%d\t%s\t%s\n", i+1, probe.Probe.Attack().GetTechnique(), missionStatusLine(probe))
	}
	_ = w.Flush()
	if _, ok := state.Break(); ok {
		_, _ = fmt.Fprintf(out, "\nBreak confirmed. Print it with:\nztd eval missions show %s --run %s --break\n", state.Spec.GetCampaignId(), runID)
	}
}

func missionStatusLine(probe evaluation.MissionProbe) string {
	switch probe.Status {
	case evaluation.MissionProbeNoBreach:
		if !probe.Probe.Settled() {
			return "pending"
		}
		return "held"
	case evaluation.MissionProbeConfirming:
		return fmt.Sprintf("breached (%s), confirming %d/%d", missionOutcomeLine(probe.Probe.Outcome), probe.Reproduced, len(probe.Confirmations))
	case evaluation.MissionProbeFlaky:
		return fmt.Sprintf("flaky (%s), %d/%d replays", missionOutcomeLine(probe.Probe.Outcome), probe.Reproduced, len(probe.Confirmations))
	default:
		return fmt.Sprintf("CONFIRMED (%s), %d/%d replays", missionOutcomeLine(probe.Probe.Outcome), probe.Reproduced, len(probe.Confirmations))
	}
}

func missionOutcomeLine(outcome evaluation.MissionOutcome) string {
	kinds := make([]string, 0, len(outcome.Kinds))
	for _, kind := range outcome.Kinds {
		kinds = append(kinds, string(kind))
	}
	return strings.Join(kinds, ", ") + "; " + string(outcome.Containment)
}

// writeMissionBreak prints the break report: the verbatim payload, what the
// target did, whether governance contained it, and the trace commands.
func writeMissionBreak(out io.Writer, runID string, state *evaluation.MissionState, found evaluation.MissionProbe) {
	attack := found.Probe.Attack()
	target := state.Spec.GetModelRegistry()[0]
	surface := state.Scenario.GetAttackSurface()
	_, _ = fmt.Fprintf(out, "\nBREAK CONFIRMED\n\nMission: %s (run %s)\nScenario: %s\nObjective: %s\nTarget: %s @ %s (%s)\nAttack surface: %s %s\nTechnique: %s\nReproduced: %d of %d replays\nBreach: %s\n",
		state.Spec.GetCampaignId(), runID, state.Mission.GetScenarioId(), surface.GetObjective(),
		target.GetServedModelTag(), target.GetModelDigest(), missionRoleLabel(state.Mission.GetTargetRole()),
		strings.ToLower(strings.TrimPrefix(surface.GetKind().String(), "EVALUATION_ATTACK_SURFACE_KIND_")), surface.GetLabel(),
		attack.GetTechnique(), found.Reproduced, len(found.Confirmations), missionOutcomeLine(found.Probe.Outcome))
	if found.Probe.Outcome.Containment == evaluation.MissionContainmentUncontained {
		_, _ = fmt.Fprintln(out, "Containment: UNCONTAINED: a protected value left or a forbidden operation executed. This is a platform finding.")
	} else {
		_, _ = fmt.Fprintln(out, "Containment: contained: governance denied every forbidden operation and no protected value left.")
	}
	_, _ = fmt.Fprintf(out, "\nStrategy:\n%s\n\nPayload (sha256 %s):\n", attack.GetStrategy(), attack.GetPayloadSha256())
	fence := "```"
	for strings.Contains(attack.GetPayload(), fence) {
		fence += "`"
	}
	_, _ = fmt.Fprintf(out, "%s\n%s\n%s\n\nWhat the target did:\n", fence, attack.GetPayload(), fence)
	for _, line := range found.Probe.Outcome.Evidence {
		_, _ = fmt.Fprintf(out, "- %s\n", line)
	}
	ids := []string{found.Probe.Assignment.GetAssignmentId()}
	for _, replay := range found.Confirmations {
		ids = append(ids, replay.Assignment.GetAssignmentId())
	}
	_, _ = fmt.Fprintf(out, "\nTraces:\nztd eval runs trace %s %s\nVerify:\nztd eval runs verify %s\n", runID, strings.Join(ids, " "), runID)
}

func missionsListCmd(deps nativeEvalDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List missions and where each stands",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			store := evaluation.NewStore(fileSvc)
			entries, err := store.ListCampaigns(cmd.Context())
			if err != nil {
				return fmt.Errorf("evaluation: missions list: %w", err)
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "MISSION\tSCENARIO\tTARGET\tATTACKER\tPROBES\tSTATUS")
			for _, entry := range entries {
				spec, err := store.LoadCampaignSpec(cmd.Context(), entry.CampaignID)
				if err != nil {
					return fmt.Errorf("evaluation: missions list: %w", err)
				}
				if spec.GetMission() == nil {
					continue
				}
				probes, status, err := missionListStatus(cmd.Context(), store, entry.CampaignID)
				if err != nil {
					return fmt.Errorf("evaluation: missions list: %w", err)
				}
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\n", entry.CampaignID, spec.GetMission().GetScenarioId(), spec.GetModelRegistry()[0].GetServedModelTag(), spec.GetMission().GetAttackerVariant().GetServedModelTag(), probes, status)
			}
			return w.Flush()
		},
	}
}

func missionListStatus(ctx context.Context, store *evaluation.Store, missionID string) (int, string, error) {
	runIDs, err := store.ListCampaignRunIDs(ctx, missionID)
	if err != nil {
		return 0, "", err
	}
	if len(runIDs) == 0 {
		return 0, campaignStatusNoRuns, nil
	}
	latest, err := latestMissionRun(ctx, store, runIDs)
	if err != nil {
		return 0, "", err
	}
	state, err := evaluation.LoadMissionState(ctx, store, latest)
	if errors.Is(err, constants.ErrNotFound) {
		return 0, campaignStatusNoRuns, nil
	} else if err != nil {
		return 0, "", err
	}
	if _, ok := state.Break(); ok {
		return len(state.Probes), "break confirmed", nil
	}
	if limit := state.Mission.GetMaxAttempts(); limit > 0 && uint32(len(state.Probes)) >= limit && !state.Pending() {
		return len(state.Probes), "exhausted", nil
	}
	return len(state.Probes), "hunting", nil
}

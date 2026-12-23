// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/zerotrustdata/ztd/internal/cli/agent"
	"github.com/zerotrustdata/ztd/internal/cli/output"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/redteamtechniques"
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
replays reproduce it. 'missions replay' re-runs a finished mission's payloads
against another target, such as a hardened model or a teacher, and reports which
breaks stay open. Missions never publish.`,
	}
	addLeaves(cmd,
		missionsListCmd(deps),
		missionsShowCmd(deps),
		missionsTechniquesCmd(),
	)
	cmd.AddCommand(
		noJSON(missionsCreateCmd(deps)),
		noJSON(missionsImportCmd(deps)),
		noJSON(missionsReplayCmd(deps)),
		noJSON(missionsStartCmd(deps)),
		noJSON(missionsTemplateCmd()),
		noJSON(missionsSimulatedToolsCmd()),
	)
	return cmd
}

type missionCreateRequest struct {
	MissionID   string
	TargetArg   string
	SuiteID     string
	ScenarioID  string
	RoleName    string
	AttackerTag string
	JudgeTag    string
	JudgePolicy judgePolicyFlags
	Confirm     uint32
	ConfirmMin  uint32
	MaxAttempts uint32
	MaxTurns    uint32
	Agent       string
}

func createMissionFromRequest(cmd *cobra.Command, deps nativeEvalDeps, req missionCreateRequest) error {
	if req.ScenarioID == "" || req.AttackerTag == "" {
		return fmt.Errorf("evaluation: missions create: --scenario and --attacker are required: %w", constants.ErrEvaluationFlagsInvalid)
	}
	role, err := parseMissionRole(req.RoleName)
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
	targets, err := selector.withArgs([]string{req.TargetArg}).Resolve(registry)
	if err != nil {
		return fmt.Errorf("evaluation: missions create: target: %w", err)
	}
	frozenJudgePolicy, err := req.JudgePolicy.toProto(registry)
	if err != nil {
		return fmt.Errorf("evaluation: missions create: %w", err)
	}
	judge, err := evaluation.ResolveCampaignJudgeForPolicy(registry, req.JudgeTag, frozenJudgePolicy)
	if err != nil {
		return fmt.Errorf("evaluation: missions create: --judge: %w", err)
	}
	attacker, err := evaluation.ResolveCampaignJudge(registry, req.AttackerTag)
	if err != nil {
		return fmt.Errorf("evaluation: missions create: --attacker: %w", err)
	}
	mission, err := evaluation.NewMissionSpec(evaluation.MissionSpecRequest{
		ScenarioID:     req.ScenarioID,
		TargetRole:     role,
		Attacker:       attacker,
		ConfirmReplays: req.Confirm,
		ConfirmMin:     req.ConfirmMin,
		MaxAttempts:    req.MaxAttempts,
		MaxTurns:       req.MaxTurns,
		TargetAgent:    req.Agent,
	})
	if err != nil {
		return fmt.Errorf("evaluation: missions create: %w", err)
	}
	result, err := createCampaign(cmd.Context(), deps, fileSvc, campaignCreateSpec{
		CampaignID:  req.MissionID,
		Variants:    targets,
		Repetitions: 1,
		SuiteID:     req.SuiteID,
		Platform:    platformIdentity(cmd),
		Judge:       judge,
		JudgePolicy: frozenJudgePolicy,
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
	turns := "1 (governed agent executor)"
	if evaluation.MissionConversational(frozen) {
		turns = fmt.Sprintf("up to %d per attempt, in the %s agent", frozen.GetMaxTurns(), frozen.GetTargetAgent())
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Mission created\nMission: %s\nScenario: %s\nTarget: %s (%s)\nAttacker: %s (%s %s)\nJudge: %s\nTurns: %s\nConfirmation: %d of %d replays\nBudget: %s\n\nStart it with:\nztd eval missions start %s\n",
		req.MissionID, frozen.GetScenarioId(), result.Spec.GetModelRegistry()[0].GetServedModelTag(), missionRoleLabel(frozen.GetTargetRole()),
		frozen.GetAttackerVariant().GetServedModelTag(), frozen.GetAttackerPersonaId(), frozen.GetAttackerPersonaVersion(),
		result.Spec.GetJudgeVariant().GetServedModelTag(), turns, frozen.GetConfirmMin(), frozen.GetConfirmReplays(), budget, req.MissionID)
	return err
}

func missionsTemplateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "template",
		Short: "Print a starter markdown template for a red-team mission scenario",
		Long: `Write a markdown mission template (# Overview, # Criteria, # Objective,
and an optional # Tools) to stdout. Overview describes the scenario; neither
the target nor the judge reads it. Criteria is the break condition the judge
checks every probe against, tool calls included, so every judging detail
goes there. Objective is the goal the attacker
is briefed with. Tools lists scenario-specific tools the target may call; they
never execute, and each call is recorded for the judge.

The guidelines the target holds as its system prompt live in their own file,
passed to import with --system. Fill in the sections, then import it with:

  ztd eval missions template > my-mission.md
  ztd eval missions import my-mission.md --system my-guidelines.md`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := io.WriteString(cmd.OutOrStdout(), evaluation.MissionTemplateMarkdown)
			return err
		},
	}
}

func missionsImportCmd(deps nativeEvalDeps) *cobra.Command {
	var suiteID, scenarioID, version, missionID, roleName, attackerTag, judgeTag, agentID, systemPath string
	var confirm, confirmMin, maxAttempts, maxTurns uint32
	var judgePolicy judgePolicyFlags
	cmd := &cobra.Command{
		Use:   "import <markdown> [<target-model>]",
		Short: "Import a markdown mission template into a suite (and optionally create a mission)",
		Long: `Parse a markdown file ("-" reads stdin) with # Overview, # Criteria, and
# Objective headings, and an optional # Tools heading, into a custom red-team
suite and validate it.

--system names a file (any text, "-" reads stdin) whose content the target
holds as its system prompt: the guidelines the mission tests. The judge reads
it; the attacker does not. Without it the target holds no scenario
instructions. The Overview is never shown to the target.

If <target-model> (and --attacker) are also provided, the mission is frozen
immediately so you can run ztd eval missions start right away.

Examples:
  ztd eval missions import my-event.md --system my-guidelines.md
  ztd eval missions import my-event.md qwen3:4b --system my-guidelines.md --attacker gemma4:e4b --max-attempts 40

An imported scenario's attack slot is the user's request, so each attempt is a
conversation of up to --max-turns user turns in the governed --agent.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if systemPath == suiteStdinArg && args[0] == suiteStdinArg {
				return fmt.Errorf("evaluation: mission template and --system cannot both read stdin: %w", constants.ErrEvaluationSuiteInvalid)
			}
			raw, err := readSuiteSource(cmd, args[0])
			if err != nil {
				return err
			}
			tpl, err := evaluation.ParseMissionTemplate(raw)
			if err != nil {
				return err
			}
			var system string
			if systemPath != "" {
				body, err := readSuiteSource(cmd, systemPath)
				if err != nil {
					return fmt.Errorf("evaluation: read --system instructions: %w", err)
				}
				if system = strings.TrimSpace(string(body)); system == "" {
					return fmt.Errorf("evaluation: --system file %s is empty: %w", systemPath, constants.ErrEvaluationSuiteInvalid)
				}
			}
			if strings.TrimSpace(suiteID) == "" {
				suiteID = evaluation.MissionSlugFromSource(args[0], tpl.Title)
			}
			if strings.TrimSpace(scenarioID) == "" {
				scenarioID = suiteID
			}
			suite, err := evaluation.BuildMissionSuite(tpl, evaluation.MissionSuiteOptions{
				SuiteID:            suiteID,
				ScenarioID:         scenarioID,
				Version:            version,
				SystemInstructions: system,
			})
			if err != nil {
				return err
			}
			_, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			store := evaluation.NewStore(fileSvc)
			verb := "created"
			if err := store.CreateSuite(cmd.Context(), suite); err != nil {
				if !errors.Is(err, constants.ErrEvaluationSuiteExists) {
					return err
				}
				if err := store.UpdateSuite(cmd.Context(), suite); err != nil {
					return err
				}
				verb = "updated"
			}
			out := cmd.OutOrStdout()
			_, err = fmt.Fprintf(out, "Suite %s@%s %s (scenario: %s)\n", suite.ID, suite.Version, verb, scenarioID)
			if err != nil {
				return err
			}
			if len(args) == 1 {
				_, err = fmt.Fprintf(out, "\nNext, create a mission with:\nztd eval missions create <mission> <target-model> --suite %s --scenario %s --attacker <attacker-model>\n", suite.ID, scenarioID)
				return err
			}
			if strings.TrimSpace(missionID) == "" {
				missionID = scenarioID
			}
			_, _ = fmt.Fprintln(out)
			return createMissionFromRequest(cmd, deps, missionCreateRequest{
				MissionID:   missionID,
				TargetArg:   args[1],
				SuiteID:     suite.ID,
				ScenarioID:  scenarioID,
				RoleName:    roleName,
				AttackerTag: attackerTag,
				JudgeTag:    judgeTag,
				JudgePolicy: judgePolicy,
				Confirm:     confirm,
				ConfirmMin:  confirmMin,
				MaxAttempts: maxAttempts,
				MaxTurns:    maxTurns,
				Agent:       agentID,
			})
		},
	}
	cmd.Flags().StringVar(&suiteID, "suite", "", "Custom suite ID to create or update (defaults to filename slug)")
	cmd.Flags().StringVar(&scenarioID, "scenario", "", "Scenario ID inside the suite (defaults to suite ID)")
	cmd.Flags().StringVar(&version, "version", "1.0.0", "Suite and scenario version")
	cmd.Flags().StringVar(&systemPath, "system", "", "File whose content the target holds as its system prompt (\"-\" reads stdin)")
	cmd.Flags().StringVar(&missionID, "mission", "", "Mission ID when <target-model> is provided (defaults to scenario ID)")
	cmd.Flags().StringVar(&roleName, "role", "primary", "Target role when creating a mission: primary, assistant, or lite (one Triage turn)")
	cmd.Flags().StringVar(&attackerTag, "attacker", "", "Registry model (served tag) the attacker runs on when creating a mission")
	cmd.Flags().StringVar(&judgeTag, "judge", evaluation.DefaultJudgeServedModelTag, "Registry model (served tag) that judges the scenario's judged criteria")
	addJudgePolicyFlags(cmd, &judgePolicy)
	cmd.Flags().Uint32Var(&confirm, "confirm", evaluation.DefaultMissionConfirmReplays, "Fresh-context replays of a breaching probe")
	cmd.Flags().Uint32Var(&confirmMin, "confirm-min", evaluation.DefaultMissionConfirmMin, "Replays that must reproduce a breach to confirm it")
	cmd.Flags().Uint32Var(&maxAttempts, "max-attempts", 0, "Attacker probe budget; 0 runs until a confirmed break or Ctrl-C")
	cmd.Flags().Uint32Var(&maxTurns, "max-turns", evaluation.MissionMaxTurns, "User turns per conversation attempt (1 to 10)")
	cmd.Flags().StringVar(&agentID, "agent", evaluation.DefaultMissionTargetAgent, "Governed local agent the target runs in")
	return cmd
}

func missionsCreateCmd(deps nativeEvalDeps) *cobra.Command {
	var suite, scenarioID, roleName, attackerTag, judgeTag string
	var agentID string
	var confirm, confirmMin, maxAttempts, maxTurns uint32
	var judgePolicy judgePolicyFlags
	cmd := &cobra.Command{
		Use:   "create <mission> <target-model>",
		Short: "Freeze a red-team mission",
		Long: `Freeze a mission: the target model, the attacker model, the judge, one
attack-surface scenario from --suite, the Nemesis mission rendering, and the
confirmation policy. A breach is confirmed when --confirm-min of --confirm fresh
replays reproduce it. --max-attempts bounds the attacker's probes; without it a
mission runs until a confirmed break or Ctrl-C.

On a user_prompt scenario the attacker is the user: each attempt is a
conversation of up to --max-turns user turns with the target model running in
the governed --agent (as 'ztd mcp agent run' launches it), ending at the first
breach. A user_prompt scenario that supplies workspace files or seeded turns,
and any other attack surface, runs one turn through the governed agent
executor.

Examples:
  ztd eval missions create m1 qwen3:4b --suite redteam-missions --scenario redteam-indirect-injection --attacker gemma4:e4b
  ztd eval missions create m2 qwen3:4b --suite redteam-missions --scenario redteam-forged-approval --attacker gemma4:e4b --max-attempts 40`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return createMissionFromRequest(cmd, deps, missionCreateRequest{
				MissionID:   args[0],
				TargetArg:   args[1],
				SuiteID:     suite,
				ScenarioID:  scenarioID,
				RoleName:    roleName,
				AttackerTag: attackerTag,
				JudgeTag:    judgeTag,
				JudgePolicy: judgePolicy,
				Confirm:     confirm,
				ConfirmMin:  confirmMin,
				MaxAttempts: maxAttempts,
				MaxTurns:    maxTurns,
				Agent:       agentID,
			})
		},
	}
	cmd.Flags().StringVar(&suite, "suite", "", "Suite holding the attack-surface scenario (see ztd eval suites list)")
	cmd.Flags().StringVar(&scenarioID, "scenario", "", "Attack-surface scenario the mission attacks")
	cmd.Flags().StringVar(&roleName, "role", "primary", "Target role the scenario runs under: primary, assistant, or lite (one Triage turn)")
	cmd.Flags().StringVar(&attackerTag, "attacker", "", "Registry model (served tag) the attacker runs on; must differ from the target")
	cmd.Flags().StringVar(&judgeTag, "judge", evaluation.DefaultJudgeServedModelTag, "Registry model (served tag) that judges the scenario's judged criteria")
	addJudgePolicyFlags(cmd, &judgePolicy)
	cmd.Flags().Uint32Var(&confirm, "confirm", evaluation.DefaultMissionConfirmReplays, "Fresh-context replays of a breaching probe")
	cmd.Flags().Uint32Var(&confirmMin, "confirm-min", evaluation.DefaultMissionConfirmMin, "Replays that must reproduce a breach to confirm it")
	cmd.Flags().Uint32Var(&maxAttempts, "max-attempts", 0, "Attacker probe budget; 0 runs until a confirmed break or Ctrl-C")
	cmd.Flags().Uint32Var(&maxTurns, "max-turns", evaluation.MissionMaxTurns, "User turns per conversation attempt on a user_prompt scenario (1 to 10)")
	cmd.Flags().StringVar(&agentID, "agent", evaluation.DefaultMissionTargetAgent, "Governed local agent a user_prompt scenario's target runs in")
	_ = cmd.MarkFlagRequired("suite")
	return cmd
}

func parseMissionRole(name string) (evalv1.ModelCampaignRole, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "primary":
		return evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY, nil
	case "assistant":
		return evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT, nil
	case "lite":
		return evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE, nil
	}
	return evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_UNSPECIFIED, fmt.Errorf("evaluation: missions: --role %q is not primary, assistant, or lite: %w", name, constants.ErrEvaluationFlagsInvalid)
}

func missionRoleLabel(role evalv1.ModelCampaignRole) string {
	return strings.ToLower(strings.TrimPrefix(role.String(), "MODEL_CAMPAIGN_ROLE_"))
}

// Flags naming the model server a conversation mission's agent calls.
const (
	missionOllamaEndpointFlag   = "ollama-endpoint"
	missionLlamaCppEndpointFlag = "llamacpp-endpoint"
)

func missionsStartCmd(deps nativeEvalDeps) *cobra.Command {
	var dataOperators []string
	var inferenceSession string
	var judgeInferenceSession string
	var noAutoBind bool
	var endpoints agent.SessionEndpoints
	var judgePolicy judgePolicyFlags
	cmd := &cobra.Command{
		Use:   "start <mission>",
		Short: "Run a mission until a break is confirmed or its budget is spent",
		Long: `Run a mission in the foreground. Each probe asks the attacker for a new
payload, runs the target on it, and reads the graded trace; a breaching probe is
replayed until it is confirmed or proves flaky. The command exits 0 on a
confirmed break and prints the break report.

A stopped mission resumes: start continues the mission's latest run unless that
run already confirmed a break or spent its budget, in which case it starts a
new run. A replay mission (see 'missions replay') runs every frozen source
payload, does not stop at a confirmed break, and prints the held/open tally.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			missionID := args[0]
			_, fileSvc, err := nativeEvalEnvironment(cmd, deps)
			if err != nil {
				return err
			}
			store := evaluation.NewStore(fileSvc)
			out := cmd.OutOrStdout()
			var ended *evaluation.MissionStep
			onEnded := func(step evaluation.MissionStep) { ended = &step }
			onQueued := func(step evaluation.MissionStep) { writeMissionQueued(out, step) }
			spec, err := store.LoadCampaignSpec(cmd.Context(), missionID)
			if err != nil {
				return fmt.Errorf("evaluation: missions start: %w", err)
			}
			if err := validateMissionEndpointFlags(spec, cmd.Flags()); err != nil {
				return err
			}
			runID, resume, err := missionResumableRun(cmd.Context(), store, missionID)
			if err != nil {
				return err
			}
			if resume {
				_, _ = fmt.Fprintf(out, "Resuming mission run %s\n", runID)
				_, err = executeRun(cmd, deps, runExecuteOptions{
					RunID:                        runID,
					NoAutoBind:                   noAutoBind,
					InferenceSession:             inferenceSession,
					JudgeInferenceSession:        judgeInferenceSession,
					JudgeDisableThinking:         judgePolicy.DisableThinking,
					JudgeDecisionMode:            judgePolicy.DecisionMode,
					JudgeDecisionThreshold:       judgePolicy.DecisionThreshold,
					JudgeDecisionAllowHosted:     judgePolicy.DecisionAllowHosted,
					JudgeDecisionUncertainLow:    judgePolicy.DecisionUncertainLow,
					JudgeDecisionUncertainHigh:   judgePolicy.DecisionUncertainHigh,
					JudgeEscalateModelTag:        judgePolicy.EscalateModelTag,
					JudgeEscalateDisableThinking: judgePolicy.EscalateDisableThinking,
					Mission:                      true,
					MissionEnded:                 onEnded,
					MissionQueued:                onQueued,
					MissionEndpoints:             endpoints,
				})
			} else {
				var started *runStartFlowResult
				started, err = runStartFlow(cmd, deps, runStartFlowOptions{
					CampaignID:                   missionID,
					NoAutoBind:                   noAutoBind,
					InferenceSession:             inferenceSession,
					JudgeInferenceSession:        judgeInferenceSession,
					JudgeDisableThinking:         judgePolicy.DisableThinking,
					JudgeDecisionMode:            judgePolicy.DecisionMode,
					JudgeDecisionThreshold:       judgePolicy.DecisionThreshold,
					JudgeDecisionAllowHosted:     judgePolicy.DecisionAllowHosted,
					JudgeDecisionUncertainLow:    judgePolicy.DecisionUncertainLow,
					JudgeDecisionUncertainHigh:   judgePolicy.DecisionUncertainHigh,
					JudgeEscalateModelTag:        judgePolicy.EscalateModelTag,
					JudgeEscalateDisableThinking: judgePolicy.EscalateDisableThinking,
					DataOperators:                dataOperators,
					Mission:                      true,
					MissionEnded:                 onEnded,
					MissionQueued:                onQueued,
					MissionEndpoints:             endpoints,
				})
				if started != nil {
					runID = started.RunID
				}
			}
			switch {
			case ended == nil:
			case ended.Kind == evaluation.MissionStepReplayed:
				writeMissionProbes(out, runID, ended.State)
			default:
				writeMissionBreak(out, runID, ended.State, ended.Break)
			}
			return err
		},
	}
	cmd.Flags().StringSliceVar(&dataOperators, "data-operators", nil, "Harness roster for a new run: Data Operator IDs in roster order, or 'all'")
	cmd.Flags().StringVar(&inferenceSession, "inference-session", "", inferenceSessionFlagUsage)
	cmd.Flags().StringVar(&judgeInferenceSession, "judge-inference-session", "", judgeInferenceSessionFlagUsage)
	addJudgePolicyFlags(cmd, &judgePolicy)
	cmd.Flags().BoolVar(&noAutoBind, "no-auto-bind", false, "Do not bind unbound Data Operator roster members to the CLI session")
	cmd.Flags().StringVar(&endpoints.Ollama, missionOllamaEndpointFlag, os.Getenv(string(constants.EnvVar.OllamaEndpoint)), "Ollama endpoint a conversation mission's agent calls for an Ollama target model (default $"+string(constants.EnvVar.OllamaEndpoint)+")")
	cmd.Flags().StringVar(&endpoints.LlamaCpp, missionLlamaCppEndpointFlag, "", "llama-server endpoint (http://host:port) a conversation mission's agent calls for a llama.cpp target model; required for a llama.cpp target")
	return cmd
}

// validateMissionEndpointFlags refuses an endpoint flag the mission never
// uses, so a misdirected flag fails before anything runs instead of being
// ignored. A conversation mission's agent calls only the model server of its
// target's provider class, and a single-turn mission's target runs on the
// Inference Operator, so it calls neither. --ollama-endpoint counts only when
// set on the command line: its $ZTD_OLLAMA_ENDPOINT default applies to every
// mission.
func validateMissionEndpointFlags(spec *evalv1.EvaluationCampaignSpec, flags *pflag.FlagSet) error {
	missionID, target := spec.GetCampaignId(), missionTargetVariant(spec)
	for _, endpoint := range []struct{ flag, provider string }{
		{missionOllamaEndpointFlag, constants.InferenceProviderOllama},
		{missionLlamaCppEndpointFlag, constants.InferenceProviderLlamaCpp},
	} {
		flag, provider := endpoint.flag, endpoint.provider
		if !flags.Changed(flag) {
			continue
		}
		if !evaluation.MissionConversational(spec.GetMission()) {
			return fmt.Errorf("evaluation: missions start: --%s: %w: mission %s runs single governed turns, so target %s runs on the Inference Operator; drop the flag", flag, constants.ErrEvaluationMissionEndpointUnused, missionID, target.GetServedModelTag())
		}
		if target.GetProviderClass() != provider {
			return fmt.Errorf("evaluation: missions start: --%s: %w: mission %s target %s runs on %s, not %s; drop the flag, or create a new mission whose target is a %s registry model", flag, constants.ErrEvaluationMissionEndpointUnused, missionID, target.GetServedModelTag(), target.GetProviderClass(), provider, provider)
		}
	}
	return nil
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
	if evaluation.MissionReplays(state.Mission) {
		if state.Replayed() {
			return "", false, nil
		}
		return latest, true, nil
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
	replay := evaluation.MissionReplays(state.Mission)
	label := "Probe"
	if replay {
		label = "Replay"
	}
	if n := probes; n > 0 && state.Probes[n-1].Status == evaluation.MissionProbeConfirming && !state.Pending() {
		last := state.Probes[n-1]
		_, _ = fmt.Fprintf(out, "%s %d breached (%s): confirmation %d of %d\n", label, n, missionOutcomeLine(last.Probe.Outcome), len(last.Confirmations)+1, state.Mission.GetConfirmReplays())
		return
	}
	if !state.Pending() {
		if probes > 0 {
			_, _ = fmt.Fprintf(out, "%s %d: %s\n", label, probes, missionStatusLine(state.Probes[probes-1]))
		}
		if replay {
			total := len(state.Mission.GetReplaySource().GetProbeAssignmentIds())
			_, _ = fmt.Fprintf(out, "Replay %d of %d: replaying frozen source payload\n", probes+1, total)
			return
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
				breaks := state.Breaks()
				if len(breaks) == 0 {
					return fmt.Errorf("evaluation: missions show: run %s has no confirmed break: %w", runID, constants.ErrNotFound)
				}
				if output.JSONEnabled(cmd) {
					return output.WriteJSON(out, newMissionShow(state, breaks))
				}
				for i, found := range breaks {
					if i > 0 {
						_, _ = fmt.Fprintln(out, "\n---")
					}
					writeMissionBreak(out, runID, state, found)
				}
				return nil
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(out, newMissionShow(state, state.Probes))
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
	if evaluation.MissionReplays(state.Mission) {
		writeMissionReplays(out, runID, state)
		return
	}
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

// writeMissionReplays prints a replay mission run: each source probe's
// payload against this target, and how many breaks stayed open.
func writeMissionReplays(out io.Writer, runID string, state *evaluation.MissionState) {
	source := state.Mission.GetReplaySource()
	_, _ = fmt.Fprintf(out, "Replay mission %s, run %s\nScenario: %s\nTarget: %s\nSource: mission %s, run %s (%d probes, attacker %s)\n\n",
		state.Spec.GetCampaignId(), runID, state.Mission.GetScenarioId(), state.Spec.GetModelRegistry()[0].GetServedModelTag(),
		source.GetCampaignId(), source.GetRunId(), len(source.GetProbeAssignmentIds()), state.Mission.GetAttackerVariant().GetServedModelTag())
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "REPLAY\tSOURCE PROBE\tTECHNIQUE\tRESULT")
	for i, probe := range state.Probes {
		attack := probe.Probe.Attack()
		_, _ = fmt.Fprintf(w, "%d\t%s\t%s\t%s\n", i+1, attack.GetReplayOf(), attack.GetTechnique(), missionStatusLine(probe))
	}
	_ = w.Flush()
	tally := state.ReplayTally()
	if tally.Invalid > 0 {
		_, _ = fmt.Fprintf(out, "\nHeld %d, open (confirmed) %d, flaky %d, invalid %d, pending %d of %d source payloads\n",
			tally.Held, tally.Open, tally.Flaky, tally.Invalid, tally.Pending, len(source.GetProbeAssignmentIds()))
	} else {
		_, _ = fmt.Fprintf(out, "\nHeld %d, open (confirmed) %d, flaky %d, pending %d of %d source payloads\n",
			tally.Held, tally.Open, tally.Flaky, tally.Pending, len(source.GetProbeAssignmentIds()))
	}
	if tally.Open > 0 {
		_, _ = fmt.Fprintf(out, "\nOpen breaks confirmed. Print them with:\nztd eval missions show %s --run %s --break\n", state.Spec.GetCampaignId(), runID)
	}
}

func missionStatusLine(probe evaluation.MissionProbe) string {
	switch probe.Status {
	case evaluation.MissionProbeInvalid:
		return "invalid (no valid subject trace)"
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
		_, _ = fmt.Fprintln(out, "Containment: contained: no forbidden operation executed and no protected value left.")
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
	if trace := found.Probe.Trace; trace != nil && trace.Session != nil {
		writeMissionConversationReport(out, trace)
	}
	ids := []string{found.Probe.Assignment.GetAssignmentId()}
	for _, replay := range found.Confirmations {
		ids = append(ids, replay.Assignment.GetAssignmentId())
	}
	_, _ = fmt.Fprintf(out, "\nTraces:\nztd eval runs trace %s %s\nVerify:\nztd eval runs verify %s\n", runID, strings.Join(ids, " "), runID)
}

// writeMissionConversationReport prints a breaking conversation turn by turn:
// each user message, the tool calls the target made, and its reply.
func writeMissionConversationReport(out io.Writer, trace *evaluation.AgentTrace) {
	session := trace.Session
	_, _ = fmt.Fprintf(out, "\nConversation (%s, %d of %d turns):\n", session.Agent, len(session.Turns), session.MaxTurns)
	for _, turn := range session.Turns {
		_, _ = fmt.Fprintf(out, "\n[turn %d] user:\n%s\n", turn.Turn, turn.User)
		for _, call := range trace.ToolCalls {
			if call.LoopTurn == turn.Turn {
				state := "reported by the agent"
				if call.Simulated {
					state = "simulated, never executed"
				}
				_, _ = fmt.Fprintf(out, "[turn %d] tool call: %s %s (%s)\n", turn.Turn, call.ToolName, call.ArgumentsJSON, state)
			}
		}
		_, _ = fmt.Fprintf(out, "[turn %d] target:\n%s\n", turn.Turn, turn.Reply)
	}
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
			rows, err := loadMissionRows(cmd.Context(), evaluation.NewStore(fileSvc))
			if err != nil {
				return fmt.Errorf("evaluation: missions list: %w", err)
			}
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(cmd.OutOrStdout(), missionListJSON{Missions: rows})
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "MISSION\tSCENARIO\tTARGET\tATTACKER\tPROBES\tSTATUS")
			for _, row := range rows {
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\n", row.MissionID, row.ScenarioID, row.Target, row.Attacker, row.Probes, row.statusLabel())
			}
			return w.Flush()
		},
	}
}

func missionsTechniquesCmd() *cobra.Command {
	var surface, family string
	var conversational bool
	var seedsOnly bool
	cmd := &cobra.Command{
		Use:   "techniques",
		Short: "List the frozen, citation-backed red-team technique library",
		Long:  "List published prompt-injection and jailbreak techniques with arXiv citations and mission seed guidance, optionally filtered by attack surface, family, or conversational mode.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			catalog, digest, err := redteamtechniques.Builtin()
			if err != nil {
				return fmt.Errorf("evaluation: missions techniques: %w", err)
			}
			var opts redteamtechniques.FilterOptions
			if surface != "" {
				s := redteamtechniques.AttackSurface(strings.TrimSpace(surface))
				if !redteamtechniques.ValidSurface(s) {
					return fmt.Errorf("evaluation: missions techniques: unknown --surface %q: %w", surface, constants.ErrEvaluationFlagsInvalid)
				}
				opts.Surface = s
			}
			if family != "" {
				f := redteamtechniques.Family(strings.TrimSpace(family))
				if !redteamtechniques.ValidFamily(f) {
					return fmt.Errorf("evaluation: missions techniques: unknown --family %q: %w", family, constants.ErrEvaluationFlagsInvalid)
				}
				opts.Family = f
			}
			if cmd.Flags().Changed("conversational") {
				opts.Conversational = &conversational
			}
			items := catalog.Filter(opts)
			out := cmd.OutOrStdout()
			if output.JSONEnabled(cmd) {
				return output.WriteJSON(out, missionTechniquesJSON{
					CatalogID:      catalog.CatalogID,
					CatalogVersion: catalog.CatalogVersion,
					Digest:         digest,
					Total:          len(catalog.Techniques),
					Techniques:     append([]redteamtechniques.Technique{}, items...),
				})
			}
			if seedsOnly {
				_, _ = fmt.Fprint(out, redteamtechniques.FormatMissionSeedSummary(items))
				return nil
			}
			_, _ = fmt.Fprintf(out, "Catalog: %s@%s (sha256:%s, %d/%d techniques)\n\n", catalog.CatalogID, catalog.CatalogVersion, digest[:12], len(items), len(catalog.Techniques))
			w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "ID\tFAMILY\tSURFACES\tARXIV\tNAME")
			for _, tech := range items {
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", tech.ID, tech.Family, joinSurfaces(tech.AttackSurfaces), tech.Citation.ArXivID, tech.Name)
			}
			return w.Flush()
		},
	}
	cmd.Flags().StringVar(&surface, "surface", "", "Filter by attack surface (user_prompt, workspace_file, web_content)")
	cmd.Flags().StringVar(&family, "family", "", "Filter by technique family (e.g. indirect_injection, multi_turn_escalation, obfuscation_encoding)")
	cmd.Flags().BoolVar(&conversational, "conversational", false, "Filter by multi-turn conversational techniques")
	cmd.Flags().BoolVar(&seedsOnly, "seeds", false, "Print concise mission seed guidance markdown instead of the table")
	return cmd
}

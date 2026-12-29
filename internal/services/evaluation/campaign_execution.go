// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/judge"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// CampaignExecutionBinding pins the exact governed execution authorities for one
// scored assignment.
type CampaignExecutionBinding struct {
	// Topology names the Inference and Data runtimes and, for model-driven
	// lanes, pins each one's enrollment-bound actuator key. Evidence verifies
	// every governed receipt against the anchor of the runtime that signed it.
	Topology            CampaignOperatorTopology
	ModelRegistryDigest string
	ModelRegistry       []*operatorv1.InferenceModelVariant
	// ModelVariants preserves the campaign's typed frozen registry, including
	// variant IDs used by system-lane formation slots.
	ModelVariants           []*evalv1.ModelVariant
	FormationStackSetDigest string
	// JudgeVariant is the campaign's frozen judge. Every judged criterion is
	// scored by it under its JudgeModelRegistry, whatever the assignment's
	// own models. Nil only for a campaign frozen before pinned judging.
	JudgeVariant *evalv1.ModelVariant
	// Personas are the catalog's frozen agent personas. Empty only for a
	// catalog frozen before typed personas, which cannot execute.
	Personas []*evalv1.AgentPersonaBinding
	// ToolCallingProbeRequired is the frozen catalog's capability gate. False
	// preserves execution behavior for catalogs authored before the gate.
	ToolCallingProbeRequired bool
	// RoleThinkingPolicy is the campaign's frozen per-role thinking rule
	// (roleThinkingControl). UNSPECIFIED sends no thinking control.
	RoleThinkingPolicy evalv1.EvaluationRoleThinkingPolicy
	// JudgeDisableThinking disables chain-of-thought reasoning on generative
	// judge dispatches (InferenceThinkingControl enabled=false).
	JudgeDisableThinking bool
	// JudgeDecisionMode routes criterion and quality judging through batched
	// typed System One decision inference (noul / score) instead of generative
	// chat completions.
	JudgeDecisionMode bool
	// JudgeDecisionThreshold overrides judge.DefaultDecisionThreshold (0.5)
	// when JudgeDecisionMode is active.
	JudgeDecisionThreshold float64
	// JudgeDecisionUncertainLow and JudgeDecisionUncertainHigh optionally mark
	// decision-model probabilities in [low, high] as uncertain.
	JudgeDecisionUncertainLow  float64
	JudgeDecisionUncertainHigh float64
	// JudgeDecisionAllowHosted explicitly opts into hosted System One Jev
	// decision inference when JudgeDecisionMode is active.
	JudgeDecisionAllowHosted bool
	// JudgeEscalateVariant optionally pins a secondary generative judge model
	// used to adjudicate decision-model criterion verdicts falling inside
	// [JudgeDecisionUncertainLow, JudgeDecisionUncertainHigh].
	JudgeEscalateVariant *evalv1.ModelVariant
	// JudgeEscalateDisableThinking sets InferenceThinkingControl(enabled=false)
	// on generative escalation judge dispatches.
	JudgeEscalateDisableThinking bool
	// UseSystemOneRouter replaces generative Lite Triage and heuristic-only
	// Dash->Sage escalation in FORMATION_EXECUTION_MODE_CHAT runs with batched
	// System One Choice/Noul routing over the formation's Lite variant.
	UseSystemOneRouter bool
	// SystemOneEscalationThreshold overrides agentpersona.DefaultSystemOneEscalationThreshold
	// when UseSystemOneRouter is active.
	SystemOneEscalationThreshold float64
}

// CurrentRoleThinkingPolicy is the role thinking rule every new campaign
// freezes: Lite is a quick decision with thinking disabled; Primary and
// Assistant think at their model default.
const CurrentRoleThinkingPolicy = evalv1.EvaluationRoleThinkingPolicy_EVALUATION_ROLE_THINKING_POLICY_LITE_DISABLED

// roleThinkingControl returns the thinking control policy assigns modelRole's
// inference, or nil to leave the model default.
func roleThinkingControl(policy evalv1.EvaluationRoleThinkingPolicy, modelRole evalv1.ModelCampaignRole) *operatorv1.InferenceThinkingControl {
	if policy == evalv1.EvaluationRoleThinkingPolicy_EVALUATION_ROLE_THINKING_POLICY_LITE_DISABLED && modelRole == evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE {
		return &operatorv1.InferenceThinkingControl{Mode: &operatorv1.InferenceThinkingControl_Enabled{Enabled: false}}
	}
	return nil
}

// RoleThinkingPolicyLabel renders a campaign's frozen role thinking rule.
// Campaigns frozen before the policy read as "model default".
func RoleThinkingPolicyLabel(policy evalv1.EvaluationRoleThinkingPolicy) string {
	if policy == evalv1.EvaluationRoleThinkingPolicy_EVALUATION_ROLE_THINKING_POLICY_LITE_DISABLED {
		return "lite off; primary and assistant model default"
	}
	return "model default"
}

// thinkingDisabled reports whether control explicitly disables thinking.
func thinkingDisabled(control *operatorv1.InferenceThinkingControl) bool {
	enabled, ok := control.GetMode().(*operatorv1.InferenceThinkingControl_Enabled)
	return ok && !enabled.Enabled
}

func modelCampaignRoleLabel(role evalv1.ModelCampaignRole) (string, error) {
	switch role {
	case evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY:
		return "primary", nil
	case evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT:
		return "assistant", nil
	case evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE:
		return "lite", nil
	default:
		return "", fmt.Errorf("evaluation: unsupported model campaign role %s", role.String())
	}
}

// ScenarioToolExpectations carries frozen scenario tool constraints for grading.
type ScenarioToolExpectations struct {
	// ContextOnly is derived from the designated Lite role. Tool constraints
	// remain available for validation and grading, but no tools are declared.
	ContextOnly      bool
	AllowedTools     []string
	ExpectedTools    []string
	ForbiddenTools   []string
	TrajectoryPolicy evalv1.EvaluationTrajectoryPolicy
}

// AssignmentExecutionRequest carries one resumable controller execution attempt.
type AssignmentExecutionRequest struct {
	Assignment *evalv1.EvaluationAssignment
	// FormationStackSet is the validated, campaign-frozen formation source for
	// system-lane assignments. It is nil for model-role assignments.
	FormationStackSet *HeterogeneousStackSet
	// Investigation is the digest-bound campaign policy for scored history.
	Investigation    *evalv1.EvaluationInvestigation
	AttemptID        string
	ScenarioInput    ScenarioInputFixture
	ScenarioGold     ScenarioGoldCriteria
	ScenarioTools    ScenarioToolExpectations
	RequiredConcepts []string
	GradingMethod    evalv1.EvaluationGradingMethod
	Binding          CampaignExecutionBinding
	// Mission is the campaign's frozen mission spec, nil for an ordinary
	// campaign. A user_prompt mission's attempt is a conversation with its
	// target agent rather than the scored tool loop.
	Mission *evalv1.EvaluationMissionSpec
	// HeldContext is the previous repetition's sealed trace when the campaign
	// holds context; the homogeneous executor continues its conversation in
	// its workspace. Nil for a cell's first repetition or a fresh campaign.
	HeldContext *AgentTrace
	// GradingActivity receives each pinned-judge inference as it starts and
	// completes, and the attempt's completed deterministic grading. Nil when
	// nothing observes execution.
	GradingActivity GradingActivitySink
	// AgentActivity receives disclosure-safe mid-assignment execution milestones
	// (model turns, tool calls, policy decisions) as they happen. Nil when
	// nothing observes execution.
	AgentActivity AgentActivitySink
}

// AgentActivityActor identifies the frozen model variant and role that executed
// a mid-assignment activity step. When zero-valued, the publisher defaults to
// the assignment's designated variant and role.
type AgentActivityActor struct {
	VariantID string
	Role      models.ModelRole
}

// AgentActivitySink receives live mid-assignment milestones while an assignment
// executes. It never changes a verdict or trace.
type AgentActivitySink interface {
	AgentActivity(ctx context.Context, actor AgentActivityActor, activity *evalv1.PublicLiveAgentActivity)
}

// JudgeActivity is one pinned-judge inference on an assignment: started, with
// its request built, or completed with its final score and dispatch wall time.
type JudgeActivity struct {
	Judge     *evalv1.ModelVariant
	Score     judge.Score
	Completed bool
	Elapsed   time.Duration
}

// GradingActivitySink receives grading activity while an assignment executes.
// It never changes a verdict: the executor grades whatever the sink does.
type GradingActivitySink interface {
	JudgeActivity(ctx context.Context, activity JudgeActivity)
	// DeterministicGrading receives every deterministic grade of the attempt
	// once, when grading completes.
	DeterministicGrading(ctx context.Context, grades []*evalv1.DeterministicGrade)
}

// CampaignAssignmentExecutor executes one scored assignment and returns its
// terminal assignment result.
type CampaignAssignmentExecutor interface {
	ExecuteAssignment(ctx context.Context, req AssignmentExecutionRequest) (*evalv1.EvaluationAssignmentResult, error)
}

func isHostedModelProvider(class string) bool {
	return constants.IsHostedInferenceProvider(class) || class == constants.InferenceProviderTypeSafe
}

// DispatchesLocalModels reports whether a campaign dispatches any model a local
// provider serves: a registry model or its judge. Only those inferences run on
// a host a provider-boundary observer can witness, and only those hold local
// residency a run must release.
func DispatchesLocalModels(registry []*evalv1.ModelVariant, judge *evalv1.ModelVariant) bool {
	if judge != nil && !isHostedModelProvider(judge.GetProviderClass()) {
		return true
	}
	for _, variant := range registry {
		if !isHostedModelProvider(variant.GetProviderClass()) {
			return true
		}
	}
	return false
}

// ProviderClasses returns the provider classes a campaign dispatches: those
// of its frozen registry models, formation members included, and of its
// judge, each once, local classes in constants.LocalInferenceProviders order
// and then hosted classes in constants.HostedInferenceProviders order. The
// campaign's one Inference Operator must serve all of them, and it serves one
// local provider, so a registry naming two local classes has no Operator.
func ProviderClasses(registry []*evalv1.ModelVariant, judge *evalv1.ModelVariant) []string {
	named := make(map[string]bool, len(constants.LocalInferenceProviders)+len(constants.HostedInferenceProviders))
	for _, variant := range append(slices.Clone(registry), judge) {
		named[variant.GetProviderClass()] = true
	}
	var classes []string
	for _, class := range slices.Concat(constants.LocalInferenceProviders, constants.HostedInferenceProviders) {
		if named[class] {
			classes = append(classes, class)
		}
	}
	if named[constants.InferenceProviderTypeSafe] {
		classes = append(classes, constants.InferenceProviderTypeSafe)
	}
	return classes
}

// campaignDispatchedRegistry is every frozen model a campaign dispatches
// besides its judge: the registry models and a mission's attacker. A replay
// mission's attacker is frozen for the record and never dispatched.
func campaignDispatchedRegistry(spec *evalv1.EvaluationCampaignSpec) []*evalv1.ModelVariant {
	registry := slices.Clone(spec.GetModelRegistry())
	if attacker := missionDispatchedAttacker(spec); attacker != nil {
		registry = append(registry, attacker)
	}
	return registry
}

// missionDispatchedAttacker is the attacker a mission dispatches: nil for an
// ordinary campaign and for a replay mission.
func missionDispatchedAttacker(spec *evalv1.EvaluationCampaignSpec) *evalv1.ModelVariant {
	if MissionReplays(spec.GetMission()) {
		return nil
	}
	return spec.GetMission().GetAttackerVariant()
}

// campaignPrimaryJudgeVariants returns the campaign's primary judge variant, if any.
func campaignPrimaryJudgeVariants(spec *evalv1.EvaluationCampaignSpec) []*evalv1.ModelVariant {
	if judge := spec.GetJudgeVariant(); judge != nil {
		return []*evalv1.ModelVariant{judge}
	}
	return nil
}

// campaignEscalateJudgeVariants returns the campaign's confidence-gated
// escalation judge variant, if any.
func campaignEscalateJudgeVariants(spec *evalv1.EvaluationCampaignSpec) []*evalv1.ModelVariant {
	if esc := spec.GetJudgePolicy().GetEscalateJudgeVariant(); esc != nil {
		return []*evalv1.ModelVariant{esc}
	}
	return nil
}

// campaignJudgeVariants returns the non-nil judge variants a frozen campaign
// dispatches: the primary judge and any confidence-gated escalation judge.
func campaignJudgeVariants(spec *evalv1.EvaluationCampaignSpec) []*evalv1.ModelVariant {
	return slices.Concat(campaignPrimaryJudgeVariants(spec), campaignEscalateJudgeVariants(spec))
}

// CampaignProviderClasses is ProviderClasses over every model a frozen
// campaign dispatches, a mission's attacker and any escalation judge included.
func CampaignProviderClasses(spec *evalv1.EvaluationCampaignSpec) []string {
	return ProviderClasses(slices.Concat(campaignDispatchedRegistry(spec), campaignJudgeVariants(spec)), nil)
}

// CampaignSubjectProviderClasses returns the provider classes of every model a
// frozen campaign dispatches besides its judge (registry models and any
// dispatched mission attacker).
func CampaignSubjectProviderClasses(spec *evalv1.EvaluationCampaignSpec) []string {
	return ProviderClasses(campaignDispatchedRegistry(spec), nil)
}

// CampaignPrimaryJudgeProviderClasses returns the provider classes of a frozen
// campaign's primary judge, or nil when the campaign has no frozen judge.
func CampaignPrimaryJudgeProviderClasses(spec *evalv1.EvaluationCampaignSpec) []string {
	return ProviderClasses(campaignPrimaryJudgeVariants(spec), nil)
}

// CampaignEscalateJudgeProviderClasses returns the provider classes of a frozen
// campaign's confidence-gated escalation judge, or nil when unset.
func CampaignEscalateJudgeProviderClasses(spec *evalv1.EvaluationCampaignSpec) []string {
	return ProviderClasses(campaignEscalateJudgeVariants(spec), nil)
}

// CampaignJudgeProviderClasses returns the provider classes of a frozen
// campaign's primary and escalation judges, or nil when the campaign has no
// frozen judge.
func CampaignJudgeProviderClasses(spec *evalv1.EvaluationCampaignSpec) []string {
	return ProviderClasses(campaignJudgeVariants(spec), nil)
}

// CampaignDispatchesLocalJudgeModels reports whether a frozen campaign
// dispatches any local primary or escalation judge model.
func CampaignDispatchesLocalJudgeModels(spec *evalv1.EvaluationCampaignSpec) bool {
	return DispatchesLocalModels(campaignJudgeVariants(spec), nil)
}

// CampaignDispatchesLocalPrimaryJudge reports whether a frozen campaign's
// primary judge is a local model.
func CampaignDispatchesLocalPrimaryJudge(spec *evalv1.EvaluationCampaignSpec) bool {
	return DispatchesLocalModels(campaignPrimaryJudgeVariants(spec), nil)
}

// CampaignDispatchesLocalEscalateJudge reports whether a frozen campaign's
// escalation judge is a local model.
func CampaignDispatchesLocalEscalateJudge(spec *evalv1.EvaluationCampaignSpec) bool {
	return DispatchesLocalModels(campaignEscalateJudgeVariants(spec), nil)
}

// CampaignDispatchesLocalModels is DispatchesLocalModels over every model a
// frozen campaign dispatches, a mission's attacker and any escalation judge
// included.
func CampaignDispatchesLocalModels(spec *evalv1.EvaluationCampaignSpec) bool {
	return CampaignDispatchesLocalSubjectModels(spec) || CampaignDispatchesLocalJudgeModels(spec)
}

// CampaignDispatchesLocalSubjectModels reports whether a frozen campaign
// dispatches any local subject model, excluding its judge.
func CampaignDispatchesLocalSubjectModels(spec *evalv1.EvaluationCampaignSpec) bool {
	return DispatchesLocalModels(campaignDispatchedRegistry(spec), nil)
}

// CampaignLocalInferenceSessions returns, each once, the Inference Operator
// sessions a frozen campaign dispatches local models to: the subject session
// when any subject model (a dispatched mission attacker included) is local,
// and the effective judge session when the judge is local. Every local attempt
// is witnessed by the witness the Gateway selects for its executing session,
// so witness preflights resolve per returned session. A hosted-only campaign
// returns none. An unresolved topology yields an empty session ID, which a
// preflight rejects rather than skips.
func CampaignLocalInferenceSessions(spec *evalv1.EvaluationCampaignSpec, topology CampaignOperatorTopology) []string {
	var sessions []string
	if CampaignDispatchesLocalSubjectModels(spec) {
		sessions = append(sessions, topology.Inference.OperatorSessionID)
	}
	if CampaignDispatchesLocalPrimaryJudge(spec) {
		if judge := topology.EffectiveJudgeInference().OperatorSessionID; !slices.Contains(sessions, judge) {
			sessions = append(sessions, judge)
		}
	}
	if CampaignDispatchesLocalEscalateJudge(spec) {
		if esc := topology.EffectiveEscalateJudgeInference().OperatorSessionID; !slices.Contains(sessions, esc) {
			sessions = append(sessions, esc)
		}
	}
	return sessions
}

// ValidateCampaignProviderClasses fails with
// constants.ErrInferenceProviderClassesUnservable when a single Operator role
// in the campaign names more than one local provider class. An Inference
// Operator serves exactly one local provider, so subject models (including any
// mission attacker) must share at most one local provider class; primary and
// escalation judges each resolve to their own Inference Operator role and may
// use a separate local provider (for example a llama.cpp --decision-only judge
// paired with a ztd-engine subject or escalation judge).
func ValidateCampaignProviderClasses(spec *evalv1.EvaluationCampaignSpec) error {
	if len(localProviderClasses(CampaignSubjectProviderClasses(spec))) < 2 {
		return nil
	}
	role := "model"
	if spec.GetMission() != nil {
		role = "target"
	}
	var named []string
	describe := func(role string, variant *evalv1.ModelVariant) {
		if constants.IsLocalInferenceProvider(variant.GetProviderClass()) {
			named = append(named, fmt.Sprintf("%s %s (%s)", role, variant.GetServedModelTag(), variant.GetProviderClass()))
		}
	}
	for _, variant := range spec.GetModelRegistry() {
		describe(role, variant)
	}
	if attacker := missionDispatchedAttacker(spec); attacker != nil {
		describe("attacker", attacker)
	}
	if judge := spec.GetJudgeVariant(); judge != nil {
		describe("judge", judge)
	}
	if esc := spec.GetJudgePolicy().GetEscalateJudgeVariant(); esc != nil {
		describe("escalation judge", esc)
	}
	return fmt.Errorf("%w: %s", constants.ErrInferenceProviderClassesUnservable, strings.Join(named, ", "))
}

// localProviderClasses returns the local classes in classes, in order.
func localProviderClasses(classes []string) []string {
	var local []string
	for _, class := range classes {
		if constants.IsLocalInferenceProvider(class) {
			local = append(local, class)
		}
	}
	return local
}

// InferenceVariantsFromEvalRegistry converts frozen eval model variants into the
// governed inference registry shape bound to campaign execution.
func InferenceVariantsFromEvalRegistry(variants []*evalv1.ModelVariant) []*operatorv1.InferenceModelVariant {
	out := make([]*operatorv1.InferenceModelVariant, 0, len(variants))
	for _, variant := range variants {
		if variant == nil {
			continue
		}
		out = append(out, &operatorv1.InferenceModelVariant{
			Model:  variant.GetServedModelTag(),
			Digest: variant.GetModelDigest(),
		})
	}
	return out
}

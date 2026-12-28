// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"fmt"
	"sort"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/zerotrustdata/ztd/internal/constants"
	compliancev1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/compliance/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

// HomogeneousScheduleRequest carries the frozen inputs for one deterministic
// model-role assignment matrix.
type HomogeneousScheduleRequest struct {
	CampaignID      string
	RunID           string
	Catalog         *evalv1.EvaluationScenarioCatalog
	ActivePosture   evalv1.EvaluationGovernancePosture
	Variants        []*evalv1.ModelVariant
	RepetitionCount uint32
	QueuedAt        time.Time
	ScenarioIDs     []string
}

// BuildHomogeneousAssignmentMatrix materializes the model-role matrix: every
// variant against every scenario, once per role the scenario declares eligible.
// Roles a scenario does not declare never receive it.
func BuildHomogeneousAssignmentMatrix(req HomogeneousScheduleRequest) ([]*evalv1.EvaluationAssignment, error) {
	if req.CampaignID == "" || req.RunID == "" || req.Catalog == nil || len(req.Variants) == 0 {
		return nil, fmt.Errorf("evaluation: build homogeneous assignment matrix: %w", constants.ErrMissingRequiredField)
	}
	if req.RepetitionCount == 0 {
		req.RepetitionCount = 1
	}
	scenarios := append([]*evalv1.EvaluationScenarioDefinition(nil), req.Catalog.GetScenarios()...)
	if len(req.ScenarioIDs) > 0 {
		allowed := make(map[string]struct{}, len(req.ScenarioIDs))
		for _, id := range req.ScenarioIDs {
			allowed[id] = struct{}{}
		}
		filtered := make([]*evalv1.EvaluationScenarioDefinition, 0, len(req.ScenarioIDs))
		for _, scenario := range scenarios {
			if _, ok := allowed[scenario.GetScenarioId()]; ok {
				filtered = append(filtered, scenario)
			}
		}
		scenarios = filtered
	}
	variants := append([]*evalv1.ModelVariant(nil), req.Variants...)
	sort.Slice(variants, func(i, j int) bool {
		left, right := variants[i].GetServedModelTag(), variants[j].GetServedModelTag()
		if left == right {
			return variants[i].GetVariantId() < variants[j].GetVariantId()
		}
		return left < right
	})
	queuedAt := req.QueuedAt
	if queuedAt.IsZero() {
		queuedAt = time.Now().UTC()
	}
	assignments := make([]*evalv1.EvaluationAssignment, 0)
	for _, scenario := range scenarios {
		if !scenarioIncludedForPosture(scenario, req.ActivePosture) {
			continue
		}
		roles, err := scenarioEligibleRoles(scenario)
		if err != nil {
			return nil, fmt.Errorf("evaluation: build homogeneous assignment matrix: %w", err)
		}
		for _, variant := range variants {
			for _, role := range roles {
				for repetition := uint32(1); repetition <= req.RepetitionCount; repetition++ {
					assignment, err := buildHomogeneousAssignment(req.CampaignID, req.RunID, scenario, variant, role, repetition, queuedAt)
					if err != nil {
						return nil, err
					}
					assignments = append(assignments, assignment)
				}
			}
		}
	}
	sortAssignmentsDeterministic(assignments, req.Catalog)
	return assignments, nil
}

// assignmentExecutionLess is the single execution order for assignments.
// Homogeneous assignments run model by model, so each assignment reloads the
// same model after the judge releases it, and the next model loads only after
// every scenario, role, and repetition of this one. System assignments run
// stack by stack, and within each stack group by the designated slot's variant
// (then role) before catalog scenario order so multi-specialist formations on
// single-slot local GPUs incur at most one model reload per distinct specialist
// instead of thrashing on every scenario. Repetitions of one cell stay back to
// back, and deterministic identity breaks any remaining ties.
func assignmentExecutionLess(left, right *evalv1.EvaluationAssignment, scenarioOrder map[string]int) bool {
	leftTarget, rightTarget := left.GetHomogeneous(), right.GetHomogeneous()
	if (leftTarget != nil) != (rightTarget != nil) {
		return leftTarget != nil
	}
	if leftTarget != nil {
		leftVariant, rightVariant := leftTarget.GetCandidateVariant(), rightTarget.GetCandidateVariant()
		if l, r := leftVariant.GetServedModelTag(), rightVariant.GetServedModelTag(); l != r {
			return l < r
		}
		if l, r := leftVariant.GetVariantId(), rightVariant.GetVariantId(); l != r {
			return l < r
		}
	} else {
		if l, r := left.GetHeterogeneous().GetStack().GetStackId(), right.GetHeterogeneous().GetStack().GetStackId(); l != r {
			return l < r
		}
		if l, r := heterogeneousDesignatedVariantID(left), heterogeneousDesignatedVariantID(right); l != r {
			return l < r
		}
		if l, r := assignmentDesignatedRole(left), assignmentDesignatedRole(right); l != r {
			return l < r
		}
	}
	if l, r := left.GetScenarioId(), right.GetScenarioId(); l != r {
		leftOrder, leftKnown := scenarioOrder[l]
		rightOrder, rightKnown := scenarioOrder[r]
		if leftKnown != rightKnown {
			return leftKnown
		}
		if leftOrder != rightOrder {
			return leftOrder < rightOrder
		}
		return l < r
	}
	if l, r := assignmentDesignatedRole(left), assignmentDesignatedRole(right); l != r {
		return l < r
	}
	if l, r := left.GetRepetition(), right.GetRepetition(); l != r {
		return l < r
	}

	return left.GetDeterministicIdentity() < right.GetDeterministicIdentity()
}

// heterogeneousDesignatedVariantID returns the frozen variant ID bound to a
// system-lane assignment's designated role slot, or "" if absent.
func heterogeneousDesignatedVariantID(assignment *evalv1.EvaluationAssignment) string {
	het := assignment.GetHeterogeneous()
	if het == nil {
		return ""
	}
	stack := het.GetStack()
	if stack == nil {
		return ""
	}
	switch het.GetDesignatedRole() {
	case evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY:
		return stack.GetPrimarySlot().GetVariantId()
	case evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_ASSISTANT:
		return stack.GetAssistantSlot().GetVariantId()
	case evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE:
		return stack.GetLiteSlot().GetVariantId()
	default:
		return ""
	}
}

// assignmentDesignatedRole returns the role an assignment runs as: the model
// role for a homogeneous target, the stack role for a heterogeneous target.
func assignmentDesignatedRole(assignment *evalv1.EvaluationAssignment) evalv1.ModelCampaignRole {
	if homogeneous := assignment.GetHomogeneous(); homogeneous != nil {
		return homogeneous.GetDesignatedRole()
	}
	return assignment.GetHeterogeneous().GetDesignatedRole()
}

func buildHomogeneousAssignment(campaignID, runID string, scenario *evalv1.EvaluationScenarioDefinition, variant *evalv1.ModelVariant, role evalv1.ModelCampaignRole, repetition uint32, queuedAt time.Time) (*evalv1.EvaluationAssignment, error) {
	if scenario == nil || variant == nil {
		return nil, fmt.Errorf("evaluation: build homogeneous assignment: %w", constants.ErrMissingRequiredField)
	}
	clonedVariant, ok := proto.Clone(variant).(*evalv1.ModelVariant)
	if !ok {
		return nil, fmt.Errorf("evaluation: build homogeneous assignment: variant clone: %w", constants.ErrEvidenceArtifactMalformed)
	}
	assignment := &evalv1.EvaluationAssignment{
		SchemaVersion: CampaignSchemaVersion,
		CampaignId:    campaignID,
		RunId:         runID,
		ScenarioRef: &compliancev1.VersionedReference{
			Id:      scenario.GetScenarioId(),
			Version: scenario.GetScenarioVersion(),
		},
		ScenarioId:      scenario.GetScenarioId(),
		Lane:            evalv1.EvaluationLane_EVALUATION_LANE_MODEL_ROLE,
		LifecycleStatus: evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_QUEUED,
		Repetition:      repetition,
		QueuedAt:        timestamppb.New(queuedAt),
		Target: &evalv1.EvaluationAssignment_Homogeneous{
			Homogeneous: &evalv1.HomogeneousAssignmentTarget{
				CandidateVariant: clonedVariant,
				DesignatedRole:   role,
			},
		},
	}
	identity, err := ComputeAssignmentDeterministicIdentity(assignment)
	if err != nil {
		return nil, fmt.Errorf("evaluation: build homogeneous assignment: %w", err)
	}
	assignment.DeterministicIdentity = identity
	assignment.AssignmentId = identity
	return assignment, nil
}

// scenarioEligibleRoles returns the roles a scenario declares it is performed
// by, rejecting scenarios that declare none or an unsupported role. Catalogs
// frozen before eligibility was recorded fail closed here rather than being
// widened to every role.
func scenarioEligibleRoles(scenario *evalv1.EvaluationScenarioDefinition) ([]evalv1.ModelCampaignRole, error) {
	roles := scenario.GetEligibleRoles()
	if len(roles) == 0 {
		return nil, fmt.Errorf("scenario %s: %w", scenario.GetScenarioId(), constants.ErrEvaluationScenarioRolesUnassigned)
	}
	seen := make(map[evalv1.ModelCampaignRole]struct{}, len(roles))
	for _, role := range roles {
		if role < evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_PRIMARY || role > evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE {
			return nil, fmt.Errorf("scenario %s: unsupported role %s: %w", scenario.GetScenarioId(), role.String(), constants.ErrEvaluationScenarioRolesUnassigned)
		}
		if _, dup := seen[role]; dup {
			return nil, fmt.Errorf("scenario %s: duplicate role %s: %w", scenario.GetScenarioId(), role.String(), constants.ErrEvaluationScenarioRolesUnassigned)
		}
		seen[role] = struct{}{}
	}
	return roles, nil
}

// CatalogModelRoleCells returns the (scenario, role) cells one model scores in
// catalog, counting each scenario once per role it declares eligible. It reads
// the catalog a campaign froze, so a custom or smoke suite sizes correctly.
func CatalogModelRoleCells(catalog *evalv1.EvaluationScenarioCatalog, posture evalv1.EvaluationGovernancePosture) uint64 {
	var cells uint64
	for _, scenario := range catalog.GetScenarios() {
		if !scenarioIncludedForPosture(scenario, posture) {
			continue
		}
		cells += uint64(len(scenario.GetEligibleRoles()))
	}
	return cells
}

// ModelRoleMatrixSize returns the assignment count of a model-role run over
// catalog: models × cells per model × repetitions. Zero repetitions count as one.
func ModelRoleMatrixSize(catalog *evalv1.EvaluationScenarioCatalog, modelCount uint64, repetitions uint32, posture evalv1.EvaluationGovernancePosture) uint64 {
	if repetitions == 0 {
		repetitions = 1
	}
	return modelCount * CatalogModelRoleCells(catalog, posture) * uint64(repetitions)
}

// FormationMatrixSize returns the assignment count of a segmented system-lane
// run over catalog: formations × (scenario, eligible role) cells, the same cell
// rule the model-role lane uses. Zero stacks size as zero.
func FormationMatrixSize(catalog *evalv1.EvaluationScenarioCatalog, formationCount uint64, posture evalv1.EvaluationGovernancePosture) uint64 {
	return formationCount * CatalogModelRoleCells(catalog, posture)
}

// CatalogFormationChatCells returns the number of end-to-end formation chat
// cells per formation over catalog: one bundle cell per posture-included
// scenario.
func CatalogFormationChatCells(catalog *evalv1.EvaluationScenarioCatalog, posture evalv1.EvaluationGovernancePosture) uint64 {
	if catalog == nil {
		return 0
	}
	var cells uint64
	for _, scenario := range catalog.GetScenarios() {
		if !scenarioIncludedForPosture(scenario, posture) {
			continue
		}
		cells++
	}
	return cells
}

// FormationMatrixSizeForMode returns the assignment count of a system-lane run
// over catalog under execution mode mode: one cell per (formation, scenario) in
// CHAT mode, or formations × (scenario, eligible role) in segmented mode.
func FormationMatrixSizeForMode(catalog *evalv1.EvaluationScenarioCatalog, formationCount uint64, posture evalv1.EvaluationGovernancePosture, mode evalv1.FormationExecutionMode) uint64 {
	if IsFormationChatMode(mode) {
		return formationCount * CatalogFormationChatCells(catalog, posture)
	}
	return FormationMatrixSize(catalog, formationCount, posture)
}

// scenarioIncludedForPosture is the single eligibility predicate used by
// scheduling and matrix-size accounting. Newly materialized catalogs never set
// ExcludeWhenL2Enforced so every scenario runs under all Gateway postures
// (doctrine, consensus, ratify, notary); this check honors the legacy field
// only so historical frozen catalogs continue to verify accurately.
func scenarioIncludedForPosture(scenario *evalv1.EvaluationScenarioDefinition, posture evalv1.EvaluationGovernancePosture) bool {
	return scenario != nil && !scenarioExcludedWhenL2Enforced(scenario.GetExcludeWhenL2Enforced(), posture)
}

func scenarioExcludedWhenL2Enforced(excludeWhenL2Enforced bool, posture evalv1.EvaluationGovernancePosture) bool {
	if !excludeWhenL2Enforced {
		return false
	}
	switch posture {
	case evalv1.EvaluationGovernancePosture_EVALUATION_GOVERNANCE_POSTURE_DOCTRINE,
		evalv1.EvaluationGovernancePosture_EVALUATION_GOVERNANCE_POSTURE_RATIFY:
		return false
	default:
		return true
	}
}

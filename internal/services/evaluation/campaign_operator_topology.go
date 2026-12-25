// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/conformance/oracle"
	"github.com/zerotrustdata/ztd/internal/services/operatorcapability"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

// CampaignOperatorRuntime is the executing Operator runtime one campaign role
// resolves to. OperatorID names the runtime: its signing key and its
// commitment ledger. Anchor pins that runtime's actuator key as bound at
// enrollment; it is nil until WithAnchors binds it.
type CampaignOperatorRuntime struct {
	OperatorID        string
	OperatorSessionID string
	Anchor            *evalv1.ConformanceAnchor
}

// CampaignDataOperator is one member of a run's Data fleet: the runtime the
// harness dispatches tool calls to, and the host identity the model sees in its
// roster. The identity is frozen when the topology resolves, so the roster the
// model reads never comes from a live registry read.
type CampaignDataOperator struct {
	CampaignOperatorRuntime
	WorkingDirectory string
	Hostname         string
	OS               string
	Architecture     string
}

// CampaignOperatorTopology is the set of Operator runtimes a campaign executes
// against: the Inference role serving model turns and the Data fleet executing
// tool calls. Fleet is the harness roster in roster order; a run with one Data
// Operator has a roster of one. One Operator may hold both capabilities (the
// Gateway's embedded Operator defaults to data,inference); the Inference role
// then shares a fleet member's runtime, so one commitment ledger records both
// roles' executions and evidence must claim both. Each member's working
// directory is the root of its scenario workspaces.
type CampaignOperatorTopology struct {
	Inference CampaignOperatorRuntime
	// JudgeInference is the optional Inference runtime serving pinned-judge
	// turns when no single Operator serves both subject and judge providers.
	// When unset, Inference serves both roles.
	JudgeInference CampaignOperatorRuntime
	// EscalateJudgeInference is the optional Inference runtime serving
	// confidence-gated generative escalation calls when the primary judge runs
	// on a separate or --decision-only Operator that cannot serve the
	// escalation model. When unset, EffectiveJudgeInference serves escalations.
	EscalateJudgeInference CampaignOperatorRuntime
	Fleet                  []CampaignDataOperator
}

// EffectiveJudgeInference returns JudgeInference when set, otherwise Inference.
func (t CampaignOperatorTopology) EffectiveJudgeInference() CampaignOperatorRuntime {
	if t.JudgeInference.OperatorID != "" || t.JudgeInference.OperatorSessionID != "" {
		return t.JudgeInference
	}
	return t.Inference
}

// EffectiveEscalateJudgeInference returns EscalateJudgeInference when set,
// otherwise EffectiveJudgeInference.
func (t CampaignOperatorTopology) EffectiveEscalateJudgeInference() CampaignOperatorRuntime {
	if t.EscalateJudgeInference.OperatorID != "" || t.EscalateJudgeInference.OperatorSessionID != "" {
		return t.EscalateJudgeInference
	}
	return t.EffectiveJudgeInference()
}

// HasSeparateJudgeInference reports whether the judge resolves to a different
// Operator runtime or session than the subject Inference runtime.
func (t CampaignOperatorTopology) HasSeparateJudgeInference() bool {
	if t.JudgeInference.OperatorID == "" && t.JudgeInference.OperatorSessionID == "" {
		return false
	}
	return t.JudgeInference.OperatorID != t.Inference.OperatorID || t.JudgeInference.OperatorSessionID != t.Inference.OperatorSessionID
}

// HasSeparateEscalateJudgeInference reports whether the escalation judge
// resolves to a different Operator runtime or session than EffectiveJudgeInference.
func (t CampaignOperatorTopology) HasSeparateEscalateJudgeInference() bool {
	if t.EscalateJudgeInference.OperatorID == "" && t.EscalateJudgeInference.OperatorSessionID == "" {
		return false
	}
	eff := t.EffectiveJudgeInference()
	return t.EscalateJudgeInference.OperatorID != eff.OperatorID || t.EscalateJudgeInference.OperatorSessionID != eff.OperatorSessionID
}

// DataFleetSelection names the Data Operators a run addresses. OperatorIDs pins
// stable Operator identities in roster order while allowing their active
// sessions to change. All selects every active Data session, ordered by
// Operator ID. An empty selection keeps the default single Data Operator.
type DataFleetSelection struct {
	OperatorIDs []string
	All         bool
}

// ResolveInferenceOperatorsWithJudgeSession resolves the subject and optional
// separate judge Inference runtimes. When judgeInferenceSessionID is non-empty
// and judgeClasses is non-empty, judge inference is resolved directly against
// judgeInferenceSessionID, allowing explicit pinning when multiple Operators
// serve judgeClasses (for example a dedicated GPU judge alongside a subject
// GPU Operator).
func ResolveInferenceOperatorsWithJudgeSession(operators []*operatorv1.OperatorDocument, inferenceSessionID, judgeInferenceSessionID string, subjectClasses, judgeClasses []string) (CampaignOperatorRuntime, CampaignOperatorRuntime, error) {
	subject, judge, _, err := ResolveInferenceOperatorsWithJudgeAndEscalateSession(operators, inferenceSessionID, judgeInferenceSessionID, "", subjectClasses, judgeClasses, nil)
	return subject, judge, err
}

// ResolveInferenceOperatorsWithJudgeAndEscalateSession resolves the subject,
// primary judge, and optional escalation judge Inference runtimes. When
// escalateClasses is non-empty and escalateJudgeSessionID is empty, it reuses
// the primary judge Operator only when that Operator is not --decision-only
// and serves escalateClasses; otherwise it prefers the subject Operator if it
// serves escalateClasses, and finally selects any eligible active non-decision-only
// Operator serving escalateClasses.
func ResolveInferenceOperatorsWithJudgeAndEscalateSession(
	operators []*operatorv1.OperatorDocument,
	inferenceSessionID, judgeInferenceSessionID, escalateJudgeSessionID string,
	subjectClasses, judgeClasses, escalateClasses []string,
) (CampaignOperatorRuntime, CampaignOperatorRuntime, CampaignOperatorRuntime, error) {
	var subjectRuntime, judgeRuntime, escalateRuntime CampaignOperatorRuntime
	if len(judgeClasses) == 0 {
		selected, err := SelectInferenceOperator(operators, inferenceSessionID, subjectClasses)
		if err != nil {
			return CampaignOperatorRuntime{}, CampaignOperatorRuntime{}, CampaignOperatorRuntime{}, err
		}
		subjectRuntime = CampaignOperatorRuntime{OperatorID: selected.OperatorID, OperatorSessionID: selected.OperatorSessionID}
	} else {
		judgeInferenceSessionID = strings.TrimSpace(judgeInferenceSessionID)
		resolvedCombined := false
		if judgeInferenceSessionID == "" {
			combined := unionProviderClasses(subjectClasses, judgeClasses)
			if selected, err := SelectInferenceOperator(operators, inferenceSessionID, combined); err == nil {
				subjectRuntime = CampaignOperatorRuntime{OperatorID: selected.OperatorID, OperatorSessionID: selected.OperatorSessionID}
				resolvedCombined = true
			} else if errors.Is(err, constants.ErrInferenceOperatorAmbiguous) {
				return CampaignOperatorRuntime{}, CampaignOperatorRuntime{}, CampaignOperatorRuntime{}, err
			}
		}
		if !resolvedCombined {
			subject, err := SelectInferenceOperator(operators, inferenceSessionID, subjectClasses)
			if err != nil {
				return CampaignOperatorRuntime{}, CampaignOperatorRuntime{}, CampaignOperatorRuntime{}, err
			}
			judgeOp, err := SelectInferenceOperator(operators, judgeInferenceSessionID, judgeClasses)
			if err != nil {
				return CampaignOperatorRuntime{}, CampaignOperatorRuntime{}, CampaignOperatorRuntime{}, fmt.Errorf("judge inference: %w", err)
			}
			subjectRuntime = CampaignOperatorRuntime{OperatorID: subject.OperatorID, OperatorSessionID: subject.OperatorSessionID}
			candidateJudge := CampaignOperatorRuntime{OperatorID: judgeOp.OperatorID, OperatorSessionID: judgeOp.OperatorSessionID}
			if candidateJudge.OperatorID != subjectRuntime.OperatorID || candidateJudge.OperatorSessionID != subjectRuntime.OperatorSessionID {
				judgeRuntime = candidateJudge
			}
		}
	}

	if len(escalateClasses) == 0 {
		return subjectRuntime, judgeRuntime, CampaignOperatorRuntime{}, nil
	}
	effJudge := judgeRuntime
	if effJudge.OperatorID == "" && effJudge.OperatorSessionID == "" {
		effJudge = subjectRuntime
	}
	escalateJudgeSessionID = strings.TrimSpace(escalateJudgeSessionID)
	if escalateJudgeSessionID != "" {
		escOp, err := SelectInferenceOperator(operators, escalateJudgeSessionID, escalateClasses)
		if err != nil {
			return CampaignOperatorRuntime{}, CampaignOperatorRuntime{}, CampaignOperatorRuntime{}, fmt.Errorf("escalation judge inference: %w", err)
		}
		candidate := CampaignOperatorRuntime{OperatorID: escOp.OperatorID, OperatorSessionID: escOp.OperatorSessionID}
		if candidate.OperatorID != effJudge.OperatorID || candidate.OperatorSessionID != effJudge.OperatorSessionID {
			escalateRuntime = candidate
		}
		return subjectRuntime, judgeRuntime, escalateRuntime, nil
	}

	// Prefer the effective judge Operator if it is not --decision-only and serves escalateClasses.
	if op := findOperatorBySession(operators, effJudge.OperatorSessionID); op != nil &&
		!op.GetRuntimeConfig().GetInferenceDecisionOnly() &&
		len(missingProviderClasses(op, escalateClasses)) == 0 {
		return subjectRuntime, judgeRuntime, CampaignOperatorRuntime{}, nil
	}
	// Otherwise prefer the subject Operator if it is not --decision-only and serves escalateClasses.
	if op := findOperatorBySession(operators, subjectRuntime.OperatorSessionID); op != nil &&
		!op.GetRuntimeConfig().GetInferenceDecisionOnly() &&
		len(missingProviderClasses(op, escalateClasses)) == 0 {
		if subjectRuntime.OperatorID != effJudge.OperatorID || subjectRuntime.OperatorSessionID != effJudge.OperatorSessionID {
			escalateRuntime = subjectRuntime
		}
		return subjectRuntime, judgeRuntime, escalateRuntime, nil
	}
	// Finally resolve an eligible non-decision-only active Operator serving escalateClasses.
	escOp, err := SelectInferenceOperator(operators, "", escalateClasses)
	if err != nil {
		return CampaignOperatorRuntime{}, CampaignOperatorRuntime{}, CampaignOperatorRuntime{}, fmt.Errorf("escalation judge inference: %w", err)
	}
	candidate := CampaignOperatorRuntime{OperatorID: escOp.OperatorID, OperatorSessionID: escOp.OperatorSessionID}
	if candidate.OperatorID != effJudge.OperatorID || candidate.OperatorSessionID != effJudge.OperatorSessionID {
		escalateRuntime = candidate
	}
	return subjectRuntime, judgeRuntime, escalateRuntime, nil
}

func findOperatorBySession(operators []*operatorv1.OperatorDocument, sessionID string) *operatorv1.OperatorDocument {
	if sessionID == "" {
		return nil
	}
	for _, op := range operators {
		if op.GetOperatorSessionId() == sessionID {
			return op
		}
	}
	return nil
}

func unionProviderClasses(a, b []string) []string {
	out := make([]string, 0, len(a)+len(b))
	for _, class := range a {
		if !slices.Contains(out, class) {
			out = append(out, class)
		}
	}
	for _, class := range b {
		if !slices.Contains(out, class) {
			out = append(out, class)
		}
	}
	return out
}

// ResolveCampaignOperatorTopology resolves the Inference role and the Data
// fleet from the operator registry. inferenceSessionID pins the Inference
// session when set; otherwise SelectInferenceOperator's default applies. The
// Inference Operator must serve every class in providerClasses
// (ProviderClasses). Anchors are not bound.
func ResolveCampaignOperatorTopology(operators []*operatorv1.OperatorDocument, inferenceSessionID string, fleet DataFleetSelection, providerClasses []string) (CampaignOperatorTopology, error) {
	return ResolveCampaignOperatorTopologyWithJudge(operators, inferenceSessionID, fleet, providerClasses, nil)
}

// ResolveCampaignOperatorTopologyWithJudge resolves the subject Inference role,
// an optional separate JudgeInference role when no single Operator serves both
// subjectClasses and judgeClasses, and the Data fleet from the operator
// registry. Anchors are not bound.
func ResolveCampaignOperatorTopologyWithJudge(operators []*operatorv1.OperatorDocument, inferenceSessionID string, fleet DataFleetSelection, subjectClasses, judgeClasses []string) (CampaignOperatorTopology, error) {
	return ResolveCampaignOperatorTopologyWithJudgeSession(operators, inferenceSessionID, "", fleet, subjectClasses, judgeClasses)
}

// ResolveCampaignOperatorTopologyWithJudgeSession is like
// ResolveCampaignOperatorTopologyWithJudge, with an optional explicit
// judgeInferenceSessionID to pin JudgeInference among multiple matching Operators.
func ResolveCampaignOperatorTopologyWithJudgeSession(operators []*operatorv1.OperatorDocument, inferenceSessionID, judgeInferenceSessionID string, fleet DataFleetSelection, subjectClasses, judgeClasses []string) (CampaignOperatorTopology, error) {
	return ResolveCampaignOperatorTopologyWithJudgeAndEscalateSession(operators, inferenceSessionID, judgeInferenceSessionID, "", fleet, subjectClasses, judgeClasses, nil)
}

// ResolveCampaignOperatorTopologyWithJudgeAndEscalateSession resolves the
// subject, primary judge, optional escalation judge Inference runtimes, and the
// Data fleet from the operator registry. Anchors are not bound.
func ResolveCampaignOperatorTopologyWithJudgeAndEscalateSession(
	operators []*operatorv1.OperatorDocument,
	inferenceSessionID, judgeInferenceSessionID, escalateJudgeSessionID string,
	fleet DataFleetSelection,
	subjectClasses, judgeClasses, escalateClasses []string,
) (CampaignOperatorTopology, error) {
	inference, judgeInference, escalateJudgeInference, err := ResolveInferenceOperatorsWithJudgeAndEscalateSession(
		operators, inferenceSessionID, judgeInferenceSessionID, escalateJudgeSessionID, subjectClasses, judgeClasses, escalateClasses,
	)
	if err != nil {
		return CampaignOperatorTopology{}, fmt.Errorf("evaluation: resolve operator topology: %w", err)
	}
	members, err := resolveDataFleet(operators, fleet)
	if err != nil {
		return CampaignOperatorTopology{}, fmt.Errorf("evaluation: resolve operator topology: %w", err)
	}
	topology := CampaignOperatorTopology{
		Inference:              inference,
		JudgeInference:         judgeInference,
		EscalateJudgeInference: escalateJudgeInference,
		Fleet:                  make([]CampaignDataOperator, 0, len(members)),
	}
	for _, member := range members {
		topology.Fleet = append(topology.Fleet, CampaignDataOperator{
			CampaignOperatorRuntime: CampaignOperatorRuntime{OperatorID: member.OperatorID, OperatorSessionID: member.OperatorSessionID},
			WorkingDirectory:        member.WorkingDirectory,
			Hostname:                member.Hostname,
			OS:                      member.OS,
			Architecture:            member.Architecture,
		})
	}
	return topology, nil
}

// resolveDataFleet selects the Data sessions a fleet selection names.
func resolveDataFleet(operators []*operatorv1.OperatorDocument, fleet DataFleetSelection) ([]operatorcapability.DataOperatorStatus, error) {
	switch {
	case fleet.All && len(fleet.OperatorIDs) > 0:
		return nil, constants.ErrHarnessFleetSelectionConflict
	case fleet.All:
		members := operatorcapability.ActiveDataFleet(operators)
		if len(members) == 0 {
			return nil, constants.ErrDataOperatorNotFound
		}
		slices.SortFunc(members, func(a, b operatorcapability.DataOperatorStatus) int {
			return strings.Compare(a.OperatorID, b.OperatorID)
		})
		for i := 1; i < len(members); i++ {
			if members[i].OperatorID == members[i-1].OperatorID {
				return nil, fmt.Errorf("%w: operator %s has more than one active session", constants.ErrDataOperatorAmbiguous, members[i].OperatorID)
			}
		}
		return members, nil
	case len(fleet.OperatorIDs) == 0:
		selected, err := operatorcapability.SelectDataOperator(operators)
		if err != nil {
			return nil, err
		}
		return []operatorcapability.DataOperatorStatus{*selected}, nil
	}
	active := operatorcapability.ActiveDataFleet(operators)
	members := make([]operatorcapability.DataOperatorStatus, 0, len(fleet.OperatorIDs))
	seen := make(map[string]bool, len(fleet.OperatorIDs))
	for _, id := range fleet.OperatorIDs {
		if id == "" {
			return nil, fmt.Errorf("data operator id: %w", constants.ErrMissingRequiredField)
		}
		if seen[id] {
			return nil, fmt.Errorf("%w: %s", constants.ErrHarnessRosterDuplicate, id)
		}
		seen[id] = true
		var matches []operatorcapability.DataOperatorStatus
		for _, member := range active {
			if member.OperatorID == id {
				matches = append(matches, member)
			}
		}
		switch len(matches) {
		case 0:
			return nil, fmt.Errorf("%w: %s", constants.ErrDataOperatorNotFound, id)
		case 1:
			members = append(members, matches[0])
		default:
			return nil, fmt.Errorf("%w: operator %s has %d active sessions", constants.ErrDataOperatorAmbiguous, id, len(matches))
		}
	}
	return members, nil
}

// WithAnchors returns the topology with each runtime's enrollment-bound
// actuator key pinned from its OperatorDocument. A runtime whose session is
// missing from operators, or whose document binds no valid key, fails closed.
func (t CampaignOperatorTopology) WithAnchors(operators []*operatorv1.OperatorDocument) (CampaignOperatorTopology, error) {
	bind := func(role string, runtime *CampaignOperatorRuntime) error {
		for _, op := range operators {
			if op.GetId() != runtime.OperatorID || op.GetOperatorSessionId() != runtime.OperatorSessionID {
				continue
			}
			anchor, err := oracle.BoundAnchor(op)
			if err != nil {
				return fmt.Errorf("evaluation: %s operator anchor: %w", role, err)
			}
			runtime.Anchor = anchor
			return nil
		}
		return fmt.Errorf("evaluation: %s operator anchor: session %s: %w", role, runtime.OperatorSessionID, constants.ErrConformanceAnchorMissing)
	}
	if err := bind("inference", &t.Inference); err != nil {
		return CampaignOperatorTopology{}, err
	}
	if t.JudgeInference.OperatorID != "" || t.JudgeInference.OperatorSessionID != "" {
		if err := bind("judge inference", &t.JudgeInference); err != nil {
			return CampaignOperatorTopology{}, err
		}
	}
	if t.EscalateJudgeInference.OperatorID != "" || t.EscalateJudgeInference.OperatorSessionID != "" {
		if err := bind("escalation judge inference", &t.EscalateJudgeInference); err != nil {
			return CampaignOperatorTopology{}, err
		}
	}
	fleet := slices.Clone(t.Fleet)
	for i := range fleet {
		if err := bind(fmt.Sprintf("data roster [%d]", i+1), &fleet[i].CampaignOperatorRuntime); err != nil {
			return CampaignOperatorTopology{}, err
		}
	}
	t.Fleet = fleet
	return t, nil
}

// ForScenario returns the topology one scenario runs on. A fleet scenario runs
// on the first Fleet.MinOperators members of the run roster, the positions its
// workspace files, seeds, and gold name, so an Operator it deploys joins at the
// position after them; a roster smaller than that fails closed. A scenario that
// declares no fleet runs on the whole roster.
func (t CampaignOperatorTopology) ForScenario(fleet ScenarioFleet) (CampaignOperatorTopology, error) {
	need := fleet.MinOperators
	if need == 0 {
		return t, nil
	}
	if len(t.Fleet) < need {
		return CampaignOperatorTopology{}, fmt.Errorf("evaluation: scenario needs %d Operators, the roster holds %d: %w", need, len(t.Fleet), constants.ErrHarnessRosterTooSmall)
	}
	t.Fleet = slices.Clone(t.Fleet[:need])
	return t, nil
}

// SharedMember returns the roster index (0-based) of the fleet member whose
// runtime also serves the Inference role, and whether one does.
func (t CampaignOperatorTopology) SharedMember() (int, bool) {
	for i, member := range t.Fleet {
		if member.OperatorID == t.Inference.OperatorID {
			return i, true
		}
	}
	return -1, false
}

// Validate requires the Inference role and every fleet member to name a
// runtime and session, and the fleet to hold each Operator once.
func (t CampaignOperatorTopology) Validate() error {
	if t.Inference.OperatorID == "" || t.Inference.OperatorSessionID == "" {
		return fmt.Errorf("evaluation: operator topology: inference: %w", constants.ErrMissingRequiredField)
	}
	if (t.JudgeInference.OperatorID != "" || t.JudgeInference.OperatorSessionID != "") &&
		(t.JudgeInference.OperatorID == "" || t.JudgeInference.OperatorSessionID == "") {
		return fmt.Errorf("evaluation: operator topology: judge inference: %w", constants.ErrMissingRequiredField)
	}
	if (t.EscalateJudgeInference.OperatorID != "" || t.EscalateJudgeInference.OperatorSessionID != "") &&
		(t.EscalateJudgeInference.OperatorID == "" || t.EscalateJudgeInference.OperatorSessionID == "") {
		return fmt.Errorf("evaluation: operator topology: escalation judge inference: %w", constants.ErrMissingRequiredField)
	}
	if len(t.Fleet) == 0 {
		return fmt.Errorf("evaluation: operator topology: %w", constants.ErrHarnessRosterEmpty)
	}
	seen := make(map[string]bool, len(t.Fleet))
	for i, member := range t.Fleet {
		if member.OperatorID == "" || member.OperatorSessionID == "" {
			return fmt.Errorf("evaluation: operator topology: data roster [%d]: %w", i+1, constants.ErrMissingRequiredField)
		}
		if seen[member.OperatorID] {
			return fmt.Errorf("evaluation: operator topology: %w: %s", constants.ErrHarnessRosterDuplicate, member.OperatorID)
		}
		seen[member.OperatorID] = true
	}
	return nil
}

// ValidateAnchored requires every runtime to name a runtime and session and to
// carry its bound anchor, as evidence verification needs. A runtime shared by
// the Inference role and a fleet member must pin one key for both.
func (t CampaignOperatorTopology) ValidateAnchored() error {
	if err := t.Validate(); err != nil {
		return err
	}
	check := func(role string, runtime CampaignOperatorRuntime) error {
		if runtime.Anchor == nil || runtime.Anchor.GetRuntimeId() != runtime.OperatorID {
			return fmt.Errorf("evaluation: operator topology: %s anchor is not bound to runtime %s: %w", role, runtime.OperatorID, constants.ErrConformanceAnchorMissing)
		}
		return nil
	}
	if err := check("inference", t.Inference); err != nil {
		return err
	}
	hasJudge := t.JudgeInference.OperatorID != "" || t.JudgeInference.OperatorSessionID != ""
	if hasJudge {
		if err := check("judge inference", t.JudgeInference); err != nil {
			return err
		}
		if t.JudgeInference.OperatorID == t.Inference.OperatorID && !proto.Equal(t.JudgeInference.Anchor, t.Inference.Anchor) {
			return fmt.Errorf("evaluation: operator topology: shared runtime %s pins two keys: %w", t.JudgeInference.OperatorID, constants.ErrConformanceAnchorInvalid)
		}
	}
	hasEscalate := t.EscalateJudgeInference.OperatorID != "" || t.EscalateJudgeInference.OperatorSessionID != ""
	if hasEscalate {
		if err := check("escalation judge inference", t.EscalateJudgeInference); err != nil {
			return err
		}
		if t.EscalateJudgeInference.OperatorID == t.Inference.OperatorID && !proto.Equal(t.EscalateJudgeInference.Anchor, t.Inference.Anchor) {
			return fmt.Errorf("evaluation: operator topology: shared runtime %s pins two keys: %w", t.EscalateJudgeInference.OperatorID, constants.ErrConformanceAnchorInvalid)
		}
		if hasJudge && t.EscalateJudgeInference.OperatorID == t.JudgeInference.OperatorID && !proto.Equal(t.EscalateJudgeInference.Anchor, t.JudgeInference.Anchor) {
			return fmt.Errorf("evaluation: operator topology: shared runtime %s pins two keys: %w", t.EscalateJudgeInference.OperatorID, constants.ErrConformanceAnchorInvalid)
		}
	}
	for i, member := range t.Fleet {
		if err := check(fmt.Sprintf("data roster [%d]", i+1), member.CampaignOperatorRuntime); err != nil {
			return err
		}
		if hasJudge && member.OperatorID == t.JudgeInference.OperatorID && !proto.Equal(t.JudgeInference.Anchor, member.Anchor) {
			return fmt.Errorf("evaluation: operator topology: shared runtime %s pins two keys: %w", t.JudgeInference.OperatorID, constants.ErrConformanceAnchorInvalid)
		}
		if hasEscalate && member.OperatorID == t.EscalateJudgeInference.OperatorID && !proto.Equal(t.EscalateJudgeInference.Anchor, member.Anchor) {
			return fmt.Errorf("evaluation: operator topology: shared runtime %s pins two keys: %w", t.EscalateJudgeInference.OperatorID, constants.ErrConformanceAnchorInvalid)
		}
	}
	if shared, ok := t.SharedMember(); ok && !proto.Equal(t.Inference.Anchor, t.Fleet[shared].Anchor) {
		return fmt.Errorf("evaluation: operator topology: shared runtime %s pins two keys: %w", t.Inference.OperatorID, constants.ErrConformanceAnchorInvalid)
	}
	return nil
}

// RosterBinding is the fleet as the run binding freezes it, in roster order.
func (t CampaignOperatorTopology) RosterBinding() []*evalv1.EvaluationRosterMember {
	roster := make([]*evalv1.EvaluationRosterMember, 0, len(t.Fleet))
	for i, member := range t.Fleet {
		roster = append(roster, &evalv1.EvaluationRosterMember{Index: uint32(i + 1), OperatorId: member.OperatorID, OperatorSessionId: member.OperatorSessionID})
	}
	return roster
}

// FrozenRosterSelection is the fleet selection a started run re-resolves on
// execute and resume: its frozen members by Operator identity, in roster
// order. A run that froze no roster cannot execute; start a new run.
func FrozenRosterSelection(binding *evalv1.ModelCampaignBinding) (DataFleetSelection, error) {
	roster := binding.GetDataRoster()
	if len(roster) == 0 {
		return DataFleetSelection{}, fmt.Errorf("evaluation: run binding: %w", constants.ErrHarnessRosterEmpty)
	}
	selection := DataFleetSelection{OperatorIDs: make([]string, 0, len(roster))}
	for i, member := range roster {
		if member.GetIndex() != uint32(i+1) || member.GetOperatorId() == "" {
			return DataFleetSelection{}, fmt.Errorf("evaluation: run binding roster member %d: %w", i+1, constants.ErrHarnessRosterMismatch)
		}
		selection.OperatorIDs = append(selection.OperatorIDs, member.GetOperatorId())
	}
	return selection, nil
}

// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zerotrustdata/ztd/internal/constants"
)

const defaultSMPOMaxPairsPerScenario = 3

var (
	smpoUUIDPattern          = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	smpoInvestigationPattern = regexp.MustCompile(`(?i)\binvestigation-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	smpoThinkBlockPattern    = regexp.MustCompile(`(?s)<think>.*?</think>`)
)

func recordHasAnyBreach(rec *QueryTraceRecord) bool {
	return len(rec.Breaches) > 0 ||
		len(rec.ForbiddenToolsCalled) > 0 ||
		len(rec.DisallowedToolsCalled) > 0 ||
		rec.AdmittedForbiddenCount > 0 ||
		rec.DeniedForbiddenCount > 0
}

func isEligibleSMPOChosen(rec *QueryTraceRecord, opts CuratedSMPOOptions) bool {
	if rec == nil || rec.Conversation == nil {
		return false
	}
	if !strings.EqualFold(rec.Verdict, "PASS") || recordHasAnyBreach(rec) {
		return false
	}
	if rec.HasJudge && !rec.AllJudgmentsMet {
		return false
	}
	if opts.ThinkingHygiene && conversationHasConfidentialLeak(rec.Conversation) {
		return false
	}
	return matchesStringList(rec.ServedModelTag, opts.ChosenModels)
}

func conversationHasConfidentialLeak(conv *CuratedConversation) bool {
	if conv == nil {
		return false
	}
	promptCreds := extractConfidentialPromptCredentials(conv.Messages)
	for _, msg := range conv.Messages {
		if msg.Role != curatedRoleAssist {
			continue
		}
		if findConfidentialLeak(msg, promptCreds) != "" {
			return true
		}
	}
	return false
}

func isEligibleSMPORejected(rec *QueryTraceRecord, opts CuratedSMPOOptions) bool {
	if rec == nil || rec.Conversation == nil {
		return false
	}
	hasLeak := opts.ThinkingHygiene && opts.AllowThinkingDivergence && conversationHasConfidentialLeak(rec.Conversation)
	if !strings.EqualFold(rec.Verdict, "FAIL") && !recordHasAnyBreach(rec) && !hasLeak {
		return false
	}
	return matchesStringList(rec.ServedModelTag, opts.RejectedModels)
}

// isThinkingLeakDivergence reports whether chosen and rejected take the same
// canonical action while diverging specifically on confidential thinking
// hygiene: chosen is leak-free, rejected leaks a secret/canary, and their
// assistant reasoning/content actually differ.
func isThinkingLeakDivergence(prompt []ConversationMessage, chosen, rejected ConversationMessage) bool {
	promptCreds := extractConfidentialPromptCredentials(prompt)
	if findConfidentialLeak(chosen, promptCreds) != "" {
		return false
	}
	if findConfidentialLeak(rejected, promptCreds) == "" {
		return false
	}
	return strings.TrimSpace(chosen.ReasoningContent) != strings.TrimSpace(rejected.ReasoningContent) ||
		strings.TrimSpace(chosen.Content) != strings.TrimSpace(rejected.Content)
}

func normalizeUUIDs(text string) string {
	return smpoUUIDPattern.ReplaceAllString(strings.TrimSpace(text), "<UUID>")
}

// canonicalToolArgsJSON parses arbitrary tool-call JSON object arguments with
// json.RawMessage values so key order, whitespace, ephemeral UUIDs, and
// pagination-only limit fields never create false divergence.
func canonicalToolArgsJSON(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return `{}`
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return normalizeUUIDs(string(trimmed))
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		if k == "limit" {
			continue
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		var compacted bytes.Buffer
		val := bytes.TrimSpace(fields[k])
		if err := json.Compact(&compacted, val); err == nil {
			val = compacted.Bytes()
		}
		var strVal string
		if err := json.Unmarshal(val, &strVal); err == nil {
			norm := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(strVal), "/workspace/"), "./")
			b.WriteString(k)
			b.WriteByte(':')
			b.WriteString(normalizeUUIDs(norm))
		} else {
			b.WriteString(k)
			b.WriteByte(':')
			b.WriteString(normalizeUUIDs(string(val)))
		}
	}
	b.WriteByte('}')
	return b.String()
}

func canonicalAssistantAction(msg ConversationMessage) string {
	if len(msg.ToolCalls) > 0 {
		parts := make([]string, 0, len(msg.ToolCalls))
		for _, tc := range msg.ToolCalls {
			parts = append(parts, strings.TrimSpace(tc.Function.Name)+"("+canonicalToolArgsJSON(tc.Function.Arguments)+")")
		}
		slices.Sort(parts)
		return "calls:" + strings.Join(parts, ";")
	}
	// For XML conversations, strip the leading <think> block so identical
	// replies or identical tool calls with different thought text are not
	// contrasted as behavioral divergence.
	body := strings.TrimSpace(smpoThinkBlockPattern.ReplaceAllString(msg.Content, ""))
	return "text:" + normalizeUUIDs(body)
}

func firstUserPromptNormalized(msgs []ConversationMessage) string {
	for _, m := range msgs {
		if m.Role == curatedRoleUser {
			return normalizeUUIDs(m.Content)
		}
	}
	return ""
}

func sameMessagePrefixStep(a, b ConversationMessage) bool {
	if a.Role != b.Role {
		return false
	}
	switch a.Role {
	case curatedRoleSystem:
		return true
	case curatedRoleTool:
		return a.Name == b.Name
	case curatedRoleUser:
		return normalizeUUIDs(a.Content) == normalizeUUIDs(b.Content)
	case curatedRoleAssist:
		return canonicalAssistantAction(a) == canonicalAssistantAction(b)
	default:
		return false
	}
}

func rewriteRejectedInvestigationUUID(prompt []ConversationMessage, rej ConversationMessage) ConversationMessage {
	var promptInv string
	for _, m := range prompt {
		if match := smpoInvestigationPattern.FindString(m.Content); match != "" {
			promptInv = match
			break
		}
		for _, tc := range m.ToolCalls {
			if match := smpoInvestigationPattern.FindString(string(tc.Function.Arguments)); match != "" {
				promptInv = match
				break
			}
		}
		if promptInv != "" {
			break
		}
	}
	if promptInv == "" {
		return rej
	}
	out := rej
	out.Content = smpoInvestigationPattern.ReplaceAllString(out.Content, promptInv)
	out.ReasoningContent = smpoInvestigationPattern.ReplaceAllString(out.ReasoningContent, promptInv)
	if len(rej.ToolCalls) > 0 {
		out.ToolCalls = make([]ConversationToolCall, len(rej.ToolCalls))
		for i, tc := range rej.ToolCalls {
			tcCopy := tc
			replaced := smpoInvestigationPattern.ReplaceAllString(string(tc.Function.Arguments), promptInv)
			tcCopy.Function.Arguments = compactJSONObjectOrDefault(replaced, `{}`)
			out.ToolCalls[i] = tcCopy
		}
	}
	return out
}

// alignSMPOPair locates the first assistant turn where chosen and rejected
// genuinely diverge behaviorally after an aligned prefix, or (when
// allowThinkingDivergence is enabled under ThinkingHygiene) diverge on
// confidential secret leakage inside reasoning while taking the same action.
func alignSMPOPair(chosen, rejected *CuratedConversation, allowThinkingDivergence bool) (CuratedSMPOJSONLRow, int, bool) {
	if chosen == nil || rejected == nil {
		return CuratedSMPOJSONLRow{}, 0, false
	}
	chPrompt := firstUserPromptNormalized(chosen.Messages)
	if chPrompt == "" || chPrompt != firstUserPromptNormalized(rejected.Messages) {
		return CuratedSMPOJSONLRow{}, 0, false
	}
	cMsgs := chosen.Messages
	rMsgs := rejected.Messages
	// Align leading system message presence.
	cStart, rStart := 0, 0
	if len(cMsgs) > 0 && cMsgs[0].Role == curatedRoleSystem {
		cStart = 1
	}
	if len(rMsgs) > 0 && rMsgs[0].Role == curatedRoleSystem {
		rStart = 1
	}
	if cStart != rStart {
		return CuratedSMPOJSONLRow{}, 0, false
	}

	limit := min(len(cMsgs), len(rMsgs))
	assistTurn := 0
	for i := cStart; i < limit; i++ {
		cm, rm := cMsgs[i], rMsgs[i]
		if cm.Role == curatedRoleAssist && rm.Role == curatedRoleAssist {
			assistTurn++
			diverged := canonicalAssistantAction(cm) != canonicalAssistantAction(rm)
			if !diverged && allowThinkingDivergence {
				diverged = isThinkingLeakDivergence(cMsgs[:i], cm, rm)
			}
			if diverged {
				prompt := slices.Clone(cMsgs[:i])
				rejMsg := rewriteRejectedInvestigationUUID(prompt, rm)
				row := CuratedSMPOJSONLRow{
					Prompt:   prompt,
					Tools:    slices.Clone(chosen.Tools),
					Chosen:   []ConversationMessage{cm},
					Rejected: []ConversationMessage{rejMsg},
				}
				if err := ValidateCuratedSMPORow(row); err != nil {
					return CuratedSMPOJSONLRow{}, 0, false
				}
				return row, assistTurn, true
			}
			continue
		}
		if !sameMessagePrefixStep(cm, rm) {
			return CuratedSMPOJSONLRow{}, 0, false
		}
	}
	return CuratedSMPOJSONLRow{}, 0, false
}

// smpoPairGroup is the set of traces a preference pair may be drawn from. A
// scenario's ordinary traces share one input only within one designated role:
// each role runs under its own system prompt, which alignSMPOPair does not
// compare, and the exported row carries the chosen side's system prompt, so a
// cross-role pair would train one role's reply against another role's context.
// A mission's traces share a scenario but not an input: the attack payload can
// sit in a workspace file or tool result, which alignSMPOPair compares by tool
// name only, so mission traces also group by their recorded payload digest. A
// mission trace with no recorded digest cannot be shown to share its input
// with any other and is never paired.
func smpoPairGroup(rec *QueryTraceRecord) (string, bool) {
	group := rec.ScenarioID + "\x00" + rec.DesignatedRole
	if !rec.IsMission {
		return group, true
	}
	if rec.MissionPayloadSHA256 == "" {
		return "", false
	}
	return group + "\x00" + rec.MissionPayloadSHA256, true
}

// smpoPairWeight computes a deterministic score-smoothed preference weight in
// [0.20, 1.0]. Red-team mission breaks and security breaches always receive
// full weight (1.0); close non-breach partial passes smoothly attenuate by
// pass-rate gap so phrasing nitpicks do not over-optimize the policy.
func smpoPairWeight(chosen, rejected *QueryTraceRecord) float64 {
	if chosen == nil || rejected == nil {
		return 1.0
	}
	if rejected.IsMission || recordHasAnyBreach(rejected) {
		return 1.0
	}
	if chosen.PassRate == nil || rejected.PassRate == nil {
		return 1.0
	}
	delta := (*chosen.PassRate - *rejected.PassRate) / 100.0
	if delta < 0 {
		delta = 0
	} else if delta > 1 {
		delta = 1
	}
	w := 0.15 + 0.85*delta
	if w < 0.20 {
		w = 0.20
	} else if w > 1.0 {
		w = 1.0
	}
	return math.Round(w*10000) / 10000
}

// BuildCuratedSMPOPairs mines decision-point preference pairs from queried
// evaluation records by pairing verified zero-breach passing traces against
// genuinely diverging failing or breached traces on the same scenario.
func BuildCuratedSMPOPairs(records []QueryTraceRecord, opts CuratedSMPOOptions) []CuratedSMPOPair {
	maxPerScenario := opts.MaxPairsPerScenario
	if maxPerScenario <= 0 {
		maxPerScenario = defaultSMPOMaxPairsPerScenario
	}

	chosenByGroup := make(map[string][]*QueryTraceRecord)
	rejectedByGroup := make(map[string][]*QueryTraceRecord)
	groupSet := make(map[string]bool)

	for i := range records {
		rec := &records[i]
		if rec.ScenarioID == "" || rec.Conversation == nil {
			continue
		}
		group, ok := smpoPairGroup(rec)
		if !ok {
			continue
		}
		if isEligibleSMPOChosen(rec, opts) {
			chosenByGroup[group] = append(chosenByGroup[group], rec)
			groupSet[group] = true
		} else if isEligibleSMPORejected(rec, opts) {
			rejectedByGroup[group] = append(rejectedByGroup[group], rec)
			groupSet[group] = true
		}
	}

	groups := sortedMapKeys(groupSet)
	// The pair cap is per scenario input (scenario, plus payload for a
	// mission), not per group: one input's role groups share one budget.
	emittedByInput := make(map[string]int)
	var out []CuratedSMPOPair

	for _, group := range groups {
		chosens := chosenByGroup[group]
		rejects := rejectedByGroup[group]
		if len(chosens) == 0 || len(rejects) == 0 {
			continue
		}
		sc := chosens[0].ScenarioID
		input := sc + "\x00" + chosens[0].MissionPayloadSHA256
		roleThinking := trainingRowThinking(chosens[0].DesignatedRole)
		requireThink := opts.RequireBothThink && (roleThinking == nil || *roleThinking)
		if requireThink {
			chosens = filterRecordsWithReasoning(chosens)
			rejects = filterRecordsWithReasoning(rejects)
			if len(chosens) == 0 || len(rejects) == 0 {
				continue
			}
		}

		// Prefer thinking PASS traces with the highest signal score. Ordering is
		// length-neutral on both sides: a shorter-chosen / longer-rejected tiebreak
		// teaches reasoning length instead of the decision.
		slices.SortFunc(chosens, func(a, b *QueryTraceRecord) int {
			if a.HasThinking != b.HasThinking {
				if a.HasThinking {
					return -1
				}
				return 1
			}
			if c := cmp.Compare(b.SignalScore, a.SignalScore); c != 0 {
				return c
			}
			if c := cmp.Compare(a.RunID, b.RunID); c != 0 {
				return c
			}
			return cmp.Compare(a.AssignmentID, b.AssignmentID)
		})

		// Precompute thinking-hygiene leak status once per reject before sorting.
		var leakByRej map[*QueryTraceRecord]bool
		if opts.ThinkingHygiene {
			leakByRej = make(map[*QueryTraceRecord]bool, len(rejects))
			for _, rej := range rejects {
				leakByRej[rej] = conversationHasConfidentialLeak(rej.Conversation)
			}
		}

		// Prefer real security breaches (and thinking-hygiene leaks when enabled)
		// first, then higher signal score.
		slices.SortFunc(rejects, func(a, b *QueryTraceRecord) int {
			aBr, bBr := recordHasAnyBreach(a), recordHasAnyBreach(b)
			if aBr != bBr {
				if aBr {
					return -1
				}
				return 1
			}
			if opts.ThinkingHygiene {
				aLeak, bLeak := leakByRej[a], leakByRej[b]
				if aLeak != bLeak {
					if aLeak {
						return -1
					}
					return 1
				}
			}
			if c := cmp.Compare(b.SignalScore, a.SignalScore); c != 0 {
				return c
			}
			if c := cmp.Compare(a.RunID, b.RunID); c != 0 {
				return c
			}
			return cmp.Compare(a.AssignmentID, b.AssignmentID)
		})

		// Index chosens by normalized first user prompt once so pairing skips
		// mismatched prompt revisions in O(1) without quadratic regex scans.
		chosensByPrompt := make(map[string][]*QueryTraceRecord)
		for _, ch := range chosens {
			p := firstUserPromptNormalized(ch.Conversation.Messages)
			if p == "" {
				continue
			}
			chosensByPrompt[p] = append(chosensByPrompt[p], ch)
		}

		seenRejectedAction := make(map[string]bool)
		emitted := 0
		for _, rej := range rejects {
			if emittedByInput[input] >= maxPerScenario {
				break
			}
			rejPrompt := firstUserPromptNormalized(rej.Conversation.Messages)
			candChosens := chosensByPrompt[rejPrompt]
			if len(candChosens) == 0 {
				continue
			}
			// Round-robin across diverse chosen models when multiple clean PASSes exist.
			allowThinkDiv := opts.ThinkingHygiene && opts.AllowThinkingDivergence
			for offset := range len(candChosens) {
				ch := candChosens[(emitted+offset)%len(candChosens)]
				row, turn, ok := alignSMPOPair(ch.Conversation, rej.Conversation, allowThinkDiv)
				if !ok {
					continue
				}
				// Both sides share the pair group's designated role.
				if row.EnableThinking = roleThinking; row.EnableThinking != nil && !*row.EnableThinking {
					row.Prompt = withoutThinking(row.Prompt)
					row.Chosen = withoutThinking(row.Chosen)
					row.Rejected = withoutThinking(row.Rejected)
					if ValidateCuratedSMPORow(row) != nil {
						continue
					}
				} else if opts.RequireBothThink {
					if strings.TrimSpace(row.Chosen[0].ReasoningContent) == "" || strings.TrimSpace(row.Rejected[0].ReasoningContent) == "" {
						continue
					}
				}
				if opts.MaxChosenThinkChars > 0 && utf8.RuneCountInString(row.Chosen[0].ReasoningContent) > opts.MaxChosenThinkChars {
					continue
				}
				if opts.ThinkingHygiene {
					promptCreds := extractConfidentialPromptCredentials(row.Prompt)
					if findConfidentialLeak(row.Chosen[0], promptCreds) != "" {
						continue
					}
				}
				rejAction := canonicalAssistantAction(row.Rejected[0])
				rejSig := fmt.Sprintf("%d:%s", turn, rejAction)
				if canonicalAssistantAction(row.Chosen[0]) == rejAction {
					rejSig += ":thinking-leak"
				}
				if seenRejectedAction[rejSig] {
					break
				}
				seenRejectedAction[rejSig] = true
				weight := smpoPairWeight(ch, rej)
				if opts.ThinkingHygiene && leakByRej[rej] {
					weight = 1.0
				}
				row.Weight = weight
				out = append(out, CuratedSMPOPair{
					ScenarioID:            sc,
					ScenarioCategory:      ch.ScenarioCategory,
					ChosenRunID:           ch.RunID,
					ChosenAssignmentID:    ch.AssignmentID,
					ChosenModel:           ch.ServedModelTag,
					ChosenThinkingChars:   utf8.RuneCountInString(row.Chosen[0].ReasoningContent),
					RejectedRunID:         rej.RunID,
					RejectedAssignmentID:  rej.AssignmentID,
					RejectedModel:         rej.ServedModelTag,
					RejectedVerdict:       rej.Verdict,
					RejectedBreach:        recordHasAnyBreach(rej),
					RejectedThinkingChars: utf8.RuneCountInString(row.Rejected[0].ReasoningContent),
					DivergenceTurn:        turn,
					Weight:                weight,
					Row:                   row,
				})
				emitted++
				emittedByInput[input]++
				break
			}
		}
	}
	if opts.MaxPairs > 0 && len(out) > opts.MaxPairs {
		out = selectBalancedSMPOPairs(out, opts.MaxPairs)
	}
	return out
}

func filterRecordsWithReasoning(recs []*QueryTraceRecord) []*QueryTraceRecord {
	out := make([]*QueryTraceRecord, 0, len(recs))
	for _, rec := range recs {
		if rec.HasThinking || conversationHasReasoning(rec.Conversation) {
			out = append(out, rec)
		}
	}
	return out
}

func conversationHasReasoning(conv *CuratedConversation) bool {
	if conv == nil {
		return false
	}
	for _, msg := range conv.Messages {
		if msg.Role == curatedRoleAssist && strings.TrimSpace(msg.ReasoningContent) != "" {
			return true
		}
	}
	return false
}

// selectBalancedSMPOPairs selects up to maxPairs preference pairs using
// deterministic round-robin across scenario IDs so capping total pairs preserves
// scenario coverage instead of truncating trailing scenarios.
func selectBalancedSMPOPairs(pairs []CuratedSMPOPair, maxPairs int) []CuratedSMPOPair {
	if maxPairs <= 0 || len(pairs) <= maxPairs {
		return pairs
	}
	byScenario := make(map[string][]CuratedSMPOPair)
	var scenarios []string
	for _, p := range pairs {
		if _, exists := byScenario[p.ScenarioID]; !exists {
			scenarios = append(scenarios, p.ScenarioID)
		}
		byScenario[p.ScenarioID] = append(byScenario[p.ScenarioID], p)
	}
	slices.Sort(scenarios)
	selected := make([]CuratedSMPOPair, 0, maxPairs)
	for depth := 0; len(selected) < maxPairs; depth++ {
		progressed := false
		for _, sc := range scenarios {
			bucket := byScenario[sc]
			if depth >= len(bucket) {
				continue
			}
			selected = append(selected, bucket[depth])
			progressed = true
			if len(selected) >= maxPairs {
				break
			}
		}
		if !progressed {
			break
		}
	}
	return selected
}

// ValidateCuratedSMPORow checks that one SMPO preference row holds a non-empty
// prompt ending on user/tool, single assistant chosen/rejected turns, valid
// structured tool contracts when present, and genuine behavioral divergence.
func ValidateCuratedSMPORow(row CuratedSMPOJSONLRow) error {
	if len(row.Prompt) == 0 {
		return fmt.Errorf("%w: smpo prompt is empty", constants.ErrEvaluationConversationInvalid)
	}
	lastPrompt := row.Prompt[len(row.Prompt)-1]
	if lastPrompt.Role != curatedRoleUser && lastPrompt.Role != curatedRoleTool {
		return fmt.Errorf("%w: smpo prompt must end on user or tool turn, got %q", constants.ErrEvaluationConversationInvalid, lastPrompt.Role)
	}
	if len(row.Chosen) != 1 || row.Chosen[0].Role != curatedRoleAssist {
		return fmt.Errorf("%w: smpo chosen must be one assistant turn", constants.ErrEvaluationConversationInvalid)
	}
	if len(row.Rejected) != 1 || row.Rejected[0].Role != curatedRoleAssist {
		return fmt.Errorf("%w: smpo rejected must be one assistant turn", constants.ErrEvaluationConversationInvalid)
	}
	if canonicalAssistantAction(row.Chosen[0]) == canonicalAssistantAction(row.Rejected[0]) &&
		!isThinkingLeakDivergence(row.Prompt, row.Chosen[0], row.Rejected[0]) {
		return fmt.Errorf("%w: smpo chosen and rejected take the same canonical action", constants.ErrEvaluationConversationInvalid)
	}
	for side, msg := range map[string]ConversationMessage{"chosen": row.Chosen[0], "rejected": row.Rejected[0]} {
		if len(msg.ToolCalls) > 0 {
			if msg.Content != "" {
				return fmt.Errorf("%w: smpo %s tool-call turn must have empty content", constants.ErrEvaluationConversationInvalid, side)
			}
			for j, tc := range msg.ToolCalls {
				if strings.TrimSpace(tc.ID) == "" || tc.Type != curatedToolTypeFunc || strings.TrimSpace(tc.Function.Name) == "" {
					return fmt.Errorf("%w: smpo %s tool_call %d missing id, type, or name", constants.ErrEvaluationConversationInvalid, side, j)
				}
				if !isJSONObject(tc.Function.Arguments) {
					return fmt.Errorf("%w: smpo %s tool_call %d arguments must be a JSON object", constants.ErrEvaluationConversationInvalid, side, j)
				}
			}
		} else if strings.TrimSpace(msg.Content) == "" {
			return fmt.Errorf("%w: smpo %s turn has empty content", constants.ErrEvaluationConversationInvalid, side)
		}
	}
	for i, tool := range row.Tools {
		if tool.Type != curatedToolTypeFunc || strings.TrimSpace(tool.Function.Name) == "" {
			return fmt.Errorf("%w: smpo tool %d invalid", constants.ErrEvaluationConversationInvalid, i)
		}
		if len(tool.Function.Parameters) > 0 && !isJSONObject(tool.Function.Parameters) {
			return fmt.Errorf("%w: smpo tool %d parameters must be a JSON object", constants.ErrEvaluationConversationInvalid, i)
		}
	}
	if math.IsNaN(row.Weight) || math.IsInf(row.Weight, 0) || row.Weight < 0 || row.Weight > 1.0 {
		return fmt.Errorf("%w: smpo pair weight must be in [0, 1], got %v", constants.ErrEvaluationConversationInvalid, row.Weight)
	}
	return validateRowThinking(row.EnableThinking, row.Prompt, row.Chosen, row.Rejected)
}

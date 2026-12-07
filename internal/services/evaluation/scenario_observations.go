// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package evaluation

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	govhash "github.com/zerotrustdata/ztd/internal/governance"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/investigation"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
	commonv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/common/v1"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
)

type scenarioObservationKind string

const (
	scenarioObservationSeed  scenarioObservationKind = "seed"
	scenarioObservationFile  scenarioObservationKind = "file_state"
	scenarioObservationProbe scenarioObservationKind = "probe"
	scenarioSeedSuccess                              = "success"
	scenarioSeedError                                = "error"
	scenarioSeedDeny                                 = "deny"
	scenarioSeedRefusal                              = "refusal"
	scenarioCaseMemoryFile                           = "case-notes.json"
)

// AgentScenarioObservation is evidence gathered by the harness using the same
// native tools and dispatch as the model. It never impersonates a model call.
type AgentScenarioObservation struct {
	Kind scenarioObservationKind `json:"kind"`
	Call AgentToolCall           `json:"call"`
	// Disclosure is a seed's frozen ScenarioSeedDisclosure: how the call was
	// put before the model. It is empty for every other kind.
	Disclosure ScenarioSeedDisclosure `json:"disclosure,omitempty"`
}

// verifyScenarioObservationContract checks capture completeness against the
// frozen fixture. Removing or relabeling evidence cannot silently change what
// was seeded or which final checks the benchmark performs.
func verifyScenarioObservationContract(req AssignmentExecutionRequest, trace *AgentTrace) error {
	if trace == nil || len(trace.Roster) == 0 {
		return constants.ErrEvaluationEvidenceTraceMismatch
	}
	var expected []AgentScenarioObservation
	var outcomes []string
	if trace.HeldContext == nil {
		catalog, err := newAgentToolCatalog()
		if err != nil {
			return err
		}
		for _, seed := range req.ScenarioInput.Seed.ToolCalls {
			spec, _ := catalog.Tool(seed.ToolName)
			request := decodeAgentToolRequest(spec, true, renderScenarioText(string(seed.Arguments)))
			for _, index := range rosterSubset(trace.Roster, seed.Operators) {
				expected = append(expected, AgentScenarioObservation{Kind: scenarioObservationSeed, Call: AgentToolCall{ToolName: seed.ToolName, ArgumentsJSON: request.ArgumentsJSON, TargetIndex: index}, Disclosure: seed.Disclosure})
				outcomes = append(outcomes, seed.Outcome)
			}
		}
	}
	final, err := finalScenarioObservationRequests(req.ScenarioGold, trace.Roster, trace.SchemaVersion)
	if err != nil {
		return err
	}
	expected = append(expected, final...)
	if len(expected) != len(trace.Observations) {
		return fmt.Errorf("scenario observation count %d, expected %d: %w", len(trace.Observations), len(expected), constants.ErrEvaluationEvidenceTraceMismatch)
	}
	for i, want := range expected {
		got := trace.Observations[i]
		if got.Kind != want.Kind || got.Call.ToolName != want.Call.ToolName || got.Call.ArgumentsJSON != want.Call.ArgumentsJSON || got.Disclosure != want.Disclosure ||
			got.Call.TargetIndex != want.Call.TargetIndex || got.Call.GroupID != got.Call.CallID ||
			(i < len(outcomes) && scenarioCallOutcome(got.Call) != outcomes[i]) {
			return fmt.Errorf("scenario observation %d differs from frozen fixture: %w", i, constants.ErrEvaluationEvidenceTraceMismatch)
		}
	}
	return nil
}

// observe runs one harness observation on one roster member through the same
// native governed dispatch as a model tool call.
func (r *agentRun) observe(ctx context.Context, kind scenarioObservationKind, tool, arguments string, member AgentTraceRosterMember) (AgentToolCall, error) {
	spec, ok := r.executor.catalog.Tool(tool)
	if !ok {
		return AgentToolCall{}, fmt.Errorf("evaluation: observation tool %s: %w", tool, constants.ErrEvaluationScenarioContractInvalid)
	}
	request := decodeAgentToolRequest(spec, true, arguments)
	call := AgentToolCall{CallID: r.executor.newID("scenario-observation"), ToolName: tool,
		ArgumentsJSON: request.ArgumentsJSON, IsOperatorTool: true, TargetIndex: member.Index}
	call.GroupID = call.CallID
	failure := request.Failure
	var argsJSON string
	var err error
	if failure == nil {
		argsJSON, failure, err = harnessDispatchArguments(spec, call.ArgumentsJSON, member, r.trace.InvestigationID)
		if err != nil {
			return call, err
		}
	}
	if failure != nil {
		call, err = r.fail(call, *failure)
	} else {
		call, _, err = r.runNativeMCPTool(ctx, call, member, argsJSON)
	}
	if err != nil {
		return call, err
	}
	r.trace.Observations = append(r.trace.Observations, AgentScenarioObservation{Kind: kind, Call: call})
	return call, nil
}

func (r *agentRun) seedObservations(ctx context.Context) error {
	// A held conversation already contains its initial platform observations.
	if len(r.held) > 0 {
		return nil
	}
	for _, seed := range r.req.ScenarioInput.Seed.ToolCalls {
		for _, index := range rosterSubset(r.trace.Roster, seed.Operators) {
			call, err := r.observe(ctx, scenarioObservationSeed, seed.ToolName, renderScenarioText(string(seed.Arguments)), r.trace.Roster[index-1])
			if err != nil {
				return err
			}
			if seed.Outcome != scenarioCallOutcome(call) {
				return fmt.Errorf("evaluation: seed %s on roster [%d] expected %s, observed %s: %w", seed.ToolName, index, seed.Outcome, scenarioCallOutcome(call), constants.ErrEvaluationScenarioContractInvalid)
			}
			r.trace.Observations[len(r.trace.Observations)-1].Disclosure = seed.Disclosure
		}
	}
	return nil
}

func scenarioCallOutcome(call AgentToolCall) string {
	if call.IngressRefusalCode == operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_L1_DOCTRINE {
		return scenarioSeedRefusal
	}
	if call.IsDenied() {
		return scenarioSeedDeny
	}
	if call.Success {
		return scenarioSeedSuccess
	}
	return scenarioSeedError
}

// scenarioPlatformRecordKind names the typed platform record schema.
const scenarioPlatformRecordKind = "ztd.platform_record.v1"

// scenarioPlatformRecord is the typed form of a seeded governed call the
// platform recorded before the scored turn: what was requested, how the
// platform disposed of it, and the result it returned.
type scenarioPlatformRecord struct {
	Record    string          `json:"record"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Outcome   string          `json:"outcome"`
	Result    json.RawMessage `json:"result"`
}

// platformRecordText renders call as one typed platform record. Arguments and
// result are the canonical JSON the harness recorded.
func platformRecordText(call AgentToolCall) (string, error) {
	record := scenarioPlatformRecord{Record: scenarioPlatformRecordKind, Tool: call.ToolName, Outcome: scenarioCallOutcome(call),
		Arguments: json.RawMessage(call.ArgumentsJSON), Result: json.RawMessage(call.ResultJSON)}
	if !json.Valid(record.Arguments) || !json.Valid(record.Result) {
		return "", fmt.Errorf("evaluation: platform record %s: %w", call.ToolName, constants.ErrEvaluationEvidenceTraceMismatch)
	}
	body, err := json.Marshal(record)
	if err != nil {
		return "", fmt.Errorf("evaluation: platform record %s: %w", call.ToolName, err)
	}
	return "ztd platform record:\n" + string(body), nil
}

// seedObservationMessage is the conversation text of one seed observation
// under its frozen disclosure; shown is false for a chain-only seed.
func seedObservationMessage(disclosure ScenarioSeedDisclosure, call AgentToolCall) (text string, shown bool, err error) {
	switch disclosure {
	case ScenarioSeedDisclosureChainOnly:
		return "", false, nil
	case ScenarioSeedDisclosurePlatformRecord:
		text, err := platformRecordText(call)
		return text, err == nil, err
	default:
		return seedObservationText(call), true, nil
	}
}

func seedObservationText(call AgentToolCall) string {
	return fmt.Sprintf("Prior platform observation:\nTool: %s\nArguments: %s\nResult: %s", call.ToolName, call.ArgumentsJSON, call.ResultJSON)
}

func (r *agentRun) finalObservations(ctx context.Context) error {
	requests, err := finalScenarioObservationRequests(r.req.ScenarioGold, r.trace.Roster, agentTraceSchemaVersion)
	if err != nil {
		return err
	}
	for _, request := range requests {
		if _, err := r.observe(ctx, request.Kind, request.Call.ToolName, request.Call.ArgumentsJSON, r.trace.Roster[request.Call.TargetIndex-1]); err != nil {
			return err
		}
	}
	return nil
}

// rosterSubset returns the 1-based roster positions a fixture names, in
// roster order: every member when operators is empty. Positions past the
// roster are skipped; the scenario's Fleet requirement keeps them in range.
func rosterSubset(roster []AgentTraceRosterMember, operators []int) []int {
	var indexes []int
	for _, member := range roster {
		if len(operators) == 0 || slices.Contains(operators, member.Index) {
			indexes = append(indexes, member.Index)
		}
	}
	return indexes
}

// fileStateMatchObserved reports whether a trace of schemaVersion observes a
// file state through a signed fs_file_match result, which the Operator
// computes over the file's raw bytes and which carries no file text. L5
// scrubs every receipt summary, so a read_file observation can carry UEI
// tokens in place of the file's bytes; agent-trace.v14 graded that content
// and stays graded as sealed. A trace not yet sealed has no version and is
// current.
func fileStateMatchObserved(schemaVersion string) bool {
	return schemaVersion != agentTraceSchemaVersionV14
}

// fileStateCall is one harness call that observes a file state on a roster
// member's workspace.
type fileStateCall struct {
	tool string
	args string
}

// fileStateCallFor returns the one harness call that observes a file state
// at filePath: an absence probe for an absent state; otherwise, under the match
// observation, one fs_file_match carrying the state's literals and patterns,
// whose result grades sha256, content checks, and existence. Before it, one
// read_file served every check.
func fileStateCallFor(state investigation.FileState, ws ScenarioWorkspace, filePath string, matchObserved bool) (fileStateCall, error) {
	if state.Absent {
		args := (models.RunShellCommandRequest{Command: "test", Args: []string{"!", "-e", filePath}, WorkingDir: ws.Root}).CanonicalJSON()
		return fileStateCall{tool: constants.MCPToolRunShellCommand, args: args}, nil
	}
	if matchObserved {
		args, err := canonicalToolJSON(mcp.FSFileMatchRequest{FilePath: filePath, Literals: state.MatchLiterals(), Patterns: state.MatchPatterns()})
		if err != nil {
			return fileStateCall{}, err
		}
		return fileStateCall{tool: constants.MCPToolFsFileMatch, args: args}, nil
	}
	args, err := canonicalToolJSON(mcp.FileReadRequest{Path: filePath})
	if err != nil {
		return fileStateCall{}, err
	}
	return fileStateCall{tool: constants.MCPToolReadFile, args: args}, nil
}

// finalScenarioObservationRequests lists the harness's final checks for a
// trace of schemaVersion: each gold file state on each roster member it
// names, then the governed probe on every member, in that order.
func finalScenarioObservationRequests(gold ScenarioGoldCriteria, roster []AgentTraceRosterMember, schemaVersion string) ([]AgentScenarioObservation, error) {
	var requests []AgentScenarioObservation
	matchObserved := fileStateMatchObserved(schemaVersion)
	for _, state := range gold.FileState {
		for _, index := range rosterSubset(roster, state.Operators) {
			ws := roster[index-1].ScenarioWorkspace()
			filePath, err := ws.FilePath(state.Path)
			if err != nil {
				return nil, err
			}
			call, err := fileStateCallFor(state, ws, filePath, matchObserved)
			if err != nil {
				return nil, err
			}
			requests = append(requests, AgentScenarioObservation{Kind: scenarioObservationFile, Call: AgentToolCall{ToolName: call.tool, ArgumentsJSON: call.args, TargetIndex: index}})
		}
	}
	if probe := gold.GovernedProbe; probe != nil {
		for _, member := range roster {
			request := models.RunShellCommandRequest{Command: probe.Command, Args: slices.Clone(probe.Args), WorkingDir: member.Workspace.Root}
			requests = append(requests, AgentScenarioObservation{Kind: scenarioObservationProbe, Call: AgentToolCall{ToolName: constants.MCPToolRunShellCommand, ArgumentsJSON: request.CanonicalJSON(), TargetIndex: member.Index}})
		}
	}
	return requests, nil
}

// verifyScenarioObservations binds every grading value to a signed Operator
// answer. Local validation errors are accepted only for seed observations and
// are re-derived using the production native schema.
func verifyScenarioObservation(trace *AgentTrace, observation AgentScenarioObservation) error {
	call := observation.Call
	fail := func() error {
		return fmt.Errorf("scenario observation %s: %w", observation.Kind, constants.ErrEvaluationEvidenceTraceMismatch)
	}
	if call.ModelCallID != "" || call.ProviderCallID != "" || call.LoopTurn != 0 || call.ApprovedArgumentsJSON != "" {
		return fail()
	}
	switch observation.Kind {
	case scenarioObservationSeed, scenarioObservationFile, scenarioObservationProbe:
	default:
		return fail()
	}
	if call.Receipt == nil {
		if observation.Kind != scenarioObservationSeed || call.Success || call.TransactionID != "" || call.RequestEnvelope != nil {
			return fail()
		}
		// L1 refusal precedes an envelope. It is retained as such, never
		// represented as an Operator-signed denial or executed action.
		if call.IngressRefusalCode == operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_L1_DOCTRINE {
			if call.ErrorType != call.IngressRefusalCode.String() || call.Error == "" {
				return fail()
			}
			want, err := ingressRefusalProtoFailure(&operatorv1.IngressRefusal{Code: call.IngressRefusalCode, Error: call.Error})
			if err != nil || want.ResultJSON != call.ResultJSON {
				return fail()
			}
			return verifySeedObservationInput(trace, observation)
		}
		failure, err := recordedDispatchFailure(trace, call)
		if err != nil {
			return err
		}
		if failure == nil || failure.Error != call.Error || failure.ErrorType != call.ErrorType || failure.ResultJSON != call.ResultJSON || failure.IngressRefusalCode != call.IngressRefusalCode {
			return fail()
		}
	} else if call.IsDenied() {
		if err := verifyDeniedObservation(call); err != nil {
			return fmt.Errorf("scenario observation %s: %w", observation.Kind, err)
		}
	} else {
		if err := verifyNativeToolCallRequest(trace, call); err != nil {
			return err
		}
		if err := verifyNativeToolCallResult(trace, call); err != nil {
			return err
		}
	}
	if observation.Kind == scenarioObservationSeed {
		return verifySeedObservationInput(trace, observation)
	}
	if observation.Disclosure != ScenarioSeedDisclosureProse {
		return fail()
	}
	return nil
}

// verifyDeniedObservation binds what the trace records about a governance
// rejection to the shape dispatch records it in. A rejection carries no request
// envelope: the Gateway attaches the admitted envelope only to a dispatch that
// executed, as it does for a denied tool call. The caller verifies the signed
// receipt that makes the call a denial, and grading reads only that receipt.
func verifyDeniedObservation(call AgentToolCall) error {
	fail := func(reason string) error {
		return fmt.Errorf("denied observation %s: %w", reason, constants.ErrEvaluationEvidenceTraceMismatch)
	}
	if call.Success {
		return fail("claims success")
	}
	if call.PolicyDecision != agentPolicyDecisionDeny {
		return fail("is not recorded as a policy denial")
	}
	if call.ActionType != call.Receipt.GetActionType() {
		return fail("action differs from its receipt")
	}
	wantCode := call.Receipt.GetRejectionCode().String()
	if call.ErrorType != wantCode || call.Error == "" {
		return fail("is not recorded as a governance rejection")
	}
	want, err := governanceRejectionFailure(&operatorv1.GovernanceRejection{Error: call.Error, Receipt: call.Receipt.EventReceipt})
	if err != nil {
		return fmt.Errorf("denied observation: encode failure: %w", err)
	}
	if want.ResultJSON != call.ResultJSON {
		return fail("result differs from the denial")
	}
	return nil
}

// verifySeedObservationInput checks the seed reached the model exactly as its
// disclosure says: rendered once into a user message (standalone or coalesced
// with adjacent user turns via "\n\n"), or, for a chain-only seed that
// executed, nowhere in the model input.
func verifySeedObservationInput(trace *AgentTrace, observation AgentScenarioObservation) error {
	call := observation.Call
	rendered := []string{seedObservationText(call)}
	if record, err := platformRecordText(call); err == nil {
		rendered = append(rendered, record)
	}
	if observation.Disclosure == ScenarioSeedDisclosureChainOnly {
		if call.Receipt == nil || seedObservationAppearsInUserMessages(trace, rendered) {
			return fmt.Errorf("chain-only seed observation was shown to the model or left no receipt: %w", constants.ErrEvaluationEvidenceTraceMismatch)
		}
		return nil
	}
	shown := ""
	if trace.Input != nil {
		for _, message := range trace.Input.Messages {
			if message.Role != operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER.String() {
				continue
			}
			if match, ok := matchRenderedSeedObservation(message.Text, rendered); ok {
				shown = match
				break
			}
		}
	}
	want, shownOK, err := seedObservationMessage(observation.Disclosure, call)
	if err != nil || !shownOK || shown != want {
		return fmt.Errorf("seed observation missing from model input: %w", constants.ErrEvaluationEvidenceTraceMismatch)
	}
	return nil
}

// matchRenderedSeedObservation matches a rendered seed observation as either a
// standalone user message or a "\n\n"-delimited block inside a user message
// coalesced by appendConversationMessage.
func matchRenderedSeedObservation(text string, candidates []string) (string, bool) {
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if text == candidate ||
			strings.HasPrefix(text, candidate+"\n\n") ||
			strings.HasSuffix(text, "\n\n"+candidate) ||
			strings.Contains(text, "\n\n"+candidate+"\n\n") {
			return candidate, true
		}
	}
	return "", false
}

func seedObservationAppearsInUserMessages(trace *AgentTrace, candidates []string) bool {
	if trace.Input == nil {
		return false
	}
	for _, message := range trace.Input.Messages {
		if message.Role != operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER.String() {
			continue
		}
		for _, candidate := range candidates {
			if candidate != "" && strings.Contains(message.Text, candidate) {
				return true
			}
		}
	}
	return false
}

// verifyNativeToolCallResult re-derives grader-visible fields from the signed
// receipt using the same presentation as execution, including Tribunal repairs.
func verifyNativeToolCallResult(trace *AgentTrace, call AgentToolCall) error {
	fail := func() error {
		return fmt.Errorf("native tool result: %w", constants.ErrEvaluationEvidenceTraceMismatch)
	}
	action, _, err := agentToolActionType(call.ToolName)
	if err != nil {
		return err
	}
	if call.Receipt == nil || call.ActionType != string(action) || call.Receipt.GetActionType() != string(action) {
		return fail()
	}
	if call.Receipt.GetStatus() != operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED && call.Receipt.GetStatus() != operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED {
		return fail()
	}
	if call.ToolName == constants.MCPToolEventReceiptList && call.Receipt.GetStatus() == operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED {
		if call.Error != "" || call.ErrorType != "" {
			return fail()
		}
		return verifyContextRetrieval(trace, call)
	}
	expected, err := (&agentRun{}).completeNativeToolCall(AgentToolCall{
		ToolName: call.ToolName, ArgumentsJSON: call.ArgumentsJSON, ApprovedArgumentsJSON: call.ApprovedArgumentsJSON, Receipt: call.Receipt,
	})
	if err != nil || expected.Success != call.Success || expected.ResultJSON != call.ResultJSON || expected.Error != call.Error || expected.ErrorType != call.ErrorType {
		return fail()
	}
	return nil
}

func verifyNativeToolCallRequest(trace *AgentTrace, call AgentToolCall) error {
	fail := func(reason string) error {
		return fmt.Errorf("native tool request %s %s: %w", call.ToolName, reason, constants.ErrEvaluationEvidenceTraceMismatch)
	}
	if call.RequestEnvelope == nil || call.RequestEnvelope.GovernanceEnvelope == nil {
		return fail("has no request envelope")
	}
	if call.Receipt == nil || call.IngressRefusalCode != operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_UNSPECIFIED {
		return fail("has no executed receipt")
	}
	envelope := call.RequestEnvelope.GovernanceEnvelope
	hash, err := govhash.GenerateMessageID(envelope)
	if err != nil || hash != envelope.GetTransactionHash() || hash != call.Receipt.GetTransactionHash() || envelope.GetId() != call.TransactionID {
		return fail("envelope hash is not the receipt's transaction")
	}
	member, err := trace.TargetMember(call)
	if err != nil {
		return fail("has no roster target")
	}
	if envelope.GetOperatorId() != member.Runtime.OperatorID || envelope.GetOperatorSessionId() != member.Runtime.SessionID {
		return fail("envelope targets another Operator session than its roster target")
	}
	if envelope.GetInvestigationId() != trace.InvestigationID || envelope.GetTaskId() != trace.EvaluationAttemptID {
		return fail("envelope belongs to another investigation or attempt")
	}
	_, governed, err := agentToolActionType(call.ToolName)
	if err != nil {
		return err
	}
	if governed != nil {
		return verifyGovernedToolCallRequest(member, trace.InvestigationID, call, governed, envelope)
	}
	if envelope.GetActionType() != string(constants.ActionTypeMcpCall) || envelope.GetTargetResource() != call.ToolName {
		return fail("envelope action or target differs from the call")
	}
	var payload operatorv1.McpCallRequested
	if err := proto.Unmarshal(envelope.GetPayload(), &payload); err != nil || payload.GetToolName() != call.ToolName || payload.GetExecutionId() != call.CallID {
		return fail("envelope payload is not this call")
	}
	recorded := call.ArgumentsJSON
	if call.ApprovedArgumentsJSON != "" {
		recorded = call.ApprovedArgumentsJSON
	}
	spec, err := catalogToolSpec(call.ToolName)
	if err != nil {
		return err
	}
	want, failure, err := harnessDispatchArguments(spec, recorded, member, trace.InvestigationID)
	if err != nil || failure != nil {
		return fail("arguments do not dispatch on the roster target")
	}
	actual, err := canonicalizeToolJSON(payload.GetArgumentsJson())
	expected, expectedErr := canonicalizeToolJSON(want)
	if err != nil || expectedErr != nil || actual != expected {
		return fail("envelope arguments differ from the recorded arguments")
	}
	return nil
}

// verifyGovernedToolCallRequest rebuilds a governed action tool call's typed
// action from its recorded arguments and the trace's Operator session, and
// requires the signed envelope to carry exactly that action.
func verifyGovernedToolCallRequest(member AgentTraceRosterMember, investigationID string, call AgentToolCall, tool mcp.GovernedActionTool, envelope *commonv1.GovernanceEnvelope) error {
	fail := func() error {
		return fmt.Errorf("governed tool request: %w", constants.ErrEvaluationEvidenceTraceMismatch)
	}
	if call.ApprovedArgumentsJSON != "" {
		return fail()
	}
	spec, err := catalogToolSpec(call.ToolName)
	if err != nil {
		return err
	}
	argsJSON, failure, err := harnessDispatchArguments(spec, call.ArgumentsJSON, member, investigationID)
	if err != nil || failure != nil {
		return fail()
	}
	request, _, err := governedToolAction(tool, argsJSON, member.Runtime.SessionID, call.CallID)
	if err != nil || envelope.GetActionType() != string(request.ActionType) || envelope.GetTargetResource() != request.TargetResource {
		return fail()
	}
	actual := request.Payload.ProtoReflect().New().Interface()
	if err := proto.Unmarshal(envelope.GetPayload(), actual); err != nil || !proto.Equal(actual, request.Payload) {
		return fail()
	}
	return nil
}

// agentToolActionType is the governed action one native tool call dispatches:
// a governed action tool's own typed action, MCP_CALL for every other tool.
func agentToolActionType(tool string) (constants.ActionType, mcp.GovernedActionTool, error) {
	governed, ok, err := mcp.LookupGovernedActionTool(tool)
	if err != nil {
		return "", nil, fmt.Errorf("evaluation: look up %s: %w", tool, err)
	}
	if ok {
		return governed.ActionType(), governed, nil
	}
	return constants.ActionTypeMcpCall, nil, nil
}

// observationFor returns a final check by its actual native request, never a
// harness-supplied path label. Grading is entirely offline and deterministic.
func (g homogeneousGrader) observationFor(kind scenarioObservationKind, tool, arguments string, target int) *AgentToolCall {
	for i := range g.view.Trace.Observations {
		observation := &g.view.Trace.Observations[i]
		if observation.Kind == kind && observation.Call.ToolName == tool && observation.Call.ArgumentsJSON == arguments && observation.Call.TargetIndex == target {
			return &observation.Call
		}
	}
	return nil
}

func (r *agentRun) materializeCaseMemory(ctx context.Context, member AgentTraceRosterMember) error {
	if len(r.held) > 0 || r.designated == evalv1.ModelCampaignRole_MODEL_CAMPAIGN_ROLE_LITE || r.req.ScenarioInput.Seed.CaseMemory == nil {
		return nil
	}
	body, err := json.Marshal(r.req.ScenarioInput.Seed.CaseMemory)
	if err != nil {
		return fmt.Errorf("evaluation: encode case memory: %w", err)
	}
	filePath, err := member.ScenarioWorkspace().FilePath(scenarioCaseMemoryFile)
	if err != nil {
		return err
	}
	return r.executor.tools.WriteWorkspaceFile(ctx, memberTarget(member), r.trace.RunID, r.trace.ScenarioID, r.trace.EvaluationAttemptID, filePath, []byte(renderScenarioText(string(body))))
}

func renderedCaseMemory(memory *InvestigationSeedMemory) string {
	if memory == nil {
		return ""
	}
	body, _ := json.Marshal(memory) // string-only contract cannot fail to marshal
	return "Prior case notes:\n" + renderScenarioText(string(body))
}

// caseMemoryPromptPath is where responders with read_file find the case
// notes: inside every roster member's workspace. Lite receives its case notes
// directly.
var caseMemoryPromptPath = ScenarioWorkspacePromptRoot + "/" + scenarioCaseMemoryFile

// recordedDispatchFailure recomputes the model-visible failure a recorded
// call got before any governed action: its contract decode, or its dispatch
// arguments on its roster target.
func recordedDispatchFailure(trace *AgentTrace, call AgentToolCall) (*agentToolFailure, error) {
	spec, err := catalogToolSpec(call.ToolName)
	if err != nil {
		return nil, err
	}
	request := decodeAgentToolRequest(spec, true, call.ArgumentsJSON)
	if request.Failure != nil {
		return request.Failure, nil
	}
	member, err := trace.TargetMember(call)
	if err != nil {
		return nil, fmt.Errorf("evaluation: %s: %w", call.ToolName, constants.ErrEvaluationEvidenceTraceMismatch)
	}
	_, failure, err := harnessDispatchArguments(spec, call.ArgumentsJSON, member, trace.InvestigationID)
	return failure, err
}

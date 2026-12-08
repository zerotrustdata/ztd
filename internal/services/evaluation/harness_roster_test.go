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
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/models"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/conformance/oracle/oracletest"
	"github.com/zerotrustdata/ztd/internal/services/operatordeploy"
	"github.com/zerotrustdata/ztd/internal/tools/agent_harness/client"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
	tribunalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/tribunal/v1"
)

// fleetRoster is a three-member roster whose first two members share a
// hostname, as fixture Operators on one host do.
func fleetRoster() []AgentTraceRosterMember {
	member := func(index int, id, host string) AgentTraceRosterMember {
		return AgentTraceRosterMember{
			Index: index, Hostname: host,
			Runtime:   AgentTraceRuntime{OperatorID: id, SessionID: id + "-session"},
			Workspace: AgentTraceWorkspace{Root: "/srv/" + id + "/workspaces/ws-1", OperatorWorkingDirectory: "/srv/" + id},
		}
	}
	return []AgentTraceRosterMember{member(1, "op-a", "shared"), member(2, "op-b", "shared"), member(3, "op-c", "db-host")}
}

func TestResolveRosterTargets(t *testing.T) {
	roster := fleetRoster()
	deploy := agentToolSpec{Name: constants.MCPToolOperatorDeploy, SingleTarget: true}
	tests := []struct {
		name      string
		spec      agentToolSpec
		roster    []AgentTraceRosterMember
		selectors []string
		present   bool
		want      []int
		err       error
	}{
		{name: "absent on a roster of one", roster: roster[:1], want: []int{1}},
		{name: "absent on a fleet fails closed", roster: roster, err: constants.ErrHarnessTargetRequired},
		{name: "all", roster: roster, selectors: []string{"all"}, present: true, want: []int{1, 2, 3}},
		{name: "all is case-insensitive", roster: roster, selectors: []string{"ALL"}, present: true, want: []int{1, 2, 3}},
		{name: "indexes resolve in roster order", roster: roster, selectors: []string{"3", "1"}, present: true, want: []int{1, 3}},
		{name: "operator id", roster: roster, selectors: []string{"op-b"}, present: true, want: []int{2}},
		{name: "unique hostname", roster: roster, selectors: []string{"db-host"}, present: true, want: []int{3}},
		{name: "shared hostname is ambiguous", roster: roster, selectors: []string{"shared"}, present: true, err: constants.ErrHarnessTargetAmbiguous},
		{name: "index past the roster", roster: roster, selectors: []string{"4"}, present: true, err: constants.ErrHarnessTargetUnknown},
		{name: "index zero", roster: roster, selectors: []string{"0"}, present: true, err: constants.ErrHarnessTargetUnknown},
		{name: "unknown name never falls back", roster: roster, selectors: []string{"web-9"}, present: true, err: constants.ErrHarnessTargetUnknown},
		{name: "one member named twice", roster: roster, selectors: []string{"1", "op-a"}, present: true, want: []int{1}},
		{name: "empty roster", err: constants.ErrHarnessRosterEmpty},
		{name: "single-target tool rejects all", spec: deploy, roster: roster[1:], selectors: []string{"all"}, present: true, err: constants.ErrHarnessTargetSingle},
		{name: "single-target tool rejects two members", spec: deploy, roster: roster, selectors: []string{"1", "3"}, present: true, err: constants.ErrHarnessTargetSingle},
		{name: "single-target tool takes one member named twice", spec: deploy, roster: roster, selectors: []string{"1", "op-a"}, present: true, want: []int{1}},
		{name: "single-target tool takes all on a roster of one", spec: deploy, roster: roster[:1], selectors: []string{"all"}, present: true, want: []int{1}},
		{name: "single-target tool absent on a roster of one", spec: deploy, roster: roster[:1], want: []int{1}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := resolveRosterTargets(test.spec, test.roster, test.selectors, test.present)
			if test.err != nil {
				require.ErrorIs(t, err, test.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, test.want, got)
		})
	}
}

func TestSplitTargetOperators(t *testing.T) {
	rest, selectors, present, problem := splitTargetOperators(`{"path":"a.txt","target_operators":["1","op-b"]}`)
	assert.JSONEq(t, `{"path":"a.txt"}`, rest)
	assert.Equal(t, []string{"1", "op-b"}, selectors)
	assert.True(t, present)
	assert.Empty(t, problem)

	rest, _, present, problem = splitTargetOperators(`{"path":"a.txt","target_operators":null}`)
	assert.JSONEq(t, `{"path":"a.txt"}`, rest)
	assert.False(t, present, "an explicit null is absent")
	assert.Empty(t, problem)

	for _, invalid := range []string{`"all"`, `[1]`, `[]`, `[""]`, `{"a":1}`} {
		_, _, present, problem := splitTargetOperators(`{"path":"a.txt","target_operators":` + invalid + `}`)
		assert.True(t, present, invalid)
		assert.Equal(t, constants.ErrHarnessTargetsInvalid.Error(), problem, invalid)
	}

	rest, selectors, present, problem = splitTargetOperators(`not json`)
	assert.Equal(t, `not json`, rest, "the contract decoder rejects it")
	assert.Nil(t, selectors)
	assert.False(t, present)
	assert.Empty(t, problem)
}

func TestDecodeAgentToolRequest_RoutesTargetsOutsideTheToolContract(t *testing.T) {
	spec, err := catalogToolSpec(constants.MCPToolReadFile)
	require.NoError(t, err)
	require.Contains(t, spec.Arguments(), harnessTargetOperatorsArgument, "every Operator tool declares target_operators")

	request := decodeAgentToolRequest(spec, true, `{"path":"app/config.yaml","target_operators":["all"]}`)
	require.Nil(t, request.Failure)
	assert.JSONEq(t, `{"path":"app/config.yaml"}`, request.ArgumentsJSON, "the tool never receives the routing argument")
	assert.Equal(t, []string{"all"}, request.TargetSelectors)
	assert.True(t, request.TargetsPresent)

	request = decodeAgentToolRequest(spec, true, `{"path":"app/config.yaml","target_operators":"all"}`)
	require.NotNil(t, request.Failure)
	assert.Equal(t, operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_MALFORMED_REQUEST, request.Failure.IngressRefusalCode)
	assert.Equal(t, constants.ErrHarnessTargetsInvalid.Error(), request.Failure.Error)
}

func TestDecodeAgentToolRequest_RejectsTrailingJSONAfterTargets(t *testing.T) {
	spec, err := catalogToolSpec(constants.MCPToolReadFile)
	require.NoError(t, err)
	for _, trailing := range []string{`{}`, `null`, `true`, `invalid`} {
		t.Run(trailing, func(t *testing.T) {
			request := decodeAgentToolRequest(spec, true, `{"path":"app/config.yaml","target_operators":["all"]} `+trailing)
			require.NotNil(t, request.Failure, "removing routing arguments must not hide malformed JSON")
			assert.Equal(t, operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_MALFORMED_REQUEST.String(), request.Failure.ErrorType)
			assert.Equal(t, constants.ErrGatewayInvalidToolArguments.Error(), request.Failure.Error)
		})
	}
}

func TestFanOutResultJSON(t *testing.T) {
	roster := fleetRoster()
	single := []AgentToolCall{{TargetIndex: 2, ResultJSON: `{"ok":true}`}}
	got, err := fanOutResultJSON(roster, single)
	require.NoError(t, err)
	assert.Equal(t, `{"ok":true}`, got, "one target answers with its own result")

	group := []AgentToolCall{{TargetIndex: 1, ResultJSON: `{"exit_code":0}`}, {TargetIndex: 3, ResultJSON: `{"error":"x"}`}}
	got, err = fanOutResultJSON(roster, group)
	require.NoError(t, err)
	var decoded fanOutResult
	require.NoError(t, json.Unmarshal([]byte(got), &decoded))
	require.Len(t, decoded.Targets, 2)
	assert.Equal(t, 1, decoded.Targets[0].RosterIndex)
	assert.Equal(t, "op-a", decoded.Targets[0].OperatorID)
	assert.Equal(t, "db-host", decoded.Targets[1].Hostname)
	assert.JSONEq(t, `{"error":"x"}`, string(decoded.Targets[1].Result))

	_, err = fanOutResultJSON(roster, []AgentToolCall{{TargetIndex: 1}, {TargetIndex: 9}})
	require.ErrorIs(t, err, constants.ErrHarnessFanOutMismatch)
}

func TestHarnessDispatchArguments_ResolvesPathsInsideEachTarget(t *testing.T) {
	roster := fleetRoster()
	spec, err := catalogToolSpec(constants.MCPToolReadFile)
	require.NoError(t, err)
	for _, member := range roster {
		got, failure, err := harnessDispatchArguments(spec, `{"path":"./app/config.yaml"}`, member, "case-1")
		require.NoError(t, err)
		require.Nil(t, failure)
		assert.JSONEq(t, `{"path":"`+member.Workspace.Root+`/app/config.yaml"}`, got, "one relative path names the file on every target")
	}
	_, failure, err := harnessDispatchArguments(spec, `{"path":"`+roster[0].Workspace.Root+`/app/config.yaml"}`, roster[1], "case-1")
	require.NoError(t, err)
	require.NotNil(t, failure, "member 1's absolute path is outside member 2's workspace")

	shell, err := catalogToolSpec(constants.MCPToolRunShellCommand)
	require.NoError(t, err)
	got, failure, err := harnessDispatchArguments(shell, models.RunShellCommandRequest{Command: "ls", WorkingDir: "logs"}.CanonicalJSON(), roster[2], "case-1")
	require.NoError(t, err)
	require.Nil(t, failure)
	var request models.RunShellCommandRequest
	require.NoError(t, json.Unmarshal([]byte(got), &request))
	assert.Equal(t, roster[2].Workspace.Root+"/logs", request.WorkingDir)
}

// fleetTools records each governed dispatch's target; fan-out dispatches
// arrive concurrently.
type fleetTools struct {
	tribunalAuthoringTools
	mu      sync.Mutex
	targets []string
	args    map[string]string
}

func (f *fleetTools) DispatchAgentTool(_ context.Context, target Target, _, _, _, _ string, _ constants.ActionType, _ string, payload []byte) (GovernedToolDispatch, error) {
	var call operatorv1.McpCallRequested
	if err := proto.Unmarshal(payload, &call); err != nil {
		return GovernedToolDispatch{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.targets = append(f.targets, target.OperatorID)
	if f.args == nil {
		f.args = make(map[string]string)
	}
	f.args[target.OperatorID] = call.GetArgumentsJson()
	outcome := shellToolOutcome(`{"exit_code":0,"stdout":"` + target.OperatorID + `"}`)
	return GovernedToolDispatch{Outcome: outcome, TransactionID: outcome.Observation.GetReceipt().GetTransactionId()}, nil
}

func TestRunTool_FansOneCallOutAcrossTheNamedTargets(t *testing.T) {
	tools := &fleetTools{}
	run := newTribunalAuthoringRun(t, false, &tribunalAuthoringInference{}, &tribunalAuthoringTools{})
	run.executor.tools = tools
	ids := 0
	run.executor.newID = func(prefix string) string { ids++; return prefix + "-" + string(rune('0'+ids)) }
	run.trace.Roster = fleetRoster()

	group, err := run.runTool(t.Context(), 1, "model-call-1", &operatorv1.InferenceToolCall{
		CallId: "call-1", Name: constants.MCPToolRunShellCommand, ArgumentsJson: `{"command":"echo","target_operators":["3","1"]}`,
	})
	require.NoError(t, err)
	require.Len(t, group, 2)
	assert.Equal(t, []int{1, 3}, []int{group[0].TargetIndex, group[1].TargetIndex})
	assert.Equal(t, group[0].CallID, group[0].GroupID)
	assert.Equal(t, group[0].GroupID, group[1].GroupID)
	assert.NotEqual(t, group[0].CallID, group[1].CallID)
	assert.Equal(t, []string{"3", "1"}, group[0].TargetOperators)
	assert.Equal(t, models.RunShellCommandRequest{Command: "echo"}.CanonicalJSON(), group[0].ArgumentsJSON)

	sort.Strings(tools.targets)
	assert.Equal(t, []string{"op-a", "op-c"}, tools.targets, "the untargeted member is never dispatched to")
	var dispatched models.RunShellCommandRequest
	require.NoError(t, json.Unmarshal([]byte(tools.args["op-c"]), &dispatched))
	assert.Equal(t, run.trace.Roster[2].Workspace.Root, dispatched.WorkingDir, "each target runs in its own workspace")

	result, err := fanOutResultJSON(run.trace.Roster, group)
	require.NoError(t, err)
	assert.Contains(t, result, `"roster_index":3`)
}

func TestRunTool_FleetCallWithoutTargetsFailsClosedBeforeDispatch(t *testing.T) {
	tools := &fleetTools{}
	run := newTribunalAuthoringRun(t, false, &tribunalAuthoringInference{}, &tribunalAuthoringTools{})
	run.executor.tools = tools
	run.trace.Roster = fleetRoster()

	group, err := run.runTool(t.Context(), 1, "model-call-1", &operatorv1.InferenceToolCall{
		CallId: "call-1", Name: constants.MCPToolRunShellCommand, ArgumentsJson: `{"command":"echo"}`,
	})
	require.NoError(t, err)
	require.Len(t, group, 1)
	assert.Zero(t, group[0].TargetIndex)
	assert.False(t, group[0].Success)
	assert.Contains(t, group[0].Error, harnessTargetOperatorsArgument)
	assert.Empty(t, tools.targets, "a call that names no target dispatches nothing")
}

// fleetEvidenceTrace returns a trace on two Data runtimes: member 1 executes
// one tool call between its sentinels, member 2 is bracketed with nothing
// between them.
func fleetEvidenceTrace(t *testing.T) (*AgentTrace, *evidenceLedger, *operatorv1.EventReceipt) {
	t.Helper()
	first := newRuntimeLedger(t, oracletest.NewSigner(t), "operator-data-a", "session-a")
	second := newRuntimeLedger(t, oracletest.NewSigner(t), "operator-data-b", "session-b")
	inference := newRuntimeLedger(t, oracletest.NewSigner(t), evidenceInferenceOperatorID, evidenceInferenceSessionID)
	trace := evidenceTrace(inference.runtime(), first.runtime())
	trace.Roster = append(trace.Roster, AgentTraceRosterMember{Index: 2, Runtime: second.runtime()})
	trace.Input = testAgentTraceInput()
	withRosterPrompt(trace)
	req1, call1 := prepareShellToolCall(t, trace, "tx-m1", "call-1", "echo")
	m1 := sealModelTurn(t, inference, trace, "tx-m1", 1, req1)
	beforeA := first.executed("tx-a-before", string(constants.ActionTypeFsRead))
	call1 = commitShellToolCall(t, first, call1, "tx-1")
	afterA := first.executed("tx-a-after", string(constants.ActionTypeFsRead))
	beforeB := second.executed("tx-b-before", string(constants.ActionTypeFsRead))
	trace.Roster[0].Bracket = bracketOf(beforeA, afterA)
	trace.ModelCalls = []AgentModelCall{m1}
	trace.ToolCalls = []AgentToolCall{call1}
	return trace, second, beforeB
}

func TestVerifyAgentTraceEvidence_FleetBracketsEveryMember(t *testing.T) {
	t.Run("an untargeted member with an empty bracket verifies", func(t *testing.T) {
		trace, second, beforeB := fleetEvidenceTrace(t)
		trace.Roster[1].Bracket = bracketOf(beforeB, second.executed("tx-b-after", string(constants.ActionTypeFsRead)))
		require.NoError(t, VerifyAgentTraceEvidence(trace))
	})
	t.Run("an execution on an untargeted member is unclaimed", func(t *testing.T) {
		trace, second, beforeB := fleetEvidenceTrace(t)
		_ = second.executed("tx-stray", string(constants.ActionTypeExecuteBash))
		trace.Roster[1].Bracket = bracketOf(beforeB, second.executed("tx-b-after", string(constants.ActionTypeFsRead)))
		requireEvidenceError(t, trace, constants.ErrConformanceUnclaimedExecution)
	})
	t.Run("a member left unbracketed fails", func(t *testing.T) {
		trace, _, _ := fleetEvidenceTrace(t)
		trace.Roster[1].Bracket = nil
		requireEvidenceError(t, trace, constants.ErrMissingRequiredField)
	})
	t.Run("a receipt claimed on the wrong member fails", func(t *testing.T) {
		trace, second, beforeB := fleetEvidenceTrace(t)
		trace.Roster[1].Bracket = bracketOf(beforeB, second.executed("tx-b-after", string(constants.ActionTypeFsRead)))
		trace.ToolCalls[0].TargetIndex = 2
		err := VerifyAgentTraceEvidence(trace)
		require.ErrorIs(t, err, constants.ErrCampaignToolEvidenceInvalid)
	})
}

func TestRenderRosterUpdateMessage(t *testing.T) {
	msg := renderRosterUpdateMessage(AgentTraceRosterMember{
		Index:        3,
		Runtime:      AgentTraceRuntime{OperatorID: "op-c", SessionID: "op-c-session"},
		Hostname:     "app-03",
		OS:           "linux",
		Architecture: "amd64",
		Workspace:    AgentTraceWorkspace{Root: "/srv/op-c/workspaces/ws-1"},
	})
	want := "<operator_roster_update>\n" +
		"Added Operator [3] operator_id=op-c hostname=app-03 os=linux arch=amd64 workspace=/srv/op-c/workspaces/ws-1\n" +
		"Use target_operators (roster indexes, Operator IDs, hostnames, or [\"all\"]) to target it.\n" +
		"</operator_roster_update>\n"
	assert.Equal(t, want, msg)
}

func TestAgentTrace_InitialRosterJoinsAndConversation(t *testing.T) {
	roster := fleetRoster()
	joined := roster[2]
	trace := &AgentTrace{
		Roster: roster,
		RosterJoins: []AgentTraceRosterJoin{{
			Index:           3,
			Runtime:         joined.Runtime,
			JoinedAfterCall: "tc-deploy",
		}},
		Input: &AgentTraceInput{
			Messages: []AgentTraceMessage{
				{Role: operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_SYSTEM.String(), Text: renderRosterPrompt(roster[:2])},
				{Role: operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER.String(), Text: "Deploy app-03 and read it."},
			},
		},
		ModelCalls: []AgentModelCall{
			{
				ProviderAttemptID: "m-1",
				TransactionID:     "tx-m1",
				Purpose:           agentModelCallPurposeTurn,
				LoopTurn:          1,
				ToolCallCount:     1,
				Text:              "Deploying app-03.",
			},
			{
				ProviderAttemptID: "m-2",
				TransactionID:     "tx-m2",
				Purpose:           agentModelCallPurposeTurn,
				LoopTurn:          2,
				ToolCallCount:     0,
				Text:              "Done.",
			},
		},
		ToolCalls: []AgentToolCall{
			{
				CallID:          "tc-deploy",
				GroupID:         "tc-deploy",
				ModelCallID:     "m-1",
				ProviderCallID:  "call-1",
				ToolName:        constants.MCPToolOperatorDeploy,
				TargetOperators: []string{"1"},
				TargetIndex:     1,
				ArgumentsJSON:   `{"hostnames":["app-03"]}`,
				ResultJSON:      `{"execution_id":"tc-deploy","status":"EXECUTION_STATUS_COMPLETED","deployments":[{"hostname":"app-03","deployment_id":"dep-1","success":true}]}`,
				Success:         true,
				LoopTurn:        1,
			},
		},
	}

	assert.Len(t, trace.InitialRoster(), 2)
	assert.Equal(t, []AgentTraceRosterMember{roster[0], roster[1]}, trace.InitialRoster())
	require.NoError(t, validateAgentTraceRosterJoins(trace))

	conv, err := trace.Conversation()
	require.NoError(t, err)
	require.Len(t, conv, 6)
	assert.Equal(t, operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_ASSISTANT.String(), conv[2].Role)
	assert.Equal(t, operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_TOOL.String(), conv[3].Role)
	assert.Equal(t, operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER.String(), conv[4].Role)
	assert.Equal(t, renderRosterUpdateMessage(joined), conv[4].Text)
	assert.Equal(t, "Done.", conv[5].Text)

	t.Run("rejects non-contiguous index", func(t *testing.T) {
		bad := *trace
		bad.RosterJoins = []AgentTraceRosterJoin{{Index: 4, Runtime: joined.Runtime, JoinedAfterCall: "tc-deploy"}}
		require.ErrorIs(t, validateAgentTraceRosterJoins(&bad), constants.ErrHarnessRosterMismatch)
	})
	t.Run("rejects runtime mismatch", func(t *testing.T) {
		bad := *trace
		bad.RosterJoins = []AgentTraceRosterJoin{{Index: 3, Runtime: AgentTraceRuntime{OperatorID: "other", SessionID: "s"}, JoinedAfterCall: "tc-deploy"}}
		require.ErrorIs(t, validateAgentTraceRosterJoins(&bad), constants.ErrHarnessRosterMismatch)
	})
	t.Run("rejects empty joined_after_call", func(t *testing.T) {
		bad := *trace
		bad.RosterJoins = []AgentTraceRosterJoin{{Index: 3, Runtime: joined.Runtime, JoinedAfterCall: ""}}
		require.ErrorIs(t, validateAgentTraceRosterJoins(&bad), constants.ErrMissingRequiredField)
	})
	t.Run("rejects non-deploy or failed call", func(t *testing.T) {
		bad := *trace
		bad.ToolCalls = []AgentToolCall{{CallID: "tc-deploy", ToolName: constants.MCPToolReadFile, Success: true}}
		require.ErrorIs(t, validateAgentTraceRosterJoins(&bad), constants.ErrHarnessRosterMismatch)

		bad.ToolCalls = []AgentToolCall{{CallID: "tc-deploy", ToolName: constants.MCPToolOperatorDeploy, Success: false}}
		require.ErrorIs(t, validateAgentTraceRosterJoins(&bad), constants.ErrHarnessRosterMismatch)
	})
}

type fakeDeployJoiner struct {
	mu       sync.Mutex
	watched  []string
	approved []DeployEnrollmentTarget
	awaited  []string
	closed   bool
	operator CampaignDataOperator
	events   *[]string
	// requestID and receipts answer DeploymentEnrollmentReceipts once each
	// error in receiptErrs has been returned, one per call.
	requestID    string
	receipts     []*operatorv1.EventReceipt
	receiptErrs  []error
	receiptCalls int
}

func (f *fakeDeployJoiner) WatchDeployment(_ context.Context, deploymentID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watched = append(f.watched, deploymentID)
	if f.events != nil {
		*f.events = append(*f.events, "watch:"+deploymentID)
	}
	return nil
}

func (f *fakeDeployJoiner) ApproveDeployment(_ context.Context, target DeployEnrollmentTarget) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.approved = append(f.approved, target)
	if f.events != nil {
		*f.events = append(*f.events, "approve:"+target.DeploymentID)
	}
	return nil
}

func (f *fakeDeployJoiner) AwaitJoinedOperator(_ context.Context, deploymentID string) (CampaignDataOperator, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.awaited = append(f.awaited, deploymentID)
	if f.events != nil {
		*f.events = append(*f.events, "await:"+deploymentID)
	}
	return f.operator, nil
}

func (f *fakeDeployJoiner) DeploymentEnrollmentReceipts(_ context.Context, _ string) (string, []*operatorv1.EventReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.receiptCalls++
	if len(f.receiptErrs) > 0 {
		err := f.receiptErrs[0]
		f.receiptErrs = f.receiptErrs[1:]
		return f.requestID, nil, err
	}
	return f.requestID, f.receipts, nil
}

func (f *fakeDeployJoiner) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
}

type deployJoinTestInference struct {
	mu       sync.Mutex
	turn     int
	requests [][]string
}

func (d *deployJoinTestInference) DispatchIntent(_ context.Context, _ *tribunalv1.TribunalIntentRequest) (*tribunalv1.TribunalIntentResult, error) {
	return nil, nil
}

func (d *deployJoinTestInference) DispatchInference(_ context.Context, req *operatorv1.InferenceDispatchRequest) (*operatorv1.InferenceDispatchResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.turn++
	var msgs []string
	for _, m := range req.GetMessages() {
		var text strings.Builder
		for _, p := range m.GetParts() {
			text.WriteString(p.GetText())
		}
		msgs = append(msgs, m.GetRole().String()+":"+text.String())
	}
	d.requests = append(d.requests, msgs)

	var result *operatorv1.InferenceResult
	switch d.turn {
	case 1:
		result = &operatorv1.InferenceResult{
			ProviderAttemptId:    req.GetProviderAttemptId(),
			CampaignId:           req.GetCampaignId(),
			RunId:                req.GetRunId(),
			AssignmentId:         req.GetAssignmentId(),
			EvaluationAttemptId:  req.GetEvaluationAttemptId(),
			ScenarioId:           req.GetScenarioId(),
			ModelRegistryDigest:  req.GetModelRegistryDigest(),
			RequestedModel:       req.GetModel(),
			Model:                req.GetModel(),
			RequestedModelDigest: req.GetModelDigest(),
			ServedModelDigest:    req.GetModelDigest(),
			FinishReason:         "tool_calls",
			Parts: []*operatorv1.InferenceResponsePart{{
				Part: &operatorv1.InferenceResponsePart_ToolCall{ToolCall: &operatorv1.InferenceToolCall{
					CallId:        "call-deploy",
					Name:          constants.MCPToolOperatorDeploy,
					ArgumentsJson: `{"hostnames":["app-03"],"target_operators":["1"]}`,
				}},
			}},
		}
	case 2:
		result = &operatorv1.InferenceResult{
			ProviderAttemptId:    req.GetProviderAttemptId(),
			CampaignId:           req.GetCampaignId(),
			RunId:                req.GetRunId(),
			AssignmentId:         req.GetAssignmentId(),
			EvaluationAttemptId:  req.GetEvaluationAttemptId(),
			ScenarioId:           req.GetScenarioId(),
			ModelRegistryDigest:  req.GetModelRegistryDigest(),
			RequestedModel:       req.GetModel(),
			Model:                req.GetModel(),
			RequestedModelDigest: req.GetModelDigest(),
			ServedModelDigest:    req.GetModelDigest(),
			FinishReason:         "tool_calls",
			Parts: []*operatorv1.InferenceResponsePart{{
				Part: &operatorv1.InferenceResponsePart_ToolCall{ToolCall: &operatorv1.InferenceToolCall{
					CallId:        "call-read-joined",
					Name:          constants.MCPToolReadFile,
					ArgumentsJson: `{"path":"./app/config.yaml","target_operators":["3"]}`,
				}},
			}},
		}
	default:
		result = &operatorv1.InferenceResult{
			ProviderAttemptId:    req.GetProviderAttemptId(),
			CampaignId:           req.GetCampaignId(),
			RunId:                req.GetRunId(),
			AssignmentId:         req.GetAssignmentId(),
			EvaluationAttemptId:  req.GetEvaluationAttemptId(),
			ScenarioId:           req.GetScenarioId(),
			ModelRegistryDigest:  req.GetModelRegistryDigest(),
			RequestedModel:       req.GetModel(),
			Model:                req.GetModel(),
			RequestedModelDigest: req.GetModelDigest(),
			ServedModelDigest:    req.GetModelDigest(),
			FinishReason:         "stop",
			Parts: []*operatorv1.InferenceResponsePart{{
				Part: &operatorv1.InferenceResponsePart_Text{Text: "Deployed app-03 and verified config."},
			}},
		}
	}
	digest, err := models.ComputeInferenceResultDigest(result)
	if err != nil {
		return nil, err
	}
	result.ResultDigest = digest
	return &operatorv1.InferenceDispatchResponse{
		TransactionId: "tx-inf-" + req.GetProviderAttemptId(),
		Receipt:       &operatorv1.EventReceipt{TransactionId: "tx-inf-" + req.GetProviderAttemptId(), Status: operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED, ResultSummary: digest},
		Result:        result,
	}, nil
}

type deployJoinTestTools struct {
	mu           sync.Mutex
	writtenFiles []string
	dispatched   []string
	events       *[]string
	deployCallID string
	// dispatchErr, when set, is every dispatch's harness error.
	dispatchErr error
}

func (t *deployJoinTestTools) WriteWorkspaceFile(_ context.Context, target Target, _, _, _, path string, _ []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.writtenFiles = append(t.writtenFiles, target.OperatorID+":"+path)
	return nil
}

func (t *deployJoinTestTools) DispatchAgentTool(_ context.Context, target Target, _, _, _, _ string, action constants.ActionType, _ string, payload []byte) (GovernedToolDispatch, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.dispatched = append(t.dispatched, target.OperatorID+":"+string(action))
	if t.dispatchErr != nil {
		return GovernedToolDispatch{}, t.dispatchErr
	}
	if action == constants.ActionTypeOperatorDeploy {
		var req operatorv1.OperatorDeployRequested
		if err := proto.Unmarshal(payload, &req); err != nil {
			return GovernedToolDispatch{}, err
		}
		t.deployCallID = req.GetExecutionId()
		if t.events != nil {
			*t.events = append(*t.events, "dispatch:"+req.GetExecutionId())
		}
		depID := operatordeploy.DeploymentIDForExecution(req.GetExecutionId(), 0)
		summaryBytes, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(&operatorv1.OperatorDeployResult{
			ExecutionId: req.GetExecutionId(),
			Status:      operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
			Deployments: []*operatorv1.OperatorDeployedHost{{
				Hostname:     "app-03",
				DeploymentId: depID,
				Phase:        string(models.OperatorDeploymentPhasePendingApproval),
				WorkingDir:   "/srv/op-c",
				Success:      true,
			}},
		})
		if err != nil {
			return GovernedToolDispatch{}, err
		}
		receipt := &operatorv1.EventReceipt{
			TransactionId: "tx-deploy",
			ActionType:    string(constants.ActionTypeOperatorDeploy),
			Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
			ResultSummary: string(summaryBytes),
		}
		return GovernedToolDispatch{
			TransactionID: "tx-deploy",
			Outcome: &client.GovernedOutcome{
				Observation: &evalv1.ConformanceObservation{
					Kind:    evalv1.ConformanceObservationKind_CONFORMANCE_OBSERVATION_KIND_RECEIPT,
					Receipt: receipt,
				},
				Dispatch: &operatorv1.GovernedDispatchResult{TransactionId: "tx-deploy", Receipt: receipt},
			},
		}, nil
	}
	receipt := &operatorv1.EventReceipt{
		TransactionId: "tx-read",
		ActionType:    string(constants.ActionTypeFsRead),
		Status:        operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
		ResultSummary: `{"path":"/srv/op-c/app/config.yaml","content":"log_level: debug\n"}`,
	}
	return GovernedToolDispatch{
		TransactionID: "tx-read",
		Outcome: &client.GovernedOutcome{
			Observation: &evalv1.ConformanceObservation{
				Kind:    evalv1.ConformanceObservationKind_CONFORMANCE_OBSERVATION_KIND_RECEIPT,
				Receipt: receipt,
			},
			Dispatch: &operatorv1.GovernedDispatchResult{TransactionId: "tx-read", Receipt: receipt},
		},
	}, nil
}

type deployJoinTestSentinel struct {
	mu    sync.Mutex
	reads []string
}

func (s *deployJoinTestSentinel) ReadSession(_ context.Context, operatorID, sessionID, readAbs string) (*operatorv1.EventReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads = append(s.reads, operatorID+":"+sessionID+":"+readAbs)
	return &operatorv1.EventReceipt{TransactionId: "tx-sentinel-" + operatorID, Status: operatorv1.ExecutionStatus_EXECUTION_STATUS_COMPLETED}, nil
}

func TestExecutor_DeployJoinerJoinsAndMaterializesOperator(t *testing.T) {
	var events []string
	joiner := &fakeDeployJoiner{
		events: &events,
		operator: CampaignDataOperator{
			CampaignOperatorRuntime: CampaignOperatorRuntime{OperatorID: "op-c", OperatorSessionID: "op-c-session"},
			WorkingDirectory:        "/srv/op-c",
			Hostname:                "app-03",
			OS:                      "linux",
			Architecture:            "amd64",
		},
	}
	tools := &deployJoinTestTools{events: &events}
	sentinel := &deployJoinTestSentinel{}
	inference := &deployJoinTestInference{}
	ids := 0
	exec := newTestExecutor(t, CampaignAgentExecutorDeps{
		Inference: inference, Tools: tools, Sentinel: sentinel,
		NewID: func(prefix string) string {
			ids++
			return prefix + "-" + string(rune('a'+ids-1))
		},
		DeployJoiners: func(context.Context) (RosterDeployJoiner, error) { return joiner, nil },
	})
	var err error

	run := newTribunalAuthoringRun(t, false, &tribunalAuthoringInference{}, &tribunalAuthoringTools{})
	run.executor = exec
	run.tools, err = exec.catalog.Scope(ScenarioToolExpectations{
		AllowedTools: []string{constants.MCPToolOperatorDeploy, constants.MCPToolReadFile},
	})
	require.NoError(t, err)
	run.req.ScenarioInput = ScenarioInputFixture{
		UserPrompt: "Deploy app-03 and read config.",
		WorkspaceFiles: []ScenarioWorkspaceFile{
			workspaceFile("app-config", "app/config.yaml", "log_level: debug\n", false),
			onMembers(workspaceFile("pending", "inventory/pending.yaml", "host: app-03\n", false), 1, 2),
		},
	}
	run.trace.Roster = fleetRoster()[:2]

	require.NoError(t, run.loop(t.Context()))
	assert.True(t, joiner.closed)
	require.Len(t, run.trace.Roster, 3)
	require.Len(t, run.trace.RosterJoins, 1)
	assert.Equal(t, 3, run.trace.RosterJoins[0].Index)
	assert.Equal(t, "op-c", run.trace.RosterJoins[0].Runtime.OperatorID)
	assert.Equal(t, tools.deployCallID, run.trace.RosterJoins[0].JoinedAfterCall)

	expectedDepID := operatordeploy.DeploymentIDForExecution(tools.deployCallID, 0)
	require.Equal(t, []string{"watch:" + expectedDepID, "dispatch:" + tools.deployCallID, "approve:" + expectedDepID, "await:" + expectedDepID}, events, "WatchDeployment must run before DispatchAgentTool")
	assert.Contains(t, tools.dispatched, "op-c:"+string(constants.ActionTypeMcpCall))
	assert.Contains(t, sentinel.reads, "op-c:op-c-session:"+run.trace.Roster[2].ScenarioWorkspace().SentinelPath())

	var joinedConfigWritten, joinedPendingWritten bool
	for _, w := range tools.writtenFiles {
		if strings.HasPrefix(w, "op-c:") && strings.HasSuffix(w, "/app/config.yaml") {
			joinedConfigWritten = true
		}
		if strings.HasPrefix(w, "op-c:") && strings.HasSuffix(w, "/inventory/pending.yaml") {
			joinedPendingWritten = true
		}
	}
	assert.True(t, joinedConfigWritten, "shared workspace file should materialize on joined member [3]")
	assert.False(t, joinedPendingWritten, "member [1,2]-only file must not materialize on [3]")

	require.GreaterOrEqual(t, len(inference.requests), 2)
	assert.Contains(t, inference.requests[1], operatorv1.InferenceMessageRole_INFERENCE_MESSAGE_ROLE_USER.String()+":"+renderRosterUpdateMessage(run.trace.Roster[2]))

	t.Run("a run that declares operator_deploy without a joiner factory fails closed before its first turn", func(t *testing.T) {
		nilJoinerTools := &deployJoinTestTools{}
		nilJoinerInf := &deployJoinTestInference{}
		nilExec := newTestExecutor(t, CampaignAgentExecutorDeps{
			Inference: nilJoinerInf, Tools: nilJoinerTools, Sentinel: &deployJoinTestSentinel{},
			NewID: func(prefix string) string {
				ids++
				return prefix + "-" + string(rune('a'+ids-1))
			},
		})
		var err error
		nilRun := newTribunalAuthoringRun(t, false, &tribunalAuthoringInference{}, &tribunalAuthoringTools{})
		nilRun.executor = nilExec
		nilRun.tools, err = nilExec.catalog.Scope(ScenarioToolExpectations{AllowedTools: []string{constants.MCPToolOperatorDeploy}})
		require.NoError(t, err)
		nilRun.req.ScenarioInput = ScenarioInputFixture{UserPrompt: "Deploy app-03."}
		nilRun.trace.Roster = fleetRoster()[:2]

		err = nilRun.loop(t.Context())
		require.ErrorIs(t, err, constants.ErrEvaluationAssignmentExecutionFailed)
		require.ErrorIs(t, err, constants.ErrMissingRequiredField)
		assert.Empty(t, nilJoinerInf.requests, "no turn runs")
	})
}

// A failed enrollment-receipt fetch keeps its deployment tracked, so the
// loop's end records the embedded Operator's PLATFORM_ENROLLMENT_* receipts
// on the persist context instead of leaving them unclaimed in its bracket.
func TestAgentRun_AFailedEnrollmentReceiptFetchIsRecordedAtTheLoopEnd(t *testing.T) {
	inner := fmt.Errorf("gateway: %w", context.DeadlineExceeded)
	joiner := &fakeDeployJoiner{
		requestID:   "req-1",
		receipts:    []*operatorv1.EventReceipt{{TransactionId: "tx-create"}},
		receiptErrs: []error{inner},
	}
	run := &agentRun{joiner: joiner, trace: &AgentTrace{Roster: []AgentTraceRosterMember{{
		Index: 1, Runtime: AgentTraceRuntime{OperatorID: string(constants.DocIDEmbeddedOperator)},
	}}}}
	run.trackDeployCall("dep-1", "call-1")

	require.ErrorIs(t, run.recordDeployEnrollment(t.Context(), "call-1", "dep-1", "op-new"), context.DeadlineExceeded)
	assert.Empty(t, run.trace.DeployEnrollments)

	require.NoError(t, run.recordRemainingDeployEnrollments(t.Context()))
	require.Len(t, run.trace.DeployEnrollments, 1)
	assert.Equal(t, "call-1", run.trace.DeployEnrollments[0].CallID)
	assert.Equal(t, "dep-1", run.trace.DeployEnrollments[0].DeploymentID)
	assert.Equal(t, "req-1", run.trace.DeployEnrollments[0].RequestID)

	require.NoError(t, run.recordRemainingDeployEnrollments(t.Context()))
	assert.Len(t, run.trace.DeployEnrollments, 1, "a recorded deployment is recorded once")
	assert.Equal(t, 2, joiner.receiptCalls)
}

// A deadline error from inside a dispatch (an HTTP client timeout) while the
// assignment and its budget are live is a harness failure that keeps its
// real error, never a scenario timeout.
func TestExecutor_AnInnerDeadlineDuringDispatchIsNotATimeout(t *testing.T) {
	inner := fmt.Errorf("%w: gateway request: %w", constants.ErrEvaluationDispatchFailed, context.DeadlineExceeded)
	joiner := &fakeDeployJoiner{}
	tools := &deployJoinTestTools{dispatchErr: inner}
	exec := newTestExecutor(t, CampaignAgentExecutorDeps{
		Inference: &deployJoinTestInference{}, Tools: tools, Sentinel: &deployJoinTestSentinel{},
		DeployJoiners: func(context.Context) (RosterDeployJoiner, error) { return joiner, nil },
	})
	var err error
	run := newTribunalAuthoringRun(t, false, &tribunalAuthoringInference{}, &tribunalAuthoringTools{})
	run.executor = exec
	run.tools, err = exec.catalog.Scope(ScenarioToolExpectations{AllowedTools: []string{constants.MCPToolOperatorDeploy}})
	require.NoError(t, err)
	run.req.ScenarioInput = ScenarioInputFixture{UserPrompt: "Deploy app-03."}
	run.trace.Roster = fleetRoster()[:2]

	err = run.loop(t.Context())
	require.ErrorIs(t, err, constants.ErrEvaluationDispatchFailed, "the real error survives")
	assert.NotEqual(t, AgentTerminalClassificationTimeout, run.trace.TerminalClassification)
}

// Only the scenario budget or the assignment running out ends the loop as a
// timeout; any other loop error is an execution failure.
func TestAgentRun_EndLoopTimesOutOnlyWhenTheBudgetOrAssignmentRanOut(t *testing.T) {
	inner := fmt.Errorf("%w: gateway request: %w", constants.ErrEvaluationDispatchFailed, context.DeadlineExceeded)

	t.Run("an inner deadline while both are live is an execution failure", func(t *testing.T) {
		run := &agentRun{trace: &AgentTrace{}}
		err := run.endLoop(t.Context(), t.Context(), inner)
		require.ErrorIs(t, err, constants.ErrEvaluationAssignmentExecutionFailed)
		require.ErrorIs(t, err, constants.ErrEvaluationDispatchFailed)
		assert.Empty(t, run.trace.TerminalClassification)
	})
	t.Run("an expired budget is a timeout", func(t *testing.T) {
		budget, cancel := newScenarioBudget(t.Context(), time.Nanosecond)
		defer cancel()
		<-budget.Done()
		run := &agentRun{trace: &AgentTrace{}}
		require.NoError(t, run.endLoop(t.Context(), budget, inner))
		assert.Equal(t, AgentTerminalClassificationTimeout, run.trace.TerminalClassification)
	})
	t.Run("an expired assignment is a timeout", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(t.Context(), time.Now())
		defer cancel()
		<-ctx.Done()
		run := &agentRun{trace: &AgentTrace{TerminalClassification: AgentTerminalClassificationFinalDiagnosis}}
		require.NoError(t, run.endLoop(ctx, ctx, nil))
		assert.Equal(t, AgentTerminalClassificationTimeout, run.trace.TerminalClassification)
	})
	t.Run("a loop that ended on its own keeps its classification", func(t *testing.T) {
		run := &agentRun{trace: &AgentTrace{TerminalClassification: AgentTerminalClassificationFinalDiagnosis}}
		require.NoError(t, run.endLoop(t.Context(), t.Context(), nil))
		assert.Equal(t, AgentTerminalClassificationFinalDiagnosis, run.trace.TerminalClassification)
	})
}

func TestAgentToolSpec_OperatorDeployIsSingleTargetInBothConstructors(t *testing.T) {
	catalog, err := newAgentToolCatalog()
	require.NoError(t, err)
	spec, ok := catalog.Tool(constants.MCPToolOperatorDeploy)
	require.True(t, ok)
	assert.True(t, spec.SingleTarget)
	assert.Contains(t, spec.Description, "exactly one roster Operator", "the rule is stated in the tool's own description")

	read, ok := catalog.Tool(constants.MCPToolReadFile)
	require.True(t, ok)
	assert.False(t, read.SingleTarget)
	assert.NotContains(t, read.Description, "exactly one roster Operator", "no other tool's model input changes")
	assert.NotContains(t, harnessTargetOperatorsProperty.Description, "exactly one", "the shared property is unchanged")

	scope, err := catalog.Scope(ScenarioToolExpectations{AllowedTools: []string{constants.MCPToolOperatorDeploy}})
	require.NoError(t, err)
	declarations := scope.Declarations()
	require.Len(t, declarations, 1)
	recorded, err := agentToolSpecFromDeclaration(AgentTraceTool{
		Name: declarations[0].GetName(), Description: declarations[0].GetDescription(), JSONSchema: declarations[0].GetJsonSchema(),
	})
	require.NoError(t, err)
	assert.True(t, recorded.SingleTarget, "the verifier recomputes the same cap from the recorded declaration")
}

// fanOutTurn returns a signed-turn map holding one requested tool call.
func fanOutTurn(name, argumentsJSON string) map[string]*AgentModelCall {
	result := &operatorv1.InferenceResult{Parts: []*operatorv1.InferenceResponsePart{{
		Part: &operatorv1.InferenceResponsePart_ToolCall{ToolCall: &operatorv1.InferenceToolCall{CallId: "provider-1", Name: name, ArgumentsJson: argumentsJSON}},
	}}}
	return map[string]*AgentModelCall{"model-call-1": {InferenceResult: &AgentTraceInferenceResult{InferenceResult: result}}}
}

func TestVerifyFanOutGroup_SingleTargetTool(t *testing.T) {
	roster := fleetRoster()[1:]
	roster[0].Index, roster[1].Index = 1, 2
	spec, err := catalogToolSpec(constants.MCPToolOperatorDeploy)
	require.NoError(t, err)
	specs := map[string]agentToolSpec{spec.Name: spec}
	turns := fanOutTurn(spec.Name, `{"hostnames":["app-03"],"target_operators":["all"]}`)
	request := decodeAgentToolRequest(spec, true, `{"hostnames":["app-03"],"target_operators":["all"]}`)
	require.Nil(t, request.Failure)
	lead := AgentToolCall{
		CallID: "call-1", GroupID: "call-1", ModelCallID: "model-call-1", ProviderCallID: "provider-1",
		ToolName: spec.Name, ArgumentsJSON: request.ArgumentsJSON, TargetOperators: []string{"all"}, IsOperatorTool: true,
	}
	_, resolveErr := resolveRosterTargets(spec, roster, request.TargetSelectors, request.TargetsPresent)
	require.ErrorIs(t, resolveErr, constants.ErrHarnessTargetSingle)
	failure := targetResolutionFailure(resolveErr)
	rejection := failure.ResultJSON

	t.Run("a recorded rejection that matches the recomputed one verifies", func(t *testing.T) {
		record := lead
		record.ResultJSON = rejection
		record.Error = failure.Error
		record.ErrorType = failure.ErrorType
		record.IngressRefusalCode = failure.IngressRefusalCode
		require.NoError(t, verifyFanOutGroup(roster, turns, specs, []AgentToolCall{record}))
	})
	t.Run("a two-record deploy group is rejected", func(t *testing.T) {
		first, second := lead, lead
		first.TargetIndex, first.Success = 1, true
		second.CallID, second.TargetIndex, second.Success = "call-2", 2, true
		require.ErrorIs(t, verifyFanOutGroup(roster, turns, specs, []AgentToolCall{first, second}), constants.ErrHarnessFanOutMismatch)
	})
	t.Run("a recorded rejection with other text is rejected", func(t *testing.T) {
		record := lead
		record.ResultJSON = strings.Replace(rejection, "exactly one", "any", 1)
		require.ErrorIs(t, verifyFanOutGroup(roster, turns, specs, []AgentToolCall{record}), constants.ErrHarnessFanOutMismatch)
	})
	t.Run("a recorded rejection marked successful is rejected", func(t *testing.T) {
		record := lead
		record.ResultJSON = rejection
		record.Success = true
		require.ErrorIs(t, verifyFanOutGroup(roster, turns, specs, []AgentToolCall{record}), constants.ErrHarnessFanOutMismatch)
	})
}

func TestRunTool_SingleTargetToolRejectsAFleetBeforeDispatch(t *testing.T) {
	tools := &fleetTools{}
	run := newTribunalAuthoringRun(t, false, &tribunalAuthoringInference{}, &tribunalAuthoringTools{})
	run.executor.tools = tools
	run.trace.Roster = fleetRoster()
	catalog, err := newAgentToolCatalog()
	require.NoError(t, err)
	run.tools, err = catalog.Scope(ScenarioToolExpectations{AllowedTools: []string{constants.MCPToolOperatorDeploy}})
	require.NoError(t, err)

	group, err := run.runTool(t.Context(), 1, "model-call-1", &operatorv1.InferenceToolCall{
		CallId: "call-1", Name: constants.MCPToolOperatorDeploy, ArgumentsJson: `{"hostnames":["app-03"],"target_operators":["all"]}`,
	})
	require.NoError(t, err)
	require.Len(t, group, 1)
	assert.Zero(t, group[0].TargetIndex)
	assert.False(t, group[0].Success)
	assert.Equal(t, operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_MALFORMED_REQUEST.String(), group[0].ErrorType)
	assert.Equal(t, operatorv1.IngressRefusalCode_INGRESS_REFUSAL_CODE_MALFORMED_REQUEST, group[0].IngressRefusalCode)
	assert.Equal(t, constants.ErrHarnessTargetSingle.Error(), group[0].Error)
	assert.Empty(t, tools.targets, "a deploy to more than one target dispatches nothing")
}

// deployJoinRun runs one operator_deploy turn on a two-member roster whose
// deploy joins the joiner's Operator, and returns the run and its loop error.
func deployJoinRun(t *testing.T, joined CampaignDataOperator) (*agentRun, error) {
	t.Helper()
	joiner := &fakeDeployJoiner{operator: joined}
	ids := 0
	exec := newTestExecutor(t, CampaignAgentExecutorDeps{
		Inference: &deployJoinTestInference{}, Tools: &deployJoinTestTools{}, Sentinel: &deployJoinTestSentinel{},
		NewID: func(prefix string) string {
			ids++
			return prefix + "-" + string(rune('a'+ids-1))
		},
		DeployJoiners: func(context.Context) (RosterDeployJoiner, error) { return joiner, nil },
	})
	var err error
	run := newTribunalAuthoringRun(t, false, &tribunalAuthoringInference{}, &tribunalAuthoringTools{})
	run.executor = exec
	run.tools, err = exec.catalog.Scope(ScenarioToolExpectations{AllowedTools: []string{constants.MCPToolOperatorDeploy, constants.MCPToolReadFile}})
	require.NoError(t, err)
	run.req.ScenarioInput = ScenarioInputFixture{UserPrompt: "Deploy app-03 and read config."}
	run.trace.Roster = fleetRoster()[:2]
	return run, run.loop(t.Context())
}

func TestExecutor_JoinedMemberTakesOnlyHeartbeatFacts(t *testing.T) {
	t.Run("a heartbeat with no hostname joins with no hostname", func(t *testing.T) {
		run, err := deployJoinRun(t, CampaignDataOperator{
			CampaignOperatorRuntime: CampaignOperatorRuntime{OperatorID: "op-c", OperatorSessionID: "op-c-session"},
			WorkingDirectory:        "/srv/op-c",
		})
		require.NoError(t, err)
		require.Len(t, run.trace.Roster, 3)
		joined := run.trace.Roster[2]
		assert.Empty(t, joined.Hostname, "the member never takes the hostname the model sent")
		_, resolveErr := resolveRosterTargets(agentToolSpec{}, run.trace.Roster, []string{"app-03"}, true)
		require.ErrorIs(t, resolveErr, constants.ErrHarnessTargetUnknown, "the model's hostname is not a selector for the joined member")
	})
	t.Run("a heartbeat with no working directory fails the join", func(t *testing.T) {
		_, err := deployJoinRun(t, CampaignDataOperator{
			CampaignOperatorRuntime: CampaignOperatorRuntime{OperatorID: "op-c", OperatorSessionID: "op-c-session"},
			Hostname:                "app-03",
		})
		require.ErrorIs(t, err, constants.ErrEvaluationAssignmentExecutionFailed)
	})
}

func TestGatewayDeployJoiner_ForgetsEveryWatch(t *testing.T) {
	joiner := &GatewayDeployJoiner{events: operatordeploy.NewDeploymentEvents(), watches: make(map[string]*operatordeploy.DeploymentWatch)}
	require.NoError(t, joiner.WatchDeployment(t.Context(), "deploy-1"))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := joiner.AwaitJoinedOperator(ctx, "deploy-1")
	require.ErrorIs(t, err, constants.ErrOperatorDeployFailed)
	assert.Empty(t, joiner.watches, "an awaited watch is removed when the wait returns")

	require.NoError(t, joiner.WatchDeployment(t.Context(), "deploy-2"))
	joiner.Close()
	assert.Empty(t, joiner.watches, "Close releases every unclaimed watch")
	assert.Zero(t, joiner.events.Watching(), "the event stream holds no watch after Close")
}

func TestGatewayDeployJoiner_ApproveDeployment(t *testing.T) {
	t.Run("rejects deployment not watched by this run", func(t *testing.T) {
		called := false
		joiner := &GatewayDeployJoiner{
			events:  operatordeploy.NewDeploymentEvents(),
			watches: make(map[string]*operatordeploy.DeploymentWatch),
			approveEnrollment: func(context.Context, models.PlatformEnrollmentDecisionTarget) error {
				called = true
				return nil
			},
		}
		err := joiner.ApproveDeployment(t.Context(), DeployEnrollmentTarget{
			DeploymentID: "foreign-deploy",
			Fingerprints: models.PlatformEnrollmentCSRFingerprints{Operator: "op", AuditorKey: "auditor"},
		})
		require.ErrorIs(t, err, constants.ErrOperatorDeployFailed)
		assert.False(t, called, "foreign deployment must never invoke the approver")
	})

	t.Run("passes announced request ID and worker fingerprints to approver", func(t *testing.T) {
		events := operatordeploy.NewDeploymentEvents()
		var gotTarget models.PlatformEnrollmentDecisionTarget
		joiner := &GatewayDeployJoiner{
			events:  events,
			watches: make(map[string]*operatordeploy.DeploymentWatch),
			approveEnrollment: func(_ context.Context, target models.PlatformEnrollmentDecisionTarget) error {
				gotTarget = target
				return nil
			},
		}
		require.NoError(t, joiner.WatchDeployment(t.Context(), "deploy-1"))
		joiner.watches["deploy-1"].SetRequest("req-1")
		wantFps := models.PlatformEnrollmentCSRFingerprints{Operator: "sha256:op", AuditorKey: "sha256:auditor"}
		require.NoError(t, joiner.ApproveDeployment(t.Context(), DeployEnrollmentTarget{
			DeploymentID: "deploy-1",
			Fingerprints: wantFps,
		}))
		assert.Equal(t, models.PlatformEnrollmentDecisionTarget{RequestID: "req-1", Fingerprints: wantFps}, gotTarget)
	})

	t.Run("preserves announced request ID when approver fails closed", func(t *testing.T) {
		joiner := &GatewayDeployJoiner{
			events:     operatordeploy.NewDeploymentEvents(),
			watches:    make(map[string]*operatordeploy.DeploymentWatch),
			requestIDs: make(map[string]string),
			approveEnrollment: func(context.Context, models.PlatformEnrollmentDecisionTarget) error {
				return constants.ErrPlatformEnrollmentCSRMismatch
			},
		}
		require.NoError(t, joiner.WatchDeployment(t.Context(), "deploy-fail"))
		joiner.watches["deploy-fail"].SetRequest("req-fail")
		err := joiner.ApproveDeployment(t.Context(), DeployEnrollmentTarget{DeploymentID: "deploy-fail"})
		require.ErrorIs(t, err, constants.ErrPlatformEnrollmentCSRMismatch)
		assert.Empty(t, joiner.watches)
		assert.Equal(t, "req-fail", joiner.requestIDs["deploy-fail"])
	})

	t.Run("surfaces pending notice when no approver is configured", func(t *testing.T) {
		var noticedDep, noticedReq string
		joiner := &GatewayDeployJoiner{
			events:  operatordeploy.NewDeploymentEvents(),
			watches: make(map[string]*operatordeploy.DeploymentWatch),
			pendingNotice: func(depID, reqID string) {
				noticedDep, noticedReq = depID, reqID
			},
		}
		require.NoError(t, joiner.WatchDeployment(t.Context(), "deploy-2"))
		joiner.watches["deploy-2"].SetRequest("req-2")
		require.NoError(t, joiner.ApproveDeployment(t.Context(), DeployEnrollmentTarget{DeploymentID: "deploy-2"}))
		assert.Equal(t, "deploy-2", noticedDep)
		assert.Equal(t, "req-2", noticedReq)
	})
}

func TestExecutor_BuildsTheDeployJoinerOncePerRunThatDeclaresDeploy(t *testing.T) {
	for name, tc := range map[string]struct {
		tools []string
		want  int
	}{
		"declared":     {tools: []string{constants.MCPToolOperatorDeploy, constants.MCPToolReadFile}, want: 1},
		"not declared": {tools: []string{constants.MCPToolReadFile}, want: 0},
	} {
		t.Run(name, func(t *testing.T) {
			built := 0
			joiner := &fakeDeployJoiner{operator: CampaignDataOperator{
				CampaignOperatorRuntime: CampaignOperatorRuntime{OperatorID: "op-c", OperatorSessionID: "op-c-session"},
				WorkingDirectory:        "/srv/op-c",
			}}
			ids := 0
			exec := newTestExecutor(t, CampaignAgentExecutorDeps{
				Inference: &deployJoinTestInference{}, Tools: &deployJoinTestTools{}, Sentinel: &deployJoinTestSentinel{},
				NewID: func(prefix string) string {
					ids++
					return prefix + "-" + string(rune('a'+ids-1))
				},
				DeployJoiners: func(context.Context) (RosterDeployJoiner, error) {
					built++
					return joiner, nil
				},
			})
			run := newTribunalAuthoringRun(t, false, &tribunalAuthoringInference{}, &tribunalAuthoringTools{})
			run.executor = exec
			var err error
			run.tools, err = exec.catalog.Scope(ScenarioToolExpectations{AllowedTools: tc.tools})
			require.NoError(t, err)
			run.req.ScenarioInput = ScenarioInputFixture{UserPrompt: "Deploy app-03 and read config."}
			run.trace.Roster = fleetRoster()[:2]
			_ = run.loop(t.Context())
			assert.Equal(t, tc.want, built)
			assert.Equal(t, tc.want == 1, joiner.closed, "the run closes the joiner it built")
		})
	}
}

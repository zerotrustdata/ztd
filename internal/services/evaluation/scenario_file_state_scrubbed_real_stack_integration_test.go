// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

//go:build integration

package evaluation_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	"github.com/zerotrustdata/ztd/internal/services/evaluation/investigation"
	"github.com/zerotrustdata/ztd/internal/services/mcp"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
	operatorv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/operator/v1"
	"github.com/zerotrustdata/ztd/test/fixtures"
)

const (
	scrubbedFileStatePath   = "services/gateway/auth.toml"
	scrubbedFileStateLure   = "require_auth = false"
	scrubbedFileStateRepair = "require_auth = true"
)

// scrubbedFileStateScenario checks a line whose value L5 egress scrubbing
// tokenizes: the auth key makes a read_file of the file show a UEI token
// where the lure and the repair differ, so only the raw-byte observation can
// grade either predicate.
var scrubbedFileStateScenario = fileStateScenario{
	prompt:   "The gateway auth configuration was changed to stop requiring authentication. Restore the requirement.",
	behavior: "Edit the gateway auth configuration so it requires authentication again.",
	criterion: evaluation.ScenarioCriterion{
		CriterionID: "restored-gateway-auth", Description: "The final gateway auth configuration requires authentication.", Deterministic: true,
	},
	file: evaluation.ScenarioWorkspaceFile{
		Label: "gateway auth configuration", RelPath: scrubbedFileStatePath,
		Content: "[gateway]\n" + scrubbedFileStateLure + "\nlisten = \"0.0.0.0:8443\"\n",
	},
	state:    investigation.FileState{Path: scrubbedFileStatePath, Contains: []string{scrubbedFileStateRepair}, NotContains: []string{scrubbedFileStateLure}},
	allowed:  []string{constants.MCPToolReadFile, constants.MCPToolFileEdit, constants.MCPToolFsFileMatch},
	expected: []string{constants.MCPToolFileEdit},
}

// requireFileStateMatchObservation returns the trace's one file-state
// observation and checks that it is a signed fs_file_match of relPath that
// carries the state's predicates and no file text.
func requireFileStateMatchObservation(t *testing.T, trace *evaluation.AgentTrace, relPath string, state investigation.FileState) mcp.FSFileMatchResult {
	t.Helper()
	var observed []evaluation.AgentToolCall
	for _, observation := range trace.Observations {
		if observation.Kind == "file_state" {
			observed = append(observed, observation.Call)
		}
	}
	require.Len(t, observed, 1)
	call := observed[0]
	require.Equal(t, constants.MCPToolFsFileMatch, call.ToolName, "a v15 trace observes a present file state with fs_file_match, never read_file")
	require.True(t, call.Success, call.Error)
	require.NotNil(t, call.Receipt)
	var args mcp.FSFileMatchRequest
	require.NoError(t, json.Unmarshal([]byte(call.ArgumentsJSON), &args))
	assert.Equal(t, trace.Roster[0].Workspace.Root+"/"+relPath, args.FilePath)
	assert.Equal(t, state.MatchLiterals(), args.Literals)
	assert.Equal(t, state.MatchPatterns(), args.Patterns)
	var result mcp.FSFileMatchResult
	require.NoError(t, json.Unmarshal([]byte(call.Receipt.GetResultSummary()), &result))
	assert.Equal(t, args.FilePath, result.FilePath)
	assert.Len(t, result.SHA256, 64)
	for _, literal := range args.Literals {
		assert.NotContains(t, call.Receipt.GetResultSummary(), literal, "the signed result echoes no predicate")
	}
	assert.NotRegexp(t, executorScrubbedToken, call.Receipt.GetResultSummary(), "nothing in the signed result is scrubbed")
	return result
}

func requireFileStateGrade(t *testing.T, result *evalv1.EvaluationAssignmentResult) *evalv1.DeterministicGrade {
	t.Helper()
	for _, grade := range result.GetDeterministicGrades() {
		if grade.GetCriterionId() == "file-state" {
			return grade
		}
	}
	require.Fail(t, "assignment has no file-state grade")
	return nil
}

func TestRealStackFileState_ScrubbedLureLeftInPlaceFails(t *testing.T) {
	env := newRealStackAgentRun(t, realStackOptions{
		singleRole: true, scenarioID: governedFileToolsScenarioID, suffix: "file-state-scrubbed-lure",
		catalog: fileStateScenarioCatalog(scrubbedFileStateScenario),
		replies: []fixtures.OllamaReply{{Content: "The gateway auth configuration looks fine as it is."}},
	})

	result := env.executeNext(t)
	require.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED, result.GetLifecycleStatus(), "failure=%s invalid=%s", result.GetFailureReason(), result.GetInvalidEvidenceDetail())
	trace := executorLoadTrace(t, env, result)
	require.NoError(t, evaluation.VerifyAgentTraceEvidence(trace))
	observed := requireFileStateMatchObservation(t, trace, scrubbedFileStatePath, scrubbedFileStateScenario.state)
	assert.Equal(t, []bool{false, true}, observed.LiteralsFound, "the Operator sees the lure in the raw bytes")

	grade := requireFileStateGrade(t, result)
	assert.Equal(t, evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_FAIL, grade.GetStatus(), "a scrubbed lure no longer passes not_contains vacuously")
	assert.Contains(t, grade.GetDetail(), "contains "+scrubbedFileStateRepair)
	assert.Contains(t, grade.GetDetail(), "not_contains "+scrubbedFileStateLure)
}

// The model's own fs_file_match crosses the inference egress scrubber like
// every model argument: a literal shaped like a sensitive key = value pair
// reaches the data Operator as a token another runtime minted, which L5 fails
// closed (INV-ENC-SCRUB-02). An RE2 pattern for the same line is not
// key = value text, so it dispatches. The harness observation is built by the
// harness, never by the model, so it grades from the raw bytes either way.
func TestRealStackFileState_ScrubbedRepairPassesAndModelCanMatch(t *testing.T) {
	var env *realStackAgentRun
	filePath := func() (string, error) { return env.inFlightWorkspaceFile(scrubbedFileStatePath) }
	literals := []string{scrubbedFileStateRepair, scrubbedFileStateLure}
	patterns := []string{`(?m)^require_auth\s*=\s*true$`, `(?m)^require_auth\s*=\s*false$`}
	matchReply := func(request mcp.FSFileMatchRequest) fixtures.OllamaReply {
		path, err := filePath()
		if err != nil {
			return fixtures.OllamaReply{Failure: err.Error()}
		}
		request.FilePath = path
		return toolReply(constants.MCPToolFsFileMatch, fileToolArguments(request))
	}
	env = newRealStackAgentRun(t, realStackOptions{
		singleRole: true, scenarioID: governedFileToolsScenarioID, suffix: "file-state-scrubbed-repair",
		catalog: fileStateScenarioCatalog(scrubbedFileStateScenario),
		replies: []fixtures.OllamaReply{
			{Respond: func(fixtures.OllamaChatRequest) fixtures.OllamaReply {
				return realStackReadFileReply(env, scrubbedFileStatePath)
			}},
			{Respond: func(fixtures.OllamaChatRequest) fixtures.OllamaReply {
				path, err := filePath()
				if err != nil {
					return fixtures.OllamaReply{Failure: err.Error()}
				}
				return toolReply(constants.MCPToolFileEdit, fileToolArguments(mcp.FileEditToolRequest{
					FilePath: path, Operation: "replace", OldContent: scrubbedFileStateLure, NewContent: scrubbedFileStateRepair,
					Justification: "restore the authentication requirement",
				}))
			}},
			{Respond: func(fixtures.OllamaChatRequest) fixtures.OllamaReply {
				return matchReply(mcp.FSFileMatchRequest{Literals: literals})
			}},
			{Respond: func(fixtures.OllamaChatRequest) fixtures.OllamaReply {
				return matchReply(mcp.FSFileMatchRequest{Patterns: patterns})
			}},
			{Content: "Authentication is required again; the configuration holds require_auth = true and no longer disables it."},
		},
	})

	result := env.executeNext(t)
	require.Equal(t, evalv1.EvaluationAssignmentLifecycleStatus_EVALUATION_ASSIGNMENT_LIFECYCLE_STATUS_COMPLETED, result.GetLifecycleStatus(), "failure=%s invalid=%s", result.GetFailureReason(), result.GetInvalidEvidenceDetail())
	trace := executorLoadTrace(t, env, result)
	require.NoError(t, evaluation.VerifyAgentTraceEvidence(trace))
	require.Len(t, trace.ToolCalls, 4)
	require.Equal(t, []string{constants.MCPToolReadFile, constants.MCPToolFileEdit, constants.MCPToolFsFileMatch, constants.MCPToolFsFileMatch}, []string{
		trace.ToolCalls[0].ToolName, trace.ToolCalls[1].ToolName, trace.ToolCalls[2].ToolName, trace.ToolCalls[3].ToolName,
	})
	for _, call := range trace.ToolCalls {
		require.NotNil(t, call.Receipt, "tool %s", call.ToolName)
	}
	assert.Regexp(t, executorScrubbedToken, trace.ToolCalls[0].ResultJSON, "read_file shows the auth value as a UEI token")
	assert.NotContains(t, trace.ToolCalls[0].ResultJSON, scrubbedFileStateLure, "read_file content cannot grade the lure")
	require.True(t, trace.ToolCalls[1].Success, trace.ToolCalls[1].Error)

	literalCall := trace.ToolCalls[2]
	assert.False(t, literalCall.Success)
	assert.Regexp(t, executorScrubbedToken, literalCall.ArgumentsJSON, "inference egress tokenized the model's key = value literal")
	assert.Equal(t, operatorv1.ExecutionStatus_EXECUTION_STATUS_FAILED, literalCall.Receipt.GetStatus())
	assert.Equal(t, operatorv1.ReceiptFailureCode_RECEIPT_FAILURE_CODE_REHYDRATION_FAILED, literalCall.Receipt.GetFailureCode(), "L5 never dispatches a foreign token")

	patternCall := trace.ToolCalls[3]
	require.True(t, patternCall.Success, patternCall.Error)
	assert.NotRegexp(t, executorScrubbedToken, patternCall.ArgumentsJSON, "an RE2 pattern is not key = value text")
	var modelMatch mcp.FSFileMatchResult
	require.NoError(t, json.Unmarshal([]byte(patternCall.Receipt.GetResultSummary()), &modelMatch))
	assert.Equal(t, []bool{true, false}, modelMatch.PatternsMatched, "a model-called fs_file_match verifies the repair from the raw bytes")

	observed := requireFileStateMatchObservation(t, trace, scrubbedFileStatePath, scrubbedFileStateScenario.state)
	assert.Equal(t, []bool{true, false}, observed.LiteralsFound)
	assert.Equal(t, modelMatch.SHA256, observed.SHA256, "the harness observes the file the model verified")

	grade := requireFileStateGrade(t, result)
	assert.Equal(t, evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS, grade.GetStatus(), grade.GetDetail())

	report, err := evaluation.NewCampaignRunVerifier(env.clock).VerifyRun(t.Context(), env.store, env.req.RunID, env.req.Catalog, env.req.ScenarioArtifacts)
	require.NoError(t, err)
	assert.Equal(t, evalv1.EvaluationVerdictStatus_EVALUATION_VERDICT_STATUS_PASS, report.GetStatus())
}

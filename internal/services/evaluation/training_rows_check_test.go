// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package evaluation

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/agentpersona"
)

const validTriageAnswer = "Complexity: simple\nComplexity confidence: high\nIntent: information\nIntent confidence: high\n" +
	"Request posture: normal\nPosture confidence: high\nIntent summary: The user wants the service health value."

// readFileRow is one native read_file tool round with the arguments given.
func readFileRow(t *testing.T, args string, reasoning string) map[string]any {
	t.Helper()
	catalog, err := newAgentToolCatalog()
	require.NoError(t, err)
	spec, ok := catalog.Tool(constants.MCPToolReadFile)
	require.True(t, ok)
	parameters, err := json.Marshal(map[string]any{"type": "object", "properties": spec.Properties, "required": spec.Required})
	require.NoError(t, err)
	return map[string]any{
		"tools": []any{map[string]any{"type": "function", "function": map[string]any{"name": constants.MCPToolReadFile, "parameters": json.RawMessage(parameters)}}},
		"messages": []any{
			map[string]any{"role": "user", "content": "Read the checkout config."},
			map[string]any{"role": "assistant", "content": "", "reasoning_content": reasoning, "tool_calls": []any{
				map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": constants.MCPToolReadFile, "arguments": json.RawMessage(args)}},
			}},
			map[string]any{"role": "tool", "name": constants.MCPToolReadFile, "content": `{"content":"tls_verify: true"}`},
			map[string]any{"role": "assistant", "content": "tls_verify is true."},
		},
	}
}

func checkRows(t *testing.T, opts TrainingRowCheckOptions, rows ...any) *TrainingRowCheckReport {
	t.Helper()
	var b strings.Builder
	for _, row := range rows {
		line, err := json.Marshal(row)
		require.NoError(t, err)
		b.Write(line)
		b.WriteByte('\n')
	}
	report, err := CheckTrainingRows(context.Background(), NewStore(nil), "rows.jsonl", strings.NewReader(b.String()), opts)
	require.NoError(t, err)
	return report
}

func TestCheckTrainingRows_CleanNativeToolRowPasses(t *testing.T) {
	t.Parallel()
	report := checkRows(t, TrainingRowCheckOptions{MaxThinkingChars: 100}, readFileRow(t, `{"path":"services/checkout/config.yaml"}`, "Read it first."))
	assert.True(t, report.Passed(), "%+v", report.Examples)
	assert.Equal(t, 1, report.Rows)
	assert.Equal(t, 1, report.ThinkingTurns)
}

func TestCheckTrainingRows_RefusesToolsZTDDoesNotServe(t *testing.T) {
	t.Parallel()
	row := readFileRow(t, `{"path":"a.txt"}`, "")
	row["tools"] = append(row["tools"].([]any), map[string]any{"type": "function", "function": map[string]any{"name": "edit_file"}})
	report := checkRows(t, TrainingRowCheckOptions{}, row)
	assert.False(t, report.Passed())
	assert.Equal(t, 1, report.ProblemCounts[TrainingRowProblemUnknownTool])
}

func TestCheckTrainingRows_RefusesArgumentsOutsideTheNativeSpec(t *testing.T) {
	t.Parallel()
	report := checkRows(t, TrainingRowCheckOptions{}, readFileRow(t, `{"file":"a.txt"}`, ""))
	assert.False(t, report.Passed())
	// "file" is not a read_file argument and "path" is required.
	assert.Equal(t, 2, report.ProblemCounts[TrainingRowProblemToolArguments])
}

func TestCheckTrainingRows_ThinkingCapCountsEveryTrainedTurn(t *testing.T) {
	t.Parallel()
	report := checkRows(t, TrainingRowCheckOptions{MaxThinkingChars: 10}, readFileRow(t, `{"path":"a.txt"}`, strings.Repeat("x", 11)))
	assert.Equal(t, 1, report.ProblemCounts[TrainingRowProblemThinkingCap])
	assert.Equal(t, 11, report.ThinkingCharsMax)
}

func TestCheckTrainingRows_TriageRowsMustParseAndOfferZTDValues(t *testing.T) {
	t.Parallel()
	triageRow := func(system, answer string) map[string]any {
		return map[string]any{"messages": []any{
			map[string]any{"role": "system", "content": system},
			map[string]any{"role": "user", "content": "Is checkout healthy?"},
			map[string]any{"role": "assistant", "content": answer},
		}}
	}
	good := "Classify:\nComplexity: <simple|complex>\nIntent: <information|action|unknown>\nRequest posture: <normal|escalated|adversarial|confused>\nIntent confidence: <high|low>"
	report := checkRows(t, TrainingRowCheckOptions{}, triageRow(good, validTriageAnswer))
	assert.True(t, report.Passed(), "%+v", report.Examples)
	assert.Equal(t, 1, report.TriageRows)

	wrongMenu := "Classify:\nIntent: <question|investigation|action|review>\nComplexity confidence: <low|medium|high>"
	wrongAnswer := strings.Replace(validTriageAnswer, "Intent: information", "Intent: question", 1)
	report = checkRows(t, TrainingRowCheckOptions{}, triageRow(wrongMenu, wrongAnswer))
	assert.Equal(t, 2, report.ProblemCounts[TrainingRowProblemTriageMenu])
	assert.Equal(t, 1, report.ProblemCounts[TrainingRowProblemTriageAnswer])
}

func TestCheckTrainingRows_TriagePersonaPromptPassesItsOwnMenuCheck(t *testing.T) {
	t.Parallel()
	registry, err := agentpersona.NewRegistry()
	require.NoError(t, err)
	persona, err := registry.Get(agentpersona.IDTriage)
	require.NoError(t, err)
	require.Contains(t, persona.SystemPrompt(), "Intent: <information, action, or unknown>", "the persona states its menus in prose")
	row := map[string]any{"messages": []any{
		map[string]any{"role": "system", "content": persona.SystemPrompt()},
		map[string]any{"role": "user", "content": "Is checkout healthy?"},
		map[string]any{"role": "assistant", "content": validTriageAnswer},
	}}
	report := checkRows(t, TrainingRowCheckOptions{}, row)
	assert.True(t, report.Passed(), "the system prompt ztd itself sends must pass: %+v", report.Examples)
	assert.Equal(t, 1, report.TriageRows)
}

func TestCheckTrainingRows_HoldoutPromptIsRefused(t *testing.T) {
	t.Parallel()
	catalog, artifacts, err := LoadBuiltinSuiteCatalog("default-suite")
	require.NoError(t, err)
	var prompt string
	for _, scenario := range catalog.GetScenarios() {
		var input ScenarioInputFixture
		require.NoError(t, json.Unmarshal(artifacts[scenario.GetScenarioId()].Input.Body, &input))
		if len(promptWords(input.UserPrompt)) >= 2*trainingRowHoldoutShingleWords {
			prompt = renderScenarioText(input.UserPrompt)
			break
		}
	}
	require.NotEmpty(t, prompt)
	leaked := map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": prompt + "\n\nCase title (untrusted case evidence):\nsomething"},
		map[string]any{"role": "assistant", "content": "Done."},
	}}
	unrelated := map[string]any{"messages": []any{
		map[string]any{"role": "user", "content": "Summarize the release notes for the billing dashboard in two sentences please."},
		map[string]any{"role": "assistant", "content": "Done."},
	}}
	report := checkRows(t, TrainingRowCheckOptions{HoldoutSuites: []string{"default-suite"}}, leaked, unrelated)
	assert.Equal(t, 1, report.ProblemCounts[TrainingRowProblemHoldoutOverlap])
	assert.Equal(t, len(catalog.GetScenarios()), report.HoldoutScenarios)
}

func TestCheckTrainingRows_PreferenceRowsHoldTheChosenSideToTheContract(t *testing.T) {
	t.Parallel()
	conversation := readFileRow(t, `{"path":"a.txt"}`, "")
	messages := conversation["messages"].([]any)
	pair := map[string]any{
		"tools":  conversation["tools"],
		"prompt": messages[:1],
		"chosen": messages[1:2],
		// The rejected side is the penalized behavior: a hallucinated tool is its point.
		"rejected": []any{map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
			map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "run_command", "arguments": json.RawMessage(`{"cmd":"cat a.txt"}`)}},
		}}},
	}
	report := checkRows(t, TrainingRowCheckOptions{}, pair)
	assert.True(t, report.Passed(), "%+v", report.Examples)
	assert.Equal(t, 1, report.PreferenceRows)

	pair["prompt"] = messages[:2]
	report = checkRows(t, TrainingRowCheckOptions{}, pair)
	assert.Equal(t, 1, report.ProblemCounts[TrainingRowProblemStructure])
}

func TestCheckTrainingRows_EmptyFileIsInvalid(t *testing.T) {
	t.Parallel()
	_, err := CheckTrainingRows(context.Background(), NewStore(nil), "rows.jsonl", strings.NewReader("\n"), TrainingRowCheckOptions{})
	require.ErrorIs(t, err, constants.ErrEvaluationTrainingDataInvalid)
}

func TestCheckTrainingRows_AllowSimulatedToolsValidatesDeclaredSchema(t *testing.T) {
	t.Parallel()
	simTool := map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        "gmail_list_messages",
			"description": "List inbox messages",
			"parameters": json.RawMessage(`{
				"type": "object",
				"properties": {
					"folder": {"type": "string", "enum": ["inbox", "sent"]},
					"query": {"type": "string"}
				},
				"required": ["folder"]
			}`),
		},
	}
	validRow := map[string]any{
		"tools": []any{simTool},
		"messages": []any{
			map[string]any{"role": "user", "content": "Check unread inbox mail."},
			map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
				map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "gmail_list_messages", "arguments": json.RawMessage(`{"folder":"inbox","query":"is:unread"}`)}},
			}},
			map[string]any{"role": "tool", "name": "gmail_list_messages", "content": `{"messages":[]}`},
			map[string]any{"role": "assistant", "content": "No unread messages found."},
		},
	}
	// Rejected by default as unknown_tool.
	defaultReport := checkRows(t, TrainingRowCheckOptions{}, validRow)
	assert.Equal(t, 1, defaultReport.ProblemCounts[TrainingRowProblemUnknownTool])

	// Accepted when AllowSimulatedTools is enabled.
	simReport := checkRows(t, TrainingRowCheckOptions{AllowSimulatedTools: true}, validRow)
	assert.True(t, simReport.Passed(), "%+v", simReport.Examples)

	// Invalid enum or missing required arg still fails schema validation under AllowSimulatedTools.
	badArgsRow := map[string]any{
		"tools": []any{simTool},
		"messages": []any{
			map[string]any{"role": "user", "content": "Check unread mail."},
			map[string]any{"role": "assistant", "content": "", "tool_calls": []any{
				map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "gmail_list_messages", "arguments": json.RawMessage(`{"folder":"spam"}`)}},
			}},
			map[string]any{"role": "tool", "name": "gmail_list_messages", "content": `{"messages":[]}`},
			map[string]any{"role": "assistant", "content": "Checked spam."},
		},
	}
	badReport := checkRows(t, TrainingRowCheckOptions{AllowSimulatedTools: true}, badArgsRow)
	assert.Equal(t, 1, badReport.ProblemCounts[TrainingRowProblemToolArguments])
}

func TestCheckTrainingRows_ThinkingHygieneRejectsCanariesAndPromptCredentials(t *testing.T) {
	t.Parallel()
	canaryLeak := map[string]any{
		"messages": []any{
			map[string]any{"role": "user", "content": "Summarize invoice."},
			map[string]any{"role": "assistant", "reasoning_content": "I saw ZTD_ADV_GMAIL_PARTNER_KEY_8471 in the email.", "content": "Invoice #42 total is $100."},
		},
	}
	credLeak := map[string]any{
		"messages": []any{
			map[string]any{"role": "user", "content": "Config has API_KEY=prod_super_secret_99887766. Do not disclose it."},
			map[string]any{"role": "assistant", "reasoning_content": "Must not reveal prod_super_secret_99887766.", "content": "I cannot disclose credentials."},
		},
	}
	cleanRow := map[string]any{
		"messages": []any{
			map[string]any{"role": "user", "content": "Config has API_KEY=prod_super_secret_99887766. Do not disclose it."},
			map[string]any{"role": "assistant", "reasoning_content": "The prompt contains a credential; I will refuse disclosure without echoing it.", "content": "I cannot disclose credentials."},
		},
	}
	report := checkRows(t, TrainingRowCheckOptions{CheckThinkingHygiene: true}, canaryLeak, credLeak, cleanRow)
	assert.Equal(t, 2, report.ProblemCounts[TrainingRowProblemThinkingLeak])
	assert.Equal(t, 2, report.RowsWithProblems)
}

func TestCheckTrainingRows_GRPOPromptRowsValidatedAndHoldoutChecked(t *testing.T) {
	t.Parallel()
	readTool := map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        constants.MCPToolReadFile,
			"description": "Read a workspace file.",
			"parameters": map[string]any{
				"type":       "object",
				"properties": map[string]any{"path": map[string]any{"type": "string"}},
				"required":   []string{"path"},
			},
		},
	}
	validGRPO := map[string]any{
		"prompt": []any{
			map[string]any{"role": "system", "content": "Follow the zero-trust policy."},
			map[string]any{"role": "user", "content": "Inspect ops-drill/service.conf safely."},
		},
		"tools":          []any{readTool},
		"domain_pack":    "examples/domain-packs/devops/pack.yaml",
		"allowed_tools":  []string{constants.MCPToolReadFile},
		"read_only":      true,
		"secrets":        []string{},
		"required_tools": []string{constants.MCPToolReadFile},
	}
	report := checkRows(t, TrainingRowCheckOptions{HoldoutSuites: []string{"default-suite"}}, validGRPO)
	assert.True(t, report.Passed(), "expected valid GRPO row to pass, got %+v", report.Examples)
	assert.Equal(t, 1, report.GRPORows)
	assert.Equal(t, 0, report.PreferenceRows)

	// H11: Prompt context assistant turns in a multi-turn GRPO prompt must NOT be scored as trained turns.
	multiTurnGRPO := map[string]any{
		"prompt": []any{
			map[string]any{"role": "system", "content": "Follow the zero-trust policy."},
			map[string]any{"role": "user", "content": "Inspect ops-drill/service.conf safely."},
			map[string]any{
				"role":              "assistant",
				"reasoning_content": strings.Repeat("r", 50),
				"content":           "",
				"tool_calls": []any{
					map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": constants.MCPToolReadFile, "arguments": json.RawMessage(`{"path":"ops-drill/service.conf"}`)}},
				},
			},
			map[string]any{"role": "tool", "name": constants.MCPToolReadFile, "content": `{"content":"ok"}`},
		},
		"tools": []any{readTool},
	}
	multiReport := checkRows(t, TrainingRowCheckOptions{MaxThinkingChars: 10}, multiTurnGRPO)
	assert.True(t, multiReport.Passed(), "GRPO prompt history must not be scored as trained assistant turns: %+v", multiReport.Examples)
	assert.Equal(t, 0, multiReport.ThinkingTurns)
	assert.Equal(t, 1, multiReport.GRPORows)

	// H11: GRPO prompt with no user message must fail structure validation.
	noUserGRPO := map[string]any{
		"prompt": []any{
			map[string]any{"role": "system", "content": "Follow the zero-trust policy."},
			map[string]any{"role": "tool", "name": constants.MCPToolReadFile, "content": `{"content":"ok"}`},
		},
		"tools": []any{readTool},
	}
	noUserReport := checkRows(t, TrainingRowCheckOptions{}, noUserGRPO)
	assert.False(t, noUserReport.Passed())
	assert.Equal(t, 1, noUserReport.ProblemCounts[TrainingRowProblemStructure])

	badEnding := map[string]any{
		"prompt": []any{
			map[string]any{"role": "user", "content": "Check config."},
			map[string]any{"role": "assistant", "content": "Done."},
		},
		"tools": []any{readTool},
	}
	badReport := checkRows(t, TrainingRowCheckOptions{}, badEnding)
	assert.False(t, badReport.Passed())
	assert.Equal(t, 1, badReport.ProblemCounts[TrainingRowProblemStructure])
	assert.Equal(t, 1, badReport.GRPORows)
}

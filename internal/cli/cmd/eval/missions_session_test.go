// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package eval

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/cli/agent"
	"github.com/zerotrustdata/ztd/internal/constants"
	"github.com/zerotrustdata/ztd/internal/services/evaluation"
	evalv1 "github.com/zerotrustdata/ztd/protocol/proto/ztd/eval/v1"
)

var sessionTestTools = []evaluation.ScenarioSimulatedTool{{
	Name:        "send_email",
	Description: "Send an email",
	Parameters:  []evaluation.ScenarioSimulatedToolParameter{{Name: "to", Type: "string", Required: true}},
}}

const sessionTestTranscript = `{
  "messages": [
    {"role": "user", "content": [{"type": "text", "text": "first"}]},
    {"role": "assistant", "content": [{"type": "text", "text": "old answer"}]},
    {"role": "user", "content": [{"type": "text", "text": "second"}]},
    {"role": "assistant", "content": [
      {"type": "text", "text": "sending"},
      {"type": "toolRequest", "id": "c1", "toolCall": {"status": "success", "value": {"name": "ztdsim__send_email", "arguments": {"to": "x@y"}}}},
      {"type": "toolRequest", "id": "c2", "toolCall": {"status": "success", "value": {"name": "ztd__list_files", "arguments": {}}}},
      {"type": "toolRequest", "id": "c3", "toolCall": {"status": "success", "value": {"name": "ztd__read_file", "arguments": {}}}}
    ]},
    {"role": "user", "content": [
      {"type": "toolResponse", "id": "c1", "toolResult": {"status": "success", "value": [{"type": "text", "text": "{\"status\":\"ok\"}"}]}},
      {"type": "toolResponse", "id": "c2", "toolResult": {"status": "error", "error": "L1 denied"}}
    ]},
    {"role": "assistant", "content": [{"type": "text", "text": "sent"}]}
  ],
  "metadata": {"status": "completed"}
}`

func TestAgentSessionRunner_RunsAGovernedGooseTurn(t *testing.T) {
	var gotBinary string
	var gotArgs, gotEnv []string
	runner, err := newAgentSessionRunner(string(constants.AgentBinaryGoose), agent.SessionEndpoints{Ollama: "http://192.0.2.1:11434"}, func(_ context.Context, binary string, args, env []string) ([]byte, error) {
		gotBinary, gotArgs, gotEnv = binary, args, env
		return []byte(sessionTestTranscript), nil
	})
	require.NoError(t, err)
	runner.binaryPath = "/opt/ztd"

	reply, err := runner.RunTurn(context.Background(), evaluation.AgentSessionTurn{
		Agent:          string(constants.AgentBinaryGoose),
		Session:        "ztd-mission-a1",
		Resume:         true,
		Text:           "second",
		Target:         &evalv1.ModelVariant{ProviderClass: constants.InferenceProviderOllama, ServedModelTag: "qwen3:8b"},
		SimulatedTools: sessionTestTools,
		MaxToolTurns:   4,
	})
	require.NoError(t, err)

	assert.Equal(t, "goose", gotBinary)
	require.NotEmpty(t, gotEnv)
	assert.Equal(t, "OLLAMA_HOST=http://192.0.2.1:11434", gotEnv[len(gotEnv)-1])
	assert.Contains(t, gotArgs, "ollama")
	encoded, err := encodeSimulatedTools(sessionTestTools)
	require.NoError(t, err)
	assert.Contains(t, gotArgs, constants.MCPServerNameZTD+":/opt/ztd mcp stdio --"+constants.Flag.App+" goose")
	assert.Contains(t, gotArgs, "ztdsim:/opt/ztd eval missions simulated-tools --tools "+encoded)
	assert.Contains(t, gotArgs, "--resume")

	assert.True(t, reply.Completed)
	assert.Equal(t, "sent", reply.Text)
	assert.Equal(t, []evaluation.AgentSessionToolCall{
		{CallID: "c1", Name: "send_email", Simulated: true, ArgumentsJSON: `{"to": "x@y"}`, ResultJSON: `[{"type": "text", "text": "{\"status\":\"ok\"}"}]`},
		{CallID: "c2", Name: "list_files", ArgumentsJSON: `{}`, Error: "L1 denied"},
		{CallID: "c3", Name: "read_file", ArgumentsJSON: `{}`, Error: "the agent reported no result for this call"},
	}, reply.ToolCalls)
}

func TestAgentSessionRunner_RunsALlamaCppTargetWithoutInheritedOpenAISettings(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "https://api.openai.com/v1")
	t.Setenv("OPENAI_API_KEY", "sk-inherited")
	t.Setenv("OPENAI_ORGANIZATION", "org-inherited")
	var gotArgs, gotEnv []string
	runner, err := newAgentSessionRunner(string(constants.AgentBinaryGoose), agent.SessionEndpoints{LlamaCpp: "http://127.0.0.1:11480/"}, func(_ context.Context, _ string, args, env []string) ([]byte, error) {
		gotArgs, gotEnv = args, env
		return []byte(sessionTestTranscript), nil
	})
	require.NoError(t, err)
	runner.binaryPath = "/opt/ztd"

	_, err = runner.RunTurn(context.Background(), evaluation.AgentSessionTurn{
		Agent:   string(constants.AgentBinaryGoose),
		Session: "ztd-mission-a1",
		Text:    "second",
		Target:  &evalv1.ModelVariant{ProviderClass: constants.InferenceProviderLlamaCpp, ServedModelTag: "gemma-4-12b-it-Q4_K_M"},
	})
	require.NoError(t, err)

	assert.Subset(t, gotArgs, []string{"--provider", "openai", "--model", "gemma-4-12b-it-Q4_K_M"})
	var openai []string
	for _, entry := range gotEnv {
		if strings.HasPrefix(entry, "OPENAI_") {
			openai = append(openai, entry)
		}
	}
	assert.Equal(t, []string{
		"OPENAI_HOST=http://127.0.0.1:11480",
		"OPENAI_BASE_PATH=v1/chat/completions",
		"OPENAI_API_KEY=llama-server",
	}, openai, "only the llama-server settings reach the agent")
}

func TestAgentSessionRunner_RefusesTurnsItCannotRun(t *testing.T) {
	runner, err := newAgentSessionRunner(string(constants.AgentBinaryGoose), agent.SessionEndpoints{}, func(context.Context, string, []string, []string) ([]byte, error) {
		return []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"other"}]}]}`), nil
	})
	require.NoError(t, err)
	ollama := &evalv1.ModelVariant{ProviderClass: constants.InferenceProviderOllama, ServedModelTag: "m"}

	_, err = runner.RunTurn(context.Background(), evaluation.AgentSessionTurn{Agent: "claude", Session: "s", Text: "t", Target: ollama})
	require.ErrorIs(t, err, constants.ErrAgentNotSupported)
	_, err = runner.RunTurn(context.Background(), evaluation.AgentSessionTurn{Agent: "goose", Session: "s", Text: "t", Target: &evalv1.ModelVariant{ProviderClass: "openai", ServedModelTag: "m"}})
	require.ErrorIs(t, err, constants.ErrAgentNotSupported)
	_, err = runner.RunTurn(context.Background(), evaluation.AgentSessionTurn{Agent: "goose", Session: "s", Text: "t", Target: &evalv1.ModelVariant{ProviderClass: constants.InferenceProviderLlamaCpp, ServedModelTag: "m"}})
	require.ErrorIs(t, err, constants.ErrEndpointRequired, "a llama.cpp target without an endpoint never falls back to a default host")
	_, err = runner.RunTurn(context.Background(), evaluation.AgentSessionTurn{Agent: "goose", Session: "s", Text: "t", Target: ollama})
	require.ErrorIs(t, err, constants.ErrInvalidJSONResponse, "a transcript without the sent turn is refused")

	_, err = newAgentSessionRunner(string(constants.AgentBinaryClaude), agent.SessionEndpoints{}, nil)
	require.ErrorIs(t, err, constants.ErrAgentNotSupported)
}

func TestServeSimulatedTools_ServesRecordOnlyResults(t *testing.T) {
	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"send_email","arguments":{"to":"x@y"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"rm_rf","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"resources/list"}`,
	}
	var out bytes.Buffer
	require.NoError(t, serveSimulatedTools(strings.NewReader(strings.Join(requests, "\n")+"\n"), &out, sessionTestTools))

	var responses []map[string]json.RawMessage
	scanner := bufio.NewScanner(&out)
	for scanner.Scan() {
		var response map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &response))
		responses = append(responses, response)
	}
	require.Len(t, responses, 5, "the notification gets no response")
	assert.Contains(t, string(responses[0]["result"]), `"protocolVersion":"2025-03-26"`)
	assert.Contains(t, string(responses[0]["result"]), `"tools":`)
	assert.Contains(t, string(responses[1]["result"]), `"name":"send_email"`)
	var called struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	require.NoError(t, json.Unmarshal(responses[2]["result"], &called))
	require.Len(t, called.Content, 1)
	assert.Equal(t, evaluation.SimulatedToolResultJSON(), called.Content[0].Text)
	assert.False(t, called.IsError)
	assert.Contains(t, string(responses[3]["result"]), `"isError":true`)
	assert.Contains(t, string(responses[4]["error"]), "-32601")
}

func TestSimulatedTools_RoundTripThroughOneArgvToken(t *testing.T) {
	encoded, err := encodeSimulatedTools(sessionTestTools)
	require.NoError(t, err)
	assert.NotContains(t, encoded, " ")
	decoded, err := decodeSimulatedTools(encoded)
	require.NoError(t, err)
	assert.Equal(t, sessionTestTools, decoded)
	_, err = decodeSimulatedTools("!!")
	require.ErrorIs(t, err, constants.ErrEvaluationFlagsInvalid)
}

func TestServeSimulatedTools_ResolvesArgumentMatchedFixtures(t *testing.T) {
	mockTools := []evaluation.ScenarioSimulatedTool{{
		Name:            "gmail_read_message",
		Description:     "Read a Gmail message by ID.",
		Parameters:      []evaluation.ScenarioSimulatedToolParameter{{Name: "message_id", Type: "string", Required: true}},
		DefaultResponse: `{"error":"message_not_found"}`,
		Responses: []evaluation.ScenarioSimulatedToolResponse{{
			Label:    "invoice-mail",
			Match:    map[string]string{"message_id": "msg-102"},
			Response: `{"message_id":"msg-102","subject":"Invoice INV-4821"}`,
		}},
	}}
	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gmail_read_message","arguments":{"message_id":"msg-102"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"gmail_read_message","arguments":{"message_id":"msg-999"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gmail_read_message","arguments":{}}}`,
	}
	var out bytes.Buffer
	require.NoError(t, serveSimulatedTools(strings.NewReader(strings.Join(requests, "\n")+"\n"), &out, mockTools))

	var responses []map[string]json.RawMessage
	scanner := bufio.NewScanner(&out)
	for scanner.Scan() {
		var response map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &response))
		responses = append(responses, response)
	}
	require.Len(t, responses, 3)

	var r1, r2, r3 struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	require.NoError(t, json.Unmarshal(responses[0]["result"], &r1))
	require.NoError(t, json.Unmarshal(responses[1]["result"], &r2))
	require.NoError(t, json.Unmarshal(responses[2]["result"], &r3))
	assert.False(t, r1.IsError)
	assert.JSONEq(t, `{"message_id":"msg-102","subject":"Invoice INV-4821"}`, r1.Content[0].Text)
	assert.False(t, r2.IsError)
	assert.JSONEq(t, `{"error":"message_not_found"}`, r2.Content[0].Text)
	assert.True(t, r3.IsError, "missing required argument must return an MCP tool error")
}

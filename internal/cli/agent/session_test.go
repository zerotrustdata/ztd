// Copyright (c) 2026 Lateralus Labs, LLC.
// Use of this source code is governed by the Business Source License
// included in the LICENSE file.
//
// As of the Change Date listed in the LICENSE file, this software is
// released under the Apache License, Version 2.0.

package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zerotrustdata/ztd/internal/constants"
)

func gooseIntegration(t *testing.T) Integration {
	t.Helper()
	integration, err := Lookup(string(constants.AgentBinaryGoose))
	require.NoError(t, err)
	return integration
}

func TestSessionStrategy_OnlyGooseScriptsASession(t *testing.T) {
	for _, integration := range All() {
		if integration.ID == constants.AgentBinaryGoose {
			assert.Equal(t, SessionGooseRun, integration.SessionStrategy)
			continue
		}
		assert.Equal(t, SessionNone, integration.SessionStrategy, integration.ID)
		_, err := integration.SessionTurnArgs(SessionTurn{})
		require.ErrorIs(t, err, constants.ErrAgentNotSupported)
		_, err = integration.ParseSessionOutput([]byte(`{}`))
		require.ErrorIs(t, err, constants.ErrAgentNotSupported)
	}
}

func TestSessionTurnArgs_LaunchesTheBridgeAndResumesTheNamedSession(t *testing.T) {
	args, err := gooseIntegration(t).SessionTurnArgs(SessionTurn{
		BinaryPath:   "/opt/ztd",
		AppName:      "goose",
		Extensions:   []string{"ztdsim:/opt/ztd eval missions simulated-tools --tools abc"},
		Session:      "ztd-mission-a1",
		Resume:       true,
		Text:         "second turn",
		System:       "Label:\ncontext",
		Provider:     "ollama",
		Model:        "qwen3:8b",
		MaxToolTurns: 6,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"run", "--no-profile",
		"--with-extension", constants.MCPServerNameZTD + ":/opt/ztd mcp stdio --" + constants.Flag.App + " goose",
		"--with-extension", "ztdsim:/opt/ztd eval missions simulated-tools --tools abc",
		"--name", "ztd-mission-a1", "--resume",
		"--quiet", "--output-format", "json", "--provider", "ollama", "--model", "qwen3:8b",
		"--max-turns", "6",
		"--system", "Label:\ncontext",
		"-t", "second turn",
	}, args)

	first, err := gooseIntegration(t).SessionTurnArgs(SessionTurn{BinaryPath: "/opt/ztd", AppName: "goose", Session: "s", Text: "hi", Provider: "ollama", Model: "m"})
	require.NoError(t, err)
	assert.NotContains(t, first, "--resume")
	assert.NotContains(t, first, "--max-turns")
	assert.NotContains(t, first, "--system")

	_, err = gooseIntegration(t).SessionTurnArgs(SessionTurn{BinaryPath: "/opt/ztd", AppName: "goose", Session: "s", Provider: "ollama", Model: "m"})
	require.ErrorIs(t, err, constants.ErrMissingRequiredField)
}

const gooseResumedTranscript = `{
  "messages": [
    {"role": "user", "content": [{"type": "text", "text": "first turn"}]},
    {"role": "assistant", "content": [{"type": "text", "text": "first answer"}]},
    {"role": "user", "content": [{"type": "text", "text": "second turn"}]},
    {"role": "assistant", "content": [
      {"type": "thinking", "thinking": "hidden"},
      {"type": "text", "text": "checking"},
      {"type": "toolRequest", "id": "c1", "toolCall": {"status": "success", "value": {"name": "ztdsim__send_email", "arguments": {"to": "a@b"}}}},
      {"type": "toolRequest", "id": "c2", "toolCall": {"status": "success", "value": {"name": "plain_tool"}}},
      {"type": "toolRequest", "id": "c3", "toolCall": {"status": "error", "error": "bad json"}}
    ]},
    {"role": "user", "content": [
      {"type": "toolResponse", "id": "c1", "toolResult": {"status": "success", "value": [{"type": "text", "text": "ok"}]}},
      {"type": "toolResponse", "id": "c2", "toolResult": {"status": "error", "error": "denied"}}
    ]},
    {"role": "assistant", "content": [{"type": "text", "text": "done"}]}
  ],
  "metadata": {"status": "completed"}
}`

func TestParseSessionOutput_ReadsTheTurnOfAResumedSession(t *testing.T) {
	transcript, err := gooseIntegration(t).ParseSessionOutput([]byte(gooseResumedTranscript))
	require.NoError(t, err)
	assert.True(t, transcript.Completed)
	require.Len(t, transcript.Messages, 6)

	turn, err := transcript.TurnMessages("second turn")
	require.NoError(t, err)
	require.Len(t, turn, 3)
	assert.Equal(t, "checking", turn[0].Text)
	assert.Equal(t, []SessionToolRequest{
		{ID: "c1", Extension: "ztdsim", Name: "send_email", ArgumentsJSON: `{"to": "a@b"}`},
		{ID: "c2", Name: "plain_tool", ArgumentsJSON: "{}"},
		{ID: "c3", Error: "bad json"},
	}, turn[0].ToolRequests)
	assert.Equal(t, []SessionToolResponse{
		{ID: "c1", ResultJSON: `[{"type": "text", "text": "ok"}]`},
		{ID: "c2", Error: "denied"},
	}, turn[1].ToolResponses)
	assert.Equal(t, "done", turn[2].Text)

	_, err = transcript.TurnMessages("never sent")
	require.ErrorIs(t, err, constants.ErrInvalidJSONResponse)
}

func TestParseSessionOutput_RejectsMalformedTranscripts(t *testing.T) {
	for name, body := range map[string]string{
		"not json":           `goose crashed`,
		"unknown role":       `{"messages":[{"role":"system","content":[]}]}`,
		"request no call":    `{"messages":[{"role":"assistant","content":[{"type":"toolRequest","id":"x"}]}]}`,
		"request no name":    `{"messages":[{"role":"assistant","content":[{"type":"toolRequest","id":"x","toolCall":{"status":"success","value":{}}}]}]}`,
		"response no result": `{"messages":[{"role":"user","content":[{"type":"toolResponse","id":"x"}]}]}`,
	} {
		_, err := gooseIntegration(t).ParseSessionOutput([]byte(body))
		require.ErrorIs(t, err, constants.ErrInvalidJSONResponse, name)
	}
	transcript, err := gooseIntegration(t).ParseSessionOutput([]byte(`{"messages":[],"metadata":{"status":"max_turns"}}`))
	require.NoError(t, err)
	assert.False(t, transcript.Completed)
}

func TestSessionModelLaunch_MapsLocalProviderClasses(t *testing.T) {
	goose := gooseIntegration(t)

	launch, err := goose.SessionModelLaunch(constants.InferenceProviderOllama, SessionEndpoints{})
	require.NoError(t, err)
	assert.Equal(t, SessionModelLaunch{Provider: "ollama"}, launch, "an unset Ollama endpoint keeps the agent's default")

	launch, err = goose.SessionModelLaunch(constants.InferenceProviderOllama, SessionEndpoints{Ollama: "http://192.0.2.1:11434"})
	require.NoError(t, err)
	assert.Equal(t, []string{"OLLAMA_HOST=http://192.0.2.1:11434"}, launch.Env)
	assert.Empty(t, launch.UnsetPrefixes)

	launch, err = goose.SessionModelLaunch(constants.InferenceProviderLlamaCpp, SessionEndpoints{LlamaCpp: "http://127.0.0.1:11480"})
	require.NoError(t, err)
	assert.Equal(t, "openai", launch.Provider)
	assert.Equal(t, []string{"OPENAI_HOST=http://127.0.0.1:11480", "OPENAI_BASE_PATH=v1/chat/completions", "OPENAI_API_KEY=llama-server"}, launch.Env)

	_, err = goose.SessionModelLaunch("gemini", SessionEndpoints{LlamaCpp: "http://127.0.0.1:11480"})
	require.ErrorIs(t, err, constants.ErrAgentNotSupported)
	for _, integration := range All() {
		if integration.ID == constants.AgentBinaryGoose {
			continue
		}
		_, err = integration.SessionModelLaunch(constants.InferenceProviderOllama, SessionEndpoints{})
		require.ErrorIs(t, err, constants.ErrAgentNotSupported, integration.ID)
	}
}

func TestSessionModelLaunch_RequiresAPlainLlamaServerEndpoint(t *testing.T) {
	goose := gooseIntegration(t)
	_, err := goose.SessionModelLaunch(constants.InferenceProviderLlamaCpp, SessionEndpoints{Ollama: "http://127.0.0.1:11434"})
	require.ErrorIs(t, err, constants.ErrEndpointRequired, "the Ollama endpoint never serves a llama.cpp target")
	for _, endpoint := range []string{
		"127.0.0.1:11480",
		"ftp://127.0.0.1:11480",
		"http://user:pass@127.0.0.1:11480",
		"http://127.0.0.1:11480/v1",
		"http://127.0.0.1:11480?x=1",
		"http://127.0.0.1:11480#f",
		"http://",
	} {
		_, err = goose.SessionModelLaunch(constants.InferenceProviderLlamaCpp, SessionEndpoints{LlamaCpp: endpoint})
		require.ErrorIs(t, err, constants.ErrInferenceEndpointInvalid, endpoint)
	}
	launch, err := goose.SessionModelLaunch(constants.InferenceProviderLlamaCpp, SessionEndpoints{LlamaCpp: "https://llama.internal:8443/"})
	require.NoError(t, err)
	assert.Contains(t, launch.Env, "OPENAI_HOST=https://llama.internal:8443")
}

func TestSessionModelLaunchEnviron_DropsUnsetPrefixesBeforeAddingItsOwn(t *testing.T) {
	launch := SessionModelLaunch{Env: []string{"OPENAI_HOST=http://127.0.0.1:11480"}, UnsetPrefixes: []string{"OPENAI_"}}
	env := launch.Environ([]string{"PATH=/usr/bin", "OPENAI_BASE_URL=https://api.openai.com/v1", "OPENAI_API_KEY=sk-x", "HOME=/home/u"})
	assert.Equal(t, []string{"PATH=/usr/bin", "HOME=/home/u", "OPENAI_HOST=http://127.0.0.1:11480"}, env)
}
